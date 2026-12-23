package repository

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestFilterSchedulerCredentialsKeepsSubscriptionPlanType(t *testing.T) {
	filtered := filterSchedulerCredentials(map[string]any{
		"plan_type":     "plus",
		"access_token":  "secret-access-token",
		"refresh_token": "secret-refresh-token",
	})

	require.Equal(t, "plus", filtered["plan_type"])
	require.NotContains(t, filtered, "access_token")
	require.NotContains(t, filtered, "refresh_token")
}

func TestSchedulerMetadataAccountKeepsOpenAISubscriptionIdentity(t *testing.T) {
	account := service.Account{
		ID:       24,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"plan_type":    "plus",
			"access_token": "secret-access-token",
		},
	}

	metadata := buildSchedulerMetadataAccount(account)

	require.True(t, metadata.IsOpenAIChatGPTSubscription())
	require.Empty(t, metadata.GetCredential("access_token"))
}

func TestSchedulerMetadataAccountKeepsGrokSubscriptionTier(t *testing.T) {
	jwt := func(tier int) string {
		return "e30." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"tier":%d}`, tier))) + ".signature"
	}

	// Live JWT tier takes precedence over saved credential, without leaking access_token.
	liveAcc := service.Account{
		ID:       25,
		Platform: service.PlatformGrok,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":      jwt(7),
			"subscription_tier": "free",
		},
	}
	metaLive := buildSchedulerMetadataAccount(liveAcc)
	require.Equal(t, "supergrok_plus", metaLive.Credentials["subscription_tier"])
	require.Empty(t, metaLive.GetCredential("access_token"))

	// Saved credential fallback when JWT is absent/malformed.
	savedAcc := service.Account{
		ID:       26,
		Platform: service.PlatformGrok,
		Type:     service.AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":      "invalid",
			"subscription_tier": "supergrok_plus",
		},
	}
	metaSaved := buildSchedulerMetadataAccount(savedAcc)
	require.Equal(t, "supergrok_plus", metaSaved.Credentials["subscription_tier"])
	require.Empty(t, metaSaved.GetCredential("access_token"))
}

func TestSchedulerMetadataAccountProjectsUpstreamBillingProbe(t *testing.T) {
	lastError := strings.Repeat("upstream diagnostic ", 512)
	probe := map[string]any{
		"status": "ok",
		"data": map[string]any{
			"billing_scope":             "token",
			"resolved_rate_multiplier":  0.03,
			"peak_rate_enabled":         true,
			"peak_start":                "09:00",
			"peak_end":                  "18:00",
			"peak_rate_multiplier":      2.0,
			"timezone":                  "Asia/Shanghai",
			"effective_rate_multiplier": 0.03,
			"remote_diagnostic":         lastError,
		},
		"received_at":   "2026-07-13T10:00:00Z",
		"fresh_until":   "2026-07-13T11:00:00Z",
		"next_probe_at": "2026-07-13T10:30:00Z",
		"http_status":   502,
		"last_error":    lastError,
	}
	account := service.Account{
		ID: 42,
		Extra: map[string]any{
			"upstream_billing_probe": probe,
			"unused_large_field":     "drop-me",
		},
	}

	metadata := buildSchedulerMetadataAccount(account)
	fullPayload, metaPayload, err := marshalSchedulerCacheAccount(account)
	require.NoError(t, err)

	filtered, ok := metadata.Extra["upstream_billing_probe"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "ok", filtered["status"])
	require.Equal(t, "2026-07-13T10:00:00Z", filtered["received_at"])
	require.Equal(t, "2026-07-13T11:00:00Z", filtered["fresh_until"])
	require.Equal(t, "2026-07-13T10:30:00Z", filtered["next_probe_at"])
	require.NotContains(t, filtered, "http_status")
	require.NotContains(t, filtered, "last_error")
	filteredData, ok := filtered["data"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "token", filteredData["billing_scope"])
	require.Equal(t, 0.03, filteredData["resolved_rate_multiplier"])
	require.Equal(t, true, filteredData["peak_rate_enabled"])
	require.Equal(t, "09:00", filteredData["peak_start"])
	require.Equal(t, "18:00", filteredData["peak_end"])
	require.Equal(t, 2.0, filteredData["peak_rate_multiplier"])
	require.Equal(t, "Asia/Shanghai", filteredData["timezone"])
	require.NotContains(t, filteredData, "effective_rate_multiplier")
	require.NotContains(t, filteredData, "remote_diagnostic")
	require.NotContains(t, metadata.Extra, "unused_large_field")
	require.Contains(t, string(fullPayload), lastError)
	require.NotContains(t, string(metaPayload), "last_error")
	require.Less(t, len(metaPayload)*4, len(fullPayload))
}

func TestSchedulerMetadataAccountDropsInvalidUpstreamBillingProbe(t *testing.T) {
	for _, probe := range []any{
		"invalid",
		map[string]any{},
		map[string]any{"status": ""},
	} {
		metadata := buildSchedulerMetadataAccount(service.Account{
			Extra: map[string]any{service.UpstreamBillingProbeExtraKey: probe},
		})

		require.NotContains(t, metadata.Extra, service.UpstreamBillingProbeExtraKey)
	}
}

// #436: the scheduler reads account metadata from the sched:meta projection, not
// from the full credentials payload. openai_capabilities must survive that
// projection or every snapshot-only scheduling decision rejects the account.
func TestFilterSchedulerCredentialsKeepsOpenAICapabilities(t *testing.T) {
	capabilities := map[string]any{"seedance": true}
	filtered := filterSchedulerCredentials(map[string]any{
		"openai_capabilities": capabilities,
		"access_token":        "secret-access-token",
	})

	require.Equal(t, capabilities, filtered["openai_capabilities"])
	require.NotContains(t, filtered, "access_token")
}

func TestSeedanceSchedulerMetadataKeepsCapability(t *testing.T) {
	account := service.Account{
		ID:       1106,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":             "ark-secret",
			"base_url":            "https://ark.cn-beijing.volces.com/api/v3",
			"openai_capabilities": map[string]any{"seedance": true},
		},
	}
	require.True(t, account.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilitySeedance))

	metadata := buildSchedulerMetadataAccount(account)

	require.True(t, metadata.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilitySeedance),
		"snapshot-only scheduling must keep the operator capability opt-in")
	require.NotContains(t, metadata.Credentials, "access_token")
}

// GetSnapshot serves sched:meta, not the full account payload. Decode the exact
// metadata payload a cache hit yields and require the capability gate to agree
// with the DB fallback path (which hydrates full credentials).
func TestSeedanceSchedulerSnapshotMetadataKeepsCapability(t *testing.T) {
	account := service.Account{
		ID:       1107,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":             "ark-secret",
			"base_url":            "https://ark.cn-beijing.volces.com/api/v3",
			"openai_capabilities": map[string]any{"seedance": true},
		},
	}
	fullPayload, metaPayload, err := marshalSchedulerCacheAccount(account)
	require.NoError(t, err)

	fromDBFallback := account
	require.True(t, fromDBFallback.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilitySeedance))

	cached, err := decodeCachedAccount(metaPayload)
	require.NoError(t, err)
	require.True(t, cached.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilitySeedance),
		"snapshot hit and DB fallback must agree on capability eligibility")
	require.NotContains(t, string(metaPayload), "access_token")
	require.Contains(t, string(fullPayload), "ark-secret")
}

// The projection must also preserve capability exclusions: dropping the field
// makes openAIEndpointCapabilitySet report "not configured", which fails open
// for every capability the operator did not grant (chat-only accounts would be
// admitted for embeddings on the snapshot path).
func TestSeedanceSchedulerSnapshotPreservesCapabilityExclusions(t *testing.T) {
	account := service.Account{
		ID:       1108,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":             "ark-secret",
			"base_url":            "https://api.example.com/v1",
			"openai_capabilities": []any{"chat_completions"},
		},
	}
	require.False(t, account.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityEmbeddings))
	require.True(t, account.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityChatCompletions))

	_, metaPayload, err := marshalSchedulerCacheAccount(account)
	require.NoError(t, err)
	cached, err := decodeCachedAccount(metaPayload)
	require.NoError(t, err)

	require.True(t, cached.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityChatCompletions))
	require.False(t, cached.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityEmbeddings),
		"a chat-only account must not be admitted for embeddings on the snapshot path")
}

func TestDecodeCachedAccountCacheHitIsolationAndContentInvalidation(t *testing.T) {
	rate := 1.5
	load := 8
	proxyID := int64(77)
	now := time.Now().UTC().Truncate(time.Second)
	account := service.Account{
		ID:             90101,
		Name:           "acct-isolation",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Concurrency:    4,
		Priority:       10,
		RateMultiplier: &rate,
		LoadFactor:     &load,
		ProxyID:        &proxyID,
		Status:         service.StatusActive,
		Schedulable:    true,
		LastUsedAt:     &now,
		Credentials: map[string]any{
			"api_key":             "test-key-must-not-leak",
			"base_url":            "https://api.example.com/v1",
			"openai_capabilities": map[string]any{"chat_completions": true},
			"header_overrides":    map[string]any{"X-Custom": "v1"},
		},
		Extra: map[string]any{
			"quota_used": 1.25,
			"nested":     map[string]any{"tags": []any{"a", "b"}},
		},
		Proxy: &service.Proxy{
			ID:       77,
			Protocol: "http",
			Host:     "proxy.example.internal",
			Port:     8080,
		},
		GroupIDs: []int64{1, 2},
		AccountGroups: []service.AccountGroup{
			{AccountID: 90101, GroupID: 1, Priority: 5},
		},
	}

	fullPayload, err := json.Marshal(account)
	require.NoError(t, err)
	rawStr := string(fullPayload)

	// Populate via string path, then mutate every mutable field/map/slice/pointer.
	first, err := decodeCachedAccount(rawStr)
	require.NoError(t, err)
	first.Credentials["api_key"] = "mutated-key"
	firstCaps, ok := first.Credentials["openai_capabilities"].(map[string]any)
	require.True(t, ok)
	firstCaps["chat_completions"] = false
	first.Extra["quota_used"] = 999.0
	firstNested, ok := first.Extra["nested"].(map[string]any)
	require.True(t, ok)
	firstTags, ok := firstNested["tags"].([]any)
	require.True(t, ok)
	firstTags[0] = "mutated"
	*first.RateMultiplier = 9.0
	*first.LoadFactor = 99
	later := now.Add(time.Hour)
	require.NoError(t, applySchedulerLastUsed(first, strconv.FormatInt(later.UnixMilli(), 10)))
	first.Proxy.Host = "mutated.host"
	first.GroupIDs[0] = 999
	first.AccountGroups[0].Priority = 999

	// Second decode (both string and []byte) must be 100% isolated from caller mutations.
	for _, input := range []any{rawStr, fullPayload} {
		second, decodeErr := decodeCachedAccount(input)
		require.NoError(t, decodeErr)
		require.Equal(t, "test-key-must-not-leak", second.Credentials["api_key"])
		secondCaps, capsOK := second.Credentials["openai_capabilities"].(map[string]any)
		require.True(t, capsOK)
		require.Equal(t, true, secondCaps["chat_completions"])
		require.Equal(t, 1.25, second.Extra["quota_used"])
		secondNested, nestedOK := second.Extra["nested"].(map[string]any)
		require.True(t, nestedOK)
		secondTags, tagsOK := secondNested["tags"].([]any)
		require.True(t, tagsOK)
		require.Equal(t, "a", secondTags[0])
		require.Equal(t, 1.5, *second.RateMultiplier)
		require.Equal(t, 8, *second.LoadFactor)
		require.Equal(t, now, *second.LastUsedAt)
		require.Equal(t, "proxy.example.internal", second.Proxy.Host)
		require.Equal(t, []int64{1, 2}, second.GroupIDs)
		require.Equal(t, 5, second.AccountGroups[0].Priority)
	}

	// Any byte change in the payload must miss the cache and return updated fields.
	account.Name = "acct-updated"
	updatedPayload, err := json.Marshal(account)
	require.NoError(t, err)
	updated, err := decodeCachedAccount(string(updatedPayload))
	require.NoError(t, err)
	require.Equal(t, "acct-updated", updated.Name)

	// Invalid payloads and unexpected types must still fail cleanly.
	_, err = decodeCachedAccount("{broken")
	require.Error(t, err)
	_, err = decodeCachedAccount(12345)
	require.Error(t, err)
}

func TestDecodeCachedAccountConcurrentRace(t *testing.T) {
	account := service.Account{
		ID:          90202,
		Name:        "acct-race",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"api_key":             "test-key-race-safe",
			"openai_capabilities": map[string]any{"chat_completions": true},
			"model_mapping":       map[string]any{"gpt-5": "gpt-5"},
			"header_overrides":    map[string]any{"X-Race": "ok"},
		},
		Extra: map[string]any{
			"quota_used": 0.5,
		},
		GroupIDs: []int64{10, 20},
	}
	payload, err := json.Marshal(account)
	require.NoError(t, err)
	rawStr := string(payload)

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				var decoded *service.Account
				var decodeErr error
				if (id+i)%2 == 0 {
					decoded, decodeErr = decodeCachedAccount(rawStr)
				} else {
					decoded, decodeErr = decodeCachedAccount(payload)
				}
				require.NoError(t, decodeErr)
				decoded.Credentials["api_key"] = "mutated"
				decoded.Extra["quota_used"] = float64(id)
				decoded.GroupIDs[0] = int64(id)
				_ = decoded.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityChatCompletions)
				_ = decoded.GetMappedModel("gpt-5")
				ts := time.Now().UTC().Add(time.Duration(i) * time.Second).UnixMilli()
				require.NoError(t, applySchedulerLastUsed(decoded, strconv.FormatInt(ts, 10)))
			}
		}(g)
	}
	wg.Wait()
}

func TestSchedulerMetadataAccountProjectsCodexVideoReadFields(t *testing.T) {
	oauthAccount := service.Account{
		ID:       88,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Status:   service.StatusActive,
		Credentials: map[string]any{
			"plan_type":          "plus",
			"chatgpt_account_id": "acct-chatgpt-plus-1",
			"access_token":       "secret-oauth-token",
			"refresh_token":      "secret-refresh-token",
		},
		Extra: map[string]any{
			service.CodexVideoReadBridgeExtraKey:      "force_on",
			service.OpenAIVideoReadBridgeModeExtraKey: service.OpenAIVideoReadBridgeModeOAuthMCP,
			"unused_telemetry_blob":                   "drop-me",
		},
	}

	metaOAuth := buildSchedulerMetadataAccount(oauthAccount)
	require.Equal(t, "acct-chatgpt-plus-1", metaOAuth.GetChatGPTAccountID())
	require.Empty(t, metaOAuth.GetCredential("access_token"))
	require.Empty(t, metaOAuth.GetCredential("refresh_token"))
	require.NotNil(t, metaOAuth.CodexVideoReadBridgeOverride())
	require.True(t, *metaOAuth.CodexVideoReadBridgeOverride())
	require.Equal(t, service.OpenAIVideoReadBridgeModeOAuthMCP, metaOAuth.OpenAIVideoReadBridgeMode())
	require.True(t, metaOAuth.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityCodexVideoRead))
	require.NotContains(t, metaOAuth.Extra, "unused_telemetry_blob")

	apiKeyAccount := service.Account{
		ID:       89,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Status:   service.StatusActive,
		Credentials: map[string]any{
			"api_key": "test-placeholder-credential",
		},
		Extra: map[string]any{
			service.CodexVideoReadBridgeExtraKey:      true,
			service.OpenAIVideoReadBridgeModeExtraKey: service.OpenAIVideoReadBridgeModeUpstreamRelay,
			"openai_responses_mode":                   "force_responses",
		},
	}
	metaKey := buildSchedulerMetadataAccount(apiKeyAccount)
	require.NotNil(t, metaKey.CodexVideoReadBridgeOverride())
	require.True(t, *metaKey.CodexVideoReadBridgeOverride())
	require.Equal(t, service.OpenAIVideoReadBridgeModeUpstreamRelay, metaKey.OpenAIVideoReadBridgeMode())
	require.True(t, metaKey.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityCodexVideoRead))

	patAccount := service.Account{
		ID:       90,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Status:   service.StatusActive,
		Credentials: map[string]any{
			"chatgpt_account_id": "acct-pat-90",
			"openai_auth_mode":   service.OpenAIAuthModePersonalAccessToken,
		},
	}
	metaPAT := buildSchedulerMetadataAccount(patAccount)
	require.True(t, metaPAT.IsOpenAIPersonalAccessToken())
	require.False(t, metaPAT.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityCodexVideoRead))
}

func BenchmarkDecodeCachedAccount(b *testing.B) {
	rate := 1.25
	now := time.Now().UTC()
	account := service.Account{
		ID:             90303,
		Name:           "bench-account",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeOAuth,
		Concurrency:    10,
		Priority:       5,
		RateMultiplier: &rate,
		Status:         service.StatusActive,
		Schedulable:    true,
		LastUsedAt:     &now,
		Credentials: map[string]any{
			"api_key":             "test-bench-credential-value",
			"base_url":            "https://api.example.com/v1",
			"plan_type":           "plus",
			"model_mapping":       map[string]any{"gpt-5.4": "gpt-5.4", "gpt-5.5": "gpt-5.5"},
			"openai_capabilities": map[string]any{"chat_completions": true, "responses": true},
		},
		Extra: map[string]any{
			"quota_limit":           100.0,
			"quota_used":            25.5,
			"base_rpm":              60.0,
			"codex_5h_used_percent": 12.0,
			"codex_7d_used_percent": 30.0,
		},
		GroupIDs: []int64{1, 2, 3},
	}
	payload, err := json.Marshal(account)
	require.NoError(b, err)
	rawStr := string(payload)

	b.Run("unmarshal_direct", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var acc service.Account
			if err := json.Unmarshal([]byte(rawStr), &acc); err != nil {
				b.Fatal(err)
			}
		}
	})
	// Warm the cache.
	_, err = decodeCachedAccount(rawStr)
	require.NoError(b, err)
	b.Run("cached_hit", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := decodeCachedAccount(rawStr); err != nil {
				b.Fatal(err)
			}
		}
	})
}
