package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// DeepSeek Search/Fetch are raw JSON endpoints: the client body must reach the
// upstream unchanged, the Bearer key must come from the account, and HTTP 200
// with results bills exactly one web search call.
func TestForwardDeepSeekToolsSearchPassesThrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"query":"DeepSeek V4 发布","count":5,"need_content":true,"future_field":1}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tools/search", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"ds-req-1"}},
		Body:       io.NopCloser(strings.NewReader(`{"results":[{"title":"t","url":"https://example.com"}]}`)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID:       7,
		Platform: PlatformDeepseek,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "ds-key",
			"base_url": "https://api.deepseek.com",
		},
	}

	result, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, DeepSeekToolsPathSearch, "", body)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.WebSearchCalls)
	require.Equal(t, DeepSeekToolsLabelSearch, result.Model)
	require.Equal(t, "ds-req-1", result.RequestID)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.JSONEq(t, `{"results":[{"title":"t","url":"https://example.com"}]}`, recorder.Body.String())

	require.Equal(t, "https://api.deepseek.com/v1/tools/search", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer ds-key", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, string(body), string(upstream.lastBody))
}

// Fetch uses the same pass-through path with its own label.

// 分组可以单独指定一套搜索服务：模型账号是别家、或不想让搜索吃掉模型账号
// 额度时，用 group 上的 base_url + api_key 发搜索请求。
func TestForwardDeepSeekToolsPrefersGroupSearchProvider(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	body := []byte(`{"query":"probe"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tools/search", bytes.NewReader(body))

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"results":[]}`)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID:       8,
		Platform: PlatformDeepseek,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "model-account-key",
			"base_url": "https://api.deepseek.com",
		},
	}
	groupBase := "https://search.internal"
	groupKey := "search-only-key"
	group := &Group{ID: 36, SearchProviderBaseURL: &groupBase, SearchProviderAPIKey: &groupKey}

	_, err := svc.ForwardDeepSeekTools(context.Background(), c, account, group, DeepSeekToolsPathSearch, "", body)
	require.NoError(t, err)

	require.Equal(t, "https://search.internal/v1/tools/search", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer search-only-key", upstream.lastReq.Header.Get("Authorization"))
}

func TestForwardDeepSeekToolsFetchLabelsRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"url":"https://example.com/article"}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tools/fetch", bytes.NewReader(body))

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"title":"Example","content":"# Example"}`)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID: 8, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "ds-key", "base_url": "https://api.deepseek.com"},
	}

	result, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, DeepSeekToolsPathFetch, "", body)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.WebSearchCalls)
	require.Equal(t, DeepSeekToolsLabelFetch, result.Model)
	require.Equal(t, "https://api.deepseek.com/v1/tools/fetch", upstream.lastReq.URL.String())
}

// An upstream 4xx is passed through and must not bill.
func TestForwardDeepSeekToolsUpstreamErrorIsNotBilled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tools/search", bytes.NewReader([]byte(`{"query":"x"}`)))

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusBadRequest,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"'count' must be between 1 and 50","type":"invalid_request_error"}}`)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID: 9, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "ds-key", "base_url": "https://api.deepseek.com"},
	}

	result, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, DeepSeekToolsPathSearch, "", []byte(`{"query":"x"}`))

	require.NoError(t, err)
	require.Nil(t, result, "a failed upstream call must not bill")
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Contains(t, recorder.Body.String(), "between 1 and 50")
}

func TestForwardDeepSeekToolsClientErrorRelayFingerprint(t *testing.T) {
	const response = `{"error":{"message":"invalid OCR purpose (request id: 20260101000000000000000000aaaaaaSyntheticC3)","type":"new_api_error","param":"","code":"invalid_request"}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, err := io.WriteString(w, response)
		require.NoError(t, err)
	}))
	defer server.Close()

	svc, account := deepSeekMediaFixture(server)
	c, recorder := deepSeekMediaContext(DeepSeekToolsPathSearch, "application/json", nil)
	result, err := svc.ForwardDeepSeekTools(t.Context(), c, account, nil, DeepSeekToolsPathSearch, "", []byte(`{"query":"test"}`))
	require.NoError(t, err)
	require.Nil(t, result, "validation failures must not bill")
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.NotContains(t, recorder.Body.String(), "new_api_error")
	require.NotContains(t, recorder.Body.String(), "request id:")
	require.Equal(t, response, c.GetString(OpsUpstreamErrorDetailKey))
	require.Contains(t, c.GetString(OpsUpstreamErrorMessageKey), "request id:")
	require.JSONEq(t, `{"error":{"message":"invalid OCR purpose","type":"invalid_request_error","param":"","code":"invalid_request"}}`, recorder.Body.String())
}

func TestForwardDeepSeekToolsVersionedBaseDoesNotDuplicateV1(t *testing.T) {
	for _, endpoint := range []string{DeepSeekToolsPathSearch, DeepSeekToolsPathFetch} {
		t.Run(endpoint, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, endpoint, nil)
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK, Header: make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{"results":[],"content":""}`)),
			}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
			account := &Account{ID: 7, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "model-key", "base_url": "https://api.deepseek.com/v1/"}}
			_, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, endpoint, "", []byte(`{}`))
			require.NoError(t, err)
			require.Equal(t, "https://api.deepseek.com"+endpoint, upstream.lastReq.URL.String())
		})
	}
}

