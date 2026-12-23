//go:build unit

package openaivideo

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func buildMinimalValidBridgeMP4() []byte {
	ftyp := makeBridgeTestBox("ftyp", append([]byte("isom\x00\x00\x02\x00"), []byte("isommp41")...))
	hdlrPayload := make([]byte, 24)
	copy(hdlrPayload[8:12], []byte("vide"))
	hdlr := makeBridgeTestBox("hdlr", hdlrPayload)
	urlEntry := makeBridgeTestBox("url ", []byte{0, 0, 0, 1})
	drefPayload := make([]byte, 8)
	binary.BigEndian.PutUint32(drefPayload[4:8], 1)
	drefPayload = append(drefPayload, urlEntry...)
	dref := makeBridgeTestBox("dref", drefPayload)
	dinf := makeBridgeTestBox("dinf", dref)
	minf := makeBridgeTestBox("minf", dinf)
	mdia := makeBridgeTestBox("mdia", append(hdlr, minf...))
	trak := makeBridgeTestBox("trak", mdia)
	moov := makeBridgeTestBox("moov", trak)
	mdat := makeBridgeTestBox("mdat", []byte("0123456789abcdef"))

	var out bytes.Buffer
	_, _ = out.Write(ftyp)
	_, _ = out.Write(moov)
	_, _ = out.Write(mdat)
	return out.Bytes()
}

func makeBridgeTestBox(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], []byte(boxType))
	copy(out[8:], payload)
	return out
}

func fakeJPEGBytes(size int) []byte {
	if size < 4 {
		size = 4
	}
	b := make([]byte, size)
	b[0] = 0xFF
	b[1] = 0xD8
	b[size-2] = 0xFF
	b[size-1] = 0xD9
	return b
}

func TestNewFFmpegBridgeGracefullyDisablesWhenBinariesMissing(t *testing.T) {
	b := NewFFmpegBridge(FFmpegBridgeConfig{
		FFmpegPath:           filepath.Join(t.TempDir(), "nonexistent-ffmpeg"),
		FFprobePath:          filepath.Join(t.TempDir(), "nonexistent-ffprobe"),
		BwrapPath:            filepath.Join(t.TempDir(), "nonexistent-bwrap"),
		TempDir:              t.TempDir(),
		DisableOrphanSweeper: true,
	})
	defer func() { _ = b.Close() }()

	require.False(t, b.Available())
	require.False(t, b.BwrapAvailable())

	_, err := b.ExtractFromStream(context.Background(), "k1", 100, func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(buildMinimalValidBridgeMP4())
		return writeErr
	})
	require.ErrorIs(t, err, ErrVideoBridgeUnavailable)
}

func TestBuildBwrapArgsIncludesDebian13AlternativesAndLdSoCache(t *testing.T) {
	jobDir := "/opt/sub2api/tmp-vbridge/vbridge-test-123"
	toolArgs := []string{"-version"}
	args := BuildBwrapArgs(jobDir, "/usr/bin/ffmpeg", toolArgs)

	joined := strings.Join(args, " ")
	require.Contains(t, joined, "--unshare-all --new-session --die-with-parent")
	require.Contains(t, joined, "--ro-bind /usr /usr")
	require.Contains(t, joined, "--symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64")
	require.Contains(t, joined, "--ro-bind /etc/alternatives /etc/alternatives")
	require.Contains(t, joined, "--ro-bind /etc/ld.so.cache /etc/ld.so.cache")
	require.Contains(t, joined, "--proc /proc --dev /dev --tmpfs /tmp")
	require.Contains(t, joined, "--bind "+jobDir+" "+jobDir+" /usr/bin/ffmpeg -version")

	// Verify BuildFFprobeArgs includes -threads 2 and explicit -i before path.
	fpArgs := BuildFFprobeArgs("/job/-leading-dash.mp4")
	fpJoined := strings.Join(fpArgs, " ")
	require.Contains(t, fpJoined, "-threads 2")
	require.Contains(t, fpJoined, "-i /job/-leading-dash.mp4")

	// Verify BuildResourceLimitedCommand wraps nice -n 15 + prlimit --as=2147483648 (2 GiB).
	rlBin, rlArgs := BuildResourceLimitedCommand(DefaultNicePath, DefaultPrlimitPath, DefaultMaxAddressSpaceBytes, "/usr/bin/ffmpeg", []string{"-version"})
	require.Equal(t, DefaultNicePath, rlBin)
	require.Equal(t, []string{"-n", "15", DefaultPrlimitPath, "--as=2147483648", "--", "/usr/bin/ffmpeg", "-version"}, rlArgs)
}

