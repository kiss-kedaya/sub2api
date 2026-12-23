package openaivideo

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

const (
	// DefaultFFmpegPath / DefaultFFprobePath / DefaultBwrapPath / DefaultBridgeTempDir
	// match the Debian 13 production toolchain layout.
	DefaultFFmpegPath    = "/usr/bin/ffmpeg"
	DefaultFFprobePath   = "/usr/bin/ffprobe"
	DefaultBwrapPath     = "/usr/bin/bwrap"
	DefaultNicePath      = "/usr/bin/nice"
	DefaultPrlimitPath   = "/usr/bin/prlimit"
	DefaultBridgeTempDir = "/opt/sub2api/tmp-vbridge"

	// DefaultNiceLevel lowers FFmpeg/FFprobe CPU priority on shared DB/gateway hosts.
	DefaultNiceLevel = 15
	// DefaultMaxAddressSpaceBytes caps child virtual memory at 2 GiB (prlimit --as=2147483648),
	// giving 64-core Debian 13 hosts headroom for FFmpeg shared libs + mjpeg/mp3 threads.
	DefaultMaxAddressSpaceBytes int64 = 2 << 30

	// DefaultBridgeMaxConcurrency protects high-baseline hosts (e.g. primary DB host).
	DefaultBridgeMaxConcurrency = 2
	// DefaultBridgeQueueTimeout returns 503 + Retry-After: 5 when all slots stay busy.
	DefaultBridgeQueueTimeout = 5 * time.Second
	// DefaultBridgeRetryAfterSeconds matches the Retry-After header for 503 busy responses.
	DefaultBridgeRetryAfterSeconds = 5

	// DefaultBridgeTempDirQuotaBytes caps total concurrent job reservations to 256 MiB.
	DefaultBridgeTempDirQuotaBytes int64 = 256 << 20
	// DefaultBridgePerJobReserveBytes caps a single job's temp-dir reservation to 48 MiB.
	DefaultBridgePerJobReserveBytes int64 = 48 << 20
	// minBridgePerJobReserveBytes prevents tiny inputs from bypassing quota accounting.
	minBridgePerJobReserveBytes int64 = 8 << 20
	// jobOutputHeadroomBytes accounts for extracted JPEG frames + MP3 audio beside in.mp4.
	jobOutputHeadroomBytes int64 = 16 << 20

	// DefaultFFprobeTimeout caps L2 metadata probing.
	DefaultFFprobeTimeout = 3 * time.Second
	// DefaultFFprobeMaxStdoutBytes caps ffprobe JSON stdout to 256 KiB.
	DefaultFFprobeMaxStdoutBytes int64 = 256 << 10
	// DefaultFFmpegTimeout caps L3 single-pass frame + audio extraction wall clock.
	DefaultFFmpegTimeout = 20 * time.Second
	// DefaultFFmpegStderrCapBytes bounds captured diagnostic stderr.
	DefaultFFmpegStderrCapBytes int64 = 8 << 10

	// L2 ffprobe hard safety limits.
	MinVideoDurationSec       = 0.1
	MaxVideoDurationSec       = 600.0
	MaxVideoWidth             = 4096
	MaxVideoHeight            = 4096
	MaxVideoPixels      int64 = 8847360 // 4096 * 2160
	MaxVideoStreams           = 8
	MaxVideoAvgFPS            = 120.0

	// L3 ffmpeg extraction bounds.
	MinExtractedFrames       = 8
	MaxExtractedFrames       = 16
	MaxFrameWidthPx          = 768
	DefaultMaxFrameBytes     = int64(1 << 20)  // 1 MiB per JPEG frame
	DefaultMaxAudioBytes     = int64(8 << 20)  // 8 MiB MP3 audio cap
	DefaultMaxExpandedBytes  = int64(20 << 20) // 20 MiB synthesized request body cap
	defaultProbeVersionLimit = 2 * time.Second

	// Bounded LRU artifact cache defaults (reused across retries within 15m staging TTL).
	DefaultArtifactCacheMaxEntries = 16
	DefaultArtifactCacheMaxBytes   = int64(32 << 20) // 32 MiB
	DefaultArtifactCacheTTL        = 5 * time.Minute

	// Orphan job directory sweeper defaults.
	DefaultOrphanSweepInterval = 5 * time.Minute
	DefaultOrphanMaxAge        = 10 * time.Minute
	bridgeJobDirPrefix         = "vbridge-"
)

var (
	// ErrVideoBridgeUnavailable indicates ffmpeg/ffprobe are unavailable on this node.
	ErrVideoBridgeUnavailable = errors.New("local video bridge is unavailable")
	// ErrVideoBridgeBusy indicates the concurrency semaphore or temp-dir quota is saturated (503 + Retry-After: 5).
	ErrVideoBridgeBusy = errors.New("video processing capacity is temporarily busy; please retry later")
	// ErrVideoProbeRejected indicates the MP4 violated L2 ffprobe safety bounds (400).
	ErrVideoProbeRejected = errors.New("video rejected by safety validation")
	// ErrVideoExtractTimeout indicates L3 ffmpeg exceeded its 20s wall-clock limit (504).
	ErrVideoExtractTimeout = errors.New("video processing timed out")
	// ErrVideoExtractFailed indicates L3 ffmpeg failed to extract usable frames/audio.
	ErrVideoExtractFailed = errors.New("video extraction failed")
	// ErrVideoExpandedBodyTooLarge indicates extracted media exceeds the 20 MiB request cap (400).
	ErrVideoExpandedBodyTooLarge = errors.New("expanded video payload exceeds maximum allowed size")
)

var allowedVideoCodecs = map[string]struct{}{
	"h264":  {},
	"hevc":  {},
	"vp8":   {},
	"vp9":   {},
	"av1":   {},
	"mpeg4": {},
}

var allowedAudioCodecs = map[string]struct{}{
	"aac":       {},
	"mp3":       {},
	"opus":      {},
	"vorbis":    {},
	"pcm_s16le": {},
	"flac":      {},
}

// FFmpegBridgeConfig configures the pure-Go (CGO_ENABLED=0) sandboxed FFmpeg bridge.
type FFmpegBridgeConfig struct {
	FFmpegPath           string
	FFprobePath          string
	BwrapPath            string
	NicePath             string
	PrlimitPath          string
	MaxAddressSpaceBytes int64
	TempDir              string
	MaxConcurrency       int
	QueueTimeout         time.Duration
	TempDirQuotaBytes    int64
	PerJobReserveBytes   int64
	MaxInputBytes        int64
	FFprobeTimeout       time.Duration
	FFprobeMaxStdout     int64
	FFmpegTimeout        time.Duration
	MaxFrameBytes        int64
	MaxAudioBytes        int64
	MaxExpandedBytes     int64
	CacheMaxEntries      int
	CacheMaxBytes        int64
	CacheTTL             time.Duration
	OrphanSweepInterval  time.Duration
	OrphanMaxAge         time.Duration

	// DisableBwrap explicitly opts out of bubblewrap sandboxing (intended for local dev/tests).
	DisableBwrap bool
	// RequireBwrap fails closed when BwrapPath does not exist on disk.
	RequireBwrap bool
	// DisableResourceLimits skips nice/prlimit wrapping (for tests where host binaries differ).
	DisableResourceLimits bool
	// DisableOrphanSweeper disables the background orphan-cleanup goroutine (for unit tests).
	DisableOrphanSweeper bool
	// SkipStartupProbe skips probing binaries on construction (for unit tests with custom runners).
	SkipStartupProbe bool
	// ForceBwrapAvailable forces bwrap wrapping when SkipStartupProbe is set (for unit tests).
	ForceBwrapAvailable bool
	// ForceResourceLimitsAvailable forces nice/prlimit wrapping when SkipStartupProbe is set (for unit tests).
	ForceResourceLimitsAvailable bool

	// CommandRunner optionally overrides subprocess execution in unit tests while
	// still receiving the exact *exec.Cmd (path, args, env, SysProcAttr) built by the bridge.
	CommandRunner func(ctx context.Context, cmd *exec.Cmd) error
	nowFunc       func() time.Time
}

