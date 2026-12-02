package service

import (
	"sort"
	"strings"
)

// UserGroupInflightLoad is the per-group slice of a user's in-flight requests.
// It is derived from the Redis snapshots the gateway already writes for the
// admin usage page, so no extra database query or new counter is needed.
type UserGroupInflightLoad struct {
	GroupID   int64    `json:"group_id"`
	GroupName string   `json:"group_name,omitempty"`
	Inflight  int      `json:"inflight"`
	Models    []string `json:"models,omitempty"`
}

// SummarizeUserGroupLoad groups in-flight snapshots by group and counts them.
// Rows without a group id are kept under group 0 so the caller can show
// "not selected yet" instead of silently dropping active work.
func SummarizeUserGroupLoad(rows []UsageInflightSnapshot) []UserGroupInflightLoad {
	if len(rows) == 0 {
		return []UserGroupInflightLoad{}
	}

	type accumulator struct {
		groupID   int64
		groupName string
		inflight  int
		models    map[string]struct{}
	}
	byGroup := make(map[int64]*accumulator, len(rows))
	for _, row := range rows {
		groupID := row.GroupID
		item := byGroup[groupID]
		if item == nil {
			item = &accumulator{groupID: groupID, models: make(map[string]struct{})}
			byGroup[groupID] = item
		}
		item.inflight++
		if item.groupName == "" {
			item.groupName = strings.TrimSpace(row.GroupName)
		}
		if model := strings.TrimSpace(row.Model); model != "" {
			item.models[model] = struct{}{}
		}
	}

	out := make([]UserGroupInflightLoad, 0, len(byGroup))
	for _, item := range byGroup {
		models := make([]string, 0, len(item.models))
		for model := range item.models {
			models = append(models, model)
		}
		sort.Strings(models)
		out = append(out, UserGroupInflightLoad{
			GroupID:   item.groupID,
			GroupName: item.groupName,
			Inflight:  item.inflight,
			Models:    models,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Inflight == out[j].Inflight {
			if out[i].GroupID == 0 {
				return false
			}
			if out[j].GroupID == 0 {
				return true
			}
			return out[i].GroupID < out[j].GroupID
		}
		return out[i].Inflight > out[j].Inflight
	})
	return out
}

// DefaultGroupTopUsersLimit is the default number of top concurrent users
// returned for the admin group concurrency hover popover.
const DefaultGroupTopUsersLimit = 5

// GroupUserInflightLoad is one user's in-flight request slice inside a group.
type GroupUserInflightLoad struct {
	UserID   int64    `json:"user_id"`
	Email    string   `json:"email,omitempty"`
	Inflight int      `json:"inflight"`
	Models   []string `json:"models,omitempty"`
}

// SummarizeGroupTopUsers aggregates a group's in-flight snapshots by user,
// returning up to limit users ordered by descending concurrency (ties broken by
// ascending user_id), plus the total distinct active user count and total
// in-flight request count across all users in rows.
func SummarizeGroupTopUsers(rows []UsageInflightSnapshot, limit int) ([]GroupUserInflightLoad, int, int) {
	if len(rows) == 0 {
		return []GroupUserInflightLoad{}, 0, 0
	}
	if limit <= 0 {
		limit = DefaultGroupTopUsersLimit
	}

	type accumulator struct {
		userID   int64
		email    string
		inflight int
		models   map[string]struct{}
	}
	byUser := make(map[int64]*accumulator, len(rows))
	totalInflight := 0
	for _, row := range rows {
		if row.UserID <= 0 {
			continue
		}
		item := byUser[row.UserID]
		if item == nil {
			item = &accumulator{userID: row.UserID, models: make(map[string]struct{})}
			byUser[row.UserID] = item
		}
		item.inflight++
		totalInflight++
		if item.email == "" {
			item.email = strings.TrimSpace(row.Email)
		}
		if model := strings.TrimSpace(row.Model); model != "" {
			item.models[model] = struct{}{}
		}
	}
	if len(byUser) == 0 {
		return []GroupUserInflightLoad{}, 0, 0
	}

	ranked := make([]*accumulator, 0, len(byUser))
	for _, item := range byUser {
		ranked = append(ranked, item)
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].inflight == ranked[j].inflight {
			return ranked[i].userID < ranked[j].userID
		}
		return ranked[i].inflight > ranked[j].inflight
	})

	activeUsers := len(ranked)
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}

	out := make([]GroupUserInflightLoad, 0, len(ranked))
	for _, item := range ranked {
		models := make([]string, 0, len(item.models))
		for model := range item.models {
			models = append(models, model)
		}
		sort.Strings(models)
		out = append(out, GroupUserInflightLoad{
			UserID:   item.userID,
			Email:    item.email,
			Inflight: item.inflight,
			Models:   models,
		})
	}
	return out, activeUsers, totalInflight
}
