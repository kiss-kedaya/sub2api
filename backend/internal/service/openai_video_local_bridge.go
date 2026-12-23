package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

const (
	// OpenAIVideoBridgeTokensPerFrame is the conservative lower-bound input
	// token floor per <=768px extracted JPEG frame (85 base + 170 single-tile
	// vision cost = 255 tokens/frame). Prevents severe under-billing when
	// incomplete-usage and balance-preauth estimators fold base64 data URIs.
	OpenAIVideoBridgeTokensPerFrame = 255

	// OpenAIVideoBridgeAudioTokensPerSecond is the calibrated input token rate
	// for mono 16kHz 32kbps MP3 audio tracks (~32 tokens/sec, calibrated to
	// empirical gpt-6.3-astra audio input token measurements).
	OpenAIVideoBridgeAudioTokensPerSecond = 32

	// OpenAIVideoBridgeInflightBytesPerToken mirrors the byte-to-token divisor
	// used by billing_inflight_reservation.go so handlers can inject
	// MediaInputTokenFloor into tokenInflightEstimate without coupling structs.
	OpenAIVideoBridgeInflightBytesPerToken = inflightInputBytesPerTokenEstimate

	// DefaultOpenAIVideoBridgeMaxExpandedBodyBytes caps the rewritten JSON
	// request body size after base64 frame + audio expansion (20 MiB).
	DefaultOpenAIVideoBridgeMaxExpandedBodyBytes int64 = openaivideo.DefaultMaxExpandedBytes
)

// OpenAIVideoBridgeAudioPartRef identifies a single bridge-generated
// input_audio part (and its paired metadata header part) inside an expanded
// Responses payload so frames-only fallback removes ONLY bridge-generated audio
// and preserves any user-authored input_audio parts in mixed or merged messages.
type OpenAIVideoBridgeAudioPartRef struct {
	InputIndex        int
	ContentIndex      int
	MetadataPartIndex int
}

// OpenAIVideoBridgeExpandResult contains the rewritten Responses JSON body and
// routing/billing metadata produced by the local FFmpeg single-pass video bridge.
type OpenAIVideoBridgeExpandResult struct {
	ExpandedBody         []byte
	HasAudio             bool
	AudioDropped         bool
	FrameCount           int
	AudioDurationSec     float64
	MediaInputTokenFloor int
	GeneratedAudioParts  []OpenAIVideoBridgeAudioPartRef
}

// OpenAIVideoLocalRouteOptions controls optional audio omission / fallback
// policy when expanding staged MP4 videos into single-pass or agentic routes.
type OpenAIVideoLocalRouteOptions struct {
	OmitAudio       bool
	AudioOmitNotice string
}

// OpenAIVideoBridgeDetailedExpander extends OpenAIVideoBridgeExpander with
// audio presence and calibrated MediaInputTokenFloor metadata so handlers can
// route silent videos to audio-vetoed accounts and enforce zero-underbilling.
type OpenAIVideoBridgeDetailedExpander interface {
	OpenAIVideoBridgeExpander
	ExpandStagedVideoRequestDetailed(ctx context.Context, tenant OpenAIFileTenant, pinned *OpenAIFilePinnedResolution, body []byte) (*OpenAIVideoBridgeExpandResult, bool, error)
}

// ComputeVideoBridgeMediaInputTokenFloor computes the calibrated input-token
// lower bound for extracted video frames and optional MP3 audio duration.
func ComputeVideoBridgeMediaInputTokenFloor(frameCount int, hasAudio bool, audioDurationSec float64) int {
	tokens := 0
	if frameCount > 0 {
		tokens += frameCount * OpenAIVideoBridgeTokensPerFrame
	}
	if hasAudio && audioDurationSec > 0 && !math.IsNaN(audioDurationSec) && !math.IsInf(audioDurationSec, 0) {
		audioTokens := int(math.Ceil(audioDurationSec * OpenAIVideoBridgeAudioTokensPerSecond))
		if audioTokens < OpenAIVideoBridgeAudioTokensPerSecond {
			audioTokens = OpenAIVideoBridgeAudioTokensPerSecond
		}
		tokens += audioTokens
	}
	return tokens
}

// WithoutOpenAISIWCCapabilityMask derives a context with dropMask removed from
// both required SIWC capabilities and any attached capability gate.
func WithoutOpenAISIWCCapabilityMask(ctx context.Context, dropMask OpenAISIWCCapabilityMask) context.Context {
	return withoutOpenAISIWCCapabilityMask(ctx, dropMask)
}

// OpenAISIWCRequiredCapabilitiesFromContext returns the active SIWC capability
// bitmask attached to ctx.
func OpenAISIWCRequiredCapabilitiesFromContext(ctx context.Context) OpenAISIWCCapabilityMask {
	return openAISIWCRequiredCapabilitiesFromContext(ctx)
}

