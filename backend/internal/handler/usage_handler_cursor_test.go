package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newUserUsageHandlerRouterWithRepo(repo service.UsageLogRepository) *gin.Engine {
	gin.SetMode(gin.TestMode)
	usageSvc := service.NewUsageService(repo, nil, nil, nil)
	handler := NewUsageHandler(usageSvc, nil, nil, nil)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		c.Next()
	})
	router.GET("/usage", handler.List)
	return router
}

type liveCursorUsageRepoStub struct {
	service.UsageLogRepository
	rows         []service.UsageLog
	onAfterQuery func(call int, repo *liveCursorUsageRepoStub)
	calls        int
	lastFilters  usagestats.UsageLogFilters
	lastParams   pagination.PaginationParams
}

func (r *liveCursorUsageRepoStub) ListWithFilters(_ context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	r.calls++
	r.lastFilters = filters
	r.lastParams = params

	if !filters.CursorMode {
		return r.rows, &pagination.PaginationResult{
			Total:    int64(len(r.rows)),
			Page:     params.Page,
			PageSize: params.PageSize,
			Pages:    1,
		}, nil
	}

	sortBy := params.SortBy
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)
	var maxID int64
	if filters.Cursor == nil {
		for _, row := range r.rows {
			if row.ID > maxID {
				maxID = row.ID
			}
		}
	} else {
		maxID = filters.Cursor.MaxID
	}

	effectiveModel := func(row service.UsageLog) string {
		if m := strings.TrimSpace(row.RequestedModel); m != "" {
			return m
		}
		return row.Model
	}

	filtered := make([]service.UsageLog, 0, len(r.rows))
	for _, row := range r.rows {
		if filters.UserID > 0 && row.UserID != filters.UserID {
			continue
		}
		if filters.TeamID != nil && *filters.TeamID > 0 {
			if row.TeamID == nil || *row.TeamID != *filters.TeamID {
				continue
			}
		} else if filters.PersonalOnly && row.TeamID != nil {
			continue
		}
		if row.ID > maxID {
			continue
		}
		if filters.Cursor != nil {
			switch sortBy {
			case "created_at":
				ct := filters.Cursor.CreatedAt.UTC()
				rt := row.CreatedAt.UTC()
				if sortOrder == "desc" {
					if rt.After(ct) || (rt.Equal(ct) && row.ID >= filters.Cursor.ID) {
						continue
					}
				} else {
					if rt.Before(ct) || (rt.Equal(ct) && row.ID <= filters.Cursor.ID) {
						continue
					}
				}
			case "model":
				cm := *filters.Cursor.Model
				rm := effectiveModel(row)
				if sortOrder == "desc" {
					if rm > cm || (rm == cm && row.ID >= filters.Cursor.ID) {
						continue
					}
				} else {
					if rm < cm || (rm == cm && row.ID <= filters.Cursor.ID) {
						continue
					}
				}
			}
		}
		filtered = append(filtered, row)
	}

	sort.Slice(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		switch sortBy {
		case "model":
			am, bm := effectiveModel(a), effectiveModel(b)
			if am != bm {
				if sortOrder == "asc" {
					return am < bm
				}
				return am > bm
			}
		default:
			if !a.CreatedAt.Equal(b.CreatedAt) {
				if sortOrder == "asc" {
					return a.CreatedAt.Before(b.CreatedAt)
				}
				return a.CreatedAt.After(b.CreatedAt)
			}
		}
		if sortOrder == "asc" {
			return a.ID < b.ID
		}
		return a.ID > b.ID
	})

	limit := params.Limit()
	hasMore := len(filtered) > limit
	if hasMore {
		filtered = filtered[:limit]
	}
	nextCursor := ""
	if hasMore && len(filtered) > 0 {
		last := filtered[len(filtered)-1]
		c := usagestats.UsageLogCursor{
			SortBy:    sortBy,
			SortOrder: sortOrder,
			ID:        last.ID,
			MaxID:     maxID,
		}
		if sortBy == "model" {
			m := effectiveModel(last)
			c.Model = &m
		} else {
			t := last.CreatedAt.UTC()
			c.CreatedAt = &t
		}
		nextCursor = usagestats.EncodeUsageLogCursor(c)
	}

	if r.onAfterQuery != nil {
		r.onAfterQuery(r.calls, r)
	}

	return filtered, &pagination.PaginationResult{
		Page:       1,
		PageSize:   limit,
		HasMore:    hasMore,
		NextCursor: nextCursor,
	}, nil
}

