//go:build unit

package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func assertZeroSubsiteAuthLeak(t *testing.T, body string) {
	t.Helper()
	upper := strings.ToUpper(body)
	for _, forbidden := range []string{
		"SUBSITE",
		"MAIN_ACCOUNT",
		"CROSS_TENANT",
		"ADMIN_SUBSITE",
		"LOGIN_FORBIDDEN",
		"API_KEY_DISABLED",
		"API_KEY_EXPIRED",
		"ACCESS_DENIED",
		"USER_INACTIVE",
		"USER_NOT_FOUND",
	} {
		require.NotContains(t, upper, forbidden, "response body leaked internal state: %s", body)
	}
}

func newSubsiteHostIsolationTestFixture(t *testing.T) (
	tenantA *service.SubsiteTenant,
	subAID int64,
	subBID int64,
	groupID int64,
	keyRepo *h6FakeAPIKeyRepo,
	apiKeySvc *service.APIKeyService,
	cfg *config.Config,
) {
	t.Helper()
	subAID = 701
	subBID = 702
	groupID = 550
	tenantA = &service.SubsiteTenant{
		ID:           subAID,
		OwnerUserID:  9001,
		Status:       service.SubsiteStatusActive,
		Domain:       "alpha.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
	}

	subRepo := &h6FakeSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			subAID: {ID: subAID, OwnerUserID: 9001, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
			subBID: {ID: subBID, OwnerUserID: 9002, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: groupID, Name: "SharedDistGroup", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			subAID: {{SubsiteID: subAID, GroupID: groupID, Enabled: true, RateMultiplier: 1.5}},
			subBID: {{SubsiteID: subBID, GroupID: groupID, Enabled: true, RateMultiplier: 1.6}},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

	sharedGroup := &service.Group{
		ID:                   groupID,
		Name:                 "SharedDistGroup",
		Platform:             service.PlatformAnthropic,
		Status:               service.StatusActive,
		SubscriptionType:     service.SubscriptionTypeStandard,
		RateMultiplier:       1.0,
		SubsiteDistributable: true,
		Hydrated:             true,
	}

	makeKey := func(id, userID int64, rawKey, role string, subID *int64) *service.APIKey {
		var subCopy *int64
		if subID != nil {
			v := *subID
			subCopy = &v
		}
		gid := groupID
		grp := *sharedGroup
		return &service.APIKey{
			ID:      id,
			UserID:  userID,
			Key:     rawKey,
			Status:  service.StatusAPIKeyActive,
			GroupID: &gid,
			User: &service.User{
				ID:          userID,
				Email:       rawKey + "@example.test",
				Role:        role,
				Status:      service.StatusActive,
				Balance:     100,
				Concurrency: 5,
				SubsiteID:   subCopy,
			},
			Group: &grp,
		}
	}

	keyRepo = &h6FakeAPIKeyRepo{
		byKey: map[string]*service.APIKey{
			"test-iso-main-key":  makeKey(1001, 2001, "test-iso-main-key", service.RoleUser, nil),
			"test-iso-admin-key": makeKey(1002, 2002, "test-iso-admin-key", service.RoleAdmin, nil),
			"test-iso-subA-key":  makeKey(1003, 2003, "test-iso-subA-key", service.RoleUser, &subAID),
			"test-iso-subB-key":  makeKey(1004, 2004, "test-iso-subB-key", service.RoleUser, &subBID),
		},
	}
	cfg = &config.Config{RunMode: config.RunModeStandard}
	apiKeySvc = service.NewAPIKeyService(keyRepo, nil, nil, nil, nil, nil, cfg)
	apiKeySvc.SetSubsiteService(subSvc)
	return tenantA, subAID, subBID, groupID, keyRepo, apiKeySvc, cfg
}

func withSubsiteHostMiddleware(tenant *service.SubsiteTenant) gin.HandlerFunc {
	return func(c *gin.Context) {
		if tenant != nil {
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
			c.Set(SubsiteTenantContextKey, tenant)
		}
		c.Next()
	}
}

func TestSubsiteAPIKeyHostIsolation_StandardAndSimpleMode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, runMode := range []string{config.RunModeStandard, config.RunModeSimple} {
		t.Run("runMode="+runMode, func(t *testing.T) {
			tenantA, _, _, _, _, apiKeySvc, cfg := newSubsiteHostIsolationTestFixture(t)
			cfg.RunMode = runMode

			buildRouter := func(tenant *service.SubsiteTenant, lastReason *IngressRejectReason, lastRejected *bool, lastFallback **service.APIKey, lastFallbackOK *bool) *gin.Engine {
				r := gin.New()
				r.Use(func(c *gin.Context) {
					c.Next()
					*lastReason, *lastRejected = GetIngressRejectReason(c)
					*lastFallback, *lastFallbackOK = GetOpsFallbackAPIKey(c)
				})
				r.Use(withSubsiteHostMiddleware(tenant))
				r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg)))
				okHandler := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) }
				r.POST("/v1/messages", okHandler)
				r.POST("/anthropic/v1/messages", okHandler)
				r.POST("/v1/responses", okHandler)
				r.GET("/v1/models", okHandler)
				r.GET("/v1/usage", okHandler)
				r.GET("/v1/account", okHandler)
				r.GET("/v1/account/key", okHandler)
				r.GET("/v1/sub2api/key", okHandler)
				return r
			}

			endpoints := []struct {
				method      string
				path        string
				isAnthropic bool
			}{
				{http.MethodPost, "/v1/messages", true},
				{http.MethodPost, "/anthropic/v1/messages", true},
				{http.MethodPost, "/v1/responses", false},
				{http.MethodGet, "/v1/models", false},
				{http.MethodGet, "/v1/usage", false},
				{http.MethodGet, "/v1/account", false},
				{http.MethodGet, "/v1/account/key", false},
				{http.MethodGet, "/v1/sub2api/key", false},
			}

			// 1. Active Subsite A host rejects main-site, admin, and Subsite B keys with neutral 401
			// and does NOT attach cross-tenant ops fallback API key identity.
			var reason IngressRejectReason
			var rejected bool
			var fallbackKey *service.APIKey
			var fallbackOK bool
			rSubA := buildRouter(tenantA, &reason, &rejected, &fallbackKey, &fallbackOK)

			for _, foreignKey := range []string{"test-iso-main-key", "test-iso-admin-key", "test-iso-subB-key"} {
				for _, ep := range endpoints {
					reason = ""
					rejected = false
					fallbackKey = nil
					fallbackOK = false
					req := httptest.NewRequest(ep.method, ep.path, nil)
					req.Header.Set("Authorization", "Bearer "+foreignKey)
					w := httptest.NewRecorder()
					rSubA.ServeHTTP(w, req)

					require.Equal(t, http.StatusUnauthorized, w.Code, "key=%s path=%s", foreignKey, ep.path)
					require.True(t, rejected, "key=%s path=%s must mark ingress rejected", foreignKey, ep.path)
					require.Equal(t, IngressRejectInvalidAPIKey, reason, "key=%s path=%s", foreignKey, ep.path)
					require.False(t, fallbackOK, "key=%s path=%s must not attach cross-tenant ops fallback key", foreignKey, ep.path)
					require.Nil(t, fallbackKey, "key=%s path=%s", foreignKey, ep.path)
					body := w.Body.String()
					assertZeroSubsiteAuthLeak(t, body)

					if ep.isAnthropic {
						var env struct {
							Type  string `json:"type"`
							Error struct {
								Type    string `json:"type"`
								Message string `json:"message"`
							} `json:"error"`
						}
						require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
						require.Equal(t, "error", env.Type)
						require.Equal(t, "authentication_error", env.Error.Type)
						require.Equal(t, "Invalid API key", env.Error.Message)
					} else {
						var env struct {
							Code    string `json:"code"`
							Message string `json:"message"`
						}
						require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
						require.Equal(t, "INVALID_API_KEY", env.Code)
						require.Equal(t, "Invalid API key", env.Message)
					}
				}
			}

			// 2. Active Subsite A host allows Subsite A user key across all endpoints.
			for _, ep := range endpoints {
				reason = ""
				rejected = false
				fallbackKey = nil
				fallbackOK = false
				req := httptest.NewRequest(ep.method, ep.path, nil)
				req.Header.Set("Authorization", "Bearer test-iso-subA-key")
				w := httptest.NewRecorder()
				rSubA.ServeHTTP(w, req)
				require.Equal(t, http.StatusOK, w.Code, "subA key must succeed on %s", ep.path)
				require.False(t, rejected)
				require.True(t, fallbackOK)
				require.NotNil(t, fallbackKey)
			}

			// 3. Main-site host (tenant == nil) preserves existing compatibility for main, admin, and Subsite A keys.
			rMain := buildRouter(nil, &reason, &rejected, &fallbackKey, &fallbackOK)
			for _, key := range []string{"test-iso-main-key", "test-iso-admin-key", "test-iso-subA-key"} {
				for _, ep := range endpoints {
					reason = ""
					rejected = false
					req := httptest.NewRequest(ep.method, ep.path, nil)
					req.Header.Set("Authorization", "Bearer "+key)
					w := httptest.NewRecorder()
					rMain.ServeHTTP(w, req)
					require.Equal(t, http.StatusOK, w.Code, "main host must preserve access for key=%s path=%s", key, ep.path)
					require.False(t, rejected)
				}
			}
		})
	}
}