// ExpandStagedVideoRequestDetailed invokes the installed video bridge expander
// when VideoBridgeEnabled is true, returning full audio + MediaInputTokenFloor
// metadata when supported and degrading cleanly for basic expanders.
func (s *OpenAIGatewayService) ExpandStagedVideoRequestDetailed(
	ctx context.Context,
	tenant OpenAIFileTenant,
	pinned *OpenAIFilePinnedResolution,
	body []byte,
) (*OpenAIVideoBridgeExpandResult, bool, error) {
	if s == nil || !s.VideoBridgeEnabled() || s.videoBridgeExpander == nil {
		return nil, false, nil
	}
	if detailed, ok := s.videoBridgeExpander.(OpenAIVideoBridgeDetailedExpander); ok {
		return detailed.ExpandStagedVideoRequestDetailed(ctx, tenant, pinned, body)
	}
	expanded, handled, err := s.videoBridgeExpander.ExpandStagedVideoRequest(ctx, tenant, pinned, body)
	if err != nil || !handled {
		return nil, handled, err
	}
	return &OpenAIVideoBridgeExpandResult{
		ExpandedBody: expanded,
	}, true, nil
}

// LocalFFmpegVideoBridgeExpander implements OpenAIVideoBridgeDetailedExpander
// using the sandboxed pure-Go FFmpegBridge to expand gateway-staged MP4
// input_video_reference requests into single-pass Responses user image+audio
// messages before account selection.
type LocalFFmpegVideoBridgeExpander struct {
	stageStore           OpenAIVideoStageStore
	bridge               *openaivideo.FFmpegBridge
	maxExpandedBodyBytes int64
}

var _ OpenAIVideoBridgeDetailedExpander = (*LocalFFmpegVideoBridgeExpander)(nil)
var _ io.Closer = (*LocalFFmpegVideoBridgeExpander)(nil)

// NewLocalFFmpegVideoBridgeExpander builds and probes the local FFmpeg video
// bridge expander from GatewayConfig. Returns nil (fail-closed, zero startup
// blocking) when VideoBridgeEnabled is false, mode disables local execution,
// stageStore is nil, or ffmpeg/ffprobe are absent on the host.
func NewLocalFFmpegVideoBridgeExpander(cfg *config.Config, stageStore OpenAIVideoStageStore) *LocalFFmpegVideoBridgeExpander {
	if cfg == nil || !cfg.Gateway.VideoBridgeEnabled || stageStore == nil {
		return nil
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.Gateway.VideoBridgeMode))
	switch mode {
	case "", "auto", "local", "local_ffmpeg", "agentic_ffmpeg":
	default:
		return nil
	}

	bridge := openaivideo.NewFFmpegBridge(openaivideo.FFmpegBridgeConfig{
		FFmpegPath:     cfg.Gateway.VideoBridgeFFmpegPath,
		FFprobePath:    cfg.Gateway.VideoBridgeFFprobePath,
		BwrapPath:      cfg.Gateway.VideoBridgeBwrapPath,
		TempDir:        cfg.Gateway.VideoBridgeTempDir,
		MaxConcurrency: cfg.Gateway.VideoBridgeMaxConcurrency,
		MaxInputBytes:  cfg.Gateway.VideoStageMaxFileBytes,
	})
	if !bridge.Available() {
		reason := bridge.UnavailableReason()
		bwrapFailed := bridge.BwrapProbeFailed()
		_ = bridge.Close()
		if bwrapFailed {
			logger.L().Error("openai_video_local_bridge.disabled_bwrap_sandbox_failed",
				zap.String("bwrap_path", cfg.Gateway.VideoBridgeBwrapPath),
				zap.String("temp_dir", cfg.Gateway.VideoBridgeTempDir),
				zap.String("reason", reason),
			)
		} else {
			logger.L().Warn("openai_video_local_bridge.disabled_toolchain_unavailable",
				zap.String("ffmpeg_path", cfg.Gateway.VideoBridgeFFmpegPath),
				zap.String("ffprobe_path", cfg.Gateway.VideoBridgeFFprobePath),
				zap.String("reason", reason),
			)
		}
		return nil
	}
	logger.L().Info("openai_video_local_bridge.enabled",
		zap.Bool("bwrap_sandbox", bridge.BwrapAvailable()),
		zap.Int("max_concurrency", cfg.Gateway.VideoBridgeMaxConcurrency),
		zap.String("temp_dir", cfg.Gateway.VideoBridgeTempDir),
	)
	return NewLocalFFmpegVideoBridgeExpanderWithBridge(stageStore, bridge, DefaultOpenAIVideoBridgeMaxExpandedBodyBytes)
}

