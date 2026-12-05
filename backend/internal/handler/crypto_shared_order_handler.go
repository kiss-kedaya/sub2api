package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

type cryptoUserSharedOrderService interface {
	CreateSharedOrder(ctx context.Context, userID int64, req cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error)
	GetActiveSharedOrders(ctx context.Context, userID int64) (*cryptopay.UserActiveSharedOrdersResult, error)
	ListUserSharedOrders(ctx context.Context, userID int64, status string, limit, offset int) (*cryptopay.UserSharedOrderListResult, error)
	GetUserSharedOrder(ctx context.Context, userID, orderID int64) (*cryptopay.SharedOrderDTO, error)
	CancelUserSharedOrder(ctx context.Context, userID, orderID int64) (*cryptopay.SharedOrderDTO, error)
}

type cryptoAdminSharedOrderService interface {
	AdminListSharedOrders(ctx context.Context, filter cryptopay.AdminSharedOrderFilter) (*cryptopay.AdminSharedOrderListResult, error)
	AdminConfirmSharedOrder(ctx context.Context, adminID, orderID int64, req cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error)
	AdminCancelSharedOrder(ctx context.Context, adminID, orderID int64, note string) (*cryptopay.SharedOrderDTO, error)
}

type cryptoSharedAddressCollisionChecker interface {
	CheckSharedAddressCollisions(ctx context.Context, sa *cryptopay.CryptoSharedAddressConfig) error
}

const (
	sharedOrderBodyLimit = 8 << 10
	sharedOrderNoteRunes = 200
)

func (h *CryptoDepositHandler) sharedOrderService() cryptoUserSharedOrderService {
	if h == nil {
		return nil
	}
	if h.sharedOrders != nil {
		return h.sharedOrders
	}
	if h.service != nil {
		return h.service
	}
	return nil
}

func (h *CryptoHandler) adminSharedOrderService() cryptoAdminSharedOrderService {
	if h == nil {
		return nil
	}
	if h.sharedOrders != nil {
		return h.sharedOrders
	}
	if h.service != nil {
		return h.service
	}
	return nil
}

func (h *CryptoHandler) checkSharedAddressCollisions(ctx context.Context, sa *cryptopay.CryptoSharedAddressConfig) error {
	if h == nil || sa == nil {
		return nil
	}
	if h.sharedAddressChecker != nil {
		return h.sharedAddressChecker.CheckSharedAddressCollisions(ctx, sa)
	}
	if h.service != nil {
		return h.service.CheckSharedAddressCollisions(ctx, sa)
	}
	return nil
}

// parseJSONAmountString strictly extracts a decimal amount string from a JSON string or number.
func parseJSONAmountString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", false
		}
		s = strings.TrimSpace(s)
		return s, s != ""
	}
	// JSON number: accept only digits and optional single decimal point (no booleans, arrays, objects, exponents).
	s := string(trimmed)
	if s[0] < '0' || s[0] > '9' {
		return "", false
	}
	dots := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '.' {
			dots++
			if dots > 1 || i == len(s)-1 {
				return "", false
			}
			continue
		}
		if ch < '0' || ch > '9' {
			return "", false
		}
	}
	return s, true
}

// CreateSharedOrder allocates a unique payable amount for an embedded shared-address order.
// POST /api/v1/crypto/shared-orders
func (h *CryptoDepositHandler) CreateSharedOrder(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	svc := h.sharedOrderService()
	if svc == nil {
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "crypto shared-address service unavailable", "CRYPTO_DISABLED", nil)
		return
	}
	var payload struct {
		Chain  string          `json:"chain"`
		Token  string          `json:"token"`
		Amount json.RawMessage `json:"amount"`
	}
	if !decodeCryptoRequest(c, &payload, sharedOrderBodyLimit, "Invalid shared order request") {
		return
	}
	amountStr, ok := parseJSONAmountString(payload.Amount)
	if !ok {
		response.ErrorWithDetails(c, http.StatusBadRequest, "amount must be a valid positive number with at most 2 decimal places", "INVALID_SHARED_ORDER", nil)
		return
	}
	order, err := svc.CreateSharedOrder(c.Request.Context(), subject.UserID, cryptopay.CreateSharedOrderRequest{
		Chain:  payload.Chain,
		Token:  payload.Token,
		Amount: amountStr,
	})
	if err != nil {
		writeUserSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": order})
}

