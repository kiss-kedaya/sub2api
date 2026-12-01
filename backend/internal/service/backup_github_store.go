package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

const (
	// BackupStorageProviderS3 stores backups in S3-compatible object storage (Cloudflare R2, AWS S3, MinIO, etc.).
	BackupStorageProviderS3 = "s3"
	// BackupStorageProviderGitHub stores age-encrypted backups as assets in a private GitHub repository's Releases.
	BackupStorageProviderGitHub = "github"

	settingKeyBackupGitHubConfig = "backup_github_config"
	defaultGitHubAPIBaseURL      = "https://api.github.com"
	defaultGitHubTagPrefix       = "sub2api-backup"

	// githubMaxAssetPartBytes stays safely below GitHub Releases' 2 GiB per-asset hard limit.
	githubMaxAssetPartBytes int64 = 1900 << 20
	// githubMaxAssetsPerRelease stays safely below GitHub Releases' 1,000 assets-per-release hard limit.
	githubMaxAssetsPerRelease = 950
	// githubMaxTagRollAttempts bounds monthly tag rollover suffix probing (-p2 .. -p20).
	githubMaxTagRollAttempts = 20

	githubAssetKeyPrefix = "asset:"
)

var (
	githubRepoSegmentRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	githubTagPrefixRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

	ErrBackupGitHubNotConfigured = infraerrors.BadRequest(
		"BACKUP_GITHUB_NOT_CONFIGURED",
		"GitHub Releases backup storage is not configured",
	)
	ErrBackupGitHubConfigCorrupt = infraerrors.InternalServer(
		"BACKUP_GITHUB_CONFIG_CORRUPT",
		"backup GitHub config data is corrupted",
	)
	ErrBackupGitHubTokenCorrupt = infraerrors.InternalServer(
		"BACKUP_GITHUB_TOKEN_CORRUPT",
		"stored GitHub backup token could not be decrypted; please enter a new token",
	)
	ErrBackupGitHubDestinationMismatch = infraerrors.BadRequest(
		"BACKUP_GITHUB_DESTINATION_MISMATCH",
		"backup record belongs to a different GitHub repository or API endpoint than currently configured",
	)
	ErrBackupGitHubRepoNotPrivate = infraerrors.BadRequest(
		"BACKUP_GITHUB_REPO_NOT_PRIVATE",
		"GitHub backup repository must be private; public repositories are forbidden for database backups",
	)
	ErrBackupGitHubNeedsRecipient = infraerrors.BadRequest(
		"BACKUP_GITHUB_NEEDS_AGE_RECIPIENT",
		"GitHub Releases backups must be age-encrypted; configure at least one age1... public key first",
	)
	ErrBackupStorageProviderInvalid = infraerrors.BadRequest(
		"BACKUP_STORAGE_PROVIDER_INVALID",
		"backup storage provider must be 's3' or 'github'",
	)
)

// BackupGitHubConfig stores configuration for private GitHub Releases backup hosting.
type BackupGitHubConfig struct {
	Repository      string `json:"repository"`                 // "owner/repo"
	Token           string `json:"token,omitempty"`            // Fine-grained PAT (Contents: R/W), AES-256-GCM encrypted in DB
	TokenConfigured bool   `json:"token_configured,omitempty"` // Read-only status flag returned on GET
	TagPrefix       string `json:"tag_prefix"`                 // Release tag prefix, rolls monthly as "<prefix>-YYYY-MM"
	APIBaseURL      string `json:"api_base_url,omitempty"`     // Optional GitHub Enterprise API base URL; defaults to https://api.github.com
}

// IsConfigured reports whether repository and token are present.
func (c *BackupGitHubConfig) IsConfigured() bool {
	return c != nil && strings.TrimSpace(c.Repository) != "" && strings.TrimSpace(c.Token) != ""
}

// BackupObjectStoreWithLocator is an optional BackupObjectStore extension whose
// UploadFileLocated returns a canonical remote locator key (e.g. GitHub asset ID)
// for O(1) download/presign/delete operations.
type BackupObjectStoreWithLocator interface {
	BackupObjectStore
	UploadFileLocated(ctx context.Context, key string, filePath string, contentType string) (sizeBytes int64, resolvedKey string, err error)
}

// BackupGitHubStoreFactory creates a GitHub Releases-backed BackupObjectStore.
type BackupGitHubStoreFactory func(ctx context.Context, cfg *BackupGitHubConfig) (BackupObjectStore, error)

