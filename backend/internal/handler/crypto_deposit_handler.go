package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

type cryptoUserTxVerifier interface {
	VerifyUserDepositTx(ctx context.Context, userID int64, req cryptopay.UserDepositTxVerifyRequest) (*cryptopay.UserDepositTxVerifyResult, error)
}

type cryptoCreditRatePreviewer interface {
	CreditRatePreview(parent context.Context, modeOverride string, refresh bool) cryptopay.CreditRatePreview
}

// PublicCryptoCreditRate exposes only customer-safe recharge exchange rate
// fields (never internal exchange URLs, RPC configs, or secrets).
type PublicCryptoCreditRate struct {
	Enabled       bool     `json:"enabled"`
	Mode          string   `json:"mode,omitempty"`
	Source        string   `json:"source,omitempty"`
	BaseRate      *float64 `json:"base_rate,omitempty"`
	EffectiveRate *float64 `json:"effective_rate,omitempty"`
	BonusPercent  float64  `json:"bonus_percent"`
	ObservedAt    string   `json:"observed_at,omitempty"`
	CustomRate    float64  `json:"custom_rate,omitempty"`
	Error         string   `json:"error,omitempty"`
}

const verifyDepositTxBodyLimit = 4 << 10

// CryptoDepositHandler serves the standalone deposit page: per-chain
// addresses, the credit rate and the user's own deposit history.
type CryptoDepositHandler struct {
	service       *cryptopay.Service
	sharedOrders  cryptoUserSharedOrderService
	txVerifier    cryptoUserTxVerifier
	ratePreviewer cryptoCreditRatePreviewer
}

func NewCryptoDepositHandler(service *cryptopay.Service) *CryptoDepositHandler {
	if service != nil {
		service.SetOnUserCredited(InvalidateCurrentUserCacheForUser)
	}
	return &CryptoDepositHandler{service: service}
}

// GetDepositInfo returns the addresses, chains, rate and limits the page
// needs in one call.
// GET /api/v1/crypto/deposit-info
func (h *CryptoDepositHandler) GetDepositInfo(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	info, err := h.service.DepositInfo(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": info})
}

// GetCreditRate returns only the live website recharge exchange rate fields for
// authenticated users without allocating HD deposit addresses or exposing
// internal upstream URLs/secrets.
// GET /api/v1/crypto/credit-rate
func (h *CryptoDepositHandler) GetCreditRate(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Pragma", "no-cache")
	if _, ok := middleware2.GetAuthSubjectFromContext(c); !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	var previewer cryptoCreditRatePreviewer
	if h != nil {
		if h.ratePreviewer != nil {
			previewer = h.ratePreviewer
		} else if h.service != nil {
			previewer = h.service
		}
	}
	if previewer == nil {
		c.JSON(http.StatusOK, gin.H{"data": PublicCryptoCreditRate{Enabled: false}})
		return
	}
	preview := previewer.CreditRatePreview(c.Request.Context(), "", false)
	c.JSON(http.StatusOK, gin.H{"data": PublicCryptoCreditRate{
		Enabled:       true,
		Mode:          preview.Mode,
		Source:        preview.Source,
		BaseRate:      preview.BaseRate,
		EffectiveRate: preview.EffectiveRate,
		BonusPercent:  preview.BonusPercent,
		ObservedAt:    preview.ObservedAt,
		CustomRate:    preview.CustomRate,
		Error:         rpc.SanitizeNodeMessage(preview.Error),
	}})
}

// GetDepositNetworkStatus reports only customer-safe network status.
// GET /api/v1/crypto/deposit-network-status
func (h *CryptoDepositHandler) GetDepositNetworkStatus(c *gin.Context) {
	cryptoNoStore(c)
	if _, ok := middleware2.GetAuthSubjectFromContext(c); !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	response.Success(c, h.service.DepositNetworkStatus(c.Request.Context()))
}

// GetDepositHistory lists the caller's own deposits.
// GET /api/v1/crypto/deposit-history
func (h *CryptoDepositHandler) GetDepositHistory(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	records, err := h.service.UserDepositHistory(c.Request.Context(), subject.UserID, 50)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": records})
}

// VerifyDepositTx lets a logged-in user paste an on-chain tx_hash to verify
// and credit their own HD EVM deposit immediately without waiting for full
// block-range scanning.
// POST /api/v1/crypto/deposits/verify-tx
func (h *CryptoDepositHandler) VerifyDepositTx(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	// Defense-in-depth: forbid personal API keys (uak_) even if route auth is bypassed in custom wiring.
	if c.GetString("auth_method") == service.AuditAuthMethodUserAPIKey ||
		c.GetString(middleware2.ContextKeyPersonalAPIKeyPrefix) != "" {
		response.ErrorWithDetails(c, http.StatusForbidden, "个人 API Key 不支持调用充值交易查账接口", "PERSONAL_API_KEY_FORBIDDEN", nil)
		return
	}
	var verifier cryptoUserTxVerifier
	if h != nil {
		if h.txVerifier != nil {
			verifier = h.txVerifier
		} else if h.service != nil {
			verifier = h.service
		}
	}
	if verifier == nil {
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "链上充值查账服务暂不可用", "CRYPTO_DISABLED", nil)
		return
	}
	var payload cryptopay.UserDepositTxVerifyRequest
	if !decodeCryptoRequest(c, &payload, verifyDepositTxBodyLimit, "交易查账请求参数无效") {
		return
	}
	res, err := verifier.VerifyUserDepositTx(c.Request.Context(), subject.UserID, payload)
	if err != nil {
		writeUserVerifyTxError(c, payload.Chain, err)
		return
	}
	if res != nil && (res.Status == cryptopay.UserTxVerifyStatusCredited ||
		res.Status == cryptopay.UserTxVerifyStatusProvisional ||
		res.Status == cryptopay.UserTxVerifyStatusAlreadyCredited) {
		InvalidateCurrentUserCacheForUser(subject.UserID)
	}
	response.Success(c, res)
}