// GetActiveSharedOrders returns the user's current pending/confirming shared orders.
// GET /api/v1/crypto/shared-orders/active
func (h *CryptoDepositHandler) GetActiveSharedOrders(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	svc := h.sharedOrderService()
	if svc == nil {
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "crypto shared-address service unavailable", "CRYPTO_DISABLED", nil)
		return
	}
	res, err := svc.GetActiveSharedOrders(c.Request.Context(), subject.UserID)
	if err != nil {
		writeUserSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// ListUserSharedOrders lists the caller's recent shared orders.
// GET /api/v1/crypto/shared-orders?limit=20&offset=0&status=
func (h *CryptoDepositHandler) ListUserSharedOrders(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	svc := h.sharedOrderService()
	if svc == nil {
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "crypto shared-address service unavailable", "CRYPTO_DISABLED", nil)
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	status := strings.TrimSpace(c.Query("status"))
	res, err := svc.ListUserSharedOrders(c.Request.Context(), subject.UserID, status, limit, offset)
	if err != nil {
		writeUserSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// GetUserSharedOrder loads one order owned by the authenticated user.
// GET /api/v1/crypto/shared-orders/:id
func (h *CryptoDepositHandler) GetUserSharedOrder(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid order id")
		return
	}
	svc := h.sharedOrderService()
	if svc == nil {
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "crypto shared-address service unavailable", "CRYPTO_DISABLED", nil)
		return
	}
	order, err := svc.GetUserSharedOrder(c.Request.Context(), subject.UserID, id)
	if err != nil {
		writeUserSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": order})
}

// CancelUserSharedOrder cancels the user's own pending order (409 if confirming/paid).
// POST /api/v1/crypto/shared-orders/:id/cancel
func (h *CryptoDepositHandler) CancelUserSharedOrder(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid order id")
		return
	}
	svc := h.sharedOrderService()
	if svc == nil {
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "crypto shared-address service unavailable", "CRYPTO_DISABLED", nil)
		return
	}
	order, err := svc.CancelUserSharedOrder(c.Request.Context(), subject.UserID, id)
	if err != nil {
		writeUserSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": order})
}

func writeUserSharedOrderError(c *gin.Context, err error) {
	var cooldownErr *cryptopay.SharedOrderCooldownError
	switch {
	case errors.As(err, &cooldownErr):
		c.Header("Retry-After", strconv.Itoa(cooldownErr.RetryAfterSeconds))
		response.ErrorWithDetails(c, http.StatusTooManyRequests,
			"操作过于频繁，请稍后再创建新订单",
			"SHARED_ORDER_COOLDOWN",
			map[string]string{"retry_after_seconds": strconv.Itoa(cooldownErr.RetryAfterSeconds)})
	case errors.Is(err, cryptopay.ErrSharedAddressDisabled):
		response.ErrorWithDetails(c, http.StatusForbidden, "共享地址充值通道未开启", "CRYPTO_SHARED_DISABLED", nil)
	case errors.Is(err, mode.ErrReadOnly):
		response.ErrorWithDetails(c, http.StatusForbidden, "当前实例处于只读模式", "CRYPTO_TEST_MODE_READ_ONLY", nil)
	case errors.Is(err, cryptopay.ErrSharedOrderInvalid):
		response.ErrorWithDetails(c, http.StatusBadRequest, err.Error(), "INVALID_SHARED_ORDER", nil)
	case errors.Is(err, cryptopay.ErrSharedOrderNotFound):
		response.ErrorWithDetails(c, http.StatusNotFound, "订单不存在", "SHARED_ORDER_NOT_FOUND", nil)
	case errors.Is(err, cryptopay.ErrSharedOrderActiveLimit):
		response.ErrorWithDetails(c, http.StatusConflict, "您已有进行中的充值订单，请先完成支付或取消原订单", "SHARED_ORDER_ACTIVE_LIMIT", nil)
	case errors.Is(err, cryptopay.ErrSharedOrderSlotsExhausted):
		response.ErrorWithDetails(c, http.StatusConflict, "当前金额档位拥挤，请调整充值金额后重试", "SHARED_ORDER_SLOTS_EXHAUSTED", nil)
	case errors.Is(err, cryptopay.ErrSharedOrderCannotCancel):
		response.ErrorWithDetails(c, http.StatusConflict, "当前订单状态不可取消（若已检测到链上转账将自动等待确认）", "SHARED_ORDER_CANNOT_CANCEL", nil)
	case errors.Is(err, cryptopay.ErrSharedRateUnavailable):
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "实时汇率暂不可用，请稍后重试", "CRYPTO_RATE_UNAVAILABLE", nil)
	default:
		response.ErrorFrom(c, err)
	}
}

