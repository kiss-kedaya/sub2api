//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type stubVendorStatusCache struct {
	data map[string][]byte
}

func (c *stubVendorStatusCache) Get(_ context.Context, key string) ([]byte, error) {
	if v, ok := c.data[key]; ok {
		return append([]byte(nil), v...), nil
	}
	return nil, errors.New("cache miss")
}

func (c *stubVendorStatusCache) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	if c.data == nil {
		c.data = make(map[string][]byte)
	}
	c.data[key] = append([]byte(nil), value...)
	return nil
}

func newWarmVendorStatusCache(t *testing.T) *stubVendorStatusCache {
	t.Helper()
	now := time.Now().UTC()
	sources := service.DefaultVendorStatusSources()
	items := make([]service.VendorStatusItem, 0, len(sources))
	for _, src := range sources {
		st := service.VendorStatusOperational
		if src.ProbeMode == service.VendorProbeLinkOnly {
			st = service.VendorStatusUnknown
		}
		items = append(items, service.VendorStatusItem{
			ID:            src.ID,
			NameZh:        src.NameZh,
			NameEn:        src.NameEn,
			Category:      src.Category,
			URL:           src.URL,
			DescriptionZh: src.DescriptionZh,
			DescriptionEn: src.DescriptionEn,
			Platforms:     src.Platforms,
			ProbeMode:     src.ProbeMode,
			Status:        st,
			CheckedAt:     now.Format(time.RFC3339),
		})
	}
	envelope := map[string]any{
		"fetched_at_unix": now.Unix(),
		"snapshot": service.VendorStatusSnapshot{
			UpdatedAt: now.Format(time.RFC3339),
			Vendors:   items,
		},
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		t.Fatalf("marshal warm cache: %v", err)
	}
	return &stubVendorStatusCache{
		data: map[string][]byte{
			"vendor_status:snapshot:v1": raw,
		},
	}
}

func TestVendorStatusHandlerGetReturns15VendorsHermetically(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := service.NewVendorStatusService(newWarmVendorStatusCache(t))
	defer svc.Stop()

	h := NewVendorStatusHandler(svc)
	r := gin.New()
	r.GET("/api/v1/vendor-status", h.Get)

	for _, target := range []string{"/api/v1/vendor-status", "/api/v1/vendor-status?refresh=1"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200; body=%s", target, rec.Code, rec.Body.String())
		}

		var envelope struct {
			Code int                          `json:"code"`
			Data service.VendorStatusSnapshot `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s failed to unmarshal response: %v", target, err)
		}
		if envelope.Code != 0 {
			t.Fatalf("%s code = %d, want 0", target, envelope.Code)
		}
		if len(envelope.Data.Vendors) != 15 {
			t.Fatalf("%s vendors count = %d, want 15", target, len(envelope.Data.Vendors))
		}
	}
}

func TestVendorStatusHandlerUnavailableReturns500(t *testing.T) {
	gin.SetMode(gin.TestMode)

	h := NewVendorStatusHandler(nil)
	r := gin.New()
	r.GET("/api/v1/vendor-status", h.Get)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/vendor-status", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}
