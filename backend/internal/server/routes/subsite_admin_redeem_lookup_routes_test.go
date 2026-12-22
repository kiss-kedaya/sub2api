//go:build unit

package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type lookupTestRedeemRow struct {
	summary   service.SubsiteRedeemCodeSummary
	subsiteID *int64 // nil represents main-site code
	codeHash  string // non-empty for hashed rows
	plainCode string // non-empty only for legacy unhashed rows
}

type redeemLookupRouteTestRepo struct {
	routeTestSubsiteRepo
	mu       sync.Mutex
	subsites map[int64]*service.Subsite
	rows     []lookupTestRedeemRow
}

func (r *redeemLookupRouteTestRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subsites[ownerUserID]; ok && s != nil {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *redeemLookupRouteTestRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s != nil && s.ID == id {
			cp := *s
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *redeemLookupRouteTestRepo) LookupSubsiteRedeemCodeByPlaintext(_ context.Context, subsiteID int64, codeHash, plaintext string) (*service.SubsiteRedeemCodeSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Hash-first pass, scoped strictly to subsiteID.
	if codeHash != "" {
		for _, row := range r.rows {
			if row.subsiteID == nil || *row.subsiteID != subsiteID {
				continue
			}
			if row.codeHash != "" && row.codeHash == codeHash {
				cp := row.summary
				cp.SubsiteID = *row.subsiteID
				return &cp, nil
			}
		}
	}
	// Legacy plaintext fallback, scoped strictly to subsiteID.
	if plaintext != "" {
		for _, row := range r.rows {
			if row.subsiteID == nil || *row.subsiteID != subsiteID {
				continue
			}
			if row.plainCode != "" && row.plainCode == plaintext {
				cp := row.summary
				cp.SubsiteID = *row.subsiteID
				return &cp, nil
			}
		}
	}
	return nil, service.ErrRedeemCodeNotFound
}

type captureAuditLogRepo struct {
	service.AuditLogRepository
	mu      sync.Mutex
	entries []*service.AuditLog
}

func (r *captureAuditLogRepo) Insert(_ context.Context, log *service.AuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if log != nil {
		cp := *log
		r.entries = append(r.entries, &cp)
	}
	return nil
}

func (r *captureAuditLogRepo) BatchInsert(_ context.Context, logs []*service.AuditLog) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for _, log := range logs {
		if log != nil {
			cp := *log
			r.entries = append(r.entries, &cp)
			n++
		}
	}
	return n, nil
}

func (r *captureAuditLogRepo) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

func (r *captureAuditLogRepo) snapshot() []*service.AuditLog {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*service.AuditLog, len(r.entries))
	copy(out, r.entries)
	return out
}

func newRedeemLookupTestRouter(
	t *testing.T,
	repo *redeemLookupRouteTestRepo,
	rateLimiter *middleware.PanelRateLimiter,
	auditRepo *captureAuditLogRepo,
	injectAuth func(c *gin.Context),
) (*gin.Engine, func()) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	subsiteSvc := service.NewSubsiteService(repo, nil, newRouteTestSubsiteEnabledSettingService(nil), nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	adminHandler := handler.NewSubsiteAdminHandler(consoleSvc)
	handlers := &handler.Handlers{SubsiteAdmin: adminHandler}

	var (
		auditMW  middleware.AuditLogMiddleware
		stopOnce sync.Once
		drain    = func() {}
	)
	if auditRepo != nil {
		auditSvc := service.NewAuditLogService(auditRepo, nil)
		auditSvc.Start()
		drain = func() {
			stopOnce.Do(auditSvc.Stop)
		}
		t.Cleanup(drain)
		auditMW = middleware.NewAuditLogMiddleware(auditSvc)
	}

	r := gin.New()
	v1 := r.Group("/api/v1")
	RegisterSubsiteAdminRoutesWithSettings(
		v1,
		handlers,
		middleware.JWTAuthMiddleware(injectAuth),
		auditMW,
		middleware.NewSubsiteOwnerAuthMiddleware(subsiteSvc),
		middleware.NewSubsiteOwnerStepUpMiddleware(nil, nil),
		rateLimiter,
		nil,
	)
	return r, drain
}