// VideoProbeInfo holds validated L2 ffprobe metadata.
type VideoProbeInfo struct {
	DurationSec      float64
	VideoDurationSec float64
	Width            int
	Height           int
	AvgFPS           float64
	NBStreams        int
	VideoCodec       string
	VideoStreamIndex int
	HasAudio         bool
	AudioCodec       string
	AudioStreamIndex int
	AudioDurationSec float64
}

func (p VideoProbeInfo) effectiveVideoDurationSec() float64 {
	if p.VideoDurationSec > 0 && !math.IsNaN(p.VideoDurationSec) && !math.IsInf(p.VideoDurationSec, 0) {
		return p.VideoDurationSec
	}
	return p.DurationSec
}

// ExtractedVideoFrame holds one sampled JPEG frame and its formatted timestamp label.
type ExtractedVideoFrame struct {
	TimestampSec float64
	Label        string // e.g. "[Frame 00:05.3]"
	JPEG         []byte
}

// ExtractedVideoArtifacts holds immutable extracted frames + optional MP3 audio
// from a single-pass sandboxed FFmpeg run. Callers MUST treat byte slices as read-only.
type ExtractedVideoArtifacts struct {
	Probe            VideoProbeInfo
	Frames           []ExtractedVideoFrame
	HasAudio         bool
	AudioMP3         []byte
	AudioDurationSec float64
	TotalMediaBytes  int64
}

// FFmpegBridge executes L1 MP4 validation, L2 ffprobe safety validation, and L3
// sandboxed single-pass FFmpeg frame + audio extraction with bounded concurrency,
// atomic temp-dir quota, singleflight deduplication, and bounded LRU caching.
type FFmpegBridge struct {
	cfg               FFmpegBridgeConfig
	available         atomic.Bool
	bwrapAvailable    atomic.Bool
	niceAvailable     atomic.Bool
	prlimitAvailable  atomic.Bool
	bwrapProbeFailed  atomic.Bool
	tempDirInvalid    bool
	unavailableReason string

	sem           chan struct{}
	usedTempBytes atomic.Int64

	cache *artifactLRUCache

	flightsMu sync.Mutex
	flights   map[string]*sharedVideoFlight

	activeJobDirsMu sync.Mutex
	activeJobDirs   map[string]struct{}

	now func() time.Time

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

type sharedVideoFlight struct {
	waiters  int
	canceled bool
	cancel   context.CancelFunc
	done     chan struct{}
	result   *ExtractedVideoArtifacts
	err      error
}

// NewFFmpegBridge initializes the FFmpeg bridge, probes ffmpeg/ffprobe/bwrap
// availability without ever blocking startup, cleans stale orphan directories,
// and starts the periodic orphan sweeper.
func NewFFmpegBridge(cfg FFmpegBridgeConfig) *FFmpegBridge {
	cfg, tempDirInvalid := normalizeFFmpegBridgeConfig(cfg)
	b := &FFmpegBridge{
		cfg:            cfg,
		tempDirInvalid: tempDirInvalid,
		sem:            make(chan struct{}, cfg.MaxConcurrency),
		cache:          newArtifactLRUCache(cfg.CacheMaxEntries, cfg.CacheMaxBytes, cfg.CacheTTL, cfg.nowFunc),
		flights:        make(map[string]*sharedVideoFlight),
		activeJobDirs:  make(map[string]struct{}),
		now:            cfg.nowFunc,
		stopCh:         make(chan struct{}),
		doneCh:         make(chan struct{}),
	}

	if tempDirInvalid {
		b.unavailableReason = fmt.Sprintf("invalid video bridge temp dir %q", cfg.TempDir)
	} else if cfg.SkipStartupProbe {
		b.available.Store(true)
		b.bwrapAvailable.Store(!cfg.DisableBwrap && cfg.ForceBwrapAvailable && strings.TrimSpace(cfg.BwrapPath) != "")
		if !cfg.DisableResourceLimits && cfg.ForceResourceLimitsAvailable {
			b.niceAvailable.Store(strings.TrimSpace(cfg.NicePath) != "")
			b.prlimitAvailable.Store(strings.TrimSpace(cfg.PrlimitPath) != "" && cfg.MaxAddressSpaceBytes > 0)
		}
	} else {
		b.probeToolchain()
	}

	// Best-effort initial orphan sweep (non-fatal if temp dir does not exist yet).
	if !b.tempDirInvalid {
		_ = b.SweepOrphanDirs(b.now())
	}

	if !cfg.DisableOrphanSweeper && cfg.OrphanSweepInterval > 0 && !b.tempDirInvalid {
		go b.orphanSweepLoop()
	} else {
		close(b.doneCh)
	}

	return b
}

func cleanBinaryPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(p, "/") {
		return path.Clean(p)
	}
	return filepath.Clean(p)
}

func normalizeFFmpegBridgeConfig(cfg FFmpegBridgeConfig) (FFmpegBridgeConfig, bool) {
	if strings.TrimSpace(cfg.FFmpegPath) == "" {
		cfg.FFmpegPath = DefaultFFmpegPath
	} else {
		cfg.FFmpegPath = cleanBinaryPath(cfg.FFmpegPath)
	}
	if strings.TrimSpace(cfg.FFprobePath) == "" {
		cfg.FFprobePath = DefaultFFprobePath
	} else {
		cfg.FFprobePath = cleanBinaryPath(cfg.FFprobePath)
	}
	if !cfg.DisableBwrap {
		if strings.TrimSpace(cfg.BwrapPath) == "" && runtime.GOOS == "linux" {
			cfg.BwrapPath = DefaultBwrapPath
		} else if strings.TrimSpace(cfg.BwrapPath) != "" {
			cfg.BwrapPath = cleanBinaryPath(cfg.BwrapPath)
		}
	} else {
		cfg.BwrapPath = ""
	}
	if !cfg.DisableResourceLimits {
		if strings.TrimSpace(cfg.NicePath) == "" && (runtime.GOOS == "linux" || cfg.ForceResourceLimitsAvailable) {
			cfg.NicePath = DefaultNicePath
		} else if strings.TrimSpace(cfg.NicePath) != "" {
			cfg.NicePath = cleanBinaryPath(cfg.NicePath)
		}
		if strings.TrimSpace(cfg.PrlimitPath) == "" && (runtime.GOOS == "linux" || cfg.ForceResourceLimitsAvailable) {
			cfg.PrlimitPath = DefaultPrlimitPath
		} else if strings.TrimSpace(cfg.PrlimitPath) != "" {
			cfg.PrlimitPath = cleanBinaryPath(cfg.PrlimitPath)
		}
		if cfg.MaxAddressSpaceBytes <= 0 {
			cfg.MaxAddressSpaceBytes = DefaultMaxAddressSpaceBytes
		}
	}

	rawTemp := strings.TrimSpace(cfg.TempDir)
	if rawTemp == "" {
		rawTemp = DefaultBridgeTempDir
	}
	tempDirInvalid := false
	cleanedTemp := filepath.Clean(rawTemp)
	absTemp, absErr := filepath.Abs(cleanedTemp)
	if absErr != nil || absTemp == "" || absTemp == "/" || absTemp == filepath.VolumeName(absTemp)+string(filepath.Separator) {
		tempDirInvalid = true
		cfg.TempDir = cleanedTemp
	} else {
		cfg.TempDir = absTemp
	}

	if cfg.MaxConcurrency <= 0 {
		cfg.MaxConcurrency = DefaultBridgeMaxConcurrency
	}
	if cfg.QueueTimeout <= 0 {
		cfg.QueueTimeout = DefaultBridgeQueueTimeout
	}
	if cfg.TempDirQuotaBytes <= 0 {
		cfg.TempDirQuotaBytes = DefaultBridgeTempDirQuotaBytes
	}
	if cfg.PerJobReserveBytes <= 0 {
		cfg.PerJobReserveBytes = DefaultBridgePerJobReserveBytes
	}
	if cfg.PerJobReserveBytes > cfg.TempDirQuotaBytes {
		cfg.PerJobReserveBytes = cfg.TempDirQuotaBytes
	}
	if cfg.MaxInputBytes <= 0 {
		cfg.MaxInputBytes = DefaultMaxMP4Bytes
	}
	if cfg.FFprobeTimeout <= 0 {
		cfg.FFprobeTimeout = DefaultFFprobeTimeout
	}
	if cfg.FFprobeMaxStdout <= 0 {
		cfg.FFprobeMaxStdout = DefaultFFprobeMaxStdoutBytes
	}
	if cfg.FFmpegTimeout <= 0 {
		cfg.FFmpegTimeout = DefaultFFmpegTimeout
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = DefaultMaxFrameBytes
	}
	if cfg.MaxAudioBytes <= 0 {
		cfg.MaxAudioBytes = DefaultMaxAudioBytes
	}
	if cfg.MaxExpandedBytes <= 0 {
		cfg.MaxExpandedBytes = DefaultMaxExpandedBytes
	}
	if cfg.CacheMaxEntries <= 0 {
		cfg.CacheMaxEntries = DefaultArtifactCacheMaxEntries
	}
	if cfg.CacheMaxBytes <= 0 {
		cfg.CacheMaxBytes = DefaultArtifactCacheMaxBytes
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = DefaultArtifactCacheTTL
	}
	if cfg.OrphanSweepInterval <= 0 {
		cfg.OrphanSweepInterval = DefaultOrphanSweepInterval
	}
	if cfg.OrphanMaxAge <= 0 {
		cfg.OrphanMaxAge = DefaultOrphanMaxAge
	}
	if cfg.nowFunc == nil {
		cfg.nowFunc = time.Now
	}
	return cfg, tempDirInvalid
}