// NewLocalFFmpegVideoBridgeExpanderWithBridge creates an expander backed by an
// explicit FFmpegBridge (intended for unit tests and custom wiring).
func NewLocalFFmpegVideoBridgeExpanderWithBridge(
	stageStore OpenAIVideoStageStore,
	bridge *openaivideo.FFmpegBridge,
	maxExpandedBodyBytes int64,
) *LocalFFmpegVideoBridgeExpander {
	if stageStore == nil || bridge == nil {
		return nil
	}
	if maxExpandedBodyBytes <= 0 {
		maxExpandedBodyBytes = DefaultOpenAIVideoBridgeMaxExpandedBodyBytes
	}
	return &LocalFFmpegVideoBridgeExpander{
		stageStore:           stageStore,
		bridge:               bridge,
		maxExpandedBodyBytes: maxExpandedBodyBytes,
	}
}

// Close releases background orphan-cleanup resources owned by the FFmpegBridge.
func (e *LocalFFmpegVideoBridgeExpander) Close() error {
	if e == nil || e.bridge == nil {
		return nil
	}
	return e.bridge.Close()
}

// Bridge exposes the underlying sandboxed FFmpegBridge for agentic segment extraction.
func (e *LocalFFmpegVideoBridgeExpander) Bridge() *openaivideo.FFmpegBridge {
	if e == nil {
		return nil
	}
	return e.bridge
}

// StageStore exposes the cross-node staging store backing this expander.
func (e *LocalFFmpegVideoBridgeExpander) StageStore() OpenAIVideoStageStore {
	if e == nil {
		return nil
	}
	return e.stageStore
}

// ExpandStagedVideoRequest satisfies OpenAIVideoBridgeExpander.
func (e *LocalFFmpegVideoBridgeExpander) ExpandStagedVideoRequest(
	ctx context.Context,
	tenant OpenAIFileTenant,
	pinned *OpenAIFilePinnedResolution,
	body []byte,
) ([]byte, bool, error) {
	res, handled, err := e.ExpandStagedVideoRequestDetailed(ctx, tenant, pinned, body)
	if err != nil || !handled || res == nil {
		return nil, handled, err
	}
	return res.ExpandedBody, true, nil
}

// ExpandStagedVideoRequestDetailed extracts frames and optional audio for all
// staged input_video_reference(execution:"server") entries, splices user
// multimodal segments into input[], strips server video_read from tools[] and
// conflicting tool_choice values, enforces the 20 MiB payload ceiling, and
// returns calibrated MediaInputTokenFloor + HasAudio metadata.
func (e *LocalFFmpegVideoBridgeExpander) ExpandStagedVideoRequestDetailed(
	ctx context.Context,
	tenant OpenAIFileTenant,
	pinned *OpenAIFilePinnedResolution,
	body []byte,
) (*OpenAIVideoBridgeExpandResult, bool, error) {
	return e.ExpandStagedVideoRequestDetailedWithOptions(ctx, tenant, pinned, body, OpenAIVideoLocalRouteOptions{})
}

// ExpandStagedVideoRequestDetailedWithOptions mirrors ExpandStagedVideoRequestDetailed
// while honoring OmitAudio (skipping FFmpeg audio extraction and input_audio
// attachment when audio is disabled or known unsupported).
func (e *LocalFFmpegVideoBridgeExpander) ExpandStagedVideoRequestDetailedWithOptions(
	ctx context.Context,
	tenant OpenAIFileTenant,
	pinned *OpenAIFilePinnedResolution,
	body []byte,
	opts OpenAIVideoLocalRouteOptions,
) (*OpenAIVideoBridgeExpandResult, bool, error) {
	if e == nil || e.stageStore == nil || e.bridge == nil || !e.bridge.Available() {
		return nil, false, nil
	}
	recordsByID, err := collectStagedMP4Records(pinned)
	if err != nil {
		return nil, false, err
	}
	if len(recordsByID) == 0 {
		return nil, false, nil
	}

	includeAudio := !opts.OmitAudio
	// Cache extracted artifacts within this single request so repeated references
	// to the same staged file_id reuse one extraction call.
	extractedByID := make(map[string]*openaivideo.ExtractedVideoArtifacts, len(recordsByID))
	loadArtifacts := func(rec *OpenAIFileRecord) (*openaivideo.ExtractedVideoArtifacts, error) {
		if cached, ok := extractedByID[rec.FileID]; ok {
			return cached, nil
		}
		cacheKey := stagedVideoArtifactCacheKey(tenant, rec)
		artifacts, extractErr := e.bridge.ExtractFromStreamWithOptions(ctx, cacheKey, rec.Bytes, func(streamCtx context.Context, w io.Writer) error {
			return e.stageStore.OpenToWriter(streamCtx, rec.FileID, rec.ChunkCount, w)
		}, includeAudio)
		if extractErr != nil {
			return nil, mapVideoBridgeExtractError(rec.FileID, extractErr)
		}
		extractedByID[rec.FileID] = artifacts
		return artifacts, nil
	}

	return e.expandStagedVideoBodyWithLoaderOptions(recordsByID, body, loadArtifacts, opts)
}

