//go:build unit

package service_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestNormalizeRegistrationIPKey(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"203.0.113.7", "203.0.113.7"},
		{" 203.0.113.7:54321 ", "203.0.113.7"},
		{"::ffff:203.0.113.7", "203.0.113.7"},
		{"2001:db8:abcd:1234::1", "2001:db8:abcd:1234::/64"},
		{"2001:db8:abcd:1234:ffff:eeee:dddd:9999", "2001:db8:abcd:1234::/64"},
		{"[2001:db8:abcd:1234::42]:443", "2001:db8:abcd:1234::/64"},
		{"fe80::1%eth0", "fe80::/64"},
		{"", ""},
		{"not-an-ip", ""},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, service.NormalizeRegistrationIPKey(tc.raw), "raw=%q", tc.raw)
	}
}

func TestRegistrationIPLimit_ToggleOffAllowsUnlimited(t *testing.T) {
	svc, _, _ := newAuthServiceForEmailBindWithRefreshCache(t, map[string]string{
		service.SettingKeyRegistrationEnabled:        "true",
		service.SettingKeyEmailVerifyEnabled:         "false",
		service.SettingKeyRegistrationIPLimitEnabled: "false",
		service.SettingKeyRegistrationIPLimitCount:   "1",
	}, nil, nil, newEmailBindRefreshTokenCacheStub())

	ctx := service.WithRegistrationClientIP(context.Background(), "203.0.113.20")
	_, _, err := svc.RegisterWithVerification(ctx, "off1@example.com", "Password123!", "", "", "", "")
	require.NoError(t, err)
	_, _, err = svc.RegisterWithVerification(ctx, "off2@example.com", "Password123!", "", "", "", "")
	require.NoError(t, err)
}

func TestRegistrationIPLimit_EmailRegisterAndIPv6Grouping(t *testing.T) {
	svc, _, _ := newAuthServiceForEmailBindWithRefreshCache(t, map[string]string{
		service.SettingKeyRegistrationEnabled:            "true",
		service.SettingKeyEmailVerifyEnabled:             "false",
		service.SettingKeyRegistrationIPLimitEnabled:     "true",
		service.SettingKeyRegistrationIPLimitCount:       "2",
		service.SettingKeyRegistrationIPLimitWindowHours: "24",
	}, nil, nil, newEmailBindRefreshTokenCacheStub())

	// Two distinct IPv6 addresses in the same /64 prefix share the same cap.
	ctxA := service.WithRegistrationClientIP(context.Background(), "2001:db8:1111:2222::1")
	ctxB := service.WithRegistrationClientIP(context.Background(), "2001:db8:1111:2222::9999")
	ctxC := service.WithRegistrationClientIP(context.Background(), "2001:db8:1111:2222:abcd::7")
	ctxOtherPrefix := service.WithRegistrationClientIP(context.Background(), "2001:db8:1111:3333::1")

	_, _, err := svc.RegisterWithVerification(ctxA, "v6a@example.com", "Password123!", "", "", "", "")
	require.NoError(t, err)

	// Duplicate email attempt fails with ErrEmailExists and must NOT burn quota.
	_, _, err = svc.RegisterWithVerification(ctxB, "v6a@example.com", "Password123!", "", "", "", "")
	require.ErrorIs(t, err, service.ErrEmailExists)

	// Second real user from same /64 succeeds.
	_, _, err = svc.RegisterWithVerification(ctxB, "v6b@example.com", "Password123!", "", "", "", "")
	require.NoError(t, err)

	// Third registration from same /64 is blocked.
	_, _, err = svc.RegisterWithVerification(ctxC, "v6c@example.com", "Password123!", "", "", "", "")
	require.ErrorIs(t, err, service.ErrRegistrationIPLimitExceeded)

	// Different /64 prefix is unaffected.
	_, _, err = svc.RegisterWithVerification(ctxOtherPrefix, "v6other@example.com", "Password123!", "", "", "", "")
	require.NoError(t, err)
}