// Available reports whether ffmpeg and ffprobe passed startup probing.
func (b *FFmpegBridge) Available() bool {
	return b != nil && b.available.Load()
}

// BwrapAvailable reports whether bubblewrap kernel sandboxing passed startup probing.
func (b *FFmpegBridge) BwrapAvailable() bool {
	return b != nil && b.bwrapAvailable.Load()
}

// BwrapProbeFailed reports whether bwrap existed on disk but failed its startup
// sandbox probe, causing the bridge to fail closed instead of running unsandboxed.
func (b *FFmpegBridge) BwrapProbeFailed() bool {
	return b != nil && b.bwrapProbeFailed.Load()
}

// UnavailableReason returns a diagnostic reason when Available() is false.
func (b *FFmpegBridge) UnavailableReason() string {
	if b == nil {
		return "bridge is nil"
	}
	return b.unavailableReason
}

// Close stops the background orphan sweeper goroutine cleanly.
func (b *FFmpegBridge) Close() error {
	if b == nil {
		return nil
	}
	b.stopOnce.Do(func() {
		close(b.stopCh)
	})
	<-b.doneCh
	return nil
}

func (b *FFmpegBridge) orphanSweepLoop() {
	defer close(b.doneCh)
	ticker := time.NewTicker(b.cfg.OrphanSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-b.stopCh:
			return
		case <-ticker.C:
			_ = b.SweepOrphanDirs(b.now())
		}
	}
}

func (b *FFmpegBridge) registerActiveJobDir(jobDir string) {
	if b == nil || jobDir == "" {
		return
	}
	name := filepath.Base(filepath.Clean(jobDir))
	b.activeJobDirsMu.Lock()
	if b.activeJobDirs == nil {
		b.activeJobDirs = make(map[string]struct{})
	}
	b.activeJobDirs[name] = struct{}{}
	b.activeJobDirsMu.Unlock()
}

func (b *FFmpegBridge) unregisterActiveJobDir(jobDir string) {
	if b == nil || jobDir == "" {
		return
	}
	name := filepath.Base(filepath.Clean(jobDir))
	b.activeJobDirsMu.Lock()
	delete(b.activeJobDirs, name)
	b.activeJobDirsMu.Unlock()
}

func (b *FFmpegBridge) isActiveJobDir(name string) bool {
	if b == nil || name == "" {
		return false
	}
	b.activeJobDirsMu.Lock()
	_, ok := b.activeJobDirs[name]
	b.activeJobDirsMu.Unlock()
	return ok
}

// SweepOrphanDirs removes stale vbridge-* job directories older than OrphanMaxAge,
// skipping directories belonging to active extraction or agentic jobs.
func (b *FFmpegBridge) SweepOrphanDirs(now time.Time) int {
	if b == nil || strings.TrimSpace(b.cfg.TempDir) == "" {
		return 0
	}
	entries, err := os.ReadDir(b.cfg.TempDir)
	if err != nil {
		return 0
	}
	removed := 0
	cutoff := now.Add(-b.cfg.OrphanMaxAge)
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !strings.HasPrefix(name, bridgeJobDirPrefix) {
			continue
		}
		if b.isActiveJobDir(name) {
			continue
		}
		info, statErr := entry.Info()
		if statErr != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if rmErr := os.RemoveAll(filepath.Join(b.cfg.TempDir, name)); rmErr == nil {
				removed++
			}
		}
	}
	return removed
}

func (b *FFmpegBridge) probeToolchain() {
	if b.tempDirInvalid {
		b.available.Store(false)
		b.bwrapAvailable.Store(false)
		return
	}
	if !isExecutableFile(b.cfg.FFmpegPath) || !isExecutableFile(b.cfg.FFprobePath) {
		b.available.Store(false)
		b.bwrapAvailable.Store(false)
		b.unavailableReason = "ffmpeg or ffprobe binary not found"
		return
	}

	if err := os.MkdirAll(b.cfg.TempDir, 0o700); err != nil {
		b.available.Store(false)
		b.bwrapAvailable.Store(false)
		b.unavailableReason = fmt.Sprintf("cannot initialize temp dir %q: %v", b.cfg.TempDir, err)
		return
	}
	probeDir, err := os.MkdirTemp(b.cfg.TempDir, bridgeJobDirPrefix+"probe-")
	if err != nil {
		b.available.Store(false)
		b.bwrapAvailable.Store(false)
		b.unavailableReason = fmt.Sprintf("cannot create probe dir in %q: %v", b.cfg.TempDir, err)
		return
	}
	defer func() { _ = os.RemoveAll(probeDir) }()

	useNice := !b.cfg.DisableResourceLimits && b.cfg.NicePath != "" && isExecutableFile(b.cfg.NicePath)
	usePrlimit := !b.cfg.DisableResourceLimits && b.cfg.PrlimitPath != "" && b.cfg.MaxAddressSpaceBytes > 0 && isExecutableFile(b.cfg.PrlimitPath)
	b.niceAvailable.Store(useNice)
	b.prlimitAvailable.Store(usePrlimit)

	// Fail-closed bwrap invariant: when BwrapPath exists on disk, bwrap MUST
	// succeed; never silently downgrade to unsandboxed host execution.
	useBwrap := false
	if !b.cfg.DisableBwrap && b.cfg.BwrapPath != "" {
		if isExecutableFile(b.cfg.BwrapPath) {
			useBwrap = true
		} else if b.cfg.RequireBwrap {
			b.available.Store(false)
			b.bwrapAvailable.Store(false)
			b.bwrapProbeFailed.Store(true)
			b.unavailableReason = fmt.Sprintf("required bwrap binary %q not found", b.cfg.BwrapPath)
			return
		}
	}

	if useBwrap {
		if !b.probeBinary(true, probeDir, b.cfg.FFprobePath) || !b.probeBinary(true, probeDir, b.cfg.FFmpegPath) {
			b.available.Store(false)
			b.bwrapAvailable.Store(false)
			b.bwrapProbeFailed.Store(true)
			b.unavailableReason = fmt.Sprintf("bwrap sandbox probe failed for %q; refusing unsandboxed fallback", b.cfg.BwrapPath)
			return
		}
		b.bwrapAvailable.Store(true)
		b.available.Store(true)
		return
	}

	b.bwrapAvailable.Store(false)
	if !b.probeBinary(false, probeDir, b.cfg.FFprobePath) || !b.probeBinary(false, probeDir, b.cfg.FFmpegPath) {
		b.available.Store(false)
		b.unavailableReason = "ffmpeg or ffprobe version probe failed"
		return
	}
	b.available.Store(true)
}

