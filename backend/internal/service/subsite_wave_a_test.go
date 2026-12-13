//go:build unit

package service

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

// --- Wave A Service Unit Tests ---

type waveASubsiteRepo struct {
	*r1r2SubsiteRepo
	distGroups      []SubsiteDistributableGroup
	groupConfigs    []SubsiteGroupConfig
	userRates       []SubsiteUserGroupRate
	selfGroupIDs    []int64
	selfGroupIDsErr error
	allowedByUser   map[int64][]int64
	userSummaries   map[int64]*SubsiteUserSummary
	setAllowedCnt   int
	upsertRateCnt   int
	setAllowedArgs  map[int64][]int64
}

func newWaveASubsiteRepo() *waveASubsiteRepo {
	return &waveASubsiteRepo{
		r1r2SubsiteRepo: newR1R2SubsiteRepo(),
		allowedByUser:   make(map[int64][]int64),
		userSummaries:   make(map[int64]*SubsiteUserSummary),
		setAllowedArgs:  make(map[int64][]int64),
	}
}

func (r *waveASubsiteRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return append([]SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *waveASubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return append([]SubsiteGroupConfig(nil), r.groupConfigs...), nil
}

func (r *waveASubsiteRepo) ListEnabledGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	out := make([]SubsiteGroupConfig, 0, len(r.groupConfigs))
	for _, cfg := range r.groupConfigs {
		if cfg.Enabled {
			out = append(out, cfg)
		}
	}
	return out, nil
}

func (r *waveASubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return append([]SubsiteUserGroupRate(nil), r.userRates...), nil
}

func (r *waveASubsiteRepo) ListActiveSelfOperatedGroupIDsBySubsite(_ context.Context, _ int64) ([]int64, error) {
	if r.selfGroupIDsErr != nil {
		return nil, r.selfGroupIDsErr
	}
	return append([]int64(nil), r.selfGroupIDs...), nil
}

func (r *waveASubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	if s, ok := r.userSummaries[userID]; ok && s.SubsiteID == subsiteID {
		cp := *s
		if s.AllowedGroups != nil {
			cp.AllowedGroups = append([]int64(nil), s.AllowedGroups...)
		}
		if s.GroupRates != nil {
			cp.GroupRates = make(map[int64]float64, len(s.GroupRates))
			for k, v := range s.GroupRates {
				cp.GroupRates[k] = v
			}
		}
		return &cp, nil
	}
	return nil, ErrSubsiteUserNotMember
}

func (r *waveASubsiteRepo) SetSubsiteUserAllowedGroups(_ context.Context, subsiteID, userID int64, groupIDs []int64, restrict bool) error {
	s, ok := r.userSummaries[userID]
	if !ok || s.SubsiteID != subsiteID {
		return ErrSubsiteUserNotMember
	}
	r.setAllowedCnt++
	if !restrict {
		s.AllowedGroups = nil
		r.allowedByUser[userID] = nil
		r.setAllowedArgs[userID] = nil
	} else {
		cp := append([]int64(nil), groupIDs...)
		s.AllowedGroups = cp
		r.allowedByUser[userID] = cp
		r.setAllowedArgs[userID] = cp
	}
	return nil
}

func (r *waveASubsiteRepo) UpsertUserGroupRate(_ context.Context, rate *SubsiteUserGroupRate) error {
	r.upsertRateCnt++
	for i := range r.userRates {
		if r.userRates[i].SubsiteID == rate.SubsiteID && r.userRates[i].UserID == rate.UserID && r.userRates[i].GroupID == rate.GroupID {
			r.userRates[i].RateMultiplier = rate.RateMultiplier
			if s, ok := r.userSummaries[rate.UserID]; ok {
				if s.GroupRates == nil {
					s.GroupRates = make(map[int64]float64)
				}
				s.GroupRates[rate.GroupID] = rate.RateMultiplier
			}
			return nil
		}
	}
	r.userRates = append(r.userRates, *rate)
	if s, ok := r.userSummaries[rate.UserID]; ok {
		if s.GroupRates == nil {
			s.GroupRates = make(map[int64]float64)
		}
		s.GroupRates[rate.GroupID] = rate.RateMultiplier
	}
	return nil
}

func (r *waveASubsiteRepo) CreateAuditLog(_ context.Context, entry *SubsiteAuditLog) error {
	if entry != nil {
		r.auditLogs = append(r.auditLogs, *entry)
	}
	return nil
}

type waveAUserRepo struct {
	userRepoStub
	users map[int64]*User
}