func writeUserVerifyTxError(c *gin.Context, chain string, err error) {
	var rateErr *cryptopay.UserTxVerifyRateLimitError
	if errors.As(err, &rateErr) {
		retryAfter := rateErr.RetryAfterSeconds
		if retryAfter < 1 {
			retryAfter = 1
		}
		c.Header("Retry-After", strconv.Itoa(retryAfter))
		response.ErrorWithDetails(c, http.StatusTooManyRequests, "查询过于频繁，请稍后再试",
			"VERIFY_TX_RATE_LIMITED", map[string]string{"retry_after_seconds": strconv.Itoa(retryAfter)})
		return
	}
	switch {
	case errors.Is(err, cryptopay.ErrUserTxVerifyInvalidChain):
		response.ErrorWithDetails(c, http.StatusBadRequest, "不支持或未启用的充值网络", "INVALID_DEPOSIT_CHAIN", nil)
	case errors.Is(err, cryptopay.ErrUserTxVerifyInvalidTxHash):
		msg := "交易哈希格式无效，请输入 0x 开头的 64 位十六进制哈希"
		if strings.EqualFold(strings.TrimSpace(chain), cryptopay.ChainSolana) {
			msg = "交易签名格式无效，请输入有效的 Solana Base58 交易签名"
		}
		response.ErrorWithDetails(c, http.StatusBadRequest, msg, "INVALID_TX_HASH", nil)
	case errors.Is(err, cryptopay.ErrUserTxVerifyInvalid):
		response.ErrorWithDetails(c, http.StatusBadRequest, "交易查账请求参数无效", "INVALID_VERIFY_TX_REQUEST", nil)
	case errors.Is(err, cryptopay.ErrUserTxVerifyDisabled):
		response.ErrorWithDetails(c, http.StatusForbidden, "链上充值通道未开启", "CRYPTO_DISABLED", nil)
	case errors.Is(err, cryptopay.ErrReadOnly):
		response.ErrorWithDetails(c, http.StatusForbidden, "当前实例处于只读模式", "CRYPTO_TEST_MODE_READ_ONLY", nil)
	case errors.Is(err, cryptopay.ErrUserTxVerifySecurityLocked):
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "通道安全风控已暂停自动查账，请联系管理员", "CRYPTO_SECURITY_LOCKED", nil)
	case errors.Is(err, cryptopay.ErrUserTxVerifyRPCUnavailable):
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "链上节点暂不可用，请稍后重试", "RPC_UNAVAILABLE", nil)
	case errors.Is(err, cryptopay.ErrUserTxVerifyUnavailable):
		response.ErrorWithDetails(c, http.StatusServiceUnavailable, "链上充值查账服务暂不可用", "CRYPTO_VERIFY_UNAVAILABLE", nil)
	default:
		response.ErrorFrom(c, err)
	}
}
