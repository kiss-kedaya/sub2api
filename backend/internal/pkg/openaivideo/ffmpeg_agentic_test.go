//go:build unit

package openaivideo

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func makeAgenticTestMP4() []byte {
	makeBox := func(t string, payload []byte) []byte {
		out := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
		copy(out[4:8], []byte(t))
		copy(out[8:], payload)
		return out
	}
	ftyp := makeBox("ftyp", append([]byte("isom\x00\x00\x02\x00"), []byte("isommp41")...))
	hdlrPayload := make([]byte, 24)
	copy(hdlrPayload[8:12], []byte("vide"))
	hdlr := makeBox("hdlr", hdlrPayload)
	urlEntry := makeBox("url ", []byte{0, 0, 0, 1})
	drefPayload := make([]byte, 8)
	binary.BigEndian.PutUint32(drefPayload[4:8], 1)
	drefPayload = append(drefPayload, urlEntry...)
	minf := makeBox("minf", makeBox("dinf", makeBox("dref", drefPayload)))
	moov := makeBox("moov", makeBox("trak", makeBox("mdia", append(hdlr, minf...))))
	mdat := makeBox("mdat", []byte("0123456789abcdef"))

	var buf bytes.Buffer
	_, _ = buf.Write(ftyp)
	_, _ = buf.Write(moov)
	_, _ = buf.Write(mdat)
	return buf.Bytes()
}

func TestValidateSegmentRangeAndRejectsInvalidBounds(t *testing.T) {
	meta := VideoProbeInfo{
		DurationSec:      240,
		Width:            1920,
		Height:           1080,
		AvgFPS:           30,
		VideoStreamIndex: 0,
		HasAudio:         true,
		AudioStreamIndex: 1,
		AudioDurationSec: 240,
	}

	// Valid frames+audio with auto fps (fps==0)
	frames, effFPS, err := ValidateSegmentRange(meta, 10, 40, 0, true, true)
	require.NoError(t, err)
	require.Equal(t, AgenticMaxSegmentFrames, frames)
	require.InDelta(t, float64(AgenticMaxSegmentFrames)/30.0, effFPS, 1e-6)

	// Valid explicit fps within <=12 frames
	frames, effFPS, err = ValidateSegmentRange(meta, 5, 10, 2, true, false)
	require.NoError(t, err)
	require.Equal(t, 10, frames)
	require.InDelta(t, 2.0, effFPS, 1e-6)

	// High fps on wide window clamps smoothly to 12 frames
	frames, effFPS, err = ValidateSegmentRange(meta, 0, 60, 2, true, true)
	require.NoError(t, err)
	require.Equal(t, AgenticMaxSegmentFrames, frames)
	require.InDelta(t, 12.0/60.0, effFPS, 1e-6)

	// Invalid ranges MUST fail with ErrInvalidVideoSegmentRange
	badCases := []struct {
		name       string
		start, end float64
		fps        float64
		wantF      bool
		wantA      bool
		probe      VideoProbeInfo
	}{
		{"negative start", -1, 10, 1, true, false, meta},
		{"start equals end", 10, 10, 1, true, false, meta},
		{"start greater than end", 20, 10, 1, true, false, meta},
		{"end exceeds duration", 200, 240.5, 1, true, false, meta},
		{"NaN start", math.NaN(), 10, 1, true, false, meta},
		{"Inf end", 0, math.Inf(1), 1, true, false, meta},
		{"negative fps", 0, 10, -0.5, true, false, meta},
		{"fps too high", 0, 10, 100, true, false, meta},
		{"no modalities", 0, 10, 1, false, false, meta},
		{"audio only on silent video", 0, 10, 0, false, true, VideoProbeInfo{DurationSec: 120, HasAudio: false}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ValidateSegmentRange(tc.probe, tc.start, tc.end, tc.fps, tc.wantF, tc.wantA)
			require.ErrorIs(t, err, ErrInvalidVideoSegmentRange)
		})
	}
}

