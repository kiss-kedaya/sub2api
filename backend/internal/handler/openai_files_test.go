//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type filesTestUpstreamCall struct {
	Method        string
	URL           string
	AccountID     int64
	ContentLength int64
	ContentType   string
	Body          []byte
}

type filesTestUpstream struct {
	mu       sync.Mutex
	calls    []filesTestUpstreamCall
	handler  func(call filesTestUpstreamCall) (*http.Response, error)
	deleteCh chan filesTestUpstreamCall
}

func (u *filesTestUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	call := filesTestUpstreamCall{
		Method:        req.Method,
		URL:           req.URL.String(),
		AccountID:     accountID,
		ContentLength: req.ContentLength,
		ContentType:   req.Header.Get("Content-Type"),
		Body:          body,
	}
	u.mu.Lock()
	u.calls = append(u.calls, call)
	h := u.handler
	delCh := u.deleteCh
	u.mu.Unlock()

	if req.Method == http.MethodDelete && delCh != nil {
		select {
		case delCh <- call:
		default:
		}
	}
	if h != nil {
		return h(call)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader([]byte(`{}`))),
	}, nil
}

func (u *filesTestUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func (u *filesTestUpstream) snapshot() []filesTestUpstreamCall {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]filesTestUpstreamCall, len(u.calls))
	copy(out, u.calls)
	return out
}

type filesTestFailingCache struct {
	service.GatewayCache
	pingErr error
	saveErr error
	getErr  error
	listErr error
}

func (c *filesTestFailingCache) PingOpenAIFilesStore(context.Context) error { return c.pingErr }
func (c *filesTestFailingCache) SaveOpenAIFile(context.Context, service.OpenAIFileTenant, *service.OpenAIFileRecord, time.Duration) error {
	return c.saveErr
}
func (c *filesTestFailingCache) GetOpenAIFile(context.Context, service.OpenAIFileTenant, string) (*service.OpenAIFileRecord, error) {
	if c.getErr != nil {
		return nil, c.getErr
	}
	return nil, service.ErrOpenAIFileNotFound
}
func (c *filesTestFailingCache) DeleteOpenAIFile(context.Context, service.OpenAIFileTenant, string) error {
	return nil
}
func (c *filesTestFailingCache) ListOpenAIFiles(context.Context, service.OpenAIFileTenant) ([]*service.OpenAIFileRecord, error) {
	return nil, c.listErr
}
func (c *filesTestFailingCache) CountActiveOpenAIFiles(context.Context, service.OpenAIFileTenant) (int, error) {
	if c.listErr != nil {
		return 0, c.listErr
	}
	return 0, nil
}

type filesBillingCacheStub struct {
	service.BillingCache
	mu       sync.RWMutex
	balances map[int64]float64
}

func (b *filesBillingCacheStub) GetUserBalance(_ context.Context, userID int64) (float64, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if v, ok := b.balances[userID]; ok {
		return v, nil
	}
	return 10.0, nil
}

func (b *filesBillingCacheStub) setBalance(userID int64, bal float64) {
	b.mu.Lock()
	b.balances[userID] = bal
	b.mu.Unlock()
}

type filesTestAccountRepo struct {
	*grokCredentialHandlerRepo
}

func (r *filesTestAccountRepo) ListModelAvailabilityCandidates(_ context.Context, _ *int64, platforms []string, _ bool) ([]service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	allowed := make(map[string]struct{}, len(platforms))
	for _, p := range platforms {
		allowed[p] = struct{}{}
	}
	out := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if len(allowed) > 0 {
			if _, ok := allowed[acc.Platform]; !ok {
				continue
			}
		}
		if acc.Status == service.StatusActive && acc.Schedulable {
			out = append(out, acc)
		}
	}
	return out, nil
}