func TestFFmpegBridgeBwrapProbeFailureFailsClosed(t *testing.T) {
	binDir := t.TempDir()
	fakeFFmpeg := filepath.Join(binDir, "ffmpeg")
	fakeFFprobe := filepath.Join(binDir, "ffprobe")
	fakeBwrap := filepath.Join(binDir, "bwrap")
	require.NoError(t, os.WriteFile(fakeFFmpeg, []byte("bin"), 0o700))
	require.NoError(t, os.WriteFile(fakeFFprobe, []byte("bin"), 0o700))
	require.NoError(t, os.WriteFile(fakeBwrap, []byte("bin"), 0o700))

	b := NewFFmpegBridge(FFmpegBridgeConfig{
		FFmpegPath:           fakeFFmpeg,
		FFprobePath:          fakeFFprobe,
		BwrapPath:            fakeBwrap,
		TempDir:              t.TempDir(),
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			// Fail bwrap invocations while bare calls would have succeeded.
			if cmd.Args[0] == fakeBwrap {
				return errors.New("bwrap userns denied")
			}
			return nil
		},
	})
	defer func() { _ = b.Close() }()

	require.False(t, b.Available(), "bwrap probe failure must fail closed and never silently run unsandboxed")
	require.False(t, b.BwrapAvailable())
	require.True(t, b.BwrapProbeFailed())
	require.Contains(t, b.UnavailableReason(), "refusing unsandboxed fallback")
}

func TestFFmpegBridgeSingleflightPanicRecoversWithoutDeadlock(t *testing.T) {
	b := NewFFmpegBridge(FFmpegBridgeConfig{
		TempDir:              t.TempDir(),
		SkipStartupProbe:     true,
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			if strings.Contains(strings.Join(cmd.Args, " "), "ffprobe") {
				_, _ = cmd.Stdout.Write([]byte(`{"format":{"duration":"5","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":640,"height":360,"avg_frame_rate":"30/1"}]}`))
				return nil
			}
			return os.WriteFile(filepath.Join(cmd.Dir, "frame_01.jpg"), fakeJPEGBytes(128), 0o600)
		},
	})
	defer func() { _ = b.Close() }()

	_, err := b.ExtractFromStream(context.Background(), "panic-key", 100, func(_ context.Context, _ io.Writer) error {
		panic("boom in stream reader")
	})
	require.ErrorIs(t, err, ErrVideoExtractFailed)
	require.Contains(t, err.Error(), "panic")

	// Subsequent request for the same cache key must not be stuck on a stale flight.
	mp4 := buildMinimalValidBridgeMP4()
	art, err := b.ExtractFromStream(context.Background(), "panic-key", int64(len(mp4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	})
	require.NoError(t, err)
	require.Len(t, art.Frames, 1)
}

