//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func TestVendorStatusHandlerGetReturns15Vendors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := service.NewVendorStatusService(nil)
	defer svc.Stop()

	// Point handler to an isolated router and verify JSON envelope shape.
	// Note: live external calls are not asserted here; cold-start fallback guarantees
	// the 15-vendor catalog is returned cleanly even without outbound network.
	h := NewVendorStatusHandler(svc)
	r := gin.New()
	r.GET("/api/v1/vendor-status", h.Get)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/vendor-status", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	var envelope struct {
		Code int                          `json:"code"`
		Data service.VendorStatusSnapshot `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if envelope.Code != 0 {
		t.Fatalf("code = %d, want 0", envelope.Code)
	}
	if len(envelope.Data.Vendors) != 15 {
		t.Fatalf("vendors count = %d, want 15", len(envelope.Data.Vendors))
	}
}