func newOpenAIFilesTestHandler(
	t *testing.T,
	accounts []service.Account,
	upstream service.HTTPUpstream,
	cache service.GatewayCache,
	cfgOverride func(*config.Config),
) (*OpenAIGatewayHandler, *grokCredentialHandlerRepo, *filesBillingCacheStub) {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.FilesMaxUploadBytes = 10 * 1024 * 1024
	cfg.Gateway.FilesMaxPerUser = 500
	cfg.Gateway.FilesBindingTTLSeconds = 3600
	if cfgOverride != nil {
		cfgOverride(cfg)
	}
	baseRepo := &grokCredentialHandlerRepo{accounts: accounts}
	repo := &filesTestAccountRepo{grokCredentialHandlerRepo: baseRepo}
	gateway := service.NewOpenAIGatewayService(
		repo, nil, nil, nil, nil, nil, cache, cfg,
		nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	balCache := &filesBillingCacheStub{balances: map[int64]float64{}}
	billing := service.NewBillingCacheService(balCache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	h := NewOpenAIGatewayHandler(
		gateway, service.NewConcurrencyService(nil), billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil, cfg,
	)
	h.maxAccountSwitches = 10
	return h, baseRepo, balCache
}

func makeFilesTestAPIKey(userID, keyID, groupID int64, platform string, balance float64, teamID, subsiteID *int64) *service.APIKey {
	gid := groupID
	user := &service.User{
		ID:          userID,
		Balance:     balance,
		Concurrency: 10,
		Status:      service.StatusActive,
		SubsiteID:   subsiteID,
	}
	group := &service.Group{
		ID:       groupID,
		Platform: platform,
		Status:   service.StatusActive,
		Hydrated: true,
	}
	var team *service.APIKeyTeamContext
	if teamID != nil && *teamID > 0 {
		team = &service.APIKeyTeamContext{
			ID:        *teamID,
			Status:    service.TeamStatusActive,
			SubsiteID: subsiteID,
			Balance:   balance,
		}
	}
	return &service.APIKey{
		ID:      keyID,
		UserID:  userID,
		GroupID: &gid,
		TeamID:  teamID,
		Team:    team,
		Status:  service.StatusActive,
		User:    user,
		Group:   group,
	}
}

func makeMultipartVideoBody(t *testing.T, purpose, filename string, data []byte) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	require.NoError(t, w.WriteField("purpose", purpose))
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	h.Set("Content-Type", "video/mp4")
	pw, err := w.CreatePart(h)
	require.NoError(t, err)
	_, err = pw.Write(data)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return w.FormDataContentType(), buf.Bytes()
}

func newFilesGinContext(method, target string, body []byte, contentType string, apiKey *service.APIKey, params gin.Params) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, bodyReader)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	c.Request = req
	c.Params = params
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{
		UserID:      apiKey.UserID,
		Concurrency: apiKey.User.Concurrency,
	})
	return c, rec
}

func makeOpenAIFilesTestAccount(id int64, accType string, groupID int64, priority int, baseURL string) service.Account {
	creds := map[string]any{
		"api_key":  fmt.Sprintf("k-%d", id),
		"base_url": baseURL,
	}
	if accType == service.AccountTypeOAuth {
		creds = map[string]any{"access_token": fmt.Sprintf("oat-%d", id)}
	}
	return service.Account{
		ID:          id,
		Name:        fmt.Sprintf("acc-%d", id),
		Platform:    service.PlatformOpenAI,
		Type:        accType,
		Status:      service.StatusActive,
		Schedulable: true,
		Priority:    priority,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
		Credentials: creds,
		Extra:       map[string]any{},
	}
}

func TestOpenAIFilesUploadFailoverSkipsOAuthAndUnsupportedAndPersistsBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeOAuth, groupID, 1, "https://chatgpt.example"),
		makeOpenAIFilesTestAccount(2, service.AccountTypeAPIKey, groupID, 2, "https://no-files.example"),
		makeOpenAIFilesTestAccount(3, service.AccountTypeAPIKey, groupID, 3, "https://good-files.example"),
	}
	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			require.Greater(t, call.ContentLength, int64(0), "must set explicit Content-Length")
			if call.AccountID == 2 {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"message":"404 page not found"}}`))),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(bytes.NewReader([]byte(
					`{"id":"file-vid-100","object":"file","bytes":12,"created_at":1700000000,"filename":"clip.mp4","purpose":"user_data","status":"processed"}`,
				))),
			}, nil
		},
	}

	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, nil)
	apiKey := makeFilesTestAPIKey(100, 1000, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	ct, raw := makeMultipartVideoBody(t, "user_data", "clip.mp4", []byte("mp4-bytes-12"))

	c, rec := newFilesGinContext(http.MethodPost, "/v1/files", raw, ct, apiKey, nil)
	h.FilesUpload(c)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "file-vid-100", gjson.GetBytes(rec.Body.Bytes(), "id").String())

	calls := upstream.snapshot()
	require.Len(t, calls, 2, "OAuth account 1 must be skipped upfront; account 2 404s; account 3 succeeds")
	require.Equal(t, int64(2), calls[0].AccountID)
	require.Equal(t, int64(3), calls[1].AccountID)
	require.Equal(t, "https://good-files.example/v1/files", calls[1].URL)
	require.Equal(t, raw, calls[1].Body, "spooled multipart payload must replay intact across failover")

	// Second upload must proactively skip account 2 (learned OpenAISIWCCapabilityFiles).
	c2, rec2 := newFilesGinContext(http.MethodPost, "/v1/files", raw, ct, apiKey, nil)
	h.FilesUpload(c2)
	require.Equal(t, http.StatusOK, rec2.Code)
	callsAfter := upstream.snapshot()
	require.Len(t, callsAfter, 3)
	require.Equal(t, int64(3), callsAfter[2].AccountID)
}

func TestOpenAIFilesUploadClient400DoesNotFailoverOrPoisonCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(2, service.AccountTypeAPIKey, groupID, 1, "https://acc2.example"),
		makeOpenAIFilesTestAccount(3, service.AccountTypeAPIKey, groupID, 2, "https://acc3.example"),
	}
	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported file format"}}`))),
			}, nil
		},
	}
	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, nil)
	apiKey := makeFilesTestAPIKey(100, 1000, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	ct, raw := makeMultipartVideoBody(t, "user_data", "clip.mp4", []byte("bad-video"))

	c, rec := newFilesGinContext(http.MethodPost, "/v1/files", raw, ct, apiKey, nil)
	h.FilesUpload(c)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Len(t, upstream.snapshot(), 1, "deterministic client 400 must not fail over")
}

