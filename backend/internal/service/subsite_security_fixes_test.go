//go:build unit

package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// 1. N-2: Multi-partial refund commission reversal (2x50% and 4x25% sum to 100% of earned spread)
type n2PartialRefundSubsiteRepo struct {
	SubsiteRepository
	remainingSpread decimal.Decimal
	reversedTotal   decimal.Decimal
	callCount       int
}

func (r *n2PartialRefundSubsiteRepo) SumUserEarnedSpreadSince(_ context.Context, _ int64, _ int64, _ time.Time) (decimal.Decimal, error) {
	return r.remainingSpread, nil
}

func (r *n2PartialRefundSubsiteRepo) ReverseCommissionForUserOrderAtomic(
	_ context.Context,
	_ int64,
	_ int64,
	_ int64,
	maxReverse decimal.Decimal,
	_ time.Time,
	_, _ string,
) (decimal.Decimal, error) {
	r.callCount++
	rev := decimal.Min(r.remainingSpread, maxReverse).Truncate(8)
	r.remainingSpread = r.remainingSpread.Sub(rev).Truncate(8)
	r.reversedTotal = r.reversedTotal.Add(rev).Truncate(8)
	return rev, nil
}

func TestSubsiteSecurity_N2_MultiPartialRefundReverses100Percent(t *testing.T) {
	ctx := context.Background()
	subID := int64(88)
	orderCreated := time.Now().UTC().Add(-time.Hour)

	t.Run("2x50_percent_partial_refunds_reverse_full_spread", func(t *testing.T) {
		repo := &n2PartialRefundSubsiteRepo{remainingSpread: decimal.NewFromInt(10)}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		paySvc := &PaymentService{subsiteService: subSvc}

		// Refund #1: $50 of $100 (prior refunded = 0) -> ratio = 50/100 = 0.5 -> reverses $5
		paySvc.reverseSubsiteCommissionForRefund(ctx, &RefundPlan{
			OrderID: 1001,
			Order: &dbent.PaymentOrder{
				ID:        1001,
				UserID:    501,
				SubsiteID: &subID,
				Amount:    100,
				CreatedAt: orderCreated,
			},
			RefundAmount:        50,
			PriorRefundedAmount: 0,
			RefundEventID:       "ev-1",
		})
		require.Equal(t, "5", repo.reversedTotal.String())
		require.Equal(t, "5", repo.remainingSpread.String())

		// Refund #2: $50 of $100 (prior refunded = 50) -> ratio = 50/(100-50) = 1.0 -> reverses remaining $5
		paySvc.reverseSubsiteCommissionForRefund(ctx, &RefundPlan{
			OrderID: 1001,
			Order: &dbent.PaymentOrder{
				ID:        1001,
				UserID:    501,
				SubsiteID: &subID,
				Amount:    100,
				CreatedAt: orderCreated,
			},
			RefundAmount:        50,
			PriorRefundedAmount: 50,
			RefundEventID:       "ev-2",
		})
		require.Equal(t, "10", repo.reversedTotal.String())
		require.True(t, repo.remainingSpread.IsZero())
		require.Equal(t, 2, repo.callCount)
	})

	t.Run("4x25_percent_partial_refunds_reverse_full_spread", func(t *testing.T) {
		repo := &n2PartialRefundSubsiteRepo{remainingSpread: decimal.NewFromInt(12)}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		paySvc := &PaymentService{subsiteService: subSvc}

		for i := 0; i < 4; i++ {
			paySvc.reverseSubsiteCommissionForRefund(ctx, &RefundPlan{
				OrderID: 1002,
				Order: &dbent.PaymentOrder{
					ID:        1002,
					UserID:    502,
					SubsiteID: &subID,
					Amount:    100,
					CreatedAt: orderCreated,
				},
				RefundAmount:        25,
				PriorRefundedAmount: float64(i * 25),
				RefundEventID:       "ev-4x-" + string(rune('a'+i)),
			})
		}
		require.Equal(t, "12", repo.reversedTotal.String())
		require.True(t, repo.remainingSpread.IsZero())
		require.Equal(t, 4, repo.callCount)
	})
}

// 2. N-3 + N-4 + N-6: Authoritative distGroups, disabled group blocking L2 spread,
// and owner-managed AllowedGroups unable to bypass subsite_distributable=false or gCfg.Enabled=false.
func TestSubsiteSecurity_N3_N4_N6_GroupAuthorizationAndRateConsistency(t *testing.T) {
	ctx := context.Background()
	subID := int64(22)
	floor12 := 1.2
	floor15 := 1.5

	repo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			// Group 10 is distributable with live floor=1.5
			{ID: 10, Name: "G10", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floor15},
			// Group 11 is NOT in distGroups (revoked by platform admin)
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {
				// Group 10 is DISABLED on subsite, even though user has L2 override below!
				{SubsiteID: subID, GroupID: 10, Enabled: false, RateMultiplier: 2.5},
				// Group 11 was previously enabled on subsite before platform revoked distributable
				{SubsiteID: subID, GroupID: 11, Enabled: true, RateMultiplier: 2.0},
			},
		},
		userRates: map[int64][]SubsiteUserGroupRate{
			subID: {
				{SubsiteID: subID, UserID: 700, GroupID: 10, RateMultiplier: 2.8},
			},
		},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)

	// N-6: Disabled group 10 MUST NOT apply L2 userRates (2.8) and MUST NOT accrue spread!
	staleGroup10 := &Group{ID: 10, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floor12}
	subUser := &User{ID: 700, SubsiteID: &subID, AllowedGroups: []int64{10, 11, 12}, RestrictPublicGroups: true}
	res10 := subSvc.ResolveSubsiteRate(ctx, subUser, staleGroup10, 700, 10, 1.0)
	require.True(t, res10.Applied)
	require.InDelta(t, 1.5, res10.FloorRate, 1e-9, "N-4: live distGroups floor 1.5 MUST override stale snapshot 1.2")
	require.InDelta(t, 1.5, res10.EffectiveRate, 1e-9, "N-6: disabled group MUST fall back to floor rate, ignoring L2 userRates")
	require.False(t, res10.EligibleForSpread, "N-6: disabled group MUST NEVER accrue spread")

	// N-4: Group 11 revoked from distGroups MUST ignore stale group.SubsiteDistributable=true
	staleGroup11 := &Group{ID: 11, RateMultiplier: 1.0, SubsiteDistributable: true}
	res11 := subSvc.ResolveSubsiteRate(ctx, subUser, staleGroup11, 700, 11, 1.0)
	require.True(t, res11.Applied)
	require.False(t, res11.EligibleForSpread)
	require.InDelta(t, 1.0, res11.EffectiveRate, 1e-9)

	// N-3: Owner-managed AllowedGroups MUST NOT bypass disabled group 10 or non-distributable group 11
	require.False(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, subUser, staleGroup10), "N-3: disabled gCfg denies even when in AllowedGroups")
	require.False(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, subUser, staleGroup11), "N-3/N-4: revoked distributable denies even when in AllowedGroups")

	// Direct platform-admin exclusive grant (group 12 not in subsite_group_configs, IsExclusive=true) IS preserved
	adminExclusive12 := &Group{ID: 12, RateMultiplier: 1.0, IsExclusive: true, SubsiteDistributable: false}
	require.True(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, subUser, adminExclusive12))

	// Non-exclusive non-distributable group 13 on restricted subsite user MUST be denied even if in AllowedGroups
	nonDistPublic13 := &Group{ID: 13, RateMultiplier: 1.0, IsExclusive: false, SubsiteDistributable: false}
	subUser.AllowedGroups = append(subUser.AllowedGroups, 13)
	require.False(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, subUser, nonDistPublic13))
}