// NormalizeBackupStorageProvider validates and normalizes a storage provider selector.
// Empty string defaults to BackupStorageProviderS3 for backward compatibility.
func NormalizeBackupStorageProvider(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", BackupStorageProviderS3:
		return BackupStorageProviderS3, nil
	case BackupStorageProviderGitHub:
		return BackupStorageProviderGitHub, nil
	default:
		return "", ErrBackupStorageProviderInvalid
	}
}

func parseGitHubRepository(raw string) (owner, repo string, err error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "https://github.com/")
	trimmed = strings.TrimPrefix(trimmed, "http://github.com/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	trimmed = strings.Trim(trimmed, "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 {
		return "", "", infraerrors.BadRequest("BACKUP_GITHUB_REPO_INVALID", "repository must be in 'owner/repo' format")
	}
	owner, repo = parts[0], parts[1]
	if owner == "" || repo == "" || owner == "." || owner == ".." || repo == "." || repo == ".." ||
		!githubRepoSegmentRe.MatchString(owner) || !githubRepoSegmentRe.MatchString(repo) {
		return "", "", infraerrors.BadRequest("BACKUP_GITHUB_REPO_INVALID", "repository owner/repo contains invalid characters")
	}
	return owner, repo, nil
}

func normalizeGitHubTagPrefix(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultGitHubTagPrefix, nil
	}
	if len(trimmed) > 64 ||
		!githubTagPrefixRe.MatchString(trimmed) ||
		strings.Contains(trimmed, "..") ||
		strings.HasSuffix(trimmed, ".") ||
		strings.HasSuffix(strings.ToLower(trimmed), ".lock") {
		return "", infraerrors.BadRequest("BACKUP_GITHUB_TAG_PREFIX_INVALID", "tag_prefix must start with a letter or digit and form a valid Git tag prefix (max 64 chars)")
	}
	return trimmed, nil
}

func validateGitHubAPIBaseURL(ctx context.Context, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultGitHubAPIBaseURL, nil
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return "", ErrAdminOutboundTargetRejected
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", ErrAdminOutboundTargetRejected
	}
	if !adminOutboundAllowPrivateForTest.Load() && !strings.EqualFold(parsed.Scheme, "https") {
		return "", ErrAdminOutboundTargetRejected
	}
	normalized, err := urlvalidator.ValidateOutboundURL(ctx, trimmed, urlvalidator.OutboundPolicy{
		AllowInsecureHTTP: adminOutboundAllowPrivateForTest.Load(),
		AllowPrivate:      adminOutboundAllowPrivateForTest.Load(),
	})
	if err != nil {
		return "", ErrAdminOutboundTargetRejected
	}
	return strings.TrimRight(normalized, "/"), nil
}

func githubConfigsMatch(a, b *BackupGitHubConfig) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(a.Repository), strings.TrimSpace(b.Repository)) &&
		strings.TrimRight(strings.TrimSpace(a.APIBaseURL), "/") == strings.TrimRight(strings.TrimSpace(b.APIBaseURL), "/") &&
		strings.TrimSpace(a.Token) == strings.TrimSpace(b.Token)
}

func githubURLOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = defaultGitHubAPIBaseURL
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)
}

func newGitHubBackupHTTPClient(timeout time.Duration) *http.Client {
	policy := urlvalidator.OutboundPolicy{
		AllowInsecureHTTP: adminOutboundAllowPrivateForTest.Load(),
		AllowPrivate:      adminOutboundAllowPrivateForTest.Load(),
	}
	client := urlvalidator.NewSafeHTTPClient(policy, urlvalidator.HTTPClientOptions{
		Timeout:             timeout,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 8,
	})
	baseCheckRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req == nil || req.URL == nil {
			return urlvalidator.ErrOutboundTargetNotAllowed
		}
		if len(via) > 0 && via[0] != nil && via[0].URL != nil {
			if strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return urlvalidator.ErrOutboundTargetNotAllowed
			}
			// Strip bearer token when redirecting to a different origin (e.g. GitHub asset CDN).
			if githubURLOrigin(req.URL.String()) != githubURLOrigin(via[0].URL.String()) {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
		}
		if baseCheckRedirect != nil {
			return baseCheckRedirect(req, via)
		}
		return nil
	}
	return client
}

