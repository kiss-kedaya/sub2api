package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const (
	defaultOpenAIFileMaxUploadBytes   int64 = 256 * 1024 * 1024
	defaultOpenAIFileBindingTTL             = 30 * 24 * time.Hour
	minOpenAIFileBindingTTL                 = 60 * time.Second
	maxOpenAIFileBindingTTL                 = 90 * 24 * time.Hour
	defaultOpenAIFileMaxPerUser             = 500
	defaultOpenAIFileSpoolBudgetBytes int64 = 1024 * 1024 * 1024
	openAIFileMemorySpoolThreshold    int64 = 4 * 1024 * 1024
	maxOpenAIFileMultipartParts             = 16
	maxOpenAIFileFormFieldBytes       int64 = 4 * 1024
	maxOpenAIFileFilenameBytes              = 255
	maxOpenAIFileDownloadNameBytes          = 128
	maxOpenAIFileIDLength                   = 128
	maxOpenAIRequestFileIDs                 = 64
	maxOpenAIRequestScanDepth               = 16
	openAIFileListMinLimit                  = 1
	openAIFileListMaxLimit                  = 100
	openAIFileListDefaultLimit              = 100
	openAIFileStoreOpTimeout                = 3 * time.Second
	openAIFileOrphanDeleteTimeout           = 5 * time.Second
	openAIVideoPreferredModel               = "gpt-6.3-astra"

	// OpenAIFileStorageModeUpstreamPassthrough marks a file uploaded directly
	// to an upstream OpenAI API-key account (PR #1229 default path).
	OpenAIFileStorageModeUpstreamPassthrough = "upstream_passthrough"
	// OpenAIFileStorageModeGatewayStaged marks a validated MP4 file staged in
	// the gateway's dedicated persistence-free staging Redis for cross-node use.
	OpenAIFileStorageModeGatewayStaged = "gateway_staged"
	// OpenAIFileStagedKindVideoMP4 identifies a gateway-staged MP4 video file.
	OpenAIFileStagedKindVideoMP4 = "video_mp4"
	// OpenAIFileStagedIDPrefix is the deterministic prefix for gateway-staged file IDs.
	OpenAIFileStagedIDPrefix = "file-stg-"
	// OpenAIVideoStageChunkSize is the fixed 1 MiB chunk size for cross-node video staging.
	OpenAIVideoStageChunkSize = 1 << 20

	defaultOpenAIVideoStageMaxFileBytes int64 = 32 << 20
	defaultOpenAIVideoStageTTL                = 15 * time.Minute
	minOpenAIVideoStageTTL                    = 60 * time.Second
	maxOpenAIVideoStageTTL                    = 24 * time.Hour
)

var (
	// ErrOpenAIFileNotFound indicates a file does not exist or is not accessible
	// to the authenticated tenant/group (uniform 404 to prevent existence oracles).
	ErrOpenAIFileNotFound = errors.New("file not found")
	// ErrOpenAIFilesStoreUnavailable indicates Redis/metadata store failure (fail closed 503).
	ErrOpenAIFilesStoreUnavailable = errors.New("file metadata store is temporarily unavailable")
	// ErrOpenAIFileInvalidID indicates a malformed or unsafe file_id parameter.
	ErrOpenAIFileInvalidID = errors.New("invalid file_id format")
	// ErrOpenAIFileCrossAccountConflict indicates a single request references
	// files (or previous_response_id + file_id) pinned to different upstream accounts.
	ErrOpenAIFileCrossAccountConflict = errors.New("referenced files belong to different upstream accounts and cannot be used in the same request")
	// ErrOpenAIFileAccountUnavailable indicates the upstream account holding the
	// referenced file is currently deleted, disabled, unschedulable, or incompatible.
	ErrOpenAIFileAccountUnavailable = errors.New("upstream account holding the referenced file is unavailable")
	// ErrOpenAIFileTooManyFiles indicates the tenant reached the active file cap.
	ErrOpenAIFileTooManyFiles = errors.New("maximum number of active files reached for this account; delete unused files before uploading more")
	// ErrOpenAIFileSpoolBudgetExceeded indicates instance disk-spool saturation.
	ErrOpenAIFileSpoolBudgetExceeded = errors.New("file upload capacity is temporarily busy; please retry later")
	// ErrOpenAIFileMissingServerFileID indicates input_video_reference with
	// execution:"server" did not specify a file_id.
	ErrOpenAIFileMissingServerFileID = errors.New("input_video_reference with execution \"server\" requires a non-empty file_id")
	// ErrOpenAIVideoStorageQuotaExceeded indicates the tenant exceeded their
	// active staged video byte or file count quota (429 video_storage_quota_exceeded).
	ErrOpenAIVideoStorageQuotaExceeded = errors.New("staged video storage quota exceeded for this account; delete unused files or wait for expiration")
	// ErrOpenAIVideoStorageFull indicates the global staged video budget is
	// saturated across all tenants (503 video_storage_full).
	ErrOpenAIVideoStorageFull = errors.New("video staging storage is temporarily full; please retry later")
	// ErrOpenAIVideoStageRateLimited indicates the tenant exceeded the staged
	// video upload frequency limit within the current window (429).
	ErrOpenAIVideoStageRateLimited = errors.New("too many staged video uploads in the current window; please retry later")
	// ErrOpenAIVideoStageUnavailable indicates the dedicated video staging store
	// is disabled, unconfigured, or temporarily unreachable (fail-closed 503).
	ErrOpenAIVideoStageUnavailable = errors.New("video staging store is unavailable")
	// ErrOpenAIFileMixedStorageConflict indicates a single request mixes
	// upstream-passthrough files with gateway-staged files (400).
	ErrOpenAIFileMixedStorageConflict = errors.New("cannot mix gateway-staged video files and upstream files in the same request")
	// ErrOpenAIStagedFileUnsupportedEndpoint indicates a gateway-staged file
	// (file-stg-*) was sent to an endpoint that does not support staged video files (400).
	ErrOpenAIStagedFileUnsupportedEndpoint = errors.New("gateway-staged video files are not supported on this endpoint")
)

var allowedOpenAIFilePurposes = map[string]struct{}{
	"user_data":  {},
	"assistants": {},
	"vision":     {},
	"batch":      {},
	"fine-tune":  {},
	"evals":      {},
}

var openAIVideoFileExtensions = map[string]struct{}{
	".mp4":  {},
	".mov":  {},
	".webm": {},
	".mkv":  {},
	".m4v":  {},
	".avi":  {},
	".mpeg": {},
	".mpg":  {},
	".3gp":  {},
}

// OpenAIFileTenant identifies the strict multi-tenant isolation tuple for Files API.
type OpenAIFileTenant struct {
	SubsiteID int64
	TeamID    int64
	UserID    int64
}

// ResolveOpenAIFileTenant derives the authoritative tenant tuple from the
// authenticated API key and subject user ID (honoring Team.SubsiteID on team keys).
func ResolveOpenAIFileTenant(apiKey *APIKey, userID int64) OpenAIFileTenant {
	var subsiteID, teamID int64
	if apiKey != nil {
		if sid := apiKey.EffectiveSubsiteID(); sid != nil && *sid > 0 {
			subsiteID = *sid
		}
		if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
			teamID = *apiKey.TeamID
		}
		if userID <= 0 {
			userID = apiKey.UserID
		}
	}
	return OpenAIFileTenant{
		SubsiteID: subsiteID,
		TeamID:    teamID,
		UserID:    userID,
	}
}

// OpenAIFileRecord stores the gateway's tenant-owned metadata and sticky
// file_id -> account_id binding for an uploaded OpenAI file.
type OpenAIFileRecord struct {
	FileID        string `json:"file_id"`
	AccountID     int64  `json:"account_id"`
	UserID        int64  `json:"user_id"`
	APIKeyID      int64  `json:"api_key_id"`
	TeamID        int64  `json:"team_id,omitempty"`
	GroupID       int64  `json:"group_id,omitempty"`
	RoutedGroupID int64  `json:"routed_group_id,omitempty"`
	SubsiteID     int64  `json:"subsite_id,omitempty"`
	Filename      string `json:"filename"`
	Bytes         int64  `json:"bytes"`
	Purpose       string `json:"purpose"`
	Status        string `json:"status,omitempty"`
	CreatedAt     int64  `json:"created_at"`
	ExpiresAt     int64  `json:"expires_at,omitempty"`
	StorageMode   string `json:"storage_mode,omitempty"`
	StagedKind    string `json:"staged_kind,omitempty"`
	ChunkCount    int    `json:"chunk_count,omitempty"`
	ChunkSize     int    `json:"chunk_size,omitempty"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
}

// IsGatewayStaged reports whether the file record is stored in the gateway's
// cross-node video staging store rather than pinned to an upstream account.
func (r *OpenAIFileRecord) IsGatewayStaged() bool {
	return r != nil && r.StorageMode == OpenAIFileStorageModeGatewayStaged
}

// GenerateStagedOpenAIFileID generates a cryptographically random file ID
// matching file-stg-<32hex> that passes ValidateOpenAIFileID.
func GenerateStagedOpenAIFileID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate staged file id: %w", err)
	}
	return OpenAIFileStagedIDPrefix + hex.EncodeToString(raw[:]), nil
}

// NewOpenAIStagedFileUnsupportedEndpointError builds a deterministic 400
// invalid_request_error when a file-stg-* reference hits an unsupported endpoint.
func NewOpenAIStagedFileUnsupportedEndpointError(endpoint string) *OpenAIFileRoutingError {
	ep := strings.TrimSpace(endpoint)
	msg := "Gateway-staged video files (file-stg-*) are not supported on this endpoint; use HTTP POST /v1/responses"
	if ep != "" {
		msg = fmt.Sprintf("Gateway-staged video files (file-stg-*) are not supported on %s; use HTTP POST /v1/responses", ep)
	}
	return &OpenAIFileRoutingError{
		Status:  http.StatusBadRequest,
		Code:    "invalid_request_error",
		Message: msg,
		Cause:   ErrOpenAIStagedFileUnsupportedEndpoint,
	}
}

// OpenAIVideoStageStore provides cross-node, persistence-free chunked storage
// with self-healing ZSET quotas for gateway-staged MP4 video uploads.
// Implementations MUST use a dedicated staging Redis (never the main auth Redis).
type OpenAIVideoStageStore interface {
	Put(ctx context.Context, tenant OpenAIFileTenant, fileID string, reader io.Reader, size int64, ttl time.Duration) (chunkCount int, sha256Hex string, err error)
	OpenToWriter(ctx context.Context, fileID string, chunkCount int, w io.Writer) error
	Delete(ctx context.Context, tenant OpenAIFileTenant, fileID string, chunkCount int) error
	CheckRateLimit(ctx context.Context, tenant OpenAIFileTenant) error
}

// OpenAIVideoBridgeExpander is the pre-selection hook reserved for PR-3 to
// expand gateway-staged video references on HTTP POST /v1/responses before
// balance preauthorization, SSE keepalive, and account selection.
type OpenAIVideoBridgeExpander interface {
	ExpandStagedVideoRequest(ctx context.Context, tenant OpenAIFileTenant, pinned *OpenAIFilePinnedResolution, body []byte) (expandedBody []byte, handled bool, err error)
}

// OpenAIFileAPIObject is the OpenAI-compatible wire representation returned by GET /v1/files.
type OpenAIFileAPIObject struct {
	ID        string `json:"id"`
	Object    string `json:"object"`
	Bytes     int64  `json:"bytes"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt *int64 `json:"expires_at,omitempty"`
	Filename  string `json:"filename"`
	Purpose   string `json:"purpose"`
	Status    string `json:"status,omitempty"`
}

func (r *OpenAIFileRecord) ToAPIObject() OpenAIFileAPIObject {
	obj := OpenAIFileAPIObject{
		ID:        r.FileID,
		Object:    "file",
		Bytes:     r.Bytes,
		CreatedAt: r.CreatedAt,
		Filename:  r.Filename,
		Purpose:   r.Purpose,
		Status:    r.Status,
	}
	if obj.Status == "" {
		obj.Status = "processed"
	}
	if r.ExpiresAt > 0 {
		exp := r.ExpiresAt
		obj.ExpiresAt = &exp
	}
	return obj
}

// OpenAIFilesCache is an optional GatewayCache extension implemented by the
// Redis-backed repository.gatewayCache for multi-replica file bindings.
type OpenAIFilesCache interface {
	PingOpenAIFilesStore(ctx context.Context) error
	SaveOpenAIFile(ctx context.Context, tenant OpenAIFileTenant, record *OpenAIFileRecord, ttl time.Duration) error
	GetOpenAIFile(ctx context.Context, tenant OpenAIFileTenant, fileID string) (*OpenAIFileRecord, error)
	DeleteOpenAIFile(ctx context.Context, tenant OpenAIFileTenant, fileID string) error
	ListOpenAIFiles(ctx context.Context, tenant OpenAIFileTenant) ([]*OpenAIFileRecord, error)
	CountActiveOpenAIFiles(ctx context.Context, tenant OpenAIFileTenant) (int, error)
}