func (r *waveAUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func TestSubsiteWaveA_SelfOperatedAccountStripCustomUsageAndModelMapping(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(SetAdminOutboundAllowPrivateForTest(true))

	subID := int64(51)
	subsite := &Subsite{ID: subID, OwnerUserID: 500, Status: SubsiteStatusActive, SiteName: "WaveA"}
	subRepo := newWaveASubsiteRepo()
	subRepo.subsites[subID] = subsite
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	accRepo := newM2ProbeConsoleAccountRepo()
	grpRepo := &r1r2GroupRepo{groups: make(map[int64]*Group), groupAccts: make(map[int64][]int64)}
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	// 1. Create strips CustomUsageCredentialsKey / CustomUsageExtraKey and persists normalized model_mapping.
	created, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, subsite, subsite.OwnerUserID, SubsiteSelfOperatedAccountCreateInput{
		Name:     "DeepSeek Primary",
		Platform: PlatformDeepseek,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":                 "test-key-must-not-leak",
			"base_url":                "https://api.deepseek.example",
			CustomUsageCredentialsKey: map[string]any{"injected": "secret"},
		},
		Extra: map[string]any{
			CustomUsageExtraKey: map[string]any{"injected": true},
			"safe_flag":         "ok",
		},
		ModelMapping: map[string]string{
			" deepseek-chat ":   " deepseek-chat ",
			"deepseek-reasoner": "deepseek-r1",
		},
	})
	require.NoError(t, err)
	require.NotNil(t, created)
	stored := accRepo.accounts[created.ID]
	require.NotNil(t, stored)
	_, hasCustomCred := stored.Credentials[CustomUsageCredentialsKey]
	require.False(t, hasCustomCred, "CustomUsageCredentialsKey must be stripped on create")
	_, hasCustomExtra := stored.Extra[CustomUsageExtraKey]
	require.False(t, hasCustomExtra, "CustomUsageExtraKey must be stripped on create")
	require.Equal(t, "ok", stored.Extra["safe_flag"])
	mm, ok := stored.Credentials["model_mapping"].(map[string]any)
	require.True(t, ok, "model_mapping must be persisted into credentials")
	require.Equal(t, "deepseek-chat", mm["deepseek-chat"])
	require.Equal(t, "deepseek-r1", mm["deepseek-reasoner"])

	// 2. Update strips CustomUsage* keys and preserves existing model_mapping when ModelMapping == nil.
	newName := "DeepSeek Renamed"
	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Name: &newName,
		Credentials: map[string]any{
			"api_key":                 "test-key-must-not-leak-2",
			"base_url":                "https://api.deepseek.example",
			CustomUsageCredentialsKey: "must-strip",
		},
		Extra: map[string]any{
			CustomUsageExtraKey: "must-strip",
		},
	})
	require.NoError(t, err)
	stored = accRepo.accounts[created.ID]
	_, hasCustomCred = stored.Credentials[CustomUsageCredentialsKey]
	require.False(t, hasCustomCred, "CustomUsageCredentialsKey must be stripped on update")
	_, hasCustomExtra = stored.Extra[CustomUsageExtraKey]
	require.False(t, hasCustomExtra, "CustomUsageExtraKey must be stripped on update")
	mm, ok = stored.Credentials["model_mapping"].(map[string]any)
	require.True(t, ok, "model_mapping must be preserved when omitted on credential update")
	require.Equal(t, "deepseek-r1", mm["deepseek-reasoner"])

	// 3. Changing base_url origin with new secret and omitted model_mapping MUST preserve stored model_mapping
	// while still dropping non-mapping secrets from the old origin.
	accRepo.accounts[created.ID].Credentials["old_origin_secret"] = "secret-from-old-origin"
	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak-new-origin",
			"base_url": "https://api2.deepseek.example",
		},
	})
	require.NoError(t, err)
	stored = accRepo.accounts[created.ID]
	require.Equal(t, "https://api2.deepseek.example", stored.Credentials["base_url"])
	require.Equal(t, "test-key-must-not-leak-new-origin", stored.Credentials["api_key"])
	_, hasOldOriginSecret := stored.Credentials["old_origin_secret"]
	require.False(t, hasOldOriginSecret, "origin change must not retain old secrets")
	mm, ok = stored.Credentials["model_mapping"].(map[string]any)
	require.True(t, ok, "model_mapping must be preserved across origin change when omitted")
	require.Equal(t, "deepseek-chat", mm["deepseek-chat"])
	require.Equal(t, "deepseek-r1", mm["deepseek-reasoner"])

	// 4. Explicit model_mapping replacement on origin change still replaces stored mapping.
	replacedMap := map[string]string{"deepseek-v3": "deepseek-chat"}
	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak-origin-3",
			"base_url": "https://api3.deepseek.example",
		},
		ModelMapping: &replacedMap,
	})
	require.NoError(t, err)
	stored = accRepo.accounts[created.ID]
	mm, ok = stored.Credentials["model_mapping"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, map[string]any{"deepseek-v3": "deepseek-chat"}, mm)

	// 5. Explicit empty model_mapping clears existing mapping cleanly.
	emptyMap := map[string]string{}
	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		ModelMapping: &emptyMap,
	})
	require.NoError(t, err)
	stored = accRepo.accounts[created.ID]
	_, hasMapping := stored.Credentials["model_mapping"]
	require.False(t, hasMapping, "empty model_mapping must remove stored mapping")
}

func TestSubsiteWaveA_ModelMappingRejectsTrimmedDuplicates(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(SetAdminOutboundAllowPrivateForTest(true))

	_, err := normalizeSelfOperatedModelMapping(map[string]string{
		" model-a": "a",
		"model-a":  "b",
	})
	require.Error(t, err)
	appErr := infraerrors.FromError(err)
	require.NotNil(t, appErr)
	require.Equal(t, "INVALID_MODEL_MAPPING", appErr.Reason)

	subID := int64(53)
	subsite := &Subsite{ID: subID, OwnerUserID: 503, Status: SubsiteStatusActive, SiteName: "DupMM"}
	subRepo := newWaveASubsiteRepo()
	subRepo.subsites[subID] = subsite
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	accRepo := newM2ProbeConsoleAccountRepo()
	grpRepo := &r1r2GroupRepo{groups: make(map[int64]*Group), groupAccts: make(map[int64][]int64)}
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	_, err = consoleSvc.CreateOwnerSelfOperatedAccount(ctx, subsite, subsite.OwnerUserID, SubsiteSelfOperatedAccountCreateInput{
		Name:     "Dup Model Mapping",
		Platform: PlatformDeepseek,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://api.deepseek.example",
		},
		ModelMapping: map[string]string{
			" deepseek-chat": "a",
			"deepseek-chat ": "b",
		},
	})
	require.Error(t, err)
	require.Equal(t, "INVALID_MODEL_MAPPING", infraerrors.FromError(err).Reason)
}

func TestSubsiteWaveA_TestSMTPConfigSanitizesRawDialErrors(t *testing.T) {
	ctx := context.Background()
	email.SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { email.SetSMTPAllowPrivateTargetsForTest(false) })

	// Bind an ephemeral loopback port and close it immediately so dial fails with raw TCP error.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedPort := mustType[*net.TCPAddr](t, ln.Addr()).Port
	require.NoError(t, ln.Close())

	subID := int64(52)
	subRepo := newWaveASubsiteRepo()
	subRepo.subsites[subID] = &Subsite{ID: subID, OwnerUserID: 502, Status: SubsiteStatusActive, SiteName: "SMTPTest"}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	emailSvc := NewEmailService(&subsiteEmailSettingRepo{values: map[string]string{}}, &subsiteEmailTestCache{})
	secSvc := NewSubsiteSecurityService(newStubSubsiteSecurityRepo(), subSvc, nil, nil, emailSvc)

	err = secSvc.TestSMTPConfig(ctx, subID, SubsiteSMTPTestInput{
		SMTPHost:      "127.0.0.1",
		SMTPPort:      closedPort,
		SMTPUsername:  "user",
		SMTPPassword:  "pass",
		SMTPFromEmail: "noreply@sub52.example",
		SMTPUseTLS:    false,
	})
	require.Error(t, err)
	appErr := infraerrors.FromError(err)
	require.NotNil(t, appErr)
	require.Equal(t, "SUBSITE_SMTP_TEST_FAILED", appErr.Reason)
	require.NotContains(t, appErr.Message, "127.0.0.1")
	require.NotContains(t, appErr.Message, "dial tcp")
	require.NotContains(t, appErr.Message, "connectex")
	require.NotContains(t, appErr.Message, "connection refused")

	// Security errors (SSRF block when private targets disallowed) MUST still preserve SMTP_TARGET_BLOCKED.
	email.SetSMTPAllowPrivateTargetsForTest(false)
	err = secSvc.TestSMTPConfig(ctx, subID, SubsiteSMTPTestInput{
		SMTPHost:      "127.0.0.1",
		SMTPPort:      closedPort,
		SMTPUsername:  "user",
		SMTPPassword:  "pass",
		SMTPFromEmail: "noreply@sub52.example",
		SMTPUseTLS:    false,
	})
	require.Error(t, err)
	require.ErrorIs(t, err, email.ErrSMTPTargetBlocked)
}