// GitHubReleaseBackupStore implements BackupObjectStoreWithLocator using a private
// GitHub repository's Releases assets API.
type GitHubReleaseBackupStore struct {
	owner      string
	repo       string
	token      string
	apiBaseURL string
	client     *http.Client
}

func defaultGitHubBackupStoreFactory(ctx context.Context, cfg *BackupGitHubConfig) (BackupObjectStore, error) {
	if cfg == nil || !cfg.IsConfigured() {
		return nil, ErrBackupGitHubNotConfigured
	}
	owner, repo, err := parseGitHubRepository(cfg.Repository)
	if err != nil {
		return nil, err
	}
	apiBaseURL, err := validateGitHubAPIBaseURL(ctx, cfg.APIBaseURL)
	if err != nil {
		return nil, err
	}
	client := adminOutboundHTTPClientFromContext(ctx)
	if client == nil {
		client = ObjectStoreHTTPClientFromContext(ctx)
	}
	if client == nil {
		client = newGitHubBackupHTTPClient(0)
	}
	return &GitHubReleaseBackupStore{
		owner:      owner,
		repo:       repo,
		token:      strings.TrimSpace(cfg.Token),
		apiBaseURL: apiBaseURL,
		client:     client,
	}, nil
}

type githubRepoMeta struct {
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	Permissions   *struct {
		Admin    bool `json:"admin"`
		Maintain bool `json:"maintain"`
		Push     bool `json:"push"`
	} `json:"permissions,omitempty"`
}

type githubReleaseAsset struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
}

type githubRelease struct {
	ID        int64                `json:"id"`
	TagName   string               `json:"tag_name"`
	UploadURL string               `json:"upload_url"`
	Assets    []githubReleaseAsset `json:"assets"`
}

func (s *GitHubReleaseBackupStore) applyAuthHeaders(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "sub2api-backup")
}

func readGitHubErrorSummary(body io.Reader) string {
	raw, _ := io.ReadAll(io.LimitReader(body, 2048))
	var parsed struct {
		Message string `json:"message"`
		Errors  []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(raw, &parsed) == nil && strings.TrimSpace(parsed.Message) != "" {
		msg := strings.TrimSpace(parsed.Message)
		if len(parsed.Errors) > 0 {
			detail := strings.TrimSpace(parsed.Errors[0].Message)
			if detail == "" {
				detail = strings.TrimSpace(parsed.Errors[0].Code)
			}
			if detail != "" {
				return fmt.Sprintf("%s (%s)", msg, detail)
			}
		}
		return msg
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > 200 {
		text = text[:200]
	}
	return text
}

func (s *GitHubReleaseBackupStore) ensurePrivateRepo(ctx context.Context) (*githubRepoMeta, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s", s.apiBaseURL, url.PathEscape(s.owner), url.PathEscape(s.repo))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build GitHub repo request: %w", err)
	}
	s.applyAuthHeaders(req)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query GitHub repository: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("GitHub authentication/permission denied (HTTP %d): %s", resp.StatusCode, readGitHubErrorSummary(resp.Body))
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("GitHub repository %s/%s not found or token lacks access", s.owner, s.repo)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub repository check failed (HTTP %d): %s", resp.StatusCode, readGitHubErrorSummary(resp.Body))
	}

	var meta githubRepoMeta
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&meta); err != nil {
		return nil, fmt.Errorf("decode GitHub repository metadata: %w", err)
	}
	if !meta.Private {
		return nil, ErrBackupGitHubRepoNotPrivate
	}
	if meta.Permissions != nil && !meta.Permissions.Push && !meta.Permissions.Admin && !meta.Permissions.Maintain {
		return nil, fmt.Errorf("GitHub token lacks write (Contents: Read and write) permission on %s/%s", s.owner, s.repo)
	}
	return &meta, nil
}

// HeadBucket validates token access, private-repo enforcement, and Releases API reachability.
func (s *GitHubReleaseBackupStore) HeadBucket(ctx context.Context) error {
	if _, err := s.ensurePrivateRepo(ctx); err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=1", s.apiBaseURL, url.PathEscape(s.owner), url.PathEscape(s.repo))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("build GitHub releases check request: %w", err)
	}
	s.applyAuthHeaders(req)
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("check GitHub releases endpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub releases access check failed (HTTP %d): %s", resp.StatusCode, readGitHubErrorSummary(resp.Body))
	}
	return nil
}

