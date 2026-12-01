package repository

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type PricingServiceSuite struct {
	suite.Suite
	ctx    context.Context
	srv    *httptest.Server
	client *pricingRemoteClient
}

func (s *PricingServiceSuite) SetupTest() {
	s.ctx = context.Background()
	client, ok := NewPricingRemoteClientWithPolicy("", false, urlvalidator.OutboundPolicy{AllowPrivate: true}).(*pricingRemoteClient)
	require.True(s.T(), ok, "type assertion failed")
	s.client = client
}

func (s *PricingServiceSuite) TearDownTest() {
	if s.srv != nil {
		s.srv.Close()
		s.srv = nil
	}
}

func (s *PricingServiceSuite) setupServer(handler http.HandlerFunc) {
	s.srv = newLocalTestServer(s.T(), handler)
}

func (s *PricingServiceSuite) TestFetchPricingJSON_Success() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))

	body, err := s.client.FetchPricingJSON(s.ctx, s.srv.URL+"/ok")
	require.NoError(s.T(), err, "FetchPricingJSON")
	require.Equal(s.T(), `{"ok":true}`, string(body), "body mismatch")
}

func (s *PricingServiceSuite) TestFetchPricingJSON_NonOKStatus() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	_, err := s.client.FetchPricingJSON(s.ctx, s.srv.URL+"/err")
	require.Error(s.T(), err, "expected error for non-200 status")
}

func (s *PricingServiceSuite) TestFetchHashText_ParsesFields() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hashfile":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("abc123  model_prices.json\n"))
		case "/hashonly":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("def456\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	hash, err := s.client.FetchHashText(s.ctx, s.srv.URL+"/hashfile")
	require.NoError(s.T(), err, "FetchHashText")
	require.Equal(s.T(), "abc123", hash, "hash mismatch")

	hash2, err := s.client.FetchHashText(s.ctx, s.srv.URL+"/hashonly")
	require.NoError(s.T(), err, "FetchHashText")
	require.Equal(s.T(), "def456", hash2, "hash mismatch")
}

func (s *PricingServiceSuite) TestFetchHashText_NonOKStatus() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))

	_, err := s.client.FetchHashText(s.ctx, s.srv.URL+"/nope")
	require.Error(s.T(), err, "expected error for non-200 status")
}

func (s *PricingServiceSuite) TestFetchPricingJSON_InvalidURL() {
	_, err := s.client.FetchPricingJSON(s.ctx, "://invalid-url")
	require.Error(s.T(), err, "expected error for invalid URL")
}

func (s *PricingServiceSuite) TestFetchHashText_EmptyBody() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		// empty body
	}))

	hash, err := s.client.FetchHashText(s.ctx, s.srv.URL+"/empty")
	require.NoError(s.T(), err, "FetchHashText empty body should not error")
	require.Equal(s.T(), "", hash, "expected empty hash")
}

func (s *PricingServiceSuite) TestFetchHashText_WhitespaceOnly() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("   \n"))
	}))

	hash, err := s.client.FetchHashText(s.ctx, s.srv.URL+"/ws")
	require.NoError(s.T(), err, "FetchHashText whitespace body should not error")
	require.Equal(s.T(), "", hash, "expected empty hash after trimming")
}

func (s *PricingServiceSuite) TestFetchPricingJSON_ContextCancel() {
	started := make(chan struct{})
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))

	ctx, cancel := context.WithCancel(s.ctx)

	done := make(chan error, 1)
	go func() {
		_, err := s.client.FetchPricingJSON(ctx, s.srv.URL+"/block")
		done <- err
	}()

	<-started
	cancel()

	err := <-done
	require.Error(s.T(), err)
}

func TestNewPricingRemoteClient_InvalidProxy_NoFallback(t *testing.T) {
	client := NewPricingRemoteClient("://bad", false)
	_, ok := client.(*pricingRemoteClientError)
	require.True(t, ok, "should return error client when proxy is invalid and fallback disabled")

	_, err := client.FetchPricingJSON(context.Background(), "http://example.com")
	require.Error(t, err)
	require.Contains(t, err.Error(), "proxy client init failed")
}

func TestNewPricingRemoteClient_InvalidProxy_WithFallback(t *testing.T) {
	client := NewPricingRemoteClient("://bad", true)
	_, ok := client.(*pricingRemoteClient)
	require.True(t, ok, "should fallback to direct client when allowed")
}