// 3. N-5 & B-4: Regular users MUST NOT reactivate or regenerate StatusAPIKeyDisabled keys.
type n5APIKeyRepoStub struct {
	APIKeyRepository
	keys map[int64]*APIKey
}

func (r *n5APIKeyRepoStub) GetByID(_ context.Context, id int64) (*APIKey, error) {
	if k, ok := r.keys[id]; ok {
		cp := *k
		return &cp, nil
	}
	return nil, ErrAPIKeyNotFound
}

func (r *n5APIKeyRepoStub) ExistsByKey(_ context.Context, _ string) (bool, error) { return false, nil }

func (r *n5APIKeyRepoStub) Update(_ context.Context, k *APIKey, _ APIKeyUpdateFields) error {
	cp := *k
	r.keys[k.ID] = &cp
	return nil
}

func TestSubsiteSecurity_N5_B4_CannotReactivateOrRegenerateDisabledAPIKey(t *testing.T) {
	ctx := context.Background()
	repo := &n5APIKeyRepoStub{
		keys: map[int64]*APIKey{
			1: {ID: 1, UserID: 42, Name: "owner-disabled", Key: "test-key-n5-disabled-1", Status: StatusAPIKeyDisabled},
			2: {ID: 2, UserID: 42, Name: "user-paused", Key: "test-key-n5-inactive-2", Status: StatusAPIKeyInactive},
		},
	}
	svc := NewAPIKeyService(repo, nil, nil, nil, nil, nil, &config.Config{})

	active := StatusActive
	inactive := StatusAPIKeyInactive

	// Changing disabled -> active MUST be forbidden with API_KEY_DISABLED_BY_ADMIN
	_, err := svc.Update(ctx, 1, 42, UpdateAPIKeyRequest{Status: &active})
	require.ErrorIs(t, err, ErrAPIKeyDisabledByAdmin)

	// Changing disabled -> inactive MUST also be forbidden (otherwise user could flip disabled->inactive->active)
	_, err = svc.Update(ctx, 1, 42, UpdateAPIKeyRequest{Status: &inactive})
	require.ErrorIs(t, err, ErrAPIKeyDisabledByAdmin)

	// RegenerateKey on disabled key MUST be forbidden
	_, err = svc.Update(ctx, 1, 42, UpdateAPIKeyRequest{RegenerateKey: true})
	require.ErrorIs(t, err, ErrAPIKeyDisabledByAdmin)
	require.Equal(t, StatusAPIKeyDisabled, repo.keys[1].Status)

	// User-paused/risk-disabled key (StatusAPIKeyInactive) STILL allows self-service reactivation & rotation
	updated, err := svc.Update(ctx, 2, 42, UpdateAPIKeyRequest{RegenerateKey: true})
	require.NoError(t, err)
	require.Equal(t, StatusActive, updated.Status)
}

// 4. H-6: apiKeyRouteIterator skips route groups disallowed by subsite policy.
func TestSubsiteSecurity_H6_RouteIteratorRejectsDisallowedSubsiteGroup(t *testing.T) {
	ctx := context.Background()
	subID := int64(33)
	repo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 1, Name: "G1", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 2, Name: "G2", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {
				{SubsiteID: subID, GroupID: 1, Enabled: false, RateMultiplier: 1.5},
				{SubsiteID: subID, GroupID: 2, Enabled: true, RateMultiplier: 1.5},
			},
		},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	g1 := &Group{ID: 1, Name: "G1", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, SubsiteDistributable: true, Hydrated: true}
	g2 := &Group{ID: 2, Name: "G2", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, SubsiteDistributable: true, Hydrated: true}
	key := &APIKey{
		ID:            99,
		UserID:        800,
		GroupID:       &g1.ID,
		Group:         g1,
		RouteGroupIDs: []int64{1, 2},
		User:          &User{ID: 800, SubsiteID: &subID, Status: StatusActive},
	}

	routes := newAPIKeyRouteIterator(
		ctx, key, []int64{1, 2}, "gpt-5",
		func(_ context.Context, k *APIKey, gid int64) (*APIKey, error) {
			if gid == 1 {
				return cloneAPIKeyWithGroupID(k, g1), nil
			}
			return cloneAPIKeyWithGroupID(k, g2), nil
		},
		nil,
		func(_ context.Context, _ *int64) groupModelsCatalog { return groupModelsCatalog{passthrough: true} },
		func(_ context.Context, _ *int64, m string) (ChannelMappingResult, bool) {
			return ChannelMappingResult{MappedModel: m}, false
		},
		nil,
	)
	routes.subsiteService = subSvc

	cand, ok := routes.next()
	require.True(t, ok)
	require.Equal(t, int64(2), *cand.key.GroupID, "disabled subsite group 1 MUST be skipped in favor of allowed group 2")
	require.Equal(t, 1, routes.skipReasons[keyRouteSkipUnauthorized])
}

