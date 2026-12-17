package admin

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupRequestsDecodeAutoPriorityByRateAndEnforceStepUpOnChange(t *testing.T) {
	var createExplicitTrue CreateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"g","platform":"openai","auto_priority_by_rate_enabled":true}`), &createExplicitTrue))
	require.True(t, createExplicitTrue.AutoPriorityByRateEnabled)
	require.True(t, createGroupRequestTouchesPricing(&createExplicitTrue),
		"enabling auto_priority_by_rate_enabled on create must require step-up")

	var createOmitted CreateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"g","platform":"openai"}`), &createOmitted))
	require.False(t, createOmitted.AutoPriorityByRateEnabled)
	require.False(t, createGroupRequestTouchesPricing(&createOmitted),
		"default false auto_priority_by_rate_enabled on create must not trigger step-up")

	var updateExplicitTrue UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"auto_priority_by_rate_enabled":true}`), &updateExplicitTrue))
	require.NotNil(t, updateExplicitTrue.AutoPriorityByRateEnabled)
	require.True(t, *updateExplicitTrue.AutoPriorityByRateEnabled)

	var updateExplicitFalse UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"auto_priority_by_rate_enabled":false}`), &updateExplicitFalse))
	require.NotNil(t, updateExplicitFalse.AutoPriorityByRateEnabled)
	require.False(t, *updateExplicitFalse.AutoPriorityByRateEnabled)

	var updateOmitted UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"renamed"}`), &updateOmitted))
	require.Nil(t, updateOmitted.AutoPriorityByRateEnabled)

	targetOff := &service.Group{
		ID:                        7,
		Name:                      "OpenAI Main",
		Platform:                  service.PlatformOpenAI,
		RateMultiplier:            1.0,
		AutoPriorityByRateEnabled: false,
	}
	require.True(t, updateGroupRequestTouchesPricing(targetOff, &updateExplicitTrue),
		"enabling auto_priority_by_rate_enabled (false -> true) must require step-up")
	require.False(t, updateGroupRequestTouchesPricing(targetOff, &updateExplicitFalse),
		"echoing unchanged auto_priority_by_rate_enabled=false must not trigger step-up")
	require.False(t, updateGroupRequestTouchesPricing(targetOff, &updateOmitted),
		"omitting auto_priority_by_rate_enabled on rename must not trigger step-up")

	targetOn := &service.Group{
		ID:                        8,
		Name:                      "OpenAI Auto",
		Platform:                  service.PlatformOpenAI,
		RateMultiplier:            1.0,
		AutoPriorityByRateEnabled: true,
	}
	require.True(t, updateGroupRequestTouchesPricing(targetOn, &updateExplicitFalse),
		"disabling auto_priority_by_rate_enabled (true -> false) must require step-up")
	require.False(t, updateGroupRequestTouchesPricing(targetOn, &updateExplicitTrue),
		"echoing unchanged auto_priority_by_rate_enabled=true must not trigger step-up")
}
