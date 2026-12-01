//go:build integration

package repository

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
)

func (s *UsageLogRepoSuite) TestListWithFilters_SortByModelAsc() {
	user := mustCreateUser(s.T(), s.client, &service.User{Email: "usage-sort@example.com"})
	apiKey := mustCreateApiKey(s.T(), s.client, &service.APIKey{UserID: user.ID, Key: "sk-usage-sort", Name: "k"})
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "usage-sort-account"})

	first := &service.UsageLog{
		UserID:         user.ID,
		APIKeyID:       apiKey.ID,
		AccountID:      account.ID,
		RequestID:      uuid.New().String(),
		Model:          "z-model",
		RequestedModel: "z-model",
		InputTokens:    10,
		OutputTokens:   20,
		TotalCost:      0.5,
		ActualCost:     0.5,
		CreatedAt:      time.Now(),
	}
	_, err := s.repo.Create(s.ctx, first)
	s.Require().NoError(err)

	second := &service.UsageLog{
		UserID:         user.ID,
		APIKeyID:       apiKey.ID,
		AccountID:      account.ID,
		RequestID:      uuid.New().String(),
		Model:          "a-model",
		RequestedModel: "a-model",
		InputTokens:    10,
		OutputTokens:   20,
		TotalCost:      0.5,
		ActualCost:     0.5,
		CreatedAt:      time.Now().Add(time.Second),
	}
	_, err = s.repo.Create(s.ctx, second)
	s.Require().NoError(err)

	logs, _, err := s.repo.ListWithFilters(s.ctx, pagination.PaginationParams{
		Page:      1,
		PageSize:  10,
		SortBy:    "model",
		SortOrder: "asc",
	}, usagestats.UsageLogFilters{UserID: user.ID})
	s.Require().NoError(err)
	s.Require().Len(logs, 2)
	s.Require().Equal("a-model", logs[0].RequestedModel)
	s.Require().Equal("z-model", logs[1].RequestedModel)
}

func (s *UsageLogRepoSuite) TestListWithFilters_CursorModeStableUnderLiveInserts() {
	user := mustCreateUser(s.T(), s.client, &service.User{Email: "usage-cursor@example.com"})
	apiKey := mustCreateApiKey(s.T(), s.client, &service.APIKey{UserID: user.ID, Key: "test-key-cursor-pg", Name: "cursor-k"})
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "usage-cursor-account"})
	base := time.Now().UTC().Truncate(time.Microsecond)

	seed := []struct {
		model          string
		requestedModel string
		createdAt      time.Time
	}{
		{"upstream-a", "  alpha-1  ", base.Add(1 * time.Second)},
		{"  beta-2  ", "  beta-2  ", base.Add(2 * time.Second)},
		{"gamma-3", "gamma-3", base.Add(2 * time.Second)}, // same microsecond tie as beta-2
		{"delta-4", "\t", base.Add(3 * time.Second)},      // tab preserved by PostgreSQL BTRIM
		{"zeta-9", "", base.Add(4 * time.Second)},
	}
	wantIDSet := make(map[int64]bool, len(seed))
	for _, row := range seed {
		u := &service.UsageLog{
			UserID:         user.ID,
			APIKeyID:       apiKey.ID,
			AccountID:      account.ID,
			RequestID:      uuid.New().String(),
			Model:          row.model,
			RequestedModel: row.requestedModel,
			InputTokens:    10,
			OutputTokens:   20,
			TotalCost:      0.5,
			ActualCost:     0.5,
			CreatedAt:      row.createdAt,
		}
		_, err := s.repo.Create(s.ctx, u)
		s.Require().NoError(err)
		wantIDSet[u.ID] = true
	}

	for _, tc := range []struct {
		sortBy    string
		sortOrder string
	}{
		{"created_at", "desc"},
		{"created_at", "asc"},
		{"model", "desc"},
		{"model", "asc"},
	} {
		seen := make(map[int64]bool)
		var cursor *usagestats.UsageLogCursor
		for step := 0; step < 20; step++ {
			logs, res, err := s.repo.ListWithFilters(s.ctx, pagination.PaginationParams{
				Page:      1,
				PageSize:  2,
				SortBy:    tc.sortBy,
				SortOrder: tc.sortOrder,
			}, usagestats.UsageLogFilters{
				UserID:     user.ID,
				CursorMode: true,
				Cursor:     cursor,
			})
			s.Require().NoError(err)
			for _, row := range logs {
				s.Require().False(seen[row.ID], "duplicate id=%d for %s %s", row.ID, tc.sortBy, tc.sortOrder)
				seen[row.ID] = true
			}
			if step == 0 {
				live := &service.UsageLog{
					UserID:         user.ID,
					APIKeyID:       apiKey.ID,
					AccountID:      account.ID,
					RequestID:      uuid.New().String(),
					Model:          "live-model",
					RequestedModel: "live-model",
					InputTokens:    1,
					OutputTokens:   1,
					TotalCost:      0.1,
					ActualCost:     0.1,
					CreatedAt:      base.Add(10 * time.Second),
				}
				_, err = s.repo.Create(s.ctx, live)
				s.Require().NoError(err)
			}
			if !res.HasMore {
				s.Require().Empty(res.NextCursor)
				break
			}
			cursor, err = usagestats.ParseUsageLogCursor(res.NextCursor, tc.sortBy, tc.sortOrder)
			s.Require().NoError(err)
		}
		for id := range wantIDSet {
			s.Require().True(seen[id], "missing seeded id=%d for %s %s", id, tc.sortBy, tc.sortOrder)
		}
	}
}