// 5. U-1: ClassifySubsiteCertError maps all canonical codes and legacy DB strings accurately.
func TestSubsiteSecurity_U1_ClassifySubsiteCertError(t *testing.T) {
	cases := []struct {
		raw        string
		wantCode   string
		wantStatus int
	}{
		{"", "", 0},
		{"Domain DNS is not resolved yet; verify CNAME record propagation and retry", "dns_not_resolved", 0},
		{"lookup cs.example.com: no such host (DNS)", "dns_not_resolved", 0},
		{"Domain resolved to a disallowed address", "disallowed_address", 0},
		{"Domain resolved to a disallowed address or unsafe redirect", "disallowed_address", 0},
		{"HTTPS endpoint returned a disallowed unsafe redirect", "unsafe_redirect", 0},
		{"HTTPS probe timed out; verify CNAME propagation and disable CDN proxy if needed", "timeout", 0},
		{"HTTPS connection did not present a valid TLS certificate", "no_tls_cert", 0},
		{"HTTPS certificate is not ready or invalid; wait briefly and retry", "tls_cert_not_ready", 0},
		{"HTTPS endpoint returned status 502", "http_status_error", 502},
		{"HTTPS endpoint returned status 404 Not Found", "http_status_error", 404},
		{"HTTPS endpoint returned status 504 Gateway Timeout", "http_status_error", 504},
		{"HTTPS endpoint returned status 522 Connection Timed Out", "http_status_error", 522},
		{"HTTPS endpoint returned status 525 SSL/TLS Handshake Failed", "http_status_error", 525},
		{"HTTPS connection failed; verify CNAME propagation", "connection_failed", 0},
		{"HTTPS connection failed; verify CNAME propagation and wait briefly for certificate issuance", "connection_failed", 0},
		{"HTTPS probe failed", "probe_failed", 0},
		{"something completely unexpected", "probe_failed", 0},
	}
	for _, tc := range cases {
		code, status := ClassifySubsiteCertError(tc.raw)
		require.Equal(t, tc.wantCode, code, "raw=%q", tc.raw)
		require.Equal(t, tc.wantStatus, status, "raw=%q", tc.raw)
	}

	// Round-trip every canonical sanitizeSubsiteHTTPSProbeError branch to guarantee
	// ClassifySubsiteCertError never diverges from persisted probe error strings.
	roundTripCases := []struct {
		name       string
		probeErr   error
		resp       *http.Response
		wantCode   string
		wantStatus int
	}{
		{"dns_not_resolved", urlvalidator.ErrOutboundDNSLookupFailed, nil, "dns_not_resolved", 0},
		{"unsafe_redirect", errSubsiteHTTPSRedirectBlocked, nil, "unsafe_redirect", 0},
		{"disallowed_address", urlvalidator.ErrOutboundTargetNotAllowed, nil, "disallowed_address", 0},
		{"timeout", context.DeadlineExceeded, nil, "timeout", 0},
		{"tls_cert_x509", x509.UnknownAuthorityError{}, nil, "tls_cert_not_ready", 0},
		{"tls_cert_string", errors.New("tls: internal error"), nil, "tls_cert_not_ready", 0},
		{"connection_failed", errors.New("dial tcp 198.51.100.10:443: connect: connection refused"), nil, "connection_failed", 0},
		{"no_tls_cert", nil, &http.Response{StatusCode: http.StatusOK}, "no_tls_cert", 0},
		{"http_status_error", nil, &http.Response{StatusCode: http.StatusBadGateway, TLS: &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{}}}}, "http_status_error", http.StatusBadGateway},
		{"probe_failed", nil, nil, "probe_failed", 0},
	}
	for _, tc := range roundTripCases {
		t.Run(tc.name, func(t *testing.T) {
			reason, msg := sanitizeSubsiteHTTPSProbeError(tc.probeErr, tc.resp)
			require.Equal(t, tc.wantCode, reason, "msg=%q", msg)
			gotCode, gotStatus := ClassifySubsiteCertError(msg)
			require.Equal(t, reason, gotCode, "ClassifySubsiteCertError(%q) drifted from sanitizeSubsiteHTTPSProbeError", msg)
			require.Equal(t, tc.wantStatus, gotStatus, "msg=%q", msg)
		})
	}
}

// 6. H-7 & B-6: Public settings under subsite tenant + LoginRequiredFactors passkey fallback.
type h7SettingRepoStub struct {
	SettingRepository
	values map[string]string
}