func TestBuildFFmpegArgsHardenedFlagsAndAudioSwitch(t *testing.T) {
	probeSilent := VideoProbeInfo{
		DurationSec:      30,
		Width:            1920,
		Height:           1080,
		AvgFPS:           30,
		VideoStreamIndex: 0,
		HasAudio:         false,
	}
	silentArgs, targetFrames := BuildFFmpegArgs("/job/in.mp4", "/job", probeSilent)
	require.GreaterOrEqual(t, targetFrames, MinExtractedFrames)
	require.LessOrEqual(t, targetFrames, MaxExtractedFrames)
	require.True(t, slices.Contains(silentArgs, "-nostdin"))
	require.True(t, slices.Contains(silentArgs, "-protocol_whitelist"))
	require.True(t, slices.Contains(silentArgs, "file"))
	require.True(t, slices.Contains(silentArgs, "-enable_drefs"))
	require.True(t, slices.Contains(silentArgs, "-use_absolute_path"))
	require.True(t, slices.Contains(silentArgs, "-dn"))
	require.True(t, slices.Contains(silentArgs, "-sn"))
	require.True(t, slices.Contains(silentArgs, "-filter_threads"))
	require.True(t, slices.Contains(silentArgs, "-fps_mode"))
	require.True(t, slices.Contains(silentArgs, "vfr"))
	require.False(t, slices.Contains(silentArgs, "libmp3lame"))
	require.False(t, slices.Contains(silentArgs, "-vn"))
	require.Equal(t, 2, strings.Count(strings.Join(silentArgs, " "), "-threads 2"), "decoder and mjpeg output must each cap -threads 2")

	probeAudio := probeSilent
	probeAudio.HasAudio = true
	probeAudio.AudioStreamIndex = 1
	audioArgs, _ := BuildFFmpegArgs("/job/in.mp4", "/job", probeAudio)
	joined := strings.Join(audioArgs, " ")
	require.Contains(t, joined, "-vn")
	require.Contains(t, joined, "-ac 1 -ar 16000 -b:a 32k -c:a libmp3lame -t 600 -fs 8M -f mp3")
	require.Equal(t, 3, strings.Count(joined, "-threads 2"), "decoder, mjpeg output, and mp3 output must each cap -threads 2")
}