func TestSubsiteAPIKeyHostIsolation_ZeroStatusOracleAndNoAnonymousIPBan(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tenantA, _, _, groupID, keyRepo, apiKeySvc, cfg := newSubsiteHostIsolationTestFixture(t)

	past := time.Now().Add(-time.Hour)
	gid := groupID
	makeForeign := func(id int64, rawKey, keyStatus string, expires *time.Time, ipAllow []string, user *service.User) {
		keyRepo.byKey[rawKey] = &service.APIKey{
			ID:          id,
			UserID:      3000 + id,
			Key:         rawKey,
			Status:      keyStatus,
			ExpiresAt:   expires,
			IPWhitelist: ipAllow,
			GroupID:     &gid,
			User:        user,
			Group: &service.Group{
				ID:                   groupID,
				Name:                 "SharedDistGroup",
				Platform:             service.PlatformAnthropic,
				Status:               service.StatusActive,
				SubscriptionType:     service.SubscriptionTypeStandard,
				RateMultiplier:       1.0,
				SubsiteDistributable: true,
				Hydrated:             true,
			},
		}
	}

	activeMainUser := &service.User{ID: 3001, Role: service.RoleUser, Status: service.StatusActive, Balance: 50}
	inactiveMainUser := &service.User{ID: 3002, Role: service.RoleUser, Status: service.StatusDisabled, Balance: 50}
	makeForeign(1, "test-iso-foreign-disabled", service.StatusAPIKeyDisabled, nil, nil, activeMainUser)
	makeForeign(2, "test-iso-foreign-expired", service.StatusAPIKeyExpired, &past, nil, activeMainUser)
	makeForeign(3, "test-iso-foreign-ipacl", service.StatusAPIKeyActive, nil, []string{"198.51.100.1"}, activeMainUser)
	makeForeign(4, "test-iso-foreign-user-inactive", service.StatusAPIKeyActive, nil, nil, inactiveMainUser)
	makeForeign(5, "test-iso-foreign-user-nil", service.StatusAPIKeyActive, nil, nil, nil)

	r := gin.New()
	r.Use(withSubsiteHostMiddleware(tenantA))
	r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg)))
	r.POST("/v1/responses", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, key := range []string{
		"test-iso-foreign-disabled",
		"test-iso-foreign-expired",
		"test-iso-foreign-ipacl",
		"test-iso-foreign-user-inactive",
		"test-iso-foreign-user-nil",
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req.RemoteAddr = "203.0.113.10:12345"
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code, "key=%s must return neutral 401", key)
		require.Contains(t, w.Body.String(), `"code":"INVALID_API_KEY"`)
		assertZeroSubsiteAuthLeak(t, w.Body.String())
	}

	// Repeated cross-host hits with a valid foreign key must NOT trigger anonymous brute-force 429 ban.
	for i := 0; i < 30; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req.RemoteAddr = "203.0.113.77:54321"
		req.Header.Set("Authorization", "Bearer test-iso-main-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code, "iteration=%d should stay 401 and not 429", i)
		require.Contains(t, w.Body.String(), `"code":"INVALID_API_KEY"`)
	}
}