func stagedVideoArtifactCacheKey(tenant OpenAIFileTenant, rec *OpenAIFileRecord) string {
	return fmt.Sprintf("%d:%d:%d:%s:%s", tenant.SubsiteID, tenant.TeamID, tenant.UserID, rec.FileID, rec.ContentSHA256)
}

func collectStagedMP4Records(pinned *OpenAIFilePinnedResolution) (map[string]*OpenAIFileRecord, error) {
	if pinned == nil || !pinned.IsGatewayStaged || len(pinned.Records) == 0 {
		return nil, nil
	}
	recordsByID := make(map[string]*OpenAIFileRecord, len(pinned.Records))
	for _, rec := range pinned.Records {
		if rec == nil || !rec.IsGatewayStaged() {
			continue
		}
		if rec.StagedKind != "" && rec.StagedKind != OpenAIFileStagedKindVideoMP4 {
			return nil, &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: fmt.Sprintf("Unsupported staged file kind %q for file %q", rec.StagedKind, rec.FileID),
				Cause:   ErrOpenAIStagedFileUnsupportedEndpoint,
			}
		}
		recordsByID[rec.FileID] = rec
	}
	return recordsByID, nil
}

func (e *LocalFFmpegVideoBridgeExpander) expandStagedVideoBodyWithLoaderOptions(
	recordsByID map[string]*OpenAIFileRecord,
	body []byte,
	loadArtifacts func(rec *OpenAIFileRecord) (*openaivideo.ExtractedVideoArtifacts, error),
	opts OpenAIVideoLocalRouteOptions,
) (*OpenAIVideoBridgeExpandResult, bool, error) {
	normalizedBody, err := normalizeVideoBridgeJSONBody(body)
	if err != nil {
		return nil, false, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: "Invalid JSON request body",
			Cause:   err,
		}
	}

	root := gjson.ParseBytes(normalizedBody)
	if !root.IsObject() {
		return nil, false, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: "Request body must be a JSON object",
		}
	}

	inputRes := root.Get("input")
	if !inputRes.Exists() || !inputRes.IsArray() {
		return nil, false, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: `Gateway-staged video files (file-stg-*) require an input_video_reference item with execution "server"`,
			Cause:   ErrOpenAIStagedFileUnsupportedEndpoint,
		}
	}

	var (
		newInputItems       []json.RawMessage
		expandedRefs        int
		hasAudio            bool
		audioDropped        bool
		totalFrames         int
		totalAudioDurSec    float64
		totalMediaFloor     int
		generatedAudioParts []OpenAIVideoBridgeAudioPartRef
		rewriteErr          error
		estimatedTotalBytes = int64(len(normalizedBody))
	)
	tooLargeErr := func() *OpenAIFileRoutingError {
		return &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("Expanded video request exceeds maximum allowed size of %d MiB", e.maxExpandedBodyBytes>>20),
			Cause:   openaivideo.ErrVideoExpandedBodyTooLarge,
		}
	}

	inputRes.ForEach(func(_, item gjson.Result) bool {
		if rewriteErr != nil {
			return false
		}
		if !item.IsObject() {
			newInputItems = append(newInputItems, json.RawMessage(item.Raw))
			return true
		}

		// Case 1: top-level {"type":"input_video_reference","execution":"server","file_id":"file-stg-..."}
		if rec, matched := matchStagedServerVideoReference(item, recordsByID); matched {
			artifacts, loadErr := loadArtifacts(rec)
			if loadErr != nil {
				rewriteErr = loadErr
				return false
			}
			// Check incremental byte budget BEFORE base64 encoding / JSON marshaling (CWE-770).
			budgetRemaining := e.maxExpandedBodyBytes - estimatedTotalBytes + int64(len(item.Raw))
			parts, _, partAudioDropped, budgetOK := buildVideoBridgeContentPartsWithBudgetAndOptions(rec, artifacts, budgetRemaining, opts)
			if !budgetOK {
				rewriteErr = tooLargeErr()
				return false
			}
			msgBytes, marshalErr := json.Marshal(map[string]any{
				"type":    "message",
				"role":    "user",
				"content": parts,
			})
			if marshalErr != nil {
				rewriteErr = &OpenAIFileRoutingError{
					Status:  http.StatusInternalServerError,
					Code:    "server_error",
					Message: "Failed to serialize expanded video message",
					Cause:   marshalErr,
				}
				return false
			}
			estimatedTotalBytes += int64(len(msgBytes)) - int64(len(item.Raw))
			if estimatedTotalBytes > e.maxExpandedBodyBytes {
				rewriteErr = tooLargeErr()
				return false
			}
			inputIdx := len(newInputItems)
			newInputItems = append(newInputItems, json.RawMessage(msgBytes))
			expandedRefs++
			totalFrames += len(artifacts.Frames)
			if partAudioDropped {
				audioDropped = true
			}
			attachedAudio := !opts.OmitAudio && artifacts.HasAudio && len(artifacts.AudioMP3) > 0
			if attachedAudio {
				hasAudio = true
				totalAudioDurSec += artifacts.AudioDurationSec
				generatedAudioParts = append(generatedAudioParts, OpenAIVideoBridgeAudioPartRef{
					InputIndex:        inputIdx,
					ContentIndex:      len(parts) - 1,
					MetadataPartIndex: 0,
				})
			}
			totalMediaFloor += ComputeVideoBridgeMediaInputTokenFloor(len(artifacts.Frames), attachedAudio, artifacts.AudioDurationSec)
			return true
		}

		// Case 2: message item with content: [...] containing one or more input_video_reference parts
		content := item.Get("content")
		if content.Exists() && content.IsArray() {
			role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
			isUserRole := role == "" || role == "user"
			var (
				newContentParts []json.RawMessage
				extraUserMsgs   []json.RawMessage
				inlineAudioRefs []OpenAIVideoBridgeAudioPartRef
				extraAudioRefs  []OpenAIVideoBridgeAudioPartRef
				itemModified    bool
			)
			content.ForEach(func(_, part gjson.Result) bool {
				if rewriteErr != nil {
					return false
				}
				if rec, matched := matchStagedServerVideoReference(part, recordsByID); matched {
					artifacts, loadErr := loadArtifacts(rec)
					if loadErr != nil {
						rewriteErr = loadErr
						return false
					}
					// Check incremental byte budget BEFORE base64 encoding / JSON marshaling (CWE-770).
					budgetRemaining := e.maxExpandedBodyBytes - estimatedTotalBytes + int64(len(part.Raw))
					parts, _, partAudioDropped, budgetOK := buildVideoBridgeContentPartsWithBudgetAndOptions(rec, artifacts, budgetRemaining, opts)
					if !budgetOK {
						rewriteErr = tooLargeErr()
						return false
					}
					attachedAudio := !opts.OmitAudio && artifacts.HasAudio && len(artifacts.AudioMP3) > 0
					var addedBytes int64
					if isUserRole {
						metaIdx := len(newContentParts)
						for _, p := range parts {
							rawPart, marshalErr := json.Marshal(p)
							if marshalErr != nil {
								rewriteErr = &OpenAIFileRoutingError{
									Status:  http.StatusInternalServerError,
									Code:    "server_error",
									Message: "Failed to serialize expanded video content part",
									Cause:   marshalErr,
								}
								return false
							}
							addedBytes += int64(len(rawPart)) + 1
							if estimatedTotalBytes+addedBytes-int64(len(part.Raw)) > e.maxExpandedBodyBytes {
								rewriteErr = tooLargeErr()
								return false
							}
							newContentParts = append(newContentParts, json.RawMessage(rawPart))
						}
						if attachedAudio {
							inlineAudioRefs = append(inlineAudioRefs, OpenAIVideoBridgeAudioPartRef{
								InputIndex:        len(newInputItems),
								ContentIndex:      len(newContentParts) - 1,
								MetadataPartIndex: metaIdx,
							})
						}
					} else {
						msgBytes, marshalErr := json.Marshal(map[string]any{
							"type":    "message",
							"role":    "user",
							"content": parts,
						})
						if marshalErr != nil {
							rewriteErr = &OpenAIFileRoutingError{
								Status:  http.StatusInternalServerError,
								Code:    "server_error",
								Message: "Failed to serialize expanded video message",
								Cause:   marshalErr,
							}
							return false
						}
						addedBytes += int64(len(msgBytes)) + 1
						if estimatedTotalBytes+addedBytes-int64(len(part.Raw)) > e.maxExpandedBodyBytes {
							rewriteErr = tooLargeErr()
							return false
						}
						extraOffset := len(extraUserMsgs)
						extraUserMsgs = append(extraUserMsgs, json.RawMessage(msgBytes))
						if attachedAudio {
							extraAudioRefs = append(extraAudioRefs, OpenAIVideoBridgeAudioPartRef{
								InputIndex:        extraOffset,
								ContentIndex:      len(parts) - 1,
								MetadataPartIndex: 0,
							})
						}
					}
					estimatedTotalBytes += addedBytes - int64(len(part.Raw))
					itemModified = true
					expandedRefs++
					totalFrames += len(artifacts.Frames)
					if partAudioDropped {
						audioDropped = true
					}
					if attachedAudio {
						hasAudio = true
						totalAudioDurSec += artifacts.AudioDurationSec
					}
					totalMediaFloor += ComputeVideoBridgeMediaInputTokenFloor(len(artifacts.Frames), attachedAudio, artifacts.AudioDurationSec)
					return true
				}
				newContentParts = append(newContentParts, json.RawMessage(part.Raw))
				return true
			})
			if rewriteErr != nil {
				return false
			}
			if itemModified {
				if len(newContentParts) > 0 {
					contentJSON, marshalErr := json.Marshal(newContentParts)
					if marshalErr != nil {
						rewriteErr = &OpenAIFileRoutingError{
							Status:  http.StatusInternalServerError,
							Code:    "server_error",
							Message: "Failed to serialize rewritten message content",
							Cause:   marshalErr,
						}
						return false
					}
					updatedItem, setErr := sjson.SetRawBytes([]byte(item.Raw), "content", contentJSON)
					if setErr != nil {
						rewriteErr = &OpenAIFileRoutingError{
							Status:  http.StatusInternalServerError,
							Code:    "server_error",
							Message: "Failed to rewrite input message content",
							Cause:   setErr,
						}
						return false
					}
					newInputItems = append(newInputItems, json.RawMessage(updatedItem))
				}
				generatedAudioParts = append(generatedAudioParts, inlineAudioRefs...)
				extraBaseIdx := len(newInputItems)
				newInputItems = append(newInputItems, extraUserMsgs...)
				for _, ref := range extraAudioRefs {
					ref.InputIndex += extraBaseIdx
					generatedAudioParts = append(generatedAudioParts, ref)
				}
				return true
			}
		}

		newInputItems = append(newInputItems, json.RawMessage(item.Raw))
		return true
	})

	if rewriteErr != nil {
		return nil, false, rewriteErr
	}
	if expandedRefs == 0 {
		return nil, false, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: `Gateway-staged video files (file-stg-*) can only be referenced via input_video_reference with execution "server"`,
			Cause:   ErrOpenAIStagedFileUnsupportedEndpoint,
		}
	}

	inputJSON, err := json.Marshal(newInputItems)
	if err != nil {
		return nil, false, &OpenAIFileRoutingError{
			Status:  http.StatusInternalServerError,
			Code:    "server_error",
			Message: "Failed to serialize expanded input items",
			Cause:   err,
		}
	}

	outBody, err := sjson.SetRawBytes(normalizedBody, "input", inputJSON)
	if err != nil {
		return nil, false, &OpenAIFileRoutingError{
			Status:  http.StatusInternalServerError,
			Code:    "server_error",
			Message: "Failed to replace input in request body",
			Cause:   err,
		}
	}

	// Strip server video_read from tools[] (keeping all other user tools) and
	// sanitize any conflicting tool_choice.
	outBody, err = stripServerVideoReadToolsAndChoice(outBody)
	if err != nil {
		return nil, false, &OpenAIFileRoutingError{
			Status:  http.StatusInternalServerError,
			Code:    "server_error",
			Message: "Failed to rewrite tools for local video bridge",
			Cause:   err,
		}
	}

	// Ensure no unexpanded file-stg-* IDs remain anywhere in the rewritten body
	// (e.g. if caller placed the same staged ID in both input_video_reference and input_file).
	remainingFileIDs, idErr := ExtractOpenAIRequestFileIDs(outBody, false)
	if idErr != nil {
		return nil, false, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: "Invalid file reference remaining after video bridge expansion",
			Cause:   idErr,
		}
	}
	for _, fid := range remainingFileIDs {
		if strings.HasPrefix(fid, OpenAIFileStagedIDPrefix) {
			return nil, false, &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: fmt.Sprintf(`Gateway-staged file %q cannot be used outside input_video_reference (execution "server")`, fid),
				Cause:   ErrOpenAIStagedFileUnsupportedEndpoint,
			}
		}
	}

	if int64(len(outBody)) > e.maxExpandedBodyBytes {
		return nil, false, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("Expanded video request exceeds maximum allowed size of %d MiB", e.maxExpandedBodyBytes>>20),
			Cause:   openaivideo.ErrVideoExpandedBodyTooLarge,
		}
	}

	return &OpenAIVideoBridgeExpandResult{
		ExpandedBody:         outBody,
		HasAudio:             hasAudio,
		AudioDropped:         audioDropped,
		FrameCount:           totalFrames,
		AudioDurationSec:     totalAudioDurSec,
		MediaInputTokenFloor: totalMediaFloor,
		GeneratedAudioParts:  generatedAudioParts,
	}, true, nil
}