func parseGitHubObjectKey(key string) (assetID int64, tag string, assetName string) {
	trimmed := strings.TrimSpace(key)
	if strings.HasPrefix(trimmed, githubAssetKeyPrefix) {
		rest := strings.TrimPrefix(trimmed, githubAssetKeyPrefix)
		parts := strings.SplitN(rest, "/", 3)
		if id, err := strconv.ParseInt(parts[0], 10, 64); err == nil && id > 0 {
			assetID = id
		}
		if len(parts) >= 2 {
			tag = parts[1]
		}
		if len(parts) == 3 {
			assetName = parts[2]
		}
		return assetID, tag, assetName
	}
	parts := strings.SplitN(strings.TrimPrefix(trimmed, "/"), "/", 2)
	if len(parts) == 2 {
		return 0, parts[0], parts[1]
	}
	return 0, defaultGitHubTagPrefix, path.Base(trimmed)
}

func formatGitHubLocatedKey(assetID int64, tag, assetName string) string {
	return fmt.Sprintf("%s%d/%s/%s", githubAssetKeyPrefix, assetID, tag, assetName)
}

func (s *GitHubReleaseBackupStore) getReleaseByTag(ctx context.Context, tag string) (*githubRelease, int, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/tags/%s", s.apiBaseURL, url.PathEscape(s.owner), url.PathEscape(s.repo), url.PathEscape(tag))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build get GitHub release request: %w", err)
	}
	s.applyAuthHeaders(req)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("get GitHub release %q: %w", tag, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, http.StatusNotFound, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("get GitHub release %q failed (HTTP %d): %s", tag, resp.StatusCode, readGitHubErrorSummary(resp.Body))
	}
	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("decode GitHub release %q: %w", tag, err)
	}
	return &rel, resp.StatusCode, nil
}

func (s *GitHubReleaseBackupStore) createRelease(ctx context.Context, tag string) (*githubRelease, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases", s.apiBaseURL, url.PathEscape(s.owner), url.PathEscape(s.repo))
	payload := map[string]any{
		"tag_name":    tag,
		"name":        "Sub2API Backups (" + tag + ")",
		"body":        "Automated age-encrypted database backup archive managed by Sub2API.",
		"draft":       false,
		"prerelease":  true,
		"make_latest": "false",
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("build create GitHub release request: %w", err)
	}
	s.applyAuthHeaders(req)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("create GitHub release %q: %w", tag, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnprocessableEntity {
		summary := readGitHubErrorSummary(resp.Body)
		if strings.Contains(strings.ToLower(summary), "empty") {
			return nil, fmt.Errorf("GitHub repository %s/%s is empty; initialize it with a README before creating backup releases", s.owner, s.repo)
		}
		// Concurrent creation race: retry lookup by tag once.
		if existing, status, getErr := s.getReleaseByTag(ctx, tag); getErr == nil && status == http.StatusOK && existing != nil {
			return existing, nil
		}
		return nil, fmt.Errorf("create GitHub release %q rejected (HTTP 422): %s", tag, summary)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("create GitHub release %q failed (HTTP %d): %s", tag, resp.StatusCode, readGitHubErrorSummary(resp.Body))
	}
	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode created GitHub release %q: %w", tag, err)
	}
	return &rel, nil
}

func (s *GitHubReleaseBackupStore) ensureReleaseWithCapacity(ctx context.Context, baseTag string) (*githubRelease, error) {
	for attempt := 1; attempt <= githubMaxTagRollAttempts; attempt++ {
		tag := baseTag
		if attempt > 1 {
			tag = fmt.Sprintf("%s-p%d", baseTag, attempt)
		}
		rel, status, err := s.getReleaseByTag(ctx, tag)
		if err != nil {
			return nil, err
		}
		if status == http.StatusNotFound || rel == nil {
			return s.createRelease(ctx, tag)
		}
		if len(rel.Assets) < githubMaxAssetsPerRelease {
			return rel, nil
		}
	}
	return nil, fmt.Errorf("GitHub backup release tag %q exceeded maximum rollover buckets (%d)", baseTag, githubMaxTagRollAttempts)
}