func TestForwardDeepSeekToolsBillsOnly200WithResults(t *testing.T) {
	cases := []struct {
		name, endpoint, response string
		status                   int
		billable                 bool
	}{
		{"search results", DeepSeekToolsPathSearch, `{"results":[{"title":"Result"}]}`, http.StatusOK, true},
		{"empty search", DeepSeekToolsPathSearch, `{"results":[]}`, http.StatusOK, false},
		{"missing results", DeepSeekToolsPathSearch, `{}`, http.StatusOK, false},
		{"invalid results", DeepSeekToolsPathSearch, `{"results":"not an array"}`, http.StatusOK, false},
		{"malformed json", DeepSeekToolsPathSearch, `{"results":[`, http.StatusOK, false},
		{"html response", DeepSeekToolsPathSearch, `<html>error</html>`, http.StatusOK, false},
		{"201 results", DeepSeekToolsPathSearch, `{"results":[{"title":"Result"}]}`, http.StatusCreated, false},
		{"204 search", DeepSeekToolsPathSearch, ``, http.StatusNoContent, false},
		{"fetch content", DeepSeekToolsPathFetch, `{"content":"# Actual page"}`, http.StatusOK, true},
		{"empty fetch", DeepSeekToolsPathFetch, `{"content":""}`, http.StatusOK, false},
		{"whitespace fetch", DeepSeekToolsPathFetch, `{"content":" \n\t "}`, http.StatusOK, false},
		{"missing content", DeepSeekToolsPathFetch, `{"title":"Only a title"}`, http.StatusOK, false},
		{"invalid content", DeepSeekToolsPathFetch, `{"content":{"text":"wrong type"}}`, http.StatusOK, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, tc.endpoint, nil)
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.response)),
			}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
			account := &Account{ID: 7, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "test-key", "base_url": "https://api.deepseek.com"}}
			result, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, tc.endpoint, "", []byte(`{}`))
			require.NoError(t, err)
			require.Equal(t, tc.status, recorder.Code)
			require.Equal(t, tc.response, recorder.Body.String())
			if tc.billable {
				require.NotNil(t, result)
				require.Equal(t, 1, result.WebSearchCalls)
			} else {
				require.Nil(t, result)
			}
		})
	}
}

func TestHasIndependentDeepSeekSearchProvider(t *testing.T) {
	baseURL, credential, blank := "https://api.deepseek.com", "search-only-key", " \t "
	for _, tc := range []struct {
		name  string
		group *Group
		want  bool
	}{
		{"nil", nil, false},
		{"empty", &Group{}, false},
		{"whitespace", &Group{SearchProviderBaseURL: &blank, SearchProviderAPIKey: &blank}, false},
		{"url override", &Group{SearchProviderBaseURL: &baseURL}, true},
		{"key override", &Group{SearchProviderAPIKey: &credential}, true},
		{"both overrides", &Group{SearchProviderBaseURL: &baseURL, SearchProviderAPIKey: &credential}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, HasIndependentDeepSeekSearchProvider(tc.group))
		})
	}
}

func TestForwardDeepSeekToolsIndependentProviderHTTPErrorDoesNotFailover(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/tools/search", nil)
			response := `{"error":{"message":"independent search provider failure"}}`
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response)),
			}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
			account := &Account{ID: 7, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "model-key", "base_url": "https://api.deepseek.com"}}
			key := "independent-search-key"
			result, err := svc.ForwardDeepSeekTools(context.Background(), c, account,
				&Group{SearchProviderAPIKey: &key}, DeepSeekToolsPathSearch, "", []byte(`{"query":"probe"}`))
			require.NoError(t, err, "changing model accounts cannot fix the independent provider")
			require.Nil(t, result)
			if status == http.StatusPaymentRequired {
				require.Equal(t, http.StatusBadGateway, recorder.Code)
				require.Contains(t, recorder.Body.String(), UpstreamUnavailableMessage)
			} else {
				require.Equal(t, status, recorder.Code)
				require.Equal(t, response, recorder.Body.String())
			}
			require.Len(t, upstream.requests, 1)
		})
	}
}

type deepSeekToolsAccountStateRecorder struct {
	AccountRepository
	tempUnscheduleCalls int
}

func (r *deepSeekToolsAccountStateRecorder) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	r.tempUnscheduleCalls++
	return nil
}

func TestForwardDeepSeekToolsIndependentProviderTransportDoesNotPunishModelAccount(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tools/search", nil)
	upstream := &httpUpstreamRecorder{err: errors.New("dial tcp: connection refused")}
	repo := &deepSeekToolsAccountStateRecorder{}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream, accountRepo: repo}
	account := &Account{ID: 7, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "model-key", "base_url": "https://api.deepseek.com"}}
	key := "independent-search-key"
	result, err := svc.ForwardDeepSeekTools(context.Background(), c, account,
		&Group{SearchProviderAPIKey: &key}, DeepSeekToolsPathSearch, "", []byte(`{"query":"probe"}`))
	require.NoError(t, err)
	require.Nil(t, result)
	require.Equal(t, http.StatusBadGateway, recorder.Code)
	require.Contains(t, recorder.Body.String(), "DeepSeek search provider request failed")
	require.NotContains(t, recorder.Body.String(), "connection refused")
	require.Zero(t, repo.tempUnscheduleCalls)
	require.Len(t, upstream.requests, 1)
}