func TestSubsiteWaveA_AssignableGroupsSelfOperatedWhitelistAndL2Rates(t *testing.T) {
	ctx := context.Background()
	subID := int64(60)
	otherSubID := int64(61)
	memberID := int64(601)
	distGroupID := int64(10)
	selfGroupID := int64(20)
	disabledSelfGroupID := int64(21)
	otherSelfGroupID := int64(22)

	subsite := &Subsite{ID: subID, OwnerUserID: 600, Status: SubsiteStatusActive, SiteName: "Sub60"}
	floor := 1.2
	subRepo := newWaveASubsiteRepo()
	subRepo.subsites[subID] = subsite
	subRepo.userSubsite[memberID] = &subID
	subRepo.distGroups = []SubsiteDistributableGroup{
		{ID: distGroupID, Name: "Platform Claude", Platform: PlatformAnthropic, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floor},
	}
	subRepo.groupConfigs = []SubsiteGroupConfig{
		{SubsiteID: subID, GroupID: distGroupID, Enabled: true, DisplayName: "Custom Claude", RateMultiplier: 1.5},
	}
	subRepo.selfGroupIDs = []int64{selfGroupID}
	subRepo.userSummaries[memberID] = &SubsiteUserSummary{
		ID:            memberID,
		SubsiteID:     subID,
		Email:         "u601@sub60.example",
		Status:        StatusActive,
		AllowedGroups: []int64{distGroupID, selfGroupID, otherSelfGroupID},
		GroupRates: map[int64]float64{
			distGroupID:      1.4,
			selfGroupID:      0.35,
			otherSelfGroupID: 0.9,
		},
	}

	userRepo := &waveAUserRepo{
		users: map[int64]*User{
			memberID: {ID: memberID, Email: "u601@sub60.example", Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
		},
	}
	grpRepo := &r1r2GroupRepo{
		groups: map[int64]*Group{
			selfGroupID:         {ID: selfGroupID, Name: "Self DeepSeek", Platform: PlatformDeepseek, RateMultiplier: 0.8, Status: StatusActive, SubsiteID: &subID},
			disabledSelfGroupID: {ID: disabledSelfGroupID, Name: "Self Disabled", Platform: PlatformDeepseek, RateMultiplier: 0.8, Status: StatusDisabled, SubsiteID: &subID},
			otherSelfGroupID:    {ID: otherSelfGroupID, Name: "Other Sub Self", Platform: PlatformDeepseek, RateMultiplier: 0.8, Status: StatusActive, SubsiteID: &otherSubID},
		},
		groupAccts: make(map[int64][]int64),
	}

	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(nil, grpRepo, nil)

	// 1. ListDistributableGroups stays untouched (only platform distributable groups).
	distOnly, err := subRepo.ListDistributableGroups(ctx)
	require.NoError(t, err)
	require.Len(t, distOnly, 1)
	require.Equal(t, distGroupID, distOnly[0].ID)

	// 2. ListOwnerAssignableGroups returns distributable + owned active self-operated groups only.
	assignable, err := consoleSvc.ListOwnerAssignableGroups(ctx, subsite)
	require.NoError(t, err)
	require.Len(t, assignable, 2)
	byID := make(map[int64]SubsiteAssignableGroupView, len(assignable))
	for _, g := range assignable {
		byID[g.GroupID] = g
	}
	require.Contains(t, byID, distGroupID)
	require.False(t, byID[distGroupID].IsSelfOperated)
	require.Equal(t, "Custom Claude", byID[distGroupID].DisplayName)
	require.Contains(t, byID, selfGroupID)
	require.True(t, byID[selfGroupID].IsSelfOperated)
	require.Equal(t, 0.8, byID[selfGroupID].RateMultiplier)
	require.NotContains(t, byID, disabledSelfGroupID)
	require.NotContains(t, byID, otherSelfGroupID)

	// 3. GetOwnerUser filters out cross-tenant group ID while preserving owned self-operated group ID & L2 rate.
	summary, err := consoleSvc.GetOwnerUser(ctx, subsite, memberID)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{distGroupID, selfGroupID}, summary.AllowedGroups)
	require.Equal(t, 1.4, summary.GroupRates[distGroupID])
	require.Equal(t, 0.35, summary.GroupRates[selfGroupID])
	_, leakedOther := summary.GroupRates[otherSelfGroupID]
	require.False(t, leakedOther)

	// 4. UpdateOwnerUserAllowedGroups accepts owned self-operated group + distributable group, rejects disabled/other.
	allowedBoth := []int64{distGroupID, selfGroupID}
	_, err = consoleSvc.UpdateOwnerUserAllowedGroups(ctx, subsite, memberID, &allowedBoth)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{distGroupID, selfGroupID}, subRepo.allowedByUser[memberID])

	allowedOther := []int64{otherSelfGroupID}
	_, err = consoleSvc.UpdateOwnerUserAllowedGroups(ctx, subsite, memberID, &allowedOther)
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)

	allowedDisabled := []int64{disabledSelfGroupID}
	_, err = consoleSvc.UpdateOwnerUserAllowedGroups(ctx, subsite, memberID, &allowedDisabled)
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)

	// 5. BatchOwnerUsers("set_allowed_groups") accepts owned self-operated group IDs.
	allowedSelfOnly := []int64{selfGroupID}
	batchRes, err := consoleSvc.BatchOwnerUsers(ctx, subsite, []int64{memberID}, "set_allowed_groups", &allowedSelfOnly, "")
	require.NoError(t, err)
	require.Equal(t, 1, batchRes.SuccessCount)
	require.Equal(t, []int64{selfGroupID}, subRepo.allowedByUser[memberID])

	// 6. SetOwnerUserGroupRate: self-operated allows low positive rate (0.25) and rejects <=0 or >999999;
	// distributable group still enforces wholesale floor (1.2).
	_, err = consoleSvc.SetOwnerUserGroupRate(ctx, subsite, memberID, selfGroupID, 0.25)
	require.NoError(t, err)
	_, err = consoleSvc.SetOwnerUserGroupRate(ctx, subsite, memberID, selfGroupID, 0)
	require.Error(t, err)
	_, err = consoleSvc.SetOwnerUserGroupRate(ctx, subsite, memberID, selfGroupID, 1_000_000)
	require.Error(t, err)
	_, err = consoleSvc.SetOwnerUserGroupRate(ctx, subsite, memberID, distGroupID, 0.9)
	require.ErrorIs(t, err, ErrSubsiteRateOutOfBounds)
	_, err = consoleSvc.SetOwnerUserGroupRate(ctx, subsite, memberID, distGroupID, 1.35)
	require.NoError(t, err)

	// 7. Runtime pricing & authorization (ResolveWithSubsiteSpread / OverlaySubsiteGroupForUser / ResolveUserSubsiteGroupRates)
	// honors L2 rate and allowed-groups on owned self-operated group while keeping EligibleForSpread=false.
	subSvc.InvalidateCaches(ctx)
	memberUser := &User{ID: memberID, SubsiteID: &subID, Status: StatusActive, AllowedGroups: []int64{selfGroupID}}
	selfGrp := &Group{ID: selfGroupID, Name: "Self DeepSeek", Platform: PlatformDeepseek, RateMultiplier: 0.8, Status: StatusActive, SubsiteID: &subID}
	distGrp := &Group{ID: distGroupID, Name: "Platform Claude", Platform: PlatformAnthropic, RateMultiplier: 1.0, Status: StatusActive}
	tenantCtx := WithSubsiteTenant(ctx, subsite.ToTenant("sub60.example", SubsiteDomainStatusActive))

	otherTenantCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: subID + 1, Status: SubsiteStatusActive, Domain: "other.example", DomainStatus: SubsiteDomainStatusActive})
	require.True(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, memberUser, selfGrp), "active subsite user on main host may use own self-operated group")
	require.False(t, subSvc.IsGroupAllowedForSubsiteUser(otherTenantCtx, memberUser, selfGrp), "cross-subsite host must reject self-operated group")
	require.True(t, subSvc.IsGroupAllowedForSubsiteUser(tenantCtx, memberUser, selfGrp))
	effRate, _, gotSubID, eligible := subSvc.ResolveWithSubsiteSpread(tenantCtx, memberUser, selfGrp)
	require.NotNil(t, gotSubID)
	require.Equal(t, subID, *gotSubID)
	require.False(t, eligible)
	require.Equal(t, 0.25, effRate)

	overlaid := subSvc.OverlaySubsiteGroupForUser(tenantCtx, memberUser, *selfGrp)
	require.Equal(t, 0.25, overlaid.RateMultiplier)

	userRateMap := subSvc.ResolveUserSubsiteGroupRates(tenantCtx, memberUser, []Group{*selfGrp, *distGrp})
	require.Equal(t, 0.25, userRateMap[selfGroupID])
	require.Equal(t, 1.35, userRateMap[distGroupID])
}