func (b *FFmpegBridge) probeBinary(useBwrap bool, probeDir, binPath string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), defaultProbeVersionLimit)
	defer cancel()
	cmd := b.buildCommand(ctx, useBwrap, probeDir, binPath, []string{"-version"})
	var outBuf limitedBuffer
	outBuf.limit = 4096
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	return b.runCommand(ctx, cmd) == nil
}

func isExecutableFile(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return false
	}
	return true
}

// BuildBwrapArgs returns the Debian 13 verified golden bubblewrap argument list
// wrapping binaryPath + toolArgs inside a network-isolated, read-only rootfs
// with ONLY jobDir writable. Always binds /etc/alternatives and /etc/ld.so.cache
// so dynamic libraries (e.g. libblas.so.3/liblapack.so.3) resolve cleanly.
func BuildBwrapArgs(jobDir, binaryPath string, toolArgs []string) []string {
	args := make([]string, 0, 27+len(toolArgs))
	args = append(args,
		"--unshare-all",
		"--new-session",
		"--die-with-parent",
		"--ro-bind", "/usr", "/usr",
		"--symlink", "usr/bin", "/bin",
		"--symlink", "usr/lib", "/lib",
		"--symlink", "usr/lib64", "/lib64",
		"--ro-bind", "/etc/alternatives", "/etc/alternatives",
		"--ro-bind", "/etc/ld.so.cache", "/etc/ld.so.cache",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
		"--bind", jobDir, jobDir,
		binaryPath,
	)
	args = append(args, toolArgs...)
	return args
}

// BuildSanitizedCommandEnv constructs a strictly isolated child environment
// so ffmpeg/ffprobe/bwrap never inherit DB, Redis, JWT, or upstream API secrets,
// while bounding glibc malloc arenas and OpenBLAS/OMP thread pools on high-core hosts.
func BuildSanitizedCommandEnv(jobDir string) []string {
	return []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + jobDir,
		"TMPDIR=" + jobDir,
		"MALLOC_ARENA_MAX=2",
		"OPENBLAS_NUM_THREADS=1",
		"OMP_NUM_THREADS=1",
	}
}

// BuildFFprobeArgs constructs the hardened L2 ffprobe invocation arguments.
// Passes -threads 2 and explicit -i before inPath to prevent flag injection.
func BuildFFprobeArgs(inPath string) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-protocol_whitelist", "file",
		"-f", "mov,mp4",
		"-enable_drefs", "0",
		"-use_absolute_path", "0",
		"-threads", "2",
		"-show_format",
		"-show_streams",
		"-of", "json",
		"-i", inPath,
	}
}

// BuildResourceLimitedCommand wraps binaryPath + toolArgs with Linux nice -n 15
// and prlimit --as=<maxASBytes> -- when configured, protecting shared DB/gateway
// hosts from CPU starvation and virtual-memory spikes during video decoding.
func BuildResourceLimitedCommand(nicePath, prlimitPath string, maxASBytes int64, binaryPath string, toolArgs []string) (string, []string) {
	execBin := binaryPath
	execArgs := toolArgs
	if strings.TrimSpace(prlimitPath) != "" && maxASBytes > 0 {
		wrapped := make([]string, 0, 3+len(execArgs))
		wrapped = append(wrapped, fmt.Sprintf("--as=%d", maxASBytes), "--", execBin)
		wrapped = append(wrapped, execArgs...)
		execBin = prlimitPath
		execArgs = wrapped
	}
	if strings.TrimSpace(nicePath) != "" {
		wrapped := make([]string, 0, 3+len(execArgs))
		wrapped = append(wrapped, "-n", strconv.Itoa(DefaultNiceLevel), execBin)
		wrapped = append(wrapped, execArgs...)
		execBin = nicePath
		execArgs = wrapped
	}
	return execBin, execArgs
}

// BuildFFmpegArgs constructs the hardened L3 single-pass ffmpeg command that
// extracts 8-16 adaptive JPEG frames (<=768px, -q:v 5, -fps_mode vfr) and, when
// probe.HasAudio is true, mono 16kHz 32kbps MP3 audio (capped at 600s / 8 MiB).
func BuildFFmpegArgs(inPath, jobDir string, probe VideoProbeInfo) ([]string, int) {
	return BuildFFmpegArgsWithOptions(inPath, jobDir, probe, true)
}

// BuildFFmpegArgsWithOptions mirrors BuildFFmpegArgs while allowing callers to
// omit audio extraction (frames-only mode) when includeAudio is false.
func BuildFFmpegArgsWithOptions(inPath, jobDir string, probe VideoProbeInfo, includeAudio bool) ([]string, int) {
	videoDurSec := probe.effectiveVideoDurationSec()
	targetFrames := AdaptiveFrameCount(videoDurSec)
	sampleFPS := computeSampleFPS(videoDurSec, probe.AvgFPS, targetFrames)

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
		"-i", inPath,
		"-map", fmt.Sprintf("0:%d", probe.VideoStreamIndex),
		"-an",
		"-dn",
		"-sn",
		"-threads", "2",
		"-vf", fmt.Sprintf("fps=%.6f,scale='min(%d,iw)':-2", sampleFPS, MaxFrameWidthPx),
		"-fps_mode", "vfr",
		"-t", "600",
		"-frames:v", strconv.Itoa(targetFrames),
		"-q:v", "5",
		"-f", "image2",
		filepath.Join(jobDir, "frame_%02d.jpg"),
	}

	if includeAudio && probe.HasAudio {
		args = append(args,
			"-map", fmt.Sprintf("0:%d", probe.AudioStreamIndex),
			"-vn",
			"-dn",
			"-sn",
			"-threads", "2",
			"-ac", "1",
			"-ar", "16000",
			"-b:a", "32k",
			"-c:a", "libmp3lame",
			"-t", "600",
			"-fs", "8M",
			"-f", "mp3",
			filepath.Join(jobDir, "audio.mp3"),
		)
	}

	return args, targetFrames
}

func (b *FFmpegBridge) buildCommand(ctx context.Context, useBwrap bool, jobDir, binaryPath string, toolArgs []string) *exec.Cmd {
	nicePath := ""
	if b.niceAvailable.Load() {
		nicePath = b.cfg.NicePath
	}
	prlimitPath := ""
	if b.prlimitAvailable.Load() {
		prlimitPath = b.cfg.PrlimitPath
	}
	innerBin, innerArgs := BuildResourceLimitedCommand(nicePath, prlimitPath, b.cfg.MaxAddressSpaceBytes, binaryPath, toolArgs)

	var cmd *exec.Cmd
	if useBwrap && strings.TrimSpace(b.cfg.BwrapPath) != "" {
		bwrapArgs := BuildBwrapArgs(jobDir, innerBin, innerArgs)
		cmd = exec.CommandContext(ctx, b.cfg.BwrapPath, bwrapArgs...)
	} else {
		cmd = exec.CommandContext(ctx, innerBin, innerArgs...)
	}
	cmd.Dir = jobDir
	cmd.Stdin = nil
	cmd.Env = BuildSanitizedCommandEnv(jobDir)
	configureBridgeCommandProcessGroup(cmd)
	return cmd
}