func TestForwardDeepSeekTools413And400PassThroughWithoutFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"413_payload_too_large", http.StatusRequestEntityTooLarge, `{"error":{"message":"request entity too large","type":"invalid_request_error"}}`},
		{"400_compat_message", http.StatusBadRequest, `{"error":{"message":"invalid parameter value","type":"invalid_request_error"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, DeepSeekToolsPathSearch, nil)
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: tc.status,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}}
			svc := &OpenAIGatewayService{
				cfg:          &config.Config{Gateway: config.GatewayConfig{FailoverOn400: true}},
				httpUpstream: upstream,
			}
			account := &Account{
				ID: 11, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "ds-test-key", "base_url": "https://api.deepseek.com"},
			}

			result, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, DeepSeekToolsPathSearch, "", []byte(`{"query":"test"}`))
			require.NoError(t, err, "status %d must pass through without triggering failover", tc.status)
			require.Nil(t, result)
			require.Equal(t, tc.status, recorder.Code)
			require.Equal(t, DeepSeekToolsPathSearch, GetActualOpenAIUpstreamEndpoint(c))
		})
	}
}

func TestForwardDeepSeekToolsFailoverPreservesRetryAfterWithoutChatCooldown(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, DeepSeekToolsPathSearch, nil)
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Content-Type": []string{"application/json"}, "Retry-After": []string{"7"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"QPS 100 exceeded"}}`)),
	}}
	repo := &deepSeekToolsAccountStateRecorder{}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream, accountRepo: repo}
	account := &Account{
		ID: 12, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "ds-test-key", "base_url": "https://api.deepseek.com"},
	}

	result, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, DeepSeekToolsPathSearch, "", []byte(`{"query":"burst"}`))
	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
	require.Equal(t, "7", failoverErr.ResponseHeaders.Get("Retry-After"))
	require.Zero(t, repo.tempUnscheduleCalls, "Search QPS-100 429 must never cool down chat model accounts")
	require.Equal(t, DeepSeekToolsPathSearch, GetActualOpenAIUpstreamEndpoint(c))
}

func TestForwardDeepSeekToolsProxyFailClosedAndSetsUpstreamEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("fails closed when ProxyID is set but proxy cannot be resolved", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, DeepSeekToolsPathSearch, nil)
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{"results":[{"title":"ok"}]}`)),
		}}
		svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
		proxyID := int64(55)
		account := &Account{
			ID: 13, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
			ProxyID:     &proxyID,
			Credentials: map[string]any{"api_key": "ds-test-key", "base_url": "https://api.deepseek.com"},
		}

		_, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, DeepSeekToolsPathSearch, "", []byte(`{"query":"test"}`))
		require.Error(t, err)
		require.ErrorIs(t, err, ErrProxyNotFound)
		require.Empty(t, upstream.requests, "must fail closed and never fall back to direct server IP")
	})

	t.Run("fails closed on cross-tenant proxy mismatch", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, DeepSeekToolsPathSearch, nil)
		upstream := &httpUpstreamRecorder{}
		svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
		proxyID := int64(56)
		accSubsite := int64(101)
		proxySubsite := int64(202)
		account := &Account{
			ID: 14, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
			SubsiteID:   &accSubsite,
			ProxyID:     &proxyID,
			Proxy:       &Proxy{ID: proxyID, SubsiteID: &proxySubsite, Protocol: "http", Host: "proxy.other.test", Port: 8080},
			Credentials: map[string]any{"api_key": "ds-test-key", "base_url": "https://api.deepseek.com"},
		}

		_, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, DeepSeekToolsPathSearch, "", []byte(`{"query":"test"}`))
		require.ErrorIs(t, err, ErrProxyNotFound)
		require.Empty(t, upstream.requests)
	})

	t.Run("sets UpstreamEndpoint on billable result and uses matching account proxy", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, DeepSeekToolsPathSearch, nil)
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{"results":[{"title":"ok"}]}`)),
		}}
		svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
		proxyID := int64(57)
		account := &Account{
			ID: 15, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
			ProxyID:     &proxyID,
			Proxy:       &Proxy{ID: proxyID, Protocol: "http", Host: "proxy.account.test", Port: 8080},
			Credentials: map[string]any{"api_key": "ds-test-key", "base_url": "https://api.deepseek.com"},
		}

		res, err := svc.ForwardDeepSeekTools(context.Background(), c, account, nil, DeepSeekToolsPathSearch, "", []byte(`{"query":"test"}`))
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, DeepSeekToolsPathSearch, res.UpstreamEndpoint)
		require.Equal(t, "http://proxy.account.test:8080", upstream.lastProxyURL)
	})
}
