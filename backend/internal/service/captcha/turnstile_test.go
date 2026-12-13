//go:build unit

package captcha

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type stubTurnstileVerifier struct {
	resp *TurnstileVerifyResponse
	err  error
}

func (v *stubTurnstileVerifier) VerifyToken(_ context.Context, _, _, _ string) (*TurnstileVerifyResponse, error) {
	return v.resp, v.err
}

type stubActiveDomainChecker map[string]bool

func (c stubActiveDomainChecker) IsActiveDomain(_ context.Context, domain string) bool {
	return c[domain]
}

type stubTurnstileSettings struct {
	enabled     bool
	secretKey   string
	frontendURL string
	apiBaseURL  string
	cfg         *config.Config
	loadErr     error
}

func (s *stubTurnstileSettings) IsTurnstileEnabled(context.Context) bool      { return s.enabled }
func (s *stubTurnstileSettings) GetTurnstileSecretKey(context.Context) string { return s.secretKey }
func (s *stubTurnstileSettings) LoadMainSiteHostSettings(context.Context) (string, string, *config.Config, error) {
	if s.loadErr != nil {
		return "", "", nil, s.loadErr
	}
	return s.frontendURL, s.apiBaseURL, s.cfg, nil
}

type testSubsiteTenantKey struct{}

func withTestSubsiteTenant(ctx context.Context, info *SubsiteTenantInfo) context.Context {
	return context.WithValue(ctx, testSubsiteTenantKey{}, info)
}

func newTurnstileServiceForTest(settings TurnstileSettings, verifier TurnstileVerifier) *TurnstileService {
	svc := NewTurnstileService(settings, verifier)
	svc.SetRuntimeHooks(TurnstileRuntimeHooks{
		ResolveTenant: func(ctx context.Context) (*SubsiteTenantInfo, bool) {
			info, ok := ctx.Value(testSubsiteTenantKey{}).(*SubsiteTenantInfo)
			if !ok || info == nil {
				return nil, false
			}
			return info, true
		},
	})
	return svc
}