func (b *FFmpegBridge) runCommand(ctx context.Context, cmd *exec.Cmd) error {
	if b.cfg.CommandRunner != nil {
		return b.cfg.CommandRunner(ctx, cmd)
	}
	err := cmd.Run()
	if err != nil {
		_ = killBridgeCommandProcessTree(cmd)
	}
	return err
}

// ExtractFromStream runs L1 MP4 validation, L2 ffprobe validation, and L3
// single-pass FFmpeg extraction for a staged MP4 stream, using bounded LRU
// caching and waiter-aware singleflight keyed by cacheKey (tenant + file_id + sha256).
func (b *FFmpegBridge) ExtractFromStream(
	ctx context.Context,
	cacheKey string,
	declaredBytes int64,
	streamInput func(ctx context.Context, w io.Writer) error,
) (*ExtractedVideoArtifacts, error) {
	return b.ExtractFromStreamWithOptions(ctx, cacheKey, declaredBytes, streamInput, true)
}

// ExtractFromStreamWithOptions mirrors ExtractFromStream while allowing callers
// to omit audio extraction (includeAudio=false). When includeAudio is false and
// a full artifact is already cached under cacheKey, its frames are reused with
// zero FFmpeg work; uncached frames-only runs store under cacheKey+":noaudio"
// so full-audio callers are never poisoned.
func (b *FFmpegBridge) ExtractFromStreamWithOptions(
	ctx context.Context,
	cacheKey string,
	declaredBytes int64,
	streamInput func(ctx context.Context, w io.Writer) error,
	includeAudio bool,
) (*ExtractedVideoArtifacts, error) {
	if b == nil || !b.Available() {
		return nil, ErrVideoBridgeUnavailable
	}
	if streamInput == nil {
		return nil, fmt.Errorf("%w: missing video stream reader", ErrInvalidMP4)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if cacheKey != "" {
		if cached, ok := b.cache.Get(cacheKey); ok {
			if includeAudio {
				return cached, nil
			}
			return cloneArtifactsWithoutAudio(cached), nil
		}
		effectiveKey := cacheKey
		if !includeAudio {
			effectiveKey = cacheKey + ":noaudio"
			if cached, ok := b.cache.Get(effectiveKey); ok {
				return cached, nil
			}
		}
		return b.extractSingleflightWithOptions(ctx, effectiveKey, declaredBytes, streamInput, includeAudio)
	}
	return b.extractUncachedWithOptions(ctx, declaredBytes, streamInput, includeAudio)
}

func cloneArtifactsWithoutAudio(src *ExtractedVideoArtifacts) *ExtractedVideoArtifacts {
	if src == nil {
		return nil
	}
	var frameBytes int64
	for _, f := range src.Frames {
		frameBytes += int64(len(f.JPEG))
	}
	return &ExtractedVideoArtifacts{
		Probe:            src.Probe,
		Frames:           src.Frames,
		HasAudio:         false,
		AudioMP3:         nil,
		AudioDurationSec: 0,
		TotalMediaBytes:  frameBytes,
	}
}

func (b *FFmpegBridge) extractSingleflightWithOptions(
	ctx context.Context,
	cacheKey string,
	declaredBytes int64,
	streamInput func(ctx context.Context, w io.Writer) error,
	includeAudio bool,
) (*ExtractedVideoArtifacts, error) {
	b.flightsMu.Lock()
	flight, joined := b.flights[cacheKey]
	if joined && flight.canceled {
		joined = false
	}
	if !joined {
		workTimeout := b.cfg.QueueTimeout + b.cfg.FFprobeTimeout + b.cfg.FFmpegTimeout + 5*time.Second
		workCtx, cancel := context.WithTimeout(context.Background(), workTimeout)
		flight = &sharedVideoFlight{
			waiters: 1,
			cancel:  cancel,
			done:    make(chan struct{}),
		}
		b.flights[cacheKey] = flight
		b.flightsMu.Unlock()

		go func() {
			defer func() {
				if r := recover(); r != nil {
					flight.result = nil
					flight.err = fmt.Errorf("%w: internal extraction panic: %v", ErrVideoExtractFailed, r)
				}
				cancel()
				// Remove from active flights map BEFORE unblocking waiters so an
				// immediate retry after a failed flight cannot join the stale entry.
				b.flightsMu.Lock()
				if b.flights[cacheKey] == flight {
					delete(b.flights, cacheKey)
				}
				b.flightsMu.Unlock()
				close(flight.done)
			}()
			res, err := b.extractUncachedWithOptions(workCtx, declaredBytes, streamInput, includeAudio)
			if err == nil && res != nil {
				b.cache.Put(cacheKey, res)
			}
			flight.result = res
			flight.err = err
		}()
	} else {
		flight.waiters++
		b.flightsMu.Unlock()
	}

	select {
	case <-flight.done:
		return flight.result, flight.err
	case <-ctx.Done():
		b.flightsMu.Lock()
		flight.waiters--
		shouldCancel := false
		if flight.waiters <= 0 && !flight.canceled {
			flight.canceled = true
			if b.flights[cacheKey] == flight {
				delete(b.flights, cacheKey)
			}
			shouldCancel = true
		}
		b.flightsMu.Unlock()
		if shouldCancel {
			flight.cancel()
		}
		return nil, ctx.Err()
	}
}

func (b *FFmpegBridge) extractUncachedWithOptions(
	ctx context.Context,
	declaredBytes int64,
	streamInput func(ctx context.Context, w io.Writer) error,
	includeAudio bool,
) (*ExtractedVideoArtifacts, error) {
	if err := b.acquireSlot(ctx); err != nil {
		return nil, err
	}
	defer b.releaseSlot()

	reserveBytes := b.computeJobReserveBytes(declaredBytes)
	if !b.tryReserveTempQuota(reserveBytes) {
		return nil, ErrVideoBridgeBusy
	}
	defer b.releaseTempQuota(reserveBytes)

	if err := os.MkdirAll(b.cfg.TempDir, 0o700); err != nil {
		return nil, fmt.Errorf("%w: create temp dir: %v", ErrVideoBridgeUnavailable, err)
	}
	jobDir := filepath.Join(b.cfg.TempDir, bridgeJobDirPrefix+uuid.NewString())
	if err := os.Mkdir(jobDir, 0o700); err != nil {
		return nil, fmt.Errorf("%w: create job dir: %v", ErrVideoBridgeUnavailable, err)
	}
	b.registerActiveJobDir(jobDir)
	defer func() {
		_ = os.RemoveAll(jobDir)
		b.unregisterActiveJobDir(jobDir)
	}()

	inPath := filepath.Join(jobDir, "in.mp4")

	// L1: stream chunks from staging Redis directly to disk while validating
	// ISO BMFF structure in O(1) RAM (~2 MiB peak heap).
	if err := b.writeAndValidateInput(ctx, inPath, streamInput); err != nil {
		return nil, err
	}

	// L2: ffprobe hard safety validation (3s timeout, <=256 KiB stdout).
	probe, err := b.runFFprobe(ctx, jobDir, inPath)
	if err != nil {
		return nil, err
	}

	// L3: single-pass ffmpeg adaptive frame + optional MP3 audio extraction (<=20s).
	return b.runFFmpegExtractWithOptions(ctx, jobDir, inPath, probe, includeAudio)
}

func (b *FFmpegBridge) acquireSlot(ctx context.Context) error {
	select {
	case b.sem <- struct{}{}:
		return nil
	default:
	}

	timer := time.NewTimer(b.cfg.QueueTimeout)
	defer timer.Stop()

	select {
	case b.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ErrVideoBridgeBusy
	}
}

func (b *FFmpegBridge) releaseSlot() {
	select {
	case <-b.sem:
	default:
	}
}

func (b *FFmpegBridge) computeJobReserveBytes(declaredBytes int64) int64 {
	if declaredBytes > 0 {
		inBytes := declaredBytes
		if b.cfg.MaxInputBytes > 0 && inBytes > b.cfg.MaxInputBytes {
			inBytes = b.cfg.MaxInputBytes
		}
		var reserve int64
		if inBytes > math.MaxInt64-jobOutputHeadroomBytes {
			reserve = math.MaxInt64
		} else {
			reserve = inBytes + jobOutputHeadroomBytes
		}
		if reserve < minBridgePerJobReserveBytes {
			reserve = minBridgePerJobReserveBytes
		}
		return reserve
	}
	reserve := b.cfg.PerJobReserveBytes
	if b.cfg.MaxInputBytes > 0 && b.cfg.MaxInputBytes <= math.MaxInt64-jobOutputHeadroomBytes {
		if admitted := b.cfg.MaxInputBytes + jobOutputHeadroomBytes; admitted > reserve {
			reserve = admitted
		}
	}
	if reserve <= 0 {
		reserve = minBridgePerJobReserveBytes
	}
	return reserve
}

func (b *FFmpegBridge) tryReserveTempQuota(bytes int64) bool {
	for {
		cur := b.usedTempBytes.Load()
		if cur+bytes > b.cfg.TempDirQuotaBytes {
			return false
		}
		if b.usedTempBytes.CompareAndSwap(cur, cur+bytes) {
			return true
		}
	}
}

func (b *FFmpegBridge) releaseTempQuota(bytes int64) {
	for {
		cur := b.usedTempBytes.Load()
		next := cur - bytes
		if next < 0 {
			next = 0
		}
		if b.usedTempBytes.CompareAndSwap(cur, next) {
			return
		}
	}
}

func (b *FFmpegBridge) writeAndValidateInput(
	ctx context.Context,
	inPath string,
	streamInput func(ctx context.Context, w io.Writer) error,
) error {
	f, err := os.OpenFile(inPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("%w: create input file: %v", ErrVideoBridgeUnavailable, err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
	}()

	pr, pw := io.Pipe()
	valDone := make(chan error, 1)
	go func() {
		_, vErr := ValidateMP4(pr, b.cfg.MaxInputBytes)
		_ = pr.CloseWithError(vErr)
		valDone <- vErr
	}()

	lw := &boundedWriter{w: f, limit: b.cfg.MaxInputBytes}
	mw := io.MultiWriter(lw, pw)
	streamErr := streamInput(ctx, mw)
	_ = pw.CloseWithError(streamErr)
	valErr := <-valDone

	closeErr := f.Close()
	closed = true

	if lw.exceeded {
		return fmt.Errorf("%w: file exceeds maximum allowed size of %d bytes", ErrInvalidMP4, b.cfg.MaxInputBytes)
	}
	// Preserve upstream stream errors (e.g. expired staged chunks 404, staging
	// Redis unavailable 503, context cancellation) rather than masking them as
	// ErrInvalidMP4 from the abruptly closed validation pipe.
	if streamErr != nil && !errors.Is(streamErr, ErrInvalidMP4) && !errors.Is(streamErr, io.ErrClosedPipe) {
		return streamErr
	}
	if valErr != nil && errors.Is(valErr, ErrInvalidMP4) {
		return valErr
	}
	if streamErr != nil {
		return streamErr
	}
	if valErr != nil {
		return valErr
	}
	if closeErr != nil {
		return fmt.Errorf("%w: close input file: %v", ErrVideoBridgeUnavailable, closeErr)
	}
	return nil
}

type ffprobeOutput struct {
	Format  ffprobeFormat   `json:"format"`
	Streams []ffprobeStream `json:"streams"`
}

type ffprobeFormat struct {
	Duration  string `json:"duration"`
	NBStreams int    `json:"nb_streams"`
}

type ffprobeDisposition struct {
	AttachedPic int `json:"attached_pic"`
}

type ffprobeStream struct {
	Index        int                `json:"index"`
	CodecType    string             `json:"codec_type"`
	CodecName    string             `json:"codec_name"`
	Width        int                `json:"width"`
	Height       int                `json:"height"`
	CodedWidth   int                `json:"coded_width"`
	CodedHeight  int                `json:"coded_height"`
	AvgFrameRate string             `json:"avg_frame_rate"`
	Duration     string             `json:"duration"`
	Disposition  ffprobeDisposition `json:"disposition"`
}

func (b *FFmpegBridge) runFFprobe(ctx context.Context, jobDir, inPath string) (VideoProbeInfo, error) {
	probeCtx, cancel := context.WithTimeout(ctx, b.cfg.FFprobeTimeout)
	defer cancel()

	args := BuildFFprobeArgs(inPath)
	cmd := b.buildCommand(probeCtx, b.BwrapAvailable(), jobDir, b.cfg.FFprobePath, args)

	stdout := &limitedBuffer{limit: b.cfg.FFprobeMaxStdout}
	stderr := &limitedBuffer{limit: DefaultFFmpegStderrCapBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := b.runCommand(probeCtx, cmd)
	if stdout.overflowed {
		return VideoProbeInfo{}, fmt.Errorf("%w: ffprobe metadata output exceeded %d bytes", ErrVideoProbeRejected, b.cfg.FFprobeMaxStdout)
	}
	if err != nil {
		if ctx.Err() != nil {
			return VideoProbeInfo{}, ctx.Err()
		}
		if probeCtx.Err() == context.DeadlineExceeded {
			return VideoProbeInfo{}, fmt.Errorf("%w: ffprobe timed out", ErrVideoProbeRejected)
		}
		return VideoProbeInfo{}, fmt.Errorf("%w: unable to inspect MP4 streams", ErrVideoProbeRejected)
	}

	return ParseAndValidateFFprobeJSON(stdout.Bytes())
}

// ParseAndValidateFFprobeJSON parses ffprobe JSON output and enforces all L2
// safety invariants: duration, resolution, pixel count, stream count, FPS, and
// strict video/audio codec allowlists.
func ParseAndValidateFFprobeJSON(raw []byte) (VideoProbeInfo, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return VideoProbeInfo{}, fmt.Errorf("%w: empty ffprobe output", ErrVideoProbeRejected)
	}
	var out ffprobeOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return VideoProbeInfo{}, fmt.Errorf("%w: malformed ffprobe JSON", ErrVideoProbeRejected)
	}

	nbStreams := len(out.Streams)
	if out.Format.NBStreams > nbStreams {
		nbStreams = out.Format.NBStreams
	}
	if nbStreams <= 0 || nbStreams > MaxVideoStreams {
		return VideoProbeInfo{}, fmt.Errorf("%w: stream count %d exceeds allowed range [1, %d]", ErrVideoProbeRejected, nbStreams, MaxVideoStreams)
	}

	var (
		hasVideo       bool
		videoStreamIdx int
		videoCodec     string
		videoWidth     int
		videoHeight    int
		videoAvgFPS    float64
		videoDurSec    float64
		hasAudio       bool
		audioStreamIdx int
		audioCodec     string
		audioDurSec    float64
	)

	for _, s := range out.Streams {
		codecType := strings.ToLower(strings.TrimSpace(s.CodecType))
		codecName := strings.ToLower(strings.TrimSpace(s.CodecName))

		switch codecType {
		case "video":
			// Validate dimensions on every video stream (including attached_pic) to
			// prevent pixel-bomb decoders from hiding behind a secondary stream.
			if err := validateVideoDimensions(s.Width, s.Height, s.CodedWidth, s.CodedHeight); err != nil {
				return VideoProbeInfo{}, err
			}
			if s.Disposition.AttachedPic != 0 {
				continue
			}
			if _, ok := allowedVideoCodecs[codecName]; !ok {
				return VideoProbeInfo{}, fmt.Errorf("%w: unsupported video codec %q", ErrVideoProbeRejected, codecName)
			}
			fps, err := parseFFprobeFrameRate(s.AvgFrameRate)
			if err != nil {
				return VideoProbeInfo{}, err
			}
			if fps > MaxVideoAvgFPS {
				return VideoProbeInfo{}, fmt.Errorf("%w: video avg_frame_rate %.2f exceeds maximum %.0f", ErrVideoProbeRejected, fps, MaxVideoAvgFPS)
			}
			if !hasVideo {
				hasVideo = true
				videoStreamIdx = s.Index
				videoCodec = codecName
				videoWidth = s.Width
				videoHeight = s.Height
				videoAvgFPS = fps
				if d, ok := parsePositiveFiniteFloat(s.Duration); ok {
					videoDurSec = d
				}
			}

		case "audio":
			if _, ok := allowedAudioCodecs[codecName]; !ok {
				return VideoProbeInfo{}, fmt.Errorf("%w: unsupported audio codec %q", ErrVideoProbeRejected, codecName)
			}
			if !hasAudio {
				hasAudio = true
				audioStreamIdx = s.Index
				audioCodec = codecName
				if d, ok := parsePositiveFiniteFloat(s.Duration); ok {
					audioDurSec = d
				}
			}
		}
	}

	if !hasVideo {
		return VideoProbeInfo{}, fmt.Errorf("%w: no decodable video stream found", ErrVideoProbeRejected)
	}

	durSec, ok := parsePositiveFiniteFloat(out.Format.Duration)
	if !ok {
		durSec = videoDurSec
	}
	if math.IsNaN(durSec) || math.IsInf(durSec, 0) || durSec < MinVideoDurationSec || durSec > MaxVideoDurationSec {
		return VideoProbeInfo{}, fmt.Errorf("%w: video duration %.3fs outside allowed range [%.1fs, %.0fs]", ErrVideoProbeRejected, durSec, MinVideoDurationSec, MaxVideoDurationSec)
	}

	if videoDurSec <= 0 || videoDurSec > durSec {
		videoDurSec = durSec
	}
	if videoDurSec > MaxVideoDurationSec {
		videoDurSec = MaxVideoDurationSec
	}

	if hasAudio {
		if audioDurSec <= 0 || audioDurSec > durSec {
			audioDurSec = durSec
		}
		if audioDurSec > MaxVideoDurationSec {
			audioDurSec = MaxVideoDurationSec
		}
	}

	return VideoProbeInfo{
		DurationSec:      durSec,
		VideoDurationSec: videoDurSec,
		Width:            videoWidth,
		Height:           videoHeight,
		AvgFPS:           videoAvgFPS,
		NBStreams:        nbStreams,
		VideoCodec:       videoCodec,
		VideoStreamIndex: videoStreamIdx,
		HasAudio:         hasAudio,
		AudioCodec:       audioCodec,
		AudioStreamIndex: audioStreamIdx,
		AudioDurationSec: audioDurSec,
	}, nil
}

func validateVideoDimensions(width, height, codedWidth, codedHeight int) error {
	if width <= 0 || height <= 0 {
		return fmt.Errorf("%w: invalid video dimensions %dx%d", ErrVideoProbeRejected, width, height)
	}
	if width > MaxVideoWidth || height > MaxVideoHeight || int64(width)*int64(height) > MaxVideoPixels {
		return fmt.Errorf("%w: video resolution %dx%d exceeds maximum %dx%d (%d pixels)", ErrVideoProbeRejected, width, height, MaxVideoWidth, MaxVideoHeight, MaxVideoPixels)
	}
	if codedWidth > 0 || codedHeight > 0 {
		if codedWidth > MaxVideoWidth || codedHeight > MaxVideoHeight || int64(codedWidth)*int64(codedHeight) > MaxVideoPixels {
			return fmt.Errorf("%w: video coded resolution %dx%d exceeds safety bounds", ErrVideoProbeRejected, codedWidth, codedHeight)
		}
	}
	return nil
}

func parseFFprobeFrameRate(raw string) (float64, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "N/A" || s == "0/0" || s == "0" {
		return 0, nil
	}
	if slash := strings.IndexByte(s, '/'); slash >= 0 {
		num, err1 := strconv.ParseFloat(strings.TrimSpace(s[:slash]), 64)
		den, err2 := strconv.ParseFloat(strings.TrimSpace(s[slash+1:]), 64)
		if err1 != nil || err2 != nil || math.IsNaN(num) || math.IsInf(num, 0) || math.IsNaN(den) || math.IsInf(den, 0) || num < 0 || den < 0 {
			return 0, fmt.Errorf("%w: invalid avg_frame_rate %q", ErrVideoProbeRejected, raw)
		}
		if den == 0 {
			if num == 0 {
				return 0, nil
			}
			return 0, fmt.Errorf("%w: invalid avg_frame_rate %q", ErrVideoProbeRejected, raw)
		}
		return num / den, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, fmt.Errorf("%w: invalid avg_frame_rate %q", ErrVideoProbeRejected, raw)
	}
	return v, nil
}

func parsePositiveFiniteFloat(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "N/A") {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0, false
	}
	return v, true
}