func postRedeemLookup(r *gin.Engine, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/redeem-codes/lookup", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func TestSubsiteAdminRedeemLookup_SuccessZeroOracleHashAndLegacy(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	subAID := int64(101)
	subBID := int64(202)
	usedByID := int64(9001)
	usedAt := now.Add(-3 * time.Hour)
	futureExp := now.Add(72 * time.Hour)
	pastExp := now.Add(-2 * time.Hour)

	usedHashPlain := "SUBA-USED-HASH-998877"
	unusedHashPlain := "SUBA-FREE-HASH-112233"
	expiredHashPlain := "SUBA-EXP-HASH-445566"
	legacyPlain := "SUBA-LEGACY-PLAIN-777"
	bonusHashPlain := "SUBA-BONUS-HASH-6655"
	mainSitePlain := "MAIN-SECRET-CODE-0001"
	otherSubPlain := "SUBB-SECRET-CODE-0002"
	syntheticPlain := "SYNTHETIC-LEDGER-0003"

	repo := &redeemLookupRouteTestRepo{
		subsites: map[int64]*service.Subsite{
			10: {ID: subAID, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub A"},
			20: {ID: subBID, OwnerUserID: 20, Status: service.SubsiteStatusActive, SiteName: "Sub B"},
		},
		rows: []lookupTestRedeemRow{
			{
				subsiteID: &subAID,
				codeHash:  service.HashRedeemCode(usedHashPlain),
				summary: service.SubsiteRedeemCodeSummary{
					ID:             1,
					CodePrefix:     "SUBA-USE",
					Type:           service.RedeemTypeBalance,
					Value:          50.0,
					Status:         service.StatusUsed,
					UsedBy:         &usedByID,
					UsedByUsername: "alice_demo",
					UsedByEmail:    "alice@example.test",
					UsedAt:         &usedAt,
					Notes:          "launch promo",
					SourceRef:      "subsite_redeem:101:balance:secret",
					SubsiteID:      subAID,
					CreatedAt:      now.Add(-24 * time.Hour),
					ExpiresAt:      &futureExp,
				},
			},
			{
				subsiteID: &subAID,
				codeHash:  service.HashRedeemCode(unusedHashPlain),
				summary: service.SubsiteRedeemCodeSummary{
					ID:         2,
					CodePrefix: "SUBA-FRE",
					Type:       service.RedeemTypeBalance,
					Value:      10.0,
					Status:     service.StatusUnused,
					Notes:      "unused code",
					SubsiteID:  subAID,
					CreatedAt:  now.Add(-12 * time.Hour),
					ExpiresAt:  &futureExp,
				},
			},
			{
				subsiteID: &subAID,
				codeHash:  service.HashRedeemCode(expiredHashPlain),
				summary: service.SubsiteRedeemCodeSummary{
					ID:         3,
					CodePrefix: "SUBA-EXP",
					Type:       service.RedeemTypeBalance,
					Value:      15.0,
					Status:     service.StatusUnused,
					SubsiteID:  subAID,
					CreatedAt:  now.Add(-48 * time.Hour),
					ExpiresAt:  &pastExp,
				},
			},
			{
				subsiteID: &subAID,
				plainCode: legacyPlain, // legacy row without code_hash
				summary: service.SubsiteRedeemCodeSummary{
					ID:         4,
					CodePrefix: "SUBA-LEG",
					Type:       service.RedeemTypeBalance,
					Value:      20.0,
					Status:     service.StatusRevoked,
					SubsiteID:  subAID,
					CreatedAt:  now.Add(-72 * time.Hour),
				},
			},
			{
				subsiteID: &subAID,
				codeHash:  service.HashRedeemCode(bonusHashPlain),
				summary: service.SubsiteRedeemCodeSummary{
					ID:         5,
					CodePrefix: "SUBA-BON",
					Type:       service.RedeemTypeSubsiteBonus,
					Value:      8.5,
					Status:     service.StatusUnused,
					Notes:      "welcome bonus",
					SubsiteID:  subAID,
					CreatedAt:  now.Add(-6 * time.Hour),
				},
			},
			{
				subsiteID: nil, // main-site code (subsite_id IS NULL)
				codeHash:  service.HashRedeemCode(mainSitePlain),
				summary: service.SubsiteRedeemCodeSummary{
					ID:          6,
					CodePrefix:  "MAIN-SEC",
					Type:        service.RedeemTypeBalance,
					Value:       999.0,
					Status:      service.StatusUsed,
					UsedBy:      &usedByID,
					UsedByEmail: "main-vip@example.test",
					UsedAt:      &usedAt,
					CreatedAt:   now.Add(-24 * time.Hour),
				},
			},
			{
				subsiteID: &subBID, // other subsite's code
				codeHash:  service.HashRedeemCode(otherSubPlain),
				summary: service.SubsiteRedeemCodeSummary{
					ID:          7,
					CodePrefix:  "SUBB-SEC",
					Type:        service.RedeemTypeBalance,
					Value:       88.0,
					Status:      service.StatusUsed,
					UsedBy:      &usedByID,
					UsedByEmail: "other-sub@example.test",
					UsedAt:      &usedAt,
					SubsiteID:   subBID,
					CreatedAt:   now.Add(-24 * time.Hour),
				},
			},
			{
				subsiteID: &subAID, // synthetic ledger row must never be exposed
				codeHash:  service.HashRedeemCode(syntheticPlain),
				summary: service.SubsiteRedeemCodeSummary{
					ID:         8,
					CodePrefix: "SYNTHETI",
					Type:       service.RedeemTypeCryptoRevoke,
					Value:      -10.0,
					Status:     service.StatusUsed,
					SubsiteID:  subAID,
					CreatedAt:  now.Add(-24 * time.Hour),
				},
			},
		},
	}

	auditRepo := &captureAuditLogRepo{}
	r, drainAudit := newRedeemLookupTestRouter(t, repo, nil, auditRepo, func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 10})
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Next()
	})

	// 1. Used hashed code belonging to subsite A (with leading/trailing spaces).
	w := postRedeemLookup(r, `{"code":"  `+usedHashPlain+`  "}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.NotContains(t, w.Body.String(), usedHashPlain, "must never echo plaintext code")
	require.NotContains(t, w.Body.String(), "subsite_id", "must not expose internal subsite_id")
	require.NotContains(t, w.Body.String(), "source_ref", "must not expose internal source_ref")

	var resp struct {
		Code int `json:"code"`
		Data struct {
			Found      bool           `json:"found"`
			RedeemCode map[string]any `json:"redeem_code"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Data.Found)
	require.Equal(t, "SUBA-USE****", resp.Data.RedeemCode["code"])
	require.Equal(t, service.RedeemTypeBalance, resp.Data.RedeemCode["type"])
	require.Equal(t, float64(50), resp.Data.RedeemCode["value"])
	require.Equal(t, service.StatusUsed, resp.Data.RedeemCode["status"])
	require.Equal(t, float64(usedByID), resp.Data.RedeemCode["used_by"])
	require.Equal(t, "alice_demo", resp.Data.RedeemCode["used_by_username"])
	require.Equal(t, "alice@example.test", resp.Data.RedeemCode["used_by_email"])
	require.NotEmpty(t, resp.Data.RedeemCode["used_at"])
	require.Equal(t, "launch promo", resp.Data.RedeemCode["notes"])

	// 2. Unused hashed code belonging to subsite A -> no user fields.
	w = postRedeemLookup(r, `{"code":"`+unusedHashPlain+`"}`)
	require.Equal(t, http.StatusOK, w.Code)
	resp = struct {
		Code int `json:"code"`
		Data struct {
			Found      bool           `json:"found"`
			RedeemCode map[string]any `json:"redeem_code"`
		} `json:"data"`
	}{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Data.Found)
	require.Equal(t, service.StatusUnused, resp.Data.RedeemCode["status"])
	require.Nil(t, resp.Data.RedeemCode["used_by"])
	require.Nil(t, resp.Data.RedeemCode["used_by_email"])
	require.Nil(t, resp.Data.RedeemCode["used_by_username"])
	require.Nil(t, resp.Data.RedeemCode["used_at"])

	// 3. Expired code (status=unused with past expires_at) resolves to status=expired.
	w = postRedeemLookup(r, `{"code":"`+expiredHashPlain+`"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Data.Found)
	require.Equal(t, service.StatusExpired, resp.Data.RedeemCode["status"])

	// 4. Legacy plaintext-only code hit.
	w = postRedeemLookup(r, `{"code":"`+legacyPlain+`"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Data.Found)
	require.Equal(t, service.StatusRevoked, resp.Data.RedeemCode["status"])
	require.Equal(t, "SUBA-LEG****", resp.Data.RedeemCode["code"])

	// 5. Subsite bonus redeem code hit.
	w = postRedeemLookup(r, `{"code":"`+bonusHashPlain+`"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Data.Found)
	require.Equal(t, service.RedeemTypeSubsiteBonus, resp.Data.RedeemCode["type"])
	require.Equal(t, float64(8.5), resp.Data.RedeemCode["value"])

	// 6. ZERO EXISTENCE ORACLE: nonexistent, main-site (subsite_id IS NULL),
	// other subsite (subsite_id != S), and synthetic ledger rows MUST produce
	// byte-for-byte identical HTTP status and JSON response bodies.
	wNotFound := postRedeemLookup(r, `{"code":"DOES-NOT-EXIST-12345"}`)
	wMainSite := postRedeemLookup(r, `{"code":"`+mainSitePlain+`"}`)
	wOtherSub := postRedeemLookup(r, `{"code":"`+otherSubPlain+`"}`)
	wSynthetic := postRedeemLookup(r, `{"code":"`+syntheticPlain+`"}`)

	require.Equal(t, http.StatusOK, wNotFound.Code)
	require.Equal(t, wNotFound.Code, wMainSite.Code)
	require.Equal(t, wNotFound.Code, wOtherSub.Code)
	require.Equal(t, wNotFound.Code, wSynthetic.Code)

	require.Equal(t, wNotFound.Body.String(), wMainSite.Body.String(), "main-site code must be indistinguishable from nonexistent")
	require.Equal(t, wNotFound.Body.String(), wOtherSub.Body.String(), "other-subsite code must be indistinguishable from nonexistent")
	require.Equal(t, wNotFound.Body.String(), wSynthetic.Body.String(), "synthetic ledger row must be indistinguishable from nonexistent")

	var notFoundResp struct {
		Data struct {
			Found      bool `json:"found"`
			RedeemCode any  `json:"redeem_code"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wNotFound.Body.Bytes(), &notFoundResp))
	require.False(t, notFoundResp.Data.Found)
	require.Nil(t, notFoundResp.Data.RedeemCode)

	// 7. Input validation: empty/whitespace, overlong, malformed JSON.
	wBlank := postRedeemLookup(r, `{"code":"   "}`)
	require.Equal(t, http.StatusBadRequest, wBlank.Code)
	wTooLong := postRedeemLookup(r, `{"code":"`+strings.Repeat("A", 129)+`"}`)
	require.Equal(t, http.StatusBadRequest, wTooLong.Code)
	wMalformed := postRedeemLookup(r, `{not-json`)
	require.Equal(t, http.StatusBadRequest, wMalformed.Code)

	// 8. SkipAudit: drain the async writer and confirm none of the read-only lookup calls persisted audit rows.
	drainAudit()
	require.Equal(t, 0, auditRepo.count(), "SkipAudit must suppress audit entries for read-only lookup")
}