func (s *GitHubReleaseBackupStore) resolveUploadBaseURL(ctx context.Context, rel *githubRelease) (string, error) {
	raw := strings.TrimSpace(rel.UploadURL)
	if idx := strings.Index(raw, "{"); idx >= 0 {
		raw = raw[:idx]
	}
	if raw == "" {
		uploadRoot := s.apiBaseURL
		if githubURLOrigin(s.apiBaseURL) == "https://api.github.com" {
			uploadRoot = "https://uploads.github.com"
		}
		raw = fmt.Sprintf("%s/repos/%s/%s/releases/%d/assets", uploadRoot, url.PathEscape(s.owner), url.PathEscape(s.repo), rel.ID)
	}
	validated, err := validateGitHubAPIBaseURL(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("GitHub release upload_url rejected: %w", err)
	}
	uploadOrigin := githubURLOrigin(validated)
	apiOrigin := githubURLOrigin(s.apiBaseURL)
	allowedOrigin := uploadOrigin == apiOrigin || (apiOrigin == "https://api.github.com" && uploadOrigin == "https://uploads.github.com")
	if !allowedOrigin {
		return "", fmt.Errorf("GitHub release upload_url origin %q does not match configured API origin %q", uploadOrigin, apiOrigin)
	}
	return validated, nil
}

func (s *GitHubReleaseBackupStore) Upload(ctx context.Context, key string, body io.Reader, contentType string) (int64, error) {
	tmp, err := os.CreateTemp("", staleBackupFilePrefix+"gh-upload-*")
	if err != nil {
		return 0, fmt.Errorf("stage github upload: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = cleanupBackupFiles(tmpPath) }()
	if _, err := io.Copy(tmp, body); err != nil {
		_ = tmp.Close()
		return 0, fmt.Errorf("buffer github upload: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return 0, fmt.Errorf("close github upload stage: %w", err)
	}
	size, _, err := s.UploadFileLocated(ctx, key, tmpPath, contentType)
	return size, err
}

func (s *GitHubReleaseBackupStore) UploadFile(ctx context.Context, key string, filePath string, contentType string) (int64, error) {
	size, _, err := s.UploadFileLocated(ctx, key, filePath, contentType)
	return size, err
}

func (s *GitHubReleaseBackupStore) UploadFileLocated(ctx context.Context, key string, filePath string, contentType string) (int64, string, error) {
	if _, err := s.ensurePrivateRepo(ctx); err != nil {
		return 0, "", err
	}
	_, baseTag, assetName := parseGitHubObjectKey(key)
	assetName = path.Base(strings.TrimSpace(assetName))
	if assetName == "" || assetName == "." || assetName == "/" {
		return 0, "", errors.New("GitHub backup asset name is empty")
	}

	rel, err := s.ensureReleaseWithCapacity(ctx, baseTag)
	if err != nil {
		return 0, "", err
	}
	uploadBase, err := s.resolveUploadBaseURL(ctx, rel)
	if err != nil {
		return 0, "", err
	}

	file, err := os.Open(filePath)
	if err != nil {
		return 0, "", fmt.Errorf("open GitHub upload file: %w", err)
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return 0, "", fmt.Errorf("stat GitHub upload file: %w", err)
	}
	sizeBytes := info.Size()
	if sizeBytes > githubMaxAssetPartBytes {
		return 0, "", fmt.Errorf("GitHub release asset size %d exceeds limit %d", sizeBytes, githubMaxAssetPartBytes)
	}

	uploadURL := uploadBase + "?name=" + url.QueryEscape(assetName)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, file)
	if err != nil {
		return 0, "", fmt.Errorf("build GitHub asset upload request: %w", err)
	}
	req.ContentLength = sizeBytes
	s.applyAuthHeaders(req)
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("upload GitHub release asset: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, "", fmt.Errorf("GitHub release asset upload failed (HTTP %d): %s", resp.StatusCode, readGitHubErrorSummary(resp.Body))
	}

	var uploaded githubReleaseAsset
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&uploaded); err != nil {
		return 0, "", fmt.Errorf("decode GitHub uploaded asset response: %w", err)
	}
	if uploaded.ID <= 0 {
		return 0, "", errors.New("GitHub release asset upload succeeded without asset id")
	}
	finalName := strings.TrimSpace(uploaded.Name)
	if finalName == "" {
		finalName = assetName
	}
	return sizeBytes, formatGitHubLocatedKey(uploaded.ID, rel.TagName, finalName), nil
}

func (s *GitHubReleaseBackupStore) resolveAssetID(ctx context.Context, key string) (int64, error) {
	assetID, tag, assetName := parseGitHubObjectKey(key)
	if assetID > 0 {
		return assetID, nil
	}
	if tag == "" || assetName == "" {
		return 0, fmt.Errorf("cannot locate GitHub backup asset from key %q", key)
	}
	rel, status, err := s.getReleaseByTag(ctx, tag)
	if err != nil {
		return 0, err
	}
	if status == http.StatusNotFound || rel == nil {
		return 0, ErrBackupNotFound
	}
	for _, a := range rel.Assets {
		if a.Name == assetName {
			return a.ID, nil
		}
	}
	return 0, ErrBackupNotFound
}

func (s *GitHubReleaseBackupStore) Download(ctx context.Context, key string) (io.ReadCloser, error) {
	assetID, err := s.resolveAssetID(ctx, key)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/assets/%d", s.apiBaseURL, url.PathEscape(s.owner), url.PathEscape(s.repo), assetID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build GitHub asset download request: %w", err)
	}
	s.applyAuthHeaders(req)
	req.Header.Set("Accept", "application/octet-stream")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download GitHub release asset %d: %w", assetID, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer func() { _ = resp.Body.Close() }()
		return nil, fmt.Errorf("GitHub release asset download failed (HTTP %d): %s", resp.StatusCode, readGitHubErrorSummary(resp.Body))
	}
	return resp.Body, nil
}