func (s *PricingServiceSuite) TestFetchPricingJSONConditional_ETagAndNotModified() {
	var (
		mu              sync.Mutex
		seenIfNoneMatch []string
	)
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inm := r.Header.Get("If-None-Match")
		mu.Lock()
		seenIfNoneMatch = append(seenIfNoneMatch, inm)
		mu.Unlock()
		if inm == `"etag-v1"` {
			w.Header().Set("ETag", `"etag-v1"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-v1"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"openai":{"models":{"gpt-5.4":{"cost":{"input":2.5,"output":15}}}}}`))
	}))

	res1, err := s.client.FetchPricingJSONConditional(s.ctx, s.srv.URL+"/api.json", "")
	require.NoError(s.T(), err)
	require.False(s.T(), res1.NotModified)
	require.Equal(s.T(), `"etag-v1"`, res1.ETag)
	require.Contains(s.T(), string(res1.Body), `"gpt-5.4"`)

	res2, err := s.client.FetchPricingJSONConditional(s.ctx, s.srv.URL+"/api.json", res1.ETag)
	require.NoError(s.T(), err)
	require.True(s.T(), res2.NotModified)
	require.Equal(s.T(), `"etag-v1"`, res2.ETag)
	require.Empty(s.T(), res2.Body)
	mu.Lock()
	got := append([]string(nil), seenIfNoneMatch...)
	mu.Unlock()
	require.Equal(s.T(), []string{"", `"etag-v1"`}, got)
}

func (s *PricingServiceSuite) TestFetchPricingJSONConditional_RejectsUnsolicited304() {
	s.setupServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	}))

	_, err := s.client.FetchPricingJSONConditional(s.ctx, s.srv.URL+"/api.json", "")
	require.Error(s.T(), err)
	require.Contains(s.T(), err.Error(), "304")
}

func TestPricingRemoteClient_DefaultPolicyBlocksLoopback(t *testing.T) {
	srv := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	client := NewPricingRemoteClient("", false)
	_, err := client.FetchPricingJSON(context.Background(), srv.URL+"/ok")
	require.Error(t, err, "default pricing client must reject loopback targets via urlvalidator safe dial")
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
}

func TestPricingRemoteClient_LoopbackProxyCanDialPublicTarget(t *testing.T) {
	proxyCalled := make(chan string, 1)
	proxySrv := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalled <- r.Host
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"openai":{"models":{"gpt-5.4":{"cost":{"input":2.5,"output":15}}}}}`))
	}))
	defer proxySrv.Close()

	// Configured loopback proxy must not be blocked by the catalog public-only dialer,
	// while a public IP target passes catalog target validation and private targets are still blocked.
	client := NewPricingRemoteClientWithOptions(proxySrv.URL, false, urlvalidator.OutboundPolicy{AllowPrivate: false}, false, nil)
	body, err := client.FetchPricingJSON(context.Background(), "http://93.184.216.34/api.json")
	require.NoError(t, err)
	require.Contains(t, string(body), `"gpt-5.4"`)
	require.Equal(t, "93.184.216.34", <-proxyCalled)

	_, err = client.FetchPricingJSON(context.Background(), "http://127.0.0.1/api.json")
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
}

func TestPricingRedirectGuard_BlocksHTTPSDowngradeAndUnlistedHost(t *testing.T) {
	guard := pricingRedirectGuard(urlvalidator.OutboundPolicy{AllowPrivate: true}, true, []string{"models.dev"})
	httpsURL, err := url.Parse("https://models.dev/api.json")
	require.NoError(t, err)
	httpURL, err := url.Parse("http://models.dev/api.json")
	require.NoError(t, err)
	unlistedURL, err := url.Parse("https://evil.example.com/api.json")
	require.NoError(t, err)
	allowedURL, err := url.Parse("https://models.dev/v2/api.json")
	require.NoError(t, err)

	err = guard(
		&http.Request{URL: httpURL},
		[]*http.Request{{URL: httpsURL}},
	)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)

	err = guard(
		&http.Request{URL: unlistedURL},
		[]*http.Request{{URL: httpsURL}},
	)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)

	err = guard(
		&http.Request{URL: allowedURL},
		[]*http.Request{{URL: httpsURL}},
	)
	require.NoError(t, err)
}

func TestPricingServiceSuite(t *testing.T) {
	suite.Run(t, new(PricingServiceSuite))
}
