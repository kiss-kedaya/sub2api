package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type handlerTestSubsiteProxyRepo struct {
	service.ProxyRepository
	nextID      int64
	proxies     map[int64]*service.Proxy
	boundCounts map[int64]map[int64]int64
}

func newHandlerTestSubsiteProxyRepo() *handlerTestSubsiteProxyRepo {
	return &handlerTestSubsiteProxyRepo{
		nextID:      10,
		proxies:     make(map[int64]*service.Proxy),
		boundCounts: make(map[int64]map[int64]int64),
	}
}

func (m *handlerTestSubsiteProxyRepo) CreateForSubsite(_ context.Context, subsiteID int64, p *service.Proxy) error {
	m.nextID++
	cp := *p
	cp.ID = m.nextID
	sid := subsiteID
	cp.SubsiteID = &sid
	cp.CreatedAt = time.Now().UTC()
	cp.UpdatedAt = cp.CreatedAt
	m.proxies[cp.ID] = &cp
	*p = cp
	return nil
}

func (m *handlerTestSubsiteProxyRepo) GetByIDForSubsite(_ context.Context, subsiteID, id int64) (*service.Proxy, error) {
	p, ok := m.proxies[id]
	if !ok || p.SubsiteID == nil || *p.SubsiteID != subsiteID {
		return nil, service.ErrProxyNotFound
	}
	cp := *p
	return &cp, nil
}

func (m *handlerTestSubsiteProxyRepo) UpdateForSubsite(_ context.Context, subsiteID int64, p *service.Proxy) error {
	cur, ok := m.proxies[p.ID]
	if !ok || cur.SubsiteID == nil || *cur.SubsiteID != subsiteID {
		return service.ErrProxyNotFound
	}
	cp := *p
	sid := subsiteID
	cp.SubsiteID = &sid
	cp.UpdatedAt = time.Now().UTC()
	m.proxies[cp.ID] = &cp
	*p = cp
	return nil
}

func (m *handlerTestSubsiteProxyRepo) DeleteForSubsite(_ context.Context, subsiteID, id int64) error {
	cur, ok := m.proxies[id]
	if !ok || cur.SubsiteID == nil || *cur.SubsiteID != subsiteID {
		return service.ErrProxyNotFound
	}
	delete(m.proxies, id)
	return nil
}