func TestSubsiteAPIKeyHostIsolation_TeamKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tenantA, subAID, subBID, groupID, keyRepo, apiKeySvc, cfg := newSubsiteHostIsolationTestFixture(t)

	gid := groupID
	teamAID := int64(801)
	teamBID := int64(802)
	teamMainID := int64(803)

	addTeamKey := func(id int64, rawKey string, userSubID *int64, teamID int64, teamSubID *int64) {
		tid := teamID
		keyRepo.byKey[rawKey] = &service.APIKey{
			ID:      id,
			UserID:  4000 + id,
			TeamID:  &tid,
			GroupID: &gid,
			Key:     rawKey,
			Status:  service.StatusAPIKeyActive,
			User: &service.User{
				ID:          4000 + id,
				Role:        service.RoleUser,
				Status:      service.StatusActive,
				Balance:     100,
				Concurrency: 5,
				SubsiteID:   userSubID,
			},
			Team: &service.APIKeyTeamContext{
				ID:        teamID,
				Name:      "Team",
				Status:    service.StatusActive,
				Balance:   100,
				SubsiteID: teamSubID,
			},
			TeamMember: &service.APIKeyTeamMemberContext{
				ID:     5000 + id,
				Role:   service.TeamRoleMember,
				Status: service.StatusActive,
			},
			Group: &service.Group{
				ID:                   groupID,
				Name:                 "SharedDistGroup",
				Platform:             service.PlatformAnthropic,
				Status:               service.StatusActive,
				SubscriptionType:     service.SubscriptionTypeStandard,
				RateMultiplier:       1.0,
				SubsiteDistributable: true,
				Hydrated:             true,
			},
		}
	}

	addTeamKey(1, "test-iso-team-main", nil, teamMainID, nil)
	addTeamKey(2, "test-iso-team-subB", &subBID, teamBID, &subBID)
	addTeamKey(3, "test-iso-team-subA", &subAID, teamAID, &subAID)
	addTeamKey(4, "test-iso-team-mismatch", &subAID, teamBID, &subBID)

	r := gin.New()
	r.Use(withSubsiteHostMiddleware(tenantA))
	r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg)))
	r.POST("/v1/responses", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, foreignTeamKey := range []string{"test-iso-team-main", "test-iso-team-subB"} {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req.Header.Set("Authorization", "Bearer "+foreignTeamKey)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code)
		require.Contains(t, w.Body.String(), `"code":"INVALID_API_KEY"`)
		assertZeroSubsiteAuthLeak(t, w.Body.String())
	}

	reqOK := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	reqOK.Header.Set("Authorization", "Bearer test-iso-team-subA")
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	require.Equal(t, http.StatusOK, wOK.Code)

	reqMismatch := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	reqMismatch.Header.Set("Authorization", "Bearer test-iso-team-mismatch")
	wMismatch := httptest.NewRecorder()
	r.ServeHTTP(wMismatch, reqMismatch)
	require.Equal(t, http.StatusForbidden, wMismatch.Code)
	require.Contains(t, wMismatch.Body.String(), "TEAM_SITE_MISMATCH")
}

