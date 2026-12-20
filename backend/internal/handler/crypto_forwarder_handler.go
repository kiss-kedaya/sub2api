package handler

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

type cryptoForwarderStatusReader interface {
	ForwarderStatus(context.Context) (*cryptopay.ForwarderStatus, error)
}

func (h *CryptoHandler) forwarderStatusReader() (cryptoForwarderStatusReader, bool) {
	if h.forwarderStatus != nil {
		return h.forwarderStatus, true
	}
	reader, ok := any(h.service).(cryptoForwarderStatusReader)
	return reader, ok && h.service != nil
}

// AdminForwarderStatus returns the read-only CREATE2 forwarder mode status,
// immutable treasury, public operator address, and per-chain Hub verification
// badges. Never exposes private keys or credentials.
// GET /api/v1/admin/crypto/forwarder/status
func (h *CryptoHandler) AdminForwarderStatus(c *gin.Context) {
	cryptoNoStore(c)
	reader, ok := h.forwarderStatusReader()
	if !ok {
		response.Error(c, http.StatusServiceUnavailable, "crypto forwarder status unavailable")
		return
	}
	status, err := reader.ForwarderStatus(c.Request.Context())
	if response.ErrorFrom(c, err) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": status})
}