func (r *h7SettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *h7SettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

type h7PasskeyRepoStub struct {
	PasskeyRepository
	creds map[int64][]PasskeyCredentialRecord
}

func (r *h7PasskeyRepoStub) ListByUserID(_ context.Context, userID int64) ([]PasskeyCredentialRecord, error) {
	return r.creds[userID], nil
}

func TestSubsiteSecurity_H7_B6_PublicSettingsAndSubsitePasskey2FA(t *testing.T) {
	// B-6 + H-7: GetPublicSettings under active SubsiteTenant disables Passkey & Affiliate
	// and clears main-site fallback links/logo/contact/subtitle when subsite fields are empty.
	settingRepo := &h7SettingRepoStub{
		values: map[string]string{
			SettingKeySiteName:                    "Main Platform",
			SettingKeySiteSubtitle:                "Main Subtitle",
			SettingKeySiteLogo:                    "https://main.example.com/logo.png",
			SettingKeyContactInfo:                 "main@example.com",
			SettingKeyDocURL:                      "https://docs.main.example.com",
			SettingKeyHomeContent:                 "<p>Main Home</p>",
			SettingKeyCustomMenuItems:             `[{"label":"MainMenu","url":"https://main.example.com"}]`,
			SettingKeyPurchaseSubscriptionEnabled: "true",
			SettingKeyPurchaseSubscriptionURL:     "https://main.example.com/buy",
			SettingKeyBalanceLowNotifyRechargeURL: "https://main.example.com/recharge",
			SettingKeyPasskeyEnabled:              "true",
			SettingKeyTotpEnabled:                 "true",
			SettingKeyAffiliateEnabled:            "true",
		},
	}
	settingSvc := NewSettingService(settingRepo, &config.Config{
		WebAuthn: config.WebAuthnConfig{
			Enabled:       true,
			RPDisplayName: "Main Platform",
			RPID:          "main.example.com",
			RPOrigins:     []string{"https://main.example.com"},
		},
	})

	tenant := &SubsiteTenant{
		ID:           10,
		Status:       SubsiteStatusActive,
		Domain:       "sub.example.com",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "SubBrand",
		// Empty SiteSubtitle, LogoURL, ContactInfo -> MUST NOT fall back to main site values!
	}
	pub, err := settingSvc.GetPublicSettings(WithSubsiteTenant(context.Background(), tenant))
	require.NoError(t, err)
	require.Equal(t, "SubBrand", pub.SiteName)
	require.Empty(t, pub.SiteSubtitle)
	require.Empty(t, pub.SiteLogo)
	require.Empty(t, pub.ContactInfo)
	require.Empty(t, pub.DocURL)
	require.Empty(t, pub.HomeContent)
	require.Empty(t, pub.CustomMenuItems)
	require.False(t, pub.PurchaseSubscriptionEnabled)
	require.Empty(t, pub.PurchaseSubscriptionURL)
	require.False(t, pub.PasskeyEnabled)
	require.False(t, pub.AffiliateEnabled)

	// When subsite enables invite rebate AND platform affiliate switch is on, expose AffiliateEnabled=true on subsite domain.
	tenant.InviteRebateEnabled = true
	pubEnabled, err := settingSvc.GetPublicSettings(WithSubsiteTenant(context.Background(), tenant))
	require.NoError(t, err)
	require.True(t, pubEnabled.AffiliateEnabled)
	require.False(t, pubEnabled.PasskeyEnabled)

	// Platform master switch disabled still forces AffiliateEnabled=false even when subsite toggle is true.
	settingRepo.values[SettingKeyAffiliateEnabled] = "false"
	pubPlatformOff, err := settingSvc.GetPublicSettings(WithSubsiteTenant(context.Background(), tenant))
	require.NoError(t, err)
	require.False(t, pubPlatformOff.AffiliateEnabled)
	settingRepo.values[SettingKeyAffiliateEnabled] = "true"
	tenant.InviteRebateEnabled = false

	// H-7: LoginRequiredFactors
	totpSvc := NewTotpService(nil, nil, nil, settingSvc, nil, nil)
	totpSvc.SetPasskeyRepository(&h7PasskeyRepoStub{
		creds: map[int64][]PasskeyCredentialRecord{
			1: {{ID: 1, UserID: 1}}, // Subsite member: TOTP + Passkey
			2: {{ID: 2, UserID: 2}}, // Subsite member: Passkey-only
			3: {{ID: 3, UserID: 3}}, // Main-site user: TOTP + Passkey
			4: {{ID: 4, UserID: 4}}, // Platform admin: TOTP + Passkey
			5: {{ID: 5, UserID: 5}}, // Cross-subsite member: TOTP + Passkey
		},
	})
	subID := tenant.ID
	otherSubID := int64(99)
	subMemberBoth := &User{ID: 1, Role: RoleUser, SubsiteID: &subID, TotpEnabled: true}
	subMemberPasskeyOnly := &User{ID: 2, Role: RoleUser, SubsiteID: &subID, TotpEnabled: false}
	mainUserBoth := &User{ID: 3, Role: RoleUser, SubsiteID: nil, TotpEnabled: true}
	adminBoth := &User{ID: 4, Role: RoleAdmin, SubsiteID: &subID, TotpEnabled: true}
	crossSubUserBoth := &User{ID: 5, Role: RoleUser, SubsiteID: &otherSubID, TotpEnabled: true}

	// Main site: TOTP + Passkey still requires BOTH factors (main-site 2FA untouched!)
	mainFactors, err := totpSvc.LoginRequiredFactors(context.Background(), subMemberBoth)
	require.NoError(t, err)
	require.Equal(t, []Factor{FactorTOTP, FactorPasskey}, mainFactors)

	// Active subsite: ONLY a non-admin member of THIS subsite drops unusable Passkey and requires TOTP.
	subCtx := WithSubsiteTenant(context.Background(), tenant)
	subBothFactors, err := totpSvc.LoginRequiredFactors(subCtx, subMemberBoth)
	require.NoError(t, err)
	require.Equal(t, []Factor{FactorTOTP}, subBothFactors)

	// Active subsite: Passkey-only subsite member still requires Passkey (fail-closed, never downgraded!).
	subOnlyFactors, err := totpSvc.LoginRequiredFactors(subCtx, subMemberPasskeyOnly)
	require.NoError(t, err)
	require.Equal(t, []Factor{FactorPasskey}, subOnlyFactors)

	// Active subsite: main-site user MUST NOT be downgraded from TOTP+Passkey!
	mainOnSubFactors, err := totpSvc.LoginRequiredFactors(subCtx, mainUserBoth)
	require.NoError(t, err)
	require.Equal(t, []Factor{FactorTOTP, FactorPasskey}, mainOnSubFactors)

	// Active subsite: platform admin MUST NOT be downgraded from TOTP+Passkey (even if admin has subsite_id)!
	adminOnSubFactors, err := totpSvc.LoginRequiredFactors(subCtx, adminBoth)
	require.NoError(t, err)
	require.Equal(t, []Factor{FactorTOTP, FactorPasskey}, adminOnSubFactors)

	// Active subsite: user belonging to a DIFFERENT subsite MUST NOT be downgraded from TOTP+Passkey!
	crossSubFactors, err := totpSvc.LoginRequiredFactors(subCtx, crossSubUserBoth)
	require.NoError(t, err)
	require.Equal(t, []Factor{FactorTOTP, FactorPasskey}, crossSubFactors)
}

// 7. N-8: rewriteURLOriginForSubsiteCandidates matches BOTH FrontendURL and APIBaseURL origins.
func TestSubsiteSecurity_N8_EmailURLRewriteMatchesBothFrontendAndAPIBase(t *testing.T) {
	candidates := []string{"https://app.main.example.com", "https://api.main.example.com"}

	require.Equal(t,
		"https://sub.example.com/recharge?tab=1",
		rewriteURLOriginForSubsiteCandidates("https://app.main.example.com/recharge?tab=1", candidates, "https://sub.example.com"),
	)
	require.Equal(t,
		"https://sub.example.com/v1/monitor",
		rewriteURLOriginForSubsiteCandidates("https://api.main.example.com/v1/monitor", candidates, "https://sub.example.com"),
	)
	// External unrelated URL MUST NOT be rewritten.
	require.Equal(t,
		"https://external.other.com/docs",
		rewriteURLOriginForSubsiteCandidates("https://external.other.com/docs", candidates, "https://sub.example.com"),
	)
}

// 8. H-4 / M-4: GroupWatchService suppresses wholesale rate_multiplier alerts for subsite users,
// overlays DisplayName, and rewrites /monitor URL origin.
type gwSubsiteRepoStub struct {
	advSubsiteRepo
}

func (r *gwSubsiteRepoStub) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	if subsiteID == 66 {
		return "watch.sub.example.com", nil
	}
	return "", ErrSubsiteDomainNotFound
}

