package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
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

type cryptoSharedActiveOrderRPCChecker interface {
	CheckActiveSharedOrderRPCs(ctx context.Context, cfg cryptopay.CryptoConfig) error
}

type cryptoSharedConfigAtomicSaver interface {
	SaveConfigAtomicSharedAdmission(ctx context.Context, store cryptopay.SettingStore, cfg cryptopay.CryptoConfig, expected *string) error
}

const (
	sharedOrderBodyLimit = 8 << 10
	sharedOrderNoteRunes = 200
)

type sharedErrorSpec struct {
	target error
	status int
	code   string
	msg    string
}

var sharedOrderErrorSpecs = []sharedErrorSpec{
	{cryptopay.ErrSharedAddressDisabled, http.StatusForbidden, "CRYPTO_SHARED_DISABLED", "共享地址充值通道未开启"},
	{cryptopay.ErrSharedOrderBalanceDisabled, http.StatusForbidden, "CRYPTO_SHARED_BALANCE_DISABLED", "当前账户余额已被冻结，暂无法创建共享地址充值订单"},
	{cryptopay.ErrSharedOrderUserInactive, http.StatusForbidden, "CRYPTO_SHARED_USER_INACTIVE", "当前账户状态异常，暂无法创建共享地址充值订单"},
	{mode.ErrReadOnly, http.StatusForbidden, "CRYPTO_TEST_MODE_READ_ONLY", "当前实例处于只读模式"},
	{cryptopay.ErrSharedOrderNotFound, http.StatusNotFound, "SHARED_ORDER_NOT_FOUND", "共享地址订单不存在"},
	{cryptopay.ErrSharedOrderActiveLimit, http.StatusConflict, "SHARED_ORDER_ACTIVE_LIMIT", "您已有进行中的充值订单，请先完成支付或取消原订单"},
	{cryptopay.ErrSharedOrderSlotsExhausted, http.StatusConflict, "SHARED_ORDER_SLOTS_EXHAUSTED", "当前金额档位拥挤，请调整充值金额后重试"},
	{cryptopay.ErrSharedOrderCannotCancel, http.StatusConflict, "SHARED_ORDER_CANNOT_CANCEL", "当前订单状态不可取消（若已检测到链上转账将自动等待确认）"},
	{cryptopay.ErrSharedOrderAlreadyPaid, http.StatusConflict, "SHARED_ORDER_ALREADY_PAID", "该订单已到账，不能重复核销"},
	{cryptopay.ErrSharedConfirmTxNotFinal, http.StatusConflict, "TX_NOT_FINAL", "该交易尚未达到链上最终确认深度，请稍后重试"},
	{cryptopay.ErrSharedConfirmTxAlreadyUsed, http.StatusConflict, "TX_ALREADY_USED", "该交易日志已入账或已关联其他订单，禁止重复使用"},
	{cryptopay.ErrSharedConfirmBusy, http.StatusConflict, "SHARED_ORDER_BUSY", "该订单正在处理中，请稍后刷新"},
	{cryptopay.ErrSharedConfirmTransferMismatch, http.StatusBadRequest, "TX_TRANSFER_MISMATCH", "链上收据中未找到与订单合约、收款地址和精确金额完全匹配的转账记录"},
	{cryptopay.ErrSharedConfirmAmbiguousLog, http.StatusBadRequest, "TX_AMBIGUOUS_LOG", "该交易包含多条匹配金额的转账日志，请指定 log_index 后重试"},
	{cryptopay.ErrSharedConfirmOwnSender, http.StatusBadRequest, "TX_OWN_SENDER", "系统自有地址发出的转账不能用于订单核销"},
	{cryptopay.ErrSharedConfirmPreOrderTx, http.StatusBadRequest, "TX_BEFORE_ORDER_CREATED", "该交易出块时间早于订单创建时间，拒绝核销"},
	{cryptopay.ErrSharedConfirmInvalid, http.StatusBadRequest, "INVALID_SHARED_CONFIRM", "核销请求参数无效"},
	{cryptopay.ErrSharedOrderInvalid, http.StatusBadRequest, "INVALID_SHARED_ORDER", "订单请求参数无效"},
	{cryptopay.ErrSharedRateUnavailable, http.StatusServiceUnavailable, "CRYPTO_RATE_UNAVAILABLE", "实时汇率暂不可用，请稍后重试"},
	{cryptopay.ErrSharedConfirmRPCUnavailable, http.StatusServiceUnavailable, "RPC_UNAVAILABLE", "链上 RPC 节点暂不可用，无法完成实时核验"},
}

