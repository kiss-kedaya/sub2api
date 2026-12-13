package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type historyRepo struct {
	service.RedeemCodeRepository
	userID      int64
	params      pagination.PaginationParams
	codeType    string
	legacyLimit int
	items       []service.RedeemCode
}

func TestRedeemHistoryConfiguredPageLimit(t *testing.T) {
	repo := &historyRepo{}
	h := NewRedeemHandler(service.NewRedeemService(repo, nil, nil, nil, nil, nil, nil, nil))
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/v1/redeem/history?page_size=1000", nil)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	response.SetPaginationLimitsLoader(c, func() (int, int) { return 20, 50 })
	h.GetHistory(c)
	require.Equal(t, 200, w.Code)
	require.Equal(t, 50, repo.params.PageSize)
	require.Contains(t, w.Body.String(), `"page_size":50`)
}

func (r *historyRepo) ListByUser(_ context.Context, userID int64, limit int) ([]service.RedeemCode, error) {
	r.userID, r.legacyLimit = userID, limit
	if r.items != nil {
		return r.items, nil
	}
	return []service.RedeemCode{}, nil
}
func (r *historyRepo) ListByUserPaginated(_ context.Context, userID int64, params pagination.PaginationParams, codeType string) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	r.userID, r.params, r.codeType = userID, params, codeType
	if r.items != nil {
		filtered := make([]service.RedeemCode, 0, len(r.items))
		for _, it := range r.items {
			if codeType == "" || it.Type == codeType || (codeType == service.RedeemTypeBalance && it.Type == service.RedeemTypePaymentBalance) {
				filtered = append(filtered, it)
			}
		}
		return filtered, &pagination.PaginationResult{Total: int64(len(filtered))}, nil
	}
	return []service.RedeemCode{}, &pagination.PaginationResult{Total: 101}, nil
}
func TestRedeemHistory(t *testing.T) {
	for _, tt := range []struct {
		name, query        string
		userID             int64
		status, page, size int
	}{
		{"legacy", "", 7, 200, 0, 0},
		{"default", "?page=1", 7, 200, 1, 20},
		{"size only", "?page_size=50", 7, 200, 1, 50},
		{"second user", "?page=2&page_size=100&user_id=7", 8, 200, 2, 100},
		{"cap", "?page_size=101", 7, 200, 1, 100},
		{"beyond last", "?page=100&page_size=20", 7, 200, 100, 20},
		{"zero", "?page=0", 7, 400, 0, 0},
		{"negative", "?page_size=-1", 7, 400, 0, 0},
		{"invalid", "?page=abc", 7, 400, 0, 0},
		{"overflow", "?page=9223372036854775807", 7, 400, 0, 0},
		{"unauthenticated", "?page=1", 0, 401, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &historyRepo{}
			h := NewRedeemHandler(service.NewRedeemService(repo, nil, nil, nil, nil, nil, nil, nil))
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "/api/v1/redeem/history"+tt.query, nil)
			if tt.userID != 0 {
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: tt.userID})
			}
			h.GetHistory(c)
			require.Equal(t, tt.status, w.Code)
			if tt.status != 200 {
				require.Zero(t, repo.userID)
				return
			}
			require.Equal(t, tt.userID, repo.userID)
			var body struct {
				Data json.RawMessage `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			if tt.query == "" {
				require.Equal(t, 25, repo.legacyLimit)
				require.JSONEq(t, "[]", string(body.Data))
				return
			}
			require.Equal(t, tt.page, repo.params.Page)
			require.Equal(t, tt.size, repo.params.PageSize)
			var data struct {
				Items []service.RedeemCode `json:"items"`
				Total int                  `json:"total"`
				Page  int                  `json:"page"`
				Size  int                  `json:"page_size"`
			}
			require.NoError(t, json.Unmarshal(body.Data, &data))
			require.NotNil(t, data.Items)
			require.Equal(t, 101, data.Total)
			require.Equal(t, tt.page, data.Page)
			require.Equal(t, tt.size, data.Size)
		})
	}
}

type redeemHistoryInvoiceSettingRepo struct {
	vals map[string]string
}

func (s *redeemHistoryInvoiceSettingRepo) Get(_ context.Context, key string) (*service.Setting, error) {
	v, ok := s.vals[key]
	if !ok {
		return nil, service.ErrSettingNotFound
	}
	return &service.Setting{Key: key, Value: v}, nil
}
func (s *redeemHistoryInvoiceSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	v, ok := s.vals[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}
func (s *redeemHistoryInvoiceSettingRepo) Set(_ context.Context, key, value string) error {
	s.vals[key] = value
	return nil
}
func (s *redeemHistoryInvoiceSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := s.vals[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (s *redeemHistoryInvoiceSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		s.vals[k] = v
	}
	return nil
}
func (s *redeemHistoryInvoiceSettingRepo) GetAll(context.Context) (map[string]string, error) {
	return s.vals, nil
}
func (s *redeemHistoryInvoiceSettingRepo) Delete(_ context.Context, key string) error {
	delete(s.vals, key)
	return nil
}

type redeemHistoryInvoiceRepoStub struct {
	userSubsiteID int64
	activeMap     map[int64]invoice.OrderInvoiceSummary
}

func (r *redeemHistoryInvoiceRepoStub) WithConfigLock(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}
func (r *redeemHistoryInvoiceRepoStub) GetUserBalanceSnapshot(context.Context, int64) (decimal.Decimal, decimal.Decimal, int64, error) {
	return decimal.NewFromInt(100), decimal.Zero, r.userSubsiteID, nil
}
func (r *redeemHistoryInvoiceRepoStub) GetOrdersForInvoicePreview(context.Context, int64, []int64) ([]invoice.InvoiceEligibleOrder, error) {
	return nil, nil
}
func (r *redeemHistoryInvoiceRepoStub) GetRedeemCodesForInvoicePreview(context.Context, int64, []int64) ([]invoice.InvoiceEligibleRedeemCode, error) {
	return nil, nil
}
func (r *redeemHistoryInvoiceRepoStub) GetByUserAndIdempotencyKey(context.Context, int64, string) (*invoice.InvoiceRequest, error) {
	return nil, nil
}
func (r *redeemHistoryInvoiceRepoStub) CreateInvoiceRequestAtomic(context.Context, invoice.CreateInvoiceRequestAtomicInput) (*invoice.InvoiceRequest, float64, bool, error) {
	return nil, 0, false, nil
}
func (r *redeemHistoryInvoiceRepoStub) ClaimForApproveSubmit(context.Context, int64, int64, bool) (*invoice.InvoiceRequest, bool, error) {
	return nil, false, nil
}
func (r *redeemHistoryInvoiceRepoStub) RevertSubmittingToPendingReview(context.Context, int64, time.Time, string) (*invoice.InvoiceRequest, error) {
	return nil, nil
}
func (r *redeemHistoryInvoiceRepoStub) MarkSubmittingUnknown(context.Context, int64, *time.Time, string) (*invoice.InvoiceRequest, error) {
	return nil, nil
}
func (r *redeemHistoryInvoiceRepoStub) RejectPendingRequestAtomic(context.Context, int64, int64, string) (*invoice.InvoiceRequest, float64, error) {
	return nil, 0, nil
}
func (r *redeemHistoryInvoiceRepoStub) ApplyUpstreamStateAtomic(context.Context, invoice.ApplyUpstreamStateInput) (*invoice.InvoiceRequest, float64, bool, error) {
	return nil, 0, false, nil
}
func (r *redeemHistoryInvoiceRepoStub) GetByID(context.Context, int64) (*invoice.InvoiceRequest, error) {
	return nil, nil
}
func (r *redeemHistoryInvoiceRepoStub) GetByUserAndID(context.Context, int64, int64) (*invoice.InvoiceRequest, error) {
	return nil, nil
}
func (r *redeemHistoryInvoiceRepoStub) List(context.Context, invoice.InvoiceListParams) (*invoice.InvoiceListResult, error) {
	return &invoice.InvoiceListResult{}, nil
}
func (r *redeemHistoryInvoiceRepoStub) GetActiveOrderInvoiceMap(context.Context, int64, []int64) (map[int64]invoice.OrderInvoiceSummary, error) {
	return nil, nil
}
func (r *redeemHistoryInvoiceRepoStub) GetActiveRedeemInvoiceMap(_ context.Context, _ int64, ids []int64) (map[int64]invoice.OrderInvoiceSummary, error) {
	out := make(map[int64]invoice.OrderInvoiceSummary)
	for _, id := range ids {
		if s, ok := r.activeMap[id]; ok {
			out[id] = s
		}
	}
	return out, nil
}
func (r *redeemHistoryInvoiceRepoStub) HasActiveInvoiceForOrder(context.Context, int64) (bool, error) {
	return false, nil
}
func (r *redeemHistoryInvoiceRepoStub) CountActiveUpstreamInvoices(context.Context) (int64, error) {
	return 0, nil
}
func (r *redeemHistoryInvoiceRepoStub) CountUncertainUpstreamInvoices(context.Context) (int64, error) {
	return 0, nil
}

func TestRedeemHistoryTypeWhitelistAndInvoiceEnrichment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().UTC()
	usedBy := int64(7)
	sampleItems := []service.RedeemCode{
		{ID: 1, Code: "REDEEM-SECRET-PLAIN-1", CodePrefix: "REDE1111", Type: service.RedeemTypeBalance, Value: 25, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 2, Code: "ADMIN-SECRET-PLAIN-2", CodePrefix: "ADMN2222", Type: service.AdjustmentTypeAdminBalance, Value: 40, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 3, Code: "ADMIN-SECRET-PLAIN-3", CodePrefix: "ADMN3333", Type: service.AdjustmentTypeAdminBalance, Value: -10, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 4, Code: "PAY-SECRET-PLAIN-4", CodePrefix: "PAYB4444", Type: service.RedeemTypePaymentBalance, Value: 50, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 5, Code: "CONC-SECRET-PLAIN-5", CodePrefix: "CONC5555", Type: service.RedeemTypeConcurrency, Value: 2, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 6, Code: "PAY-7-1700000000", CodePrefix: "PAY-7-17", Type: service.RedeemTypeBalance, Value: 100, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 7, Code: "crypto-deadbeef01", CodePrefix: "crypto-d", Type: service.RedeemTypeBalance, Value: 50, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 8, Code: "REDEEM-SECRET-PLAIN-8", CodePrefix: "REDE8888", Type: service.RedeemTypeBalance, Value: 40, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
	}

	repo := &historyRepo{items: sampleItems}
	settingRepo := &redeemHistoryInvoiceSettingRepo{
		vals: map[string]string{
			invoice.SettingKeyInvoiceEnabled:        "true",
			service.SettingSubscriptionUSDToCNYRate: "7.2", // must NOT affect 1:1 balance rate
		},
	}
	invRepo := &redeemHistoryInvoiceRepoStub{
		activeMap: map[int64]invoice.OrderInvoiceSummary{
			8: {InvoiceRequestID: 90, InvoiceNo: "INV-2", Status: invoice.InvoiceStatusCompleted, RedFlushStatus: invoice.InvoiceRedFlushNone, Downloadable: true},
		},
	}
	invSvc := service.NewInvoiceService(invRepo, settingRepo, nil, nil, nil, payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef")))

	h := NewRedeemHandler(service.NewRedeemService(repo, nil, nil, nil, nil, nil, nil, nil))
	h.SetInvoiceService(invSvc)

	// 1. Invalid ?type= rejected with 400 Bad Request.
	wBad := httptest.NewRecorder()
	cBad, _ := gin.CreateTestContext(wBad)
	cBad.Request = httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?page=1&type=invalid_type", nil)
	cBad.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	h.GetHistory(cBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	// 2. Valid ?type=admin_balance filters and enriches consistently.
	wType := httptest.NewRecorder()
	cType, _ := gin.CreateTestContext(wType)
	cType.Request = httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?page=1&type=admin_balance", nil)
	cType.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	h.GetHistory(cType)
	require.Equal(t, http.StatusOK, wType.Code)
	require.Equal(t, service.AdjustmentTypeAdminBalance, repo.codeType)

	// 3. Paginated enrichment parity + no plaintext code leak.
	wPag := httptest.NewRecorder()
	cPag, _ := gin.CreateTestContext(wPag)
	cPag.Request = httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?page=1&page_size=20", nil)
	cPag.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	h.GetHistory(cPag)
	require.Equal(t, http.StatusOK, wPag.Code)
	require.NotContains(t, wPag.Body.String(), "SECRET-PLAIN")
	var pagResp struct {
		Data struct {
			Items []dto.RedeemCode `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wPag.Body.Bytes(), &pagResp))
	require.Len(t, pagResp.Data.Items, 8)
	// Item 1: eligible balance, 1:1 CNY = 25.00
	require.True(t, pagResp.Data.Items[0].InvoiceEligible)
	require.NotNil(t, pagResp.Data.Items[0].InvoiceAmountCNY)
	require.Equal(t, 25.0, *pagResp.Data.Items[0].InvoiceAmountCNY)
	require.Equal(t, "REDE****", pagResp.Data.Items[0].Code)
	// Items 2..7: positive admin_balance, negative admin_balance, payment_balance, concurrency, legacy PAY-*, legacy crypto-* -> not eligible
	for _, idx := range []int{1, 2, 3, 4, 5, 6} {
		require.False(t, pagResp.Data.Items[idx].InvoiceEligible)
		require.Nil(t, pagResp.Data.Items[idx].Invoice)
		require.Nil(t, pagResp.Data.Items[idx].InvoiceAmountCNY)
	}
	// Item 8: already invoiced balance redeem code
	require.False(t, pagResp.Data.Items[7].InvoiceEligible)
	require.NotNil(t, pagResp.Data.Items[7].Invoice)
	require.Equal(t, "INV-2", pagResp.Data.Items[7].Invoice.InvoiceNo)

	// 4. Legacy non-paginated branch returns exact same enrichment & masking.
	wLegacy := httptest.NewRecorder()
	cLegacy, _ := gin.CreateTestContext(wLegacy)
	cLegacy.Request = httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history", nil)
	cLegacy.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	h.GetHistory(cLegacy)
	require.Equal(t, http.StatusOK, wLegacy.Code)
	require.NotContains(t, wLegacy.Body.String(), "SECRET-PLAIN")
	var legacyResp struct {
		Data []dto.RedeemCode `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wLegacy.Body.Bytes(), &legacyResp))
	require.Len(t, legacyResp.Data, 8)
	require.True(t, legacyResp.Data[0].InvoiceEligible)
	require.NotNil(t, legacyResp.Data[0].InvoiceAmountCNY)
	require.Equal(t, 25.0, *legacyResp.Data[0].InvoiceAmountCNY)
	require.False(t, legacyResp.Data[1].InvoiceEligible)
	require.Nil(t, legacyResp.Data[1].Invoice)
	require.Nil(t, legacyResp.Data[1].InvoiceAmountCNY)
	for _, idx := range []int{5, 6} {
		require.False(t, legacyResp.Data[idx].InvoiceEligible)
		require.Nil(t, legacyResp.Data[idx].InvoiceAmountCNY)
	}
	require.False(t, legacyResp.Data[7].InvoiceEligible)
	require.NotNil(t, legacyResp.Data[7].Invoice)
	require.Equal(t, "INV-2", legacyResp.Data[7].Invoice.InvoiceNo)

	// 5. Cross-tenant host (main-site user 7 on subsite 42 host) omits all invoice fields.
	wSubCtx := httptest.NewRecorder()
	cSubCtx, _ := gin.CreateTestContext(wSubCtx)
	reqSubCtx := httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?page=1", nil)
	reqSubCtx = reqSubCtx.WithContext(service.WithSubsiteTenant(reqSubCtx.Context(), &service.SubsiteTenant{ID: 42, Status: service.SubsiteStatusActive}))
	cSubCtx.Request = reqSubCtx
	cSubCtx.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	h.GetHistory(cSubCtx)
	require.Equal(t, http.StatusOK, wSubCtx.Code)
	require.NotContains(t, wSubCtx.Body.String(), "invoice_eligible")
	require.NotContains(t, wSubCtx.Body.String(), "invoice_amount_cny")
	require.NotContains(t, wSubCtx.Body.String(), `"invoice":`)

	// 6. Matching subsite user (42) on subsite 42 host enriches ONLY their own subsite balance redeem codes (excluding subsite_bonus & main/other-subsite codes) with zero subsite_* leak.
	sub42 := int64(42)
	sub99 := int64(99)
	repo.items = []service.RedeemCode{
		{ID: 201, SubsiteID: &sub42, Code: "SUB42-PLAIN", CodePrefix: "SUB41111", Type: service.RedeemTypeBalance, Value: 60, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 202, SubsiteID: &sub42, Code: "BONUS-PLAIN", CodePrefix: "BONU2222", Type: service.RedeemTypeSubsiteBonus, Value: 30, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 203, SubsiteID: &sub99, Code: "OTHER-PLAIN", CodePrefix: "OTHR3333", Type: service.RedeemTypeBalance, Value: 40, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
		{ID: 204, SubsiteID: nil, Code: "MAIN0-PLAIN", CodePrefix: "MAIN4444", Type: service.RedeemTypeBalance, Value: 50, Status: service.StatusUsed, UsedBy: &usedBy, UsedAt: &now, CreatedAt: now},
	}
	invRepo.userSubsiteID = 42
	wSubUser := httptest.NewRecorder()
	cSubUser, _ := gin.CreateTestContext(wSubUser)
	reqSubUser := httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?page=1", nil)
	reqSubUser = reqSubUser.WithContext(service.WithSubsiteTenant(reqSubUser.Context(), &service.SubsiteTenant{ID: 42, Status: service.SubsiteStatusActive}))
	cSubUser.Request = reqSubUser
	cSubUser.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7, SubsiteID: &sub42})
	h.GetHistory(cSubUser)
	require.Equal(t, http.StatusOK, wSubUser.Code)
	require.NotContains(t, wSubUser.Body.String(), "subsite_id")
	require.NotContains(t, wSubUser.Body.String(), "subsite_bonus")
	var subPagResp struct {
		Data struct {
			Items []dto.RedeemCode `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wSubUser.Body.Bytes(), &subPagResp))
	require.Len(t, subPagResp.Data.Items, 4)
	require.True(t, subPagResp.Data.Items[0].InvoiceEligible)
	require.NotNil(t, subPagResp.Data.Items[0].InvoiceAmountCNY)
	require.Equal(t, 60.0, *subPagResp.Data.Items[0].InvoiceAmountCNY)
	for _, idx := range []int{1, 2, 3} {
		require.False(t, subPagResp.Data.Items[idx].InvoiceEligible)
		require.Nil(t, subPagResp.Data.Items[idx].InvoiceAmountCNY)
	}
	invRepo.userSubsiteID = 0
	repo.items = sampleItems

	// 7. Disabled invoice feature omits all invoice fields.
	settingRepo.vals[invoice.SettingKeyInvoiceEnabled] = "false"
	wOff := httptest.NewRecorder()
	cOff, _ := gin.CreateTestContext(wOff)
	cOff.Request = httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history", nil)
	cOff.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	h.GetHistory(cOff)
	require.Equal(t, http.StatusOK, wOff.Code)
	require.NotContains(t, wOff.Body.String(), "invoice_eligible")
	require.NotContains(t, wOff.Body.String(), "invoice_amount_cny")
	require.NotContains(t, wOff.Body.String(), `"invoice":`)
}