func TestSubsiteAdminRedeemLookup_AuthGuardsLifecycleAndRateLimit(t *testing.T) {
	subAID := int64(101)
	suspendedSubID := int64(102)
	plainCode := "SUB-GUARD-TEST-1234"
	repo := &redeemLookupRouteTestRepo{
		subsites: map[int64]*service.Subsite{
			10: {ID: subAID, OwnerUserID: 10, Status: service.SubsiteStatusActive},
			11: {ID: suspendedSubID, OwnerUserID: 11, Status: service.SubsiteStatusSuspended},
		},
		rows: []lookupTestRedeemRow{
			{
				subsiteID: &suspendedSubID,
				codeHash:  service.HashRedeemCode(plainCode),
				summary: service.SubsiteRedeemCodeSummary{
					ID:         99,
					CodePrefix: "SUB-GUAR",
					Type:       service.RedeemTypeBalance,
					Value:      5.0,
					Status:     service.StatusUnused,
					SubsiteID:  suspendedSubID,
					CreatedAt:  time.Now().UTC(),
				},
			},
		},
	}

	// 1. Non-owner rejected with 403 SUBSITE_NOT_OWNER AND request body omitted from audit log.
	auditRepo := &captureAuditLogRepo{}
	rNonOwner, drainNonOwnerAudit := newRedeemLookupTestRouter(t, repo, nil, auditRepo, func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 999})
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Next()
	})
	w := postRedeemLookup(rNonOwner, `{"code":"SECRET-CODE-SHOULD-NOT-LEAK"}`)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_NOT_OWNER")
	drainNonOwnerAudit()
	entries := auditRepo.snapshot()
	require.Len(t, entries, 1, "denied non-owner POST must persist an audit entry")
	require.Equal(t, "<credential-bearing body omitted>", entries[0].RequestBody)
	require.NotContains(t, entries[0].RequestBody, "SECRET-CODE-SHOULD-NOT-LEAK")

	// 2. Personal API key (uak_) rejected with 403 PERSONAL_API_KEY_FORBIDDEN.
	rAPIKey, _ := newRedeemLookupTestRouter(t, repo, nil, nil, func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 10})
		c.Set("auth_method", service.AuditAuthMethodUserAPIKey)
		c.Next()
	})
	w = postRedeemLookup(rAPIKey, `{"code":"`+plainCode+`"}`)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")

	// 3. Unauthenticated rejected with 401.
	rUnauth, _ := newRedeemLookupTestRouter(t, repo, nil, nil, func(c *gin.Context) {
		c.Next()
	})
	w = postRedeemLookup(rUnauth, `{"code":"`+plainCode+`"}`)
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// 4. Subsite host context returns neutral 404 (MainSiteOnlyMiddleware).
	rSubHost, _ := newRedeemLookupTestRouter(t, repo, nil, nil, func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 10})
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Next()
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/redeem-codes/lookup", bytes.NewBufferString(`{"code":"`+plainCode+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(service.WithSubsiteTenant(req.Context(), &service.SubsiteTenant{ID: subAID, Domain: "sub.example.test"}))
	wSubHost := httptest.NewRecorder()
	rSubHost.ServeHTTP(wSubHost, req)
	require.Equal(t, http.StatusNotFound, wSubHost.Code)

	// 5. Suspended owner can still perform read-only lookup of their own historical codes.
	rSuspended, _ := newRedeemLookupTestRouter(t, repo, nil, nil, func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Next()
	})
	wSuspended := postRedeemLookup(rSuspended, `{"code":"`+plainCode+`"}`)
	require.Equal(t, http.StatusOK, wSuspended.Code)
	require.Contains(t, wSuspended.Body.String(), `"found":true`)

	// 6. Rate limiting: 30 requests/min allowed, 31st blocked with 429.
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()
	limiter := middleware.NewPanelRateLimiter(rdb, nil)

	rLimited, _ := newRedeemLookupTestRouter(t, repo, limiter, nil, func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 10})
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Next()
	})
	for i := 0; i < 30; i++ {
		resp := postRedeemLookup(rLimited, `{"code":"RATE-TEST-CODE"}`)
		require.Equal(t, http.StatusOK, resp.Code, "request %d should be allowed", i+1)
	}
	resp31 := postRedeemLookup(rLimited, `{"code":"RATE-TEST-CODE"}`)
	require.Equal(t, http.StatusTooManyRequests, resp31.Code, "31st lookup in 1 minute must be rate-limited")
}
