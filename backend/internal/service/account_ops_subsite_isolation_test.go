package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type subsiteIsoAccountRepo struct {
	AccountRepository
	accounts map[int64]Account
}

func (r *subsiteIsoAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if a, ok := r.accounts[id]; ok {
		cp := a
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}

func (r *subsiteIsoAccountRepo) ListAllWithFilters(_ context.Context, _, _, _, _ string, _ int64, _ string) ([]Account, error) {
	out := make([]Account, 0, len(r.accounts))
	for _, a := range r.accounts {
		out = append(out, a)
	}
	return out, nil
}

func (r *subsiteIsoAccountRepo) ListAccountOpsSnapshots(_ context.Context, ids []int64) ([]Account, error) {
	if ids == nil {
		return r.ListAllWithFilters(context.Background(), "", "", "", "", 0, "")
	}
	out := make([]Account, 0, len(ids))
	for _, id := range ids {
		if a, ok := r.accounts[id]; ok {
			out = append(out, a)
		}
	}
	return out, nil
}

func TestAccountOpsExcludesSubsiteSelfOperatedAccounts(t *testing.T) {
	subID := int64(72)
	now := time.Now()
	freshUntil := now.Add(10 * time.Minute)
	subAccount := Account{
		ID:        34919,
		Name:      "Subsite-Relay-1",
		Platform:  PlatformOpenAI,
		Type:      AccountTypeAPIKey,
		Status:    StatusActive,
		SubsiteID: &subID,
		Credentials: map[string]any{
			"base_url": "https://subsite-relay.example.invalid/v1",
			"api_key":  "test-key-must-not-leak",
		},
		Extra: map[string]any{
			"upstream_billing_probe": map[string]any{
				"upstream_kind": "sub2api",
				"balance": map[string]any{
					"status":      "ok",
					"received_at": now.Format(time.RFC3339),
					"fresh_until": freshUntil.Format(time.RFC3339),
					"data": map[string]any{
						"remaining": 50.0,
						"unit":      "USD",
					},
				},
			},
		},
	}
	mainAccount := Account{
		ID:       33665,
		Name:     "Main-Relay-1",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"base_url": "https://subsite-relay.example.invalid/v1",
			"api_key":  "test-key-must-not-leak-2",
		},
	}

	repo := &subsiteIsoAccountRepo{
		accounts: map[int64]Account{
			subAccount.ID:  subAccount,
			mainAccount.ID: mainAccount,
		},
	}
	svc := NewAccountOpsService(nil, nil, nil)
	svc.accounts = repo
	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.Recipient = "ops@example.invalid"
	cfg.BalanceLow = true
	cfg.Groups = []AccountOpsGroup{
		{
			ID:         "manual-shared-host",
			Name:       "Shared Host",
			Site:       "https://subsite-relay.example.invalid",
			AccountIDs: []int64{mainAccount.ID, subAccount.ID},
		},
	}
	cfg.BalanceThresholds = []AccountOpsBalanceRule{
		{
			AccountID:      subAccount.ID,
			Enabled:        true,
			Threshold:      100,
			Unit:           "USD",
			NotifyAlert:    opsBool(true),
			NotifyRecovery: opsBool(true),
		},
	}
	svc.config.Store(cfg)

	// 1. Observe ignores runtime 402/insufficient-balance signals from subsite self-operated accounts.
	svc.Observe(&subAccount, http.StatusPaymentRequired, nil, []byte(`{"error":{"message":"insufficient balance"}}`))
	require.Empty(t, svc.queue, "subsite account runtime balance errors must never enqueue main-site alerts")

	// 2. listAccountOpsAccounts filters out subsite accounts even if repo returns them.
	listed, err := svc.listAccountOpsAccounts(context.Background())
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, mainAccount.ID, listed[0].ID)

	// 3. loadThresholdAccounts marks subsite accounts as ErrAccountNotFound.
	loaded := svc.loadThresholdAccounts(context.Background(), []int64{mainAccount.ID, subAccount.ID})
	require.NotNil(t, loaded[mainAccount.ID].account)
	require.Nil(t, loaded[subAccount.ID].account)
	require.True(t, errors.Is(loaded[subAccount.ID].lookupErr, ErrAccountNotFound))

	// 4. balanceRuleAccount & validateQuotaRules reject subsite accounts.
	_, err = svc.balanceRuleAccount(context.Background(), subAccount.ID)
	require.Error(t, err)
	subOAuth := subAccount
	subOAuth.ID = 34920
	subOAuth.Type = AccountTypeOAuth
	repo.accounts[subOAuth.ID] = subOAuth
	require.Error(t, svc.validateQuotaRules(context.Background(), []AccountOpsQuotaRule{{AccountID: subOAuth.ID, Enabled: true, ThresholdPercent: 80}}))

	// 5. assessThreshold & recheckThreshold immediately suppress subsite accounts.
	ev, state := svc.assessThreshold(context.Background(), &subAccount, "balance_threshold", cfg, now)
	require.Nil(t, ev)
	require.Equal(t, "suppressed", state)

	recheckState, recheckErr := svc.recheckThreshold(context.Background(), &AccountOpsEvent{
		AccountID: subAccount.ID,
		GroupID:   "manual-shared-host",
		Kind:      "balance_threshold",
		Phase:     "remind",
	}, cfg)
	require.NoError(t, recheckErr)
	require.Equal(t, "suppressed", recheckState)

	// 6. accountOpsGroupCriteria disables rules whose owner is a subsite account (ErrAccountNotFound).
	members := []accountOpsThresholdMember{
		loaded[mainAccount.ID],
		loaded[subAccount.ID],
	}
	_, enabled, _, _ := accountOpsGroupCriteria(cfg, "balance_threshold", members)
	require.False(t, enabled, "subsite-owned balance rule must not stay enabled in main-site group criteria")

	// 7. populateAccountOpsUpstreamDetails never counts or names subsite accounts.
	details := &AccountOpsDetails{}
	populateAccountOpsUpstreamDetails(details, AccountOpsGroupAssignment{ID: "manual-shared-host", Site: "https://subsite-relay.example.invalid"}, []accountOpsThresholdMember{
		{id: mainAccount.ID, account: &mainAccount},
		{id: subAccount.ID, account: &subAccount},
	})
	require.Zero(t, details.AffectedAccountCount)
	require.Empty(t, details.AffectedAccountNames)
}