func (m *handlerTestSubsiteProxyRepo) ListBySubsiteWithFiltersAndAccountCount(
	_ context.Context,
	subsiteID int64,
	params pagination.PaginationParams,
	_, _, _ string,
) ([]service.ProxyWithAccountCount, *pagination.PaginationResult, error) {
	out := make([]service.ProxyWithAccountCount, 0)
	for _, p := range m.proxies {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID {
			out = append(out, service.ProxyWithAccountCount{Proxy: *p, AccountCount: m.boundCounts[subsiteID][p.ID]})
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize}, nil
}

func (m *handlerTestSubsiteProxyRepo) ListActiveBySubsite(_ context.Context, subsiteID int64) ([]service.Proxy, error) {
	out := make([]service.Proxy, 0)
	for _, p := range m.proxies {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID && p.Status == service.StatusActive {
			out = append(out, *p)
		}
	}
	return out, nil
}

func (m *handlerTestSubsiteProxyRepo) ListActiveBySubsiteWithAccountCount(_ context.Context, subsiteID int64) ([]service.ProxyWithAccountCount, error) {
	out := make([]service.ProxyWithAccountCount, 0)
	for _, p := range m.proxies {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID && p.Status == service.StatusActive {
			out = append(out, service.ProxyWithAccountCount{Proxy: *p, AccountCount: m.boundCounts[subsiteID][p.ID]})
		}
	}
	return out, nil
}

func (m *handlerTestSubsiteProxyRepo) CountBySubsite(_ context.Context, subsiteID int64) (int64, error) {
	var n int64
	for _, p := range m.proxies {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID {
			n++
		}
	}
	return n, nil
}

func (m *handlerTestSubsiteProxyRepo) CountAccountsByProxyIDForSubsite(_ context.Context, subsiteID, proxyID int64) (int64, error) {
	return m.boundCounts[subsiteID][proxyID], nil
}

type handlerTestPublicProber struct {
	service.ProxyExitInfoProber
}

func (h *handlerTestPublicProber) ProbeProxyPublicOnly(_ context.Context, _ string) (*service.ProxyExitInfo, int64, error) {
	return &service.ProxyExitInfo{IP: "93.184.216.34", CountryCode: "US"}, 35, nil
}

func TestSubsiteSelfOperatedProxyHandler_NeverLeaksPassword_AndBlocksCrossTenantAndSSRF(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newHandlerTestSubsiteProxyRepo()
	consoleSvc := service.NewSubsiteConsoleService(&service.SubsiteService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedProxyDeps(repo, &handlerTestPublicProber{})
	h := NewSubsiteAdminHandler(consoleSvc)

	subA := &service.Subsite{ID: 101, OwnerUserID: 501, Status: service.SubsiteStatusActive}
	subB := &service.Subsite{ID: 202, OwnerUserID: 502, Status: service.SubsiteStatusActive}

	newReqCtx := func(sub *service.Subsite, method, target string, body []byte) (*gin.Context, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(method, target, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(urlvalidator.WithResolver(req.Context(), func(_ context.Context, host string) ([]netip.Addr, error) {
			if host == "proxy.public.example" {
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("10.254.0.10")}, nil
		}))
		c.Request = req
		c.Set(middleware.ContextKeySubsiteOwnerSubsite, sub)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: sub.OwnerUserID})
		return c, rec
	}

	// 1. Create proxy for Subsite A with password -> response must have has_password=true and ZERO password key.
	createBody := []byte(`{"name":"US-Static-01","protocol":"socks5h","host":"proxy.public.example","port":1080,"username":"alice","password":"super-secret-proxy-pass"}`)
	c, rec := newReqCtx(subA, http.MethodPost, "/api/v1/subsite-admin/self-operated/proxies", createBody)
	h.CreateSelfOperatedProxy(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), "super-secret-proxy-pass", "password must NEVER appear in API response")
	require.NotContains(t, rec.Body.String(), `"password":`, "password JSON key must not exist in subsite DTO")

	var createEnv struct {
		Data struct {
			ID          int64 `json:"id"`
			HasPassword bool  `json:"has_password"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &createEnv))
	require.True(t, createEnv.Data.HasPassword)
	createdID := createEnv.Data.ID
	require.Positive(t, createdID)

	// 2. List & ListAll also never return password.
	c, rec = newReqCtx(subA, http.MethodGet, "/api/v1/subsite-admin/self-operated/proxies", nil)
	h.ListSelfOperatedProxies(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), "super-secret-proxy-pass")
	require.NotContains(t, rec.Body.String(), `"password":`)

	c, rec = newReqCtx(subA, http.MethodGet, "/api/v1/subsite-admin/self-operated/proxies/all", nil)
	h.ListAllActiveSelfOperatedProxies(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), "super-secret-proxy-pass")

	// 3. Reject SSRF host (127.1 / 10.254.0.10 / mihomo scheme / mh_ username).
	for _, payload := range []string{
		`{"name":"bad1","protocol":"http","host":"127.1","port":8080}`,
		`{"name":"bad2","protocol":"http","host":"10.254.0.10","port":8080}`,
		`{"name":"bad3","protocol":"mihomo","host":"proxy.public.example","port":8080}`,
		`{"name":"bad4","protocol":"socks5h","host":"proxy.public.example","port":1080,"username":"mh_hijack"}`,
	} {
		c, rec = newReqCtx(subA, http.MethodPost, "/api/v1/subsite-admin/self-operated/proxies", []byte(payload))
		h.CreateSelfOperatedProxy(c)
		require.Equal(t, http.StatusBadRequest, rec.Code, "payload=%s", payload)
	}

	// 4. Cross-tenant IDOR: Subsite B attempting to update/delete/test Subsite A's proxy -> 404.
	c, rec = newReqCtx(subB, http.MethodPut, "/api/v1/subsite-admin/self-operated/proxies/"+strconv.FormatInt(createdID, 10), []byte(`{"name":"stolen"}`))
	c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(createdID, 10)}}
	h.UpdateSelfOperatedProxy(c)
	require.Equal(t, http.StatusNotFound, rec.Code)

	c, rec = newReqCtx(subB, http.MethodPost, "/api/v1/subsite-admin/self-operated/proxies/"+strconv.FormatInt(createdID, 10)+"/test", nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(createdID, 10)}}
	h.TestSelfOperatedProxy(c)
	require.Equal(t, http.StatusNotFound, rec.Code)

	c, rec = newReqCtx(subB, http.MethodDelete, "/api/v1/subsite-admin/self-operated/proxies/"+strconv.FormatInt(createdID, 10), nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(createdID, 10)}}
	h.DeleteSelfOperatedProxy(c)
	require.Equal(t, http.StatusNotFound, rec.Code)

	// 5. Delete while bound -> 409 PROXY_IN_USE.
	repo.boundCounts[subA.ID] = map[int64]int64{createdID: 1}
	c, rec = newReqCtx(subA, http.MethodDelete, "/api/v1/subsite-admin/self-operated/proxies/"+strconv.FormatInt(createdID, 10), nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(createdID, 10)}}
	h.DeleteSelfOperatedProxy(c)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "PROXY_IN_USE")

	// 6. Test preview succeeds on public host.
	c, rec = newReqCtx(subA, http.MethodPost, "/api/v1/subsite-admin/self-operated/proxies/test-preview", []byte(`{"protocol":"socks5h","host":"proxy.public.example","port":1080}`))
	h.TestSelfOperatedProxyPreview(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"success":true`)
}