// AdaptiveFrameCount picks 8-16 frames smoothly based on video duration.
func AdaptiveFrameCount(durationSec float64) int {
	if durationSec <= 8 {
		return MinExtractedFrames
	}
	if durationSec <= 60 {
		n := 8 + int(math.Round((durationSec-8.0)/52.0*4.0))
		if n < MinExtractedFrames {
			return MinExtractedFrames
		}
		if n > 12 {
			return 12
		}
		return n
	}
	n := 12 + int(math.Round((durationSec-60.0)/540.0*4.0))
	if n < 12 {
		return 12
	}
	if n > MaxExtractedFrames {
		return MaxExtractedFrames
	}
	return n
}

func computeSampleFPS(durationSec, avgFPS float64, targetFrames int) float64 {
	if durationSec <= 0 {
		durationSec = 1
	}
	rate := float64(targetFrames) / durationSec
	if avgFPS > 0 && rate > avgFPS {
		rate = avgFPS
	}
	if rate < 0.01 {
		rate = 0.01
	}
	if rate > MaxVideoAvgFPS {
		rate = MaxVideoAvgFPS
	}
	return rate
}

// FormatFrameTimestamp formats a frame timestamp in seconds as "[Frame mm:ss.s]".
func FormatFrameTimestamp(tsSec float64) string {
	if math.IsNaN(tsSec) || math.IsInf(tsSec, 0) || tsSec < 0 {
		tsSec = 0
	}
	tenths := int(math.Round(tsSec * 10.0))
	mins := tenths / 600
	remTenths := tenths % 600
	return fmt.Sprintf("[Frame %02d:%02d.%d]", mins, remTenths/10, remTenths%10)
}

