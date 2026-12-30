//go:build unit

package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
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

type handlerTestVideoStageStore struct {
	mu           sync.Mutex
	blobs        map[string][]byte
	deletedIDs   []string
	putErr       error
	rateLimitErr error
}

func (s *handlerTestVideoStageStore) Put(_ context.Context, _ service.OpenAIFileTenant, fileID string, reader io.Reader, _ int64, _ time.Duration) (int, string, error) {
	if s.putErr != nil {
		return 0, "", s.putErr
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return 0, "", err
	}
	s.mu.Lock()
	if s.blobs == nil {
		s.blobs = make(map[string][]byte)
	}
	s.blobs[fileID] = data
	s.mu.Unlock()
	sum := sha256.Sum256(data)
	return 1, hex.EncodeToString(sum[:]), nil
}

func (s *handlerTestVideoStageStore) OpenToWriter(_ context.Context, fileID string, _ int, w io.Writer) error {
	s.mu.Lock()
	data, ok := s.blobs[fileID]
	s.mu.Unlock()
	if !ok {
		return service.ErrOpenAIFileNotFound
	}
	_, err := w.Write(data)
	return err
}

func (s *handlerTestVideoStageStore) Delete(_ context.Context, _ service.OpenAIFileTenant, fileID string, _ int) error {
	s.mu.Lock()
	delete(s.blobs, fileID)
	s.deletedIDs = append(s.deletedIDs, fileID)
	s.mu.Unlock()
	return nil
}

func (s *handlerTestVideoStageStore) CheckRateLimit(_ context.Context, _ service.OpenAIFileTenant) error {
	return s.rateLimitErr
}

func (s *handlerTestVideoStageStore) deletedSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.deletedIDs))
	copy(out, s.deletedIDs)
	return out
}

type handlerTestVideoBridgeExpander struct {
	called   bool
	expanded []byte
	err      error
}

func (e *handlerTestVideoBridgeExpander) ExpandStagedVideoRequest(_ context.Context, _ service.OpenAIFileTenant, _ *service.OpenAIFilePinnedResolution, _ []byte) ([]byte, bool, error) {
	e.called = true
	if e.err != nil {
		return nil, false, e.err
	}
	return e.expanded, true, nil
}

func buildHandlerTestMP4(extraMoov []byte, drefURLFlags uint32, drefExtra []byte) []byte {
	mkBox := func(typ string, payload []byte) []byte {
		b := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(b[0:4], uint32(len(b)))
		copy(b[4:8], typ)
		copy(b[8:], payload)
		return b
	}
	mkFull := func(typ string, flags uint32, payload []byte) []byte {
		p := make([]byte, 4+len(payload))
		p[1] = byte((flags >> 16) & 0xff)
		p[2] = byte((flags >> 8) & 0xff)
		p[3] = byte(flags & 0xff)
		copy(p[4:], payload)
		return mkBox(typ, p)
	}
	ftypPayload := make([]byte, 12)
	copy(ftypPayload[0:4], "isom")
	copy(ftypPayload[8:12], "mp41")
	ftyp := mkBox("ftyp", ftypPayload)

	urlEntry := mkFull("url ", drefURLFlags, drefExtra)
	drefPayload := make([]byte, 4+len(urlEntry))
	binary.BigEndian.PutUint32(drefPayload[0:4], 1)
	copy(drefPayload[4:], urlEntry)
	dref := mkFull("dref", 0, drefPayload)

	hdlrPayload := make([]byte, 12)
	copy(hdlrPayload[4:8], "vide")
	hdlr := mkFull("hdlr", 0, hdlrPayload)

	mdia := mkBox("mdia", append(hdlr, mkBox("minf", mkBox("dinf", dref))...))
	moovChildren := mkBox("trak", mdia)
	if len(extraMoov) > 0 {
		moovChildren = append(moovChildren, extraMoov...)
	}
	moov := mkBox("moov", moovChildren)
	mdat := mkBox("mdat", []byte("mp4-video-mdat-bytes"))
	return append(append(ftyp, moov...), mdat...)
}