// ValidateOpenAIFileID strictly validates an OpenAI file ID to prevent path
// traversal, URL injection, query/fragment smuggling, and Redis key injection.
func ValidateOpenAIFileID(id string) bool {
	if len(id) == 0 || len(id) > maxOpenAIFileIDLength {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 {
			if !isAlphaNum {
				return false
			}
			continue
		}
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// SanitizeOpenAIFileDownloadName strips path components, control characters,
// and header-breaking quotes so Content-Disposition stays safe.
func SanitizeOpenAIFileDownloadName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "file"
	}
	// Normalize both POSIX and Windows separators before taking basename.
	trimmed = strings.ReplaceAll(trimmed, "\\", "/")
	base := path.Base(trimmed)
	if base == "" || base == "." || base == "/" || base == ".." {
		return "file"
	}
	var b strings.Builder
	b.Grow(min(len(base), maxOpenAIFileDownloadNameBytes))
	for i := 0; i < len(base) && b.Len() < maxOpenAIFileDownloadNameBytes; i++ {
		c := base[i]
		if c < 0x20 || c == 0x7f || c == '"' || c == '\\' || c == ';' || c == '/' {
			_ = b.WriteByte('_')
			continue
		}
		_ = b.WriteByte(c)
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == ".." {
		return "file"
	}
	return out
}

func sanitizeOpenAIFileUploadFilename(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.ReplaceAll(trimmed, "\\", "/")
	base := path.Base(trimmed)
	if base == "" || base == "." || base == "/" || base == ".." {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(base), maxOpenAIFileFilenameBytes))
	for i := 0; i < len(base) && b.Len() < maxOpenAIFileFilenameBytes; i++ {
		c := base[i]
		if c < 0x20 || c == 0x7f {
			continue
		}
		_ = b.WriteByte(c)
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == ".." {
		return ""
	}
	return out
}

func isVideoFileUpload(purpose, filename, partContentType string) bool {
	if !strings.EqualFold(strings.TrimSpace(purpose), "user_data") {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(partContentType))
	if strings.HasPrefix(ct, "video/") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	_, ok := openAIVideoFileExtensions[ext]
	return ok
}

// openAIFileSpoolBudget tracks in-flight on-disk spool bytes across concurrent
// POST /v1/files requests on this instance.
type openAIFileSpoolBudget struct {
	limitBytes int64
	usedBytes  atomic.Int64
}

func newOpenAIFileSpoolBudget(limitBytes int64) *openAIFileSpoolBudget {
	if limitBytes <= 0 {
		limitBytes = defaultOpenAIFileSpoolBudgetBytes
	}
	return &openAIFileSpoolBudget{limitBytes: limitBytes}
}

func (b *openAIFileSpoolBudget) tryReserve(delta int64) bool {
	if b == nil || b.limitBytes <= 0 || delta <= 0 {
		return true
	}
	for {
		cur := b.usedBytes.Load()
		if cur+delta > b.limitBytes {
			return false
		}
		if b.usedBytes.CompareAndSwap(cur, cur+delta) {
			return true
		}
	}
}

func (b *openAIFileSpoolBudget) release(delta int64) {
	if b == nil || delta <= 0 {
		return
	}
	for {
		cur := b.usedBytes.Load()
		next := cur - delta
		if next < 0 {
			next = 0
		}
		if b.usedBytes.CompareAndSwap(cur, next) {
			return
		}
	}
}

// SpooledOpenAIFileUpload holds a validated, replayable multipart/form-data
// payload for POST /v1/files, keeping small bodies in memory and spilling
// larger video uploads to a private 0600 temp file with O(1) RAM overhead.
type SpooledOpenAIFileUpload struct {
	ContentType         string
	Size                int64
	Purpose             string
	Filename            string
	FileBytes           int64
	FileContentType     string
	ExpiresAfterSeconds int64
	IsVideo             bool

	boundary      string
	memBytes      []byte
	tempFile      *os.File
	tempPath      string
	spoolBudget   *openAIFileSpoolBudget
	reservedBytes int64
	closed        bool
}

// IsStageableMP4 reports whether a spooled upload is an MP4-compatible
// user_data video eligible for local MP4 validation and gateway staging.
// Non-MP4 video formats (e.g. WebM, MKV, AVI) return false so they stay on the
// upstream /v1/files route even when stage-first or local mode is enabled.
func (u *SpooledOpenAIFileUpload) IsStageableMP4() bool {
	if u == nil || !u.IsVideo || !strings.EqualFold(strings.TrimSpace(u.Purpose), "user_data") {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(u.FileContentType))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	if ct != "" && ct != "application/octet-stream" {
		return ct == "video/mp4" || ct == "video/x-m4v"
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(u.Filename)))
	return ext == ".mp4" || ext == ".m4v"
}

type multipartFilePartReadCloser struct {
	part   *multipart.Part
	parent io.ReadCloser
}

func (m *multipartFilePartReadCloser) Read(p []byte) (int, error) {
	return m.part.Read(p)
}

func (m *multipartFilePartReadCloser) Close() error {
	var firstErr error
	if m.part != nil {
		if err := m.part.Close(); err != nil {
			firstErr = err
		}
		m.part = nil
	}
	if m.parent != nil {
		if err := m.parent.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		m.parent = nil
	}
	return firstErr
}

// OpenFilePart opens a streaming, O(1)-RAM reader over ONLY the raw bytes of
// the validated "file" multipart part without loading the payload into heap.
func (u *SpooledOpenAIFileUpload) OpenFilePart() (io.ReadCloser, error) {
	if u == nil || u.closed {
		return nil, errors.New("spooled upload is closed")
	}
	if strings.TrimSpace(u.boundary) == "" {
		return nil, errors.New("spooled upload missing multipart boundary")
	}
	parent, err := u.ResetForAttempt()
	if err != nil {
		return nil, err
	}
	mr := multipart.NewReader(parent, u.boundary)
	for {
		part, nextErr := mr.NextPart()
		if nextErr != nil {
			_ = parent.Close()
			return nil, fmt.Errorf("locate multipart file part: %w", nextErr)
		}
		if strings.TrimSpace(part.FormName()) == "file" {
			return &multipartFilePartReadCloser{part: part, parent: parent}, nil
		}
		_ = part.Close()
	}
}

// ResetForAttempt returns a stateless, race-free non-closing reader over the
// spooled upload suitable for passing as http.Request.Body / GetBody across
// failover retries without sharing mutable OS file seek offsets.
func (u *SpooledOpenAIFileUpload) ResetForAttempt() (io.ReadCloser, error) {
	if u == nil || u.closed {
		return nil, errors.New("spooled upload is closed")
	}
	if u.tempFile != nil {
		return io.NopCloser(io.NewSectionReader(u.tempFile, 0, u.Size)), nil
	}
	return io.NopCloser(bytes.NewReader(u.memBytes)), nil
}

// Close releases the temp file (if any) and returns reserved spool budget.
func (u *SpooledOpenAIFileUpload) Close() error {
	if u == nil || u.closed {
		return nil
	}
	u.closed = true
	var firstErr error
	if u.tempFile != nil {
		if err := u.tempFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		u.tempFile = nil
	}
	if u.tempPath != "" {
		if err := os.Remove(u.tempPath); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
		u.tempPath = ""
	}
	if u.spoolBudget != nil && u.reservedBytes > 0 {
		u.spoolBudget.release(u.reservedBytes)
		u.reservedBytes = 0
	}
	u.memBytes = nil
	return firstErr
}

// OpenAIFileValidationError marks a deterministic 400 client input error during
// multipart upload parsing so handlers never confuse it with an upstream failure.
type OpenAIFileValidationError struct {
	Message string
}

func (e *OpenAIFileValidationError) Error() string {
	return e.Message
}

func newOpenAIFileValidationError(msg string) error {
	return &OpenAIFileValidationError{Message: msg}
}

// SpoolOpenAIFileUpload streams a multipart/form-data upload into RAM (<= 4 MiB)
// or a bounded private temp file (> 4 MiB up to maxUploadBytes) and validates
// multipart structure in a single O(1)-RAM pass before hitting any upstream.
func (s *OpenAIGatewayService) SpoolOpenAIFileUpload(contentType string, body io.Reader) (*SpooledOpenAIFileUpload, error) {
	if body == nil {
		return nil, newOpenAIFileValidationError("request body is empty")
	}
	mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") {
		return nil, newOpenAIFileValidationError("Content-Type must be multipart/form-data")
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return nil, newOpenAIFileValidationError("multipart/form-data missing boundary parameter")
	}

	maxBytes := s.FilesMaxUploadBytes()
	budget := s.getOpenAIFileSpoolBudget()
	spooled := &SpooledOpenAIFileUpload{
		ContentType: contentType,
		boundary:    boundary,
		spoolBudget: budget,
	}
	cleanupOnErr := func() {
		_ = spooled.Close()
	}

	var memBuf bytes.Buffer
	chunk := make([]byte, 32*1024)
	var totalBytes int64
	for {
		n, readErr := body.Read(chunk)
		if n > 0 {
			data := chunk[:n]
			totalBytes += int64(n)
			if maxBytes > 0 && totalBytes > maxBytes {
				cleanupOnErr()
				return nil, &http.MaxBytesError{Limit: maxBytes}
			}
			if spooled.tempFile == nil && totalBytes > openAIFileMemorySpoolThreshold {
				if !budget.tryReserve(totalBytes) {
					cleanupOnErr()
					return nil, ErrOpenAIFileSpoolBudgetExceeded
				}
				spooled.reservedBytes += totalBytes
				f, tempErr := os.CreateTemp("", "sub2api-file-*")
				if tempErr != nil {
					cleanupOnErr()
					return nil, fmt.Errorf("create upload spool file: %w", tempErr)
				}
				_ = f.Chmod(0o600)
				spooled.tempFile = f
				spooled.tempPath = f.Name()
				if memBuf.Len() > 0 {
					if _, writeErr := f.Write(memBuf.Bytes()); writeErr != nil {
						cleanupOnErr()
						return nil, fmt.Errorf("spill upload buffer: %w", writeErr)
					}
					memBuf.Reset()
				}
				if _, writeErr := f.Write(data); writeErr != nil {
					cleanupOnErr()
					return nil, fmt.Errorf("write upload spool file: %w", writeErr)
				}
			} else if spooled.tempFile != nil {
				if !budget.tryReserve(int64(n)) {
					cleanupOnErr()
					return nil, ErrOpenAIFileSpoolBudgetExceeded
				}
				spooled.reservedBytes += int64(n)
				if _, writeErr := spooled.tempFile.Write(data); writeErr != nil {
					cleanupOnErr()
					return nil, fmt.Errorf("write upload spool file: %w", writeErr)
				}
			} else {
				_, _ = memBuf.Write(data)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			cleanupOnErr()
			return nil, readErr
		}
	}
	if totalBytes == 0 {
		cleanupOnErr()
		return nil, newOpenAIFileValidationError("request body is empty")
	}
	spooled.Size = totalBytes
	if spooled.tempFile == nil {
		spooled.memBytes = memBuf.Bytes()
	}

	if err := validateSpooledOpenAIFileMultipart(spooled, boundary); err != nil {
		cleanupOnErr()
		return nil, err
	}
	return spooled, nil
}

