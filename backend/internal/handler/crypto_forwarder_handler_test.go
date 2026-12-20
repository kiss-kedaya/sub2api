package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type stubForwarderStatusReader struct {
	status *cryptopay.ForwarderStatus
	err    error
}

func (s stubForwarderStatusReader) ForwarderStatus(context.Context) (*cryptopay.ForwarderStatus, error) {
	return s.status, s.err
}

func TestAdminForwarderStatusReturnsExpectedDTOAndNoStore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &CryptoHandler{
		forwarderStatus: stubForwarderStatusReader{
			status: &cryptopay.ForwarderStatus{
				Enabled:            true,
				Mode:               cryptopay.ForwarderModeCreate2Forwarder,
				Treasury:           "0x2222222222222222222222222222222222222222",
				InitCodeHash:       "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				OperatorConfigured: true,
				OperatorAddress:    "0x3333333333333333333333333333333333333333",
				LegacyHDEOACount:   12,
				ForwarderCount:     5,
				Chains: []cryptopay.ForwarderChainStatus{
					{
						Chain:              cryptopay.ChainBSC,
						HubAddress:         "0x1111111111111111111111111111111111111111",
						Status:             cryptopay.ForwarderChainStateVerified,
						Verified:           true,
						Paused:             false,
						OperatorAuthorized: true,
						OnChainTreasury:    "0x2222222222222222222222222222222222222222",
					},
				},
			},
		},
	}

	router := gin.New()
	router.GET("/forwarder/status", h.AdminForwarderStatus)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/forwarder/status", nil))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()
	require.True(t, gjson.Get(body, "data.enabled").Bool())
	require.Equal(t, "create2_forwarder", gjson.Get(body, "data.mode").String())
	require.Equal(t, "0x2222222222222222222222222222222222222222", gjson.Get(body, "data.treasury").String())
	require.True(t, gjson.Get(body, "data.operator_configured").Bool())
	require.Equal(t, "0x3333333333333333333333333333333333333333", gjson.Get(body, "data.operator_address").String())
	require.Equal(t, int64(12), gjson.Get(body, "data.legacy_hd_eoa_count").Int())
	require.Equal(t, int64(5), gjson.Get(body, "data.forwarder_count").Int())
	require.Equal(t, "verified", gjson.Get(body, "data.chains.0.status").String())
	require.True(t, gjson.Get(body, "data.chains.0.verified").Bool())
	require.True(t, gjson.Get(body, "data.chains.0.operator_authorized").Bool())
	require.NotContains(t, body, "private_key")
}

func TestAdminForwarderStatusUnavailableReturns503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/forwarder/status", (&CryptoHandler{}).AdminForwarderStatus)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/forwarder/status", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}