func TestAccountOpsReconcileDisablesConfigWhenLastSubsiteRuleRemoved(t *testing.T) {
	mainAccount := Account{
		ID:       33665,
		Name:     "Main-Relay-1",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"base_url": "https://main-relay.example.invalid/v1",
			"api_key":  "test-key-must-not-leak",
		},
	}
	svc := NewAccountOpsService(nil, nil, nil)

	// Case A: Enabled config with BalanceLow=false, WeeklyQuota=false and only a subsite rule.
	cfgOnlySubsite := defaultAccountOpsConfig()
	cfgOnlySubsite.Enabled = true
	cfgOnlySubsite.Recipient = "ops@example.invalid"
	cfgOnlySubsite.BalanceLow = false
	cfgOnlySubsite.WeeklyQuota = false
	cfgOnlySubsite.GroupsInitialized = true
	cfgOnlySubsite.Groups = []AccountOpsGroup{
		{ID: "manual-subsite-only", Name: "Subsite Group", AccountIDs: []int64{34919}},
	}
	cfgOnlySubsite.BalanceThresholds = []AccountOpsBalanceRule{
		{AccountID: 34919, Enabled: true, Threshold: 100, Unit: "USD", NotifyAlert: opsBool(true), NotifyRecovery: opsBool(true)},
	}

	changed := svc.reconcileAccountOpsGroups(context.Background(), &cfgOnlySubsite, []Account{mainAccount})
	require.True(t, changed)
	require.Empty(t, cfgOnlySubsite.BalanceThresholds)
	require.False(t, cfgOnlySubsite.Enabled, "reconciliation must disable config when last alert rule is removed")
	require.NoError(t, ValidateAccountOpsConfig(cfgOnlySubsite))

	// Case B: Enabled config still having a main-site balance rule stays enabled.
	cfgWithMainRule := defaultAccountOpsConfig()
	cfgWithMainRule.Enabled = true
	cfgWithMainRule.Recipient = "ops@example.invalid"
	cfgWithMainRule.BalanceLow = false
	cfgWithMainRule.WeeklyQuota = false
	cfgWithMainRule.GroupsInitialized = true
	cfgWithMainRule.Groups = []AccountOpsGroup{
		{ID: "manual-main-group", Name: "Main Group", AccountIDs: []int64{mainAccount.ID}},
		{ID: "manual-subsite-group", Name: "Subsite Group", AccountIDs: []int64{34919}},
	}
	cfgWithMainRule.BalanceThresholds = []AccountOpsBalanceRule{
		{AccountID: mainAccount.ID, Enabled: true, Threshold: 50, Unit: "USD", NotifyAlert: opsBool(true), NotifyRecovery: opsBool(true)},
		{AccountID: 34919, Enabled: true, Threshold: 100, Unit: "USD", NotifyAlert: opsBool(true), NotifyRecovery: opsBool(true)},
	}

	changed = svc.reconcileAccountOpsGroups(context.Background(), &cfgWithMainRule, []Account{mainAccount})
	require.True(t, changed)
	require.Len(t, cfgWithMainRule.BalanceThresholds, 1)
	require.Equal(t, mainAccount.ID, cfgWithMainRule.BalanceThresholds[0].AccountID)
	require.True(t, cfgWithMainRule.Enabled, "config with remaining main-site rule must stay enabled")
	require.NoError(t, ValidateAccountOpsConfig(cfgWithMainRule))
}