func validateSpooledOpenAIFileMultipart(spooled *SpooledOpenAIFileUpload, boundary string) error {
	reader, err := spooled.ResetForAttempt()
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()

	mr := multipart.NewReader(reader, boundary)
	partCount := 0
	purposeCount := 0
	fileCount := 0
	var expiresAnchor string
	var expiresSecondsRaw string
	var filePartContentType string

	for {
		part, nextErr := mr.NextPart()
		if nextErr == io.EOF {
			break
		}
		if nextErr != nil {
			return newOpenAIFileValidationError("invalid multipart/form-data body")
		}
		partCount++
		if partCount > maxOpenAIFileMultipartParts {
			_ = part.Close()
			return newOpenAIFileValidationError("multipart request contains too many parts")
		}
		formName := strings.TrimSpace(part.FormName())
		switch formName {
		case "purpose":
			purposeCount++
			if purposeCount > 1 {
				_ = part.Close()
				return newOpenAIFileValidationError("duplicate purpose field")
			}
			val, readErr := readBoundedMultipartField(part, maxOpenAIFileFormFieldBytes)
			_ = part.Close()
			if readErr != nil {
				return newOpenAIFileValidationError("invalid purpose field")
			}
			spooled.Purpose = strings.ToLower(strings.TrimSpace(val))
		case "file":
			fileCount++
			if fileCount > 1 {
				_ = part.Close()
				return newOpenAIFileValidationError("duplicate file field")
			}
			rawFilename := part.FileName()
			filePartContentType = part.Header.Get("Content-Type")
			n, copyErr := io.Copy(io.Discard, part)
			_ = part.Close()
			if copyErr != nil {
				return newOpenAIFileValidationError("failed to read file part")
			}
			spooled.FileBytes = n
			spooled.Filename = sanitizeOpenAIFileUploadFilename(rawFilename)
		case "expires_after[anchor]":
			val, readErr := readBoundedMultipartField(part, maxOpenAIFileFormFieldBytes)
			_ = part.Close()
			if readErr != nil {
				return newOpenAIFileValidationError("invalid expires_after[anchor] field")
			}
			expiresAnchor = strings.TrimSpace(val)
		case "expires_after[seconds]":
			val, readErr := readBoundedMultipartField(part, maxOpenAIFileFormFieldBytes)
			_ = part.Close()
			if readErr != nil {
				return newOpenAIFileValidationError("invalid expires_after[seconds] field")
			}
			expiresSecondsRaw = strings.TrimSpace(val)
		default:
			// Drain unknown small metadata fields up to bounded limit to avoid smuggling large extras.
			if _, readErr := readBoundedMultipartField(part, 64*1024); readErr != nil {
				_ = part.Close()
				return newOpenAIFileValidationError("unsupported multipart field exceeds size limit")
			}
			_ = part.Close()
		}
	}

	if purposeCount == 0 || spooled.Purpose == "" {
		return newOpenAIFileValidationError("purpose is required")
	}
	if _, ok := allowedOpenAIFilePurposes[spooled.Purpose]; !ok {
		return newOpenAIFileValidationError(fmt.Sprintf("unsupported purpose %q", spooled.Purpose))
	}
	if fileCount == 0 {
		return newOpenAIFileValidationError("file is required")
	}
	if spooled.Filename == "" {
		return newOpenAIFileValidationError("file must include a valid filename")
	}
	if spooled.FileBytes <= 0 {
		return newOpenAIFileValidationError("file content must not be empty")
	}
	if expiresAnchor != "" && expiresAnchor != "created_at" {
		return newOpenAIFileValidationError("expires_after[anchor] must be \"created_at\"")
	}
	if expiresSecondsRaw != "" {
		secs, parseErr := strconv.ParseInt(expiresSecondsRaw, 10, 64)
		if parseErr != nil || secs <= 0 {
			return newOpenAIFileValidationError("expires_after[seconds] must be a positive integer")
		}
		spooled.ExpiresAfterSeconds = secs
	}
	spooled.FileContentType = filePartContentType
	spooled.IsVideo = isVideoFileUpload(spooled.Purpose, spooled.Filename, filePartContentType)
	return nil
}

func readBoundedMultipartField(r io.Reader, limit int64) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return "", errors.New("field too large")
	}
	return string(data), nil
}

// FilesMaxUploadBytes returns the effective POST /v1/files max upload size.
func (s *OpenAIGatewayService) FilesMaxUploadBytes() int64 {
	if s != nil && s.cfg != nil {
		if s.cfg.Gateway.FilesMaxUploadBytes > 0 {
			return s.cfg.Gateway.FilesMaxUploadBytes
		}
		if s.cfg.Gateway.MaxBodySize > 0 && s.cfg.Gateway.MaxBodySize < defaultOpenAIFileMaxUploadBytes {
			return s.cfg.Gateway.MaxBodySize
		}
	}
	return defaultOpenAIFileMaxUploadBytes
}

// FilesMaxPerUser returns the maximum active files tracked per tenant owner.
func (s *OpenAIGatewayService) FilesMaxPerUser() int {
	if s != nil && s.cfg != nil && s.cfg.Gateway.FilesMaxPerUser > 0 {
		return s.cfg.Gateway.FilesMaxPerUser
	}
	return defaultOpenAIFileMaxPerUser
}

// FilesBindingTTL calculates the Redis TTL for a file binding, honoring
// upstream expires_at or requested expires_after[seconds] clamped to safe bounds.
func (s *OpenAIGatewayService) FilesBindingTTL(expiresAt int64, requestedExpiresAfterSec int64) time.Duration {
	defaultTTL := defaultOpenAIFileBindingTTL
	if s != nil && s.cfg != nil && s.cfg.Gateway.FilesBindingTTLSeconds > 0 {
		defaultTTL = time.Duration(s.cfg.Gateway.FilesBindingTTLSeconds) * time.Second
	}
	ttl := defaultTTL
	now := time.Now()
	if expiresAt > 0 {
		remaining := time.Until(time.Unix(expiresAt, 0))
		if remaining > 0 {
			ttl = remaining
		} else {
			ttl = minOpenAIFileBindingTTL
		}
	} else if requestedExpiresAfterSec > 0 {
		ttl = time.Duration(requestedExpiresAfterSec) * time.Second
	}
	if ttl < minOpenAIFileBindingTTL {
		ttl = minOpenAIFileBindingTTL
	}
	if ttl > maxOpenAIFileBindingTTL {
		ttl = maxOpenAIFileBindingTTL
	}
	_ = now
	return ttl
}

// SetVideoStageStore attaches the dedicated cross-node video staging store.
// Passing nil keeps local video staging fail-closed.
func (s *OpenAIGatewayService) SetVideoStageStore(store OpenAIVideoStageStore) {
	if s == nil {
		return
	}
	s.videoStageStore = store
}

// VideoStageStore returns the configured dedicated video staging store (nil when unconfigured).
func (s *OpenAIGatewayService) VideoStageStore() OpenAIVideoStageStore {
	if s == nil {
		return nil
	}
	return s.videoStageStore
}