func TestSubsiteWaveA_BatchUpdateOwnerSelfOperatedAccounts(t *testing.T) {
	ctx := context.Background()
	subID := int64(62)
	otherSubID := int64(63)
	subsite := &Subsite{ID: subID, OwnerUserID: 620, Status: SubsiteStatusActive, SiteName: "Sub62"}
	subRepo := newWaveASubsiteRepo()
	subRepo.subsites[subID] = subsite
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	accRepo := newM2ProbeConsoleAccountRepo()
	rate1 := 1.0
	accRepo.accounts[101] = &Account{
		ID: 101, SubsiteID: &subID, Name: "Acc101", Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 10, RateMultiplier: &rate1,
	}
	accRepo.accounts[102] = &Account{
		ID: 102, SubsiteID: &subID, Name: "Acc102-Synced", Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 10, RateMultiplier: &rate1,
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey:    true,
			UpstreamBillingRateSyncEnabledExtraKey: true,
		},
	}
	accRepo.accounts[201] = &Account{
		ID: 201, SubsiteID: &otherSubID, Name: "OtherSubAcc", Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 10, RateMultiplier: &rate1,
	}

	grpRepo := &r1r2GroupRepo{
		groups: map[int64]*Group{
			301: {ID: 301, SubsiteID: &subID, Name: "DS-Group", Platform: PlatformDeepseek, Status: StatusActive},
			302: {ID: 302, SubsiteID: &subID, Name: "OAI-Group", Platform: PlatformOpenAI, Status: StatusActive},
			303: {ID: 303, SubsiteID: &otherSubID, Name: "Other-DS", Platform: PlatformDeepseek, Status: StatusActive},
		},
		groupAccts: make(map[int64][]int64),
	}

	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	// Valid batch_update on owned account 101; rate-sync locked account 102 and cross-tenant 201 fail individually.
	newRate := 0.5
	newConc := 20
	newPrio := 80
	schedFalse := false
	gids := []int64{301}
	res, err := consoleSvc.BatchUpdateOwnerSelfOperatedAccounts(ctx, subsite, []int64{101, 102, 201}, SubsiteSelfOperatedAccountBatchUpdateFields{
		RateMultiplier: &newRate,
		Concurrency:    &newConc,
		Priority:       &newPrio,
		Schedulable:    &schedFalse,
		GroupIDs:       &gids,
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.SuccessCount)
	require.Equal(t, 2, res.FailedCount)
	require.Equal(t, []int64{101}, res.SuccessIDs)
	require.Equal(t, 0.5, *accRepo.accounts[101].RateMultiplier)
	require.Equal(t, 20, accRepo.accounts[101].Concurrency)
	require.Equal(t, 80, accRepo.accounts[101].Priority)
	require.False(t, accRepo.accounts[101].Schedulable)
	require.Equal(t, []int64{301}, accRepo.accounts[101].GroupIDs)
	// Locked account rate remains 1.0
	require.Equal(t, 1.0, *accRepo.accounts[102].RateMultiplier)

	// Platform mismatch group 302 fails per account; non-owned group 303 rejected immediately.
	wrongPlatform := []int64{302}
	res, err = consoleSvc.BatchUpdateOwnerSelfOperatedAccounts(ctx, subsite, []int64{101}, SubsiteSelfOperatedAccountBatchUpdateFields{
		GroupIDs: &wrongPlatform,
	})
	require.NoError(t, err)
	require.Equal(t, 0, res.SuccessCount)
	require.Equal(t, 1, res.FailedCount)

	otherOwned := []int64{303}
	_, err = consoleSvc.BatchUpdateOwnerSelfOperatedAccounts(ctx, subsite, []int64{101}, SubsiteSelfOperatedAccountBatchUpdateFields{
		GroupIDs: &otherOwned,
	})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
}