func TestExtractSegmentSandboxHardeningAndCaps(t *testing.T) {
	t.Setenv("SUB2API_TEST_SECRET_TOKEN", "must-never-leak-into-ffmpeg")

	jpg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0x42}, 64)...)
	jpg = append(jpg, 0xFF, 0xD9)

	var (
		mu       sync.Mutex
		seenCmds []*exec.Cmd
	)

	probeJSON := `{"format":{"duration":"240.0","nb_streams":2},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1920,"height":1080,"avg_frame_rate":"30/1"},{"index":1,"codec_type":"audio","codec_name":"aac","duration":"240.0"}]}`

	bridge := NewFFmpegBridge(FFmpegBridgeConfig{
		FFmpegPath:                   "/usr/bin/ffmpeg",
		FFprobePath:                  "/usr/bin/ffprobe",
		BwrapPath:                    "/usr/bin/bwrap",
		NicePath:                     "/usr/bin/nice",
		PrlimitPath:                  "/usr/bin/prlimit",
		MaxAddressSpaceBytes:         DefaultMaxAddressSpaceBytes,
		TempDir:                      t.TempDir(),
		MaxConcurrency:               1,
		SkipStartupProbe:             true,
		ForceBwrapAvailable:          true,
		ForceResourceLimitsAvailable: true,
		DisableOrphanSweeper:         true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			mu.Lock()
			seenCmds = append(seenCmds, cmd)
			mu.Unlock()
			joined := strings.Join(cmd.Args, " ")
			if strings.Contains(joined, "/usr/bin/ffprobe") {
				_, _ = cmd.Stdout.Write([]byte(probeJSON))
				return nil
			}
			// Locate the seg-* output path from the final frame_%02d.jpg / audio.mp3 args.
			var segDir string
			for _, a := range cmd.Args {
				if strings.HasSuffix(a, "frame_%02d.jpg") || strings.HasSuffix(a, "audio.mp3") {
					segDir = filepath.Dir(a)
					break
				}
			}
			require.NotEmpty(t, segDir)
			// Emit 15 frames to verify hard cap at AgenticMaxSegmentFrames (12).
			for i := 1; i <= 15; i++ {
				if err := os.WriteFile(filepath.Join(segDir, fmt.Sprintf("frame_%02d.jpg", i)), jpg, 0o600); err != nil {
					return err
				}
			}
			return os.WriteFile(filepath.Join(segDir, "audio.mp3"), []byte("ID3segment-audio"), 0o600)
		},
	})
	t.Cleanup(func() { _ = bridge.Close() })

	mp4 := makeAgenticTestMP4()
	job, err := bridge.PrepareJobFromStream(context.Background(), int64(len(mp4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	})
	require.NoError(t, err)
	require.InDelta(t, 240.0, job.Probe().DurationSec, 1e-6)
	require.True(t, job.Probe().HasAudio)
	require.Greater(t, bridge.usedTempBytes.Load(), int64(0), "temp quota must stay reserved while PreparedVideoJob is open")
	require.Equal(t, 0, len(bridge.sem), "concurrency slot must be released after PrepareJobFromStream returns")

	// Reject path traversal outside jobDir.
	_, err = bridge.ExtractSegment(context.Background(), job.JobDir(), filepath.Join(filepath.Dir(job.JobDir()), "outside.mp4"), job.Probe(), 0, 10, 1, true, false)
	require.Error(t, err)

	// Reject out-of-range segment WITHOUT spawning ffmpeg.
	beforeCmds := len(seenCmds)
	_, err = job.ExtractSegment(context.Background(), 200, 300, 1, true, false)
	require.ErrorIs(t, err, ErrInvalidVideoSegmentRange)
	require.Equal(t, beforeCmds, len(seenCmds), "invalid range must not spawn subprocess")

	// Valid segment extraction.
	seg, err := job.ExtractSegment(context.Background(), 30, 60, 0.5, true, true)
	require.NoError(t, err)
	require.Len(t, seg.Frames, AgenticMaxSegmentFrames, "must enforce <=12 frames cap")
	require.True(t, seg.HasAudio)
	require.Equal(t, []byte("ID3segment-audio"), seg.AudioMP3)
	require.GreaterOrEqual(t, seg.Frames[0].TimestampSec, 30.0)
	require.LessOrEqual(t, seg.Frames[len(seg.Frames)-1].TimestampSec, 60.0)

	// Verify sandbox invariants on the ffmpeg command.
	mu.Lock()
	ffCmd := seenCmds[len(seenCmds)-1]
	mu.Unlock()
	joined := strings.Join(ffCmd.Args, " ")
	require.Equal(t, "/usr/bin/bwrap", ffCmd.Path)
	require.Contains(t, joined, "--unshare-all")
	require.Contains(t, joined, "--ro-bind /etc/alternatives /etc/alternatives")
	require.Contains(t, joined, "--ro-bind /etc/ld.so.cache /etc/ld.so.cache")
	require.Contains(t, joined, "/usr/bin/nice -n 15")
	require.Contains(t, joined, fmt.Sprintf("/usr/bin/prlimit --as=%d --", DefaultMaxAddressSpaceBytes))
	require.Contains(t, joined, "-protocol_whitelist file")
	require.Contains(t, joined, "-enable_drefs 0")
	require.Contains(t, joined, "-filter_threads 2")
	require.Contains(t, joined, "-threads 2")
	require.Contains(t, joined, "-fs 4M")
	require.Contains(t, joined, "-frames:v 12")
	for _, envKV := range ffCmd.Env {
		require.NotContains(t, envKV, "must-never-leak-into-ffmpeg")
	}

	// Closing PreparedVideoJob cleans disk and returns temp quota to zero.
	jobDir := job.JobDir()
	require.NoError(t, job.Close())
	require.NoError(t, job.Close()) // idempotent
	require.Equal(t, int64(0), bridge.usedTempBytes.Load())
	_, statErr := os.Stat(jobDir)
	require.True(t, os.IsNotExist(statErr))
}