// CloseVideoStageStore closes the dedicated video staging Redis client and any
// owned local video bridge resources (e.g. orphan temp-dir sweeper).
func (s *OpenAIGatewayService) CloseVideoStageStore() error {
	if s == nil {
		return nil
	}
	var firstErr error
	if s.videoBridgeExpander != nil {
		if closer, ok := s.videoBridgeExpander.(io.Closer); ok {
			if err := closer.Close(); err != nil {
				firstErr = err
			}
		}
	}
	if s.videoStageStore != nil {
		if closer, ok := s.videoStageStore.(io.Closer); ok {
			if err := closer.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// SetVideoBridgeExpander installs the optional HTTP Responses video bridge
// expander hook (reserved for PR-3).
func (s *OpenAIGatewayService) SetVideoBridgeExpander(expander OpenAIVideoBridgeExpander) {
	if s == nil {
		return
	}
	s.videoBridgeExpander = expander
}

// ExpandStagedVideoRequest invokes the optional PR-3 video bridge expander hook
// when both VideoBridgeEnabled and a bridge expander are configured.
func (s *OpenAIGatewayService) ExpandStagedVideoRequest(
	ctx context.Context,
	tenant OpenAIFileTenant,
	pinned *OpenAIFilePinnedResolution,
	body []byte,
) ([]byte, bool, error) {
	if s == nil || !s.VideoBridgeEnabled() || s.videoBridgeExpander == nil {
		return nil, false, nil
	}
	return s.videoBridgeExpander.ExpandStagedVideoRequest(ctx, tenant, pinned, body)
}

// VideoBridgeEnabled reports whether gateway.video_bridge_enabled is turned on.
func (s *OpenAIGatewayService) VideoBridgeEnabled() bool {
	return s != nil && s.cfg != nil && s.cfg.Gateway.VideoBridgeEnabled
}

// VideoStagingAvailable reports whether gateway-staged MP4 uploads are both
// explicitly enabled and backed by a dedicated staging Redis store.
func (s *OpenAIGatewayService) VideoStagingAvailable() bool {
	return s.VideoBridgeEnabled() && s.videoStageStore != nil
}

// ShouldStageOpenAIVideoDirectly reports whether POST /v1/files MP4 user_data
// uploads should bypass upstream /v1/files relay probing and stage directly in
// the cross-node staging store (matching official upstream sub2api's stage-first
// upload lifecycle while keeping L3 opted-in API-key relay and L4 OAuth MCP on
// POST /v1/responses).
func (s *OpenAIGatewayService) ShouldStageOpenAIVideoDirectly() bool {
	if !s.VideoStagingAvailable() {
		return false
	}
	switch s.VideoBridgeMode() {
	case "disabled", "off":
		return false
	case "local", "local_ffmpeg", "agentic_ffmpeg":
		return true
	}
	return s.cfg != nil && s.cfg.Gateway.VideoBridgeStageFirst
}

// VideoStageMaxFileBytes returns the maximum allowed staged MP4 size (default 32 MiB).
func (s *OpenAIGatewayService) VideoStageMaxFileBytes() int64 {
	if s != nil && s.cfg != nil && s.cfg.Gateway.VideoStageMaxFileBytes > 0 {
		return s.cfg.Gateway.VideoStageMaxFileBytes
	}
	return defaultOpenAIVideoStageMaxFileBytes
}

// VideoStageTTL returns the effective TTL for a gateway-staged video file,
// bounded by the configured video_stage_ttl_seconds (default 15m).
func (s *OpenAIGatewayService) VideoStageTTL(requestedExpiresAfterSec int64) time.Duration {
	maxTTL := defaultOpenAIVideoStageTTL
	if s != nil && s.cfg != nil && s.cfg.Gateway.VideoStageTTLSeconds > 0 {
		maxTTL = time.Duration(s.cfg.Gateway.VideoStageTTLSeconds) * time.Second
	}
	if maxTTL < minOpenAIVideoStageTTL {
		maxTTL = minOpenAIVideoStageTTL
	}
	if maxTTL > maxOpenAIVideoStageTTL {
		maxTTL = maxOpenAIVideoStageTTL
	}
	ttl := maxTTL
	if requestedExpiresAfterSec > 0 {
		reqTTL := time.Duration(requestedExpiresAfterSec) * time.Second
		if reqTTL < ttl {
			ttl = reqTTL
		}
	}
	if ttl < minOpenAIVideoStageTTL {
		ttl = minOpenAIVideoStageTTL
	}
	return ttl
}

// StageOpenAIVideoUpload validates an MP4 upload in O(1) RAM, checks per-tenant
// upload rate limits, streams 1 MiB chunks into the dedicated staging Redis with
// self-healing ZSET quotas, and persists the gateway_staged OpenAIFileRecord.
func (s *OpenAIGatewayService) StageOpenAIVideoUpload(
	ctx context.Context,
	apiKey *APIKey,
	tenant OpenAIFileTenant,
	originalGroupID int64,
	spooled *SpooledOpenAIFileUpload,
) (*OpenAIFileRecord, error) {
	if !s.VideoStagingAvailable() {
		return nil, ErrOpenAIVideoStageUnavailable
	}
	if spooled == nil || !spooled.IsVideo || !strings.EqualFold(spooled.Purpose, "user_data") {
		return nil, newOpenAIFileValidationError("only MP4 video uploads with purpose \"user_data\" can be staged")
	}
	maxBytes := s.VideoStageMaxFileBytes()
	if maxBytes > 0 && spooled.FileBytes > maxBytes {
		return nil, &http.MaxBytesError{Limit: maxBytes}
	}

	// Pass 1: pure-Go ISO BMFF MP4 structural & security validation (O(1) RAM).
	valReader, err := spooled.OpenFilePart()
	if err != nil {
		return nil, newOpenAIFileValidationError("failed to inspect uploaded video file")
	}
	_, valErr := openaivideo.ValidateMP4(valReader, maxBytes)
	_ = valReader.Close()
	if valErr != nil {
		return nil, valErr
	}

	// Rate limit staged uploads per tenant (default 10 uploads / 15m).
	if rlErr := s.videoStageStore.CheckRateLimit(ctx, tenant); rlErr != nil {
		return nil, rlErr
	}

	fileID, err := GenerateStagedOpenAIFileID()
	if err != nil {
		return nil, err
	}
	ttl := s.VideoStageTTL(spooled.ExpiresAfterSeconds)

	// Pass 2: stream 1 MiB chunks directly to dedicated staging Redis.
	putReader, err := spooled.OpenFilePart()
	if err != nil {
		return nil, newOpenAIFileValidationError("failed to read uploaded video file")
	}
	chunkCount, sha256Hex, putErr := s.videoStageStore.Put(ctx, tenant, fileID, putReader, spooled.FileBytes, ttl)
	_ = putReader.Close()
	if putErr != nil {
		return nil, putErr
	}

	routedGroupID := originalGroupID
	if routedGroupID <= 0 && apiKey != nil {
		if candidates := apiKey.CandidateGroupIDs(); len(candidates) > 0 {
			routedGroupID = candidates[0]
		}
	}
	var apiKeyID int64
	if apiKey != nil {
		apiKeyID = apiKey.ID
	}
	nowUnix := time.Now().Unix()
	expiresAt := nowUnix + int64(ttl.Seconds())
	record := &OpenAIFileRecord{
		FileID:        fileID,
		AccountID:     0,
		UserID:        tenant.UserID,
		APIKeyID:      apiKeyID,
		TeamID:        tenant.TeamID,
		GroupID:       originalGroupID,
		RoutedGroupID: routedGroupID,
		SubsiteID:     tenant.SubsiteID,
		Filename:      spooled.Filename,
		Bytes:         spooled.FileBytes,
		Purpose:       spooled.Purpose,
		Status:        "processed",
		CreatedAt:     nowUnix,
		ExpiresAt:     expiresAt,
		StorageMode:   OpenAIFileStorageModeGatewayStaged,
		StagedKind:    OpenAIFileStagedKindVideoMP4,
		ChunkCount:    chunkCount,
		ChunkSize:     OpenAIVideoStageChunkSize,
		ContentSHA256: sha256Hex,
	}

	if saveErr := s.SaveOpenAIFileBinding(ctx, tenant, record, ttl); saveErr != nil {
		s.BestEffortDeleteStagedOpenAIVideo(ctx, tenant, fileID, chunkCount)
		return nil, saveErr
	}
	return record, nil
}

// DeleteStagedOpenAIVideo unlinks all chunks and releases ZSET quota for a
// gateway-staged video file using a bounded detached context.
func (s *OpenAIGatewayService) DeleteStagedOpenAIVideo(ctx context.Context, tenant OpenAIFileTenant, fileID string, chunkCount int) error {
	if s == nil || s.videoStageStore == nil || !ValidateOpenAIFileID(fileID) {
		return nil
	}
	delCtx, cancel := context.WithTimeout(context.WithoutCancel(nonNilContext(ctx)), openAIFileStoreOpTimeout)
	defer cancel()
	return s.videoStageStore.Delete(delCtx, tenant, fileID, chunkCount)
}

// BestEffortDeleteStagedOpenAIVideo triggers bounded asynchronous chunk UNLINK
// and quota release (used for orphan cleanup if metadata persistence fails).
func (s *OpenAIGatewayService) BestEffortDeleteStagedOpenAIVideo(ctx context.Context, tenant OpenAIFileTenant, fileID string, chunkCount int) {
	if s == nil || s.videoStageStore == nil || !ValidateOpenAIFileID(fileID) {
		return
	}
	baseCtx := context.WithoutCancel(nonNilContext(ctx))
	go func() {
		if err := s.DeleteStagedOpenAIVideo(baseCtx, tenant, fileID, chunkCount); err != nil {
			slog.Warn("openai_video_stage_orphan_cleanup_failed", "file_id", fileID, "error", err)
		}
	}()
}

func (s *OpenAIGatewayService) getOpenAIFileSpoolBudget() *openAIFileSpoolBudget {
	if s == nil {
		return newOpenAIFileSpoolBudget(defaultOpenAIFileSpoolBudgetBytes)
	}
	s.openaiFilesSpoolBudgetOnce.Do(func() {
		limit := defaultOpenAIFileSpoolBudgetBytes
		if s.cfg != nil && s.cfg.Gateway.FilesSpoolBudgetBytes > 0 {
			limit = s.cfg.Gateway.FilesSpoolBudgetBytes
		}
		s.openaiFilesSpoolBudget = newOpenAIFileSpoolBudget(limit)
	})
	return s.openaiFilesSpoolBudget
}

func (s *OpenAIGatewayService) getOpenAIFilesStore() OpenAIFilesCache {
	if s == nil {
		return nil
	}
	if store, ok := s.cache.(OpenAIFilesCache); ok && store != nil {
		return store
	}
	s.openaiFilesMemStoreOnce.Do(func() {
		s.openaiFilesMemStore = newMemOpenAIFilesCache()
	})
	return s.openaiFilesMemStore
}

// memOpenAIFilesCache is an in-process thread-safe fallback used only in unit
// tests whose mock GatewayCache does not implement OpenAIFilesCache.
type memOpenAIFilesCache struct {
	mu      sync.RWMutex
	records map[string]memOpenAIFileEntry
	owners  map[string]map[string]int64
}

type memOpenAIFileEntry struct {
	record    OpenAIFileRecord
	expiresAt time.Time
}

func newMemOpenAIFilesCache() *memOpenAIFilesCache {
	return &memOpenAIFilesCache{
		records: make(map[string]memOpenAIFileEntry),
		owners:  make(map[string]map[string]int64),
	}
}

func memOpenAIFileOwnerKey(t OpenAIFileTenant) string {
	return fmt.Sprintf("%d:%d:%d", t.SubsiteID, t.TeamID, t.UserID)
}

func memOpenAIFileMetaKey(t OpenAIFileTenant, fileID string) string {
	return fmt.Sprintf("%d:%d:%d:%s", t.SubsiteID, t.TeamID, t.UserID, fileID)
}

func (m *memOpenAIFilesCache) PingOpenAIFilesStore(context.Context) error { return nil }

func (m *memOpenAIFilesCache) SaveOpenAIFile(_ context.Context, tenant OpenAIFileTenant, record *OpenAIFileRecord, ttl time.Duration) error {
	if record == nil || record.FileID == "" {
		return errors.New("invalid file record")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mKey := memOpenAIFileMetaKey(tenant, record.FileID)
	oKey := memOpenAIFileOwnerKey(tenant)
	m.records[mKey] = memOpenAIFileEntry{
		record:    *record,
		expiresAt: time.Now().Add(ttl),
	}
	if m.owners[oKey] == nil {
		m.owners[oKey] = make(map[string]int64)
	}
	m.owners[oKey][record.FileID] = record.CreatedAt
	return nil
}

func (m *memOpenAIFilesCache) GetOpenAIFile(_ context.Context, tenant OpenAIFileTenant, fileID string) (*OpenAIFileRecord, error) {
	now := time.Now()
	mKey := memOpenAIFileMetaKey(tenant, fileID)
	m.mu.RLock()
	entry, ok := m.records[mKey]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrOpenAIFileNotFound
	}
	if now.After(entry.expiresAt) || (entry.record.ExpiresAt > 0 && now.Unix() >= entry.record.ExpiresAt) {
		_ = m.DeleteOpenAIFile(context.Background(), tenant, fileID)
		return nil, ErrOpenAIFileNotFound
	}
	rec := entry.record
	return &rec, nil
}

func (m *memOpenAIFilesCache) DeleteOpenAIFile(_ context.Context, tenant OpenAIFileTenant, fileID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.records, memOpenAIFileMetaKey(tenant, fileID))
	oKey := memOpenAIFileOwnerKey(tenant)
	if set := m.owners[oKey]; set != nil {
		delete(set, fileID)
		if len(set) == 0 {
			delete(m.owners, oKey)
		}
	}
	return nil
}

func (m *memOpenAIFilesCache) ListOpenAIFiles(_ context.Context, tenant OpenAIFileTenant) ([]*OpenAIFileRecord, error) {
	now := time.Now()
	oKey := memOpenAIFileOwnerKey(tenant)
	m.mu.Lock()
	defer m.mu.Unlock()
	set := m.owners[oKey]
	if len(set) == 0 {
		return nil, nil
	}
	out := make([]*OpenAIFileRecord, 0, len(set))
	for fileID := range set {
		mKey := memOpenAIFileMetaKey(tenant, fileID)
		entry, ok := m.records[mKey]
		if !ok || now.After(entry.expiresAt) || (entry.record.ExpiresAt > 0 && now.Unix() >= entry.record.ExpiresAt) {
			delete(m.records, mKey)
			delete(set, fileID)
			continue
		}
		rec := entry.record
		out = append(out, &rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].FileID > out[j].FileID
	})
	return out, nil
}

func (m *memOpenAIFilesCache) CountActiveOpenAIFiles(ctx context.Context, tenant OpenAIFileTenant) (int, error) {
	items, err := m.ListOpenAIFiles(ctx, tenant)
	if err != nil {
		return 0, err
	}
	return len(items), nil
}

// CheckOpenAIFilesUploadPreconditions verifies Redis readiness and active file
// cap BEFORE uploading bytes to any upstream provider (preventing orphan files).
func (s *OpenAIGatewayService) CheckOpenAIFilesUploadPreconditions(ctx context.Context, tenant OpenAIFileTenant) error {
	store := s.getOpenAIFilesStore()
	if store == nil {
		return ErrOpenAIFilesStoreUnavailable
	}
	opCtx, cancel := context.WithTimeout(nonNilContext(ctx), openAIFileStoreOpTimeout)
	defer cancel()
	if err := store.PingOpenAIFilesStore(opCtx); err != nil {
		return fmt.Errorf("%w: %w", ErrOpenAIFilesStoreUnavailable, err)
	}
	count, err := store.CountActiveOpenAIFiles(opCtx, tenant)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrOpenAIFilesStoreUnavailable, err)
	}
	if maxFiles := s.FilesMaxPerUser(); maxFiles > 0 && count >= maxFiles {
		return ErrOpenAIFileTooManyFiles
	}
	return nil
}

// SaveOpenAIFileBinding persists tenant-scoped file metadata and sticky account binding.
func (s *OpenAIGatewayService) SaveOpenAIFileBinding(ctx context.Context, tenant OpenAIFileTenant, record *OpenAIFileRecord, ttl time.Duration) error {
	store := s.getOpenAIFilesStore()
	if store == nil {
		return ErrOpenAIFilesStoreUnavailable
	}
	opCtx, cancel := context.WithTimeout(context.WithoutCancel(nonNilContext(ctx)), openAIFileStoreOpTimeout)
	defer cancel()
	if err := store.SaveOpenAIFile(opCtx, tenant, record, ttl); err != nil {
		return fmt.Errorf("%w: %w", ErrOpenAIFilesStoreUnavailable, err)
	}
	return nil
}

// DeleteOpenAIFileBinding removes tenant-scoped file metadata and owner index entry.
func (s *OpenAIGatewayService) DeleteOpenAIFileBinding(ctx context.Context, tenant OpenAIFileTenant, fileID string) error {
	store := s.getOpenAIFilesStore()
	if store == nil {
		return ErrOpenAIFilesStoreUnavailable
	}
	opCtx, cancel := context.WithTimeout(context.WithoutCancel(nonNilContext(ctx)), openAIFileStoreOpTimeout)
	defer cancel()
	if err := store.DeleteOpenAIFile(opCtx, tenant, fileID); err != nil {
		return fmt.Errorf("%w: %w", ErrOpenAIFilesStoreUnavailable, err)
	}
	return nil
}

// OpenAIFileListOptions defines OpenAI-compatible GET /v1/files query filters.
type OpenAIFileListOptions struct {
	Purpose string
	Limit   int
	After   string
	Order   string // "desc" (default) or "asc"
}

// OpenAIFileListResponse matches OpenAI's GET /v1/files response envelope.
type OpenAIFileListResponse struct {
	Object  string                `json:"object"`
	Data    []OpenAIFileAPIObject `json:"data"`
	FirstID *string               `json:"first_id,omitempty"`
	LastID  *string               `json:"last_id,omitempty"`
	HasMore bool                  `json:"has_more"`
}

// ListOpenAIFilesForKey lists ONLY the authenticated caller's own files within
// their tenant & API key group scope; it NEVER queries upstream GET /v1/files.
func (s *OpenAIGatewayService) ListOpenAIFilesForKey(
	ctx context.Context,
	apiKey *APIKey,
	tenant OpenAIFileTenant,
	opts OpenAIFileListOptions,
) (*OpenAIFileListResponse, error) {
	store := s.getOpenAIFilesStore()
	if store == nil {
		return nil, ErrOpenAIFilesStoreUnavailable
	}
	opCtx, cancel := context.WithTimeout(nonNilContext(ctx), openAIFileStoreOpTimeout)
	defer cancel()
	allRecords, err := store.ListOpenAIFiles(opCtx, tenant)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOpenAIFilesStoreUnavailable, err)
	}

	purposeFilter := strings.ToLower(strings.TrimSpace(opts.Purpose))
	filtered := make([]*OpenAIFileRecord, 0, len(allRecords))
	for _, rec := range allRecords {
		if rec == nil {
			continue
		}
		if rec.UserID != tenant.UserID || rec.TeamID != tenant.TeamID || rec.SubsiteID != tenant.SubsiteID {
			continue
		}
		if !apiKeyAllowsOpenAIFileRecord(apiKey, rec) {
			continue
		}
		if purposeFilter != "" && !strings.EqualFold(rec.Purpose, purposeFilter) {
			continue
		}
		filtered = append(filtered, rec)
	}

	order := strings.ToLower(strings.TrimSpace(opts.Order))
	if order == "asc" {
		sort.Slice(filtered, func(i, j int) bool {
			if filtered[i].CreatedAt != filtered[j].CreatedAt {
				return filtered[i].CreatedAt < filtered[j].CreatedAt
			}
			return filtered[i].FileID < filtered[j].FileID
		})
	} else {
		sort.Slice(filtered, func(i, j int) bool {
			if filtered[i].CreatedAt != filtered[j].CreatedAt {
				return filtered[i].CreatedAt > filtered[j].CreatedAt
			}
			return filtered[i].FileID > filtered[j].FileID
		})
	}

	if after := strings.TrimSpace(opts.After); after != "" {
		startIdx := len(filtered)
		for i, rec := range filtered {
			if rec.FileID == after {
				startIdx = i + 1
				break
			}
		}
		filtered = filtered[startIdx:]
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = openAIFileListDefaultLimit
	}
	if limit < openAIFileListMinLimit {
		limit = openAIFileListMinLimit
	}
	if limit > openAIFileListMaxLimit {
		limit = openAIFileListMaxLimit
	}

	hasMore := len(filtered) > limit
	if hasMore {
		filtered = filtered[:limit]
	}

	data := make([]OpenAIFileAPIObject, 0, len(filtered))
	for _, rec := range filtered {
		data = append(data, rec.ToAPIObject())
	}
	resp := &OpenAIFileListResponse{
		Object:  "list",
		Data:    data,
		HasMore: hasMore,
	}
	if len(data) > 0 {
		first := data[0].ID
		last := data[len(data)-1].ID
		resp.FirstID = &first
		resp.LastID = &last
	}
	return resp, nil
}

