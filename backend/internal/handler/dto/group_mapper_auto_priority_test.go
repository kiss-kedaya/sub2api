package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupMapperAutoPriorityByRateIsAdminOnly(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		group := &service.Group{ID: 23, Name: "auto-prio", AutoPriorityByRateEnabled: enabled}

		adminPayload, err := json.Marshal(GroupFromServiceAdmin(group))
		require.NoError(t, err)
		var admin map[string]any
		require.NoError(t, json.Unmarshal(adminPayload, &admin))
		require.Contains(t, admin, "auto_priority_by_rate_enabled")
		require.Equal(t, enabled, admin["auto_priority_by_rate_enabled"])

		userPayload, err := json.Marshal(GroupFromServiceForUser(group))
		require.NoError(t, err)
		require.NotContains(t, string(userPayload), "auto_priority_by_rate_enabled")
	}
}