func (s *GitHubReleaseBackupStore) Delete(ctx context.Context, key string) error {
	assetID, err := s.resolveAssetID(ctx, key)
	if err != nil {
		if errors.Is(err, ErrBackupNotFound) {
			// GitHub returns 404 for both missing releases/assets and inaccessible private repos;
			// confirm repository access before treating absence as an idempotent delete.
			if _, repoErr := s.ensurePrivateRepo(ctx); repoErr != nil {
				return fmt.Errorf("GitHub backup delete could not verify repository access: %w", repoErr)
			}
			return nil
		}
		return err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/assets/%d", s.apiBaseURL, url.PathEscape(s.owner), url.PathEscape(s.repo), assetID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return fmt.Errorf("build GitHub asset delete request: %w", err)
	}
	s.applyAuthHeaders(req)

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("delete GitHub release asset %d: %w", assetID, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		// Confirm the current PAT still has write access to the private repository before
		// treating a 404 as an already-deleted asset.
		if _, repoErr := s.ensurePrivateRepo(ctx); repoErr != nil {
			return fmt.Errorf("GitHub release asset %d delete returned 404 and repository check failed: %w", assetID, repoErr)
		}
		return nil
	}
	if resp.StatusCode == http.StatusNoContent || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	return fmt.Errorf("GitHub release asset delete failed (HTTP %d): %s", resp.StatusCode, readGitHubErrorSummary(resp.Body))
}

// PresignURL requests the GitHub Release Asset API without following the 302 redirect,
// returning GitHub's short-lived pre-signed CDN download URL without exposing the PAT.
func (s *GitHubReleaseBackupStore) PresignURL(ctx context.Context, key string, _ time.Duration) (string, error) {
	assetID, err := s.resolveAssetID(ctx, key)
	if err != nil {
		return "", err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/assets/%d", s.apiBaseURL, url.PathEscape(s.owner), url.PathEscape(s.repo), assetID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("build GitHub asset presign request: %w", err)
	}
	s.applyAuthHeaders(req)
	req.Header.Set("Accept", "application/octet-stream")

	noRedirectClient := *s.client
	noRedirectClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("request GitHub signed asset URL: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusSeeOther {
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		if loc == "" {
			return "", errors.New("GitHub asset redirect missing Location header")
		}
		validatedLoc, valErr := urlvalidator.ValidateOutboundURL(ctx, loc, urlvalidator.OutboundPolicy{
			AllowInsecureHTTP: adminOutboundAllowPrivateForTest.Load(),
			AllowPrivate:      adminOutboundAllowPrivateForTest.Load(),
		})
		if valErr != nil {
			return "", fmt.Errorf("GitHub asset redirect URL rejected: %w", valErr)
		}
		return validatedLoc, nil
	}
	if resp.StatusCode == http.StatusOK {
		return "", errors.New("GitHub asset endpoint returned HTTP 200 direct body instead of a 302 pre-signed redirect; download directly from GitHub Releases")
	}
	return "", fmt.Errorf("GitHub signed asset URL request failed (HTTP %d): %s", resp.StatusCode, readGitHubErrorSummary(resp.Body))
}
