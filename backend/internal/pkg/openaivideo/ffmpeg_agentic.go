package openaivideo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/google/uuid"
)

const (
	// DefaultAgenticVideoDurationThresholdSec is the ffprobe duration threshold
	// above which "auto" mode escalates a staged video from single-pass FFmpeg
	// extraction to the multi-turn Agentic FFmpeg bridge.
	DefaultAgenticVideoDurationThresholdSec = 180.0

	// AgenticMaxSegmentFrames caps frames extracted per single segment call.
	AgenticMaxSegmentFrames = 12
	// AgenticMaxSegmentAudioBytes caps mono 16kHz 32kbps MP3 audio per segment (4 MiB).
	AgenticMaxSegmentAudioBytes int64 = 4 << 20
	// AgenticMaxTotalMediaBytes caps cumulative raw media bytes across all
	// agentic tool calls within a single logical request (16 MiB).
	AgenticMaxTotalMediaBytes int64 = 16 << 20
	// AgenticMaxToolCalls caps __sub2_video_read invocations per request (4 calls => <=5 inference turns).
	AgenticMaxToolCalls = 4
	// AgenticMaxInferenceTurns is the hard ceiling on inference rounds (4 tool turns + 1 final answer).
	AgenticMaxInferenceTurns = AgenticMaxToolCalls + 1

	// AgenticMinSegmentDurationSec rejects sub-50ms windows that would format as -t 0.000.
	AgenticMinSegmentDurationSec = 0.05

	agenticMinSegmentFPS = 0.01
	agenticMaxSegmentFPS = 60.0
)

var (
	// ErrInvalidVideoSegmentRange indicates a rejected [start, end) or fps
	// request outside valid [0, duration] bounds.
	ErrInvalidVideoSegmentRange = errors.New("invalid video segment parameters")
	// ErrVideoAgenticMediaBudgetExceeded indicates a segment would exceed the
	// 16 MiB cumulative media budget for an agentic video request.
	ErrVideoAgenticMediaBudgetExceeded = errors.New("agentic video media budget exceeded")
)

// ExtractedVideoSegment holds immutable JPEG frames and optional MP3 audio
// extracted for a specific [StartSec, EndSec) window of a staged MP4 video.
type ExtractedVideoSegment struct {
	StartSec         float64
	EndSec           float64
	FPS              float64
	Frames           []ExtractedVideoFrame
	HasAudio         bool
	AudioMP3         []byte
	AudioDurationSec float64
	TotalMediaBytes  int64
}

// PreparedVideoJob holds a validated staged MP4 written into a quota-reserved
// private job directory alongside its L2 ffprobe metadata. Concurrency slots
// are NOT held while waiting on upstream LLM turns; each FFmpeg invocation
// acquires and releases a slot around the child process itself.
type PreparedVideoJob struct {
	bridge       *FFmpegBridge
	jobDir       string
	inPath       string
	probe        VideoProbeInfo
	reserveBytes int64
	closed       atomic.Bool
}

// Probe returns the validated L2 ffprobe metadata for this prepared job.
func (j *PreparedVideoJob) Probe() VideoProbeInfo {
	if j == nil {
		return VideoProbeInfo{}
	}
	return j.probe
}

// JobDir returns the isolated temporary directory holding the staged MP4.
func (j *PreparedVideoJob) JobDir() string {
	if j == nil {
		return ""
	}
	return j.jobDir
}

// InPath returns the validated staged MP4 file path inside JobDir.
func (j *PreparedVideoJob) InPath() string {
	if j == nil {
		return ""
	}
	return j.inPath
}

// Close removes the isolated job directory and returns its temp-dir quota.
// Safe to call multiple times.
func (j *PreparedVideoJob) Close() error {
	if j == nil {
		return nil
	}
	if !j.closed.CompareAndSwap(false, true) {
		return nil
	}
	var rmErr error
	if j.jobDir != "" {
		rmErr = os.RemoveAll(j.jobDir)
		if j.bridge != nil {
			j.bridge.unregisterActiveJobDir(j.jobDir)
		}
	}
	if j.bridge != nil && j.reserveBytes > 0 {
		j.bridge.releaseTempQuota(j.reserveBytes)
	}
	return rmErr
}