func TestFFmpegBridgeSanitizesChildEnvAndAppliesBwrap(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://secret-user:secret-pass@db.internal/app")
	t.Setenv("REDIS_PASSWORD", "super-secret-redis-pwd")
	t.Setenv("JWT_SECRET", "super-secret-jwt-key")
	t.Setenv("OPENAI_API_KEY", "test-secret-provider-credential-value")

	var (
		mu       sync.Mutex
		seenCmds []*exec.Cmd
	)

	tmpDir := t.TempDir()
	b := NewFFmpegBridge(FFmpegBridgeConfig{
		FFmpegPath:                   "/usr/bin/ffmpeg",
		FFprobePath:                  "/usr/bin/ffprobe",
		BwrapPath:                    "/usr/bin/bwrap",
		TempDir:                      tmpDir,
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
				_, _ = cmd.Stdout.Write([]byte(`{
					"format":{"duration":"12.5","nb_streams":2},
					"streams":[
						{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1"},
						{"index":1,"codec_type":"audio","codec_name":"aac","duration":"12.5"}
					]
				}`))
				return nil
			}
			// Simulate ffmpeg writing 8 JPEG frames + audio.mp3 inside cmd.Dir.
			for i := 1; i <= 8; i++ {
				name := filepath.Join(cmd.Dir, "frame_0"+string(rune('0'+i))+".jpg")
				if err := os.WriteFile(name, fakeJPEGBytes(256), 0o600); err != nil {
					return err
				}
			}
			return os.WriteFile(filepath.Join(cmd.Dir, "audio.mp3"), []byte("ID3fake-mp3-data"), 0o600)
		},
	})
	defer func() { _ = b.Close() }()

	mp4 := buildMinimalValidBridgeMP4()
	art, err := b.ExtractFromStream(context.Background(), "tenant1:file-stg-1:abc", int64(len(mp4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	})
	require.NoError(t, err)
	require.Len(t, art.Frames, 8)
	require.True(t, art.HasAudio)
	require.Equal(t, 12.5, art.AudioDurationSec)
	require.Equal(t, "[Frame 00:00.8]", art.Frames[0].Label)

	require.Len(t, seenCmds, 2)
	for _, cmd := range seenCmds {
		// Verify bwrap wrapping with Debian 13 /etc/alternatives & /etc/ld.so.cache.
		require.Equal(t, "/usr/bin/bwrap", cmd.Args[0])
		joined := strings.Join(cmd.Args, " ")
		require.Contains(t, joined, "--ro-bind /etc/alternatives /etc/alternatives")
		require.Contains(t, joined, "--ro-bind /etc/ld.so.cache /etc/ld.so.cache")
		require.Contains(t, joined, "--unshare-all")
		require.Contains(t, joined, "/usr/bin/nice -n 15 /usr/bin/prlimit --as=2147483648 --")

		// Verify strict child env isolation (zero inherited secrets + fixed thread/arena caps).
		require.Len(t, cmd.Env, 6)
		envText := strings.Join(cmd.Env, "\n")
		require.Contains(t, envText, "PATH=/usr/bin:/bin")
		require.Contains(t, envText, "HOME="+cmd.Dir)
		require.Contains(t, envText, "TMPDIR="+cmd.Dir)
		require.Contains(t, envText, "MALLOC_ARENA_MAX=2")
		require.Contains(t, envText, "OPENBLAS_NUM_THREADS=1")
		require.Contains(t, envText, "OMP_NUM_THREADS=1")
		require.NotContains(t, envText, "DATABASE_URL")
		require.NotContains(t, envText, "REDIS_PASSWORD")
		require.NotContains(t, envText, "JWT_SECRET")
		require.NotContains(t, envText, "OPENAI_API_KEY")
		require.NotContains(t, envText, "secret")
	}

	// Verify defer os.RemoveAll cleaned up the job directory.
	entries, err := os.ReadDir(tmpDir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestFFmpegBridgeRejectsFakeM3U8BeforeSubprocess(t *testing.T) {
	var ran atomic.Int32
	b := NewFFmpegBridge(FFmpegBridgeConfig{
		TempDir:              t.TempDir(),
		SkipStartupProbe:     true,
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, _ *exec.Cmd) error {
			ran.Add(1)
			return nil
		},
	})
	defer func() { _ = b.Close() }()

	fakeM3U8 := []byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:10.0,\nhttp://169.254.169.254/latest/meta-data/\n#EXT-X-ENDLIST\n")
	_, err := b.ExtractFromStream(context.Background(), "tenant1:file-stg-m3u8", int64(len(fakeM3U8)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(fakeM3U8)
		return writeErr
	})
	require.ErrorIs(t, err, ErrInvalidMP4)
	require.Zero(t, ran.Load(), "fake M3U8 must be rejected at L1 before spawning ffprobe/ffmpeg")

	// Upstream stream errors (e.g. expired chunks 404) must NOT be masked as ErrInvalidMP4.
	sentinelNotFound := errors.New("staged chunk missing")
	_, err = b.ExtractFromStream(context.Background(), "tenant1:file-stg-expired", 100, func(_ context.Context, _ io.Writer) error {
		return sentinelNotFound
	})
	require.ErrorIs(t, err, sentinelNotFound)
	require.False(t, errors.Is(err, ErrInvalidMP4))
	require.Zero(t, ran.Load())
}

func TestParseAndValidateFFprobeJSONAdversarialRejections(t *testing.T) {
	cases := []struct {
		name    string
		json    string
		wantErr string
	}{
		{
			name:    "duration_too_short",
			json:    `{"format":{"duration":"0.05","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":640,"height":360,"avg_frame_rate":"30/1"}]}`,
			wantErr: "duration",
		},
		{
			name:    "duration_too_long",
			json:    `{"format":{"duration":"600.5","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":640,"height":360,"avg_frame_rate":"30/1"}]}`,
			wantErr: "duration",
		},
		{
			name:    "width_over_4096",
			json:    `{"format":{"duration":"10","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":4097,"height":1080,"avg_frame_rate":"30/1"}]}`,
			wantErr: "resolution",
		},
		{
			name:    "pixel_bomb_4096x4096",
			json:    `{"format":{"duration":"10","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":4096,"height":4096,"avg_frame_rate":"30/1"}]}`,
			wantErr: "resolution",
		},
		{
			name:    "coded_pixel_bomb",
			json:    `{"format":{"duration":"10","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"coded_width":4096,"coded_height":4096,"avg_frame_rate":"30/1"}]}`,
			wantErr: "coded resolution",
		},
		{
			name:    "too_many_streams",
			json:    `{"format":{"duration":"10","nb_streams":9},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1"}]}`,
			wantErr: "stream count",
		},
		{
			name:    "fps_over_120",
			json:    `{"format":{"duration":"10","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"240/1"}]}`,
			wantErr: "avg_frame_rate",
		},
		{
			name:    "disallowed_video_codec",
			json:    `{"format":{"duration":"10","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"rawvideo","width":1280,"height":720,"avg_frame_rate":"30/1"}]}`,
			wantErr: "unsupported video codec",
		},
		{
			name:    "disallowed_audio_codec",
			json:    `{"format":{"duration":"10","nb_streams":2},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1"},{"index":1,"codec_type":"audio","codec_name":"ac3"}]}`,
			wantErr: "unsupported audio codec",
		},
		{
			name:    "no_video_stream",
			json:    `{"format":{"duration":"10","nb_streams":1},"streams":[{"index":0,"codec_type":"audio","codec_name":"aac"}]}`,
			wantErr: "no decodable video stream",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseAndValidateFFprobeJSON([]byte(tc.json))
			require.ErrorIs(t, err, ErrVideoProbeRejected)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}

	// Verify all allowed video & audio codecs pass cleanly.
	for _, vc := range []string{"h264", "hevc", "vp8", "vp9", "av1", "mpeg4"} {
		for _, ac := range []string{"aac", "mp3", "opus", "vorbis", "pcm_s16le", "flac"} {
			raw := `{"format":{"duration":"45.0","nb_streams":2},"streams":[{"index":0,"codec_type":"video","codec_name":"` + vc + `","width":3840,"height":2160,"avg_frame_rate":"60/1"},{"index":1,"codec_type":"audio","codec_name":"` + ac + `","duration":"44.0"}]}`
			info, err := ParseAndValidateFFprobeJSON([]byte(raw))
			require.NoError(t, err, "video=%s audio=%s", vc, ac)
			require.Equal(t, vc, info.VideoCodec)
			require.True(t, info.HasAudio)
			require.Equal(t, ac, info.AudioCodec)
			require.Equal(t, 44.0, info.AudioDurationSec)
		}
	}
}

func TestFFmpegBridgeRejectsOversizedFFprobeStdout(t *testing.T) {
	b := NewFFmpegBridge(FFmpegBridgeConfig{
		TempDir:              t.TempDir(),
		FFprobeMaxStdout:     256,
		SkipStartupProbe:     true,
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			_, _ = cmd.Stdout.Write(bytes.Repeat([]byte("a"), 512))
			return nil
		},
	})
	defer func() { _ = b.Close() }()

	mp4 := buildMinimalValidBridgeMP4()
	_, err := b.ExtractFromStream(context.Background(), "oversized-probe", int64(len(mp4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	})
	require.ErrorIs(t, err, ErrVideoProbeRejected)
	require.Contains(t, err.Error(), "exceeded")
}

func TestFFmpegBridgeConcurrencyQueueTimeoutReturnsBusy503(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})

	b := NewFFmpegBridge(FFmpegBridgeConfig{
		TempDir:              t.TempDir(),
		MaxConcurrency:       1,
		QueueTimeout:         60 * time.Millisecond,
		SkipStartupProbe:     true,
		DisableOrphanSweeper: true,
		CommandRunner: func(ctx context.Context, cmd *exec.Cmd) error {
			joined := strings.Join(cmd.Args, " ")
			if strings.Contains(joined, "ffprobe") {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
				_, _ = cmd.Stdout.Write([]byte(`{"format":{"duration":"5","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":640,"height":360,"avg_frame_rate":"30/1"}]}`))
				return nil
			}
			return os.WriteFile(filepath.Join(cmd.Dir, "frame_01.jpg"), fakeJPEGBytes(128), 0o600)
		},
	})
	defer func() { _ = b.Close() }()

	mp4 := buildMinimalValidBridgeMP4()
	done1 := make(chan error, 1)
	go func() {
		_, err := b.ExtractFromStream(context.Background(), "job-1", int64(len(mp4)), func(_ context.Context, w io.Writer) error {
			_, writeErr := w.Write(mp4)
			return writeErr
		})
		done1 <- err
	}()

	<-started

	// Second distinct video must time out waiting for semaphore and return ErrVideoBridgeBusy.
	_, err2 := b.ExtractFromStream(context.Background(), "job-2", int64(len(mp4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	})
	require.ErrorIs(t, err2, ErrVideoBridgeBusy)

	close(release)
	require.NoError(t, <-done1)
}

func TestFFmpegBridgeSingleflightAndLRUCacheReuse(t *testing.T) {
	var ffmpegCalls atomic.Int32
	gate := make(chan struct{})
	entered := make(chan struct{}, 2)

	b := NewFFmpegBridge(FFmpegBridgeConfig{
		TempDir:              t.TempDir(),
		MaxConcurrency:       2,
		SkipStartupProbe:     true,
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			joined := strings.Join(cmd.Args, " ")
			if strings.Contains(joined, "ffprobe") {
				entered <- struct{}{}
				<-gate
				_, _ = cmd.Stdout.Write([]byte(`{"format":{"duration":"10","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":640,"height":360,"avg_frame_rate":"30/1"}]}`))
				return nil
			}
			ffmpegCalls.Add(1)
			return os.WriteFile(filepath.Join(cmd.Dir, "frame_01.jpg"), fakeJPEGBytes(200), 0o600)
		},
	})
	defer func() { _ = b.Close() }()

	mp4 := buildMinimalValidBridgeMP4()
	streamFn := func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	}

	var wg sync.WaitGroup
	results := make([]*ExtractedVideoArtifacts, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = b.ExtractFromStream(context.Background(), "tenantA:file-stg-same:sha1", int64(len(mp4)), streamFn)
		}(i)
	}

	<-entered
	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()

	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.Equal(t, int32(1), ffmpegCalls.Load(), "concurrent identical requests must coalesce via singleflight")
	require.Equal(t, results[0], results[1])

	// Retry within TTL hits LRU cache without re-running ffmpeg.
	cached, err := b.ExtractFromStream(context.Background(), "tenantA:file-stg-same:sha1", int64(len(mp4)), streamFn)
	require.NoError(t, err)
	require.Equal(t, results[0], cached)
	require.Equal(t, int32(1), ffmpegCalls.Load())
}