func TestSubsiteWaveA_ChannelMonitorV2DecoupledFromMainSiteToggle(t *testing.T) {
	ctx := context.Background()
	subID := int64(70)
	repo := &channelMonitorV2RepoStub{
		config: ChannelMonitorV2Config{
			Version: 2,
			Enabled: false, // Main-site monitor V2 disabled!
			Platforms: []ChannelMonitorV2PlatformConfig{
				{Platform: PlatformAnthropic, Enabled: true, Models: []string{"claude-sonnet"}},
			},
			GroupIDs: []int64{1},
		},
		snap: &ChannelMonitorV2Snapshot{
			Trend: []ChannelMonitorV2TrendPoint{},
		},
		matrix: &ChannelMonitorV2Matrix{Items: []ChannelMonitorV2MatrixRow{}},
		errors: &ChannelMonitorV2List[ChannelMonitorV2ErrorRow]{Items: []ChannelMonitorV2ErrorRow{}},
		users:  &ChannelMonitorV2List[ChannelMonitorV2UserRow]{Items: []ChannelMonitorV2UserRow{}},
	}
	svc := NewChannelMonitorV2Service(repo)
	now := time.Now().UTC()

	// 1. Main-site caller (no RestrictGroups / no SubsiteID) MUST fail closed even if BypassGlobalEnabled is attempted.
	mainFilter := ChannelMonitorV2Filter{
		Range:               "90m",
		Start:               now.Add(-90 * time.Minute),
		End:                 now,
		Bucket:              5 * time.Minute,
		BypassGlobalEnabled: true,
	}
	_, err := svc.Snapshot(ctx, mainFilter, true)
	require.Error(t, err)

	// 2. Scoped subsite caller works even when main-site V2 is disabled and main-site excludes "deepseek".
	subFilter := ChannelMonitorV2Filter{
		Range:                   "90m",
		Start:                   now.Add(-90 * time.Minute),
		End:                     now,
		Bucket:                  5 * time.Minute,
		RestrictGroups:          true,
		BypassGlobalGroupFilter: true,
		BypassGlobalEnabled:     true,
		SubsiteID:               &subID,
		AllowedGroupIDs:         []int64{701},
		AllowedPlatforms:        []string{PlatformDeepseek},
	}
	_, err = svc.Dimensions(ctx, subFilter)
	require.NoError(t, err)
	snap, err := svc.Snapshot(ctx, subFilter, true)
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Equal(t, []int64{701}, repo.filter.AllowedGroupIDs)
	require.True(t, repo.filter.RestrictGroups)

	_, err = svc.Matrix(ctx, subFilter, ChannelMonitorV2GroupByPlatformGroup, true)
	require.NoError(t, err)
	_, err = svc.ErrorsForViewer(ctx, subFilter, true)
	require.NoError(t, err)
	_, err = svc.Users(ctx, subFilter, 10, true)
	require.NoError(t, err)

	// 3. Cache keys isolate AllowedPlatforms and BypassGlobalEnabled cleanly.
	k1 := buildChannelMonitorV2CacheKey("snapshot", true, subFilter, repo.config, "", 0)
	subFilterOtherPlat := subFilter
	subFilterOtherPlat.AllowedPlatforms = []string{PlatformOpenAI}
	k2 := buildChannelMonitorV2CacheKey("snapshot", true, subFilterOtherPlat, repo.config, "", 0)
	require.NotEqual(t, k1, k2)
}