func TestRegistrationIPLimit_OAuthExistingLoginAllowedAndNewSignupBlocked(t *testing.T) {
	svc, _, _ := newAuthServiceForEmailBindWithRefreshCache(t, map[string]string{
		service.SettingKeyRegistrationEnabled:            "true",
		service.SettingKeyEmailVerifyEnabled:             "false",
		service.SettingKeyRegistrationIPLimitEnabled:     "true",
		service.SettingKeyRegistrationIPLimitCount:       "1",
		service.SettingKeyRegistrationIPLimitWindowHours: "24",
	}, nil, nil, newEmailBindRefreshTokenCacheStub())

	ctx := service.WithRegistrationClientIP(context.Background(), "198.51.100.88")

	// First user registers via verified email OAuth (consumes the 1 slot for this IP).
	pair, existingUser, err := svc.LoginOrRegisterVerifiedEmailOAuth(ctx, service.EmailOAuthIdentityInput{
		ProviderType:    "github",
		ProviderSubject: "gh-existing-1",
		Email:           "existing-oauth@example.com",
		EmailVerified:   true,
		Username:        "existing",
	})
	require.NoError(t, err)
	require.NotNil(t, pair)
	require.NotNil(t, existingUser)

	// Existing user logging in again from the capped IP MUST NOT be blocked.
	pair2, loggedIn, err := svc.LoginOrRegisterVerifiedEmailOAuth(ctx, service.EmailOAuthIdentityInput{
		ProviderType:    "github",
		ProviderSubject: "gh-existing-1",
		Email:           "existing-oauth@example.com",
		EmailVerified:   true,
		Username:        "existing",
	})
	require.NoError(t, err)
	require.NotNil(t, pair2)
	require.Equal(t, existingUser.ID, loggedIn.ID)

	// Existing user logging in via LoginOrRegisterOAuthWithTokenPair MUST NOT be blocked.
	pair3, loggedIn3, err := svc.LoginOrRegisterOAuthWithTokenPair(ctx, "existing-oauth@example.com", "existing", "", "", "dingtalk")
	require.NoError(t, err)
	require.NotNil(t, pair3)
	require.Equal(t, existingUser.ID, loggedIn3.ID)

	// New user via verified email OAuth is blocked.
	_, _, err = svc.LoginOrRegisterVerifiedEmailOAuth(ctx, service.EmailOAuthIdentityInput{
		ProviderType:    "google",
		ProviderSubject: "google-new-2",
		Email:           "new-oauth@example.com",
		EmailVerified:   true,
		Username:        "newuser",
	})
	require.ErrorIs(t, err, service.ErrRegistrationIPLimitExceeded)

	// New user via synthetic reserved OAuth (e.g. LinuxDo) is ALSO blocked.
	_, _, err = svc.LoginOrRegisterOAuthWithTokenPair(ctx, "linuxdo-999@linuxdo-connect.invalid", "lduser", "", "", "linuxdo")
	require.ErrorIs(t, err, service.ErrRegistrationIPLimitExceeded)

	// New user via RegisterVerifiedOAuthEmailAccount is ALSO blocked.
	_, _, err = svc.RegisterVerifiedOAuthEmailAccount(ctx, "pending-verified@example.com", "Password123!", "", "github")
	require.ErrorIs(t, err, service.ErrRegistrationIPLimitExceeded)
}

func TestEmailDomainWhitelist_StrictlyEnforcedWhenEmailVerifyOff(t *testing.T) {
	// Even with registration_email_domain_quota_enabled = true, disabling email_verify_enabled
	// must strictly enforce registration_email_suffix_whitelist across main-site, subsite, and OAuth.
	svc, _, _ := newAuthServiceForEmailBindWithRefreshCache(t, map[string]string{
		service.SettingKeyRegistrationEnabled:                 "true",
		service.SettingKeyEmailVerifyEnabled:                  "false",
		service.SettingKeyRegistrationEmailSuffixWhitelist:    `["@qq.com","*.edu.cn"]`,
		service.SettingKeyRegistrationEmailDomainQuotaEnabled: "true",
	}, nil, nil, newEmailBindRefreshTokenCacheStub())

	ctx := context.Background()

	// 1. Main-site direct registration rejects non-whitelisted domain.
	_, _, err := svc.RegisterWithVerification(ctx, "user@random-unverified.com", "Password123!", "", "", "", "")
	require.ErrorIs(t, err, service.ErrEmailSuffixNotAllowed)

	// Exact and wildcard whitelisted domains succeed.
	_, _, err = svc.RegisterWithVerification(ctx, "alice@qq.com", "Password123!", "", "", "", "")
	require.NoError(t, err)
	_, _, err = svc.RegisterWithVerification(ctx, "bob@mail.tsinghua.edu.cn", "Password123!", "", "", "", "")
	require.NoError(t, err)

	// 2. Subsite registration with subsite email_verify_enabled = false also enforces strict whitelist.
	subCtx := service.WithSubsiteTenant(ctx, &service.SubsiteTenant{
		ID:           42,
		Status:       service.SubsiteStatusActive,
		Domain:       "sub.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
	})
	_, _, err = svc.RegisterWithVerification(subCtx, "subuser@random-unverified.com", "Password123!", "", "", "", "")
	require.ErrorIs(t, err, service.ErrEmailSuffixNotAllowed)

	_, _, err = svc.RegisterWithVerification(subCtx, "subok@qq.com", "Password123!", "", "", "", "")
	require.NoError(t, err)

	// 3. OAuth auto-registration & verified OAuth signup also enforce strict whitelist when email verify is off.
	_, _, err = svc.LoginOrRegisterVerifiedEmailOAuth(ctx, service.EmailOAuthIdentityInput{
		ProviderType:    "github",
		ProviderSubject: "gh-blocked-domain",
		Email:           "oauth@random-unverified.com",
		EmailVerified:   true,
		Username:        "oauthblocked",
	})
	require.ErrorIs(t, err, service.ErrEmailSuffixNotAllowed)

	_, _, err = svc.LoginOrRegisterOAuthWithTokenPair(ctx, "direct@random-unverified.com", "direct", "", "", "dingtalk")
	require.ErrorIs(t, err, service.ErrEmailSuffixNotAllowed)

	_, _, err = svc.RegisterVerifiedOAuthEmailAccount(ctx, "pending@random-unverified.com", "Password123!", "", "google")
	require.ErrorIs(t, err, service.ErrEmailSuffixNotAllowed)
}

