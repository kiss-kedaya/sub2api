package config

import (
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestLoadVideoBridgeAudioDefaults(t *testing.T) {
	resetViperWithJWTSecret(t)

	cfg, err := Load()
	require.NoError(t, err)
	require.True(t, cfg.Gateway.VideoBridgeDropAudioOnUnsupported)
	require.False(t, cfg.Gateway.VideoBridgeDisableAudio)
	require.False(t, cfg.Gateway.VideoBridgeStageFirst)
}

func TestLoadVideoBridgeAudioFromEnvironment(t *testing.T) {
	resetViperWithJWTSecret(t)
	t.Setenv("GATEWAY_VIDEO_BRIDGE_DROP_AUDIO_ON_UNSUPPORTED", "false")
	t.Setenv("GATEWAY_VIDEO_BRIDGE_DISABLE_AUDIO", "true")
	t.Setenv("GATEWAY_VIDEO_BRIDGE_STAGE_FIRST", "true")

	cfg, err := Load()
	require.NoError(t, err)
	require.False(t, cfg.Gateway.VideoBridgeDropAudioOnUnsupported)
	require.True(t, cfg.Gateway.VideoBridgeDisableAudio)
	require.True(t, cfg.Gateway.VideoBridgeStageFirst)
}

func TestLoadVideoBridgeAudioFromYAML(t *testing.T) {
	resetViperWithJWTSecret(t)
	viper.Set("gateway.video_bridge_drop_audio_on_unsupported", false)
	viper.Set("gateway.video_bridge_disable_audio", true)
	viper.Set("gateway.video_bridge_stage_first", true)

	cfg, err := Load()
	require.NoError(t, err)
	require.False(t, cfg.Gateway.VideoBridgeDropAudioOnUnsupported)
	require.True(t, cfg.Gateway.VideoBridgeDisableAudio)
	require.True(t, cfg.Gateway.VideoBridgeStageFirst)
}