// apiKeyAllowsOpenAIFileRecord verifies that the caller's API key has group
// scope access to the concrete group holding the uploaded file.
func apiKeyAllowsOpenAIFileRecord(apiKey *APIKey, rec *OpenAIFileRecord) bool {
	if apiKey == nil || rec == nil {
		return false
	}
	effectiveGroupID := rec.RoutedGroupID
	if effectiveGroupID <= 0 {
		effectiveGroupID = rec.GroupID
	}
	candidates := apiKey.CandidateGroupIDs()
	if len(candidates) == 0 {
		return effectiveGroupID == 0
	}
	if effectiveGroupID <= 0 {
		return false
	}
	for _, gid := range candidates {
		if gid == effectiveGroupID {
			return true
		}
	}
	return false
}

func (s *OpenAIGatewayService) getOpenAIFileBoundAccount(ctx context.Context, accountID int64) (*Account, error) {
	if accountID <= 0 {
		return nil, ErrOpenAIFileAccountUnavailable
	}
	if s == nil || (s.schedulerSnapshot == nil && s.accountRepo == nil) {
		return nil, ErrOpenAIFileAccountUnavailable
	}
	var account *Account
	var err error
	if s.schedulerSnapshot != nil {
		account, err = s.schedulerSnapshot.GetAccount(ctx, accountID)
		if err != nil && s.accountRepo == nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, ErrOpenAIFileAccountUnavailable
			}
			return nil, fmt.Errorf("%w: %w", ErrOpenAIFilesStoreUnavailable, err)
		}
	}
	if account == nil && s.accountRepo != nil {
		account, err = s.accountRepo.GetByID(ctx, accountID)
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, ErrOpenAIFileAccountUnavailable
			}
			return nil, fmt.Errorf("%w: %w", ErrOpenAIFilesStoreUnavailable, err)
		}
	}
	if account == nil {
		return nil, ErrOpenAIFileAccountUnavailable
	}
	return account, nil
}

func openAIFileAccountMatchesAllowedGroupAndSubsite(account *Account, apiKey *APIKey, tenant OpenAIFileTenant, rec *OpenAIFileRecord) bool {
	if account == nil || !account.IsOpenAI() {
		return false
	}
	// Self-operated subsite accounts must belong to the caller's subsite.
	if account.SubsiteID != nil && *account.SubsiteID > 0 && *account.SubsiteID != tenant.SubsiteID {
		return false
	}
	// Verify TOCTOU group membership: account must still belong to the allowed
	// group (preventing access after admin removes account from the group).
	if rec.RoutedGroupID > 0 {
		gid := rec.RoutedGroupID
		if openAIStickyAccountMatchesGroup(account, &gid) {
			return true
		}
		// Composite groups may schedule accounts under the composite group itself
		// or via a candidate group ID on the key.
		if rec.GroupID > 0 && rec.GroupID != rec.RoutedGroupID {
			orig := rec.GroupID
			if openAIStickyAccountMatchesGroup(account, &orig) {
				return true
			}
		}
		return false
	}
	if rec.GroupID > 0 {
		gid := rec.GroupID
		return openAIStickyAccountMatchesGroup(account, &gid)
	}
	if apiKey != nil && len(apiKey.CandidateGroupIDs()) > 0 {
		for _, gid := range apiKey.CandidateGroupIDs() {
			g := gid
			if openAIStickyAccountMatchesGroup(account, &g) {
				return true
			}
		}
		return false
	}
	return openAIStickyAccountMatchesGroup(account, nil)
}

// AuthorizeOpenAIFileAccess validates file ID format, tenant ownership, API-key
// group scope, and TOCTOU bound-account group/subsite membership.
func (s *OpenAIGatewayService) AuthorizeOpenAIFileAccess(
	ctx context.Context,
	apiKey *APIKey,
	tenant OpenAIFileTenant,
	fileID string,
) (*OpenAIFileRecord, *Account, error) {
	if !ValidateOpenAIFileID(fileID) {
		return nil, nil, ErrOpenAIFileInvalidID
	}
	store := s.getOpenAIFilesStore()
	if store == nil {
		return nil, nil, ErrOpenAIFilesStoreUnavailable
	}
	opCtx, cancel := context.WithTimeout(nonNilContext(ctx), openAIFileStoreOpTimeout)
	defer cancel()
	rec, err := store.GetOpenAIFile(opCtx, tenant, fileID)
	if err != nil {
		if errors.Is(err, ErrOpenAIFileNotFound) {
			return nil, nil, ErrOpenAIFileNotFound
		}
		return nil, nil, fmt.Errorf("%w: %w", ErrOpenAIFilesStoreUnavailable, err)
	}
	if rec == nil || rec.UserID != tenant.UserID || rec.TeamID != tenant.TeamID || rec.SubsiteID != tenant.SubsiteID {
		return nil, nil, ErrOpenAIFileNotFound
	}
	if !apiKeyAllowsOpenAIFileRecord(apiKey, rec) {
		return nil, nil, ErrOpenAIFileNotFound
	}
	if rec.IsGatewayStaged() {
		return rec, nil, nil
	}
	account, accErr := s.getOpenAIFileBoundAccount(ctx, rec.AccountID)
	if accErr != nil {
		return rec, nil, accErr
	}
	if !openAIFileAccountMatchesAllowedGroupAndSubsite(account, apiKey, tenant, rec) {
		return nil, nil, ErrOpenAIFileNotFound
	}
	return rec, account, nil
}

// SelectAccountForOpenAIFilesAlongKeyRoutes selects an eligible OpenAI API-key
// account across the key's route groups for POST /v1/files, skipping OAuth/SIWC
// accounts and learned Files-unsupported accounts. Video uploads prefer
// Responses + video_read-capable accounts supporting gpt-6.3-astra.
func (s *OpenAIGatewayService) SelectAccountForOpenAIFilesAlongKeyRoutes(
	ctx context.Context,
	apiKey *APIKey,
	sessionHash string,
	isVideo bool,
	excludedIDs map[int64]struct{},
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error) {
	if s == nil || apiKey == nil {
		return nil, OpenAIAccountScheduleDecision{}, apiKey, ErrNoAvailableAccounts
	}
	baseCtx := withRouteSessionHash(WithOpenAIProfitControlSuppressed(ctx), sessionHash)
	s.prefetchStickyAndFailedForKey(baseCtx, apiKey, sessionHash)

	runPass := func(passCtx context.Context, requestedModel string, reqCap OpenAIEndpointCapability) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error) {
		return s.selectAlongKeyRoutes(passCtx, apiKey, []string{PlatformOpenAI}, requestedModel, func(routeCtx context.Context, groupID *int64, _ []string, model string) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
			if group := openAIGroupFromContext(routeCtx, groupID); group != nil && group.Platform != PlatformOpenAI && group.Platform != PlatformComposite {
				return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
			}
			return s.SelectAccountWithSchedulerForCapability(
				routeCtx,
				groupID,
				"",
				sessionHash,
				model,
				excludedIDs,
				OpenAIUpstreamTransportHTTPSSE,
				reqCap,
				false,
				false,
				false,
				PlatformOpenAI,
			)
		})
	}

	if isVideo {
		videoCtx := WithOpenAISIWCRequiredCapabilityMask(
			baseCtx,
			OpenAISIWCCapabilityFiles|OpenAISIWCCapabilityVideoRead|OpenAISIWCCapabilityAudioVideo,
		)
		if sel, dec, rk, err := runPass(videoCtx, openAIVideoPreferredModel, OpenAIEndpointCapabilityFilesResponses); err == nil && sel != nil && sel.Account != nil {
			return sel, dec, rk, nil
		}
		if sel, dec, rk, err := runPass(videoCtx, "", OpenAIEndpointCapabilityFilesResponses); err == nil && sel != nil && sel.Account != nil {
			return sel, dec, rk, nil
		}
	}

	filesCtx := WithOpenAISIWCRequiredCapabilityMask(baseCtx, OpenAISIWCCapabilityFiles)
	return runPass(filesCtx, "", OpenAIEndpointCapabilityFiles)
}

func (s *OpenAIGatewayService) hasFreshLocalOpenAIFilesUnsupported(accountID int64, now time.Time) bool {
	if s == nil || accountID <= 0 {
		return false
	}
	cache := s.getOpenAISIWCCapabilityCache()
	if cache == nil {
		return false
	}
	_, hit, freshMask := cache.getWithFastRejectFreshness(accountID, now)
	return hit && freshMask&OpenAISIWCCapabilityFiles != 0
}

// CanFallbackOpenAIVideoUploadToStaging reports whether every persistently
// configured active OpenAI /v1/files API-key account reachable by apiKey has
// already been confirmed unsupported for /v1/files (either during this request
// or via a fresh local OpenAISIWCCapabilityFiles record).
//
// If ANY active configured native /v1/files API-key account is merely cooling
// down (429/529/overload/temp_unschedulable/circuit-open/busy) or untouched
// (e.g. failover budget/switch limit hit early), or if pool inspection fails
// (e.g. ErrSchedulerCacheNotReady), this returns false (fail-closed) so native
// official API-key traffic NEVER silently degrades to gateway_staged.
func (s *OpenAIGatewayService) CanFallbackOpenAIVideoUploadToStaging(
	ctx context.Context,
	apiKey *APIKey,
	confirmedUnsupportedIDs map[int64]struct{},
) bool {
	if s == nil || apiKey == nil {
		return false
	}
	ctx = withSchedulerRequestMode(ctx, s.accountRepo, s.schedulerSnapshot)
	now := time.Now()

	checkPool := func(groupID *int64) bool {
		accounts, err := s.listConfiguredPoolAccounts(ctx, groupID, PlatformOpenAI)
		if err != nil {
			return false
		}
		for i := range accounts {
			account := &accounts[i]
			if !account.IsActive() || !account.Schedulable {
				continue
			}
			if !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFiles) {
				continue
			}
			if _, confirmed := confirmedUnsupportedIDs[account.ID]; confirmed {
				continue
			}
			if s.hasFreshLocalOpenAIFilesUnsupported(account.ID, now) {
				continue
			}
			return false
		}
		return true
	}

	groupIDs := apiKey.CandidateGroupIDs()
	if len(groupIDs) == 0 {
		return checkPool(apiKey.GroupID)
	}

	for _, gid := range groupIDs {
		group := apiKey.Group
		if group == nil || group.ID != gid || !group.Hydrated {
			routed, err := s.hydrateAPIKeyGroup(ctx, apiKey, gid)
			if err != nil {
				if errors.Is(err, ErrGroupNotFound) {
					continue
				}
				return false
			}
			if routed != nil {
				group = routed.Group
			}
		}
		if group != nil {
			if !IsGroupContextValid(group) || !group.IsActiveForSubsiteID(apiKey.EffectiveSubsiteID()) {
				continue
			}
			if group.Platform != PlatformOpenAI && group.Platform != PlatformComposite {
				continue
			}
		}
		g := gid
		if !checkPool(&g) {
			return false
		}
	}
	return true
}

// OpenAIFilePinnedResolution holds the validated account binding (or
// gateway-staged marker) resolved from one or more file_id references inside a
// Responses / Chat / WS request.
type OpenAIFilePinnedResolution struct {
	Record          *OpenAIFileRecord
	Records         []*OpenAIFileRecord
	Account         *Account
	FileIDs         []string
	AccountID       int64
	IsGatewayStaged bool
}

// OpenAIFileRoutingError carries an exact HTTP status & safe client message for
// file_id validation, ownership, conflict, or pinned-account unavailability.
type OpenAIFileRoutingError struct {
	Status            int
	Code              string
	Message           string
	Cause             error
	RetryAfterSeconds int
}