func TestOpenAIFilesGatewayStagedLifecycleIsolationAndZeroBalanceDelete(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	// Group has only OAuth account -> no native /v1/files API-key candidate.
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeOAuth, groupID, 1, "https://chatgpt.example"),
	}
	upstream := &filesTestUpstream{}
	stageStore := &handlerTestVideoStageStore{}
	h, _, balCache := newOpenAIFilesTestHandler(t, accounts, upstream, nil, func(cfg *config.Config) {
		cfg.Gateway.VideoBridgeEnabled = true
		cfg.Gateway.VideoStageMaxFileBytes = 32 << 20
		cfg.Gateway.VideoStageTTLSeconds = 900
	})
	h.gatewayService.SetVideoStageStore(stageStore)

	user1Key := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	user1ZeroBalKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 0.0, nil, nil)
	user2Key := makeFilesTestAPIKey(2, 201, groupID, service.PlatformOpenAI, 10.0, nil, nil)

	// Non-video upload with purpose=user_data MUST NOT stage (keeps PR #1229 503).
	var nonVideoBuf bytes.Buffer
	mw := multipart.NewWriter(&nonVideoBuf)
	require.NoError(t, mw.WriteField("purpose", "user_data"))
	pw, err := mw.CreateFormFile("file", "notes.txt")
	require.NoError(t, err)
	_, err = pw.Write([]byte("hello world"))
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	cTxt, recTxt := newFilesGinContext(http.MethodPost, "/v1/files", nonVideoBuf.Bytes(), mw.FormDataContentType(), user1Key, nil)
	h.FilesUpload(cTxt)
	require.Equal(t, http.StatusServiceUnavailable, recTxt.Code)

	// Video upload with purpose != "user_data" MUST NOT stage (keeps PR #1229 503).
	validMP4 := buildHandlerTestMP4(nil, 0x000001, nil)
	ctBatch, rawBatch := makeMultipartVideoBody(t, "batch", "clip.mp4", validMP4)
	cBatch, recBatch := newFilesGinContext(http.MethodPost, "/v1/files", rawBatch, ctBatch, user1Key, nil)
	h.FilesUpload(cBatch)
	require.Equal(t, http.StatusServiceUnavailable, recBatch.Code)

	// Valid MP4 + purpose=user_data stages into gateway_staged with file-stg-* ID.
	ctMP4, rawMP4 := makeMultipartVideoBody(t, "user_data", "clip.mp4", validMP4)
	cUp, recUp := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, user1Key, nil)
	h.FilesUpload(cUp)
	require.Equal(t, http.StatusOK, recUp.Code, recUp.Body.String())
	stagedID := gjson.GetBytes(recUp.Body.Bytes(), "id").String()
	require.True(t, strings.HasPrefix(stagedID, service.OpenAIFileStagedIDPrefix))
	require.True(t, service.ValidateOpenAIFileID(stagedID))
	require.Equal(t, "processed", gjson.GetBytes(recUp.Body.Bytes(), "status").String())
	require.Empty(t, upstream.snapshot(), "staged upload on OAuth-only group must not call upstream")

	// Seed a native upstream file alongside the staged file to verify GET /v1/files lists both.
	tenant1 := service.ResolveOpenAIFileTenant(user1Key, 1)
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant1, &service.OpenAIFileRecord{
		FileID: "file-native-1", AccountID: 99, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "doc.pdf", Bytes: 10, Purpose: "user_data", CreatedAt: time.Now().Unix() - 10,
	}, time.Hour))

	cList, recList := newFilesGinContext(http.MethodGet, "/v1/files", nil, "", user1Key, nil)
	h.FilesList(cList)
	require.Equal(t, http.StatusOK, recList.Code)
	require.Equal(t, int64(2), gjson.GetBytes(recList.Body.Bytes(), "data.#").Int())

	// GET /v1/files/:id returns staged metadata directly (no upstream call).
	params := gin.Params{{Key: "id", Value: stagedID}}
	cGet, recGet := newFilesGinContext(http.MethodGet, "/v1/files/"+stagedID, nil, "", user1Key, params)
	h.FilesGet(cGet)
	require.Equal(t, http.StatusOK, recGet.Code)
	require.Equal(t, stagedID, gjson.GetBytes(recGet.Body.Bytes(), "id").String())

	// GET /v1/files/:id/content on gateway_staged -> deterministic 400 (anti-object-storage abuse).
	cCont, recCont := newFilesGinContext(http.MethodGet, "/v1/files/"+stagedID+"/content", nil, "", user1Key, params)
	h.FilesContent(cCont)
	require.Equal(t, http.StatusBadRequest, recCont.Code)
	require.Equal(t, "staged_file_content_unsupported", gjson.GetBytes(recCont.Body.Bytes(), "error.code").String())

	// Cross-tenant IDOR -> uniform 404 on GET, DELETE, and content (no existence oracle).
	cIDORGet, recIDORGet := newFilesGinContext(http.MethodGet, "/v1/files/"+stagedID, nil, "", user2Key, params)
	h.FilesGet(cIDORGet)
	require.Equal(t, http.StatusNotFound, recIDORGet.Code)
	cIDORCont, recIDORCont := newFilesGinContext(http.MethodGet, "/v1/files/"+stagedID+"/content", nil, "", user2Key, params)
	h.FilesContent(cIDORCont)
	require.Equal(t, http.StatusNotFound, recIDORCont.Code)
	cIDORDel, recIDORDel := newFilesGinContext(http.MethodDelete, "/v1/files/"+stagedID, nil, "", user2Key, params)
	h.FilesDelete(cIDORDel)
	require.Equal(t, http.StatusNotFound, recIDORDel.Code)

	// DELETE /v1/files/:id preserves 0-balance exemption, unlinks staged chunks, and releases quota.
	balCache.setBalance(1, 0.0)
	cDel, recDel := newFilesGinContext(http.MethodDelete, "/v1/files/"+stagedID, nil, "", user1ZeroBalKey, params)
	h.FilesDelete(cDel)
	require.Equal(t, http.StatusOK, recDel.Code)
	require.True(t, gjson.GetBytes(recDel.Body.Bytes(), "deleted").Bool())
	require.Contains(t, stageStore.deletedSnapshot(), stagedID)
}