func TestSubsiteWaveA_DuplicateChannelAndBatchForSubsite(t *testing.T) {
	ctx := context.Background()
	subID := int64(80)
	otherSubID := int64(81)

	chRepo := newM2ScopedChannelRepo()
	grpRepo := &r1r2GroupRepo{
		groups: map[int64]*Group{
			801: {ID: 801, SubsiteID: &subID, Name: "SelfG", Platform: PlatformDeepseek, Status: StatusActive},
		},
		groupAccts: make(map[int64][]int64),
	}
	chSvc := NewChannelService(chRepo, grpRepo, nil, nil, nil)

	inPrice := 0.000001
	outPrice := 0.000002
	platformCh := &Channel{
		Name:               "Platform DS",
		Description:        "Main channel",
		Status:             StatusActive,
		BillingModelSource: BillingModelSourceUpstream,
		RestrictModels:     true,
		FeaturesConfig:     map[string]any{"web_search_emulation": true},
		GroupIDs:           []int64{1},
		ModelPricing: []ChannelModelPricing{
			{
				Platform:    PlatformDeepseek,
				Models:      []string{"deepseek-chat"},
				BillingMode: BillingModeToken,
				InputPrice:  &inPrice,
				OutputPrice: &outPrice,
				TimePricing: &ChannelTimePricing{
					Timezone: "Asia/Shanghai",
					Periods:  []ChannelTimePricingPeriod{{StartTime: "00:30:00", EndTime: "08:30:00", Multiplier: 0.5}},
				},
			},
		},
		ModelMapping: map[string]map[string]string{
			PlatformDeepseek: {"ds-v3": "deepseek-chat"},
		},
	}
	require.NoError(t, chRepo.Create(ctx, platformCh))

	subCh := &Channel{
		SubsiteID:          &subID,
		Name:               "Sub80 DS",
		Description:        "Sub channel",
		Status:             StatusActive,
		BillingModelSource: BillingModelSourceRequested,
		FeaturesConfig:     map[string]any{"should_be_stripped": true},
		GroupIDs:           []int64{801},
		ModelPricing:       platformCh.ModelPricing,
		ModelMapping:       platformCh.ModelMapping,
	}
	require.NoError(t, chRepo.Create(ctx, subCh))

	otherSubCh := &Channel{
		SubsiteID: &otherSubID,
		Name:      "Sub81 DS",
		Status:    StatusActive,
	}
	require.NoError(t, chRepo.Create(ctx, otherSubCh))

	// 1. Admin duplicate preserves FeaturesConfig, clones pricing/time_pricing/mapping, sets disabled + empty groups, suffixes name.
	dupAdmin1, err := chSvc.DuplicateChannel(ctx, platformCh.ID, nil, "")
	require.NoError(t, err)
	require.Equal(t, "Platform DS (Copy)", dupAdmin1.Name)
	require.Equal(t, StatusDisabled, dupAdmin1.Status)
	require.Empty(t, dupAdmin1.GroupIDs)
	require.Len(t, dupAdmin1.ModelPricing, 1)
	require.NotNil(t, dupAdmin1.ModelPricing[0].TimePricing)
	require.Equal(t, "deepseek-chat", dupAdmin1.ModelMapping[PlatformDeepseek]["ds-v3"])
	require.Equal(t, true, dupAdmin1.FeaturesConfig["web_search_emulation"])

	dupAdmin2, err := chSvc.DuplicateChannel(ctx, platformCh.ID, nil, "")
	require.NoError(t, err)
	require.Equal(t, "Platform DS (Copy 2)", dupAdmin2.Name)

	// 2. Subsite duplicate strips FeaturesConfig and enforces strict tenant isolation.
	dupSub, err := chSvc.DuplicateChannel(ctx, subCh.ID, &subID, "")
	require.NoError(t, err)
	require.Equal(t, "Sub80 DS (Copy)", dupSub.Name)
	require.Equal(t, StatusDisabled, dupSub.Status)
	require.Empty(t, dupSub.GroupIDs)
	require.Empty(t, dupSub.FeaturesConfig)
	require.NotNil(t, dupSub.SubsiteID)
	require.Equal(t, subID, *dupSub.SubsiteID)

	_, err = chSvc.DuplicateChannel(ctx, platformCh.ID, &subID, "")
	require.ErrorIs(t, err, ErrChannelNotFound)
	_, err = chSvc.DuplicateChannel(ctx, otherSubCh.ID, &subID, "")
	require.ErrorIs(t, err, ErrChannelNotFound)

	// 3. BatchForSubsite enables/disables/deletes owned channels only; cross-tenant channels fail without mutation.
	batchRes, err := chSvc.BatchForSubsite(ctx, subID, []int64{dupSub.ID, otherSubCh.ID}, "enable")
	require.NoError(t, err)
	require.Equal(t, 1, batchRes.SuccessCount)
	require.Equal(t, 1, batchRes.FailedCount)
	require.Equal(t, StatusActive, chRepo.channels[dupSub.ID].Status)

	batchRes, err = chSvc.BatchForSubsite(ctx, subID, []int64{dupSub.ID, otherSubCh.ID}, "disable")
	require.NoError(t, err)
	require.Equal(t, 1, batchRes.SuccessCount)
	require.Equal(t, StatusDisabled, chRepo.channels[dupSub.ID].Status)
	require.Equal(t, StatusActive, chRepo.channels[otherSubCh.ID].Status)

	batchRes, err = chSvc.BatchForSubsite(ctx, subID, []int64{dupSub.ID, otherSubCh.ID}, "delete")
	require.NoError(t, err)
	require.Equal(t, 1, batchRes.SuccessCount)
	require.Equal(t, 1, batchRes.FailedCount)
	_, dupExists := chRepo.channels[dupSub.ID]
	require.False(t, dupExists)
	_, otherExists := chRepo.channels[otherSubCh.ID]
	require.True(t, otherExists)
}

type concurrentChannelEditRepo struct {
	*m2ScopedChannelRepo
	onAfterGetByIDForScope func(id int64)
	updateCalls            int
}

func (r *concurrentChannelEditRepo) GetByIDForScope(ctx context.Context, id int64, subsiteID *int64) (*Channel, error) {
	ch, err := r.m2ScopedChannelRepo.GetByIDForScope(ctx, id, subsiteID)
	if err == nil && r.onAfterGetByIDForScope != nil {
		r.onAfterGetByIDForScope(id)
	}
	return ch, err
}

func (r *concurrentChannelEditRepo) Update(ctx context.Context, ch *Channel) error {
	r.updateCalls++
	return r.m2ScopedChannelRepo.Update(ctx, ch)
}