// ExtractSinglePass executes the L3 single-pass frame+audio extraction directly
// against the already-validated MP4 on disk, caches the artifacts under
// cacheKey (when non-empty), and closes the job directory on every exit path.
func (j *PreparedVideoJob) ExtractSinglePass(ctx context.Context, cacheKey string) (*ExtractedVideoArtifacts, error) {
	return j.ExtractSinglePassWithOptions(ctx, cacheKey, true)
}

// ExtractSinglePassWithOptions executes the L3 single-pass extraction directly
// against the already-validated MP4 on disk with optional audio extraction.
// When includeAudio is false, artifacts are cached under cacheKey+":noaudio" so
// full-audio callers are never poisoned.
func (j *PreparedVideoJob) ExtractSinglePassWithOptions(ctx context.Context, cacheKey string, includeAudio bool) (*ExtractedVideoArtifacts, error) {
	if j == nil {
		return nil, ErrVideoBridgeUnavailable
	}
	defer func() { _ = j.Close() }()
	if j.bridge == nil || !j.bridge.Available() {
		return nil, ErrVideoBridgeUnavailable
	}
	if j.closed.Load() {
		return nil, ErrVideoExtractFailed
	}

	if err := j.bridge.acquireSlot(ctx); err != nil {
		return nil, err
	}
	defer j.bridge.releaseSlot()

	artifacts, err := j.bridge.runFFmpegExtractWithOptions(ctx, j.jobDir, j.inPath, j.probe, includeAudio)
	if err != nil {
		return nil, err
	}
	if cacheKey != "" && artifacts != nil {
		effectiveKey := cacheKey
		if !includeAudio {
			effectiveKey = cacheKey + ":noaudio"
		}
		j.bridge.cache.Put(effectiveKey, artifacts)
	}
	return artifacts, nil
}

// ExtractSegment extracts bounded frames and/or MP3 audio for [startSec, endSec)
// from this prepared job's already-validated MP4 using the full PR-3 sandbox.
func (j *PreparedVideoJob) ExtractSegment(
	ctx context.Context,
	startSec, endSec, fps float64,
	wantFrames, wantAudio bool,
) (*ExtractedVideoSegment, error) {
	return j.ExtractSegmentWithBudget(ctx, startSec, endSec, fps, wantFrames, wantAudio, AgenticMaxTotalMediaBytes)
}

// ExtractSegmentWithBudget enforces an explicit remaining raw-media byte budget
// during disk reads (preventing CWE-770 memory amplification across turns).
func (j *PreparedVideoJob) ExtractSegmentWithBudget(
	ctx context.Context,
	startSec, endSec, fps float64,
	wantFrames, wantAudio bool,
	maxMediaBytes int64,
) (*ExtractedVideoSegment, error) {
	if j == nil || j.bridge == nil || !j.bridge.Available() {
		return nil, ErrVideoBridgeUnavailable
	}
	if j.closed.Load() {
		return nil, ErrVideoExtractFailed
	}
	return j.bridge.ExtractSegmentWithBudget(ctx, j.jobDir, j.inPath, j.probe, startSec, endSec, fps, wantFrames, wantAudio, maxMediaBytes)
}

// GetCachedArtifacts returns cached single-pass extraction artifacts when present
// and unexpired, avoiding any Redis streaming or disk/FFmpeg work.
func (b *FFmpegBridge) GetCachedArtifacts(cacheKey string) (*ExtractedVideoArtifacts, bool) {
	if b == nil || cacheKey == "" {
		return nil, false
	}
	return b.cache.Get(cacheKey)
}