// AdminListSharedOrders lists shared orders with filters, pagination and KPI summary.
// GET /api/v1/admin/crypto/shared-orders
func (h *CryptoHandler) AdminListSharedOrders(c *gin.Context) {
	cryptoNoStore(c)
	svc := h.adminSharedOrderService()
	if svc == nil {
		response.Error(c, http.StatusServiceUnavailable, "crypto channel unavailable")
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	res, err := svc.AdminListSharedOrders(c.Request.Context(), cryptopay.AdminSharedOrderFilter{
		Status:   strings.TrimSpace(c.Query("status")),
		Chain:    strings.TrimSpace(c.Query("chain")),
		Search:   strings.TrimSpace(c.Query("search")),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		if errors.Is(err, cryptopay.ErrSharedOrderInvalid) {
			response.BadRequest(c, err.Error())
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// AdminConfirmSharedOrder verifies an on-chain finalized tx via live RPC and settles the order.
// POST /api/v1/admin/crypto/shared-orders/:id/confirm
func (h *CryptoHandler) AdminConfirmSharedOrder(c *gin.Context) {
	cryptoVaultHeaders(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid order id")
		return
	}
	var req struct {
		TxHash   string `json:"tx_hash"`
		LogIndex *int   `json:"log_index"`
		Note     string `json:"note"`
	}
	if !decodeCryptoRequest(c, &req, sharedOrderBodyLimit, "Invalid manual confirmation request") {
		return
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(note) > sharedOrderNoteRunes {
		response.BadRequest(c, "note must be at most 200 characters")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	svc := h.adminSharedOrderService()
	if svc == nil {
		response.Error(c, http.StatusServiceUnavailable, "Shared order confirmation unavailable")
		return
	}
	order, err := svc.AdminConfirmSharedOrder(context.WithoutCancel(c.Request.Context()), subject.UserID, id, cryptopay.AdminConfirmSharedOrderRequest{
		TxHash:   req.TxHash,
		LogIndex: req.LogIndex,
		Note:     note,
	})
	if err != nil {
		writeAdminSharedOrderError(c, err)
		return
	}
	middleware2.SetAuditExtra(c, map[string]any{
		"order_id":  order.ID,
		"order_no":  order.OrderNo,
		"chain":     order.Chain,
		"tx_hash":   order.TxHash,
		"log_index": order.LogIndex,
		"result":    "paid",
	})
	c.JSON(http.StatusOK, gin.H{"data": order})
}

// AdminCancelSharedOrder cancels a pending shared order (2FA protected).
// POST /api/v1/admin/crypto/shared-orders/:id/cancel
func (h *CryptoHandler) AdminCancelSharedOrder(c *gin.Context) {
	cryptoVaultHeaders(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid order id")
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	if c.Request.Body != nil {
		rawBody, readErr := io.ReadAll(io.LimitReader(c.Request.Body, sharedOrderBodyLimit+1))
		if readErr != nil {
			response.BadRequest(c, "Invalid cancel request")
			return
		}
		if len(rawBody) > sharedOrderBodyLimit {
			response.BadRequest(c, "Invalid cancel request")
			return
		}
		trimmedBody := bytes.TrimSpace(rawBody)
		if len(trimmedBody) > 0 && !bytes.Equal(trimmedBody, []byte("null")) {
			c.Request.Body = io.NopCloser(bytes.NewReader(trimmedBody))
			if !decodeCryptoRequest(c, &req, sharedOrderBodyLimit, "Invalid cancel request") {
				return
			}
		}
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(note) > sharedOrderNoteRunes {
		response.BadRequest(c, "note must be at most 200 characters")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	svc := h.adminSharedOrderService()
	if svc == nil {
		response.Error(c, http.StatusServiceUnavailable, "Shared order cancellation unavailable")
		return
	}
	order, err := svc.AdminCancelSharedOrder(c.Request.Context(), subject.UserID, id, note)
	if err != nil {
		writeAdminSharedOrderError(c, err)
		return
	}
	middleware2.SetAuditExtra(c, map[string]any{
		"order_id": order.ID,
		"order_no": order.OrderNo,
		"result":   "cancelled",
	})
	c.JSON(http.StatusOK, gin.H{"data": order})
}

func writeAdminSharedOrderError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, mode.ErrReadOnly):
		response.ErrorWithDetails(c, http.StatusForbidden, "This instance is read-only", "CRYPTO_TEST_MODE_READ_ONLY", nil)
	case errors.Is(err, cryptopay.ErrSharedOrderNotFound):
		response.ErrorWithDetails(c, http.StatusNotFound, "共享地址订单不存在", "SHARED_ORDER_NOT_FOUND", nil)
	case errors.Is(err, cryptopay.ErrSharedOrderAlreadyPaid):
		response.ErrorWithDetails(c, http.StatusConflict, "该订单已到账，不能重复核销", "SHARED_ORDER_ALREADY_PAID", nil)
	case errors.Is(err, cryptopay.ErrSharedOrderCannotCancel):
		response.ErrorWithDetails(c, http.StatusConflict, "仅待支付订单可取消", "SHARED_ORDER_CANNOT_CANCEL", nil)
	case errors.Is(err, cryptopay.ErrSharedConfirmInvalid), errors.Is(err, cryptopay.ErrSharedOrderInvalid):
		response.ErrorWithDetails(c, http.StatusBadRequest, err.Error(), "INVALID_SHARED_CONFIRM", nil)
	case errors.Is(err, cryptopay.ErrSharedConfirmTransferMismatch):
		response.ErrorWithDetails(c, http.StatusBadRequest, "链上收据中未找到与订单合约、收款地址和精确金额完全匹配的转账记录", "TX_TRANSFER_MISMATCH", nil)
	case errors.Is(err, cryptopay.ErrSharedConfirmAmbiguousLog):
		response.ErrorWithDetails(c, http.StatusBadRequest, "该交易包含多条匹配金额的转账日志，请指定 log_index 后重试", "TX_AMBIGUOUS_LOG", nil)
	case errors.Is(err, cryptopay.ErrSharedConfirmOwnSender):
		response.ErrorWithDetails(c, http.StatusBadRequest, "系统自有地址发出的转账不能用于订单核销", "TX_OWN_SENDER", nil)
	case errors.Is(err, cryptopay.ErrSharedConfirmPreOrderTx):
		response.ErrorWithDetails(c, http.StatusBadRequest, "该交易出块时间早于订单创建时间，拒绝核销", "TX_BEFORE_ORDER_CREATED", nil)
	case errors.Is(err, cryptopay.ErrSharedConfirmTxNotFinal):
		response.ErrorWithDetails(c, http.StatusConflict, "该交易尚未达到链上最终确认深度，请稍后重试", "TX_NOT_FINAL", nil)
	case errors.Is(err, cryptopay.ErrSharedConfirmTxAlreadyUsed):
		response.ErrorWithDetails(c, http.StatusConflict, "该交易日志已入账或已关联其他订单，禁止重复使用", "TX_ALREADY_USED", nil)
	case errors.Is(err, cryptopay.ErrSharedConfirmBusy):
		response.ErrorWithDetails(c, http.StatusConflict, "该订单正在处理中，请稍后刷新", "SHARED_ORDER_BUSY", nil)
	case errors.Is(err, cryptopay.ErrSharedConfirmRPCUnavailable):
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "链上 RPC 节点暂不可用，无法完成实时核验", "RPC_UNAVAILABLE", nil)
	default:
		response.ErrorFrom(c, err)
	}
}

// sharedReceiveAddressesChanged reports whether any chain's configured shared
// receiving address was added, modified, or removed.
func sharedReceiveAddressesChanged(before, after *cryptopay.CryptoSharedAddressConfig) bool {
	extract := func(sa *cryptopay.CryptoSharedAddressConfig) map[string]string {
		out := make(map[string]string)
		if sa == nil {
			return out
		}
		for chain, entry := range sa.Chains {
			addr := strings.ToLower(strings.TrimSpace(entry.ReceiveAddress))
			if addr != "" {
				out[strings.ToLower(strings.TrimSpace(chain))] = addr
			}
		}
		return out
	}
	b := extract(before)
	a := extract(after)
	if len(b) != len(a) {
		return true
	}
	for chain, addr := range a {
		if b[chain] != addr {
			return true
		}
	}
	return false
}