func TestSubsiteWaveA_BatchForSubsitePreservesConcurrentEdits(t *testing.T) {
	ctx := context.Background()
	subID := int64(82)
	baseRepo := newM2ScopedChannelRepo()
	inPriceOld := 0.000001
	inPriceNew := 0.000009
	ch := &Channel{
		SubsiteID:          &subID,
		Name:               "Original Name",
		Description:        "Original Desc",
		Status:             StatusDisabled,
		BillingModelSource: BillingModelSourceRequested,
		GroupIDs:           []int64{801},
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformDeepseek, Models: []string{"deepseek-chat"}, BillingMode: BillingModeToken, InputPrice: &inPriceOld},
		},
		ModelMapping: map[string]map[string]string{
			PlatformDeepseek: {"alias-old": "deepseek-chat"},
		},
	}
	require.NoError(t, baseRepo.Create(ctx, ch))

	repo := &concurrentChannelEditRepo{
		m2ScopedChannelRepo: baseRepo,
		onAfterGetByIDForScope: func(id int64) {
			// Simulate another editor concurrently saving updated config & pricing before status update runs.
			stored := baseRepo.channels[id]
			stored.Name = "Concurrently Edited Name"
			stored.Description = "Concurrently Edited Desc"
			stored.GroupIDs = []int64{801, 802}
			stored.ModelPricing = []ChannelModelPricing{
				{Platform: PlatformDeepseek, Models: []string{"deepseek-chat"}, BillingMode: BillingModeToken, InputPrice: &inPriceNew},
			}
			stored.ModelMapping = map[string]map[string]string{
				PlatformDeepseek: {"alias-new": "deepseek-reasoner"},
			}
		},
	}
	chSvc := NewChannelService(repo, nil, nil, nil, nil)

	res, err := chSvc.BatchForSubsite(ctx, subID, []int64{ch.ID}, "enable")
	require.NoError(t, err)
	require.Equal(t, 1, res.SuccessCount)
	require.Zero(t, repo.updateCalls, "BatchForSubsite enable must not invoke full-snapshot Update")
	afterEnable := baseRepo.channels[ch.ID]
	require.Equal(t, StatusActive, afterEnable.Status)
	require.Equal(t, "Concurrently Edited Name", afterEnable.Name)
	require.Equal(t, "Concurrently Edited Desc", afterEnable.Description)
	require.Equal(t, []int64{801, 802}, afterEnable.GroupIDs)
	require.Len(t, afterEnable.ModelPricing, 1)
	require.Equal(t, inPriceNew, *afterEnable.ModelPricing[0].InputPrice)
	require.Equal(t, "deepseek-reasoner", afterEnable.ModelMapping[PlatformDeepseek]["alias-new"])

	// Disable must also preserve concurrent edits and never call full Update.
	repo.onAfterGetByIDForScope = func(id int64) {
		baseRepo.channels[id].Name = "Edited Again During Disable"
	}
	res, err = chSvc.BatchForSubsite(ctx, subID, []int64{ch.ID}, "disable")
	require.NoError(t, err)
	require.Equal(t, 1, res.SuccessCount)
	require.Zero(t, repo.updateCalls, "BatchForSubsite disable must not invoke full-snapshot Update")
	require.Equal(t, StatusDisabled, baseRepo.channels[ch.ID].Status)
	require.Equal(t, "Edited Again During Disable", baseRepo.channels[ch.ID].Name)
}

func TestSubsiteWaveA_BatchForSubsiteEnableValidatesRestrictionConfig(t *testing.T) {
	ctx := context.Background()
	subID := int64(83)
	repo := newM2ScopedChannelRepo()

	// Disabled restricted channel with zero pricing and domestic default disabled must fail batch enable.
	invalidCh := &Channel{
		SubsiteID:                     &subID,
		Name:                          "Restricted Empty",
		Status:                        StatusDisabled,
		RestrictModels:                true,
		DomesticDefaultPricingEnabled: false,
		GroupIDs:                      []int64{830},
	}
	require.NoError(t, repo.Create(ctx, invalidCh))

	// Disabled restricted channel with domestic default pricing enabled may be enabled.
	validCh := &Channel{
		SubsiteID:                     &subID,
		Name:                          "Restricted Domestic Default",
		Status:                        StatusDisabled,
		RestrictModels:                true,
		DomesticDefaultPricingEnabled: true,
		GroupIDs:                      []int64{831},
	}
	require.NoError(t, repo.Create(ctx, validCh))

	chSvc := NewChannelService(repo, nil, nil, nil, nil)
	res, err := chSvc.BatchForSubsite(ctx, subID, []int64{invalidCh.ID, validCh.ID}, "enable")
	require.NoError(t, err)
	require.Equal(t, 1, res.SuccessCount)
	require.Equal(t, 1, res.FailedCount)
	require.Equal(t, []int64{validCh.ID}, res.SuccessIDs)
	require.Equal(t, []int64{invalidCh.ID}, res.FailedIDs)
	require.Equal(t, StatusDisabled, repo.channels[invalidCh.ID].Status)
	require.Equal(t, StatusActive, repo.channels[validCh.ID].Status)
	require.Contains(t, res.Results[0].Error, "restrict_models")
}

func TestSubsiteWaveA_PricingSnapshotSelfOperatedErrorPreservesPlatformPolicy(t *testing.T) {
	ctx := context.Background()
	subID := int64(90)
	memberID := int64(901)
	enabledDistGroupID := int64(910)
	disabledDistGroupID := int64(911)
	selfGroupID := int64(920)
	floor := 1.2

	subRepo := newWaveASubsiteRepo()
	subRepo.subsites[subID] = &Subsite{ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive, SiteName: "Sub90"}
	subRepo.userSubsite[memberID] = &subID
	subRepo.distGroups = []SubsiteDistributableGroup{
		{ID: enabledDistGroupID, Name: "Platform Enabled", Platform: PlatformAnthropic, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floor},
		{ID: disabledDistGroupID, Name: "Platform Disabled", Platform: PlatformAnthropic, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floor},
	}
	subRepo.groupConfigs = []SubsiteGroupConfig{
		{SubsiteID: subID, GroupID: enabledDistGroupID, Enabled: true, DisplayName: "Retail Claude", RateMultiplier: 1.6},
		{SubsiteID: subID, GroupID: disabledDistGroupID, Enabled: false, DisplayName: "Hidden Claude", RateMultiplier: 1.6},
	}
	subRepo.userRates = []SubsiteUserGroupRate{
		{SubsiteID: subID, UserID: memberID, GroupID: enabledDistGroupID, RateMultiplier: 1.45},
		{SubsiteID: subID, UserID: memberID, GroupID: selfGroupID, RateMultiplier: 0.4},
	}
	subRepo.selfGroupIDs = []int64{selfGroupID}
	subRepo.selfGroupIDsErr = errors.New("transient self-operated groups query error")

	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	member := &User{ID: memberID, SubsiteID: &subID, Status: StatusActive}
	enabledGrp := &Group{ID: enabledDistGroupID, Name: "Platform Enabled", Platform: PlatformAnthropic, RateMultiplier: 1.0, Status: StatusActive, SubsiteDistributable: true}
	disabledGrp := &Group{ID: disabledDistGroupID, Name: "Platform Disabled", Platform: PlatformAnthropic, RateMultiplier: 1.0, Status: StatusActive, SubsiteDistributable: true}

	// Platform-group policy and pricing MUST remain intact even when self-operated group lookup errors.
	require.True(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, member, enabledGrp))
	require.False(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, member, disabledGrp), "disabled platform group must stay denied")
	rateRes := subSvc.ResolveSubsiteRate(ctx, member, enabledGrp, memberID, enabledDistGroupID, 1.0)
	require.True(t, rateRes.Applied)
	require.Equal(t, 1.45, rateRes.EffectiveRate)
	overlaid := subSvc.OverlaySubsiteGroupForUser(ctx, member, *enabledGrp)
	require.Equal(t, "Retail Claude", overlaid.Name)
	require.Equal(t, 1.45, overlaid.RateMultiplier)

	// Once the transient error clears, partial snapshot was not cached so self-operated group projection heals automatically.
	subRepo.selfGroupIDsErr = nil
	proj := subSvc.ProjectSubsiteGroupForUser(ctx, memberID, &subID, selfGroupID, "Self DS", "", 0.8)
	require.True(t, proj.Applied)
	require.Equal(t, 0.4, proj.EffectiveRate)
}