func TestFFmpegBridgeOrphanSweepAndFormatting(t *testing.T) {
	tmpDir := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	oldDir := filepath.Join(tmpDir, bridgeJobDirPrefix+"old")
	freshDir := filepath.Join(tmpDir, bridgeJobDirPrefix+"fresh")
	otherDir := filepath.Join(tmpDir, "unrelated-dir")
	require.NoError(t, os.Mkdir(oldDir, 0o700))
	require.NoError(t, os.Mkdir(freshDir, 0o700))
	require.NoError(t, os.Mkdir(otherDir, 0o700))
	oldTime := now.Add(-15 * time.Minute)
	freshTime := now.Add(-2 * time.Minute)
	require.NoError(t, os.Chtimes(oldDir, oldTime, oldTime))
	require.NoError(t, os.Chtimes(freshDir, freshTime, freshTime))
	require.NoError(t, os.Chtimes(otherDir, oldTime, oldTime))

	b := NewFFmpegBridge(FFmpegBridgeConfig{
		TempDir:              tmpDir,
		OrphanMaxAge:         10 * time.Minute,
		SkipStartupProbe:     true,
		DisableOrphanSweeper: true,
		nowFunc:              func() time.Time { return now },
	})
	defer func() { _ = b.Close() }()

	// Initial sweep ran in NewFFmpegBridge; verify only oldDir was removed.
	_, errOld := os.Stat(oldDir)
	require.True(t, os.IsNotExist(errOld))
	_, errFresh := os.Stat(freshDir)
	require.NoError(t, errFresh)
	_, errOther := os.Stat(otherDir)
	require.NoError(t, errOther)

	require.Equal(t, 8, AdaptiveFrameCount(2))
	require.Equal(t, 12, AdaptiveFrameCount(60))
	require.Equal(t, 16, AdaptiveFrameCount(600))
	require.Equal(t, "[Frame 00:05.3]", FormatFrameTimestamp(5.3))
	require.Equal(t, "[Frame 01:00.0]", FormatFrameTimestamp(59.96))
	require.Equal(t, "[Frame 02:05.0]", FormatFrameTimestamp(125.0))
}

