//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestTurnstileService_HostnameValidation_SplitDomainAndSecurity(t *testing.T) {
	t.Run("split_domain_only_api_base_url_configured_allows_request_host_and_blocks_replay", func(t *testing.T) {
		settings := &settingRepoStub{
			values: map[string]string{
				SettingKeyAPIBaseURL: "https://api.example.com",
			},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := NewTurnstileService(NewSettingService(settings, &config.Config{}), verifier)
		svc.SetSubsiteDomainChecker(stubActiveDomainChecker{
			"sub.example.com": true,
		})

		// Frontend on example.com behind nginx (Host: example.com), api_base_url is api.example.com (Issue #940)
		reqMainCtx := WithTurnstileRequestHost(context.Background(), "example.com")
		require.NoError(t, svc.validateVerifiedHostname(reqMainCtx, "example.com"))
		require.NoError(t, svc.validateVerifiedHostname(reqMainCtx, "EXAMPLE.COM."))
		require.NoError(t, svc.validateVerifiedHostname(reqMainCtx, "www.example.com"))
		require.NoError(t, svc.validateVerifiedHostname(reqMainCtx, "api.example.com"))

		// Frontend on www.example.com (Host: www.example.com:443)
		reqWWWCtx := WithTurnstileRequestHost(context.Background(), "www.example.com:443")
		require.NoError(t, svc.validateVerifiedHostname(reqWWWCtx, "www.example.com"))
		require.NoError(t, svc.validateVerifiedHostname(reqWWWCtx, "example.com"))
		require.NoError(t, svc.validateVerifiedHostname(reqWWWCtx, "api.example.com"))

		// Completely different panel domain (panel.brand.net) with separate api_base_url (api.example.com)
		reqOtherPanelCtx := WithTurnstileRequestHost(context.Background(), "panel.brand.net")
		require.NoError(t, svc.validateVerifiedHostname(reqOtherPanelCtx, "panel.brand.net"))
		require.ErrorIs(t, svc.validateVerifiedHostname(reqOtherPanelCtx, "brand.net"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(reqOtherPanelCtx, "evil.brand.net"), ErrTurnstileVerificationFailed)

		// Cross-site token replay MUST be rejected
		for _, badHost := range []string{
			"evil.example.com",
			"attacker.test",
			"www.www.example.com",
			"sub.example.com",
			"SUB.EXAMPLE.COM.",
			"localhost",
			"127.0.0.1",
		} {
			require.ErrorIs(t, svc.validateVerifiedHostname(reqMainCtx, badHost), ErrTurnstileVerificationFailed,
				"host %q must be rejected on main-site split-domain request", badHost)
		}

		// Even if Host header is spoofed to an active subsite domain on main-site ingress,
		// main-site Turnstile check MUST NEVER accept an active subsite token.
		spoofSubHostCtx := WithTurnstileRequestHost(context.Background(), "sub.example.com")
		require.ErrorIs(t, svc.validateVerifiedHostname(spoofSubHostCtx, "sub.example.com"), ErrTurnstileVerificationFailed)

		// Loopback / IP / single-label Host header downgrade attempt MUST fail closed
		// when api_base_url is configured (only api_base_url remains allowed, never evil.test).
		for _, nonDomainHost := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080", "sub2api:8080"} {
			downgradeCtx := WithTurnstileRequestHost(context.Background(), nonDomainHost)
			require.ErrorIs(t, svc.validateVerifiedHostname(downgradeCtx, "evil.test"), ErrTurnstileVerificationFailed,
				"Host %q must not downgrade validation to allow evil.test", nonDomainHost)
			require.NoError(t, svc.validateVerifiedHostname(downgradeCtx, "api.example.com"))
		}
	})

	t.Run("single_domain_deployment_with_api_base_url_only", func(t *testing.T) {
		settings := &settingRepoStub{
			values: map[string]string{
				SettingKeyAPIBaseURL: "https://example.com",
			},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := NewTurnstileService(NewSettingService(settings, &config.Config{}), verifier)

		reqCtx := WithTurnstileRequestHost(context.Background(), "example.com")
		require.NoError(t, svc.validateVerifiedHostname(reqCtx, "example.com"))
		require.NoError(t, svc.validateVerifiedHostname(reqCtx, "www.example.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(reqCtx, "evil.example.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(reqCtx, "attacker.com"), ErrTurnstileVerificationFailed)

		// Non-HTTP context without request host still enforces single-domain api_base_url (+ www alias)
		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "example.com"))
		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "www.example.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(context.Background(), "evil.example.com"), ErrTurnstileVerificationFailed)
	})

	t.Run("explicit_frontend_url_enforces_strict_allowlist_and_blocks_host_spoofing", func(t *testing.T) {
		settings := &settingRepoStub{
			values: map[string]string{
				SettingKeyFrontendURL: "https://example.com",
				SettingKeyAPIBaseURL:  "https://api.example.com",
			},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := NewTurnstileService(NewSettingService(settings, &config.Config{}), verifier)

		// Configured frontend_url (+ www sibling) and api_base_url pass regardless of Host header
		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "example.com"))
		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "www.example.com"))
		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "api.example.com"))

		// Spoofed Host: evil.attacker.com MUST NOT bypass explicit frontend_url allowlist
		spoofedCtx := WithTurnstileRequestHost(context.Background(), "evil.attacker.com")
		require.ErrorIs(t, svc.validateVerifiedHostname(spoofedCtx, "evil.attacker.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(spoofedCtx, "evil.example.com"), ErrTurnstileVerificationFailed)
		require.NoError(t, svc.validateVerifiedHostname(spoofedCtx, "example.com"))
	})

	t.Run("www_frontend_url_allows_apex_and_respects_public_suffix_boundaries", func(t *testing.T) {
		settings := &settingRepoStub{
			values: map[string]string{
				SettingKeyFrontendURL: "https://www.example.co.uk",
			},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := NewTurnstileService(NewSettingService(settings, &config.Config{}), verifier)

		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "www.example.co.uk"))
		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "example.co.uk"))
		require.ErrorIs(t, svc.validateVerifiedHostname(context.Background(), "evil.example.co.uk"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(context.Background(), "co.uk"), ErrTurnstileVerificationFailed)

		// Public suffix with www prefix must NEVER strip to bare public suffix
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
		settings := &settingRepoStub{
			values: map[string]string{
				SettingKeyAPIBaseURL: "https://api.example.com",
			},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := NewTurnstileService(NewSettingService(settings, cfg), verifier)

		// Cross-origin POST hits api.example.com while Turnstile solved on console.example.com
		apiHostCtx := WithTurnstileRequestHost(context.Background(), "api.example.com")
		require.NoError(t, svc.validateVerifiedHostname(apiHostCtx, "console.example.com"))
		require.NoError(t, svc.validateVerifiedHostname(apiHostCtx, "api.example.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(apiHostCtx, "evil.example.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(apiHostCtx, "localhost"), ErrTurnstileVerificationFailed)

		// Wildcard-only CORS must NOT act as an explicit main-site allowlist nor allow evil.com
		wildcardCfg := &config.Config{
			CORS: config.CORSConfig{
				AllowedOrigins: []string{"*"},
			},
		}
		wildcardSvc := NewTurnstileService(NewSettingService(settings, wildcardCfg), verifier)
		reqCtx := WithTurnstileRequestHost(context.Background(), "example.com")
		require.NoError(t, wildcardSvc.validateVerifiedHostname(reqCtx, "example.com"))
		require.ErrorIs(t, wildcardSvc.validateVerifiedHostname(reqCtx, "evil.com"), ErrTurnstileVerificationFailed)
	})

	t.Run("no_api_base_url_and_no_frontend_url_binds_to_request_host_when_present", func(t *testing.T) {
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := NewTurnstileService(NewSettingService(&settingRepoStub{values: map[string]string{}}, &config.Config{}), verifier)
		svc.SetSubsiteDomainChecker(stubActiveDomainChecker{"sub.example.com": true})

		// HTTP request with apex Host: fresh-site.com allows fresh-site.com (+ www) and rejects evil.com
		apexReqCtx := WithTurnstileRequestHost(context.Background(), "fresh-site.com")
		require.NoError(t, svc.validateVerifiedHostname(apexReqCtx, "fresh-site.com"))
		require.NoError(t, svc.validateVerifiedHostname(apexReqCtx, "www.fresh-site.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(apexReqCtx, "evil.fresh-site.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(apexReqCtx, "evil.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(apexReqCtx, "sub.example.com"), ErrTurnstileVerificationFailed)

		// HTTP request with subdomain Host: fresh.example.com only allows exact fresh.example.com
		subReqCtx := WithTurnstileRequestHost(context.Background(), "fresh.example.com")
		require.NoError(t, svc.validateVerifiedHostname(subReqCtx, "fresh.example.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(subReqCtx, "example.com"), ErrTurnstileVerificationFailed)
		require.ErrorIs(t, svc.validateVerifiedHostname(subReqCtx, "www.fresh.example.com"), ErrTurnstileVerificationFailed)

		// Non-HTTP context without any config allows non-subsite tokens while still rejecting active subsite domains
		require.NoError(t, svc.validateVerifiedHostname(context.Background(), "fresh.example.com"))
		require.ErrorIs(t, svc.validateVerifiedHostname(context.Background(), "sub.example.com"), ErrTurnstileVerificationFailed)
	})

	t.Run("subsite_custom_domain_strictly_isolated_even_with_request_host_and_api_base_url", func(t *testing.T) {
		settings := &settingRepoStub{
			values: map[string]string{
				SettingKeyFrontendURL: "https://example.com",
				SettingKeyAPIBaseURL:  "https://api.example.com",
			},
		}
		verifier := &stubTurnstileVerifier{resp: &TurnstileVerifyResponse{Success: true}}
		svc := NewTurnstileService(NewSettingService(settings, &config.Config{}), verifier)

		subCtx := WithSubsiteTenant(
			WithTurnstileRequestHost(context.Background(), "example.com"),
			&SubsiteTenant{
				ID:           7,
				Status:       SubsiteStatusActive,
				Domain:       "partner.shop.test",
				DomainStatus: SubsiteDomainStatusActive,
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

func TestWithTurnstileRequestHost_SanitizesInvalidValues(t *testing.T) {
	for _, bad := range []string{
		"",
		"   ",
		"127.0.0.1",
		"127.0.0.1:8080",
		"[::1]:8080",
		"localhost",
		"localhost:3000",
		"sub2api:8080",
		"evil.com\r\nX-Injected: 1",
		"a.example.com, b.example.com",
		"user@example.com",
		"*.example.com",
	} {
		ctx := WithTurnstileRequestHost(context.Background(), bad)
		host, ok := TurnstileRequestHostFromContext(ctx)
		require.False(t, ok, "bad host %q should not attach", bad)
		require.Empty(t, host)
	}

	ctx := WithTurnstileRequestHost(context.Background(), "Example.COM.:443")
	host, ok := TurnstileRequestHostFromContext(ctx)
	require.True(t, ok)
	require.Equal(t, "example.com", host)
}