func (b *FFmpegBridge) runFFmpegExtract(ctx context.Context, jobDir, inPath string, probe VideoProbeInfo) (*ExtractedVideoArtifacts, error) {
	return b.runFFmpegExtractWithOptions(ctx, jobDir, inPath, probe, true)
}

func (b *FFmpegBridge) runFFmpegExtractWithOptions(ctx context.Context, jobDir, inPath string, probe VideoProbeInfo, includeAudio bool) (*ExtractedVideoArtifacts, error) {
	ffCtx, cancel := context.WithTimeout(ctx, b.cfg.FFmpegTimeout)
	defer cancel()

	args, _ := BuildFFmpegArgsWithOptions(inPath, jobDir, probe, includeAudio)
	cmd := b.buildCommand(ffCtx, b.BwrapAvailable(), jobDir, b.cfg.FFmpegPath, args)

	var stdout, stderr limitedBuffer
	stdout.limit = DefaultFFmpegStderrCapBytes
	stderr.limit = DefaultFFmpegStderrCapBytes
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := b.runCommand(ffCtx, cmd); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if ffCtx.Err() == context.DeadlineExceeded {
			return nil, ErrVideoExtractTimeout
		}
		return nil, fmt.Errorf("%w: ffmpeg decode failed", ErrVideoExtractFailed)
	}

	entries, err := os.ReadDir(jobDir)
	if err != nil {
		return nil, fmt.Errorf("%w: read extracted frames", ErrVideoExtractFailed)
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
	if len(frameNames) == 0 {
		return nil, fmt.Errorf("%w: no video frames extracted", ErrVideoExtractFailed)
	}
	if len(frameNames) > MaxExtractedFrames {
		frameNames = frameNames[:MaxExtractedFrames]
	}

	// Base64 expands raw bytes by ~4/3; keep raw media well under the 20 MiB request cap.
	maxRawMediaBytes := (b.cfg.MaxExpandedBytes * 3) / 4

	frames := make([]ExtractedVideoFrame, 0, len(frameNames))
	var totalMediaBytes int64
	frameCount := len(frameNames)
	videoDurSec := probe.effectiveVideoDurationSec()
	for i, name := range frameNames {
		data, readErr := readBoundedFile(filepath.Join(jobDir, name), b.cfg.MaxFrameBytes)
		if readErr != nil {
			if errors.Is(readErr, errFileTooLarge) {
				return nil, fmt.Errorf("%w: extracted frame exceeds %d bytes", ErrVideoExpandedBodyTooLarge, b.cfg.MaxFrameBytes)
			}
			return nil, fmt.Errorf("%w: read extracted frame", ErrVideoExtractFailed)
		}
		if len(data) < 2 || data[0] != 0xFF || data[1] != 0xD8 {
			return nil, fmt.Errorf("%w: extracted frame is not valid JPEG", ErrVideoExtractFailed)
		}
		totalMediaBytes += int64(len(data))
		if totalMediaBytes > maxRawMediaBytes {
			return nil, fmt.Errorf("%w: extracted video frames exceed request size budget", ErrVideoExpandedBodyTooLarge)
		}
		ts := (float64(i) + 0.5) * videoDurSec / float64(frameCount)
		if ts > videoDurSec {
			ts = videoDurSec
		}
		frames = append(frames, ExtractedVideoFrame{
			TimestampSec: ts,
			Label:        FormatFrameTimestamp(ts),
			JPEG:         data,
		})
	}

	var audioMP3 []byte
	hasAudio := false
	audioDurSec := 0.0
	if includeAudio && probe.HasAudio {
		audioPath := filepath.Join(jobDir, "audio.mp3")
		if info, statErr := os.Stat(audioPath); statErr == nil && !info.IsDir() && info.Size() > 0 {
			data, readErr := readBoundedFile(audioPath, b.cfg.MaxAudioBytes)
			if readErr != nil {
				if errors.Is(readErr, errFileTooLarge) {
					return nil, fmt.Errorf("%w: extracted audio exceeds %d bytes", ErrVideoExpandedBodyTooLarge, b.cfg.MaxAudioBytes)
				}
				return nil, fmt.Errorf("%w: read extracted audio", ErrVideoExtractFailed)
			}
			if len(data) > 0 {
				totalMediaBytes += int64(len(data))
				if totalMediaBytes > maxRawMediaBytes {
					return nil, fmt.Errorf("%w: extracted video and audio exceed request size budget", ErrVideoExpandedBodyTooLarge)
				}
				audioMP3 = data
				hasAudio = true
				audioDurSec = probe.AudioDurationSec
				if audioDurSec <= 0 {
					audioDurSec = probe.DurationSec
				}
			}
		}
	}

	return &ExtractedVideoArtifacts{
		Probe:            probe,
		Frames:           frames,
		HasAudio:         hasAudio,
		AudioMP3:         audioMP3,
		AudioDurationSec: audioDurSec,
		TotalMediaBytes:  totalMediaBytes,
	}, nil
}