func normalizeVideoBridgeJSONBody(body []byte) ([]byte, error) {
	if !gjson.ValidBytes(body) {
		return nil, errors.New("invalid JSON")
	}
	if !HasJSONIdentifierUnicodeEscape(body) {
		return body, nil
	}
	// Decode and re-encode top-level/nested JSON when identifier unicode escapes
	// are present so escaped keys like "to\u006fls" or "in\u0070ut" cannot evade
	// video_read tool stripping or input_video_reference expansion.
	var decoded any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return nil, err
	}
	return json.Marshal(decoded)
}

func matchStagedServerVideoReference(obj gjson.Result, recordsByID map[string]*OpenAIFileRecord) (*OpenAIFileRecord, bool) {
	if !obj.IsObject() {
		return nil, false
	}
	typ := strings.ToLower(strings.TrimSpace(obj.Get("type").String()))
	if typ != "input_video_reference" {
		return nil, false
	}
	execution := strings.ToLower(strings.TrimSpace(obj.Get("execution").String()))
	if execution != "server" {
		return nil, false
	}
	fileID := strings.TrimSpace(obj.Get("file_id").String())
	if fileID == "" {
		return nil, false
	}
	rec, ok := recordsByID[fileID]
	return rec, ok
}

func buildVideoBridgeContentPartsWithBudgetAndOptions(rec *OpenAIFileRecord, artifacts *openaivideo.ExtractedVideoArtifacts, budgetBytes int64, opts OpenAIVideoLocalRouteOptions) ([]map[string]any, int64, bool, bool) {
	if budgetBytes <= 0 {
		return nil, 0, false, false
	}

	safeName := "video.mp4"
	if rec != nil {
		if cleaned := SanitizeOpenAIFileDownloadName(rec.Filename); cleaned != "" && cleaned != "file" {
			safeName = cleaned
		}
	}
	attachAudio := !opts.OmitAudio && artifacts.HasAudio && len(artifacts.AudioMP3) > 0
	audioDropped := opts.OmitAudio && (artifacts.Probe.HasAudio || artifacts.HasAudio)
	audioStatus := "none"
	switch {
	case attachAudio:
		audioStatus = fmt.Sprintf("present (%.1fs mono 16kHz MP3 attached)", artifacts.AudioDurationSec)
	case audioDropped:
		audioStatus = fmt.Sprintf("omitted (%s)", resolveVideoBridgeAudioNotice(opts.AudioOmitNotice))
	}
	metaText := fmt.Sprintf(
		"[Video metadata] filename=%s, duration=%.1fs, resolution=%dx%d, extracted_frames=%d, audio=%s. Sampled frames follow in chronological order with timestamps.",
		safeName,
		artifacts.Probe.DurationSec,
		artifacts.Probe.Width,
		artifacts.Probe.Height,
		len(artifacts.Frames),
		audioStatus,
	)

	// Pre-flight size check BEFORE allocating base64 strings (CWE-770).
	const (
		inputTextJSONOverhead  = int64(36)
		inputImageJSONOverhead = int64(68)
		inputAudioJSONOverhead = int64(68)
	)
	estimated := int64(len(metaText)) + inputTextJSONOverhead
	if estimated > budgetBytes {
		return nil, estimated, audioDropped, false
	}
	for _, frame := range artifacts.Frames {
		frameCost := int64(len(frame.Label)) + inputTextJSONOverhead + int64(base64.StdEncoding.EncodedLen(len(frame.JPEG))) + inputImageJSONOverhead
		if frameCost > budgetBytes-estimated {
			return nil, budgetBytes + 1, audioDropped, false
		}
		estimated += frameCost
	}
	if attachAudio {
		audioCost := int64(base64.StdEncoding.EncodedLen(len(artifacts.AudioMP3))) + inputAudioJSONOverhead
		if audioCost > budgetBytes-estimated {
			return nil, budgetBytes + 1, audioDropped, false
		}
		estimated += audioCost
	}

	partsCap := 1 + len(artifacts.Frames)*2
	if attachAudio {
		partsCap++
	}
	parts := make([]map[string]any, 0, partsCap)
	parts = append(parts, map[string]any{
		"type": "input_text",
		"text": metaText,
	})

	for _, frame := range artifacts.Frames {
		parts = append(parts, map[string]any{
			"type": "input_text",
			"text": frame.Label,
		})
		parts = append(parts, map[string]any{
			"type":      "input_image",
			"image_url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(frame.JPEG),
		})
	}

	if attachAudio {
		parts = append(parts, map[string]any{
			"type":      "input_audio",
			"audio_url": "data:audio/mpeg;base64," + base64.StdEncoding.EncodeToString(artifacts.AudioMP3),
		})
	}

	return parts, estimated, audioDropped, true
}