func TestSubsiteSecurity_H4_M4_GroupWatchSuppressesWholesaleAndOverlaysSubsiteName(t *testing.T) {
	ctx := context.Background()
	subID := int64(66)
	gid := int64(77)

	gwRepo := newMemoryGroupWatchRepo()
	gwRepo.subscribers[gid] = []GroupWatchSubscriber{
		{UserID: 10, Email: "main@example.com", Username: "mainuser", Role: "user"},
		{UserID: 20, Email: "sub@example.com", Username: "subuser", Role: "user"},
	}
	authz := &stubGroupWatchAuthorizer{
		byUser: map[int64][]Group{
			10: {{ID: gid, Name: "Platform Raw Group"}},
			20: {{ID: gid, Name: "Subsite VIP Alias", OriginalName: "Platform Raw Group"}},
		},
	}
	subRepo := &gwSubsiteRepoStub{
		advSubsiteRepo: advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, SiteName: "WatchSub", MaxMarkupRatio: 3.0},
			},
			distGroups: []SubsiteDistributableGroup{
				{ID: gid, Name: "Platform Raw Group", RateMultiplier: 1.0, SubsiteDistributable: true},
			},
			groupConfigs: map[int64][]SubsiteGroupConfig{
				subID: {{SubsiteID: subID, GroupID: gid, Enabled: true, DisplayName: "Subsite VIP Alias", RateMultiplier: 2.0}},
			},
			userSubsite: map[int64]*int64{
				10: nil,
				20: &subID,
			},
		},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	svc := NewGroupWatchService(gwRepo, nil, authz, nil, nil)
	svc.SetSubsiteService(subSvc)
	svc.syncDispatch = true

	// Case A: Wholesale rate_multiplier-only change -> delivered to main user 10, SUPPRESSED for subsite user 20!
	before := GroupPricingSnapshot{ID: gid, Name: "Platform Raw Group", Platform: PlatformAnthropic, RateMultiplier: 1.0}
	afterWholesaleOnly := before
	afterWholesaleOnly.RateMultiplier = 1.25
	svc.NotifyGroupPriceChanged(ctx, before, afterWholesaleOnly)

	var user10Notifs, user20Notifs []UserGroupWatchNotification
	for _, n := range gwRepo.notifications {
		if n.UserID == 10 {
			user10Notifs = append(user10Notifs, n)
		} else if n.UserID == 20 {
			user20Notifs = append(user20Notifs, n)
		}
	}
	require.Len(t, user10Notifs, 1, "main-site subscriber must receive base rate alert")
	require.Empty(t, user20Notifs, "subsite subscriber MUST NOT receive raw platform wholesale rate change")

	// Case B: Mixed change (rate_multiplier + peak_rate_enabled) -> subsite user gets ONLY peak change
	// with subsite DisplayName and ZERO wholesale old_rate/new_rate metadata!
	afterMixed := before
	afterMixed.RateMultiplier = 1.35
	afterMixed.PeakRateEnabled = true
	afterMixed.PeakStart = "20:00"
	afterMixed.PeakEnd = "23:00"
	afterMixed.PeakRateMultiplier = 1.5
	afterMixed.UpdatedAt = time.Now().UTC().Add(time.Minute)
	svc.NotifyGroupPriceChanged(ctx, before, afterMixed)

	user20Notifs = nil
	for _, n := range gwRepo.notifications {
		if n.UserID == 20 {
			user20Notifs = append(user20Notifs, n)
		}
	}
	require.Len(t, user20Notifs, 1)
	require.Contains(t, user20Notifs[0].Title, "Subsite VIP Alias")
	require.NotContains(t, user20Notifs[0].Title, "Platform Raw Group")
	require.NotContains(t, user20Notifs[0].Content, "1.35")
	require.NotContains(t, user20Notifs[0].Metadata, "old_rate")
	require.NotContains(t, user20Notifs[0].Metadata, "new_rate")

	// Verify /monitor URL rewrite for subsite user
	_, subURL, ok, custErr := svc.customizeEventForSubsiteSubscriber(ctx, 20, groupWatchDispatchEvent{
		GroupID:   gid,
		GroupName: "Platform Raw Group",
		EventType: GroupWatchEventStatusBlack,
		Title:     "分组不可用（黑）：Platform Raw Group",
	}, "https://main.example.com/monitor")
	require.NoError(t, custErr)
	require.True(t, ok)
	require.Equal(t, "https://watch.sub.example.com/monitor", subURL)

	// Lookup error MUST fail closed: suppress persistence & delivery and return false (retryable)
	// so unfiltered wholesale pricing metadata never leaks to subsite subscribers.
	failSubRepo := &failingSubsiteLookupRepo{}
	failSubSvc := NewSubsiteService(failSubRepo, nil, nil, nil, nil, nil)
	failGWRepo := newMemoryGroupWatchRepo()
	failGWRepo.subscribers[gid] = []GroupWatchSubscriber{
		{UserID: 20, Role: RoleUser, Email: "subuser@example.com"},
	}
	failGWSvc := NewGroupWatchService(failGWRepo, nil, authz, nil, nil)
	failGWSvc.SetSubsiteService(failSubSvc)
	failGWSvc.syncDispatch = true
	delivered := failGWSvc.deliverEventToSubscribers(ctx, groupWatchDispatchEvent{
		GroupID:   gid,
		GroupName: "Platform Raw Group",
		EventType: GroupWatchEventPriceChanged,
		Title:     "分组改价：Platform Raw Group",
		Content:   "基础倍率从 1x 调整为 1.35x",
		Metadata:  map[string]string{"old_rate": "1", "new_rate": "1.35"},
		Changes:   []GroupPriceChangeItem{{Field: "rate_multiplier", Summary: "基础倍率 1x -> 1.35x"}},
	})
	require.False(t, delivered, "lookup error must defer delivery for retry")
	require.Empty(t, failGWRepo.notifications, "lookup error must not persist unfiltered wholesale notification")
}

