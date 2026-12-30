package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func unmarshalSubsiteDisplayPreferenceSlices(platformRaw, groupRaw []byte) ([]string, []int64) {
	var platforms []string
	if len(platformRaw) > 0 {
		_ = json.Unmarshal(platformRaw, &platforms)
	}
	var groups []int64
	if len(groupRaw) > 0 {
		_ = json.Unmarshal(groupRaw, &groups)
	}
	return service.NormalizeSubsiteAPIKeyPlatformOrderForRead(platforms),
		service.NormalizeSubsiteChannelStatusGroupOrderForRead(groups)
}

func (r *subsiteRepository) UpdateSubsiteDisplayPreferences(
	ctx context.Context,
	id int64,
	input service.SubsiteDisplayPreferencesUpdateInput,
) (*service.Subsite, error) {
	if r == nil || r.db == nil || id <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	sets := []string{"updated_at = NOW()"}
	args := []any{}
	add := func(col string, expr string, val any) {
		args = append(args, val)
		sets = append(sets, fmt.Sprintf("%s = %s", col, fmt.Sprintf(expr, len(args))))
	}
	if input.APIKeyPlatformOrder != nil {
		normalized := *input.APIKeyPlatformOrder
		if normalized == nil {
			normalized = []string{}
		}
		raw, err := json.Marshal(normalized)
		if err != nil {
			return nil, fmt.Errorf("marshal api_key_platform_order: %w", err)
		}
		add("api_key_platform_order", "$%d::jsonb", string(raw))
	}
	if input.ChannelStatusGroupOrder != nil {
		normalized := *input.ChannelStatusGroupOrder
		if normalized == nil {
			normalized = []int64{}
		}
		raw, err := json.Marshal(normalized)
		if err != nil {
			return nil, fmt.Errorf("marshal channel_status_group_order: %w", err)
		}
		add("channel_status_group_order", "$%d::jsonb", string(raw))
	}
	if input.DefaultSmartRoutingEnabled != nil {
		add("default_smart_routing_enabled", "$%d", *input.DefaultSmartRoutingEnabled)
	}

	args = append(args, id)
	res, err := r.db.ExecContext(ctx,
		fmt.Sprintf(`UPDATE subsites SET %s WHERE id = $%d`, strings.Join(sets, ", "), len(args)),
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("update subsite display preferences: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, service.ErrSubsiteNotFound
	}
	return r.GetSubsiteByID(ctx, id)
}