type failingBatchAccountRepo struct {
	*m2ProbeConsoleAccountRepo
	bindErr     error
	updateErr   error
	updateCalls int
}

func (r *failingBatchAccountRepo) BindGroups(ctx context.Context, accountID int64, groupIDs []int64) error {
	if r.bindErr != nil {
		return r.bindErr
	}
	return r.m2ProbeConsoleAccountRepo.BindGroups(ctx, accountID, groupIDs)
}

func (r *failingBatchAccountRepo) Update(ctx context.Context, account *Account) error {
	r.updateCalls++
	if r.updateErr != nil {
		return r.updateErr
	}
	return r.m2ProbeConsoleAccountRepo.Update(ctx, account)
}

func (r *failingBatchAccountRepo) UpdateWithAccountBillingSettings(ctx context.Context, account *Account, probeEnabled *bool, rateSyncEnabled *bool, rateMultiplier *float64) error {
	r.updateCalls++
	if r.updateErr != nil {
		return r.updateErr
	}
	return r.m2ProbeConsoleAccountRepo.UpdateWithAccountBillingSettings(ctx, account, probeEnabled, rateSyncEnabled, rateMultiplier)
}

func TestSubsiteWaveA_BatchUpdateOwnerSelfOperatedAccounts_GroupBindingSafety(t *testing.T) {
	ctx := context.Background()
	subID := int64(95)
	subsite := &Subsite{ID: subID, OwnerUserID: 950, Status: SubsiteStatusActive, SiteName: "Sub95"}
	subRepo := newWaveASubsiteRepo()
	subRepo.subsites[subID] = subsite
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	baseAccRepo := newM2ProbeConsoleAccountRepo()
	rate1 := 1.0
	baseAccRepo.accounts[101] = &Account{
		ID: 101, SubsiteID: &subID, Name: "Acc101", Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 10, RateMultiplier: &rate1,
		GroupIDs: []int64{301},
	}
	accRepo := &failingBatchAccountRepo{m2ProbeConsoleAccountRepo: baseAccRepo}
	grpRepo := &r1r2GroupRepo{
		groups: map[int64]*Group{
			301: {ID: 301, SubsiteID: &subID, Name: "DS-1", Platform: PlatformDeepseek, Status: StatusActive},
			302: {ID: 302, SubsiteID: &subID, Name: "DS-2", Platform: PlatformDeepseek, Status: StatusActive},
			303: {ID: 303, SubsiteID: &subID, Name: "OAI-1", Platform: PlatformOpenAI, Status: StatusActive},
		},
		groupAccts: make(map[int64][]int64),
	}
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	// 1. Mixed-platform group_ids rejected upfront before touching any account.
	mixed := []int64{301, 303}
	newRate := 0.5
	_, err := consoleSvc.BatchUpdateOwnerSelfOperatedAccounts(ctx, subsite, []int64{101}, SubsiteSelfOperatedAccountBatchUpdateFields{
		RateMultiplier: &newRate,
		GroupIDs:       &mixed,
	})
	require.Error(t, err)
	require.Equal(t, "SELF_OPERATED_PLATFORM_MISMATCH", infraerrors.FromError(err).Reason)
	require.Zero(t, accRepo.updateCalls)
	require.Equal(t, 1.0, *baseAccRepo.accounts[101].RateMultiplier)

	// 2. If BindGroups fails, scalar/schedulable updates MUST NOT be written.
	accRepo.bindErr = errors.New("group binding rejected")
	targetGroups := []int64{302}
	schedFalse := false
	res, err := consoleSvc.BatchUpdateOwnerSelfOperatedAccounts(ctx, subsite, []int64{101}, SubsiteSelfOperatedAccountBatchUpdateFields{
		RateMultiplier: &newRate,
		Schedulable:    &schedFalse,
		GroupIDs:       &targetGroups,
	})
	require.NoError(t, err)
	require.Equal(t, 0, res.SuccessCount)
	require.Equal(t, 1, res.FailedCount)
	require.Zero(t, accRepo.updateCalls, "scalar Update must not run when BindGroups fails")
	require.Equal(t, 1.0, *baseAccRepo.accounts[101].RateMultiplier)
	require.True(t, baseAccRepo.accounts[101].Schedulable)
	require.Equal(t, []int64{301}, baseAccRepo.accounts[101].GroupIDs)

	// 3. If Update fails after BindGroups succeeds, previous group bindings are rolled back.
	accRepo.bindErr = nil
	accRepo.updateErr = errors.New("db write failed")
	res, err = consoleSvc.BatchUpdateOwnerSelfOperatedAccounts(ctx, subsite, []int64{101}, SubsiteSelfOperatedAccountBatchUpdateFields{
		RateMultiplier: &newRate,
		GroupIDs:       &targetGroups,
	})
	require.NoError(t, err)
	require.Equal(t, 0, res.SuccessCount)
	require.Equal(t, 1, res.FailedCount)
	require.Equal(t, []int64{301}, baseAccRepo.accounts[101].GroupIDs, "group bindings must roll back when scalar Update fails")

	// 4. Group-only batch_update skips unnecessary full-row Update.
	accRepo.updateErr = nil
	accRepo.updateCalls = 0
	res, err = consoleSvc.BatchUpdateOwnerSelfOperatedAccounts(ctx, subsite, []int64{101}, SubsiteSelfOperatedAccountBatchUpdateFields{
		GroupIDs: &targetGroups,
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.SuccessCount)
	require.Zero(t, accRepo.updateCalls, "group-only batch_update should not invoke scalar Update")
	require.Equal(t, []int64{302}, baseAccRepo.accounts[101].GroupIDs)
}