func TestOpenAIFilesUploadNeverSilentlyDegradesOnTransient429502503AndFallsBackOnUnsupported404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	validMP4 := buildHandlerTestMP4(nil, 0x000001, nil)
	ctMP4, rawMP4 := makeMultipartVideoBody(t, "user_data", "clip.mp4", validMP4)

	// 1. Transient 429 / 502 / 503 on native API-Key candidate MUST NEVER silently degrade to gateway_staged!
	for _, transientStatus := range []int{http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("no_degrade_on_%d", transientStatus), func(t *testing.T) {
			accounts := []service.Account{
				makeOpenAIFilesTestAccount(2, service.AccountTypeAPIKey, groupID, 1, "https://native.example"),
			}
			upstream := &filesTestUpstream{
				handler: func(call filesTestUpstreamCall) (*http.Response, error) {
					return &http.Response{
						StatusCode: transientStatus,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"message":"temporary upstream fault"}}`))),
					}, nil
				},
			}
			stageStore := &handlerTestVideoStageStore{}
			h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, func(cfg *config.Config) {
				cfg.Gateway.VideoBridgeEnabled = true
			})
			h.gatewayService.SetVideoStageStore(stageStore)

			userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
			c, rec := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
			h.FilesUpload(c)
			require.NotEqual(t, http.StatusOK, rec.Code, "transient %d must NOT silently degrade to gateway_staged", transientStatus)
			require.Empty(t, stageStore.blobs)
		})
	}

	// 2. Explicit upstream unsupported (404 Files API is not enabled) cleanly falls back to gateway_staged.
	t.Run("fallback_on_explicit_404_unsupported", func(t *testing.T) {
		accounts := []service.Account{
			makeOpenAIFilesTestAccount(2, service.AccountTypeAPIKey, groupID, 1, "https://relay.example"),
		}
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"message":"Files API is not enabled","type":"not_found_error"}}`))),
				}, nil
			},
		}
		stageStore := &handlerTestVideoStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
		})
		h.gatewayService.SetVideoStageStore(stageStore)

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
		c, rec := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
		h.FilesUpload(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.True(t, strings.HasPrefix(gjson.GetBytes(rec.Body.Bytes(), "id").String(), service.OpenAIFileStagedIDPrefix))
	})

	// 3. Fail closed when VideoBridgeEnabled=false or VideoStageStore=nil (Hard Gate A).
	t.Run("fail_closed_when_disabled_or_nil_store", func(t *testing.T) {
		accounts := []service.Account{
			makeOpenAIFilesTestAccount(1, service.AccountTypeOAuth, groupID, 1, "https://chatgpt.example"),
		}
		h, _, _ := newOpenAIFilesTestHandler(t, accounts, &filesTestUpstream{}, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true // enabled, but no VideoStageStore attached!
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
		c, rec := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
		h.FilesUpload(c)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})

	// 4. Native API-key account in transient 429 cooldown MUST NOT silently degrade to gateway_staged.
	t.Run("no_degrade_when_native_apikey_in_429_cooldown", func(t *testing.T) {
		future := time.Now().Add(5 * time.Minute)
		coolingNative := makeOpenAIFilesTestAccount(10, service.AccountTypeAPIKey, groupID, 1, "https://native.example")
		coolingNative.RateLimitResetAt = &future
		stageStore := &handlerTestVideoStageStore{}
		upstream := &filesTestUpstream{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{coolingNative}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
		})
		h.gatewayService.SetVideoStageStore(stageStore)

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
		c, rec := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
		h.FilesUpload(c)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, "cooling native API-key must fail closed, never silently stage")
		require.Empty(t, stageStore.blobs)
	})

	// 5. Mixed group (relay 404 + native API-key in 429 cooldown) MUST NOT silently degrade to gateway_staged.
	t.Run("no_degrade_in_mixed_group_relay_404_plus_cooling_native", func(t *testing.T) {
		future := time.Now().Add(5 * time.Minute)
		relayAcc := makeOpenAIFilesTestAccount(20, service.AccountTypeAPIKey, groupID, 1, "https://relay.example")
		coolingNative := makeOpenAIFilesTestAccount(21, service.AccountTypeAPIKey, groupID, 2, "https://native.example")
		coolingNative.RateLimitResetAt = &future
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.Equal(t, int64(20), call.AccountID)
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"message":"Files API is not enabled","type":"not_found_error"}}`))),
				}, nil
			},
		}
		stageStore := &handlerTestVideoStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{relayAcc, coolingNative}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
		})
		h.gatewayService.SetVideoStageStore(stageStore)

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
		c, rec := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
		h.FilesUpload(c)
		require.Equal(t, http.StatusNotFound, rec.Code, "must NOT stage while a native API-key in the group is only cooling down")
		require.Empty(t, stageStore.blobs)
	})

	// 6. All active API-key accounts freshly marked OpenAISIWCCapabilityFiles (PR #1390 fast-fail)
	// fall back directly to gateway_staged with 0 upstream calls.
	t.Run("all_fresh_files_unsupported_fast_fallbacks_zero_upstream_calls", func(t *testing.T) {
		relay1 := makeOpenAIFilesTestAccount(30, service.AccountTypeAPIKey, groupID, 1, "https://relay1.example")
		relay2 := makeOpenAIFilesTestAccount(31, service.AccountTypeAPIKey, groupID, 2, "https://relay2.example")
		// Simulate PR #1390 fast-fail / no-selectable-account outcome when every relay is freshly marked unsupported.
		future := time.Now().Add(5 * time.Minute)
		relay1.TempUnschedulableUntil = &future
		relay2.TempUnschedulableUntil = &future
		upstream := &filesTestUpstream{}
		stageStore := &handlerTestVideoStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{relay1, relay2}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
		})
		h.gatewayService.SetVideoStageStore(stageStore)
		h.gatewayService.RecordOpenAIFilesUnsupportedCapability(context.Background(), &relay1)
		h.gatewayService.RecordOpenAIFilesUnsupportedCapability(context.Background(), &relay2)

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
		require.True(t, h.gatewayService.CanFallbackOpenAIVideoUploadToStaging(context.Background(), userKey, nil))

		c, rec := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
		h.FilesUpload(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.True(t, strings.HasPrefix(gjson.GetBytes(rec.Body.Bytes(), "id").String(), service.OpenAIFileStagedIDPrefix))
		require.Empty(t, upstream.snapshot(), "must stage immediately with 0 upstream calls when all configured API-keys are freshly marked Files-unsupported")
	})

	// 7. Five-account non-Files relay pool (4x 404 + 1x New-API 400 "Model name not specified")
	// with production default maxAccountSwitches=3 must probe all 5 accounts and fall back cleanly to gateway_staged.
	t.Run("five_relay_pool_with_default_switch_cap_and_newapi_400_falls_back_to_staging", func(t *testing.T) {
		accounts := []service.Account{
			makeOpenAIFilesTestAccount(41, service.AccountTypeAPIKey, groupID, 1, "https://relay1.example"),
			makeOpenAIFilesTestAccount(42, service.AccountTypeAPIKey, groupID, 2, "https://relay2.example"),
			makeOpenAIFilesTestAccount(43, service.AccountTypeAPIKey, groupID, 3, "https://newapi.example"),
			makeOpenAIFilesTestAccount(44, service.AccountTypeAPIKey, groupID, 4, "https://relay4.example"),
			makeOpenAIFilesTestAccount(45, service.AccountTypeAPIKey, groupID, 5, "https://relay5.example"),
		}
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if call.AccountID == 43 {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"message":"Model name not specified, model name cannot be empty","type":"api_error"}}`))),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"message":"Files API is not enabled","type":"not_found_error"}}`))),
				}, nil
			},
		}
		stageStore := &handlerTestVideoStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
		})
		h.maxAccountSwitches = 3 // production default (smaller than 5-account pool)
		h.gatewayService.SetVideoStageStore(stageStore)

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
		c, rec := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
		h.FilesUpload(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.True(t, strings.HasPrefix(gjson.GetBytes(rec.Body.Bytes(), "id").String(), service.OpenAIFileStagedIDPrefix))
		require.Len(t, upstream.snapshot(), 5, "all 5 non-Files relays should be probed without prematurely leaking 404/400")
	})

	// 8. Stage-first mode (gateway.video_bridge_stage_first=true) stages MP4 user_data directly
	// with 0 upstream calls (matching official upstream sub2api) while non-video uploads still route upstream.
	t.Run("stage_first_stages_mp4_directly_with_zero_upstream_calls", func(t *testing.T) {
		accounts := []service.Account{
			makeOpenAIFilesTestAccount(51, service.AccountTypeAPIKey, groupID, 1, "https://relay1.example"),
			makeOpenAIFilesTestAccount(52, service.AccountTypeAPIKey, groupID, 2, "https://relay2.example"),
		}
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"file-upstream-doc-1","object":"file","bytes":12,"created_at":1700000000,"filename":"batch.jsonl","purpose":"batch","status":"processed"}`))),
				}, nil
			},
		}
		stageStore := &handlerTestVideoStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeStageFirst = true
		})
		h.gatewayService.SetVideoStageStore(stageStore)

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
		cMP4, recMP4 := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
		h.FilesUpload(cMP4)
		require.Equal(t, http.StatusOK, recMP4.Code, recMP4.Body.String())
		require.True(t, strings.HasPrefix(gjson.GetBytes(recMP4.Body.Bytes(), "id").String(), service.OpenAIFileStagedIDPrefix))
		require.Empty(t, upstream.snapshot(), "stage_first MP4 upload must not call upstream /v1/files")

		// Non-video file (batch JSONL) must still forward to upstream /v1/files.
		var docBuf bytes.Buffer
		docW := multipart.NewWriter(&docBuf)
		require.NoError(t, docW.WriteField("purpose", "batch"))
		docPart, err := docW.CreateFormFile("file", "batch.jsonl")
		require.NoError(t, err)
		_, err = docPart.Write([]byte(`{"custom_id":"1"}`))
		require.NoError(t, err)
		require.NoError(t, docW.Close())

		cDoc, recDoc := newFilesGinContext(http.MethodPost, "/v1/files", docBuf.Bytes(), docW.FormDataContentType(), userKey, nil)
		h.FilesUpload(cDoc)
		require.Equal(t, http.StatusOK, recDoc.Code, recDoc.Body.String())
		require.Equal(t, "file-upstream-doc-1", gjson.GetBytes(recDoc.Body.Bytes(), "id").String())
		require.Len(t, upstream.snapshot(), 1)

		// Non-MP4 video (WebM) must NOT be intercepted by MP4-only direct staging; it stays on the upstream route.
		var webmBuf bytes.Buffer
		webmW := multipart.NewWriter(&webmBuf)
		require.NoError(t, webmW.WriteField("purpose", "user_data"))
		webmHdr := make(textproto.MIMEHeader)
		webmHdr.Set("Content-Disposition", `form-data; name="file"; filename="clip.webm"`)
		webmHdr.Set("Content-Type", "video/webm")
		webmPart, err := webmW.CreatePart(webmHdr)
		require.NoError(t, err)
		_, err = webmPart.Write([]byte{0x1A, 0x45, 0xDF, 0xA3, 0x01, 0x02, 0x03, 0x04})
		require.NoError(t, err)
		require.NoError(t, webmW.Close())

		cWebm, recWebm := newFilesGinContext(http.MethodPost, "/v1/files", webmBuf.Bytes(), webmW.FormDataContentType(), userKey, nil)
		h.FilesUpload(cWebm)
		require.Equal(t, http.StatusOK, recWebm.Code, recWebm.Body.String())
		require.Equal(t, "file-upstream-doc-1", gjson.GetBytes(recWebm.Body.Bytes(), "id").String())
		require.Len(t, upstream.snapshot(), 2)
	})
}