func TestOpenAIFilesUploadOrphanCleanupWhenRedisSaveFails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(3, service.AccountTypeAPIKey, groupID, 1, "https://good-files.example"),
	}
	delCh := make(chan filesTestUpstreamCall, 1)
	upstream := &filesTestUpstream{
		deleteCh: delCh,
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			if call.Method == http.MethodDelete {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"file-orphan-1","deleted":true}`))),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"file-orphan-1","object":"file","bytes":5,"created_at":1700000000,"filename":"clip.mp4","purpose":"user_data"}`))),
			}, nil
		},
	}
	failCache := &filesTestFailingCache{saveErr: errors.New("redis write timeout")}
	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, failCache, nil)
	apiKey := makeFilesTestAPIKey(100, 1000, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	ct, raw := makeMultipartVideoBody(t, "user_data", "clip.mp4", []byte("12345"))

	c, rec := newFilesGinContext(http.MethodPost, "/v1/files", raw, ct, apiKey, nil)
	h.FilesUpload(c)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	select {
	case delCall := <-delCh:
		require.Equal(t, http.MethodDelete, delCall.Method)
		require.Equal(t, "https://good-files.example/v1/files/file-orphan-1", delCall.URL)
	case <-time.After(2 * time.Second):
		t.Fatal("expected best-effort upstream DELETE orphan cleanup after Redis save failure")
	}
}