func TestFFmpegBridgeRealToolchainEndToEndIfInstalled(t *testing.T) {
	ffmpegPath, err1 := exec.LookPath("ffmpeg")
	ffprobePath, err2 := exec.LookPath("ffprobe")
	if err1 != nil || err2 != nil {
		t.Skip("ffmpeg/ffprobe not installed on test host")
	}

	sampleMP4 := filepath.Join(t.TempDir(), "sample.mp4")
	genCmd := exec.Command(ffmpegPath,
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=1.5:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1.5",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest",
		sampleMP4,
	)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Skipf("cannot synthesize test MP4 with host ffmpeg: %v (%s)", err, string(out))
	}
	rawMP4, err := os.ReadFile(sampleMP4)
	require.NoError(t, err)

	workTempDir := t.TempDir()
	b := NewFFmpegBridge(FFmpegBridgeConfig{
		FFmpegPath:           ffmpegPath,
		FFprobePath:          ffprobePath,
		BwrapPath:            "",
		DisableBwrap:         true,
		TempDir:              workTempDir,
		MaxConcurrency:       2,
		DisableOrphanSweeper: true,
	})
	defer func() { _ = b.Close() }()
	require.True(t, b.Available())

	art, err := b.ExtractFromStream(context.Background(), "real-e2e-1", int64(len(rawMP4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(rawMP4)
		return writeErr
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(art.Frames), 1)
	require.LessOrEqual(t, len(art.Frames), MaxExtractedFrames)
	require.True(t, art.HasAudio)
	require.NotEmpty(t, art.AudioMP3)
	require.GreaterOrEqual(t, art.Probe.DurationSec, 1.0)
	require.Equal(t, 320, art.Probe.Width)
	require.Equal(t, 240, art.Probe.Height)
}

func TestFFmpegBridgeVideoDurationTimestampsAndLargeReserveScaling(t *testing.T) {
	// Short 10s video stream paired with 120s audio track: frame timestamps must
	// follow VideoDurationSec (10s), never stretched to format duration (120s).
	b := NewFFmpegBridge(FFmpegBridgeConfig{
		TempDir:              t.TempDir(),
		MaxInputBytes:        80 << 20,
		TempDirQuotaBytes:    128 << 20,
		PerJobReserveBytes:   48 << 20,
		SkipStartupProbe:     true,
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			joined := strings.Join(cmd.Args, " ")
			if strings.Contains(joined, "ffprobe") {
				_, _ = cmd.Stdout.Write([]byte(`{
					"format":{"duration":"120.0","nb_streams":2},
					"streams":[
						{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1","duration":"10.0"},
						{"index":1,"codec_type":"audio","codec_name":"aac","duration":"120.0"}
					]
				}`))
				return nil
			}
			for i := 1; i <= 8; i++ {
				name := filepath.Join(cmd.Dir, "frame_0"+string(rune('0'+i))+".jpg")
				if err := os.WriteFile(name, fakeJPEGBytes(128), 0o600); err != nil {
					return err
				}
			}
			return os.WriteFile(filepath.Join(cmd.Dir, "audio.mp3"), []byte("ID3fake"), 0o600)
		},
	})
	defer func() { _ = b.Close() }()

	// Large admitted input (64 MiB) must reserve 64 MiB + 16 MiB headroom = 80 MiB
	// rather than being silently capped down to 48 MiB.
	require.Equal(t, int64(80<<20), b.computeJobReserveBytes(64<<20))

	mp4 := buildMinimalValidBridgeMP4()
	art, err := b.ExtractFromStream(context.Background(), "short-vid-long-audio", int64(len(mp4)), func(_ context.Context, w io.Writer) error {
		_, writeErr := w.Write(mp4)
		return writeErr
	})
	require.NoError(t, err)
	require.Equal(t, 120.0, art.Probe.DurationSec)
	require.Equal(t, 10.0, art.Probe.VideoDurationSec)
	require.Equal(t, 120.0, art.AudioDurationSec)
	require.Len(t, art.Frames, 8)
	require.LessOrEqual(t, art.Frames[len(art.Frames)-1].TimestampSec, 10.0)
	require.Equal(t, "[Frame 00:09.4]", art.Frames[len(art.Frames)-1].Label)
}