type failingSubsiteLookupRepo struct {
	advSubsiteRepo
}

func (r *failingSubsiteLookupRepo) GetUserSubsiteID(_ context.Context, _ int64) (*int64, error) {
	return nil, errors.New("db timeout")
}

// 9. H-5 + H-3 + N-10 + M-5: DeleteDomain ban bypass, owner membership detachment,
// subscription group rejection + auth cache invalidation, and numeric bounds.
type h5DistUpdateCall struct {
	groupID       int64
	distributable bool
}

type h5SubsiteRepoStub struct {
	advSubsiteRepo
	deletedDomains   []int64
	clearedUsers     []int64
	allGroups        []SubsiteDistributableGroup
	singleDistCalls  []h5DistUpdateCall
	batchDistCalls   [][]SubsiteDistributableGroupBatchUpdateItem
	revokeUsersByGrp map[int64][]int64
}

func (r *h5SubsiteRepoStub) GetDomainByID(_ context.Context, id int64) (*SubsiteDomain, error) {
	for _, d := range r.domains {
		if d.ID == id {
			cp := *d
			return &cp, nil
		}
	}
	return nil, ErrSubsiteDomainNotFound
}

func (r *h5SubsiteRepoStub) DeleteDomain(_ context.Context, _ int64, domainID int64) error {
	r.deletedDomains = append(r.deletedDomains, domainID)
	return nil
}

func (r *h5SubsiteRepoStub) ClearUserSubsiteID(_ context.Context, userID int64) error {
	r.clearedUsers = append(r.clearedUsers, userID)
	return nil
}

func (r *h5SubsiteRepoStub) ListAllGroupsForSubsiteAdmin(_ context.Context) ([]SubsiteDistributableGroup, error) {
	out := make([]SubsiteDistributableGroup, 0, len(r.allGroups))
	for _, g := range r.allGroups {
		if strings.EqualFold(g.SubscriptionType, SubscriptionTypeSubscription) && !g.SubsiteDistributable {
			continue
		}
		out = append(out, g)
	}
	return out, nil
}

func (r *h5SubsiteRepoStub) applyDistUpdate(groupID int64, dist bool, minRate *float64) []int64 {
	var revoked []int64
	for i := range r.allGroups {
		if r.allGroups[i].ID == groupID {
			if r.allGroups[i].SubsiteDistributable && !dist {
				revoked = append(revoked, r.revokeUsersByGrp[groupID]...)
			}
			r.allGroups[i].SubsiteDistributable = dist
			r.allGroups[i].SubsiteMinRateMultiplier = minRate
			r.allGroups[i].FloorRateMultiplier = ComputeSubsiteFloorRate(r.allGroups[i].RateMultiplier, minRate)
		}
	}
	return revoked
}

func (r *h5SubsiteRepoStub) UpdateGroupSubsiteDistribution(_ context.Context, groupID int64, dist bool, minRate *float64) error {
	r.singleDistCalls = append(r.singleDistCalls, h5DistUpdateCall{groupID: groupID, distributable: dist})
	r.applyDistUpdate(groupID, dist, minRate)
	return nil
}

func (r *h5SubsiteRepoStub) UpdateGroupSubsiteDistributionWithRevoke(_ context.Context, groupID int64, dist bool, minRate *float64) ([]int64, error) {
	r.singleDistCalls = append(r.singleDistCalls, h5DistUpdateCall{groupID: groupID, distributable: dist})
	return r.applyDistUpdate(groupID, dist, minRate), nil
}

func (r *h5SubsiteRepoStub) BatchUpdateGroupSubsiteDistributionWithRevoke(_ context.Context, items []SubsiteDistributableGroupBatchUpdateItem) ([]int64, error) {
	cp := append([]SubsiteDistributableGroupBatchUpdateItem(nil), items...)
	r.batchDistCalls = append(r.batchDistCalls, cp)
	var revoked []int64
	for _, it := range items {
		revoked = append(revoked, r.applyDistUpdate(it.GroupID, it.SubsiteDistributable, it.SubsiteMinRateMultiplier)...)
	}
	return revoked, nil
}

