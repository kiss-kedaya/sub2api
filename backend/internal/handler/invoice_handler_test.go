//go:build unit

package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/invoice"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	subinvoice "github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestWriteSafeInvoiceDownloadHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	writeSafeInvoiceDownload(c, `INV20261204";evil\r\n`, "pdf", "application/pdf", []byte("%PDF-1.7"))

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	varyJoined := strings.Join(w.Header().Values("Vary"), ", ")
	require.Contains(t, varyJoined, "Authorization")
	require.Contains(t, varyJoined, "Cookie")
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "default-src 'none'; sandbox", w.Header().Get("Content-Security-Policy"))
	require.Equal(t, `attachment; filename="INV20261204evilrn.pdf"`, w.Header().Get("Content-Disposition"))
	require.Equal(t, "application/pdf", w.Header().Get("Content-Type"))
	require.Equal(t, "%PDF-1.7", w.Body.String())

	// Active SVG/HTML MIME on original format must be downgraded to application/octet-stream.
	wSVG := httptest.NewRecorder()
	cSVG, _ := gin.CreateTestContext(wSVG)
	writeSafeInvoiceDownload(cSVG, "INV20261204", "original", "image/svg+xml", []byte("<svg/>"))
	require.Equal(t, "application/octet-stream", wSVG.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="INV20261204.bin"`, wSVG.Header().Get("Content-Disposition"))
}

func TestInvoiceWebhookRejectsInvalidAndAcceptsSignedTestEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encSecret, err := payment.EncryptProviderConfig("whsec_handler_test", encKey)
	require.NoError(t, err)

	settingRepo := &stubInvoiceSettingRepo{
		vals: map[string]string{
			subinvoice.SettingKeyInvoiceWebhookSecret: encSecret,
		},
	}
	invSvc := service.NewInvoiceService(nil, settingRepo, nil, nil, nil, encKey)
	wh := NewPaymentWebhookHandler(nil, nil)
	wh.SetInvoiceService(invSvc)

	r := gin.New()
	r.POST("/api/v1/payment/webhook/invoice", wh.InvoiceWebhook)

	rawBody := []byte(`{"id":"evt_test_1","sequence":1,"type":"webhook.test","created_at":1795500100,"data":{"message":"Webhook connection test"}}`)

	// Unsigned request -> 401
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/payment/webhook/invoice", bytes.NewReader(rawBody))
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusUnauthorized, wBad.Code)

	// Properly signed request -> 204 No Content
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte("whsec_handler_test"))
	_, _ = mac.Write([]byte(ts + "."))
	_, _ = mac.Write(rawBody)
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/payment/webhook/invoice", bytes.NewReader(rawBody))
	reqOK.Header.Set(invoice.HeaderWebhookID, "evt_test_1")
	reqOK.Header.Set(invoice.HeaderWebhookEvent, invoice.EventWebhookTest)
	reqOK.Header.Set(invoice.HeaderWebhookTimestamp, ts)
	reqOK.Header.Set(invoice.HeaderWebhookSignature, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	require.Equal(t, http.StatusNoContent, wOK.Code)
}

func TestPreviewInvoiceMarksSkipAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ph := NewPaymentHandler(nil, nil)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices/preview", bytes.NewBufferString(`{}`))
	ph.PreviewInvoice(c)

	require.True(t, middleware2.IsAuditSkipped(c))
}

type stubInvoiceSettingRepo struct {
	vals map[string]string
}

func (s *stubInvoiceSettingRepo) Get(_ context.Context, key string) (*service.Setting, error) {
	v, ok := s.vals[key]
	if !ok {
		return nil, service.ErrSettingNotFound
	}
	return &service.Setting{Key: key, Value: v}, nil
}

func (s *stubInvoiceSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	v, ok := s.vals[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}

func (s *stubInvoiceSettingRepo) Set(_ context.Context, key, value string) error {
	s.vals[key] = value
	return nil
}

func (s *stubInvoiceSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := s.vals[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (s *stubInvoiceSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		s.vals[k] = v
	}
	return nil
}

func (s *stubInvoiceSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	return s.vals, nil
}

func (s *stubInvoiceSettingRepo) Delete(_ context.Context, key string) error {
	delete(s.vals, key)
	return nil
}

type handlerInvoiceRepoStub struct {
	userSubsiteID   int64
	orders          map[int64]subinvoice.InvoiceEligibleOrder
	redeemCodes     map[int64]subinvoice.InvoiceEligibleRedeemCode
	byIdempKey      map[string]*subinvoice.InvoiceRequest
	byUserAndID     map[int64]*subinvoice.InvoiceRequest
	listItems       []subinvoice.InvoiceRequest
	lastCreateInput *subinvoice.CreateInvoiceRequestAtomicInput
}

func (r *handlerInvoiceRepoStub) WithConfigLock(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}
func (r *handlerInvoiceRepoStub) GetUserBalanceSnapshot(context.Context, int64) (decimal.Decimal, decimal.Decimal, int64, error) {
	return decimal.NewFromInt(200), decimal.Zero, r.userSubsiteID, nil
}
func (r *handlerInvoiceRepoStub) GetOrdersForInvoicePreview(_ context.Context, userID int64, orderIDs []int64) ([]subinvoice.InvoiceEligibleOrder, error) {
	var out []subinvoice.InvoiceEligibleOrder
	for _, id := range orderIDs {
		if o, ok := r.orders[id]; ok && o.UserID == userID {
			out = append(out, o)
		}
	}
	return out, nil
}
func (r *handlerInvoiceRepoStub) GetRedeemCodesForInvoicePreview(_ context.Context, userID int64, redeemCodeIDs []int64) ([]subinvoice.InvoiceEligibleRedeemCode, error) {
	var out []subinvoice.InvoiceEligibleRedeemCode
	for _, id := range redeemCodeIDs {
		if rc, ok := r.redeemCodes[id]; ok && rc.HasUsedBy && rc.UserID == userID {
			out = append(out, rc)
		}
	}
	return out, nil
}
func (r *handlerInvoiceRepoStub) GetByUserAndIdempotencyKey(_ context.Context, userID int64, key string) (*subinvoice.InvoiceRequest, error) {
	if r.byIdempKey != nil {
		if req, ok := r.byIdempKey[key]; ok && req.UserID == userID {
			cp := *req
			return &cp, nil
		}
	}
	return nil, nil
}
func (r *handlerInvoiceRepoStub) CreateInvoiceRequestAtomic(_ context.Context, input subinvoice.CreateInvoiceRequestAtomicInput) (*subinvoice.InvoiceRequest, float64, bool, error) {
	cpInput := input
	r.lastCreateInput = &cpInput
	baseAmt := 100.0
	feeAmt := 4.0
	invAmt := baseAmt
	if input.IncludeFee {
		invAmt = baseAmt + feeAmt
	}
	return &subinvoice.InvoiceRequest{
		ID:               88,
		InvoiceNo:        input.InvoiceNo,
		UserID:           input.UserID,
		Status:           subinvoice.InvoiceStatusPendingReview,
		OrderCount:       len(input.PaymentOrderIDs) + len(input.RedeemCodeIDs),
		BaseAmountCNY:    baseAmt,
		InvoiceAmountCNY: invAmt,
		IncludeFee:       input.IncludeFee,
		UserFeeRate:      4.0,
		FeeAmountCNY:     feeAmt,
		FeeBalanceAmount: feeAmt,
		BuyerName:        input.BuyerName,
	}, -feeAmt, false, nil
}
func (r *handlerInvoiceRepoStub) ClaimForApproveSubmit(context.Context, int64, int64, bool) (*subinvoice.InvoiceRequest, bool, error) {
	return nil, false, nil
}
func (r *handlerInvoiceRepoStub) RevertSubmittingToPendingReview(context.Context, int64, time.Time, string) (*subinvoice.InvoiceRequest, error) {
	return nil, nil
}
func (r *handlerInvoiceRepoStub) MarkSubmittingUnknown(context.Context, int64, *time.Time, string) (*subinvoice.InvoiceRequest, error) {
	return nil, nil
}
func (r *handlerInvoiceRepoStub) RejectPendingRequestAtomic(context.Context, int64, int64, string) (*subinvoice.InvoiceRequest, float64, error) {
	return nil, 0, nil
}
func (r *handlerInvoiceRepoStub) ApplyUpstreamStateAtomic(context.Context, subinvoice.ApplyUpstreamStateInput) (*subinvoice.InvoiceRequest, float64, bool, error) {
	return nil, 0, false, nil
}
func (r *handlerInvoiceRepoStub) GetByID(context.Context, int64) (*subinvoice.InvoiceRequest, error) {
	return nil, nil
}
func (r *handlerInvoiceRepoStub) GetByUserAndID(_ context.Context, userID, id int64) (*subinvoice.InvoiceRequest, error) {
	if r.byUserAndID != nil {
		if req, ok := r.byUserAndID[id]; ok && req.UserID == userID {
			cp := *req
			return &cp, nil
		}
	}
	return nil, nil
}
func (r *handlerInvoiceRepoStub) List(context.Context, subinvoice.InvoiceListParams) (*subinvoice.InvoiceListResult, error) {
	items := make([]subinvoice.InvoiceRequest, len(r.listItems))
	copy(items, r.listItems)
	return &subinvoice.InvoiceListResult{Items: items, Total: int64(len(items))}, nil
}
func (r *handlerInvoiceRepoStub) GetActiveOrderInvoiceMap(context.Context, int64, []int64) (map[int64]subinvoice.OrderInvoiceSummary, error) {
	return nil, nil
}
func (r *handlerInvoiceRepoStub) GetActiveRedeemInvoiceMap(context.Context, int64, []int64) (map[int64]subinvoice.OrderInvoiceSummary, error) {
	return nil, nil
}
func (r *handlerInvoiceRepoStub) HasActiveInvoiceForOrder(context.Context, int64) (bool, error) {
	return false, nil
}
func (r *handlerInvoiceRepoStub) CountActiveUpstreamInvoices(context.Context) (int64, error) {
	return 0, nil
}
func (r *handlerInvoiceRepoStub) CountUncertainUpstreamInvoices(context.Context) (int64, error) {
	return 0, nil
}

func TestPaymentHandlerInvoicePreviewAndSubmitWithRedeemCodes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encAPIKey, err := payment.EncryptProviderConfig("test-upstream-key", encKey)
	require.NoError(t, err)

	settingRepo := &stubInvoiceSettingRepo{
		vals: map[string]string{
			subinvoice.SettingKeyInvoiceEnabled:    "true",
			subinvoice.SettingKeyInvoiceAPIBaseURL: "https://invoice.example.com",
			subinvoice.SettingKeyInvoiceAPIKey:     encAPIKey,
		},
	}
	repo := &handlerInvoiceRepoStub{
		orders:      map[int64]subinvoice.InvoiceEligibleOrder{},
		redeemCodes: map[int64]subinvoice.InvoiceEligibleRedeemCode{},
		byIdempKey: map[string]*subinvoice.InvoiceRequest{
			"idem-redeem-handler-1": {
				ID:               88,
				InvoiceNo:        "INV-HANDLER-88",
				UserID:           7,
				IdempotencyKey:   "idem-redeem-handler-1",
				Status:           subinvoice.InvoiceStatusPendingReview,
				OrderCount:       1,
				InvoiceAmountCNY: 100,
				BuyerName:        "测试企业",
				Category:         "normal",
				Seller:           "default",
				TaxRate:          "EXEMPT",
				ItemName:         subinvoice.DefaultInvoiceItem,
				RedeemItems: []subinvoice.InvoiceRequestRedeemItem{
					{
						ID:                 1,
						InvoiceRequestID:   88,
						RedeemCodeID:       101,
						UserID:             7,
						CodeDisplay:        "REDE****",
						RedeemType:         service.RedeemTypeBalance,
						ItemPayAmountCNY:   100,
						ItemCreditedAmount: 100,
						Active:             true,
					},
				},
			},
		},
	}
	invSvc := service.NewInvoiceService(repo, settingRepo, nil, nil, nil, encKey)
	ph := NewPaymentHandler(nil, nil)
	ph.SetInvoiceService(invSvc)

	// 1. Preview rejects empty selection (both payment_order_ids and redeem_code_ids empty).
	wEmpty := httptest.NewRecorder()
	cEmpty, _ := gin.CreateTestContext(wEmpty)
	cEmpty.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices/preview", bytes.NewBufferString(`{"payment_order_ids":[],"redeem_code_ids":[],"category":"normal","seller":"default","tax_rate":"EXEMPT"}`))
	cEmpty.Request.Header.Set("Content-Type", "application/json")
	cEmpty.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.PreviewInvoice(cEmpty)
	require.Equal(t, http.StatusBadRequest, wEmpty.Code, wEmpty.Body.String())
	require.Contains(t, wEmpty.Body.String(), "INVALID_ORDER_SELECTION")

	// 2. Preview rejects non-positive redeem_code_ids.
	wBadID := httptest.NewRecorder()
	cBadID, _ := gin.CreateTestContext(wBadID)
	cBadID.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices/preview", bytes.NewBufferString(`{"redeem_code_ids":[0],"category":"normal","seller":"default","tax_rate":"EXEMPT"}`))
	cBadID.Request.Header.Set("Content-Type", "application/json")
	cBadID.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.PreviewInvoice(cBadID)
	require.Equal(t, http.StatusBadRequest, wBadID.Code, wBadID.Body.String())
	require.Contains(t, wBadID.Body.String(), "INVALID_ORDER_SELECTION")

	// 3. Submit binds redeem_code_ids and returns redeem_items on idempotent replay.
	wReplay := httptest.NewRecorder()
	cReplay, _ := gin.CreateTestContext(wReplay)
	cReplay.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices", bytes.NewBufferString(`{"redeem_code_ids":[101],"idempotency_key":"idem-redeem-handler-1","buyer_name":"测试企业","category":"normal","seller":"default","tax_rate":"EXEMPT"}`))
	cReplay.Request.Header.Set("Content-Type", "application/json")
	cReplay.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.SubmitInvoice(cReplay)
	require.Equal(t, http.StatusOK, wReplay.Code, wReplay.Body.String())
	var subResp struct {
		Data struct {
			Invoice          subinvoice.InvoiceRequest `json:"invoice"`
			IdempotentReplay bool                      `json:"idempotent_replay"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wReplay.Body.Bytes(), &subResp))
	require.True(t, subResp.Data.IdempotentReplay)
	require.Len(t, subResp.Data.Invoice.RedeemItems, 1)
	require.Equal(t, int64(101), subResp.Data.Invoice.RedeemItems[0].RedeemCodeID)

	// 4. Submit with different redeem_code_ids on same idempotency key returns 409 INVOICE_IDEMPOTENCY_CONFLICT.
	wConflict := httptest.NewRecorder()
	cConflict, _ := gin.CreateTestContext(wConflict)
	cConflict.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices", bytes.NewBufferString(`{"redeem_code_ids":[102],"idempotency_key":"idem-redeem-handler-1","buyer_name":"测试企业","category":"normal","seller":"default","tax_rate":"EXEMPT"}`))
	cConflict.Request.Header.Set("Content-Type", "application/json")
	cConflict.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.SubmitInvoice(cConflict)
	require.Equal(t, http.StatusConflict, wConflict.Code, wConflict.Body.String())
	require.Contains(t, wConflict.Body.String(), "INVOICE_IDEMPOTENCY_CONFLICT")

	// 5. Subsite user on matching subsite host can submit/replay and receives zero-trace JSON (no subsite_* keys).
	repo.userSubsiteID = 42
	repo.byIdempKey["idem-sub-42"] = &subinvoice.InvoiceRequest{
		ID:               99,
		InvoiceNo:        "INV-SUB-99",
		UserID:           42,
		SubsiteID:        42,
		SubsiteName:      "星辰云",
		SubsiteDomain:    "star.example.com",
		IdempotencyKey:   "idem-sub-42",
		Status:           subinvoice.InvoiceStatusPendingReview,
		OrderCount:       1,
		InvoiceAmountCNY: 100,
		BuyerName:        "分站企业",
		Category:         "normal",
		Seller:           "default",
		TaxRate:          "EXEMPT",
		ItemName:         subinvoice.DefaultInvoiceItem,
		RedeemItems: []subinvoice.InvoiceRequestRedeemItem{
			{ID: 2, InvoiceRequestID: 99, RedeemCodeID: 201, UserID: 42, CodeDisplay: "SUB4****", RedeemType: service.RedeemTypeBalance, ItemPayAmountCNY: 100, ItemCreditedAmount: 100, Active: true},
		},
	}
	wSubOK := httptest.NewRecorder()
	cSubOK, _ := gin.CreateTestContext(wSubOK)
	reqSubOK := httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices", bytes.NewBufferString(`{"redeem_code_ids":[201],"idempotency_key":"idem-sub-42","buyer_name":"分站企业","category":"normal","seller":"default","tax_rate":"EXEMPT"}`))
	reqSubOK.Header.Set("Content-Type", "application/json")
	reqSubOK = reqSubOK.WithContext(service.WithSubsiteTenant(reqSubOK.Context(), &service.SubsiteTenant{ID: 42, Status: service.SubsiteStatusActive}))
	cSubOK.Request = reqSubOK
	cSubOK.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
	ph.SubmitInvoice(cSubOK)
	require.Equal(t, http.StatusOK, wSubOK.Code, wSubOK.Body.String())
	require.NotContains(t, wSubOK.Body.String(), "subsite_id")
	require.NotContains(t, wSubOK.Body.String(), "subsite_name")
	require.NotContains(t, wSubOK.Body.String(), "subsite_domain")

	// 6. Cross-tenant subsite user (42) on another subsite host (99) is rejected with 403 INVOICE_DISABLED.
	wSubCross := httptest.NewRecorder()
	cSubCross, _ := gin.CreateTestContext(wSubCross)
	reqSubCross := httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices", bytes.NewBufferString(`{"redeem_code_ids":[201],"idempotency_key":"idem-sub-42","buyer_name":"分站企业","category":"normal","seller":"default","tax_rate":"EXEMPT"}`))
	reqSubCross.Header.Set("Content-Type", "application/json")
	reqSubCross = reqSubCross.WithContext(service.WithSubsiteTenant(reqSubCross.Context(), &service.SubsiteTenant{ID: 99, Status: service.SubsiteStatusActive}))
	cSubCross.Request = reqSubCross
	cSubCross.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
	ph.SubmitInvoice(cSubCross)
	require.Equal(t, http.StatusForbidden, wSubCross.Code, wSubCross.Body.String())
	require.Contains(t, wSubCross.Body.String(), "INVOICE_DISABLED")
}