func (e *OpenAIFileRoutingError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *OpenAIFileRoutingError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func decodeGJSONString(r gjson.Result) string {
	if r.Type != gjson.String {
		return ""
	}
	if strings.ContainsRune(r.Raw, '\\') {
		var unescaped string
		if err := json.Unmarshal([]byte(r.Raw), &unescaped); err == nil {
			return unescaped
		}
	}
	return r.Str
}

// ExtractOpenAIRequestFileIDs extracts all distinct file_id / file_ids references
// from an inbound OpenAI Responses, Responses WebSocket, or Chat Completions JSON
// body (including attachments, tools[].container.file_ids, and unicode-escaped
// JSON keys/values such as "file\u005fid"). Uses a fast substring guard so
// ordinary ASCII text requests allocate nothing.
func ExtractOpenAIRequestFileIDs(body []byte, isChat bool) ([]string, error) {
	if len(body) == 0 {
		return nil, nil
	}
	hasEscape := HasJSONIdentifierUnicodeEscape(body)
	hasFileIDKey := bytes.Contains(body, []byte(`"file_id"`)) || bytes.Contains(body, []byte(`"file_ids"`))
	hasVideoRefKey := !isChat && bytesContainsASCIIFold(body, "input_video_reference")
	if !hasEscape && !hasFileIDKey && !hasVideoRefKey {
		return nil, nil
	}

	root := openAIRequestPayloadView(body)
	if !root.IsObject() {
		return nil, nil
	}

	seen := make(map[string]struct{}, 4)
	var fileIDs []string
	var scanErr error

	addFileID := func(raw string) bool {
		id := strings.TrimSpace(raw)
		if id == "" {
			return true
		}
		if !ValidateOpenAIFileID(id) {
			scanErr = ErrOpenAIFileInvalidID
			return false
		}
		if _, dup := seen[id]; dup {
			return true
		}
		if len(fileIDs) >= maxOpenAIRequestFileIDs {
			scanErr = newOpenAIFileValidationError("too many distinct file_id references in a single request")
			return false
		}
		seen[id] = struct{}{}
		fileIDs = append(fileIDs, id)
		return true
	}

	var scanNode func(node gjson.Result, depth int) bool
	scanNode = func(node gjson.Result, depth int) bool {
		if depth > maxOpenAIRequestScanDepth || scanErr != nil || !node.Exists() {
			return scanErr == nil
		}
		if node.IsArray() {
			node.ForEach(func(_, elem gjson.Result) bool {
				return scanNode(elem, depth+1)
			})
			return scanErr == nil
		}
		if !node.IsObject() {
			return true
		}

		var typ, execution string
		var hasFileIDOnNode bool
		node.ForEach(func(k, v gjson.Result) bool {
			if scanErr != nil {
				return false
			}
			keyName := decodeGJSONString(k)
			// Skip inert user-defined metadata map at request root.
			if depth == 0 && keyName == "metadata" {
				return true
			}
			switch keyName {
			case "type":
				if v.Type == gjson.String {
					typ = strings.ToLower(strings.TrimSpace(decodeGJSONString(v)))
				}
			case "execution":
				if v.Type == gjson.String {
					execution = strings.ToLower(strings.TrimSpace(decodeGJSONString(v)))
				}
			case "file_id":
				if v.Type == gjson.String {
					fid := strings.TrimSpace(decodeGJSONString(v))
					if fid != "" {
						hasFileIDOnNode = true
						if !addFileID(fid) {
							return false
						}
					}
				}
			case "file_ids":
				if v.IsArray() {
					v.ForEach(func(_, elem gjson.Result) bool {
						if elem.Type == gjson.String {
							if !addFileID(decodeGJSONString(elem)) {
								return false
							}
						}
						return true
					})
					if scanErr != nil {
						return false
					}
				} else if v.Type == gjson.String {
					if !addFileID(decodeGJSONString(v)) {
						return false
					}
				}
			default:
				if v.IsArray() || v.IsObject() {
					if !scanNode(v, depth+1) {
						return false
					}
				}
			}
			return scanErr == nil
		})
		if scanErr != nil {
			return false
		}
		if !isChat && typ == "input_video_reference" && execution == "server" && !hasFileIDOnNode {
			scanErr = ErrOpenAIFileMissingServerFileID
			return false
		}
		return true
	}

	scanNode(root, 0)
	if scanErr != nil {
		return nil, scanErr
	}
	return fileIDs, nil
}

// HasOpenAIServerVideoReadRequest reports whether a Responses JSON body requests
// server-side video_read execution (`execution: "server"` on tools or input_video_reference).
func HasOpenAIServerVideoReadRequest(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	hasEscape := HasJSONIdentifierUnicodeEscape(body)
	if !hasEscape && !bytesContainsASCIIFold(body, "video_read") && !bytesContainsASCIIFold(body, "input_video_reference") {
		return false
	}
	root := openAIRequestPayloadView(body)
	if !root.IsObject() {
		return false
	}
	isServerVideoObj := func(obj gjson.Result, wantType string) bool {
		if !obj.IsObject() {
			return false
		}
		var typ, execution string
		obj.ForEach(func(k, v gjson.Result) bool {
			switch decodeGJSONString(k) {
			case "type":
				if v.Type == gjson.String {
					typ = strings.ToLower(strings.TrimSpace(decodeGJSONString(v)))
				}
			case "execution":
				if v.Type == gjson.String {
					execution = strings.ToLower(strings.TrimSpace(decodeGJSONString(v)))
				}
			}
			return true
		})
		return typ == wantType && execution == "server"
	}

	found := false
	root.ForEach(func(k, v gjson.Result) bool {
		switch decodeGJSONString(k) {
		case "tools":
			if v.IsArray() {
				v.ForEach(func(_, tool gjson.Result) bool {
					if isServerVideoObj(tool, "video_read") {
						found = true
						return false
					}
					return true
				})
			}
		case "input":
			if v.IsArray() {
				v.ForEach(func(_, item gjson.Result) bool {
					if isServerVideoObj(item, "input_video_reference") {
						found = true
						return false
					}
					if item.IsObject() {
						item.ForEach(func(ik, iv gjson.Result) bool {
							if decodeGJSONString(ik) == "content" && iv.IsArray() {
								iv.ForEach(func(_, part gjson.Result) bool {
									if isServerVideoObj(part, "input_video_reference") {
										found = true
										return false
									}
									return true
								})
							}
							return !found
						})
					}
					return !found
				})
			}
		}
		return !found
	})
	return found
}

// HasOpenAIVideoReadOrVideoReferenceRequest reports whether a Responses JSON body
// uses native video_read or input_video_reference (which requires native Responses API
// and must never be downgraded to Chat Completions).
func HasOpenAIVideoReadOrVideoReferenceRequest(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	hasEscape := HasJSONIdentifierUnicodeEscape(body)
	if !hasEscape &&
		!bytesContainsASCIIFold(body, "video_read") &&
		!bytesContainsASCIIFold(body, "input_video_reference") &&
		!bytesContainsASCIIFold(body, "input_video") &&
		!bytesContainsASCIIFold(body, "video_metadata_call") &&
		!bytesContainsASCIIFold(body, "video_read_call") {
		return false
	}
	root := openAIRequestPayloadView(body)
	if !root.IsObject() {
		return false
	}
	found := false
	var scanVideoType func(node gjson.Result, depth int)
	scanVideoType = func(node gjson.Result, depth int) {
		if found || depth > maxOpenAIRequestScanDepth || !node.Exists() {
			return
		}
		if node.IsArray() {
			node.ForEach(func(_, elem gjson.Result) bool {
				scanVideoType(elem, depth+1)
				return !found
			})
			return
		}
		if !node.IsObject() {
			return
		}
		node.ForEach(func(k, v gjson.Result) bool {
			keyName := decodeGJSONString(k)
			if keyName == "type" && v.Type == gjson.String {
				switch strings.ToLower(strings.TrimSpace(decodeGJSONString(v))) {
				case "video_read", "input_video_reference", "input_video", "video_metadata_call", "video_read_call":
					found = true
					return false
				}
			}
			if v.IsArray() || v.IsObject() {
				scanVideoType(v, depth+1)
			}
			return !found
		})
	}
	root.ForEach(func(k, v gjson.Result) bool {
		switch decodeGJSONString(k) {
		case "tools", "input":
			scanVideoType(v, 0)
		}
		return !found
	})
	return found
}

// ResolveOpenAIRequestPinnedFile resolves and authorizes all file_id references
// in a Responses, Chat Completions, or Responses WebSocket payload, enforcing
// tenant/group ownership, multi-file same-account consistency, and
// previous_response_id cross-account conflict checks.
func (s *OpenAIGatewayService) ResolveOpenAIRequestPinnedFile(
	ctx context.Context,
	apiKey *APIKey,
	userID int64,
	body []byte,
	isChat bool,
	previousResponseID string,
) (*OpenAIFilePinnedResolution, error) {
	fileIDs, err := ExtractOpenAIRequestFileIDs(body, isChat)
	if err != nil {
		if errors.Is(err, ErrOpenAIFileInvalidID) || errors.Is(err, ErrOpenAIFileMissingServerFileID) {
			return nil, &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: err.Error(),
				Cause:   err,
			}
		}
		var valErr *OpenAIFileValidationError
		if errors.As(err, &valErr) {
			return nil, &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: valErr.Message,
				Cause:   err,
			}
		}
		return nil, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: "invalid file reference in request",
			Cause:   err,
		}
	}
	if len(fileIDs) == 0 {
		return nil, nil
	}

	tenant := ResolveOpenAIFileTenant(apiKey, userID)
	var firstRecord *OpenAIFileRecord
	var firstAccount *Account
	records := make([]*OpenAIFileRecord, 0, len(fileIDs))
	hasStaged := false
	hasPassthrough := false
	for _, fileID := range fileIDs {
		rec, account, authErr := s.AuthorizeOpenAIFileAccess(ctx, apiKey, tenant, fileID)
		if authErr != nil {
			switch {
			case errors.Is(authErr, ErrOpenAIFileInvalidID):
				return nil, &OpenAIFileRoutingError{
					Status:  http.StatusBadRequest,
					Code:    "invalid_request_error",
					Message: authErr.Error(),
					Cause:   authErr,
				}
			case errors.Is(authErr, ErrOpenAIFileNotFound):
				return nil, &OpenAIFileRoutingError{
					Status:  http.StatusNotFound,
					Code:    "file_not_found",
					Message: fmt.Sprintf("File %q not found or not accessible", fileID),
					Cause:   ErrOpenAIFileNotFound,
				}
			case errors.Is(authErr, ErrOpenAIFileAccountUnavailable):
				return nil, &OpenAIFileRoutingError{
					Status:  http.StatusServiceUnavailable,
					Code:    "service_unavailable",
					Message: fmt.Sprintf("The upstream account holding file %q is currently unavailable; please retry or re-upload the file", fileID),
					Cause:   ErrOpenAIFileAccountUnavailable,
				}
			default:
				return nil, &OpenAIFileRoutingError{
					Status:  http.StatusServiceUnavailable,
					Code:    "server_error",
					Message: "File metadata store is temporarily unavailable",
					Cause:   authErr,
				}
			}
		}
		if rec.IsGatewayStaged() {
			hasStaged = true
		} else {
			hasPassthrough = true
		}
		if hasStaged && hasPassthrough {
			return nil, &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: ErrOpenAIFileMixedStorageConflict.Error(),
				Cause:   ErrOpenAIFileMixedStorageConflict,
			}
		}
		records = append(records, rec)
		if firstRecord == nil {
			firstRecord = rec
			firstAccount = account
			continue
		}
		if !hasStaged && rec.AccountID != firstRecord.AccountID {
			return nil, &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: ErrOpenAIFileCrossAccountConflict.Error(),
				Cause:   ErrOpenAIFileCrossAccountConflict,
			}
		}
	}

	if hasStaged {
		return &OpenAIFilePinnedResolution{
			Record:          firstRecord,
			Records:         records,
			Account:         nil,
			FileIDs:         fileIDs,
			AccountID:       0,
			IsGatewayStaged: true,
		}, nil
	}

	// Enforce previous_response_id <-> file_id account alignment.
	if prevID := strings.TrimSpace(previousResponseID); prevID != "" && s != nil {
		if store := s.getOpenAIWSStateStore(); store != nil {
			checkGroups := make([]int64, 0, 3)
			if apiKey != nil && apiKey.GroupID != nil {
				checkGroups = append(checkGroups, *apiKey.GroupID)
			}
			if firstRecord.RoutedGroupID > 0 {
				checkGroups = append(checkGroups, firstRecord.RoutedGroupID)
			}
			if firstRecord.GroupID > 0 {
				checkGroups = append(checkGroups, firstRecord.GroupID)
			}
			if len(checkGroups) == 0 {
				checkGroups = append(checkGroups, 0)
			}
			seenGroup := make(map[int64]struct{}, len(checkGroups))
			for _, gid := range checkGroups {
				if _, done := seenGroup[gid]; done {
					continue
				}
				seenGroup[gid] = struct{}{}
				prevAccountID, lookupErr := store.GetResponseAccount(ctx, gid, prevID)
				if lookupErr == nil && prevAccountID > 0 && prevAccountID != firstRecord.AccountID {
					return nil, &OpenAIFileRoutingError{
						Status:  http.StatusBadRequest,
						Code:    "invalid_request_error",
						Message: "previous_response_id and referenced file_id belong to different upstream accounts",
						Cause:   ErrOpenAIFileCrossAccountConflict,
					}
				}
			}
		}
	}

	return &OpenAIFilePinnedResolution{
		Record:          firstRecord,
		Records:         records,
		Account:         firstAccount,
		FileIDs:         fileIDs,
		AccountID:       firstRecord.AccountID,
		IsGatewayStaged: false,
	}, nil
}

