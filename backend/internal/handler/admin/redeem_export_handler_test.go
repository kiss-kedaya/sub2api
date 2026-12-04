package admin

import (
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupRedeemExportRouter() (*gin.Engine, *stubAdminService) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	adminSvc := newStubAdminService()

	h := NewRedeemHandler(adminSvc, nil)
	router.GET("/api/v1/admin/redeem-codes/export", h.Export)
	return router, adminSvc
}

func TestRedeemExportPassesSearchAndSort(t *testing.T) {
	router, adminSvc := setupRedeemExportRouter()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/redeem-codes/export?type=balance&status=unused&search=ABC&sort_by=value&sort_order=asc", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	require.Equal(t, 1, adminSvc.lastListRedeemCodes.calls)
	require.Equal(t, "balance", adminSvc.lastListRedeemCodes.codeType)
	require.Equal(t, "unused", adminSvc.lastListRedeemCodes.status)
	require.Equal(t, "ABC", adminSvc.lastListRedeemCodes.search)
	require.Equal(t, "value", adminSvc.lastListRedeemCodes.sortBy)
	require.Equal(t, "asc", adminSvc.lastListRedeemCodes.sortOrder)
}

func TestRedeemExportSortDefaults(t *testing.T) {
	router, adminSvc := setupRedeemExportRouter()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/redeem-codes/export", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	require.Equal(t, 1, adminSvc.lastListRedeemCodes.calls)
	require.Equal(t, "id", adminSvc.lastListRedeemCodes.sortBy)
	require.Equal(t, "desc", adminSvc.lastListRedeemCodes.sortOrder)
}

func TestRedeemExportRejectsSilentTruncation(t *testing.T) {
	router, adminSvc := setupRedeemExportRouter()
	adminSvc.redeemTotal = 10001

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/redeem-codes/export", nil))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "narrow the filters")
}

func TestRedeemExportSanitizesFormulaInjectionCells(t *testing.T) {
	router, adminSvc := setupRedeemExportRouter()
	uid := int64(42)
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	adminSvc.redeems = []service.RedeemCode{
		{
			ID:         1,
			Code:       "=SUM(A1:A2)1234",
			CodePrefix: "=SUM(A1:",
			Type:       service.RedeemTypeBalance,
			Value:      10.5,
			Status:     service.StatusUsed,
			UsedBy:     &uid,
			User:       &service.User{ID: uid, Email: "=HYPERLINK(\"http://evil.test\",\"click\")@example.com"},
			UsedAt:     &now,
			CreatedAt:  now,
		},
		{
			ID:         2,
			Code:       "+cmd12345678",
			CodePrefix: "+cmd1234",
			Type:       service.RedeemTypeBalance,
			Value:      5.0,
			Status:     service.StatusUsed,
			UsedBy:     &uid,
			User:       &service.User{ID: uid, Email: "-2+3@example.com"},
			UsedAt:     &now,
			CreatedAt:  now,
		},
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/redeem-codes/export", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 3)

	// Row 1: code_mask, code_prefix, used_by_email starting with '=' must be neutralized.
	require.True(t, strings.HasPrefix(records[1][1], "'="), "code_mask must be sanitized: %q", records[1][1])
	require.True(t, strings.HasPrefix(records[1][2], "'="), "code_prefix must be sanitized: %q", records[1][2])
	require.True(t, strings.HasPrefix(records[1][7], "'="), "used_by_email must be sanitized: %q", records[1][7])

	// Row 2: leading '+' and '-' must be neutralized.
	require.True(t, strings.HasPrefix(records[2][1], "'+"), "code_mask must be sanitized: %q", records[2][1])
	require.True(t, strings.HasPrefix(records[2][2], "'+"), "code_prefix must be sanitized: %q", records[2][2])
	require.True(t, strings.HasPrefix(records[2][7], "'-"), "used_by_email must be sanitized: %q", records[2][7])
}