func TestExtractSegmentEnforces4MiBAudioCapAndSinglePassReuse(t *testing.T) {
	jpg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0x11}, 32)...)
	jpg = append(jpg, 0xFF, 0xD9)

	probeJSON := `{"format":{"duration":"90.0","nb_streams":2},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"25/1"},{"index":1,"codec_type":"audio","codec_name":"aac","duration":"90.0"}]}`

	oversizeAudio := false
	bridge := NewFFmpegBridge(FFmpegBridgeConfig{
		FFmpegPath:           "/usr/bin/ffmpeg",
		FFprobePath:          "/usr/bin/ffprobe",
		TempDir:              t.TempDir(),
		MaxConcurrency:       2,
		SkipStartupProbe:     true,
		DisableBwrap:         true,
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			joined := strings.Join(cmd.Args, " ")
			if strings.Contains(joined, "/usr/bin/ffprobe") {
				_, _ = cmd.Stdout.Write([]byte(probeJSON))
				return nil
			}
			var outDir string
			for _, a := range cmd.Args {
				if strings.HasSuffix(a, "frame_%02d.jpg") || strings.HasSuffix(a, "audio.mp3") {
					outDir = filepath.Dir(a)
					break
				}
			}
			require.NotEmpty(t, outDir)
			if err := os.WriteFile(filepath.Join(outDir, "frame_01.jpg"), jpg, 0o600); err != nil {
				return err
			}
			audioData := []byte("ID3small-audio")
			if oversizeAudio {
				audioData = bytes.Repeat([]byte{0x55}, int(AgenticMaxSegmentAudioBytes)+1)
			}
			return os.WriteFile(filepath.Join(outDir, "audio.mp3"), audioData, 0o600)
		},
	})
	t.Cleanup(func() { _ = bridge.Close() })

	mp4 := makeAgenticTestMP4()
	job, err := bridge.PrepareJobFromStream(context.Background(), int64(len(mp4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	})
	require.NoError(t, err)

	// Audio > 4 MiB is rejected.
	oversizeAudio = true
	_, err = job.ExtractSegment(context.Background(), 0, 10, 1, true, true)
	require.ErrorIs(t, err, ErrVideoExpandedBodyTooLarge)

	// Reusing the same PreparedVideoJob for single-pass extraction populates cache and closes jobDir.
	oversizeAudio = false
	artifacts, err := job.ExtractSinglePass(context.Background(), "tenant:clip:sha")
	require.NoError(t, err)
	require.Len(t, artifacts.Frames, 1)
	require.True(t, artifacts.HasAudio)
	require.Equal(t, int64(0), bridge.usedTempBytes.Load())

	cached, ok := bridge.GetCachedArtifacts("tenant:clip:sha")
	require.True(t, ok)
	require.Same(t, artifacts, cached)
	_ = time.Second
}