// SelectPinnedOpenAIFileAccount strictly admits ONLY the pinned upstream account
// holding the referenced file(s) with DisableStickyEscape=true and
// PreserveStickyBinding=true, never escaping to another account.
func (s *OpenAIGatewayService) SelectPinnedOpenAIFileAccount(
	ctx context.Context,
	apiKey *APIKey,
	pinned *OpenAIFilePinnedResolution,
	requestedModel string,
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requireCompact bool,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error) {
	decision := OpenAIAccountScheduleDecision{Layer: openAIAccountScheduleLayerSessionSticky}
	if pinned != nil && pinned.IsGatewayStaged {
		return nil, decision, apiKey, NewOpenAIStagedFileUnsupportedEndpointError("pinned upstream account routing")
	}
	if s == nil || apiKey == nil || pinned == nil || pinned.Record == nil || pinned.AccountID <= 0 {
		return nil, decision, apiKey, &OpenAIFileRoutingError{
			Status:  http.StatusServiceUnavailable,
			Code:    "service_unavailable",
			Message: ErrOpenAIFileAccountUnavailable.Error(),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}

	routedKey := apiKey
	targetGroupID := pinned.Record.RoutedGroupID
	if targetGroupID <= 0 {
		targetGroupID = pinned.Record.GroupID
	}
	if targetGroupID > 0 {
		sameGroup := apiKey.GroupID != nil && *apiKey.GroupID == targetGroupID && apiKey.Group != nil && apiKey.Group.ID == targetGroupID
		if !sameGroup {
			resolved, resolveErr := s.ResolveAPIKeyRouteGroup(ctx, apiKey, targetGroupID)
			if resolveErr != nil || resolved == nil || resolved.GroupID == nil || *resolved.GroupID != targetGroupID {
				if errors.Is(resolveErr, ErrSchedulerCacheNotReady) {
					return nil, decision, apiKey, &OpenAIFileRoutingError{
						Status:  http.StatusServiceUnavailable,
						Code:    "service_unavailable",
						Message: fmt.Sprintf("The upstream account holding file %q is currently unavailable; please retry later", pinned.Record.FileID),
						Cause:   ErrOpenAIFileAccountUnavailable,
					}
				}
				return nil, decision, apiKey, &OpenAIFileRoutingError{
					Status:  http.StatusNotFound,
					Code:    "not_found",
					Message: ErrOpenAIFileNotFound.Error(),
					Cause:   ErrOpenAIFileNotFound,
				}
			}
			routedKey = resolved
		}
	}
	if routedKey.Group != nil && (!IsGroupContextValid(routedKey.Group) || !routedKey.Group.IsActiveForSubsiteID(routedKey.EffectiveSubsiteID())) {
		return nil, decision, apiKey, &OpenAIFileRoutingError{
			Status:  http.StatusNotFound,
			Code:    "not_found",
			Message: ErrOpenAIFileNotFound.Error(),
			Cause:   ErrOpenAIFileNotFound,
		}
	}

	var groupIDPtr *int64
	if routedKey.GroupID != nil {
		gid := *routedKey.GroupID
		groupIDPtr = &gid
	} else if targetGroupID > 0 {
		gid := targetGroupID
		groupIDPtr = &gid
	}

	effectiveModel := strings.TrimSpace(requestedModel)
	if effectiveModel != "" && groupIDPtr != nil {
		if mapping := s.ResolveChannelMapping(ctx, *groupIDPtr, effectiveModel); mapping.Mapped && strings.TrimSpace(mapping.MappedModel) != "" {
			effectiveModel = strings.TrimSpace(mapping.MappedModel)
		}
	}

	ctx = withSchedulerRequestMode(ctx, s.accountRepo, s.schedulerSnapshot)
	ctx = s.withOpenAIQuotaAutoPauseContext(ctx)
	ctx = s.withOpenAIGroupPrivacyRequirement(ctx, groupIDPtr)
	ctx = s.withOpenAISIWCCapabilityGate(ctx)

	// Re-check account directly so we can distinguish unsupported video_read /
	// model incompatibility from transient unavailability.
	account, accErr := s.getOpenAIFileBoundAccount(ctx, pinned.AccountID)
	if accErr != nil || account == nil {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusServiceUnavailable,
			Code:    "service_unavailable",
			Message: fmt.Sprintf("The upstream account holding file %q is currently unavailable; please retry or re-upload the file", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	if !account.IsOpenAI() || !account.IsSchedulable() {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusServiceUnavailable,
			Code:    "service_unavailable",
			Message: fmt.Sprintf("The upstream account holding file %q is currently unavailable; please retry or re-upload the file", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	if effectiveModel != "" && !account.IsModelSupported(effectiveModel) {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("The upstream account holding file %q does not support model %q; please re-upload the file", pinned.Record.FileID, requestedModel),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	// NativeCompaction is a soft routing preference for multi-account pools; a
	// file-pinned request has no alternative owner account and must not fail with
	// 400 solely because its owner emits synthetic compaction.
	pinnedCtx := withoutOpenAISIWCCapabilityMask(ctx, OpenAISIWCCapabilityNativeCompaction)
	if vetoed, _ := s.openAISIWCCapabilityVetoReason(pinnedCtx, account); vetoed {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("The upstream account holding file %q does not support the requested capability (such as server-side video_read); please re-upload the file", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	if !accountSupportsOpenAICapabilities(account, requiredCapability, "") {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("The upstream account holding file %q does not support this endpoint capability; please re-upload the file", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}

	if s.openAIGroupRequiresPrivacySet(ctx, groupIDPtr) && !account.IsPrivacySet() {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusServiceUnavailable,
			Code:    "service_unavailable",
			Message: fmt.Sprintf("The upstream account holding file %q does not satisfy this group's privacy requirement", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	if !s.isOpenAIAccountTransportCompatible(account, requiredTransport) {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("The upstream account holding file %q does not support this transport", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	if !account.IsSchedulableForModelWithContext(ctx, effectiveModel) {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusServiceUnavailable,
			Code:    "service_unavailable",
			Message: fmt.Sprintf("The upstream account holding file %q is currently rate-limited or unavailable; please retry later", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	rechecked := s.recheckSelectedOpenAIAccountFromDB(pinnedCtx, account, groupIDPtr, PlatformOpenAI, effectiveModel, requireCompact, requiredCapability)
	if rechecked == nil || (accountRequiresOpenAICompactCapability(ctx, rechecked) && openAICompactSupportTier(rechecked) == 0) {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusServiceUnavailable,
			Code:    "service_unavailable",
			Message: fmt.Sprintf("The upstream account holding file %q is currently unavailable; please retry or re-upload the file", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	account = rechecked

	// Acquire account concurrency slot strictly for the pinned account without
	// escaping to any other account and without requiring a Redis sticky cache.
	slotRes, acquireErr := s.tryAcquireAccountSlot(ctx, account.ID, account.Concurrency)
	if acquireErr != nil {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusServiceUnavailable,
			Code:    "service_unavailable",
			Message: fmt.Sprintf("The upstream account holding file %q is currently busy; please retry later", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	var selection *AccountSelectionResult
	if slotRes != nil && slotRes.Acquired {
		selection = attachSelectionProfitGate(ctx, &AccountSelectionResult{
			Account:          s.isolateSelectedAccount(account),
			Acquired:         true,
			ReleaseFunc:      slotRes.ReleaseFunc,
			AccountRequestID: slotRes.RequestID,
		})
	} else if s.concurrencyService != nil {
		cfg := s.schedulingConfig()
		selection = attachSelectionProfitGate(ctx, &AccountSelectionResult{
			Account: s.isolateSelectedAccount(account),
			WaitPlan: &AccountWaitPlan{
				AccountID:      account.ID,
				MaxConcurrency: account.Concurrency,
				Timeout:        cfg.StickySessionWaitTimeout,
				MaxWaiting:     cfg.StickySessionMaxWaiting,
			},
		})
	}
	if selection == nil || selection.Account == nil {
		return nil, decision, routedKey, &OpenAIFileRoutingError{
			Status:  http.StatusServiceUnavailable,
			Code:    "service_unavailable",
			Message: fmt.Sprintf("The upstream account holding file %q is currently unavailable; please retry or re-upload the file", pinned.Record.FileID),
			Cause:   ErrOpenAIFileAccountUnavailable,
		}
	}
	decision.StickySessionHit = true
	decision.SelectedAccountID = selection.Account.ID
	decision.SelectedAccountType = selection.Account.Type
	return selection, decision, routedKey, nil
}

// buildOpenAIFilesURL constructs the upstream URL for /v1/files[/id][/content].
func buildOpenAIFilesURL(baseURL string, fileID string, content bool) string {
	endpoint := "/v1/files"
	if fileID != "" {
		endpoint += "/" + fileID
		if content {
			endpoint += "/content"
		}
	}
	return buildOpenAIEndpointURL(baseURL, endpoint)
}

func (s *OpenAIGatewayService) resolveOpenAIFilesUpstreamTarget(ctx context.Context, account *Account, fileID string, content bool) (apiKey string, targetURL string, proxyURL string, err error) {
	if account == nil || !account.IsOpenAI() {
		return "", "", "", ErrOpenAIFileAccountUnavailable
	}
	apiKey = strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if apiKey == "" {
		return "", "", "", fmt.Errorf("account %d missing api_key", account.ID)
	}
	baseURL := account.GetOpenAIFormatBaseURL()
	if account.IsCloudflareOpenAI() && strings.TrimSpace(baseURL) == "" {
		return "", "", "", fmt.Errorf("invalid cloudflare account id")
	}
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	validatedURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid base_url: %w", err)
	}
	proxyURL, err = ResolveAccountProxyURL(nonNilContext(ctx), account, s.proxyRepository())
	if err != nil {
		return "", "", "", fmt.Errorf("resolve account proxy: %w", err)
	}
	return apiKey, buildOpenAIFilesURL(validatedURL, fileID, content), proxyURL, nil
}

// isOpenAIFilesUpstreamFaultStatus reports upstream statuses that represent
// upstream credential/provider faults (401/403/5xx) rather than client input
// errors and must never be leaked raw to downstream tenants.
func isOpenAIFilesUpstreamFaultStatus(statusCode int) bool {
	return statusCode == http.StatusUnauthorized ||
		statusCode == http.StatusForbidden ||
		statusCode >= http.StatusInternalServerError
}

// IsOpenAIFilesEndpointUnsupportedError detects explicit upstream /v1/files
// endpoint unavailability (404/405/501 or explicit unsupported-endpoint 400).
// It intentionally returns false for transient faults (429/502/503/504) and
// deterministic client bad-input 400s.
func IsOpenAIFilesEndpointUnsupportedError(statusCode int, body []byte) bool {
	return isOpenAIFilesEndpointUnsupportedError(statusCode, body)
}

// isOpenAIFilesEndpointUnsupportedError detects explicit upstream /v1/files
// endpoint unavailability (404/405/501 or explicit unsupported-endpoint 400).
// It intentionally returns false for deterministic client bad-input 400s
// (invalid purpose, bad MIME, file too large, missing parameters).
func isOpenAIFilesEndpointUnsupportedError(statusCode int, body []byte) bool {
	switch statusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	case http.StatusBadRequest:
		if openAIStructuredUpstreamErrorCodeMatches(body, "subscription_sharing_unsupported_capability") ||
			openAIStructuredUpstreamErrorCodeMatches(body, "codex_unsupported_capability") {
			return true
		}
		msg := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(body)))
		for _, phrase := range []string{
			"files api is not supported",
			"files api is not enabled",
			"files endpoint is not supported",
			"unsupported endpoint",
			"unknown endpoint",
			"unknown url",
			"invalid url (post /v1/files",
			"invalid url (post /files",
			"not supported on this channel",
			"does not support /v1/files",
			"does not support files api",
			"model name not specified",
			"model name cannot be empty",
			"route not found",
			"no route matched",
		} {
			if strings.Contains(msg, phrase) {
				return true
			}
		}
	}
	return false
}

// OpenAIFileUploadUpstreamResult contains the parsed response from upstream POST /v1/files.
type OpenAIFileUploadUpstreamResult struct {
	Record       *OpenAIFileRecord
	StatusCode   int
	ResponseBody []byte
	Headers      http.Header
}

// ForwardOpenAIFileUpload streams a validated spooled multipart upload to an
// upstream OpenAI API-key account's /v1/files endpoint.
func (s *OpenAIGatewayService) ForwardOpenAIFileUpload(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	spooled *SpooledOpenAIFileUpload,
) (*OpenAIFileUploadUpstreamResult, error) {
	if spooled == nil {
		return nil, newOpenAIFileValidationError("upload payload is required")
	}
	apiKey, targetURL, proxyURL, err := s.resolveOpenAIFilesUpstreamTarget(ctx, account, "", false)
	if err != nil {
		return nil, &UpstreamFailoverError{StatusCode: http.StatusBadGateway, ResponseBody: []byte(err.Error())}
	}
	bodyReader, err := spooled.ResetForAttempt()
	if err != nil {
		return nil, err
	}

	upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("build upstream files request: %w", err)
	}
	upstreamReq = upstreamReq.WithContext(WithHTTPUpstreamProfile(upstreamReq.Context(), HTTPUpstreamProfileOpenAI))
	upstreamReq.ContentLength = spooled.Size
	upstreamReq.GetBody = spooled.ResetForAttempt
	upstreamReq.Header.Set("Content-Type", spooled.ContentType)
	upstreamReq.Header.Set("Authorization", "Bearer "+apiKey)
	upstreamReq.Header.Set("Accept", "application/json")
	if customUA := account.GetOpenAIUserAgent(); customUA != "" {
		upstreamReq.Header.Set("User-Agent", customUA)
	}
	account.ApplyHeaderOverrides(upstreamReq.Context(), upstreamReq.Header)

	SetActualOpenAIUpstreamEndpoint(c, "/v1/files")
	resp, err := s.doOpenAIUpstream(upstreamReq, proxyURL, account)
	if err != nil {
		safeErr := sanitizeUpstreamErrorMessage(err.Error())
		setOpsUpstreamError(c, 0, safeErr, "")
		return nil, &UpstreamFailoverError{StatusCode: http.StatusBadGateway, ResponseBody: []byte(safeErr)}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		respBody, _ := s.readUpstreamErrorBodyWithError(resp)
		upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
		if isOpenAIFilesEndpointUnsupportedError(resp.StatusCode, respBody) {
			s.RecordOpenAIFilesUnsupportedCapability(ctx, account)
			return nil, &UpstreamFailoverError{
				StatusCode:   resp.StatusCode,
				ResponseBody: respBody,
			}
		}
		if s.shouldFailoverOpenAIUpstreamResponse(account, resp.StatusCode, upstreamMsg, respBody) || isOpenAIFilesUpstreamFaultStatus(resp.StatusCode) {
			shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody, "")
			retryableOnSameAccount := !shouldDisable && PoolModeSameAccountRetry(account, resp.StatusCode, resp.Header, respBody)
			return nil, &UpstreamFailoverError{
				StatusCode:             resp.StatusCode,
				ResponseBody:           respBody,
				RetryableOnSameAccount: retryableOnSameAccount,
			}
		}
		return &OpenAIFileUploadUpstreamResult{
			StatusCode:   resp.StatusCode,
			ResponseBody: respBody,
			Headers:      resp.Header.Clone(),
		}, nil
	}

	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return nil, fmt.Errorf("read upstream files response: %w", err)
	}
	if !gjson.ValidBytes(respBody) {
		return nil, &UpstreamFailoverError{StatusCode: http.StatusBadGateway, ResponseBody: []byte("upstream returned invalid JSON for /v1/files")}
	}
	parsed := gjson.ParseBytes(respBody)
	fileID := strings.TrimSpace(parsed.Get("id").String())
	if !ValidateOpenAIFileID(fileID) {
		return nil, &UpstreamFailoverError{StatusCode: http.StatusBadGateway, ResponseBody: []byte("upstream returned invalid file id")}
	}
	createdAt := parsed.Get("created_at").Int()
	if createdAt <= 0 {
		createdAt = time.Now().Unix()
	}
	expiresAt := parsed.Get("expires_at").Int()
	if expiresAt <= 0 && spooled.ExpiresAfterSeconds > 0 {
		expiresAt = createdAt + spooled.ExpiresAfterSeconds
	}
	fileBytes := parsed.Get("bytes").Int()
	if fileBytes <= 0 {
		fileBytes = spooled.FileBytes
	}
	filename := sanitizeOpenAIFileUploadFilename(parsed.Get("filename").String())
	if filename == "" {
		filename = spooled.Filename
	}
	purpose := strings.TrimSpace(parsed.Get("purpose").String())
	if purpose == "" {
		purpose = spooled.Purpose
	}
	status := strings.TrimSpace(parsed.Get("status").String())
	if status == "" {
		status = "processed"
	}

	s.ObserveOpenAIFilesCapabilitySuccess(ctx, account)
	return &OpenAIFileUploadUpstreamResult{
		Record: &OpenAIFileRecord{
			FileID:    fileID,
			AccountID: account.ID,
			Filename:  filename,
			Bytes:     fileBytes,
			Purpose:   purpose,
			Status:    status,
			CreatedAt: createdAt,
			ExpiresAt: expiresAt,
		},
		StatusCode:   resp.StatusCode,
		ResponseBody: respBody,
		Headers:      resp.Header.Clone(),
	}, nil
}

// BestEffortDeleteUpstreamOpenAIFile attempts a bounded detached upstream DELETE
// when post-upload metadata persistence fails, avoiding orphaned upstream files.
func (s *OpenAIGatewayService) BestEffortDeleteUpstreamOpenAIFile(ctx context.Context, account *Account, fileID string) {
	if s == nil || account == nil || !ValidateOpenAIFileID(fileID) {
		return
	}
	baseCtx := context.WithoutCancel(nonNilContext(ctx))
	go func() {
		delCtx, cancel := context.WithTimeout(baseCtx, openAIFileOrphanDeleteTimeout)
		defer cancel()
		apiKey, targetURL, proxyURL, err := s.resolveOpenAIFilesUpstreamTarget(delCtx, account, fileID, false)
		if err != nil {
			return
		}
		req, reqErr := http.NewRequestWithContext(delCtx, http.MethodDelete, targetURL, nil)
		if reqErr != nil {
			return
		}
		req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("Accept", "application/json")
		if customUA := account.GetOpenAIUserAgent(); customUA != "" {
			req.Header.Set("User-Agent", customUA)
		}
		account.ApplyHeaderOverrides(req.Context(), req.Header)
		resp, doErr := s.doOpenAIUpstream(req, proxyURL, account)
		if doErr != nil {
			slog.Warn("openai_files_orphan_cleanup_failed", "account_id", account.ID, "file_id", fileID, "error", doErr)
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
}

// ForwardOpenAIFileMetadata forwards GET or DELETE /v1/files/:id to the exact
// upstream account bound to fileID.
func (s *OpenAIGatewayService) ForwardOpenAIFileMetadata(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	method string,
	fileID string,
) (statusCode int, respBody []byte, headers http.Header, err error) {
	if !ValidateOpenAIFileID(fileID) {
		return 0, nil, nil, ErrOpenAIFileInvalidID
	}
	apiKey, targetURL, proxyURL, err := s.resolveOpenAIFilesUpstreamTarget(ctx, account, fileID, false)
	if err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, nil)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("build upstream file %s request: %w", method, err)
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	if customUA := account.GetOpenAIUserAgent(); customUA != "" {
		req.Header.Set("User-Agent", customUA)
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header)

	SetActualOpenAIUpstreamEndpoint(c, "/v1/files/:id")
	resp, err := s.doOpenAIUpstream(req, proxyURL, account)
	if err != nil {
		safeErr := sanitizeUpstreamErrorMessage(err.Error())
		setOpsUpstreamError(c, 0, safeErr, "")
		return 0, nil, nil, fmt.Errorf("upstream request failed: %s", safeErr)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		body, _ := s.readUpstreamErrorBodyWithError(resp)
		if isOpenAIFilesUpstreamFaultStatus(resp.StatusCode) {
			s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, "")
			setOpsUpstreamError(c, resp.StatusCode, sanitizeUpstreamErrorMessage(extractUpstreamErrorMessage(body)), "")
			return 0, nil, nil, fmt.Errorf("upstream file %s returned status %d", method, resp.StatusCode)
		}
		return resp.StatusCode, body, resp.Header.Clone(), nil
	}
	body, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, body, resp.Header.Clone(), nil
}

// ForwardOpenAIFileContent streams GET /v1/files/:id/content from the bound
// upstream account directly to the client with O(1) RAM, strict redirect block,
// and hardened attachment response headers.
func (s *OpenAIGatewayService) ForwardOpenAIFileContent(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	fileID string,
	filename string,
) error {
	if !ValidateOpenAIFileID(fileID) {
		return ErrOpenAIFileInvalidID
	}
	apiKey, targetURL, proxyURL, err := s.resolveOpenAIFilesUpstreamTarget(ctx, account, fileID, true)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return fmt.Errorf("build upstream file content request: %w", err)
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	if customUA := account.GetOpenAIUserAgent(); customUA != "" {
		req.Header.Set("User-Agent", customUA)
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header)

	SetActualOpenAIUpstreamEndpoint(c, "/v1/files/:id/content")
	resp, err := s.doOpenAIUpstream(req, proxyURL, account)
	if err != nil {
		safeErr := sanitizeUpstreamErrorMessage(err.Error())
		setOpsUpstreamError(c, 0, safeErr, "")
		return fmt.Errorf("upstream request failed: %s", safeErr)
	}
	defer func() { _ = resp.Body.Close() }()

	// Never follow or leak upstream redirects on file content downloads.
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return errors.New("upstream returned unexpected redirect on file content")
	}

	if resp.StatusCode >= 400 {
		errBody, _ := s.readUpstreamErrorBodyWithError(resp)
		if isOpenAIFilesUpstreamFaultStatus(resp.StatusCode) {
			s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, errBody, "")
			setOpsUpstreamError(c, resp.StatusCode, sanitizeUpstreamErrorMessage(extractUpstreamErrorMessage(errBody)), "")
			return fmt.Errorf("upstream file content returned status %d", resp.StatusCode)
		}
		defer GuardUpstreamFinancialError(c, resp.StatusCode, errBody)()
		WriteOpenAIFilesUpstreamJSON(c, resp.StatusCode, errBody, resp.Header, s.responseHeaderFilter)
		return nil
	}

	safeName := SanitizeOpenAIFileDownloadName(filename)
	hdr := c.Writer.Header()
	// Strip any sensitive headers and force safe binary attachment headers.
	hdr.Del("Set-Cookie")
	hdr.Del("Content-Security-Policy")
	hdr.Del("Location")
	hdr.Set("Content-Type", "application/octet-stream")
	hdr.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Cache-Control", "private, no-store")
	hdr.Set("Vary", "Authorization, Cookie")
	if cl := strings.TrimSpace(resp.Header.Get("Content-Length")); cl != "" {
		if parsedLen, parseErr := strconv.ParseInt(cl, 10, 64); parseErr == nil && parsedLen >= 0 {
			hdr.Set("Content-Length", strconv.FormatInt(parsedLen, 10))
		}
	}
	c.Status(resp.StatusCode)
	c.Writer.WriteHeaderNow()

	if _, copyErr := io.Copy(c.Writer, resp.Body); copyErr != nil {
		logger.L().Warn("openai_files.content_stream_copy_failed",
			zap.Int64("account_id", account.ID),
			zap.String("file_id", fileID),
			zap.Error(copyErr),
		)
	}
	return nil
}

// WriteFilesUpstreamJSON writes a filtered upstream JSON response using the
// service's configured response header filter and financial-error guard.
func (s *OpenAIGatewayService) WriteFilesUpstreamJSON(c *gin.Context, statusCode int, body []byte, upstreamHeaders http.Header) {
	if statusCode >= 400 {
		defer GuardUpstreamFinancialError(c, statusCode, body)()
	}
	var filter *responseheaders.CompiledHeaderFilter
	if s != nil {
		filter = s.responseHeaderFilter
	}
	WriteOpenAIFilesUpstreamJSON(c, statusCode, body, upstreamHeaders, filter)
}

// WriteOpenAIFilesUpstreamJSON writes a filtered upstream JSON response for /v1/files.
func WriteOpenAIFilesUpstreamJSON(c *gin.Context, statusCode int, body []byte, upstreamHeaders http.Header, filter *responseheaders.CompiledHeaderFilter) {
	if c == nil || c.Writer.Written() {
		return
	}
	if upstreamHeaders != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), upstreamHeaders, filter)
	}
	// Never forward unsafe headers from upstream on JSON file endpoints.
	c.Writer.Header().Del("Set-Cookie")
	c.Writer.Header().Del("Location")
	c.Writer.Header().Del("Content-Length")
	c.Writer.Header().Del("Content-Encoding")
	c.Writer.Header().Set("Cache-Control", "private, no-store")
	c.Writer.Header().Set("Vary", "Authorization, Cookie")
	contentType := "application/json"
	if upstreamHeaders != nil {
		if ct := strings.TrimSpace(upstreamHeaders.Get("Content-Type")); ct != "" && strings.Contains(strings.ToLower(ct), "json") {
			contentType = ct
		}
	}
	c.Data(statusCode, contentType, body)
}