func TestUserUsageListCursorMode_Validation(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)
	ts := time.Date(2026, 12, 1, 11, 5, 27, 0, time.UTC)
	validDescCursor := usagestats.EncodeUsageLogCursor(usagestats.UsageLogCursor{
		SortBy:    "created_at",
		SortOrder: "desc",
		ID:        10,
		CreatedAt: &ts,
		MaxID:     20,
	})

	badPaths := []struct {
		name string
		path string
	}{
		{"invalid cursor_mode bool", "/usage?cursor_mode=banana"},
		{"cursor with cursor_mode=false", "/usage?cursor_mode=false&cursor=" + url.QueryEscape(validDescCursor)},
		{"cursor_mode with page=2", "/usage?cursor_mode=true&page=2"},
		{"cursor with page=2", "/usage?page=2&cursor=" + url.QueryEscape(validDescCursor)},
		{"cursor_mode with inflight_only", "/usage?cursor_mode=true&inflight_only=true"},
		{"malformed cursor", "/usage?cursor_mode=true&cursor=bad-cursor"},
		{"cursor sort_by mismatch", "/usage?sort_by=model&cursor=" + url.QueryEscape(validDescCursor)},
		{"cursor sort_order mismatch", "/usage?sort_order=asc&cursor=" + url.QueryEscape(validDescCursor)},
	}

	for _, tc := range badPaths {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			require.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}

	t.Run("defensive repo ErrInvalidUsageLogCursor maps to 400 not 500", func(t *testing.T) {
		errRepo := &errCursorUsageRepo{err: usagestats.ErrInvalidUsageLogCursor}
		errRouter := newUserUsageHandlerRouterWithRepo(errRepo)
		rec := httptest.NewRecorder()
		errRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/usage?cursor_mode=true", nil))
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

type errCursorUsageRepo struct {
	service.UsageLogRepository
	err error
}

func (r *errCursorUsageRepo) ListWithFilters(context.Context, pagination.PaginationParams, usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, r.err
}

func TestUserUsageListCursorMode_StableUnderLiveInsertsAllSortOrders(t *testing.T) {
	baseTime := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)

	cases := []struct {
		name      string
		sortBy    string
		sortOrder string
		wantIDs   []int64
	}{
		{"created_at desc", "created_at", "desc", []int64{5, 4, 3, 2, 1}},
		{"created_at asc", "created_at", "asc", []int64{1, 2, 3, 4, 5}},
		{"model asc", "model", "asc", []int64{2, 4, 1, 3, 5}},
		{"model desc", "model", "desc", []int64{5, 3, 1, 4, 2}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &liveCursorUsageRepoStub{
				rows: []service.UsageLog{
					{ID: 1, UserID: 42, Model: "claude-4", RequestedModel: "claude-4", CreatedAt: baseTime.Add(1 * time.Second)},
					{ID: 2, UserID: 42, Model: "alpha-1", RequestedModel: "alpha-1", CreatedAt: baseTime.Add(2 * time.Second)},
					{ID: 3, UserID: 42, Model: "claude-4", RequestedModel: "claude-4", CreatedAt: baseTime.Add(3 * time.Second)},
					{ID: 4, UserID: 42, Model: "alpha-1", RequestedModel: "alpha-1", CreatedAt: baseTime.Add(4 * time.Second)},
					{ID: 5, UserID: 42, Model: "zeta-9", RequestedModel: "zeta-9", CreatedAt: baseTime.Add(5 * time.Second)},
					// Another user's row must never leak through cursor traversal.
					{ID: 6, UserID: 99, Model: "alpha-1", RequestedModel: "alpha-1", CreatedAt: baseTime.Add(6 * time.Second)},
				},
				onAfterQuery: func(call int, r *liveCursorUsageRepoStub) {
					// Simulate continuous live traffic arriving after every page fetch.
					nextID := int64(100 + call)
					r.rows = append(r.rows, service.UsageLog{
						ID:             nextID,
						UserID:         42,
						Model:          "alpha-0",
						RequestedModel: "alpha-0",
						CreatedAt:      baseTime.Add(time.Duration(10+call) * time.Second),
					})
				},
			}
			router := newUserUsageHandlerRouterWithRepo(repo)

			var collected []int64
			cursor := ""
			for step := 0; step < 10; step++ {
				q := url.Values{}
				q.Set("cursor_mode", "true")
				q.Set("page_size", "2")
				q.Set("sort_by", tc.sortBy)
				q.Set("sort_order", tc.sortOrder)
				if cursor == "" {
					q.Set("page", "1")
				} else {
					q.Set("cursor", cursor)
				}

				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/usage?"+q.Encode(), nil))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

				var env struct {
					Code int `json:"code"`
					Data struct {
						Items []struct {
							ID int64 `json:"id"`
						} `json:"items"`
						PageSize   int    `json:"page_size"`
						HasMore    bool   `json:"has_more"`
						NextCursor string `json:"next_cursor"`
						Total      *int64 `json:"total"`
					} `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
				require.Equal(t, 0, env.Code)
				require.Nil(t, env.Data.Total, "cursor mode must omit cached/bounded total")
				require.Equal(t, 2, env.Data.PageSize)
				for _, item := range env.Data.Items {
					collected = append(collected, item.ID)
				}
				if !env.Data.HasMore {
					require.Empty(t, env.Data.NextCursor)
					break
				}
				require.NotEmpty(t, env.Data.NextCursor)
				cursor = env.Data.NextCursor
			}

			require.Equal(t, tc.wantIDs, collected)
		})
	}
}

type cursorTestInflightStore struct {
	rows []service.UsageInflightSnapshot
}

func (s *cursorTestInflightStore) Save(context.Context, service.UsageInflightSnapshot) error {
	return nil
}
func (s *cursorTestInflightStore) Delete(context.Context, int64, string) error { return nil }
func (s *cursorTestInflightStore) ListUser(context.Context, int64) ([]service.UsageInflightSnapshot, error) {
	return s.rows, nil
}
func (s *cursorTestInflightStore) ListAll(context.Context) ([]service.UsageInflightSnapshot, error) {
	return s.rows, nil
}

func TestUserUsageListCursorMode_ImplicitCursorAndNoInflightPrepend(t *testing.T) {
	ts := time.Date(2026, 12, 1, 11, 5, 27, 0, time.UTC)
	repo := &liveCursorUsageRepoStub{
		rows: []service.UsageLog{
			{ID: 10, UserID: 42, APIKeyID: 7, RequestID: "req-done", Model: "gpt-5.4", CreatedAt: ts},
		},
	}
	service.SetUsageInflightStore(&cursorTestInflightStore{
		rows: []service.UsageInflightSnapshot{
			{UserID: 42, APIKeyID: 7, RequestID: "req-live", Model: "gpt-5.4", StartedAt: ts},
		},
	})
	t.Cleanup(func() { service.SetUsageInflightStore(nil) })
	router := newUserUsageHandlerRouterWithRepo(repo)

	// Cursor mode never prepends in-flight rows even when include_inflight=true or request_id is set.
	recCursor := httptest.NewRecorder()
	router.ServeHTTP(recCursor, httptest.NewRequest(http.MethodGet, "/usage?cursor_mode=true&include_inflight=true&page_size=10", nil))
	require.Equal(t, http.StatusOK, recCursor.Code)
	var cursorEnv struct {
		Data struct {
			Items []struct {
				ID       int64 `json:"id"`
				Inflight bool  `json:"inflight"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recCursor.Body.Bytes(), &cursorEnv))
	require.Len(t, cursorEnv.Data.Items, 1)
	require.False(t, cursorEnv.Data.Items[0].Inflight)
	require.Equal(t, int64(10), cursorEnv.Data.Items[0].ID)

	// Implicit cursor_mode when cursor is supplied directly.
	cursor := usagestats.EncodeUsageLogCursor(usagestats.UsageLogCursor{
		SortBy:    "created_at",
		SortOrder: "desc",
		ID:        11,
		CreatedAt: &ts,
		MaxID:     20,
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/usage?page_size=10&cursor="+url.QueryEscape(cursor), nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, repo.lastFilters.CursorMode)
	require.NotNil(t, repo.lastFilters.Cursor)
	require.Equal(t, int64(11), repo.lastFilters.Cursor.ID)
	require.Equal(t, 10, repo.lastParams.PageSize)

	// Regular paginated mode without cursor_mode keeps classic PaginatedData fields and prepends inflight.
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/usage?page=1&page_size=10&include_inflight=true", nil))
	require.Equal(t, http.StatusOK, rec2.Code)
	require.False(t, repo.lastFilters.CursorMode)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &raw))
	data, ok := raw["data"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, data, "total")
	require.Contains(t, data, "pages")
	require.NotContains(t, data, "has_more")
	require.NotContains(t, data, "next_cursor")
	items, ok := data["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 2)
}
