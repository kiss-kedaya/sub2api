//go:build unit

package openaivideo

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildFFmpegArgsWithOptionsOmitsAudioWhenDisabled(t *testing.T) {
	probe := VideoProbeInfo{
		DurationSec:      30,
		VideoDurationSec: 30,
		Width:            1280,
		Height:           720,
		AvgFPS:           30,
		VideoCodec:       "h264",
		VideoStreamIndex: 0,
		HasAudio:         true,
		AudioCodec:       "aac",
		AudioStreamIndex: 1,
		AudioDurationSec: 30,
	}

	withAudio, _ := BuildFFmpegArgsWithOptions("/work/in.mp4", "/work", probe, true)
	require.Contains(t, strings.Join(withAudio, " "), "audio.mp3")
	require.Contains(t, strings.Join(withAudio, " "), "libmp3lame")

	noAudio, _ := BuildFFmpegArgsWithOptions("/work/in.mp4", "/work", probe, false)
	require.NotContains(t, strings.Join(noAudio, " "), "audio.mp3")
	require.NotContains(t, strings.Join(noAudio, " "), "libmp3lame")
}

func TestExtractFromStreamWithOptionsCacheIsolationAndReuse(t *testing.T) {
	mp4 := buildMinimalValidBridgeMP4()
	var ffmpegCalls atomic.Int32
	var sawAudioArg atomic.Int32

	bridge := NewFFmpegBridge(FFmpegBridgeConfig{
		FFmpegPath:            "/usr/bin/ffmpeg",
		FFprobePath:           "/usr/bin/ffprobe",
		TempDir:               t.TempDir(),
		MaxConcurrency:        2,
		DisableBwrap:          true,
		DisableResourceLimits: true,
		DisableOrphanSweeper:  true,
		SkipStartupProbe:      true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			joined := strings.Join(cmd.Args, " ")
			if strings.Contains(joined, "ffprobe") {
				_, _ = cmd.Stdout.Write([]byte(`{
					"format":{"duration":"20.0","nb_streams":2},
					"streams":[
						{"index":0,"codec_type":"video","codec_name":"h264","width":640,"height":360,"avg_frame_rate":"24/1","duration":"20.0"},
						{"index":1,"codec_type":"audio","codec_name":"aac","duration":"20.0"}
					]
				}`))
				return nil
			}
			ffmpegCalls.Add(1)
			jobDir := cmd.Dir
			require.NoError(t, os.WriteFile(filepath.Join(jobDir, "frame_01.jpg"), []byte{0xFF, 0xD8, 0xFF, 0xD9}, 0o600))
			if strings.Contains(joined, "audio.mp3") {
				sawAudioArg.Add(1)
				require.NoError(t, os.WriteFile(filepath.Join(jobDir, "audio.mp3"), []byte("ID3fake-mp3"), 0o600))
			}
			return nil
		},
	})
	defer func() { _ = bridge.Close() }()

	streamFn := func(_ context.Context, w io.Writer) error {
		_, err := w.Write(mp4)
		return err
	}

	// 1. Frames-only extraction runs without audio.mp3 and caches under :noaudio.
	resNoAudio, err := bridge.ExtractFromStreamWithOptions(context.Background(), "tenant:file1:sha", int64(len(mp4)), streamFn, false)
	require.NoError(t, err)
	require.True(t, resNoAudio.Probe.HasAudio)
	require.False(t, resNoAudio.HasAudio)
	require.Empty(t, resNoAudio.AudioMP3)
	require.Len(t, resNoAudio.Frames, 1)
	require.Equal(t, int32(1), ffmpegCalls.Load())
	require.Equal(t, int32(0), sawAudioArg.Load())

	// 2. Subsequent full-audio request is NOT poisoned by :noaudio cache and extracts audio cleanly.
	resFull, err := bridge.ExtractFromStreamWithOptions(context.Background(), "tenant:file1:sha", int64(len(mp4)), streamFn, true)
	require.NoError(t, err)
	require.True(t, resFull.HasAudio)
	require.NotEmpty(t, resFull.AudioMP3)
	require.Equal(t, int32(2), ffmpegCalls.Load())
	require.Equal(t, int32(1), sawAudioArg.Load())

	// 3. Subsequent frames-only request reuses cached full frames with ZERO extra FFmpeg calls.
	resReused, err := bridge.ExtractFromStreamWithOptions(context.Background(), "tenant:file1:sha", int64(len(mp4)), streamFn, false)
	require.NoError(t, err)
	require.True(t, resReused.Probe.HasAudio)
	require.False(t, resReused.HasAudio)
	require.Empty(t, resReused.AudioMP3)
	require.Len(t, resReused.Frames, 1)
	require.Equal(t, int32(2), ffmpegCalls.Load(), "frames-only must reuse cached full artifact frames without re-running FFmpeg")
}