func TestOpenAIFilesMultiTenantIsolationListGetDeleteContentAndTOCTOU(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(5, service.AccountTypeAPIKey, groupID, 1, "https://files.example"),
	}
	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			switch {
			case call.Method == http.MethodPost && call.URL == "https://files.example/v1/files":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"file-u1-secret","object":"file","bytes":9,"created_at":1700000100,"filename":"../../secret.mp4","purpose":"user_data"}`))),
				}, nil
			case call.Method == http.MethodGet && call.URL == "https://files.example/v1/files/file-u1-secret":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"file-u1-secret","object":"file","bytes":9,"filename":"secret.mp4","purpose":"user_data"}`))),
				}, nil
			case call.Method == http.MethodGet && call.URL == "https://files.example/v1/files/file-u1-secret/content":
				hdr := http.Header{
					"Content-Type":            []string{"text/html"},
					"Set-Cookie":              []string{"evil=1"},
					"Content-Security-Policy": []string{"default-src *"},
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     hdr,
					Body:       io.NopCloser(bytes.NewReader([]byte("RAW-BYTES"))),
				}, nil
			case call.Method == http.MethodDelete && call.URL == "https://files.example/v1/files/file-u1-secret":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"file-u1-secret","object":"file","deleted":true}`))),
				}, nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			}
		},
	}

	h, repo, balCache := newOpenAIFilesTestHandler(t, accounts, upstream, nil, nil)
	user1Key := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	user1ZeroBalKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 0.0, nil, nil)
	user2Key := makeFilesTestAPIKey(2, 201, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	otherGroupKey := makeFilesTestAPIKey(1, 102, 99, service.PlatformOpenAI, 10.0, nil, nil)
	teamID := int64(50)
	teamKey := makeFilesTestAPIKey(1, 103, groupID, service.PlatformOpenAI, 10.0, &teamID, nil)

	// 1. User 1 uploads file.
	ct, raw := makeMultipartVideoBody(t, "user_data", "secret.mp4", []byte("RAW-BYTES"))
	c, rec := newFilesGinContext(http.MethodPost, "/v1/files", raw, ct, user1Key, nil)
	h.FilesUpload(c)
	require.Equal(t, http.StatusOK, rec.Code)

	// 2. GET /v1/files never hits upstream; User 2, Team key, and Other Group see empty list!
	callsBeforeList := len(upstream.snapshot())
	cList1, recList1 := newFilesGinContext(http.MethodGet, "/v1/files?purpose=user_data&limit=500", nil, "", user1Key, nil)
	h.FilesList(cList1)
	require.Equal(t, http.StatusOK, recList1.Code)
	require.Equal(t, int64(1), gjson.GetBytes(recList1.Body.Bytes(), "data.#").Int())
	require.Equal(t, "file-u1-secret", gjson.GetBytes(recList1.Body.Bytes(), "data.0.id").String())

	for name, otherKey := range map[string]*service.APIKey{
		"other_user":  user2Key,
		"other_group": otherGroupKey,
		"team_key":    teamKey,
	} {
		t.Run("list_isolated_"+name, func(t *testing.T) {
			cL, recL := newFilesGinContext(http.MethodGet, "/v1/files", nil, "", otherKey, nil)
			h.FilesList(cL)
			require.Equal(t, http.StatusOK, recL.Code)
			require.Equal(t, int64(0), gjson.GetBytes(recL.Body.Bytes(), "data.#").Int())
		})
		t.Run("idor_get_delete_content_404_"+name, func(t *testing.T) {
			params := gin.Params{{Key: "id", Value: "file-u1-secret"}}
			cG, recG := newFilesGinContext(http.MethodGet, "/v1/files/file-u1-secret", nil, "", otherKey, params)
			h.FilesGet(cG)
			require.Equal(t, http.StatusNotFound, recG.Code)

			cD, recD := newFilesGinContext(http.MethodDelete, "/v1/files/file-u1-secret", nil, "", otherKey, params)
			h.FilesDelete(cD)
			require.Equal(t, http.StatusNotFound, recD.Code)

			cC, recC := newFilesGinContext(http.MethodGet, "/v1/files/file-u1-secret/content", nil, "", otherKey, params)
			h.FilesContent(cC)
			require.Equal(t, http.StatusNotFound, recC.Code)
		})
	}
	require.Equal(t, callsBeforeList, len(upstream.snapshot()), "list and cross-tenant IDOR checks must never hit upstream")

	// 3. Path traversal / injection rejected 400 before touching store or upstream.
	for _, badID := range []string{"..", "../etc/passwd", "file/1", "file%2f1"} {
		cBad, recBad := newFilesGinContext(http.MethodGet, "/v1/files/bad", nil, "", user1Key, gin.Params{{Key: "id", Value: badID}})
		h.FilesGet(cBad)
		require.Equal(t, http.StatusBadRequest, recBad.Code)
	}

	// 4. GET /v1/files/:id/content blocks 0-balance (429 insufficient_quota), succeeds with hardened headers for funded owner.
	balCache.setBalance(1, 0.0)
	cZeroC, recZeroC := newFilesGinContext(http.MethodGet, "/v1/files/file-u1-secret/content", nil, "", user1ZeroBalKey, gin.Params{{Key: "id", Value: "file-u1-secret"}})
	h.FilesContent(cZeroC)
	require.Equal(t, http.StatusTooManyRequests, recZeroC.Code)
	require.Contains(t, recZeroC.Body.String(), "insufficient_quota")

	balCache.setBalance(1, 10.0)
	cContent, recContent := newFilesGinContext(http.MethodGet, "/v1/files/file-u1-secret/content", nil, "", user1Key, gin.Params{{Key: "id", Value: "file-u1-secret"}})
	h.FilesContent(cContent)
	require.Equal(t, http.StatusOK, recContent.Code)
	require.Equal(t, "RAW-BYTES", recContent.Body.String())
	require.Equal(t, "application/octet-stream", recContent.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="secret.mp4"`, recContent.Header().Get("Content-Disposition"))
	require.Equal(t, "nosniff", recContent.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "private, no-store", recContent.Header().Get("Cache-Control"))
	require.Equal(t, "Authorization, Cookie", recContent.Header().Get("Vary"))
	require.Empty(t, recContent.Header().Get("Set-Cookie"))
	require.Empty(t, recContent.Header().Get("Content-Security-Policy"))

	// 5. TOCTOU: if admin removes bound account from group, owner access returns 404.
	repo.accounts[0].GroupIDs = []int64{999}
	cTOCTOU, recTOCTOU := newFilesGinContext(http.MethodGet, "/v1/files/file-u1-secret", nil, "", user1Key, gin.Params{{Key: "id", Value: "file-u1-secret"}})
	h.FilesGet(cTOCTOU)
	require.Equal(t, http.StatusNotFound, recTOCTOU.Code)
	repo.accounts[0].GroupIDs = []int64{groupID}

	// 6. DELETE remains usable even at 0 balance so users can clean up.
	balCache.setBalance(1, 0.0)
	cDel, recDel := newFilesGinContext(http.MethodDelete, "/v1/files/file-u1-secret", nil, "", user1ZeroBalKey, gin.Params{{Key: "id", Value: "file-u1-secret"}})
	h.FilesDelete(cDel)
	require.Equal(t, http.StatusOK, recDel.Code)
	require.True(t, gjson.GetBytes(recDel.Body.Bytes(), "deleted").Bool())

	cListAfter, recListAfter := newFilesGinContext(http.MethodGet, "/v1/files", nil, "", user1Key, nil)
	h.FilesList(cListAfter)
	require.Equal(t, int64(0), gjson.GetBytes(recListAfter.Body.Bytes(), "data.#").Int())
}