func TestOpenAIFilesVideoStagingSecurityAndQuotaErrorCodes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeOAuth, groupID, 1, "https://chatgpt.example"),
	}
	stageStore := &handlerTestVideoStageStore{}
	h, _, _ := newOpenAIFilesTestHandler(t, accounts, &filesTestUpstream{}, nil, func(cfg *config.Config) {
		cfg.Gateway.VideoBridgeEnabled = true
		cfg.Gateway.VideoStageMaxFileBytes = 32 << 20
	})
	h.gatewayService.SetVideoStageStore(stageStore)
	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)

	// Malicious cmov, external dref, and M3U8 disguised as MP4 -> deterministic 400.
	cmovBox := make([]byte, 12)
	binary.BigEndian.PutUint32(cmovBox[0:4], 12)
	copy(cmovBox[4:8], "cmov")
	copy(cmovBox[8:12], "zlib")

	for name, badBytes := range map[string][]byte{
		"cmov_bomb":     buildHandlerTestMP4(cmovBox, 0x000001, nil),
		"external_dref": buildHandlerTestMP4(nil, 0x000000, []byte("http://169.254.169.254/latest\x00")),
		"m3u8_disguise": []byte("#EXTM3U\n#EXTINF:5,\nhttp://internal/a.ts\n"),
	} {
		t.Run(name, func(t *testing.T) {
			ct, raw := makeMultipartVideoBody(t, "user_data", "evil.mp4", badBytes)
			c, rec := newFilesGinContext(http.MethodPost, "/v1/files", raw, ct, userKey, nil)
			h.FilesUpload(c)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
		})
	}

	validMP4 := buildHandlerTestMP4(nil, 0x000001, nil)
	ctMP4, rawMP4 := makeMultipartVideoBody(t, "user_data", "clip.mp4", validMP4)

	// Tenant quota exceeded -> 429 video_storage_quota_exceeded.
	stageStore.putErr = service.ErrOpenAIVideoStorageQuotaExceeded
	cQuota, recQuota := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
	h.FilesUpload(cQuota)
	require.Equal(t, http.StatusTooManyRequests, recQuota.Code)
	require.Equal(t, "video_storage_quota_exceeded", gjson.GetBytes(recQuota.Body.Bytes(), "error.code").String())

	// Global budget full -> 503 video_storage_full.
	stageStore.putErr = service.ErrOpenAIVideoStorageFull
	cFull, recFull := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
	h.FilesUpload(cFull)
	require.Equal(t, http.StatusServiceUnavailable, recFull.Code)
	require.Equal(t, "video_storage_full", gjson.GetBytes(recFull.Body.Bytes(), "error.code").String())

	// Rate limit exceeded -> 429 video_upload_rate_limit_exceeded.
	stageStore.putErr = nil
	stageStore.rateLimitErr = service.ErrOpenAIVideoStageRateLimited
	cRL, recRL := newFilesGinContext(http.MethodPost, "/v1/files", rawMP4, ctMP4, userKey, nil)
	h.FilesUpload(cRL)
	require.Equal(t, http.StatusTooManyRequests, recRL.Code)
	require.Equal(t, "video_upload_rate_limit_exceeded", gjson.GetBytes(recRL.Body.Bytes(), "error.code").String())
}

