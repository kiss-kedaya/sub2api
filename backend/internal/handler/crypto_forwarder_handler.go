package handler

import (
	"context"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

type cryptoForwarderStatusReader interface {
	ForwarderStatus(context.Context) (*cryptopay.ForwarderStatus, error)
}

type cryptoForwarderStatusRefresher interface {
	ForwarderStatusWithRefresh(context.Context, bool) (*cryptopay.ForwarderStatus, error)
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
// badges. Supports ?refresh=1 or ?refresh=true to bypass the 30s status cache
// on manual admin clicks. Never exposes private keys or credentials.
// GET /api/v1/admin/crypto/forwarder/status
func (h *CryptoHandler) AdminForwarderStatus(c *gin.Context) {
	cryptoNoStore(c)
	reader, ok := h.forwarderStatusReader()
	if !ok {
		response.Error(c, http.StatusServiceUnavailable, "crypto forwarder status unavailable")
		return
	}
	refresh := strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "1") ||
		strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "true")
	var (
		status *cryptopay.ForwarderStatus
		err    error
	)
	if refresher, okRefresh := reader.(cryptoForwarderStatusRefresher); okRefresh {
		status, err = refresher.ForwarderStatusWithRefresh(c.Request.Context(), refresh)
	} else {
		status, err = reader.ForwarderStatus(c.Request.Context())
	}
	if response.ErrorFrom(c, err) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": status})
}
