//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

type privacyProxyRepoStub struct {
	*proxyRepoStub
	proxies map[int64]*Proxy
	err     error
}

func (r *privacyProxyRepoStub) GetByID(_ context.Context, id int64) (*Proxy, error) {
	if r.err != nil {
		return nil, r.err
	}
	p, ok := r.proxies[id]
	if !ok {
		return nil, ErrProxyNotFound
	}
	cp := *p
	return &cp, nil
}

type privacyAccountRepoStub struct {
	AccountRepository
	updateCalls atomic.Int32
}

func (r *privacyAccountRepoStub) UpdateExtra(_ context.Context, _ int64, _ map[string]any) error {
	r.updateCalls.Add(1)
	return nil
}

func TestAdminAccountPrivacy_FailClosedOnProxyLookupError_AllFourSites(t *testing.T) {
	missingProxyID := int64(404)
	subsiteID := int64(99)
	subsiteProxyID := int64(500)

	cases := []struct {
		name      string
		proxyID   *int64
		proxyRepo ProxyRepository
	}{
		{
			name:      "proxy not found",
			proxyID:   &missingProxyID,
			proxyRepo: &privacyProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, proxies: map[int64]*Proxy{}},
		},
		{
			name:      "proxy repo error",
			proxyID:   &missingProxyID,
			proxyRepo: &privacyProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, err: errors.New("db down")},
		},
		{
			name:      "nil proxy repo",
			proxyID:   &missingProxyID,
			proxyRepo: nil,
		},
		{
			name:    "cross-tenant subsite proxy rejected for main-site account",
			proxyID: &subsiteProxyID,
			proxyRepo: &privacyProxyRepoStub{
				proxyRepoStub: &proxyRepoStub{},
				proxies: map[int64]*Proxy{
					subsiteProxyID: {ID: subsiteProxyID, Protocol: "http", Host: "proxy.example", Port: 8080, SubsiteID: &subsiteID},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var factoryCalls atomic.Int32
			factory := PrivacyClientFactory(func(proxyURL string) (*req.Client, error) {
				factoryCalls.Add(1)
				return nil, errors.New("unexpected client creation")
			})
			accRepo := &privacyAccountRepoStub{}
			svc := &adminServiceImpl{
				accountRepo:          accRepo,
				proxyRepo:            tc.proxyRepo,
				privacyClientFactory: factory,
			}

			openAIAcc := &Account{
				ID:          11,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeOAuth,
				ProxyID:     tc.proxyID,
				Credentials: map[string]any{"access_token": "tok-1"},
			}
			require.Empty(t, svc.EnsureOpenAIPrivacy(context.Background(), openAIAcc))
			require.Empty(t, svc.ForceOpenAIPrivacy(context.Background(), openAIAcc))
			require.Zero(t, factoryCalls.Load(), "OpenAI privacy endpoints must NEVER fall back to direct IP when proxy resolution fails")
			require.Nil(t, openAIAcc.Proxy)

			// For Antigravity, use a pre-canceled context so that if setAntigravityPrivacy were
			// erroneously invoked it would return AntigravityPrivacyFailed instead of "".
			canceledCtx, cancel := context.WithCancel(context.Background())
			cancel()
			agAcc := &Account{
				ID:          22,
				Platform:    PlatformAntigravity,
				Type:        AccountTypeOAuth,
				ProxyID:     tc.proxyID,
				Credentials: map[string]any{"access_token": "tok-2", "project_id": "proj-1"},
			}
			require.Empty(t, svc.EnsureAntigravityPrivacy(canceledCtx, agAcc))
			require.Empty(t, svc.ForceAntigravityPrivacy(canceledCtx, agAcc))
			require.Zero(t, accRepo.updateCalls.Load(), "Antigravity privacy endpoints must NEVER proceed when proxy resolution fails")
			require.Nil(t, agAcc.Proxy)
		})
	}
}

func TestAdminAccountPrivacy_ConcurrentSharedAccountNoRaceAndUsesResolvedProxy(t *testing.T) {
	proxyID := int64(77)
	var seenProxyURLs sync.Map
	factory := PrivacyClientFactory(func(proxyURL string) (*req.Client, error) {
		seenProxyURLs.Store(proxyURL, true)
		return nil, errors.New("stop before outbound network call")
	})
	accRepo := &privacyAccountRepoStub{}
	repo := &privacyProxyRepoStub{
		proxyRepoStub: &proxyRepoStub{},
		proxies: map[int64]*Proxy{
			proxyID: {ID: proxyID, Protocol: "http", Host: "198.51.100.10", Port: 8080},
		},
	}
	svc := &adminServiceImpl{
		accountRepo:          accRepo,
		proxyRepo:            repo,
		privacyClientFactory: factory,
	}

	// Shared *Account pointer with Proxy==nil read concurrently from multiple goroutines.
	// ResolveAccountProxyURLReadOnly must not mutate shared.Proxy (race-free under -race).
	shared := &Account{
		ID:          33,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		ProxyID:     &proxyID,
		Credentials: map[string]any{"access_token": "tok-concurrent"},
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			url, err := ResolveAccountProxyURLReadOnly(context.Background(), shared, repo)
			require.NoError(t, err)
			require.Equal(t, "http://198.51.100.10:8080", url)
			// Also call EnsureOpenAIPrivacy concurrently on the same pointer with already-canceled ctx
			// (returns quickly without hitting external openai host while exercising resolvePrivacyProxyURL).
			canceled, cancel := context.WithCancel(context.Background())
			cancel()
			_ = svc.EnsureOpenAIPrivacy(canceled, shared)
		}()
	}
	wg.Wait()

	require.Nil(t, shared.Proxy, "read-only proxy resolution must not mutate shared *Account.Proxy")
	_, sawExpected := seenProxyURLs.Load("http://198.51.100.10:8080")
	require.True(t, sawExpected, "privacyClientFactory must receive the resolved proxy URL")
}