func TestTurnstileService_HostnameValidation_SplitDomainAndSecurity(t *testing.T) {
	t.Run("split_domain_only_api_base_url_allows_root_apex_and_www_and_blocks_sibling_and_foreign", func(t *testing.T) {
		settings := &stubTurnstileSettings{
			apiBaseURL: "https://api.example.com",
			cfg:        &config.Config{},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := newTurnstileServiceForTest(settings, verifier)
		svc.SetSubsiteDomainChecker(stubActiveDomainChecker{
			"sub.example.com": true,
		})

		ctx := context.Background()
		// Issue #940: api_base_url=https://api.example.com allows api.example.com,
		// apex example.com, and www.example.com (works for both reverse-proxy and cross-origin calls).
		require.NoError(t, svc.validateVerifiedHostname(ctx, "example.com"))
		require.NoError(t, svc.validateVerifiedHostname(ctx, "EXAMPLE.COM."))
		require.NoError(t, svc.validateVerifiedHostname(ctx, "www.example.com"))
		require.NoError(t, svc.validateVerifiedHostname(ctx, "WWW.EXAMPLE.COM."))
		require.NoError(t, svc.validateVerifiedHostname(ctx, "api.example.com"))

		// Sibling subdomains (CWE-346), active subsites, foreign roots, and local hosts MUST be rejected.
		for _, badHost := range []string{
			"evil.example.com",
			"blog.example.com",
			"www.api.example.com",
			"www.www.example.com",
			"sub.example.com",
			"SUB.EXAMPLE.COM.",
			"site.org",
			"attacker.test",
			"localhost",
			"127.0.0.1",
		} {
			require.ErrorIs(t, svc.validateVerifiedHostname(ctx, badHost), ErrTurnstileVerificationFailed,
				"host %q must be rejected when only api_base_url=https://api.example.com is configured", badHost)
		}
	})

	t.Run("split_domain_only_api_base_url_respects_public_suffix_list", func(t *testing.T) {
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		ctx := context.Background()

		// Multi-label ICANN public suffix: api.example.co.uk -> example.co.uk & www.example.co.uk
		ukSvc := newTurnstileServiceForTest(&stubTurnstileSettings{
			apiBaseURL: "https://api.example.co.uk",
			cfg:        &config.Config{},
		}, verifier)
		require.NoError(t, ukSvc.validateVerifiedHostname(ctx, "api.example.co.uk"))
		require.NoError(t, ukSvc.validateVerifiedHostname(ctx, "example.co.uk"))
		require.NoError(t, ukSvc.validateVerifiedHostname(ctx, "www.example.co.uk"))
		require.ErrorIs(t, ukSvc.validateVerifiedHostname(ctx, "evil.example.co.uk"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, ukSvc.validateVerifiedHostname(ctx, "co.uk"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, ukSvc.validateVerifiedHostname(ctx, "www.co.uk"), ErrTurnstileVerificationFailed)

		// Shared private PSL hosting suffix: api.pages.dev must NEVER widen to pages.dev or evil.pages.dev
		pagesSvc := newTurnstileServiceForTest(&stubTurnstileSettings{
			apiBaseURL: "https://api.pages.dev",
			cfg:        &config.Config{},
		}, verifier)
		require.NoError(t, pagesSvc.validateVerifiedHostname(ctx, "api.pages.dev"))
		require.ErrorIs(t, pagesSvc.validateVerifiedHostname(ctx, "pages.dev"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, pagesSvc.validateVerifiedHostname(ctx, "www.pages.dev"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, pagesSvc.validateVerifiedHostname(ctx, "evil.pages.dev"), ErrTurnstileVerificationFailed)

		// Loopback/IP api_base_url never derives an apex
		ipSvc := newTurnstileServiceForTest(&stubTurnstileSettings{
			apiBaseURL: "http://127.0.0.1:8080",
			cfg:        &config.Config{},
		}, verifier)
		require.ErrorIs(t, ipSvc.validateVerifiedHostname(ctx, "evil.example.com"), ErrTurnstileVerificationFailed)
	})

	t.Run("cross_root_domain_requires_explicit_frontend_url_or_reserved_domains", func(t *testing.T) {
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		ctx := context.Background()

		// Without frontend_url, site.org with api_base_url=https://api.other.com is rejected.
		onlyAPISvc := newTurnstileServiceForTest(&stubTurnstileSettings{
			apiBaseURL: "https://api.other.com",
			cfg:        &config.Config{},
		}, verifier)
		require.ErrorIs(t, onlyAPISvc.validateVerifiedHostname(ctx, "site.org"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, onlyAPISvc.validateVerifiedHostname(ctx, "www.site.org"), ErrTurnstileVerificationFailed)
		require.NoError(t, onlyAPISvc.validateVerifiedHostname(ctx, "other.com"))

		// With frontend_url=https://site.org configured, site.org, www.site.org, and api.other.com pass;
		// other.com (not configured) and evil.site.org are rejected.
		explicitSvc := newTurnstileServiceForTest(&stubTurnstileSettings{
			frontendURL: "https://site.org",
			apiBaseURL:  "https://api.other.com",
			cfg:         &config.Config{},
		}, verifier)
		require.NoError(t, explicitSvc.validateVerifiedHostname(ctx, "site.org"))
		require.NoError(t, explicitSvc.validateVerifiedHostname(ctx, "www.site.org"))
		require.NoError(t, explicitSvc.validateVerifiedHostname(ctx, "api.other.com"))
		require.ErrorIs(t, explicitSvc.validateVerifiedHostname(ctx, "other.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, explicitSvc.validateVerifiedHostname(ctx, "evil.site.org"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, explicitSvc.validateVerifiedHostname(ctx, "evil.other.com"), ErrTurnstileVerificationFailed)

		// With subsite.reserved_domains configured, cross-root frontend passes as well.
		reservedSvc := newTurnstileServiceForTest(&stubTurnstileSettings{
			apiBaseURL: "https://api.other.com",
			cfg: &config.Config{
				Subsite: config.SubsiteConfig{ReservedDomains: []string{"site.org"}},
			},
		}, verifier)
		require.NoError(t, reservedSvc.validateVerifiedHostname(ctx, "site.org"))
		require.NoError(t, reservedSvc.validateVerifiedHostname(ctx, "www.site.org"))
		require.NoError(t, reservedSvc.validateVerifiedHostname(ctx, "api.other.com"))
		require.ErrorIs(t, reservedSvc.validateVerifiedHostname(ctx, "evil.site.org"), ErrTurnstileVerificationFailed)
	})

	t.Run("single_domain_deployment_with_api_base_url_only", func(t *testing.T) {
		settings := &stubTurnstileSettings{
			apiBaseURL: "https://example.com",
			cfg:        &config.Config{},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := newTurnstileServiceForTest(settings, verifier)

		ctx := context.Background()
		require.NoError(t, svc.validateVerifiedHostname(ctx, "example.com"))
		require.NoError(t, svc.validateVerifiedHostname(ctx, "www.example.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(ctx, "evil.example.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(ctx, "attacker.com"), ErrTurnstileVerificationFailed)
	})

	t.Run("explicit_subdomain_frontend_url_enforces_strict_allowlist", func(t *testing.T) {
		settings := &stubTurnstileSettings{
			frontendURL: "https://panel.example.com",
			apiBaseURL:  "https://api.example.com",
			cfg:         &config.Config{},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := newTurnstileServiceForTest(settings, verifier)

		ctx := context.Background()
		require.NoError(t, svc.validateVerifiedHostname(ctx, "panel.example.com"))
		require.NoError(t, svc.validateVerifiedHostname(ctx, "api.example.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(ctx, "example.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(ctx, "www.example.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(ctx, "evil.example.com"), ErrTurnstileVerificationFailed)
	})

	t.Run("www_frontend_url_allows_apex_and_respects_public_suffix_boundaries", func(t *testing.T) {
		settings := &stubTurnstileSettings{
			frontendURL: "https://www.example.co.uk",
			cfg:         &config.Config{},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := newTurnstileServiceForTest(settings, verifier)

		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "www.example.co.uk"))
		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "example.co.uk"))
		require.ErrorIs(t, svc.validateVerifiedHostname(context.Background(), "evil.example.co.uk"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(context.Background(), "co.uk"), ErrTurnstileVerificationFailed)

		require.False(t, turnstileHostMatches("www.co.uk", "co.uk", true))
		require.False(t, turnstileHostMatches("co.uk", "www.co.uk", true))
		require.False(t, turnstileHostMatches("www.pages.dev", "pages.dev", true))
		require.False(t, turnstileHostMatches("my-app.pages.dev", "evil.pages.dev", true))
		require.True(t, turnstileHostMatches("my-app.pages.dev", "www.my-app.pages.dev", true))
		require.False(t, turnstileHostMatches("main.example.com", "example.com", true))
		require.False(t, turnstileHostMatches("main.example.com", "www.example.com", true))
		require.False(t, turnstileHostMatches("example.com", "www.www.example.com", true))
	})

	t.Run("cors_allowed_origins_supports_decoupled_spa_without_trusting_wildcard", func(t *testing.T) {
		cfg := &config.Config{
			CORS: config.CORSConfig{
				AllowedOrigins: []string{"https://console.example.com", "http://localhost:5173", "*"},
			},
		}
		settings := &stubTurnstileSettings{
			apiBaseURL: "https://api.example.com",
			cfg:        cfg,
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := newTurnstileServiceForTest(settings, verifier)

		ctx := context.Background()
		require.NoError(t, svc.validateVerifiedHostname(ctx, "console.example.com"))
		require.NoError(t, svc.validateVerifiedHostname(ctx, "api.example.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(ctx, "evil.example.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(ctx, "localhost"), ErrTurnstileVerificationFailed)

		// Wildcard-only CORS must NOT allow arbitrary hosts; falls back strictly to api_base_url + apex/www
		wildcardCfg := &config.Config{
			CORS: config.CORSConfig{
				AllowedOrigins: []string{"*"},
			},
		}
		wildcardSvc := newTurnstileServiceForTest(&stubTurnstileSettings{
			apiBaseURL: "https://api.example.com",
			cfg:        wildcardCfg,
		}, verifier)
		require.NoError(t, wildcardSvc.validateVerifiedHostname(ctx, "example.com"))
		require.NoError(t, wildcardSvc.validateVerifiedHostname(ctx, "www.example.com"))
		require.ErrorIs(t, wildcardSvc.validateVerifiedHostname(ctx, "evil.example.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, wildcardSvc.validateVerifiedHostname(ctx, "evil.com"), ErrTurnstileVerificationFailed)
	})

	t.Run("settings_storage_read_error_fails_closed", func(t *testing.T) {
		settings := &stubTurnstileSettings{
			apiBaseURL: "https://api.example.com",
			cfg:        &config.Config{},
			loadErr:    errors.New("db temporarily unavailable"),
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := newTurnstileServiceForTest(settings, verifier)

		// Transient error reading frontend_url MUST fail closed rather than silently relaxing policy.
		require.ErrorIs(t, svc.validateVerifiedHostname(context.Background(), "example.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(context.Background(), "api.example.com"), ErrTurnstileVerificationFailed)
	})

	t.Run("unconfigured_main_site_preserves_existing_behavior", func(t *testing.T) {
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := newTurnstileServiceForTest(&stubTurnstileSettings{cfg: &config.Config{}}, verifier)
		svc.SetSubsiteDomainChecker(stubActiveDomainChecker{"sub.example.com": true})

		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "fresh.example.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(context.Background(), "sub.example.com"), ErrTurnstileVerificationFailed)
	})

	t.Run("subsite_custom_domain_strictly_isolated", func(t *testing.T) {
		settings := &stubTurnstileSettings{
			frontendURL: "https://example.com",
			apiBaseURL:  "https://api.example.com",
			cfg:         &config.Config{},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := newTurnstileServiceForTest(settings, verifier)

		subCtx := withTestSubsiteTenant(
			context.Background(),
			&SubsiteTenantInfo{
				Domain: "partner.shop.test",
				Active: true,
			},
		)

		require.NoError(t, svc.validateVerifiedHostname(subCtx, "partner.shop.test"))
		require.NoError(t, svc.validateVerifiedHostname(subCtx, "PARTNER.SHOP.TEST."))
		for _, crossHost := range []string{
			"",
			"example.com",
			"www.example.com",
			"api.example.com",
			"www.partner.shop.test",
			"other-sub.shop.test",
			"evil.test",
		} {
			require.ErrorIs(t, svc.validateVerifiedHostname(subCtx, crossHost), ErrTurnstileVerificationFailed,
				"subsite tenant context MUST reject %q", crossHost)
		}
	})
}