func TestOpenAIStagedFileGuardrailsOnChatResponsesAndWebSocket(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 10
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeAPIKey, groupID, 1, "https://acc1.example"),
	}
	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			respJSON := `{"id":"resp_expanded_ok","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":50,"output_tokens":5}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(respJSON))),
			}, nil
		},
	}
	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, func(cfg *config.Config) {
		cfg.Gateway.VideoBridgeEnabled = true
	})
	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 10.0, nil, nil)
	tenant := service.ResolveOpenAIFileTenant(userKey, 1)

	stagedID := "file-stg-11112222333344445555666677778888"
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: stagedID, AccountID: 0, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "clip.mp4", Bytes: 120, Purpose: "user_data", CreatedAt: time.Now().Unix(),
		StorageMode: service.OpenAIFileStorageModeGatewayStaged, StagedKind: service.OpenAIFileStagedKindVideoMP4,
		ChunkCount: 1, ChunkSize: service.OpenAIVideoStageChunkSize,
	}, 15*time.Minute))
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: "file-native-1", AccountID: 1, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "doc.pdf", Bytes: 20, Purpose: "user_data", CreatedAt: time.Now().Unix(),
	}, time.Hour))

	// 1. Chat Completions receiving file-stg-* -> deterministic 400 invalid_request_error (never 503).
	chatBody := []byte(fmt.Sprintf(`{"model":"gpt-4o","stream":false,"messages":[{"role":"user","content":[{"type":"file","file":{"file_id":%q}}]}]}`, stagedID))
	cCC, recCC := newFilesGinContext(http.MethodPost, "/v1/chat/completions", chatBody, "application/json", userKey, nil)
	h.ChatCompletions(cCC)
	require.Equal(t, http.StatusBadRequest, recCC.Code, recCC.Body.String())
	require.Equal(t, "invalid_request_error", gjson.GetBytes(recCC.Body.Bytes(), "error.type").String())
	require.Empty(t, upstream.snapshot())

	// 2. Mixing upstream_passthrough + gateway_staged on /v1/responses -> deterministic 400.
	mixedBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_file","file_id":"file-native-1"},{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
	cMix, recMix := newFilesGinContext(http.MethodPost, "/v1/responses", mixedBody, "application/json", userKey, nil)
	h.Responses(cMix)
	require.Equal(t, http.StatusBadRequest, recMix.Code, recMix.Body.String())
	require.Contains(t, recMix.Body.String(), "cannot mix gateway-staged")
	require.Empty(t, upstream.snapshot())

	// 3. HTTP /v1/responses with file-stg-* before PR-3 expander is installed -> deterministic 400 (never 503).
	stagedRespBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
	cRespNoBridge, recRespNoBridge := newFilesGinContext(http.MethodPost, "/v1/responses", stagedRespBody, "application/json", userKey, nil)
	h.Responses(cRespNoBridge)
	require.Equal(t, http.StatusBadRequest, recRespNoBridge.Code, recRespNoBridge.Body.String())
	require.Equal(t, "invalid_request_error", gjson.GetBytes(recRespNoBridge.Body.Bytes(), "error.type").String())
	require.Empty(t, upstream.snapshot())

	// 4. HTTP /v1/responses with PR-3 expander hook installed -> expands body and forwards cleanly.
	expander := &handlerTestVideoBridgeExpander{
		expanded: []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"expanded-frame"}]}]}`),
	}
	h.gatewayService.SetVideoBridgeExpander(expander)
	cRespExpanded, recRespExpanded := newFilesGinContext(http.MethodPost, "/v1/responses", stagedRespBody, "application/json", userKey, nil)
	h.Responses(cRespExpanded)
	require.Equal(t, http.StatusOK, recRespExpanded.Code, recRespExpanded.Body.String())
	require.True(t, expander.called)
	require.Len(t, upstream.snapshot(), 1)
	require.Contains(t, string(upstream.snapshot()[0].Body), "expanded-frame")
	h.gatewayService.SetVideoBridgeExpander(nil)

	// 5. Responses WebSocket Turn 1 & Turn 2 guardrails for file-stg-* -> deterministic 400 error frame + StatusPolicyViolation (never 503/1013).
	wsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ws_t1\",\"object\":\"response\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n"))
	}))
	defer wsUpstream.Close()

	wsAcc := makeOpenAIFilesTestAccount(11, service.AccountTypeAPIKey, groupID, 1, wsUpstream.URL+"/v1")
	wsAcc.Extra["openai_apikey_responses_websockets_v2_mode"] = service.OpenAIWSIngressModeHTTPBridge
	wsCfg := &config.Config{RunMode: config.RunModeSimple}
	wsCfg.Default.RateMultiplier = 1
	wsCfg.Security.URLAllowlist.AllowInsecureHTTP = true
	wsCfg.Security.URLAllowlist.AllowPrivateHosts = true
	wsCfg.Gateway.VideoBridgeEnabled = true
	wsCfg.Gateway.OpenAIWS.Enabled = true
	wsCfg.Gateway.OpenAIWS.APIKeyEnabled = true
	wsCfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	wsCfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	wsCfg.Gateway.OpenAIWS.IngressModeDefault = service.OpenAIWSIngressModeHTTPBridge
	wsCfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 5
	wsCfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 5
	wsCfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 5
	wsBilling := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, wsCfg, nil)
	t.Cleanup(wsBilling.Stop)
	wsConc := service.NewConcurrencyService(&concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	})
	wsGateway := service.NewOpenAIGatewayService(
		&wsStickyMultiAccountRepo{accounts: []service.Account{wsAcc}},
		&wsGoneUsageRepo{}, &wsGoneBillingRepo{}, nil, nil, nil,
		nil, wsCfg, nil, wsConc, service.NewBillingService(wsCfg, nil), nil, wsBilling,
		&wsGoneHTTPUpstream{client: &http.Client{}}, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
	)
	require.NoError(t, wsGateway.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: stagedID, AccountID: 0, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "clip.mp4", Bytes: 120, Purpose: "user_data", CreatedAt: time.Now().Unix(),
		StorageMode: service.OpenAIFileStorageModeGatewayStaged, StagedKind: service.OpenAIFileStagedKindVideoMP4,
		ChunkCount: 1, ChunkSize: service.OpenAIVideoStageChunkSize,
	}, 15*time.Minute))
	wsHandler := NewOpenAIGatewayHandler(wsGateway, wsConc, wsBilling, service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, wsCfg), nil, nil, nil, nil, wsCfg)

	wsRouter := gin.New()
	wsRouter.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), userKey)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: userKey.UserID, Concurrency: 5})
		c.Next()
	})
	wsRouter.GET("/openai/v1/responses", wsHandler.ResponsesWebSocket)
	wsSrv := httptest.NewServer(wsRouter)
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http") + "/openai/v1/responses"

	// Turn 1 with file-stg-* -> structured 400 error frame + PolicyViolation close.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel1()
	conn1, _, err := coderws.Dial(ctx1, wsURL, nil)
	require.NoError(t, err)
	defer func() { _ = conn1.CloseNow() }()
	wsTurnStaged := []byte(fmt.Sprintf(`{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
	require.NoError(t, conn1.Write(ctx1, coderws.MessageText, wsTurnStaged))
	_, errFrame1, err := conn1.Read(ctx1)
	require.NoError(t, err)
	require.Equal(t, "error", gjson.GetBytes(errFrame1, "type").String())
	require.Equal(t, int64(http.StatusBadRequest), gjson.GetBytes(errFrame1, "status").Int())
	require.Equal(t, "invalid_request_error", gjson.GetBytes(errFrame1, "error.type").String())
	_, _, closeErr1 := conn1.Read(ctx1)
	require.Equal(t, coderws.StatusPolicyViolation, coderws.CloseStatus(closeErr1))

	// Turn 2 with file-stg-* after normal Turn 1 -> structured 400 error frame + PolicyViolation close (never 1013).
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	conn2, _, err := coderws.Dial(ctx2, wsURL, nil)
	require.NoError(t, err)
	defer func() { _ = conn2.CloseNow() }()
	require.NoError(t, conn2.Write(ctx2, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"turn 1"}]}`)))
	_, resp1, err := conn2.Read(ctx2)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(resp1, "type").String())

	require.NoError(t, conn2.Write(ctx2, coderws.MessageText, wsTurnStaged))
	_, errFrame2, err := conn2.Read(ctx2)
	require.NoError(t, err)
	require.Equal(t, "error", gjson.GetBytes(errFrame2, "type").String())
	require.Equal(t, int64(http.StatusBadRequest), gjson.GetBytes(errFrame2, "status").Int())
	require.Equal(t, "invalid_request_error", gjson.GetBytes(errFrame2, "error.type").String())
	_, _, closeErr2 := conn2.Read(ctx2)
	require.Equal(t, coderws.StatusPolicyViolation, coderws.CloseStatus(closeErr2))

	// Must never attribute staged-file / mixed-storage client errors to upstream account failure.
	require.False(t, shouldReportOpenAIWSProxyAccountFailure(service.ErrOpenAIFileMixedStorageConflict))
	require.False(t, shouldReportOpenAIWSProxyAccountFailure(service.ErrOpenAIStagedFileUnsupportedEndpoint))
}
