package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// profitControlJSONFields 是分组利润控制与内部调度策略字段，仅能出现在管理员 DTO 中。
var profitControlJSONFields = []string{
	"profit_control_enabled",
	"profit_min_margin",
	"profit_safety_buffer",
	"fallback_group_id",
	"fallback_group_id_on_invalid_request",
	"require_oauth_only",
	"require_privacy_set",
	"reasoning_effort_mappings",
}

func profitControlServiceGroup() *service.Group {
	fb1 := int64(11)
	fb2 := int64(12)
	return &service.Group{
		ID:                              7,
		Name:                            "profit-gated",
		Platform:                        service.PlatformAnthropic,
		RateMultiplier:                  2.0,
		Status:                          service.StatusActive,
		ProfitControlEnabled:            true,
		ProfitMinMargin:                 0.3,
		ProfitSafetyBuffer:              0.05,
		FallbackGroupID:                 &fb1,
		FallbackGroupIDOnInvalidRequest: &fb2,
		RequireOAuthOnly:                true,
		RequirePrivacySet:               true,
		ReasoningEffortMappings: []domain.ReasoningEffortMapping{
			{Model: "gpt-5", MatchType: "prefix", From: "high", To: "medium"},
		},
	}
}

func marshalToMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return out
}

// TestGroupFromServiceOmitsProfitControl 钉死普通用户侧的分组 DTO 不泄露利润控制配置。
func TestGroupFromServiceOmitsProfitControl(t *testing.T) {
	for name, got := range map[string]any{
		"GroupFromService":        GroupFromService(profitControlServiceGroup()),
		"GroupFromServiceShallow": GroupFromServiceShallow(profitControlServiceGroup()),
	} {
		fields := marshalToMap(t, got)
		for _, f := range profitControlJSONFields {
			if _, ok := fields[f]; ok {
				t.Errorf("%s: 普通用户 DTO 不得包含 %q", name, f)
			}
		}
		if _, ok := fields["rate_multiplier"]; !ok {
			t.Errorf("%s: 应仍返回 rate_multiplier", name)
		}
	}
}

// TestGroupFromServiceAdminIncludesProfitControl 钉死管理端仍能读写利润控制配置。
func TestGroupFromServiceAdminIncludesProfitControl(t *testing.T) {
	admin := GroupFromServiceAdmin(profitControlServiceGroup())
	if admin.ProfitControlEnabled != true || admin.ProfitMinMargin != 0.3 || admin.ProfitSafetyBuffer != 0.05 {
		t.Fatalf("管理员 DTO 未透传利润控制配置: %+v", admin)
	}
	fields := marshalToMap(t, admin)
	for _, f := range profitControlJSONFields {
		if _, ok := fields[f]; !ok {
			t.Errorf("管理员 DTO 应包含 %q", f)
		}
	}
}