func TestSubsiteAPIKeyHostIsolation_GoogleEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, runMode := range []string{config.RunModeStandard, config.RunModeSimple} {
		t.Run("runMode="+runMode, func(t *testing.T) {
			tenantA, _, _, groupID, keyRepo, apiKeySvc, cfg := newSubsiteHostIsolationTestFixture(t)
			cfg.RunMode = runMode
			for _, k := range keyRepo.byKey {
				if k.Group != nil {
					k.Group.Platform = service.PlatformGemini
				}
			}
			// Add a disabled main-site key to verify zero status oracle on Google path too.
			gid := groupID
			keyRepo.byKey["test-iso-goog-disabled-main"] = &service.APIKey{
				ID:      1099,
				UserID:  2099,
				Key:     "test-iso-goog-disabled-main",
				Status:  service.StatusAPIKeyDisabled,
				GroupID: &gid,
				User:    &service.User{ID: 2099, Role: service.RoleUser, Status: service.StatusActive, Balance: 100},
				Group: &service.Group{
					ID:                   groupID,
					Name:                 "SharedDistGroup",
					Platform:             service.PlatformGemini,
					Status:               service.StatusActive,
					SubscriptionType:     service.SubscriptionTypeStandard,
					RateMultiplier:       1.0,
					SubsiteDistributable: true,
					Hydrated:             true,
				},
			}

			var reason IngressRejectReason
			var rejected bool
			var fallbackKey *service.APIKey
			var fallbackOK bool
			buildRouter := func(tenant *service.SubsiteTenant) *gin.Engine {
				r := gin.New()
				r.Use(func(c *gin.Context) {
					c.Next()
					reason, rejected = GetIngressRejectReason(c)
					fallbackKey, fallbackOK = GetOpsFallbackAPIKey(c)
				})
				r.Use(withSubsiteHostMiddleware(tenant))
				r.Use(APIKeyAuthWithSubscriptionGoogle(apiKeySvc, nil, cfg))
				r.GET("/v1beta/models", func(c *gin.Context) { c.Status(http.StatusOK) })
				r.POST("/v1beta/models/gemini:generateContent", func(c *gin.Context) { c.Status(http.StatusOK) })
				return r
			}

			rSubA := buildRouter(tenantA)
			googleEndpoints := []struct {
				method string
				path   string
			}{
				{http.MethodGet, "/v1beta/models"},
				{http.MethodPost, "/v1beta/models/gemini:generateContent"},
			}

			for _, foreignKey := range []string{"test-iso-main-key", "test-iso-admin-key", "test-iso-subB-key", "test-iso-goog-disabled-main"} {
				for _, ep := range googleEndpoints {
					reason = ""
					rejected = false
					fallbackKey = nil
					fallbackOK = false
					req := httptest.NewRequest(ep.method, ep.path, nil)
					req.Header.Set("x-goog-api-key", foreignKey)
					w := httptest.NewRecorder()
					rSubA.ServeHTTP(w, req)

					require.Equal(t, http.StatusUnauthorized, w.Code, "key=%s path=%s", foreignKey, ep.path)
					require.True(t, rejected)
					require.Equal(t, IngressRejectInvalidAPIKey, reason)
					require.False(t, fallbackOK, "key=%s path=%s must not attach cross-tenant ops fallback key", foreignKey, ep.path)
					require.Nil(t, fallbackKey, "key=%s path=%s", foreignKey, ep.path)
					assertZeroSubsiteAuthLeak(t, w.Body.String())

					var env struct {
						Error struct {
							Code    int    `json:"code"`
							Message string `json:"message"`
							Status  string `json:"status"`
						} `json:"error"`
					}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
					require.Equal(t, http.StatusUnauthorized, env.Error.Code)
					require.Equal(t, "UNAUTHENTICATED", env.Error.Status)
					require.Equal(t, "Invalid API key", env.Error.Message)
				}
			}

			// Active Subsite A host allows Subsite A user key on Google endpoints.
			for _, ep := range googleEndpoints {
				reason = ""
				rejected = false
				fallbackKey = nil
				fallbackOK = false
				req := httptest.NewRequest(ep.method, ep.path, nil)
				req.Header.Set("x-goog-api-key", "test-iso-subA-key")
				w := httptest.NewRecorder()
				rSubA.ServeHTTP(w, req)
				require.Equal(t, http.StatusOK, w.Code)
				require.False(t, rejected)
				require.True(t, fallbackOK)
				require.NotNil(t, fallbackKey)
			}

			// Main-site host preserves compatibility for main, admin, and Subsite A keys.
			rMain := buildRouter(nil)
			for _, key := range []string{"test-iso-main-key", "test-iso-admin-key", "test-iso-subA-key"} {
				for _, ep := range googleEndpoints {
					req := httptest.NewRequest(ep.method, ep.path, nil)
					req.Header.Set("x-goog-api-key", key)
					w := httptest.NewRecorder()
					rMain.ServeHTTP(w, req)
					require.Equal(t, http.StatusOK, w.Code, "main host Google must allow key=%s path=%s", key, ep.path)
				}
			}
		})
	}
}