// M6 回归：终端用户侧开票接口（/options、/preview、Submit、List、Get、Sync）必须通过
// 独立投影 DTO 严格剥离上游底价、平台加价率、覆写标记、上游实扣、审核人 ID、内部错误与
// 原始上游快照；同时管理端 subinvoice.InvoiceRequest 保持原样不变。
func TestUserInvoiceEndpointsStripInternalFeeAndUpstreamFields(t *testing.T) {
	gin.SetMode(gin.TestMode)

	forbiddenUserKeys := []string{
		"upstream_rates",
		"surcharge_percent",
		"upstream_fee_rate",
		"surcharge_fee_rate",
		"upstream_charge_cny",
		"reviewed_by",
		"last_error",
		"upstream_snapshot",
		"last_webhook_sequence",
		"upstream_invoice_id",
		"upstream_status",
		"upstream_refunded",
		"subsite_id",
		"subsite_name",
		"subsite_domain",
	}
	assertNoForbiddenKeys := func(t *testing.T, label, payload string) {
		t.Helper()
		for _, k := range forbiddenUserKeys {
			require.NotContains(t, payload, `"`+k+`"`, "%s must not expose internal key %q: %s", label, k, payload)
		}
	}

	// 1. Options DTO projection strips upstream_rates & surcharge_percent while keeping user_rates.
	optsJSON, err := json.Marshal(toUserInvoiceOptionsDTO(&subinvoice.UserInvoiceOptionsResponse{
		Enabled:          true,
		UpstreamRates:    map[string]float64{"EXEMPT": 3.0},
		UserRates:        map[string]float64{"EXEMPT": 4.0},
		TaxRates:         map[string][]string{"default_normal": {"EXEMPT"}},
		SurchargePercent: 1.0,
		CNYToBalanceRate: 1.0,
		DefaultItem:      "技术服务费",
		MinAmountCNY:     1.0,
		ProcessingDays:   "1-3",
		AvailableBalance: 100.0,
		UserBalance:      100.0,
		UnsettledBalance: 0,
	}))
	require.NoError(t, err)
	assertNoForbiddenKeys(t, "options", string(optsJSON))
	require.Contains(t, string(optsJSON), `"user_rates":{"EXEMPT":4}`)
	require.Contains(t, string(optsJSON), `"tax_rates":{"default_normal":["EXEMPT"]}`)

	// 2. Preview DTO projection strips upstream_fee_rate and surcharge_fee_rate while retaining used_override_rate.
	previewJSON, err := json.Marshal(toUserInvoicePreviewDTO(&subinvoice.InvoicePreviewResponse{
		OrderCount:          2,
		InvoiceAmountCNY:    100,
		CreditedAmountTotal: 100,
		UpstreamFeeRate:     3.0,
		SurchargeFeeRate:    1.0,
		UserFeeRate:         4.0,
		CNYToBalanceRate:    1.0,
		UsedOverrideRate:    true,
		FeeAmountCNY:        4.0,
		FeeBalanceAmount:    4.0,
		UserBalance:         200,
		UnsettledBalance:    0,
		AvailableBalance:    200,
		RemainingBalance:    196,
		SufficientBalance:   true,
	}))
	require.NoError(t, err)
	assertNoForbiddenKeys(t, "preview", string(previewJSON))
	require.Contains(t, string(previewJSON), `"user_fee_rate":4`)
	require.Contains(t, string(previewJSON), `"used_override_rate":true`)
	require.Contains(t, string(previewJSON), `"fee_amount_cny":4`)
	require.Contains(t, string(previewJSON), `"fee_balance_amount":4`)

	// 3. HTTP Submit / List / Get endpoints never leak internal fields on InvoiceRequest.
	adminReviewerID := int64(999)
	now := time.Now().UTC()
	fullInvoice := subinvoice.InvoiceRequest{
		ID:                  55,
		InvoiceNo:           "INV-OPACITY-55",
		UserID:              7,
		UserEmail:           "user7@example.com",
		SubsiteID:           42,
		SubsiteName:         "SecretSubsite",
		SubsiteDomain:       "secret.example.com",
		IdempotencyKey:      "idem-opacity-55",
		Status:              subinvoice.InvoiceStatusCompleted,
		UpstreamInvoiceID:   "up_inv_secret_55",
		UpstreamStatus:      "ISSUED",
		RedFlushStatus:      subinvoice.InvoiceRedFlushNone,
		Downloadable:        true,
		UpstreamRefunded:    true,
		OrderCount:          1,
		InvoiceAmountCNY:    100,
		CreditedAmountTotal: 100,
		UpstreamFeeRate:     3.0,
		SurchargeFeeRate:    1.0,
		UserFeeRate:         4.0,
		CNYToBalanceRate:    1.0,
		FeeAmountCNY:        4.0,
		FeeBalanceAmount:    4.0,
		UpstreamChargeCNY:   3.0,
		FeeDeducted:         true,
		BuyerName:           "测试企业",
		Category:            "normal",
		Seller:              "default",
		TaxRate:             "EXEMPT",
		ItemName:            subinvoice.DefaultInvoiceItem,
		ReviewedBy:          &adminReviewerID,
		ReviewedAt:          &now,
		LastError:           "internal upstream dial timeout 10.254.0.1",
		LastWebhookSequence: 12,
		UpstreamSnapshot:    json.RawMessage(`{"provider_cost":3.0,"internal_note":"do-not-leak"}`),
		RedeemItems: []subinvoice.InvoiceRequestRedeemItem{
			{ID: 1, InvoiceRequestID: 55, RedeemCodeID: 101, UserID: 7, CodeDisplay: "REDE****", RedeemType: service.RedeemTypeBalance, ItemPayAmountCNY: 100, ItemCreditedAmount: 100, Active: true},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}

	// Admin model still preserves every internal field untouched.
	adminJSON, err := json.Marshal(fullInvoice)
	require.NoError(t, err)
	for _, adminKey := range []string{"upstream_fee_rate", "surcharge_fee_rate", "upstream_charge_cny", "reviewed_by", "last_error", "upstream_snapshot"} {
		require.Contains(t, string(adminJSON), `"`+adminKey+`"`, "admin InvoiceRequest must keep %q", adminKey)
	}

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encAPIKey, err := payment.EncryptProviderConfig("test-upstream-key", encKey)
	require.NoError(t, err)
	settingRepo := &stubInvoiceSettingRepo{
		vals: map[string]string{
			subinvoice.SettingKeyInvoiceEnabled:    "true",
			subinvoice.SettingKeyInvoiceAPIBaseURL: "https://invoice.example.com",
			subinvoice.SettingKeyInvoiceAPIKey:     encAPIKey,
		},
	}
	repo := &handlerInvoiceRepoStub{
		byIdempKey:  map[string]*subinvoice.InvoiceRequest{"idem-opacity-55": &fullInvoice},
		byUserAndID: map[int64]*subinvoice.InvoiceRequest{55: &fullInvoice},
		listItems:   []subinvoice.InvoiceRequest{fullInvoice},
	}
	invSvc := service.NewInvoiceService(repo, settingRepo, nil, nil, nil, encKey)
	ph := NewPaymentHandler(nil, nil)
	ph.SetInvoiceService(invSvc)

	// Submit (idempotent replay path)
	wSubmit := httptest.NewRecorder()
	cSubmit, _ := gin.CreateTestContext(wSubmit)
	cSubmit.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices", bytes.NewBufferString(`{"redeem_code_ids":[101],"idempotency_key":"idem-opacity-55","buyer_name":"测试企业","category":"normal","seller":"default","tax_rate":"EXEMPT"}`))
	cSubmit.Request.Header.Set("Content-Type", "application/json")
	cSubmit.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.SubmitInvoice(cSubmit)
	require.Equal(t, http.StatusOK, wSubmit.Code, wSubmit.Body.String())
	assertNoForbiddenKeys(t, "SubmitInvoice", wSubmit.Body.String())
	require.Contains(t, wSubmit.Body.String(), `"user_fee_rate":4`)
	require.Contains(t, wSubmit.Body.String(), `"downloadable":true`)

	// ListMyInvoices
	wList := httptest.NewRecorder()
	cList, _ := gin.CreateTestContext(wList)
	cList.Request = httptest.NewRequest(http.MethodGet, "/api/v1/payment/invoices?page=1&page_size=20", nil)
	cList.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.ListMyInvoices(cList)
	require.Equal(t, http.StatusOK, wList.Code, wList.Body.String())
	assertNoForbiddenKeys(t, "ListMyInvoices", wList.Body.String())
	require.Contains(t, wList.Body.String(), `"invoice_no":"INV-OPACITY-55"`)

	// GetMyInvoice
	wGet := httptest.NewRecorder()
	cGet, _ := gin.CreateTestContext(wGet)
	cGet.Request = httptest.NewRequest(http.MethodGet, "/api/v1/payment/invoices/55", nil)
	cGet.Params = gin.Params{{Key: "id", Value: "55"}}
	cGet.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.GetMyInvoice(cGet)
	require.Equal(t, http.StatusOK, wGet.Code, wGet.Body.String())
	assertNoForbiddenKeys(t, "GetMyInvoice", wGet.Body.String())
	require.Contains(t, wGet.Body.String(), `"buyer_name":"测试企业"`)

	// Empty list serializes as [] instead of null
	repo.listItems = nil
	wEmptyList := httptest.NewRecorder()
	cEmptyList, _ := gin.CreateTestContext(wEmptyList)
	cEmptyList.Request = httptest.NewRequest(http.MethodGet, "/api/v1/payment/invoices", nil)
	cEmptyList.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.ListMyInvoices(cEmptyList)
	require.Equal(t, http.StatusOK, wEmptyList.Code, wEmptyList.Body.String())
	require.Contains(t, wEmptyList.Body.String(), `"items":[]`)
}

func TestInvoiceIncludeFeeHandlerOpacityAndPayload(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. Preview DTO projection exposes base_amount_cny, invoice_amount_cny (B+F), and include_fee
	// while strictly omitting upstream_fee_rate and surcharge_fee_rate.
	previewJSON, err := json.Marshal(toUserInvoicePreviewDTO(&subinvoice.InvoicePreviewResponse{
		OrderCount:          1,
		BaseAmountCNY:       6000,
		InvoiceAmountCNY:    6240,
		CreditedAmountTotal: 839.16,
		IncludeFee:          true,
		UpstreamFeeRate:     3.0,
		SurchargeFeeRate:    1.0,
		UserFeeRate:         4.0,
		CNYToBalanceRate:    0.13986,
		UsedOverrideRate:    false,
		FeeAmountCNY:        240.0,
		FeeBalanceAmount:    33.5664,
		UserBalance:         200,
		UnsettledBalance:    0,
		AvailableBalance:    200,
		RemainingBalance:    166.4336,
		SufficientBalance:   true,
	}))
	require.NoError(t, err)
	for _, forbidden := range []string{"upstream_fee_rate", "surcharge_fee_rate", "upstream_charge_cny"} {
		require.NotContains(t, string(previewJSON), forbidden)
	}
	require.Contains(t, string(previewJSON), `"base_amount_cny":6000`)
	require.Contains(t, string(previewJSON), `"invoice_amount_cny":6240`)
	require.Contains(t, string(previewJSON), `"include_fee":true`)
	require.Contains(t, string(previewJSON), `"fee_amount_cny":240`)
	require.Contains(t, string(previewJSON), `"user_fee_rate":4`)

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encAPIKey, err := payment.EncryptProviderConfig("test-upstream-key", encKey)
	require.NoError(t, err)
	settingRepo := &stubInvoiceSettingRepo{
		vals: map[string]string{
			subinvoice.SettingKeyInvoiceEnabled:             "true",
			subinvoice.SettingKeyInvoiceAPIBaseURL:          "https://invoice.example.com",
			subinvoice.SettingKeyInvoiceAPIKey:              encAPIKey,
			subinvoice.SettingKeyInvoiceFeeSurchargePercent: "1",
		},
	}
	repo := &handlerInvoiceRepoStub{
		byIdempKey: map[string]*subinvoice.InvoiceRequest{
			"idem-inc-fee-1": {
				ID:                91,
				InvoiceNo:         "INV-INC-91",
				UserID:            7,
				IdempotencyKey:    "idem-inc-fee-1",
				Status:            subinvoice.InvoiceStatusPendingReview,
				OrderCount:        1,
				InvoiceAmountCNY:  104,
				UpstreamFeeRate:   3,
				SurchargeFeeRate:  1,
				UserFeeRate:       4,
				FeeAmountCNY:      4,
				FeeBalanceAmount:  4,
				UpstreamChargeCNY: 3.12,
				BuyerName:         "含税企业",
				Category:          "normal",
				Seller:            "default",
				TaxRate:           "EXEMPT",
				ItemName:          subinvoice.DefaultInvoiceItem,
				Orders: []subinvoice.InvoiceRequestOrder{
					{ID: 1, InvoiceRequestID: 91, PaymentOrderID: 10, UserID: 7, OrderPayAmountCNY: 100, OrderCreditedAmount: 100, Active: true},
				},
			},
		},
	}

	invSvc := service.NewInvoiceService(repo, settingRepo, nil, nil, nil, encKey)
	ph := NewPaymentHandler(nil, nil)
	ph.SetInvoiceService(invSvc)

	// 2. Preview endpoint binds include_fee boolean and rejects invalid non-boolean values.
	wBadPrev := httptest.NewRecorder()
	cBadPrev, _ := gin.CreateTestContext(wBadPrev)
	cBadPrev.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices/preview", bytes.NewBufferString(`{"payment_order_ids":[10],"category":"normal","seller":"default","tax_rate":"EXEMPT","include_fee":"yes"}`))
	cBadPrev.Request.Header.Set("Content-Type", "application/json")
	cBadPrev.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.PreviewInvoice(cBadPrev)
	require.Equal(t, http.StatusBadRequest, wBadPrev.Code, wBadPrev.Body.String())

	// 3. Submit idempotent replay with matching include_fee=true returns derived base_amount_cny & include_fee=true
	// without leaking upstream_charge_cny, upstream_fee_rate, or surcharge_fee_rate.
	wReplay := httptest.NewRecorder()
	cReplay, _ := gin.CreateTestContext(wReplay)
	cReplay.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices", bytes.NewBufferString(`{"payment_order_ids":[10],"idempotency_key":"idem-inc-fee-1","buyer_name":"含税企业","category":"normal","seller":"default","tax_rate":"EXEMPT","include_fee":true}`))
	cReplay.Request.Header.Set("Content-Type", "application/json")
	cReplay.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.SubmitInvoice(cReplay)
	require.Equal(t, http.StatusOK, wReplay.Code, wReplay.Body.String())
	require.Contains(t, wReplay.Body.String(), `"idempotent_replay":true`)
	require.Contains(t, wReplay.Body.String(), `"base_amount_cny":100`)
	require.Contains(t, wReplay.Body.String(), `"invoice_amount_cny":104`)
	require.Contains(t, wReplay.Body.String(), `"include_fee":true`)
	for _, forbidden := range []string{"upstream_fee_rate", "surcharge_fee_rate", "upstream_charge_cny"} {
		require.NotContains(t, wReplay.Body.String(), forbidden)
	}

	// 4. Toggling include_fee=false on same idempotency key returns 409 INVOICE_IDEMPOTENCY_CONFLICT.
	wConflict := httptest.NewRecorder()
	cConflict, _ := gin.CreateTestContext(wConflict)
	cConflict.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices", bytes.NewBufferString(`{"payment_order_ids":[10],"idempotency_key":"idem-inc-fee-1","buyer_name":"含税企业","category":"normal","seller":"default","tax_rate":"EXEMPT","include_fee":false}`))
	cConflict.Request.Header.Set("Content-Type", "application/json")
	cConflict.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	ph.SubmitInvoice(cConflict)
	require.Equal(t, http.StatusConflict, wConflict.Code, wConflict.Body.String())
	require.Contains(t, wConflict.Body.String(), "INVOICE_IDEMPOTENCY_CONFLICT")
}