func TestOpenAIResponsesAndChatPinnedFileRoutingIDORConflictsAndBillingGates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeAPIKey, groupID, 1, "https://acc1.example"),
		makeOpenAIFilesTestAccount(2, service.AccountTypeAPIKey, groupID, 2, "https://acc2.example"),
	}
	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			respJSON := `{"id":"resp_ok","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"seen"}]}],"usage":{"input_tokens":100,"output_tokens":10}}`
			if gjson.GetBytes(call.Body, "stream").Bool() {
				sse := "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + respJSON + "}\n\n"
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(sse))),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(respJSON))),
			}, nil
		},
	}

	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, nil)
	user1Key := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	user2Key := makeFilesTestAPIKey(2, 201, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	tenant1 := service.ResolveOpenAIFileTenant(user1Key, 1)

	// Seed file-on-acc2 pinned to LOWER-priority account 2 and file-on-acc1 on account 1.
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant1, &service.OpenAIFileRecord{
		FileID: "file-on-acc2", AccountID: 2, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "clip.mp4", Bytes: 100, Purpose: "user_data", CreatedAt: time.Now().Unix(),
	}, time.Hour))
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant1, &service.OpenAIFileRecord{
		FileID: "file-on-acc1", AccountID: 1, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "other.mp4", Bytes: 100, Purpose: "user_data", CreatedAt: time.Now().Unix(),
	}, time.Hour))

	// 1. POST /v1/responses with input_video_reference execution:"server" routes STRICTLY to account 2 (not higher-priority account 1).
	respBody := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-on-acc2"},{"type":"input_text","text":"describe"}]}]}`)
	c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", respBody, "application/json", user1Key, nil)
	h.Responses(c)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	calls := upstream.snapshot()
	require.Len(t, calls, 1)
	require.Equal(t, int64(2), calls[0].AccountID, "must route to exact bound account 2")
	require.Equal(t, "https://acc2.example/v1/responses", calls[0].URL)

	// 2. Cross-user IDOR on /v1/responses -> 404 without hitting upstream
	// (including unicode-escaped keys, tools[].container.file_ids, and attachments[].file_id).
	for _, idorPayload := range [][]byte{
		respBody,
		[]byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_file","file\u005fid":"file-on-acc2"}]}]}`),
		[]byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"code_interpreter","container":{"type":"auto","file_ids":["file-on-acc2"]}}],"input":[{"role":"user","content":[{"type":"input_text","text":"run"}]}]}`),
		[]byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"hi"}],"attachments":[{"file_id":"file-on-acc2"}]}]}`),
	} {
		cIDOR, recIDOR := newFilesGinContext(http.MethodPost, "/v1/responses", idorPayload, "application/json", user2Key, nil)
		h.Responses(cIDOR)
		require.Equal(t, http.StatusNotFound, recIDOR.Code, string(idorPayload))
	}
	require.Len(t, upstream.snapshot(), 1)

	// 3. Cross-user IDOR on /v1/chat/completions -> 404 without hitting upstream;
	// legitimate owner -> pinned cleanly to exact bound account 2.
	chatBody := []byte(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"file-on-acc2"}}]}]}`)
	cChatIDOR, recChatIDOR := newFilesGinContext(http.MethodPost, "/v1/chat/completions", chatBody, "application/json", user2Key, nil)
	h.ChatCompletions(cChatIDOR)
	require.Equal(t, http.StatusNotFound, recChatIDOR.Code)
	require.Len(t, upstream.snapshot(), 1)

	cChatOK, recChatOK := newFilesGinContext(http.MethodPost, "/v1/chat/completions", chatBody, "application/json", user1Key, nil)
	h.ChatCompletions(cChatOK)
	require.Equal(t, http.StatusOK, recChatOK.Code, recChatOK.Body.String())
	chatCalls := upstream.snapshot()
	require.Len(t, chatCalls, 2)
	require.Equal(t, int64(2), chatCalls[1].AccountID, "ChatCompletions must route file_id to exact bound account 2")

	// 4. Multi-file cross-account conflict -> 400 without hitting upstream.
	conflictBody := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-on-acc1"},{"type":"input_video_reference","execution":"server","file_id":"file-on-acc2"}]}]}`)
	cConflict, recConflict := newFilesGinContext(http.MethodPost, "/v1/responses", conflictBody, "application/json", user1Key, nil)
	h.Responses(cConflict)
	require.Equal(t, http.StatusBadRequest, recConflict.Code)
	require.Contains(t, recConflict.Body.String(), "different upstream accounts")
	require.Len(t, upstream.snapshot(), 2)

	// 5. File-pinned /v1/responses preserves ErrBalanceWithholdingFailed preauthorization gate.
	h.balancePreauthorizer = &preauthorizerStub{
		requires: true,
		err:      service.ErrBalanceWithholdingFailed,
	}
	cPreauth, recPreauth := newFilesGinContext(http.MethodPost, "/v1/responses", respBody, "application/json", user1Key, nil)
	h.Responses(cPreauth)
	require.Equal(t, http.StatusTooManyRequests, recPreauth.Code)
	require.Len(t, upstream.snapshot(), 2, "balance withholding failure must abort before hitting upstream")
	h.balancePreauthorizer = nil
}

