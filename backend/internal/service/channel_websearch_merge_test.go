package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMergeWebSearchEmulationDimensions_MissingDimensionsInherited(t *testing.T) {
	existing := map[string]any{
		featureKeyWebSearchEmulation: map[string]any{"openai": true, "command_code": true},
	}
	incoming := map[string]any{
		featureKeyWebSearchEmulation: map[string]any{"anthropic": false},
	}
	merged := mergeWebSearchEmulationDimensions(existing, incoming)

	dims, ok := merged[featureKeyWebSearchEmulation].(map[string]any)
	require.True(t, ok)
	require.Equal(t, false, dims["anthropic"])
	require.Equal(t, true, dims["openai"])
	require.Equal(t, true, dims["command_code"])
}

func TestMergeWebSearchEmulationDimensions_RequestValueWins(t *testing.T) {
	existing := map[string]any{
		featureKeyWebSearchEmulation: map[string]any{"openai": true},
	}
	incoming := map[string]any{
		featureKeyWebSearchEmulation: map[string]any{"openai": false},
	}
	merged := mergeWebSearchEmulationDimensions(existing, incoming)

	dims, ok := merged[featureKeyWebSearchEmulation].(map[string]any)
	require.True(t, ok)
	require.Equal(t, false, dims["openai"])
}

func TestMergeWebSearchEmulationDimensions_KeyAbsentInheritsWholeKey(t *testing.T) {
	existing := map[string]any{
		featureKeyWebSearchEmulation: map[string]any{"openai": true},
		"bedrock_cc_compat":          map[string]any{"anthropic": true},
	}
	incoming := map[string]any{"other": 2}
	merged := mergeWebSearchEmulationDimensions(existing, incoming)

	dims, ok := merged[featureKeyWebSearchEmulation].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, dims["openai"])
	require.Equal(t, 2, merged["other"])

	dims["openai"] = false
	existingDims, ok := existing[featureKeyWebSearchEmulation].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, existingDims["openai"])
}

func TestMergeWebSearchEmulationDimensions_EmptyOrNilClears(t *testing.T) {
	existing := map[string]any{
		featureKeyWebSearchEmulation: map[string]any{"openai": true},
	}
	merged := mergeWebSearchEmulationDimensions(existing, map[string]any{
		featureKeyWebSearchEmulation: map[string]any{},
	})
	dims, ok := merged[featureKeyWebSearchEmulation].(map[string]any)
	require.True(t, ok)
	require.Empty(t, dims)

	clearedNil := mergeWebSearchEmulationDimensions(existing, map[string]any{
		featureKeyWebSearchEmulation: nil,
	})
	require.Nil(t, clearedNil[featureKeyWebSearchEmulation])
	require.Nil(t, mergeWebSearchEmulationDimensions(existing, nil))
}

func TestChannelService_ApplyUpdateInputMergesWebSearchEmulationDimensions(t *testing.T) {
	svc := &ChannelService{}
	channel := &Channel{
		FeaturesConfig: map[string]any{
			featureKeyWebSearchEmulation: map[string]any{"anthropic": false, "openai": true, "command_code": true},
			"bedrock_cc_compat":          map[string]any{"anthropic": true},
		},
	}

	require.NoError(t, svc.applyUpdateInputForScope(context.Background(), channel, &UpdateChannelInput{
		FeaturesConfig: map[string]any{
			featureKeyWebSearchEmulation: map[string]any{"anthropic": true},
			"bedrock_cc_compat":          map[string]any{"anthropic": false},
		},
	}, nil))

	dims, ok := channel.FeaturesConfig[featureKeyWebSearchEmulation].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, dims["anthropic"])
	require.Equal(t, true, dims["openai"])
	require.Equal(t, true, dims["command_code"])

	bedrock, ok := channel.FeaturesConfig["bedrock_cc_compat"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, false, bedrock["anthropic"])
}

func TestChannelService_ApplyUpdateInputInheritsWhenAbsent(t *testing.T) {
	svc := &ChannelService{}
	channel := &Channel{
		FeaturesConfig: map[string]any{
			featureKeyWebSearchEmulation: map[string]any{"openai": true, "command_code": true},
		},
	}

	require.NoError(t, svc.applyUpdateInputForScope(context.Background(), channel, &UpdateChannelInput{
		FeaturesConfig: map[string]any{"other": 1},
	}, nil))

	dims, ok := channel.FeaturesConfig[featureKeyWebSearchEmulation].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, dims["openai"])
	require.Equal(t, true, dims["command_code"])
}