func writeSharedOrderError(c *gin.Context, err error) {
	var cooldownErr *cryptopay.SharedOrderCooldownError
	if errors.As(err, &cooldownErr) {
		c.Header("Retry-After", strconv.Itoa(cooldownErr.RetryAfterSeconds))
		response.ErrorWithDetails(c, http.StatusTooManyRequests, "操作过于频繁，请稍后再创建新订单",
			"SHARED_ORDER_COOLDOWN", map[string]string{"retry_after_seconds": strconv.Itoa(cooldownErr.RetryAfterSeconds)})
		return
	}
	for _, spec := range sharedOrderErrorSpecs {
		if errors.Is(err, spec.target) {
			response.ErrorWithDetails(c, spec.status, spec.msg, spec.code, nil)
			return
		}
	}
	response.ErrorFrom(c, err)
}

func (h *CryptoDepositHandler) requireUserSharedSvc(c *gin.Context) (int64, cryptoUserSharedOrderService, bool) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return 0, nil, false
	}
	var svc cryptoUserSharedOrderService
	if h != nil {
		if h.sharedOrders != nil {
			svc = h.sharedOrders
		} else if h.service != nil {
			svc = h.service
		}
	}
	if svc == nil {
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "共享地址充值服务暂不可用", "CRYPTO_DISABLED", nil)
		return 0, nil, false
	}
	return subject.UserID, svc, true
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

func (h *CryptoHandler) checkSharedActiveOrderRPCs(ctx context.Context, cfg cryptopay.CryptoConfig) error {
	if h == nil {
		return nil
	}
	if h.sharedActiveOrderRPCChecker != nil {
		return h.sharedActiveOrderRPCChecker.CheckActiveSharedOrderRPCs(ctx, cfg)
	}
	if h.service != nil {
		return h.service.CheckActiveSharedOrderRPCs(ctx, cfg)
	}
	return nil
}

func cryptoRPCEndpointsRemoved(before, after map[string]string) bool {
	hasRPC := func(raw string) bool {
		for _, ep := range strings.Split(raw, ",") {
			if strings.TrimSpace(ep) != "" {
				return true
			}
		}
		return false
	}
	for chain, raw := range before {
		if cryptopay.IsEVMChain(chain) && hasRPC(raw) && !hasRPC(after[chain]) {
			return true
		}
	}
	return false
}

func (h *CryptoHandler) saveCryptoConfigWithSharedAdmission(
	ctx context.Context, existing, merged cryptopay.CryptoConfig, expected *string,
) error {
	needsAdmission := existing.SharedAddress != nil || merged.SharedAddress != nil || cryptoRPCEndpointsRemoved(existing.RPC, merged.RPC)
	if needsAdmission {
		if h.sharedConfigSaver != nil {
			return h.sharedConfigSaver.SaveConfigAtomicSharedAdmission(ctx, h.store, merged, expected)
		}
		if h.service != nil {
			return h.service.SaveConfigAtomicSharedAdmission(ctx, h.store, merged, expected)
		}
	}
	return cryptopay.SaveConfigIfUnchanged(ctx, h.store, merged, expected)
}

func parseOrderIDParam(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "无效的订单 ID")
		return 0, false
	}
	return id, true
}

// parseJSONAmountString strictly extracts a positive decimal string from a JSON string or number.
func parseJSONAmountString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) != nil {
			return "", false
		}
		s = strings.TrimSpace(s)
		return s, s != ""
	}
	s := string(trimmed)
	if s[0] < '0' || s[0] > '9' || strings.ContainsAny(s, "eE+-") || strings.Count(s, ".") > 1 || strings.HasSuffix(s, ".") {
		return "", false
	}
	return s, true
}