func TestOpenAIResponsesServerVideoReadSkipsOAuthAndRequiresCapableAPIKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	oauthOnly := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeOAuth, groupID, 1, "https://chatgpt.example"),
	}
	upstream := &filesTestUpstream{}
	h, _, _ := newOpenAIFilesTestHandler(t, oauthOnly, upstream, nil, nil)
	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)

	// Issue #1183 Test Case 2: server-side video_read without file_id on OAuth-only group -> clear 503.
	body := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"Reply only with OK."}]}]}`)
	c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", body, "application/json", userKey, nil)
	h.Responses(c)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "server-side video_read")
	require.Empty(t, upstream.snapshot(), "must not send server-side video_read to OAuth account")
}

func TestOpenAIFilesContentBlocksRedirectsWithoutLeakingLocation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(5, service.AccountTypeAPIKey, groupID, 1, "https://files.example"),
	}
	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"http://169.254.169.254/latest/meta-data"}},
				Body:       io.NopCloser(bytes.NewReader(nil)),
			}, nil
		},
	}
	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, nil)
	user1Key := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	tenant1 := service.ResolveOpenAIFileTenant(user1Key, 1)
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant1, &service.OpenAIFileRecord{
		FileID: "file-redir", AccountID: 5, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "a.bin", Bytes: 10, Purpose: "batch", CreatedAt: time.Now().Unix(),
	}, time.Hour))

	c, rec := newFilesGinContext(http.MethodGet, "/v1/files/file-redir/content", nil, "", user1Key, gin.Params{{Key: "id", Value: "file-redir"}})
	h.FilesContent(c)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Empty(t, rec.Header().Get("Location"))
}

func TestOpenAIFilesUploadRejectsActiveCapAndNonOpenAIPlatform(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeAPIKey, groupID, 1, "https://files.example"),
	}
	upstream := &filesTestUpstream{}
	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, func(cfg *config.Config) {
		cfg.Gateway.FilesMaxPerUser = 1
	})

	// Non-OpenAI group -> 404.
	anthKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformAnthropic, 10.0, nil, nil)
	ct, raw := makeMultipartVideoBody(t, "user_data", "clip.mp4", []byte("abc"))
	cAnth, recAnth := newFilesGinContext(http.MethodPost, "/v1/files", raw, ct, anthKey, nil)
	h.FilesUpload(cAnth)
	require.Equal(t, http.StatusNotFound, recAnth.Code)

	// Active file cap reached -> 429 before hitting upstream.
	openAIKey := makeFilesTestAPIKey(1, 102, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	tenant := service.ResolveOpenAIFileTenant(openAIKey, 1)
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: "file-existing", AccountID: 1, UserID: 1, APIKeyID: 102, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "a.mp4", Bytes: 3, Purpose: "user_data", CreatedAt: time.Now().Unix(),
	}, time.Hour))
	cCap, recCap := newFilesGinContext(http.MethodPost, "/v1/files", raw, ct, openAIKey, nil)
	h.FilesUpload(cCap)
	require.Equal(t, http.StatusTooManyRequests, recCap.Code)
	require.Empty(t, upstream.snapshot())

	// Confirm ResolveOpenAIRequestPinnedFile rejects missing server file_id cleanly.
	_, err := h.gatewayService.ResolveOpenAIRequestPinnedFile(context.Background(), openAIKey, 1, []byte(`{"input":[{"type":"input_video_reference","execution":"server"}]}`), false, "")
	require.Error(t, err)
	var routeErr *service.OpenAIFileRoutingError
	require.True(t, errors.As(err, &routeErr))
	require.Equal(t, http.StatusBadRequest, routeErr.Status)
	_ = json.Valid(recCap.Body.Bytes())
}

func TestOpenAIResponsesPinnedFileNeverFailsOverAndDetectsPreviousResponseConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeAPIKey, groupID, 1, "https://acc1.example"),
		makeOpenAIFilesTestAccount(2, service.AccountTypeAPIKey, groupID, 2, "https://acc2.example"),
	}
	callIdx := 0
	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			callIdx++
			if callIdx == 1 {
				// First call on account 2 returns resp_acc2_turn1 to bind previous_response_id -> account 2.
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(bytes.NewReader([]byte(
						`{"id":"resp_acc2_turn1","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":2}}`,
					))),
				}, nil
			}
			// Subsequent call on pinned account 2 returns 400 Unsupported tool type: video_read.
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported tool type: video_read"}}`))),
			}, nil
		},
	}

	h, repo, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, nil)
	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	tenant := service.ResolveOpenAIFileTenant(userKey, 1)

	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: "file-on-acc1", AccountID: 1, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "a.mp4", Bytes: 10, Purpose: "user_data", CreatedAt: time.Now().Unix(),
	}, time.Hour))
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: "file-on-acc2", AccountID: 2, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "b.mp4", Bytes: 10, Purpose: "user_data", CreatedAt: time.Now().Unix(),
	}, time.Hour))

	// Step 1: Turn 1 with file-on-acc2 runs on account 2 and binds resp_acc2_turn1 -> account 2.
	turn1Body := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-on-acc2"}]}]}`)
	c1, rec1 := newFilesGinContext(http.MethodPost, "/v1/responses", turn1Body, "application/json", userKey, nil)
	h.Responses(c1)
	require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())

	// Step 2: previous_response_id (acc 2) + file-on-acc1 (acc 1) -> 400 cross-account conflict without hitting upstream!
	conflictPrevBody := []byte(`{"model":"gpt-6.3-astra","stream":false,"previous_response_id":"resp_acc2_turn1","input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-on-acc1"}]}]}`)
	cPrev, recPrev := newFilesGinContext(http.MethodPost, "/v1/responses", conflictPrevBody, "application/json", userKey, nil)
	h.Responses(cPrev)
	require.Equal(t, http.StatusBadRequest, recPrev.Code, recPrev.Body.String())
	require.Contains(t, recPrev.Body.String(), "different upstream accounts")
	require.Len(t, upstream.snapshot(), 1)

	// Step 3: Pinned account 2 rejecting video_read must NOT fail over to account 1!
	cNoFailover, recNoFailover := newFilesGinContext(http.MethodPost, "/v1/responses", turn1Body, "application/json", userKey, nil)
	h.Responses(cNoFailover)
	require.Equal(t, http.StatusBadRequest, recNoFailover.Code, recNoFailover.Body.String())
	require.Contains(t, recNoFailover.Body.String(), "does not support server-side video_read")
	calls := upstream.snapshot()
	require.Len(t, calls, 2, "must not fail over to account 1 when file is pinned to account 2")
	require.Equal(t, int64(2), calls[1].AccountID)

	// Step 4: Bound account disabled/unschedulable -> 503 without escaping to account 1!
	repo.accounts[1].Schedulable = false
	cDown, recDown := newFilesGinContext(http.MethodPost, "/v1/responses", turn1Body, "application/json", userKey, nil)
	h.Responses(cDown)
	require.Equal(t, http.StatusServiceUnavailable, recDown.Code, recDown.Body.String())
	require.Len(t, upstream.snapshot(), 2)
}