func TestSubsiteAPIKeyHostIsolation_AdmissionRevalidatorAndWSContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tenantA, subAID, subBID, _, keyRepo, apiKeySvc, cfg := newSubsiteHostIsolationTestFixture(t)
	subACtx := service.WithSubsiteTenant(context.Background(), tenantA)

	// 1. Direct revalidator checks against active Subsite A context vs main-site context.
	for _, foreignKey := range []string{"test-iso-main-key", "test-iso-admin-key", "test-iso-subB-key"} {
		initial := keyRepo.byKey[foreignKey]
		revalidator := newAPIKeyAuthRevalidatorWithOptions(
			apiKeySvc.GetByKeyUncached,
			apiKeySvc.IsGroupAllowedForSubsiteAPIKey,
			foreignKey,
			"203.0.113.10",
			initial,
			false,
		)
		_, err := revalidator(subACtx)
		require.Error(t, err, "foreign key=%s must be rejected on Subsite A ctx", foreignKey)
		var rejected *service.APIKeyQueueAuthRejectedError
		require.True(t, errors.As(err, &rejected))
		require.Equal(t, http.StatusUnauthorized, infraerrors.Code(rejected.Err))
		require.Equal(t, "INVALID_API_KEY", infraerrors.Reason(rejected.Err))
		require.Equal(t, "Invalid API key", infraerrors.Message(rejected.Err))
		assertZeroSubsiteAuthLeak(t, err.Error())

		// Same revalidator on main-site context (tenant == nil) remains allowed.
		_, mainErr := revalidator(context.Background())
		require.NoError(t, mainErr, "key=%s must remain allowed on main-site ctx", foreignKey)
	}

	// Subsite A key passes on active Subsite A context.
	subAInitial := keyRepo.byKey["test-iso-subA-key"]
	subARevalidator := newAPIKeyAuthRevalidatorWithOptions(
		apiKeySvc.GetByKeyUncached,
		apiKeySvc.IsGroupAllowedForSubsiteAPIKey,
		"test-iso-subA-key",
		"203.0.113.10",
		subAInitial,
		false,
	)
	_, err := subARevalidator(subACtx)
	require.NoError(t, err)

	// 2. End-to-end WS route middleware -> installed revalidator context propagation test:
	// verify SubsiteTenant survives through NewAPIKeyAuthMiddleware + nextWithAPIKeyAdmissionOwner
	// and catches mid-connection tenant/role mutations on subsequent turns.
	concurrencySvc := service.NewConcurrencyService(nil)
	rWS := gin.New()
	rWS.Use(withSubsiteHostMiddleware(tenantA))
	rWS.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg)))

	var turn1Err, turn2MovedSubBErr, turn3PromotedAdminErr, turn4MovedMainErr error
	rWS.GET("/v1/responses", func(c *gin.Context) {
		wsCtx := c.Request.Context()
		require.True(t, service.HasAPIKeyQueueAuthRevalidator(wsCtx), "WS route must install revalidator even with unlimited concurrency")
		gotTenant, hasTenant := service.SubsiteTenantFromContext(wsCtx)
		require.True(t, hasTenant)
		require.Equal(t, subAID, gotTenant.ID)

		// Turn 1: user belongs to Subsite A -> allowed.
		_, ok, err := concurrencySvc.RevalidateAPIKeyQueueTurn(wsCtx)
		require.True(t, ok)
		turn1Err = err

		// Turn 2: user reassigned to Subsite B mid-connection -> rejected with neutral 401 INVALID_API_KEY.
		movedB := subBID
		keyRepo.byKey["test-iso-subA-key"].User.SubsiteID = &movedB
		_, ok, turn2MovedSubBErr = concurrencySvc.RevalidateAPIKeyQueueTurn(wsCtx)
		require.True(t, ok)

		// Turn 3: user promoted to admin while still carrying Subsite A ID -> rejected.
		backA := subAID
		keyRepo.byKey["test-iso-subA-key"].User.SubsiteID = &backA
		keyRepo.byKey["test-iso-subA-key"].User.Role = service.RoleAdmin
		_, ok, turn3PromotedAdminErr = concurrencySvc.RevalidateAPIKeyQueueTurn(wsCtx)
		require.True(t, ok)

		// Turn 4: user moved to main site (SubsiteID == nil) -> rejected.
		keyRepo.byKey["test-iso-subA-key"].User.Role = service.RoleUser
		keyRepo.byKey["test-iso-subA-key"].User.SubsiteID = nil
		_, ok, turn4MovedMainErr = concurrencySvc.RevalidateAPIKeyQueueTurn(wsCtx)
		require.True(t, ok)

		c.Status(http.StatusOK)
	})

	reqWS := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	reqWS.Header.Set("Authorization", "Bearer test-iso-subA-key")
	wWS := httptest.NewRecorder()
	rWS.ServeHTTP(wWS, reqWS)

	require.Equal(t, http.StatusOK, wWS.Code)
	require.NoError(t, turn1Err)
	for name, revErr := range map[string]error{
		"moved_to_subsite_B": turn2MovedSubBErr,
		"promoted_to_admin":  turn3PromotedAdminErr,
		"moved_to_main_site": turn4MovedMainErr,
	} {
		require.Error(t, revErr, name)
		require.True(t, service.IsAPIKeyQueueErrorKind(revErr, service.APIKeyQueueErrorAuthRejected), name)
		require.Equal(t, http.StatusUnauthorized, infraerrors.Code(revErr), name)
		require.Equal(t, "INVALID_API_KEY", infraerrors.Reason(revErr), name)
		require.Equal(t, "Invalid API key", infraerrors.Message(revErr), name)
		assertZeroSubsiteAuthLeak(t, revErr.Error())
	}
}