// POST /api/v1/crypto/shared-orders
func (h *CryptoDepositHandler) CreateSharedOrder(c *gin.Context) {
	userID, svc, ok := h.requireUserSharedSvc(c)
	if !ok {
		return
	}
	var payload struct {
		Chain  string          `json:"chain"`
		Token  string          `json:"token"`
		Amount json.RawMessage `json:"amount"`
	}
	if !decodeCryptoRequest(c, &payload, sharedOrderBodyLimit, "订单请求参数无效") {
		return
	}
	amountStr, valid := parseJSONAmountString(payload.Amount)
	if !valid {
		response.ErrorWithDetails(c, http.StatusBadRequest, "充值金额必须为最多两位小数的正数", "INVALID_SHARED_ORDER", nil)
		return
	}
	order, err := svc.CreateSharedOrder(c.Request.Context(), userID, cryptopay.CreateSharedOrderRequest{
		Chain: payload.Chain, Token: payload.Token, Amount: amountStr,
	})
	if err != nil {
		writeSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": order})
}

// GET /api/v1/crypto/shared-orders/active
func (h *CryptoDepositHandler) GetActiveSharedOrders(c *gin.Context) {
	userID, svc, ok := h.requireUserSharedSvc(c)
	if !ok {
		return
	}
	res, err := svc.GetActiveSharedOrders(c.Request.Context(), userID)
	if err != nil {
		writeSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// GET /api/v1/crypto/shared-orders?limit=20&offset=0&status=
func (h *CryptoDepositHandler) ListUserSharedOrders(c *gin.Context) {
	userID, svc, ok := h.requireUserSharedSvc(c)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	res, err := svc.ListUserSharedOrders(c.Request.Context(), userID, strings.TrimSpace(c.Query("status")), limit, offset)
	if err != nil {
		writeSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// GET /api/v1/crypto/shared-orders/:id
func (h *CryptoDepositHandler) GetUserSharedOrder(c *gin.Context) {
	userID, svc, ok := h.requireUserSharedSvc(c)
	if !ok {
		return
	}
	id, ok := parseOrderIDParam(c)
	if !ok {
		return
	}
	order, err := svc.GetUserSharedOrder(c.Request.Context(), userID, id)
	if err != nil {
		writeSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": order})
}

// POST /api/v1/crypto/shared-orders/:id/cancel
func (h *CryptoDepositHandler) CancelUserSharedOrder(c *gin.Context) {
	userID, svc, ok := h.requireUserSharedSvc(c)
	if !ok {
		return
	}
	id, ok := parseOrderIDParam(c)
	if !ok {
		return
	}
	order, err := svc.CancelUserSharedOrder(c.Request.Context(), userID, id)
	if err != nil {
		writeSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": order})
}

// GET /api/v1/admin/crypto/shared-orders
func (h *CryptoHandler) AdminListSharedOrders(c *gin.Context) {
	cryptoNoStore(c)
	svc := h.adminSharedOrderService()
	if svc == nil {
		response.Error(c, http.StatusServiceUnavailable, "共享地址服务暂不可用")
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	res, err := svc.AdminListSharedOrders(c.Request.Context(), cryptopay.AdminSharedOrderFilter{
		Status: strings.TrimSpace(c.Query("status")), Chain: strings.TrimSpace(c.Query("chain")),
		Search: strings.TrimSpace(c.Query("search")), Page: page, PageSize: pageSize,
	})
	if err != nil {
		writeSharedOrderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// POST /api/v1/admin/crypto/shared-orders/:id/confirm
func (h *CryptoHandler) AdminConfirmSharedOrder(c *gin.Context) {
	cryptoVaultHeaders(c)
	id, ok := parseOrderIDParam(c)
	if !ok {
		return
	}
	var req struct {
		TxHash   string `json:"tx_hash"`
		LogIndex *int   `json:"log_index"`
		Note     string `json:"note"`
	}
	if !decodeCryptoRequest(c, &req, sharedOrderBodyLimit, "核销请求参数无效") {
		return
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(note) > sharedOrderNoteRunes {
		response.BadRequest(c, "备注不能超过 200 字")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	svc := h.adminSharedOrderService()
	if svc == nil {
		response.Error(c, http.StatusServiceUnavailable, "共享地址核销服务暂不可用")
		return
	}
	confirmCtx, cancelConfirm := context.WithTimeout(c.Request.Context(), 55*time.Second)
	defer cancelConfirm()
	order, err := svc.AdminConfirmSharedOrder(confirmCtx, subject.UserID, id, cryptopay.AdminConfirmSharedOrderRequest{
		TxHash: req.TxHash, LogIndex: req.LogIndex, Note: note,
	})
	if err != nil {
		writeSharedOrderError(c, err)
		return
	}
	middleware2.SetAuditExtra(c, map[string]any{
		"order_id": order.ID, "order_no": order.OrderNo, "chain": order.Chain,
		"tx_hash": order.TxHash, "log_index": order.LogIndex, "result": "paid",
	})
	c.JSON(http.StatusOK, gin.H{"data": order})
}

// POST /api/v1/admin/crypto/shared-orders/:id/cancel
func (h *CryptoHandler) AdminCancelSharedOrder(c *gin.Context) {
	cryptoVaultHeaders(c)
	id, ok := parseOrderIDParam(c)
	if !ok {
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	if c.Request.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, sharedOrderBodyLimit+1))
		if err != nil || len(raw) > sharedOrderBodyLimit {
			response.BadRequest(c, "取消请求参数无效")
			return
		}
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			c.Request.Body = io.NopCloser(bytes.NewReader(trimmed))
			if !decodeCryptoRequest(c, &req, sharedOrderBodyLimit, "取消请求参数无效") {
				return
			}
		}
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(note) > sharedOrderNoteRunes {
		response.BadRequest(c, "备注不能超过 200 字")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	svc := h.adminSharedOrderService()
	if svc == nil {
		response.Error(c, http.StatusServiceUnavailable, "共享地址取消服务暂不可用")
		return
	}
	order, err := svc.AdminCancelSharedOrder(c.Request.Context(), subject.UserID, id, note)
	if err != nil {
		writeSharedOrderError(c, err)
		return
	}
	middleware2.SetAuditExtra(c, map[string]any{"order_id": order.ID, "order_no": order.OrderNo, "result": "cancelled"})
	c.JSON(http.StatusOK, gin.H{"data": order})
}

func sharedAddressConfigChanged(before, after *cryptopay.CryptoSharedAddressConfig) bool {
	if before == nil && after == nil {
		return false
	}
	if before == nil || after == nil {
		return true
	}
	normalize := func(sa *cryptopay.CryptoSharedAddressConfig) cryptopay.CryptoSharedAddressConfig {
		cp := *sa
		cp.AmountStep = strings.TrimSpace(cp.AmountStep)
		chains := make(map[string]cryptopay.CryptoSharedChainConfig, len(sa.Chains))
		for rawChain, entry := range sa.Chains {
			chain := strings.ToLower(strings.TrimSpace(rawChain))
			tokens := make([]string, 0, len(entry.Tokens))
			seen := make(map[string]bool, len(entry.Tokens))
			for _, tok := range entry.Tokens {
				upper := strings.ToUpper(strings.TrimSpace(tok))
				if upper != "" && !seen[upper] {
					seen[upper] = true
					tokens = append(tokens, upper)
				}
			}
			chains[chain] = cryptopay.CryptoSharedChainConfig{
				Enabled:        entry.Enabled,
				ReceiveAddress: strings.ToLower(strings.TrimSpace(entry.ReceiveAddress)),
				Tokens:         tokens,
			}
		}
		cp.Chains = chains
		return cp
	}
	return !reflect.DeepEqual(normalize(before), normalize(after))
}