type regIPSettingRepoStub struct {
	values map[string]string
}

func (s *regIPSettingRepoStub) Get(_ context.Context, _ string) (*service.Setting, error) {
	return nil, service.ErrSettingNotFound
}

func (s *regIPSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := s.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (s *regIPSettingRepoStub) Set(_ context.Context, key, value string) error {
	if s.values == nil {
		s.values = map[string]string{}
	}
	s.values[key] = value
	return nil
}

func (s *regIPSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := s.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (s *regIPSettingRepoStub) SetMultiple(_ context.Context, settings map[string]string) error {
	if s.values == nil {
		s.values = map[string]string{}
	}
	for k, v := range settings {
		s.values[k] = v
	}
	return nil
}

func (s *regIPSettingRepoStub) GetAll(_ context.Context) (map[string]string, error) {
	out := make(map[string]string, len(s.values))
	for k, v := range s.values {
		out[k] = v
	}
	return out, nil
}

func (s *regIPSettingRepoStub) Delete(_ context.Context, key string) error {
	delete(s.values, key)
	return nil
}

func TestSettingService_RegistrationIPLimitDefaultsValidationAndPublicExclusion(t *testing.T) {
	repo := &regIPSettingRepoStub{values: map[string]string{}}
	settingSvc := service.NewSettingService(repo, &config.Config{})
	ctx := context.Background()

	// Defaults when unset.
	all, err := settingSvc.GetAllSettings(ctx)
	require.NoError(t, err)
	require.False(t, all.RegistrationIPLimitEnabled)
	require.Equal(t, service.DefaultRegistrationIPLimitCount, all.RegistrationIPLimitCount)
	require.Equal(t, service.DefaultRegistrationIPLimitWindowHours, all.RegistrationIPLimitWindowHours)

	// Invalid bounds rejected.
	err = settingSvc.UpdateSettings(ctx, &service.SystemSettings{
		RegistrationIPLimitEnabled:     true,
		RegistrationIPLimitCount:       0,
		RegistrationIPLimitWindowHours: 24,
	})
	require.Error(t, err)

	err = settingSvc.UpdateSettings(ctx, &service.SystemSettings{
		RegistrationIPLimitEnabled:     true,
		RegistrationIPLimitCount:       1001,
		RegistrationIPLimitWindowHours: 24,
	})
	require.Error(t, err)

	err = settingSvc.UpdateSettings(ctx, &service.SystemSettings{
		RegistrationIPLimitEnabled:     true,
		RegistrationIPLimitCount:       5,
		RegistrationIPLimitWindowHours: -1,
	})
	require.Error(t, err)

	err = settingSvc.UpdateSettings(ctx, &service.SystemSettings{
		RegistrationIPLimitEnabled:     true,
		RegistrationIPLimitCount:       5,
		RegistrationIPLimitWindowHours: 8761,
	})
	require.Error(t, err)

	// Valid update persists and is excluded from PublicSettings JSON.
	require.NoError(t, settingSvc.UpdateSettings(ctx, &service.SystemSettings{
		RegistrationIPLimitEnabled:     true,
		RegistrationIPLimitCount:       5,
		RegistrationIPLimitWindowHours: 0,
	}))
	pub, err := settingSvc.GetPublicSettings(ctx)
	require.NoError(t, err)
	rawPub, err := json.Marshal(pub)
	require.NoError(t, err)
	require.NotContains(t, string(rawPub), "registration_ip_limit_enabled")
	require.NotContains(t, string(rawPub), "registration_ip_limit_count")
	require.NotContains(t, string(rawPub), "registration_ip_limit_window_hours")
}