func stripServerVideoReadToolsAndChoice(body []byte) ([]byte, error) {
	out := body
	root := gjson.ParseBytes(out)

	remainingToolsCount := 0
	toolsStripped := false

	toolsRes := root.Get("tools")
	if toolsRes.Exists() && toolsRes.IsArray() {
		kept := make([]json.RawMessage, 0)
		toolsRes.ForEach(func(_, tool gjson.Result) bool {
			if isStrippableServerVideoReadTool(tool) {
				toolsStripped = true
				return true
			}
			kept = append(kept, json.RawMessage(tool.Raw))
			return true
		})
		remainingToolsCount = len(kept)
		if toolsStripped {
			var err error
			if len(kept) == 0 {
				out, err = sjson.DeleteBytes(out, "tools")
			} else {
				var rawTools []byte
				rawTools, err = json.Marshal(kept)
				if err == nil {
					out, err = sjson.SetRawBytes(out, "tools", rawTools)
				}
			}
			if err != nil {
				return nil, err
			}
		}
	}

	toolChoice := gjson.GetBytes(out, "tool_choice")
	if !toolChoice.Exists() || toolChoice.Type == gjson.Null {
		return out, nil
	}

	switch {
	case toolChoice.Type == gjson.String:
		choice := strings.ToLower(strings.TrimSpace(toolChoice.String()))
		if remainingToolsCount == 0 && (choice == "required" || (toolsStripped && (choice == "auto" || choice == "none"))) {
			var err error
			out, err = sjson.DeleteBytes(out, "tool_choice")
			if err != nil {
				return nil, err
			}
		}

	case toolChoice.IsObject():
		choiceType := strings.ToLower(strings.TrimSpace(toolChoice.Get("type").String()))
		switch choiceType {
		case "video_read":
			var err error
			if remainingToolsCount == 0 {
				out, err = sjson.DeleteBytes(out, "tool_choice")
			} else {
				out, err = sjson.SetBytes(out, "tool_choice", "auto")
			}
			if err != nil {
				return nil, err
			}
		case "allowed_tools":
			allowed := toolChoice.Get("tools")
			if allowed.Exists() && allowed.IsArray() {
				filtered := make([]json.RawMessage, 0)
				removed := false
				allowed.ForEach(func(_, item gjson.Result) bool {
					if strings.ToLower(strings.TrimSpace(item.Get("type").String())) == "video_read" {
						removed = true
						return true
					}
					filtered = append(filtered, json.RawMessage(item.Raw))
					return true
				})
				if removed {
					var err error
					if len(filtered) == 0 {
						if remainingToolsCount == 0 {
							out, err = sjson.DeleteBytes(out, "tool_choice")
						} else {
							out, err = sjson.SetBytes(out, "tool_choice", "auto")
						}
					} else {
						var rawAllowed []byte
						rawAllowed, err = json.Marshal(filtered)
						if err == nil {
							out, err = sjson.SetRawBytes(out, "tool_choice.tools", rawAllowed)
						}
					}
					if err != nil {
						return nil, err
					}
				}
			}
		}
	}

	return out, nil
}