// PrepareJobFromStream streams the staged MP4 from Redis directly to a
// quota-reserved private job directory, runs L1 ValidateMP4 and L2 ffprobe,
// and releases the FFmpeg concurrency slot immediately afterwards so callers
// can inspect Probe().DurationSec and choose either ExtractSinglePass (<=180s)
// or multi-turn ExtractSegment (>180s) without re-streaming or re-probing.
func (b *FFmpegBridge) PrepareJobFromStream(
	ctx context.Context,
	declaredBytes int64,
	streamInput func(ctx context.Context, w io.Writer) error,
) (*PreparedVideoJob, error) {
	if b == nil || !b.Available() {
		return nil, ErrVideoBridgeUnavailable
	}
	if streamInput == nil {
		return nil, fmt.Errorf("%w: missing video stream reader", ErrInvalidMP4)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	reserveBytes := b.computeJobReserveBytes(declaredBytes)
	if !b.tryReserveTempQuota(reserveBytes) {
		return nil, ErrVideoBridgeBusy
	}

	var (
		jobDir  string
		success bool
	)
	defer func() {
		if !success {
			if jobDir != "" {
				_ = os.RemoveAll(jobDir)
				b.unregisterActiveJobDir(jobDir)
			}
			b.releaseTempQuota(reserveBytes)
		}
	}()

	if err := b.acquireSlot(ctx); err != nil {
		return nil, err
	}
	defer b.releaseSlot()

	if err := os.MkdirAll(b.cfg.TempDir, 0o700); err != nil {
		return nil, fmt.Errorf("%w: create temp dir: %v", ErrVideoBridgeUnavailable, err)
	}
	jobDir = filepath.Join(b.cfg.TempDir, bridgeJobDirPrefix+uuid.NewString())
	if err := os.Mkdir(jobDir, 0o700); err != nil {
		jobDir = ""
		return nil, fmt.Errorf("%w: create job dir: %v", ErrVideoBridgeUnavailable, err)
	}
	b.registerActiveJobDir(jobDir)

	inPath := filepath.Join(jobDir, "in.mp4")
	if err := b.writeAndValidateInput(ctx, inPath, streamInput); err != nil {
		return nil, err
	}
	probe, err := b.runFFprobe(ctx, jobDir, inPath)
	if err != nil {
		return nil, err
	}

	success = true
	return &PreparedVideoJob{
		bridge:       b,
		jobDir:       jobDir,
		inPath:       inPath,
		probe:        probe,
		reserveBytes: reserveBytes,
	}, nil
}

// ValidateSegmentRange validates segment window parameters against ffprobe metadata
// and returns the clamped target frame count and effective sampling FPS.
func ValidateSegmentRange(
	meta VideoProbeInfo,
	startSec, endSec, fps float64,
	wantFrames, wantAudio bool,
) (targetFrames int, effectiveFPS float64, err error) {
	if meta.DurationSec <= 0 || math.IsNaN(meta.DurationSec) || math.IsInf(meta.DurationSec, 0) {
		return 0, 0, fmt.Errorf("%w: invalid video duration", ErrInvalidVideoSegmentRange)
	}
	if math.IsNaN(startSec) || math.IsInf(startSec, 0) || math.IsNaN(endSec) || math.IsInf(endSec, 0) {
		return 0, 0, fmt.Errorf("%w: start_seconds and end_seconds must be finite numbers", ErrInvalidVideoSegmentRange)
	}
	if startSec < 0 || endSec <= startSec || endSec > meta.DurationSec {
		return 0, 0, fmt.Errorf("%w: require 0 <= start_seconds (%.3f) < end_seconds (%.3f) <= duration (%.3f)", ErrInvalidVideoSegmentRange, startSec, endSec, meta.DurationSec)
	}
	if endSec-startSec < AgenticMinSegmentDurationSec {
		return 0, 0, fmt.Errorf("%w: segment span %.4fs is below minimum %.2fs", ErrInvalidVideoSegmentRange, endSec-startSec, AgenticMinSegmentDurationSec)
	}
	if !wantFrames && !wantAudio {
		return 0, 0, fmt.Errorf("%w: at least one modality (frames or audio) must be requested", ErrInvalidVideoSegmentRange)
	}
	if !wantFrames && wantAudio && !meta.HasAudio {
		return 0, 0, fmt.Errorf("%w: video has no audio track; request frames instead", ErrInvalidVideoSegmentRange)
	}

	videoDur := meta.effectiveVideoDurationSec()
	if wantFrames && !wantAudio && videoDur > 0 && startSec >= videoDur {
		return 0, 0, fmt.Errorf("%w: start_seconds (%.3f) exceeds video stream duration (%.3f)", ErrInvalidVideoSegmentRange, startSec, videoDur)
	}

	span := endSec - startSec
	if !wantFrames {
		return 0, 0, nil
	}
	frameSpan := span
	if videoDur > 0 && endSec > videoDur && videoDur > startSec {
		frameSpan = videoDur - startSec
	}

	if math.IsNaN(fps) || math.IsInf(fps, 0) || fps < 0 {
		return 0, 0, fmt.Errorf("%w: fps must be non-negative", ErrInvalidVideoSegmentRange)
	}
	if fps == 0 {
		targetFrames = int(math.Ceil(frameSpan))
		if targetFrames < 1 {
			targetFrames = 1
		}
		if targetFrames > AgenticMaxSegmentFrames {
			targetFrames = AgenticMaxSegmentFrames
		}
		effectiveFPS = float64(targetFrames) / frameSpan
	} else {
		if fps < agenticMinSegmentFPS || fps > agenticMaxSegmentFPS {
			return 0, 0, fmt.Errorf("%w: fps %.3f outside allowed range [%.2f, %.0f]", ErrInvalidVideoSegmentRange, fps, agenticMinSegmentFPS, agenticMaxSegmentFPS)
		}
		est := int(math.Ceil(frameSpan*fps - 1e-9))
		if est < 1 {
			est = 1
		}
		if est > AgenticMaxSegmentFrames {
			targetFrames = AgenticMaxSegmentFrames
			effectiveFPS = float64(AgenticMaxSegmentFrames) / frameSpan
		} else {
			targetFrames = est
			effectiveFPS = fps
		}
	}
	if meta.AvgFPS > 0 && effectiveFPS > meta.AvgFPS {
		effectiveFPS = meta.AvgFPS
	}
	if effectiveFPS < agenticMinSegmentFPS {
		effectiveFPS = agenticMinSegmentFPS
	}
	if effectiveFPS > MaxVideoAvgFPS {
		effectiveFPS = MaxVideoAvgFPS
	}
	return targetFrames, effectiveFPS, nil
}

// BuildFFmpegSegmentArgs constructs the sandbox-hardened FFmpeg argument vector
// for extracting a bounded [startSec, endSec) segment (<=12 frames <=768px JPEG
// and/or 16kHz 32kbps MP3 audio <=4 MiB).
func BuildFFmpegSegmentArgs(
	inPath, segDir string,
	meta VideoProbeInfo,
	startSec, endSec, fps float64,
	wantFrames, wantAudio bool,
) ([]string, int, float64, error) {
	targetFrames, effectiveFPS, err := ValidateSegmentRange(meta, startSec, endSec, fps, wantFrames, wantAudio)
	if err != nil {
		return nil, 0, 0, err
	}

	span := endSec - startSec
	args := []string{
		"-nostdin",
		"-hide_banner",
		"-loglevel", "error",
		"-filter_threads", "2",
		"-protocol_whitelist", "file",
		"-f", "mov,mp4",
		"-enable_drefs", "0",
		"-use_absolute_path", "0",
		"-dn",
		"-sn",
		"-threads", "2",
		"-ss", fmt.Sprintf("%.3f", startSec),
		"-t", fmt.Sprintf("%.3f", span),
		"-i", inPath,
	}

	if wantFrames {
		args = append(args,
			"-map", fmt.Sprintf("0:%d", meta.VideoStreamIndex),
			"-an",
			"-dn",
			"-sn",
			"-threads", "2",
			"-vf", fmt.Sprintf("fps=%.6f,scale='min(%d,iw)':-2", effectiveFPS, MaxFrameWidthPx),
			"-fps_mode", "vfr",
			"-frames:v", strconv.Itoa(targetFrames),
			"-q:v", "5",
			"-f", "image2",
			filepath.Join(segDir, "frame_%02d.jpg"),
		)
	}

	if wantAudio && meta.HasAudio {
		args = append(args,
			"-map", fmt.Sprintf("0:%d", meta.AudioStreamIndex),
			"-vn",
			"-dn",
			"-sn",
			"-threads", "2",
			"-ac", "1",
			"-ar", "16000",
			"-b:a", "32k",
			"-c:a", "libmp3lame",
			"-t", fmt.Sprintf("%.3f", span),
			"-fs", "4M",
			"-f", "mp3",
			filepath.Join(segDir, "audio.mp3"),
		)
	}

	return args, targetFrames, effectiveFPS, nil
}

// ExtractSegment extracts frames (<=12, <=768px JPEG) and/or audio (16kHz 32kbps
// MP3, <=4 MiB) for the requested [startSec, endSec) segment using the full PR-3
// sandbox (bwrap + /etc/alternatives + /etc/ld.so.cache + nice -n 15 +
// prlimit --as=2GiB + sanitized env + Setpgid kill + concurrency semaphore).
func (b *FFmpegBridge) ExtractSegment(
	ctx context.Context,
	jobDir, inPath string,
	meta VideoProbeInfo,
	startSec, endSec, fps float64,
	wantFrames, wantAudio bool,
) (*ExtractedVideoSegment, error) {
	return b.ExtractSegmentWithBudget(ctx, jobDir, inPath, meta, startSec, endSec, fps, wantFrames, wantAudio, AgenticMaxTotalMediaBytes)
}

// ExtractSegmentWithBudget behaves like ExtractSegment while enforcing an
// incremental remaining raw-media byte budget before reading each extracted file.
func (b *FFmpegBridge) ExtractSegmentWithBudget(
	ctx context.Context,
	jobDir, inPath string,
	meta VideoProbeInfo,
	startSec, endSec, fps float64,
	wantFrames, wantAudio bool,
	maxMediaBytes int64,
) (*ExtractedVideoSegment, error) {
	if b == nil || !b.Available() {
		return nil, ErrVideoBridgeUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if maxMediaBytes <= 0 {
		return nil, ErrVideoAgenticMediaBudgetExceeded
	}
	effectiveBudget := AgenticMaxTotalMediaBytes
	if maxMediaBytes < effectiveBudget {
		effectiveBudget = maxMediaBytes
	}
	cleanJobDir := filepath.Clean(strings.TrimSpace(jobDir))
	cleanInPath := filepath.Clean(strings.TrimSpace(inPath))
	if cleanJobDir == "" || cleanInPath == "" {
		return nil, fmt.Errorf("%w: missing jobDir or inPath", ErrVideoExtractFailed)
	}
	rel, relErr := filepath.Rel(cleanJobDir, cleanInPath)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("%w: input path must stay within job directory", ErrVideoExtractFailed)
	}

	// Validate parameters before acquiring a concurrency slot or touching disk.
	if _, _, err := ValidateSegmentRange(meta, startSec, endSec, fps, wantFrames, wantAudio); err != nil {
		return nil, err
	}

	if err := b.acquireSlot(ctx); err != nil {
		return nil, err
	}
	defer b.releaseSlot()

	segDir, err := os.MkdirTemp(cleanJobDir, "seg-")
	if err != nil {
		return nil, fmt.Errorf("%w: create segment dir: %v", ErrVideoExtractFailed, err)
	}
	defer func() { _ = os.RemoveAll(segDir) }()

	args, _, effectiveFPS, err := BuildFFmpegSegmentArgs(cleanInPath, segDir, meta, startSec, endSec, fps, wantFrames, wantAudio)
	if err != nil {
		return nil, err
	}

	ffCtx, cancel := context.WithTimeout(ctx, b.cfg.FFmpegTimeout)
	defer cancel()

	cmd := b.buildCommand(ffCtx, b.BwrapAvailable(), cleanJobDir, b.cfg.FFmpegPath, args)
	var stdout, stderr limitedBuffer
	stdout.limit = DefaultFFmpegStderrCapBytes
	stderr.limit = DefaultFFmpegStderrCapBytes
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if runErr := b.runCommand(ffCtx, cmd); runErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if ffCtx.Err() == context.DeadlineExceeded {
			return nil, ErrVideoExtractTimeout
		}
		return nil, fmt.Errorf("%w: ffmpeg segment decode failed", ErrVideoExtractFailed)
	}

	span := endSec - startSec
	var (
		frames          []ExtractedVideoFrame
		totalMediaBytes int64
	)
	if wantFrames {
		entries, readDirErr := os.ReadDir(segDir)
		if readDirErr != nil {
			return nil, fmt.Errorf("%w: read segment frames", ErrVideoExtractFailed)
		}
		var frameNames []string
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasPrefix(name, "frame_") && strings.HasSuffix(name, ".jpg") {
				frameNames = append(frameNames, name)
			}
		}
		sort.Strings(frameNames)
		if len(frameNames) > AgenticMaxSegmentFrames {
			frameNames = frameNames[:AgenticMaxSegmentFrames]
		}
		frames = make([]ExtractedVideoFrame, 0, len(frameNames))
		for i, name := range frameNames {
			rem := effectiveBudget - totalMediaBytes
			if rem <= 0 {
				return nil, ErrVideoAgenticMediaBudgetExceeded
			}
			frameLimit := b.cfg.MaxFrameBytes
			if rem < frameLimit {
				frameLimit = rem
			}
			data, readErr := readBoundedFile(filepath.Join(segDir, name), frameLimit)
			if readErr != nil {
				if errors.Is(readErr, errFileTooLarge) {
					if rem < b.cfg.MaxFrameBytes {
						return nil, ErrVideoAgenticMediaBudgetExceeded
					}
					return nil, fmt.Errorf("%w: extracted segment frame exceeds %d bytes", ErrVideoExpandedBodyTooLarge, b.cfg.MaxFrameBytes)
				}
				return nil, fmt.Errorf("%w: read segment frame", ErrVideoExtractFailed)
			}
			if len(data) < 2 || data[0] != 0xFF || data[1] != 0xD8 {
				return nil, fmt.Errorf("%w: extracted segment frame is not valid JPEG", ErrVideoExtractFailed)
			}
			totalMediaBytes += int64(len(data))
			if totalMediaBytes > effectiveBudget {
				return nil, ErrVideoAgenticMediaBudgetExceeded
			}
			frameEndSec := endSec
			if videoDur := meta.effectiveVideoDurationSec(); videoDur > 0 && frameEndSec > videoDur {
				frameEndSec = videoDur
			}
			frameSpan := frameEndSec - startSec
			if frameSpan <= 0 {
				frameSpan = span
				frameEndSec = endSec
			}
			ts := startSec + (float64(i)+0.5)*frameSpan/float64(len(frameNames))
			if ts > frameEndSec {
				ts = frameEndSec
			}
			frames = append(frames, ExtractedVideoFrame{
				TimestampSec: ts,
				Label:        FormatFrameTimestamp(ts),
				JPEG:         data,
			})
		}
	}

	var (
		audioMP3         []byte
		hasAudio         bool
		audioDurationSec float64
	)
	if wantAudio && meta.HasAudio {
		audioPath := filepath.Join(segDir, "audio.mp3")
		if info, statErr := os.Stat(audioPath); statErr == nil && !info.IsDir() && info.Size() > 0 {
			rem := effectiveBudget - totalMediaBytes
			if rem <= 0 {
				return nil, ErrVideoAgenticMediaBudgetExceeded
			}
			maxSegAudio := AgenticMaxSegmentAudioBytes
			if b.cfg.MaxAudioBytes > 0 && b.cfg.MaxAudioBytes < maxSegAudio {
				maxSegAudio = b.cfg.MaxAudioBytes
			}
			readLimit := maxSegAudio
			if rem < readLimit {
				readLimit = rem
			}
			data, readErr := readBoundedFile(audioPath, readLimit)
			if readErr != nil {
				if errors.Is(readErr, errFileTooLarge) {
					if rem < maxSegAudio {
						return nil, ErrVideoAgenticMediaBudgetExceeded
					}
					return nil, fmt.Errorf("%w: extracted segment audio exceeds %d bytes", ErrVideoExpandedBodyTooLarge, maxSegAudio)
				}
				return nil, fmt.Errorf("%w: read segment audio", ErrVideoExtractFailed)
			}
			if len(data) > 0 {
				totalMediaBytes += int64(len(data))
				if totalMediaBytes > effectiveBudget {
					return nil, ErrVideoAgenticMediaBudgetExceeded
				}
				audioMP3 = data
				hasAudio = true
				audioDurationSec = span
				if meta.AudioDurationSec > 0 && endSec > meta.AudioDurationSec {
					avail := meta.AudioDurationSec - startSec
					if avail < 0 {
						avail = 0
					}
					if avail < audioDurationSec {
						audioDurationSec = avail
					}
				}
			}
		}
	}

	if len(frames) == 0 && !hasAudio {
		return nil, fmt.Errorf("%w: no frames or audio extracted for segment [%.3f, %.3f)", ErrVideoExtractFailed, startSec, endSec)
	}

	return &ExtractedVideoSegment{
		StartSec:         startSec,
		EndSec:           endSec,
		FPS:              effectiveFPS,
		Frames:           frames,
		HasAudio:         hasAudio,
		AudioMP3:         audioMP3,
		AudioDurationSec: audioDurationSec,
		TotalMediaBytes:  totalMediaBytes,
	}, nil
}