type fakeAuthCacheInvalidator struct {
	APIKeyAuthCacheInvalidator
	invalidatedGroupIDs []int64
	invalidatedUserIDs  []int64
}

func (f *fakeAuthCacheInvalidator) InvalidateAuthCacheByGroupID(_ context.Context, groupID int64) {
	f.invalidatedGroupIDs = append(f.invalidatedGroupIDs, groupID)
}

func (f *fakeAuthCacheInvalidator) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	f.invalidatedUserIDs = append(f.invalidatedUserIDs, userID)
}

func TestSubsiteSecurity_H5_H3_N10_M5_DomainDeleteAndAdminGuards(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	pendingSubID := int64(11)
	verifiedAt := time.Now().UTC()

	repo := &h5SubsiteRepoStub{
		advSubsiteRepo: advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID:        {ID: subID, OwnerUserID: 100, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
				pendingSubID: {ID: pendingSubID, OwnerUserID: 200, Status: SubsiteStatusPending, MaxMarkupRatio: 3.0},
			},
			domains: map[string]*SubsiteDomain{
				"banned.example.test":  {ID: 1, SubsiteID: subID, Domain: "banned.example.test", Status: SubsiteDomainStatusDisabled},
				"pending.example.test": {ID: 2, SubsiteID: subID, Domain: "pending.example.test", Status: SubsiteDomainStatusPendingDNS},
				"inact.example.test":   {ID: 3, SubsiteID: pendingSubID, Domain: "inact.example.test", Status: SubsiteDomainStatusDNSVerified, DNSVerifiedAt: &verifiedAt},
			},
		},
		allGroups: []SubsiteDistributableGroup{
			{ID: 50, Name: "StdGroup", SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0},
			{ID: 51, Name: "SubGroup", SubscriptionType: SubscriptionTypeSubscription, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 52, Name: "SubGroupBatch", SubscriptionType: SubscriptionTypeSubscription, RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		revokeUsersByGrp: map[int64][]int64{
			51: {701},
			52: {702},
		},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	authCache := &fakeAuthCacheInvalidator{}
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, authCache, nil)

	// H-5: Owner DeleteDomain rejects admin-disabled domain, allows pending_dns, AdminDeleteDomain allows disabled.
	err := subSvc.DeleteDomain(ctx, subID, 1)
	require.ErrorIs(t, err, ErrSubsiteDomainDisabledCannotDelete)
	require.Empty(t, repo.deletedDomains)

	require.NoError(t, subSvc.DeleteDomain(ctx, subID, 2))
	require.Equal(t, []int64{2}, repo.deletedDomains)

	require.NoError(t, subSvc.AdminDeleteDomain(ctx, subID, 1))
	require.Equal(t, []int64{2, 1}, repo.deletedDomains)

	// H-3: ensureNonAdminSubsiteTarget rejects target user 200 who owns subsite 11.
	err = consoleSvc.ensureNonAdminSubsiteTarget(ctx, repo.subsites[subID], 200)
	require.ErrorIs(t, err, ErrSubsiteUserNotMember)

	// N-10: AdminActivateDomain rejects domain belonging to non-active subsite 11.
	_, err = consoleSvc.AdminActivateDomain(ctx, pendingSubID, 3)
	require.Error(t, err)
	require.Contains(t, err.Error(), "active")

	// N-10 + N-4: AdminUpdateDistributableGroup rejects ENABLING subscription group 51,
	// allows DISABLING already-distributable subscription group 51 for cleanup (both single & batch),
	// allows standard group 50, and invalidates auth cache!
	_, err = consoleSvc.AdminUpdateDistributableGroup(ctx, 51, true, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "SUBSITE_SUBSCRIPTION_GROUP_NOT_DISTRIBUTABLE")

	disabledSub, err := consoleSvc.AdminUpdateDistributableGroup(ctx, 51, false, nil)
	require.NoError(t, err)
	require.NotNil(t, disabledSub)
	require.False(t, disabledSub.SubsiteDistributable)
	require.Contains(t, repo.singleDistCalls, h5DistUpdateCall{groupID: 51, distributable: false})
	require.Contains(t, authCache.invalidatedUserIDs, int64(701))

	_, err = consoleSvc.AdminBatchUpdateDistributableGroups(ctx, []SubsiteDistributableGroupBatchUpdateItem{
		{GroupID: 52, SubsiteDistributable: true},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "SUBSITE_SUBSCRIPTION_GROUP_NOT_DISTRIBUTABLE")

	remainingGroups, err := consoleSvc.AdminBatchUpdateDistributableGroups(ctx, []SubsiteDistributableGroupBatchUpdateItem{
		{GroupID: 52, SubsiteDistributable: false},
	})
	require.NoError(t, err)
	require.Len(t, repo.batchDistCalls, 1)
	require.Equal(t, int64(52), repo.batchDistCalls[0][0].GroupID)
	require.False(t, repo.batchDistCalls[0][0].SubsiteDistributable)
	require.Contains(t, authCache.invalidatedUserIDs, int64(702))
	for _, g := range remainingGroups {
		require.NotEqual(t, int64(52), g.ID, "cleaned-up subscription group must no longer appear in admin distribution list")
	}

	minRate := 1.5
	_, err = consoleSvc.AdminUpdateDistributableGroup(ctx, 50, true, &minRate)
	require.NoError(t, err)
	require.Contains(t, authCache.invalidatedGroupIDs, int64(50))

	// M-5: Reject NaN / Inf / oversized bounds on monetary & multiplier inputs.
	nanVal := math.NaN()
	hugeVal := SubsiteMaxMonetaryAmount + 1
	_, err = subSvc.AdminUpdateSubsiteConfig(ctx, subID, SubsiteAdminConfigUpdateInput{DailyTransferLimit: &nanVal})
	require.Error(t, err)
	_, err = subSvc.AdminUpdateSubsiteConfig(ctx, subID, SubsiteAdminConfigUpdateInput{DailyTransferLimit: &hugeVal})
	require.Error(t, err)
	hugeRate := SubsiteMaxRateMultiplier + 1
	_, err = consoleSvc.AdminUpdateDistributableGroup(ctx, 50, true, &hugeRate)
	require.Error(t, err)
}

// 10. H-4 + H-3 regression: ResolveUserSubsiteGroupRates / GetUserGroupRates / GetGroupSignals
// never leak unauthorized platform groups or wholesale rate history; OverlaySubsiteGroupForTenant
// fails closed on snapshot load errors; ListOwnerUserAPIKeys rejects other subsite owners.
type h4ActiveGroupsRepoStub struct {
	rateSignalGroupRepo
	active []Group
}

func (r *h4ActiveGroupsRepoStub) ListActive(_ context.Context) ([]Group, error) {
	return append([]Group(nil), r.active...), nil
}

type h4UserLookupStub struct {
	UserRepository
	users map[int64]*User
}

func (r *h4UserLookupStub) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

type failingSnapshotSubsiteRepo struct {
	advSubsiteRepo
}

func (r *failingSnapshotSubsiteRepo) GetSubsiteByID(_ context.Context, _ int64) (*Subsite, error) {
	return nil, errors.New("db unavailable")
}

func TestSubsiteSecurity_H4_GroupRatesSignalsAndFailClosedOverlay(t *testing.T) {
	ctx := context.Background()
	subID := int64(55)
	subUserID := int64(505)
	otherOwnerID := int64(506)

	subRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
			56:    {ID: 56, OwnerUserID: otherOwnerID, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 1, Name: "AllowedRaw", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 2, Name: "DisabledRaw", RateMultiplier: 0.9, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {
				{SubsiteID: subID, GroupID: 1, Enabled: true, DisplayName: "Retail1", RateMultiplier: 1.8},
				{SubsiteID: subID, GroupID: 2, Enabled: false, DisplayName: "Disabled2", RateMultiplier: 1.5},
			},
		},
		userSubsite: map[int64]*int64{subUserID: &subID},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

	activeGroups := []Group{
		{ID: 1, Name: "AllowedRaw", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, SubsiteDistributable: true, CreatedAt: rateSignalNow.Add(-2 * time.Hour)},
		{ID: 2, Name: "DisabledRaw", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 0.9, SubsiteDistributable: true},
		{ID: 3, Name: "NonDistRaw", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 0.5, SubsiteDistributable: false},
		{ID: 4, Name: "SubPlanRaw", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, RateMultiplier: 1.0, SubsiteDistributable: true},
	}
	subUser := &User{ID: subUserID, Role: RoleUser, Status: StatusActive, SubsiteID: &subID}

	// 1. ResolveUserSubsiteGroupRates MUST return ONLY authorized group 1 at retail 1.8 (no wholesale leak for 2/3/4).
	rates := subSvc.ResolveUserSubsiteGroupRates(ctx, subUser, activeGroups)
	require.Equal(t, map[int64]float64{1: 1.8}, rates)

	// 2. GetUserGroupRates with zero authorized groups MUST return empty non-nil map (NEVER fallback to userGroupRateRepo).
	groupRepoEmpty := &h4ActiveGroupsRepoStub{
		active: []Group{activeGroups[2]}, // non-distributable only
	}
	apiKeySvcEmpty := &APIKeyService{
		groupRepo:         groupRepoEmpty,
		userRepo:          &h4UserLookupStub{users: map[int64]*User{subUserID: subUser}},
		userGroupRateRepo: &rateSignalUserRates{rates: map[int64]float64{3: 0.4}},
		subsiteService:    subSvc,
	}
	gotRates, err := apiKeySvcEmpty.GetUserGroupRates(ctx, subUserID)
	require.NoError(t, err)
	require.NotNil(t, gotRates)
	require.Empty(t, gotRates, "subsite user with no authorized groups must not fall back to platform userGroupRateRepo")

	// 3. GetGroupSignals for subsite user MUST skip wholesale rate history and withhold RecentRateChange & LaunchRate.
	groupRepoWithHistory := &h4ActiveGroupsRepoStub{
		rateSignalGroupRepo: rateSignalGroupRepo{
			rows: []GroupRateChange{rateSignalRow(1, 1, 0.8, 1.0, time.Hour)},
		},
		active: activeGroups,
	}
	apiKeySvcSig := &APIKeyService{
		groupRepo:      groupRepoWithHistory,
		userRepo:       &h4UserLookupStub{users: map[int64]*User{subUserID: subUser}},
		subsiteService: subSvc,
	}
	signals := apiKeySvcSig.GetGroupSignals(ctx, subUserID, []Group{activeGroups[0]}, rateSignalNow)
	require.Zero(t, groupRepoWithHistory.calls, "subsite viewer must not query platform wholesale group_rate_history")
	require.True(t, signals[1].IsNew, "non-rate IsNew hint may remain")
	require.Nil(t, signals[1].LaunchRate, "wholesale LaunchRate must be withheld for subsite user")
	require.Nil(t, signals[1].RecentRateChange, "wholesale RecentRateChange must be withheld for subsite user")

	// 4. OverlaySubsiteGroupForTenant MUST fail closed (ok=false) when pricing snapshot fails to load.
	failSubSvc := NewSubsiteService(&failingSnapshotSubsiteRepo{}, nil, nil, nil, nil, nil)
	tenant := &SubsiteTenant{ID: subID, Status: SubsiteStatusActive, Domain: "sub.example.com", DomainStatus: SubsiteDomainStatusActive}
	_, allowed := failSubSvc.OverlaySubsiteGroupForTenant(ctx, tenant, activeGroups[0])
	require.False(t, allowed, "OverlaySubsiteGroupForTenant must fail closed on snapshot load error")

	// 5. H-3: ListOwnerUserAPIKeys rejects targeting another subsite's owner (506).
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, &n5APIKeyRepoStub{}, nil, nil, nil, nil, nil, nil, nil)
	_, err = consoleSvc.ListOwnerUserAPIKeys(ctx, subRepo.subsites[subID], otherOwnerID)
	require.ErrorIs(t, err, ErrSubsiteUserNotMember)
}