func isStrippableServerVideoReadTool(tool gjson.Result) bool {
	if !tool.IsObject() {
		return false
	}
	typ := strings.ToLower(strings.TrimSpace(tool.Get("type").String()))
	if typ != "video_read" {
		return false
	}
	execMode := strings.ToLower(strings.TrimSpace(tool.Get("execution").String()))
	return execMode == "server" || execMode == ""
}

func mapVideoBridgeExtractError(fileID string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	switch {
	case errors.Is(err, ErrOpenAIFileNotFound):
		return &OpenAIFileRoutingError{
			Status:  http.StatusNotFound,
			Code:    "file_not_found",
			Message: fmt.Sprintf("Staged video file %q has expired or was not found; please re-upload it", fileID),
			Cause:   ErrOpenAIFileNotFound,
		}
	case errors.Is(err, openaivideo.ErrInvalidMP4),
		errors.Is(err, openaivideo.ErrVideoProbeRejected),
		errors.Is(err, openaivideo.ErrVideoExpandedBodyTooLarge):
		return &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: err.Error(),
			Cause:   err,
		}
	case errors.Is(err, openaivideo.ErrVideoBridgeBusy):
		return &OpenAIFileRoutingError{
			Status:            http.StatusServiceUnavailable,
			Code:              "service_unavailable",
			Message:           openaivideo.ErrVideoBridgeBusy.Error(),
			Cause:             err,
			RetryAfterSeconds: openaivideo.DefaultBridgeRetryAfterSeconds,
		}
	case errors.Is(err, openaivideo.ErrVideoExtractTimeout):
		return &OpenAIFileRoutingError{
			Status:  http.StatusGatewayTimeout,
			Code:    "server_error",
			Message: "Video processing timed out; try a shorter or lower-bitrate MP4 file",
			Cause:   err,
		}
	case errors.Is(err, openaivideo.ErrVideoBridgeUnavailable),
		errors.Is(err, ErrOpenAIVideoStageUnavailable):
		return &OpenAIFileRoutingError{
			Status:  http.StatusServiceUnavailable,
			Code:    "service_unavailable",
			Message: "Local video processing bridge is temporarily unavailable",
			Cause:   err,
		}
	default:
		return &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: "Unable to process staged video file; ensure it is a valid MP4 video",
			Cause:   err,
		}
	}
}