func TestAgenticSegmentM5M8AuditRegressions(t *testing.T) {
	// M8-1: Sub-50ms span rejected so ffmpeg never receives -t 0.000.
	meta := VideoProbeInfo{DurationSec: 120, Width: 1280, Height: 720, HasAudio: true, AudioDurationSec: 120}
	_, _, err := ValidateSegmentRange(meta, 10.0, 10.0001, 1, true, false)
	require.ErrorIs(t, err, ErrInvalidVideoSegmentRange)

	// M8-2 & M5: Audio-only empty output returns error; ExtractSegmentWithBudget
	// rejects before reading past remaining budget; ExtractSinglePass closes job
	// even when bridge becomes unavailable.
	jpg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0x22}, 200)...)
	jpg = append(jpg, 0xFF, 0xD9)
	probeJSON := `{"format":{"duration":"120.0","nb_streams":2},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1"},{"index":1,"codec_type":"audio","codec_name":"aac","duration":"120.0"}]}`

	emitAudio := false
	bridge := NewFFmpegBridge(FFmpegBridgeConfig{
		FFmpegPath:           "/usr/bin/ffmpeg",
		FFprobePath:          "/usr/bin/ffprobe",
		TempDir:              t.TempDir(),
		MaxConcurrency:       2,
		SkipStartupProbe:     true,
		DisableBwrap:         true,
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			joined := strings.Join(cmd.Args, " ")
			if strings.Contains(joined, "/usr/bin/ffprobe") {
				_, _ = cmd.Stdout.Write([]byte(probeJSON))
				return nil
			}
			var outDir string
			for _, a := range cmd.Args {
				if strings.HasSuffix(a, "frame_%02d.jpg") || strings.HasSuffix(a, "audio.mp3") {
					outDir = filepath.Dir(a)
					break
				}
			}
			require.NotEmpty(t, outDir)
			if strings.Contains(joined, "frame_%02d.jpg") {
				return os.WriteFile(filepath.Join(outDir, "frame_01.jpg"), jpg, 0o600)
			}
			if emitAudio {
				return os.WriteFile(filepath.Join(outDir, "audio.mp3"), bytes.Repeat([]byte{0x41}, 512), 0o600)
			}
			return nil
		},
	})
	t.Cleanup(func() { _ = bridge.Close() })

	mp4 := makeAgenticTestMP4()
	job, err := bridge.PrepareJobFromStream(context.Background(), int64(len(mp4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	})
	require.NoError(t, err)

	// Audio-only call producing 0 bytes must error instead of returning an empty segment.
	emitAudio = false
	_, err = job.ExtractSegmentWithBudget(context.Background(), 0, 10, 0, false, true, AgenticMaxTotalMediaBytes)
	require.ErrorIs(t, err, ErrVideoExtractFailed)

	// Remaining media budget of 100 bytes rejects 206-byte frame during read.
	_, err = job.ExtractSegmentWithBudget(context.Background(), 0, 10, 1, true, false, 100)
	require.ErrorIs(t, err, ErrVideoAgenticMediaBudgetExceeded)

	// ExtractSinglePass closes jobDir and releases quota even when bridge becomes unavailable.
	jobDir := job.JobDir()
	bridge.available.Store(false)
	_, err = job.ExtractSinglePass(context.Background(), "k")
	require.ErrorIs(t, err, ErrVideoBridgeUnavailable)
	require.Equal(t, int64(0), bridge.usedTempBytes.Load())
	_, statErr := os.Stat(jobDir)
	require.True(t, os.IsNotExist(statErr))
}

