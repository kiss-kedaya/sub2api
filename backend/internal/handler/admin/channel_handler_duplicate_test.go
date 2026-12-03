//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubAdminDupChannelRepo struct {
	service.ChannelRepository
	mu       sync.Mutex
	channels map[int64]*service.Channel
	nextID   int64
}

func newStubAdminDupChannelRepo() *stubAdminDupChannelRepo {
	return &stubAdminDupChannelRepo{
		channels: make(map[int64]*service.Channel),
		nextID:   1,
	}
}

func (r *stubAdminDupChannelRepo) Create(_ context.Context, ch *service.Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch.ID = r.nextID
	r.nextID++
	now := time.Now().UTC()
	ch.CreatedAt = now
	ch.UpdatedAt = now
	cp := *ch
	cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
	cp.ModelPricing = append([]service.ChannelModelPricing(nil), ch.ModelPricing...)
	r.channels[ch.ID] = &cp
	return nil
}

func (r *stubAdminDupChannelRepo) GetByID(_ context.Context, id int64) (*service.Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok {
		return nil, service.ErrChannelNotFound
	}
	cp := *ch
	cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
	cp.ModelPricing = append([]service.ChannelModelPricing(nil), ch.ModelPricing...)
	return &cp, nil
}

func (r *stubAdminDupChannelRepo) GetByIDForScope(ctx context.Context, id int64, subsiteID *int64) (*service.Channel, error) {
	ch, err := r.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if (ch.SubsiteID == nil) != (subsiteID == nil) {
		return nil, service.ErrChannelNotFound
	}
	if ch.SubsiteID != nil && *ch.SubsiteID != *subsiteID {
		return nil, service.ErrChannelNotFound
	}
	return ch, nil
}

func (r *stubAdminDupChannelRepo) Update(_ context.Context, ch *service.Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.channels[ch.ID]; !ok {
		return service.ErrChannelNotFound
	}
	cp := *ch
	r.channels[ch.ID] = &cp
	return nil
}

func (r *stubAdminDupChannelRepo) UpdateStatusForScope(_ context.Context, id int64, subsiteID *int64, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok {
		return service.ErrChannelNotFound
	}
	if (ch.SubsiteID == nil) != (subsiteID == nil) {
		return service.ErrChannelNotFound
	}
	if ch.SubsiteID != nil && *ch.SubsiteID != *subsiteID {
		return service.ErrChannelNotFound
	}
	ch.Status = status
	ch.UpdatedAt = time.Now().UTC()
	return nil
}

func (r *stubAdminDupChannelRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.channels, id)
	return nil
}

func (r *stubAdminDupChannelRepo) DeleteForScope(_ context.Context, id int64, _ *int64) error {
	return r.Delete(context.Background(), id)
}

func (r *stubAdminDupChannelRepo) List(_ context.Context, params pagination.PaginationParams, _, _ string) ([]service.Channel, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *stubAdminDupChannelRepo) ListByScope(_ context.Context, _ *int64, params pagination.PaginationParams, _, _ string) ([]service.Channel, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *stubAdminDupChannelRepo) ListAll(_ context.Context) ([]service.Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Channel, 0, len(r.channels))
	for _, ch := range r.channels {
		out = append(out, *ch)
	}
	return out, nil
}

func (r *stubAdminDupChannelRepo) ExistsByName(_ context.Context, name string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.channels {
		if ch.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *stubAdminDupChannelRepo) ExistsByNameExcluding(_ context.Context, name string, excludeID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.channels {
		if ch.ID != excludeID && ch.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *stubAdminDupChannelRepo) ExistsByNameInScope(_ context.Context, subsiteID *int64, name string, excludeID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.channels {
		same := (ch.SubsiteID == nil && subsiteID == nil) || (ch.SubsiteID != nil && subsiteID != nil && *ch.SubsiteID == *subsiteID)
		if same && ch.ID != excludeID && ch.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *stubAdminDupChannelRepo) GetGroupIDs(_ context.Context, _ int64) ([]int64, error) {
	return nil, nil
}
func (r *stubAdminDupChannelRepo) SetGroupIDs(_ context.Context, _ int64, _ []int64) error {
	return nil
}
func (r *stubAdminDupChannelRepo) GetChannelIDByGroupID(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}
func (r *stubAdminDupChannelRepo) GetGroupsInOtherChannels(_ context.Context, _ int64, _ []int64) ([]int64, error) {
	return nil, nil
}
func (r *stubAdminDupChannelRepo) GetGroupPlatforms(_ context.Context, _ []int64) (map[int64]string, error) {
	return map[int64]string{}, nil
}
func (r *stubAdminDupChannelRepo) ListModelPricing(_ context.Context, _ int64) ([]service.ChannelModelPricing, error) {
	return nil, nil
}
func (r *stubAdminDupChannelRepo) ReplaceModelPricing(_ context.Context, _ int64, _ []service.ChannelModelPricing) error {
	return nil
}
func (r *stubAdminDupChannelRepo) ReplaceAccountStatsPricingRules(_ context.Context, _ int64, _ []service.AccountStatsPricingRule) error {
	return nil
}

func TestAdminChannelHandler_Duplicate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newStubAdminDupChannelRepo()
	require.NoError(t, repo.Create(context.Background(), &service.Channel{
		Name:   "DeepSeek Main",
		Status: service.StatusActive,
		ModelMapping: map[string]map[string]string{
			service.PlatformDeepseek: {"ds": "deepseek-chat"},
		},
	}))

	chSvc := service.NewChannelService(repo, nil, nil, nil, nil)
	h := NewChannelHandler(chSvc, nil, nil)

	r := gin.New()
	r.POST("/api/v1/admin/channels/:id/duplicate", h.Duplicate)

	// Default duplicate name
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/channels/1/duplicate", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Data struct {
			ID     int64  `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, int64(2), resp.Data.ID)
	require.Equal(t, "DeepSeek Main (Copy)", resp.Data.Name)
	require.Equal(t, service.StatusDisabled, resp.Data.Status)

	// Custom name
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/admin/channels/1/duplicate", bytes.NewBufferString(`{"name":"DeepSeek Night"}`))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	require.Contains(t, w2.Body.String(), `"name":"DeepSeek Night"`)

	// Missing channel -> 404
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/admin/channels/999/duplicate", bytes.NewBufferString(`{}`))
	req3.Header.Set("Content-Type", "application/json")
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	require.Equal(t, http.StatusNotFound, w3.Code)
}
