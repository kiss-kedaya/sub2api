package admin

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupRequestsDecodeAutoPriorityByRateAndSkipPricingStepUp(t *testing.T) {
	var createExplicitTrue CreateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"g","platform":"openai","auto_priority_by_rate_enabled":true}`), &createExplicitTrue))
	require.True(t, createExplicitTrue.AutoPriorityByRateEnabled)

	var createOmitted CreateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"g","platform":"openai"}`), &createOmitted))
	require.False(t, createOmitted.AutoPriorityByRateEnabled)

	var updateExplicitTrue UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"auto_priority_by_rate_enabled":true}`), &updateExplicitTrue))
	require.NotNil(t, updateExplicitTrue.AutoPriorityByRateEnabled)
	require.True(t, *updateExplicitTrue.AutoPriorityByRateEnabled)

	var updateOmitted UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"renamed"}`), &updateOmitted))
	require.Nil(t, updateOmitted.AutoPriorityByRateEnabled)

	target := &service.Group{
		ID:                        7,
		Name:                      "OpenAI Main",
		Platform:                  service.PlatformOpenAI,
		RateMultiplier:            1.0,
		AutoPriorityByRateEnabled: false,
	}
	require.False(t, updateGroupRequestTouchesPricing(target, &updateExplicitTrue),
		"toggling auto_priority_by_rate_enabled alone must not trigger pricing step-up")
}