func TestOpenAIFilesListPaginationOrderAndLimitClamp(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{makeOpenAIFilesTestAccount(1, service.AccountTypeAPIKey, groupID, 1, "https://files.example")}
	h, _, _ := newOpenAIFilesTestHandler(t, accounts, &filesTestUpstream{}, nil, nil)
	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	tenant := service.ResolveOpenAIFileTenant(userKey, 1)

	base := time.Now().Unix()
	for i := 1; i <= 5; i++ {
		require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
			FileID: fmt.Sprintf("file-%d", i), AccountID: 1, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
			Filename: fmt.Sprintf("f%d.mp4", i), Bytes: int64(i * 10), Purpose: "user_data", CreatedAt: base + int64(i),
		}, time.Hour))
	}

	// Order asc + limit=2 + cursor pagination.
	c1, rec1 := newFilesGinContext(http.MethodGet, "/v1/files?order=asc&limit=2", nil, "", userKey, nil)
	h.FilesList(c1)
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Equal(t, "file-1", gjson.GetBytes(rec1.Body.Bytes(), "data.0.id").String())
	require.Equal(t, "file-2", gjson.GetBytes(rec1.Body.Bytes(), "data.1.id").String())
	require.True(t, gjson.GetBytes(rec1.Body.Bytes(), "has_more").Bool())

	c2, rec2 := newFilesGinContext(http.MethodGet, "/v1/files?order=asc&limit=2&after=file-2", nil, "", userKey, nil)
	h.FilesList(c2)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Equal(t, "file-3", gjson.GetBytes(rec2.Body.Bytes(), "data.0.id").String())
	require.Equal(t, "file-4", gjson.GetBytes(rec2.Body.Bytes(), "data.1.id").String())
	require.True(t, gjson.GetBytes(rec2.Body.Bytes(), "has_more").Bool())

	// Invalid order / after rejected 400.
	cBad, recBad := newFilesGinContext(http.MethodGet, "/v1/files?order=sideways", nil, "", userKey, nil)
	h.FilesList(cBad)
	require.Equal(t, http.StatusBadRequest, recBad.Code)
}