func TestValidateSegmentRangeRespectsVideoDurationSec(t *testing.T) {
	meta := VideoProbeInfo{
		DurationSec:      240,
		VideoDurationSec: 60,
		AvgFPS:           30,
		HasAudio:         true,
		AudioDurationSec: 240,
	}

	// Frames-only starting after video stream ends must be rejected.
	_, _, err := ValidateSegmentRange(meta, 65, 90, 1, true, false)
	require.ErrorIs(t, err, ErrInvalidVideoSegmentRange)

	// Audio-only in the tail beyond VideoDurationSec remains valid up to container DurationSec.
	frames, fps, err := ValidateSegmentRange(meta, 65, 90, 0, false, true)
	require.NoError(t, err)
	require.Equal(t, 0, frames)
	require.Equal(t, 0.0, fps)

	// Combined frames+audio overlapping VideoDurationSec sizes frame budget by [55, 60] (5s), not [55, 100] (45s).
	frames, fps, err = ValidateSegmentRange(meta, 55, 100, 0, true, true)
	require.NoError(t, err)
	require.Equal(t, 5, frames)
	require.InDelta(t, 1.0, fps, 1e-6)
}

func TestSweepOrphanDirsSkipsActivePreparedVideoJob(t *testing.T) {
	tempDir := t.TempDir()
	now := time.Now()
	probeJSON := `{"format":{"duration":"240.0","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1"}]}`
	bridge := NewFFmpegBridge(FFmpegBridgeConfig{
		TempDir:              tempDir,
		SkipStartupProbe:     true,
		DisableBwrap:         true,
		DisableOrphanSweeper: true,
		OrphanMaxAge:         10 * time.Minute,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			if cmd.Stdout != nil {
				_, _ = cmd.Stdout.Write([]byte(probeJSON))
			}
			return nil
		},
	})
	defer func() { _ = bridge.Close() }()

	mp4 := makeAgenticTestMP4()
	job, err := bridge.PrepareJobFromStream(context.Background(), int64(len(mp4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	})
	require.NoError(t, err)
	activeDir := job.JobDir()

	// Backdate active job dir and create an unrelated stale orphan dir.
	staleTime := now.Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(activeDir, staleTime, staleTime))
	orphanDir := filepath.Join(tempDir, bridgeJobDirPrefix+"stale-orphan")
	require.NoError(t, os.Mkdir(orphanDir, 0o700))
	require.NoError(t, os.Chtimes(orphanDir, staleTime, staleTime))

	// Sweeper must remove ONLY the stale orphan and skip the active PreparedVideoJob dir.
	removed := bridge.SweepOrphanDirs(now)
	require.Equal(t, 1, removed)
	_, err = os.Stat(orphanDir)
	require.True(t, os.IsNotExist(err))
	_, err = os.Stat(activeDir)
	require.NoError(t, err, "active PreparedVideoJob dir must not be swept while in use")

	// Closing the job removes activeDir and unregisters it cleanly.
	require.NoError(t, job.Close())
	_, err = os.Stat(activeDir)
	require.True(t, os.IsNotExist(err))
	require.False(t, bridge.isActiveJobDir(filepath.Base(activeDir)))
}