var errFileTooLarge = errors.New("file exceeds maximum allowed bytes")

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	if info, statErr := f.Stat(); statErr == nil && info.Size() > maxBytes {
		return nil, errFileTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errFileTooLarge
	}
	return data, nil
}

type boundedWriter struct {
	w        io.Writer
	limit    int64
	written  int64
	exceeded bool
}

func (bw *boundedWriter) Write(p []byte) (int, error) {
	if bw.limit > 0 && bw.written+int64(len(p)) > bw.limit {
		bw.exceeded = true
		return 0, errFileTooLarge
	}
	n, err := bw.w.Write(p)
	bw.written += int64(n)
	return n, err
}

type limitedBuffer struct {
	buf        bytes.Buffer
	limit      int64
	overflowed bool
}

func (lb *limitedBuffer) Write(p []byte) (int, error) {
	if lb.limit <= 0 {
		return lb.buf.Write(p)
	}
	rem := lb.limit - int64(lb.buf.Len())
	if rem <= 0 {
		lb.overflowed = true
		return len(p), nil
	}
	if int64(len(p)) > rem {
		_, _ = lb.buf.Write(p[:rem])
		lb.overflowed = true
		return len(p), nil
	}
	return lb.buf.Write(p)
}

func (lb *limitedBuffer) Bytes() []byte {
	return lb.buf.Bytes()
}

// artifactLRUCache is a thread-safe bounded-entry, bounded-byte TTL LRU cache
// for immutable ExtractedVideoArtifacts.
type artifactLRUCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	ttl        time.Duration
	now        func() time.Time

	totalBytes int64
	ll         *list.List
	entries    map[string]*list.Element
}

type artifactCacheItem struct {
	key       string
	value     *ExtractedVideoArtifacts
	bytes     int64
	expiresAt time.Time
}

func newArtifactLRUCache(maxEntries int, maxBytes int64, ttl time.Duration, now func() time.Time) *artifactLRUCache {
	if now == nil {
		now = time.Now
	}
	return &artifactLRUCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ttl:        ttl,
		now:        now,
		ll:         list.New(),
		entries:    make(map[string]*list.Element, maxEntries),
	}
}

func (c *artifactLRUCache) Get(key string) (*ExtractedVideoArtifacts, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	item, ok := elem.Value.(*artifactCacheItem)
	if !ok || item == nil {
		delete(c.entries, key)
		c.ll.Remove(elem)
		return nil, false
	}
	if !c.now().Before(item.expiresAt) {
		c.removeElementLocked(elem)
		return nil, false
	}
	c.ll.MoveToFront(elem)
	return item.value, true
}

func (c *artifactLRUCache) Put(key string, val *ExtractedVideoArtifacts) {
	if c == nil || key == "" || val == nil || c.maxEntries <= 0 || c.maxBytes <= 0 || c.ttl <= 0 {
		return
	}
	size := val.TotalMediaBytes
	if size <= 0 {
		size = 1
	}
	if size > c.maxBytes {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	c.pruneExpiredLocked(now)

	if elem, ok := c.entries[key]; ok {
		c.removeElementLocked(elem)
	}

	for len(c.entries) >= c.maxEntries || c.totalBytes+size > c.maxBytes {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.removeElementLocked(back)
	}

	item := &artifactCacheItem{
		key:       key,
		value:     val,
		bytes:     size,
		expiresAt: now.Add(c.ttl),
	}
	elem := c.ll.PushFront(item)
	c.entries[key] = elem
	c.totalBytes += size
}

func (c *artifactLRUCache) pruneExpiredLocked(now time.Time) {
	for elem := c.ll.Back(); elem != nil; {
		prev := elem.Prev()
		item, ok := elem.Value.(*artifactCacheItem)
		if !ok || item == nil || !now.Before(item.expiresAt) {
			c.removeElementLocked(elem)
		}
		elem = prev
	}
}

func (c *artifactLRUCache) removeElementLocked(elem *list.Element) {
	item, ok := elem.Value.(*artifactCacheItem)
	if !ok || item == nil {
		c.ll.Remove(elem)
		return
	}
	delete(c.entries, item.key)
	c.ll.Remove(elem)
	c.totalBytes -= item.bytes
	if c.totalBytes < 0 {
		c.totalBytes = 0
	}
}
