//go:build unit

package handler

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSubsiteChannelToResponse_ProjectsOnlyWhitelistedFeaturesConfigKey(t *testing.T) {
	ch := &service.Channel{
		ID:     12,
		Name:   "sub-self-op",
		Status: service.StatusActive,
		FeaturesConfig: map[string]any{
			"auto_sync_group_models_pricing": true,
			"web_search_emulation":           map[string]any{"anthropic": true},
			"bedrock_cc_compat":              true,
			"expose_response_model":          true,
		},
	}
	resp := subsiteChannelToResponse(ch)
	require.NotNil(t, resp)
	require.Equal(t, map[string]any{"auto_sync_group_models_pricing": true}, resp.FeaturesConfig)

	chOff := &service.Channel{
		ID:     13,
		Name:   "sub-self-op-off",
		Status: service.StatusActive,
		FeaturesConfig: map[string]any{
			"bedrock_cc_compat": true,
		},
	}
	respOff := subsiteChannelToResponse(chOff)
	require.NotNil(t, respOff)
	require.Nil(t, respOff.FeaturesConfig)
}