func TestOpenAIWSClientFileErrorsDoNotPenalizeUpstreamAccount(t *testing.T) {
	require.False(t, shouldReportOpenAIWSProxyAccountFailure(service.ErrOpenAIFileCrossAccountConflict))
	require.False(t, shouldReportOpenAIWSProxyAccountFailure(service.ErrOpenAIFileNotFound))
	require.False(t, shouldReportOpenAIWSProxyAccountFailure(service.ErrOpenAIFileInvalidID))
	require.False(t, shouldReportOpenAIWSProxyAccountFailure(service.ErrOpenAIFileMissingServerFileID))
	require.False(t, shouldReportOpenAIWSProxyAccountFailure(&service.OpenAIFileRoutingError{
		Status:  http.StatusBadRequest,
		Code:    "invalid_request_error",
		Message: "conflict",
	}))
	require.True(t, shouldReportOpenAIWSProxyAccountFailure(&service.OpenAIFileRoutingError{
		Status:  http.StatusServiceUnavailable,
		Code:    "service_unavailable",
		Message: "store down",
	}))
}

func TestOpenAIFilesScrubsUpstream401403And5xxOnGetDeleteAndContent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(5, service.AccountTypeAPIKey, groupID, 1, "https://files-fault.example"),
	}
	var currentStatus int
	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			return &http.Response{
				StatusCode: currentStatus,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(bytes.NewReader([]byte(
					`{"error":{"message":"Incorrect API key provided: upstream-provider-secret-hint","type":"invalid_request_error"}}`,
				))),
			}, nil
		},
	}

	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, nil)
	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	tenant := service.ResolveOpenAIFileTenant(userKey, 1)
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: "file-fault-1", AccountID: 5, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "clip.mp4", Bytes: 12, Purpose: "user_data", CreatedAt: time.Now().Unix(),
	}, time.Hour))

	for _, upstreamCode := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		currentStatus = upstreamCode

		// GET /v1/files/:id -> scrubbed 502, never leaks upstream 401/403/500 body.
		cGet, recGet := newFilesGinContext(http.MethodGet, "/v1/files/file-fault-1", nil, "", userKey, gin.Params{{Key: "id", Value: "file-fault-1"}})
		h.FilesGet(cGet)
		require.Equal(t, http.StatusBadGateway, recGet.Code)
		require.NotContains(t, recGet.Body.String(), "upstream-provider-secret-hint")
		require.Equal(t, "upstream_error", gjson.GetBytes(recGet.Body.Bytes(), "error.type").String())

		// DELETE /v1/files/:id -> scrubbed 502 and preserves binding so user can retry.
		cDel, recDel := newFilesGinContext(http.MethodDelete, "/v1/files/file-fault-1", nil, "", userKey, gin.Params{{Key: "id", Value: "file-fault-1"}})
		h.FilesDelete(cDel)
		require.Equal(t, http.StatusBadGateway, recDel.Code)
		require.NotContains(t, recDel.Body.String(), "upstream-provider-secret-hint")

		// GET /v1/files/:id/content -> scrubbed 502, never leaks upstream 401/403/500 body.
		cContent, recContent := newFilesGinContext(http.MethodGet, "/v1/files/file-fault-1/content", nil, "", userKey, gin.Params{{Key: "id", Value: "file-fault-1"}})
		h.FilesContent(cContent)
		require.Equal(t, http.StatusBadGateway, recContent.Code)
		require.NotContains(t, recContent.Body.String(), "upstream-provider-secret-hint")
	}

	// Verify Redis binding was preserved after failed upstream DELETEs.
	cList, recList := newFilesGinContext(http.MethodGet, "/v1/files", nil, "", userKey, nil)
	h.FilesList(cList)
	require.Equal(t, http.StatusOK, recList.Code)
	require.Equal(t, int64(1), gjson.GetBytes(recList.Body.Bytes(), "data.#").Int())
}
