package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/google/uuid"
)

// Managed upstream channels are sites we resell from. The service owns
// credentials, sessions, announcement sync and the write-through calls
// (API keys, recharge, redeem, subscriptions). Every write path requires an
// explicit confirmation from the caller and is recorded by the audit
// middleware; nothing here touches our own billing, routing or payment code.
const (
	upstreamChannelCipherPrefix    = "enc:upstream:v1:"
	upstreamChannelAnnouncementTTL = 30 * time.Minute
	upstreamChannelMaxPageSize     = 200
	upstreamChannelSyncLeaderKey   = "upstream:channel:sync:leader"
	upstreamChannelSyncLeaderTTL   = 10 * time.Minute
	upstreamChannelDeliveryTTL     = 90 * 24 * time.Hour

	UpstreamChannelStatusActive   = "active"
	UpstreamChannelStatusDisabled = "disabled"

	UpstreamChannelSiteKindSub2API = "sub2api"
	UpstreamChannelSiteKindNewAPI  = "newapi"

	newAPITokenSecretPrefix  = "newapi-token:"
	newAPICookieSecretPrefix = "newapi-cookie:"
)

// Channel store errors.
var (
	ErrUpstreamChannelNotFound               = infraerrors.NotFound("UPSTREAM_CHANNEL_NOT_FOUND", "upstream channel not found")
	ErrUpstreamChannelInvalid                = errors.New("upstream channel is invalid")
	ErrUpstreamChannelUnsupportedForSiteKind = infraerrors.New(
		http.StatusNotImplemented,
		"UNSUPPORTED_FOR_SITE_KIND",
		"operation is not supported for this upstream site kind",
	)
)

func errUnsupportedForSiteKind(siteKind, operation string) error {
	return infraerrors.Newf(
		http.StatusNotImplemented,
		"UNSUPPORTED_FOR_SITE_KIND",
		"%s is not supported for %s upstream channels",
		operation,
		siteKind,
	)
}

func errInvalidUpstreamChannel(message string) error {
	return infraerrors.New(http.StatusBadRequest, "INVALID_UPSTREAM_CHANNEL", message)
}

func normalizeUpstreamChannelSiteKind(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", UpstreamChannelSiteKindSub2API:
		return UpstreamChannelSiteKindSub2API, nil
	case UpstreamChannelSiteKindNewAPI:
		return UpstreamChannelSiteKindNewAPI, nil
	default:
		return "", errInvalidUpstreamChannel("site_kind must be sub2api or newapi")
	}
}

func sameUpstreamOrigin(a, b string) bool {
	ua, errA := url.Parse(strings.TrimSpace(a))
	ub, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || ua == nil || ub == nil {
		return false
	}
	schemeA := strings.ToLower(ua.Scheme)
	schemeB := strings.ToLower(ub.Scheme)
	if schemeA == "" || schemeA != schemeB {
		return false
	}
	hostA := strings.ToLower(ua.Hostname())
	hostB := strings.ToLower(ub.Hostname())
	if hostA == "" || hostA != hostB {
		return false
	}
	return effectiveUpstreamPort(schemeA, ua.Port()) == effectiveUpstreamPort(schemeB, ub.Port())
}

func effectiveUpstreamPort(scheme, port string) string {
	if port != "" {
		return port
	}
	switch scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func parseNewAPISessionSecret(plain string) (authKind, secret string) {
	trimmed := strings.TrimSpace(plain)
	if trimmed == "" {
		return "", ""
	}
	if strings.HasPrefix(trimmed, newAPICookieSecretPrefix) {
		return newAPIAuthKindCookie, strings.TrimSpace(strings.TrimPrefix(trimmed, newAPICookieSecretPrefix))
	}
	if strings.HasPrefix(trimmed, newAPITokenSecretPrefix) {
		return newAPIAuthKindToken, strings.TrimSpace(strings.TrimPrefix(trimmed, newAPITokenSecretPrefix))
	}
	return newAPIAuthKindToken, trimmed
}

// UpstreamChannel is one managed upstream site.
type UpstreamChannel struct {
	ID                int64      `json:"id"`
	Name              string     `json:"name"`
	SiteKind          string     `json:"site_kind"`
	SiteURL           string     `json:"site_url"`
	Username          string     `json:"username"`
	AuthUserID        *int64     `json:"auth_user_id,omitempty"`
	HasPassword       bool       `json:"has_password"`
	HasAccessToken    bool       `json:"has_access_token"`
	HasSession        bool       `json:"has_session"`
	SessionExpiresAt  *time.Time `json:"session_expires_at,omitempty"`
	SessionError      string     `json:"session_error,omitempty"`
	TurnstileEnabled  bool       `json:"turnstile_enabled"`
	CaptchaProvider   string     `json:"captcha_provider,omitempty"`
	CaptchaEndpoint   string     `json:"captcha_endpoint,omitempty"`
	HasCaptchaKey     bool       `json:"has_captcha_key"`
	ProxyURL          string     `json:"proxy_url,omitempty"`
	SyncAnnouncements bool       `json:"sync_announcements"`
	Status            string     `json:"status"`
	LastLoginAt       *time.Time `json:"last_login_at,omitempty"`
	LastLoginError    string     `json:"last_login_error,omitempty"`
	LastSyncAt        *time.Time `json:"last_sync_at,omitempty"`
	LastSyncError     string     `json:"last_sync_error,omitempty"`
	Tags              []string   `json:"tags"`
	Notes             string     `json:"notes,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`

	// Write-only fields. They are never serialized back to a client.
	Password      string `json:"-"`
	AccessToken   string `json:"-"`
	RefreshToken  string `json:"-"`
	CaptchaAPIKey string `json:"-"`
}

// UpstreamBalanceDetail reports the refreshed wallet balance and site metadata.
type UpstreamBalanceDetail struct {
	ChannelID    int64     `json:"channel_id"`
	SiteKind     string    `json:"site_kind"`
	Balance      float64   `json:"balance"`
	UsedBalance  *float64  `json:"used_balance,omitempty"`
	RequestCount *int64    `json:"request_count,omitempty"`
	Group        string    `json:"group,omitempty"`
	QuotaPerUnit *float64  `json:"quota_per_unit,omitempty"`
	Unit         string    `json:"unit,omitempty"`
	SystemName   string    `json:"system_name,omitempty"`
	FetchedAt    time.Time `json:"fetched_at"`
}

// UpstreamChannelInput is the create/update payload.
type UpstreamChannelInput struct {
	Name               string
	SiteKind           string
	SiteURL            string
	Username           string
	AuthUserID         *int64
	ClearAuthUserID    bool
	Password           string
	ClearPassword      bool
	AccessToken        string
	ClearAccessToken   bool
	TurnstileEnabled   *bool
	CaptchaProvider    string
	CaptchaAPIKey      string
	ClearCaptchaAPIKey bool
	CaptchaEndpoint    string
	ProxyURL           string
	ClearProxyURL      bool
	SyncAnnouncements  *bool
	Status             string
	Tags               []string
	Notes              string
	ClearNotes         bool
}

// UpstreamChannelFilter is the list query.
type UpstreamChannelFilter struct {
	Search   string
	Status   string
	SiteKind string
	Page     int
	PageSize int
}

// UpstreamAnnouncementRecord is one synced announcement.
type UpstreamAnnouncementRecord struct {
	ID              int64      `json:"id"`
	ChannelID       int64      `json:"channel_id"`
	ChannelName     string     `json:"channel_name"`
	SourceKey       string     `json:"source_key"`
	Title           string     `json:"title"`
	Content         string     `json:"content"`
	NotifyMode      string     `json:"notify_mode"`
	PublishedAt     *time.Time `json:"published_at,omitempty"`
	SourceUpdatedAt *time.Time `json:"source_updated_at,omitempty"`
	FirstSeenAt     time.Time  `json:"first_seen_at"`
	PushedAt        *time.Time `json:"pushed_at,omitempty"`
}

// UpstreamAnnouncementSyncResult reports one sync pass.
type UpstreamAnnouncementSyncResult struct {
	ChannelID int64 `json:"channel_id"`
	Fetched   int   `json:"fetched"`
	Added     int   `json:"added"`
	Updated   int   `json:"updated"`
	Seeded    int   `json:"seeded"`
	Pushed    int   `json:"pushed"`
	Unread    int64 `json:"unread"`
}

// UpstreamChannelSessionUpdate conditionally updates session/login columns only
// when the channel's site kind, origin, username, and stored credentials still
// match the snapshot captured when authentication started.
type UpstreamChannelSessionUpdate struct {
	ChannelID           int64
	ExpectedSiteKind    string
	ExpectedSiteURL     string
	ExpectedUsername    string
	ExpectedPassword    string
	ExpectedAccessToken string

	UpdateTokens     bool
	AccessToken      string
	RefreshToken     string
	UpdateAuthUserID bool
	AuthUserID       *int64
	SessionExpiresAt *time.Time
	LastLoginAt      *time.Time
	LastLoginError   string
	SessionError     string
}

// UpstreamChannelLoginFailure records a login failure only when the persisted
// credentials still match the snapshot and no newer login has succeeded.
type UpstreamChannelLoginFailure struct {
	ChannelID           int64
	ExpectedSiteKind    string
	ExpectedSiteURL     string
	ExpectedUsername    string
	ExpectedPassword    string
	ExpectedAccessToken string
	RecordedAt          time.Time
	LastLoginError      string
}

// UpstreamChannelRepository persists channels, announcements and the shared
// notification delivery log.
type UpstreamChannelRepository interface {
	ListUpstreamChannels(ctx context.Context, filter UpstreamChannelFilter) ([]UpstreamChannel, int64, error)
	GetUpstreamChannel(ctx context.Context, id int64) (*UpstreamChannel, error)
	CreateUpstreamChannel(ctx context.Context, channel *UpstreamChannel) error
	UpdateUpstreamChannel(ctx context.Context, channel *UpstreamChannel) error
	UpdateUpstreamChannelSession(ctx context.Context, update UpstreamChannelSessionUpdate) (bool, error)
	RecordUpstreamChannelLoginFailure(ctx context.Context, failure UpstreamChannelLoginFailure) error
	UpdateUpstreamChannelSyncState(ctx context.Context, id int64, expectedSiteKind, expectedSiteURL string, lastSyncAt *time.Time, lastSyncError string) error
	DeleteUpstreamChannel(ctx context.Context, id int64) error
	ListUpstreamChannelsForSync(ctx context.Context) ([]UpstreamChannel, error)

	UpsertUpstreamAnnouncements(ctx context.Context, channelID int64, items []UpstreamAnnouncement) (added, updated int, addedKeys []string, err error)
	CountUpstreamAnnouncements(ctx context.Context, channelID int64) (int64, error)
	ListUpstreamAnnouncements(ctx context.Context, channelID int64, page, pageSize int) ([]UpstreamAnnouncementRecord, int64, error)
	MarkUpstreamAnnouncementsPushed(ctx context.Context, channelID int64) error

	RecordNotificationDelivery(ctx context.Context, delivery NotificationDelivery) error
	PruneNotificationDeliveries(ctx context.Context, before time.Time) error
}

// UpstreamChannelService serves the operations-center channel page.
type UpstreamChannelService struct {
	repo       UpstreamChannelRepository
	client     *UpstreamChannelClient
	encryptor  SecretEncryptor
	hub        *NotificationHub
	lockCache  LeaderLockCache
	db         *sql.DB
	instanceID string
	// outboundURL vets an administrator-typed address against the operator's
	// outbound URL policy. Nil means no policy is wired (tests).
	outboundURL       func(subject, raw string) (string, error)
	allowPrivate      bool
	allowInsecureHTTP bool
}

// SetOutboundURLPolicy applies the operator's global outbound URL policy to the
// site and captcha addresses: when they are saved, and again before each request.
func (s *UpstreamChannelService) SetOutboundURLPolicy(cfg *config.Config) {
	if s == nil {
		return
	}
	s.outboundURL = func(subject, raw string) (string, error) {
		return ValidateOperatorOutboundURL(cfg, subject, raw)
	}
	s.client.SetURLCheck(func(raw string) (string, error) {
		return ValidateOperatorOutboundURL(cfg, "upstream site", raw)
	})
	// 只有管理员显式打开开关时才允许连私网；否则拨号前按解析后的 IP 校验。
	s.allowPrivate = outboundPolicyAllowsPrivateTargets(cfg)
	s.allowInsecureHTTP = cfg != nil && !cfg.Security.URLAllowlist.Enabled && cfg.Security.URLAllowlist.AllowInsecureHTTP
	s.client.SetPrivateTargetsAllowed(s.allowPrivate)
}

func (s *UpstreamChannelService) checkProxyURL(ctx context.Context, raw string) (string, error) {
	if strings.Trim(raw, " ") == "" {
		return "", nil
	}
	return validateUpstreamProxyURL(ctx, raw, s.allowPrivate)
}

// outboundPolicyAllowsPrivateTargets 反映管理员是否显式放行私网出站目标。
func outboundPolicyAllowsPrivateTargets(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	allowlist := cfg.Security.URLAllowlist
	if allowlist.Enabled {
		return allowlist.AllowPrivateHosts
	}
	return allowlist.UpstreamChannelAllowPrivateHosts
}

// checkOutboundURL returns raw unchanged when no policy is wired.
func (s *UpstreamChannelService) checkOutboundURL(subject, raw string) (string, error) {
	if s.outboundURL == nil {
		return raw, nil
	}
	return s.outboundURL(subject, raw)
}

func NewUpstreamChannelService(repo UpstreamChannelRepository, encryptor SecretEncryptor) *UpstreamChannelService {
	return NewUpstreamChannelServiceWithClient(repo, encryptor, NewUpstreamChannelClient())
}

func NewUpstreamChannelServiceWithClient(repo UpstreamChannelRepository, encryptor SecretEncryptor, client *UpstreamChannelClient) *UpstreamChannelService {
	if client == nil {
		client = NewUpstreamChannelClient()
	}
	return &UpstreamChannelService{
		repo:       repo,
		client:     client,
		encryptor:  encryptor,
		hub:        DefaultNotificationHub(),
		instanceID: uuid.NewString(),
	}
}

// SetNotificationHub overrides the hub (tests).
func (s *UpstreamChannelService) SetNotificationHub(hub *NotificationHub) {
	if s == nil || hub == nil {
		return
	}
	s.hub = hub
}

func (s *UpstreamChannelService) encrypt(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", nil
	}
	if s.encryptor == nil {
		return "", errors.New("secret encryption is unavailable")
	}
	cipher, err := s.encryptor.Encrypt(value)
	if err != nil || cipher == "" {
		return "", errors.New("secret encryption failed")
	}
	return upstreamChannelCipherPrefix + cipher, nil
}

func (s *UpstreamChannelService) decrypt(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", nil
	}
	if !strings.HasPrefix(trimmed, upstreamChannelCipherPrefix) {
		return trimmed, nil
	}
	if s.encryptor == nil {
		return "", errors.New("secret decryption is unavailable")
	}
	plain, err := s.encryptor.Decrypt(strings.TrimPrefix(trimmed, upstreamChannelCipherPrefix))
	if err != nil {
		return "", errors.New("secret decryption failed")
	}
	return plain, nil
}

func normalizeUpstreamChannelFilter(filter UpstreamChannelFilter) UpstreamChannelFilter {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > upstreamChannelMaxPageSize {
		filter.PageSize = upstreamChannelMaxPageSize
	}
	filter.Search = strings.TrimSpace(filter.Search)
	filter.Status = strings.TrimSpace(filter.Status)
	filter.SiteKind = strings.ToLower(strings.TrimSpace(filter.SiteKind))
	return filter
}

func (s *UpstreamChannelService) decorateChannel(channel *UpstreamChannel) {
	if channel == nil {
		return
	}
	if strings.TrimSpace(channel.SiteKind) == "" {
		channel.SiteKind = UpstreamChannelSiteKindSub2API
	}
	channel.HasPassword = strings.TrimSpace(channel.Password) != ""
	channel.HasSession = strings.TrimSpace(channel.AccessToken) != ""
	channel.HasCaptchaKey = strings.TrimSpace(channel.CaptchaAPIKey) != ""
	channel.HasAccessToken = false
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI && strings.TrimSpace(channel.AccessToken) != "" {
		if plain, err := s.decrypt(channel.AccessToken); err == nil {
			authKind, secret := parseNewAPISessionSecret(plain)
			channel.HasAccessToken = secret != "" && authKind == newAPIAuthKindToken
		} else {
			channel.HasAccessToken = channel.SessionExpiresAt == nil
		}
	}
}

// List returns channels without any secret material.
func (s *UpstreamChannelService) List(ctx context.Context, filter UpstreamChannelFilter) ([]UpstreamChannel, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, errors.New("upstream channel service unavailable")
	}
	items, total, err := s.repo.ListUpstreamChannels(ctx, normalizeUpstreamChannelFilter(filter))
	if err != nil {
		return nil, 0, err
	}
	for i := range items {
		s.decorateChannel(&items[i])
	}
	return items, total, nil
}

// Get returns one channel without secret material.
func (s *UpstreamChannelService) Get(ctx context.Context, id int64) (*UpstreamChannel, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("upstream channel service unavailable")
	}
	if id <= 0 {
		return nil, errors.New("channel id is invalid")
	}
	channel, err := s.repo.GetUpstreamChannel(ctx, id)
	if err != nil {
		return nil, err
	}
	s.decorateChannel(channel)
	return channel, nil
}

// Create registers one channel. Secrets are encrypted before storage.
func (s *UpstreamChannelService) Create(ctx context.Context, input UpstreamChannelInput) (*UpstreamChannel, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("upstream channel service unavailable")
	}
	channel, err := s.applyInputWithContext(ctx, nil, input, true)
	if err != nil {
		return nil, err
	}
	if err := s.repo.CreateUpstreamChannel(ctx, channel); err != nil {
		return nil, err
	}
	return s.Get(ctx, channel.ID)
}

// Update edits one channel. Changing site_url origin clears stored secrets so
// credentials from one origin are never replayed against another.
func (s *UpstreamChannelService) Update(ctx context.Context, id int64, input UpstreamChannelInput) (*UpstreamChannel, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("upstream channel service unavailable")
	}
	if id <= 0 {
		return nil, errors.New("channel id is invalid")
	}
	existing, err := s.repo.GetUpstreamChannel(ctx, id)
	if err != nil {
		return nil, err
	}
	channel, err := s.applyInputWithContext(ctx, existing, input, false)
	if err != nil {
		return nil, err
	}
	channel.ID = id
	if err := s.repo.UpdateUpstreamChannel(ctx, channel); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Delete removes one channel and its announcements.
func (s *UpstreamChannelService) Delete(ctx context.Context, id int64) error {
	if s == nil || s.repo == nil {
		return errors.New("upstream channel service unavailable")
	}
	if id <= 0 {
		return errors.New("channel id is invalid")
	}
	return s.repo.DeleteUpstreamChannel(ctx, id)
}

func (s *UpstreamChannelService) applyInput(existing *UpstreamChannel, input UpstreamChannelInput, creating bool) (*UpstreamChannel, error) {
	return s.applyInputWithContext(context.Background(), existing, input, creating)
}

func effectiveCaptchaSolverEndpoint(provider, endpoint string) string {
	if trimmed := strings.TrimRight(strings.TrimSpace(endpoint), "/"); trimmed != "" {
		return trimmed
	}
	return UpstreamCaptchaDefaultEndpoint(provider)
}

func (s *UpstreamChannelService) hasStoredNewAPIStaticToken(channel *UpstreamChannel) bool {
	if channel == nil || channel.SiteKind != UpstreamChannelSiteKindNewAPI || strings.TrimSpace(channel.AccessToken) == "" {
		return false
	}
	if plain, err := s.decrypt(channel.AccessToken); err == nil {
		authKind, secret := parseNewAPISessionSecret(plain)
		return secret != "" && authKind == newAPIAuthKindToken
	}
	return channel.SessionExpiresAt == nil
}

func (s *UpstreamChannelService) applyInputWithContext(ctx context.Context, existing *UpstreamChannel, input UpstreamChannelInput, creating bool) (*UpstreamChannel, error) {
	channel := &UpstreamChannel{}
	if existing != nil {
		copy := *existing
		channel = &copy
	}
	if strings.TrimSpace(channel.SiteKind) == "" {
		channel.SiteKind = UpstreamChannelSiteKindSub2API
	}

	siteKindChanged := false
	if creating || strings.TrimSpace(input.SiteKind) != "" {
		kind, err := normalizeUpstreamChannelSiteKind(input.SiteKind)
		if err != nil {
			return nil, err
		}
		if existing != nil && channel.SiteKind != kind {
			siteKindChanged = true
			channel.Password = ""
			channel.AuthUserID = nil
			channel.AccessToken = ""
			channel.RefreshToken = ""
			channel.SessionExpiresAt = nil
			channel.SessionError = ""
			channel.LastLoginAt = nil
			channel.LastLoginError = ""
		}
		channel.SiteKind = kind
	}

	if name := strings.TrimSpace(input.Name); name != "" || creating {
		channel.Name = name
	}

	originChanged := false
	site := strings.TrimRight(strings.TrimSpace(input.SiteURL), "/")
	if site != "" || creating {
		if !strings.HasPrefix(site, "http://") && !strings.HasPrefix(site, "https://") {
			if site != "" {
				return nil, errInvalidUpstreamChannel("site url must start with http:// or https://")
			}
		}
		if site != "" {
			checked, err := s.checkOutboundURL("upstream site", site)
			if err != nil {
				return nil, err
			}
			site = checked
			if existing != nil && strings.TrimSpace(existing.SiteURL) != "" && !sameUpstreamOrigin(existing.SiteURL, site) {
				originChanged = true
				// Never reuse encrypted credentials or upstream user IDs across different origins.
				channel.Password = ""
				channel.AccessToken = ""
				channel.RefreshToken = ""
				channel.AuthUserID = nil
				channel.SessionExpiresAt = nil
				channel.SessionError = ""
				channel.LastLoginAt = nil
				channel.LastLoginError = ""
			}
		}
		channel.SiteURL = site
	}

	usernameChanged := false
	if username := strings.TrimSpace(input.Username); username != "" || creating {
		if existing != nil && username != existing.Username {
			usernameChanged = true
		}
		channel.Username = username
	}
	if creating {
		channel.Status = UpstreamChannelStatusActive
		channel.SyncAnnouncements = true
	}
	if channel.Name == "" {
		return nil, errInvalidUpstreamChannel("channel name is required")
	}
	if channel.SiteURL == "" {
		return nil, errInvalidUpstreamChannel("site url is required")
	}

	if input.ClearPassword {
		channel.Password = ""
	}
	if input.ClearAccessToken {
		channel.AccessToken = ""
		channel.RefreshToken = ""
		channel.SessionExpiresAt = nil
		channel.SessionError = ""
	}
	if input.ClearAuthUserID {
		channel.AuthUserID = nil
	}

	var prevAuthUserID int64
	if existing != nil && existing.AuthUserID != nil {
		prevAuthUserID = *existing.AuthUserID
	}

	passwordChanged := false
	if password := input.Password; strings.TrimSpace(password) != "" {
		encrypted, err := s.encrypt(password)
		if err != nil || encrypted == "" {
			return nil, errors.New("password encryption failed")
		}
		channel.Password = encrypted
		passwordChanged = true
	}

	// Changing password-backed login credentials must discard any previously
	// cached session/cookie (and cookie-derived New API AuthUserID) so later
	// operations cannot act on the previous account.
	if existing != nil && !originChanged && !siteKindChanged && (passwordChanged || usernameChanged) && strings.TrimSpace(input.AccessToken) == "" {
		if channel.SiteKind != UpstreamChannelSiteKindNewAPI || !s.hasStoredNewAPIStaticToken(channel) {
			channel.AccessToken = ""
			channel.RefreshToken = ""
			channel.SessionExpiresAt = nil
			channel.SessionError = ""
			if channel.SiteKind == UpstreamChannelSiteKindNewAPI && input.AuthUserID == nil {
				channel.AuthUserID = nil
			}
		}
	}

	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		if input.AuthUserID != nil {
			if *input.AuthUserID <= 0 {
				return nil, errInvalidUpstreamChannel("auth_user_id must be positive")
			}
			uid := *input.AuthUserID
			channel.AuthUserID = &uid
		}
	} else {
		channel.AuthUserID = nil
	}

	newAccessTokenProvided := false
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI && strings.TrimSpace(input.AccessToken) != "" {
		encrypted, err := s.encrypt(newAPITokenSecretPrefix + strings.TrimSpace(input.AccessToken))
		if err != nil || encrypted == "" {
			return nil, errors.New("access token encryption failed")
		}
		channel.AccessToken = encrypted
		channel.RefreshToken = ""
		channel.SessionExpiresAt = nil
		channel.SessionError = ""
		channel.LastLoginError = ""
		newAccessTokenProvided = true
	}

	switch channel.SiteKind {
	case UpstreamChannelSiteKindNewAPI:
		hasStaticToken := newAccessTokenProvided || s.hasStoredNewAPIStaticToken(channel)
		hasPassword := strings.TrimSpace(channel.Password) != ""
		if hasStaticToken {
			if channel.AuthUserID == nil || *channel.AuthUserID <= 0 {
				return nil, errInvalidUpstreamChannel("auth_user_id (New-Api-User) is required when using a New API access token")
			}
			// Keep (site_url, username) unique when operators configure token-only channels.
			if channel.Username == "" || (prevAuthUserID > 0 && strings.TrimSpace(input.Username) == "" && channel.Username == fmt.Sprintf("uid:%d", prevAuthUserID)) {
				channel.Username = fmt.Sprintf("uid:%d", *channel.AuthUserID)
			}
		} else {
			requireCreds := creating || originChanged || siteKindChanged || input.ClearPassword || input.ClearAccessToken
			if requireCreds && !hasPassword {
				if originChanged {
					return nil, errInvalidUpstreamChannel("changing site url origin requires supplying a new access token or password")
				}
				return nil, errInvalidUpstreamChannel("New API channel requires either access_token + auth_user_id or username + password")
			}
			if channel.Username == "" {
				return nil, errInvalidUpstreamChannel("login username is required when using password authentication")
			}
		}
	default:
		if channel.Username == "" {
			return nil, errInvalidUpstreamChannel("login username is required")
		}
		if strings.TrimSpace(channel.Password) == "" {
			if originChanged {
				return nil, errInvalidUpstreamChannel("changing site url origin requires supplying a new password")
			}
			if creating || input.ClearPassword || siteKindChanged {
				return nil, errInvalidUpstreamChannel("login password is required")
			}
		}
	}

	if input.TurnstileEnabled != nil {
		channel.TurnstileEnabled = *input.TurnstileEnabled
	}
	if provider := strings.TrimSpace(input.CaptchaProvider); provider != "" {
		channel.CaptchaProvider = strings.ToLower(provider)
	}
	if endpoint := strings.TrimSpace(input.CaptchaEndpoint); endpoint != "" {
		checked, err := s.checkOutboundURL("captcha endpoint", endpoint)
		if err != nil {
			return nil, err
		}
		channel.CaptchaEndpoint = checked
	}
	if input.ClearCaptchaAPIKey {
		channel.CaptchaAPIKey = ""
	}
	if existing != nil && strings.TrimSpace(input.CaptchaAPIKey) == "" && strings.TrimSpace(channel.CaptchaAPIKey) != "" {
		oldOrigin := effectiveCaptchaSolverEndpoint(existing.CaptchaProvider, existing.CaptchaEndpoint)
		newOrigin := effectiveCaptchaSolverEndpoint(channel.CaptchaProvider, channel.CaptchaEndpoint)
		if newOrigin != "" && (oldOrigin == "" || !sameUpstreamOrigin(oldOrigin, newOrigin)) {
			channel.CaptchaAPIKey = ""
		}
	}
	if key := strings.TrimSpace(input.CaptchaAPIKey); key != "" {
		encrypted, err := s.encrypt(key)
		if err != nil || encrypted == "" {
			return nil, errors.New("captcha key encryption failed")
		}
		channel.CaptchaAPIKey = encrypted
	}
	if input.ClearProxyURL {
		channel.ProxyURL = ""
	}
	if proxy := strings.Trim(input.ProxyURL, " "); proxy != "" {
		checked, err := s.checkProxyURL(ctx, proxy)
		if err != nil {
			return nil, err
		}
		channel.ProxyURL = checked
	}
	if input.SyncAnnouncements != nil {
		channel.SyncAnnouncements = *input.SyncAnnouncements
	}
	if status := strings.TrimSpace(input.Status); status != "" {
		if status != UpstreamChannelStatusActive && status != UpstreamChannelStatusDisabled {
			return nil, errInvalidUpstreamChannel("status must be active or disabled")
		}
		channel.Status = status
	}
	if input.Tags != nil {
		channel.Tags = safeUpstreamStrings(input.Tags)
	}
	if input.ClearNotes {
		channel.Notes = ""
	}
	if input.Notes != "" || creating {
		channel.Notes = strings.TrimSpace(input.Notes)
	}
	s.decorateChannel(channel)
	return channel, nil
}

type upstreamChannelCredentials struct {
	password     string
	captchaKey   string
	accessToken  string
	refreshToken string
	expiresAt    time.Time
}

func (s *UpstreamChannelService) credentials(channel *UpstreamChannel) (upstreamChannelCredentials, error) {
	var creds upstreamChannelCredentials
	if channel == nil {
		return creds, errors.New("channel is required")
	}
	var err error
	if creds.password, err = s.decrypt(channel.Password); err != nil {
		return creds, err
	}
	if creds.captchaKey, err = s.decrypt(channel.CaptchaAPIKey); err != nil {
		return creds, err
	}
	if creds.accessToken, err = s.decrypt(channel.AccessToken); err != nil {
		return creds, err
	}
	if creds.refreshToken, err = s.decrypt(channel.RefreshToken); err != nil {
		return creds, err
	}
	if channel.SessionExpiresAt != nil {
		creds.expiresAt = *channel.SessionExpiresAt
	}
	return creds, nil
}

func (s *UpstreamChannelService) solveTurnstileIfNeeded(
	ctx context.Context,
	channel *UpstreamChannel,
	creds upstreamChannelCredentials,
	proxyURL, siteKey string,
) (string, error) {
	if strings.TrimSpace(creds.captchaKey) == "" {
		return "", errors.New("upstream requires a turnstile token but the channel has no captcha key")
	}
	// The captcha key goes to this address, so it is vetted again here, not
	// only when it was saved.
	captchaEndpoint := channel.CaptchaEndpoint
	if strings.TrimSpace(captchaEndpoint) != "" {
		checked, checkErr := s.checkOutboundURL("captcha endpoint", captchaEndpoint)
		if checkErr != nil {
			return "", checkErr
		}
		captchaEndpoint = checked
	}
	solver, solverErr := NewUpstreamCaptchaSolver(UpstreamCaptchaConfig{
		Provider:          channel.CaptchaProvider,
		APIKey:            creds.captchaKey,
		Endpoint:          captchaEndpoint,
		ProxyURL:          proxyURL,
		AllowPrivate:      s.allowPrivate,
		AllowInsecureHTTP: s.allowInsecureHTTP,
	})
	if solverErr != nil {
		return "", solverErr
	}
	loginURL := strings.TrimRight(channel.SiteURL, "/") + "/login"
	return solver.SolveTurnstile(ctx, siteKey, loginURL)
}

func (s *UpstreamChannelService) loginNewAPI(
	ctx context.Context,
	channel *UpstreamChannel,
	creds upstreamChannelCredentials,
	proxyURL string,
) (*UpstreamChannel, error) {
	authKind, secret := parseNewAPISessionSecret(creds.accessToken)
	// Path A: static System Access Token + New-Api-User verification via GET /api/user/self.
	if secret != "" && authKind == newAPIAuthKindToken {
		if channel.AuthUserID == nil || *channel.AuthUserID <= 0 {
			err := errInvalidUpstreamChannel("auth_user_id (New-Api-User) is required for New API access token")
			s.recordLoginFailure(ctx, channel, err)
			return nil, err
		}
		session := &UpstreamChannelSession{
			AccessToken: secret,
			UserID:      *channel.AuthUserID,
			AuthKind:    newAPIAuthKindToken,
		}
		if _, err := s.client.NewAPISelf(ctx, channel.SiteURL, proxyURL, session); err != nil {
			s.recordLoginFailure(ctx, channel, err)
			return nil, err
		}
		now := time.Now().UTC()
		applied, err := s.repo.UpdateUpstreamChannelSession(ctx, UpstreamChannelSessionUpdate{
			ChannelID:           channel.ID,
			ExpectedSiteKind:    channel.SiteKind,
			ExpectedSiteURL:     channel.SiteURL,
			ExpectedUsername:    channel.Username,
			ExpectedPassword:    channel.Password,
			ExpectedAccessToken: channel.AccessToken,
			UpdateTokens:        false,
			LastLoginAt:         &now,
			LastLoginError:      "",
			SessionError:        "",
		})
		if err != nil {
			return nil, err
		}
		if !applied {
			return nil, errors.New("channel settings changed during login; please retry")
		}
		return s.Get(ctx, channel.ID)
	}

	// Path B: username + password login via POST /api/user/login (Cookie session + New-Api-User).
	if strings.TrimSpace(creds.password) == "" {
		return nil, errors.New("channel has no stored access token or password")
	}
	if strings.TrimSpace(channel.Username) == "" {
		return nil, errors.New("channel has no login username")
	}
	turnstileToken := ""
	if channel.TurnstileEnabled {
		if status, statusErr := s.client.NewAPIStatus(ctx, channel.SiteURL, proxyURL); statusErr == nil && status != nil && status.TurnstileEnabled && status.TurnstileSiteKey != "" {
			var err error
			turnstileToken, err = s.solveTurnstileIfNeeded(ctx, channel, creds, proxyURL, status.TurnstileSiteKey)
			if err != nil {
				s.recordLoginFailure(ctx, channel, err)
				return nil, err
			}
		}
	}
	session, err := s.client.NewAPILogin(ctx, channel.SiteURL, channel.Username, creds.password, turnstileToken, proxyURL)
	if err != nil {
		s.recordLoginFailure(ctx, channel, err)
		return nil, err
	}
	if err := s.storeNewAPICookieSession(ctx, channel, session); err != nil {
		return nil, err
	}
	return s.Get(ctx, channel.ID)
}

func (s *UpstreamChannelService) storeNewAPICookieSession(ctx context.Context, channel *UpstreamChannel, session *UpstreamChannelSession) error {
	if session == nil || strings.TrimSpace(session.AccessToken) == "" {
		return errors.New("empty upstream session")
	}
	encrypted, err := s.encrypt(newAPICookieSecretPrefix + strings.TrimSpace(session.AccessToken))
	if err != nil {
		return err
	}
	expectedAccessToken := channel.AccessToken
	expires := session.ExpiresAt.UTC()
	now := time.Now().UTC()
	update := UpstreamChannelSessionUpdate{
		ChannelID:           channel.ID,
		ExpectedSiteKind:    channel.SiteKind,
		ExpectedSiteURL:     channel.SiteURL,
		ExpectedUsername:    channel.Username,
		ExpectedPassword:    channel.Password,
		ExpectedAccessToken: expectedAccessToken,
		UpdateTokens:        true,
		AccessToken:         encrypted,
		RefreshToken:        "",
		SessionExpiresAt:    &expires,
		LastLoginAt:         &now,
		LastLoginError:      "",
		SessionError:        "",
	}
	if session.UserID > 0 {
		uid := session.UserID
		update.UpdateAuthUserID = true
		update.AuthUserID = &uid
	}
	if channel.ID <= 0 {
		channel.AccessToken = encrypted
		channel.RefreshToken = ""
		channel.SessionExpiresAt = &expires
		if update.UpdateAuthUserID {
			channel.AuthUserID = update.AuthUserID
		}
		channel.LastLoginAt = &now
		channel.LastLoginError = ""
		channel.SessionError = ""
		return s.repo.CreateUpstreamChannel(ctx, channel)
	}
	applied, err := s.repo.UpdateUpstreamChannelSession(ctx, update)
	if err != nil {
		return err
	}
	if !applied {
		return errors.New("channel settings changed during login; please retry")
	}
	channel.AccessToken = encrypted
	channel.RefreshToken = ""
	channel.SessionExpiresAt = &expires
	if update.UpdateAuthUserID {
		channel.AuthUserID = update.AuthUserID
	}
	channel.LastLoginAt = &now
	channel.LastLoginError = ""
	channel.SessionError = ""
	return nil
}

// Login authenticates one channel (or verifies a New API System Access Token)
// and stores the encrypted session.
func (s *UpstreamChannelService) Login(ctx context.Context, id int64) (*UpstreamChannel, error) {
	channel, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if channel.Status != UpstreamChannelStatusActive {
		return nil, errInvalidUpstreamChannel("channel is disabled")
	}
	creds, err := s.credentials(channel)
	if err != nil {
		return nil, err
	}
	proxyURL, err := s.checkProxyURL(ctx, channel.ProxyURL)
	if err != nil {
		return nil, err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		return s.loginNewAPI(ctx, channel, creds, proxyURL)
	}
	if strings.TrimSpace(creds.password) == "" {
		return nil, errInvalidUpstreamChannel("channel has no stored password")
	}
	turnstileToken := ""
	needsTurnstile, siteKey, settingsErr := s.client.PublicSettings(ctx, channel.SiteURL, proxyURL)
	if settingsErr == nil && needsTurnstile {
		turnstileToken, err = s.solveTurnstileIfNeeded(ctx, channel, creds, proxyURL, siteKey)
		if err != nil {
			s.recordLoginFailure(ctx, channel, err)
			return nil, err
		}
	}
	session, err := s.client.Login(ctx, channel.SiteURL, channel.Username, creds.password, turnstileToken, proxyURL)
	if err != nil {
		s.recordLoginFailure(ctx, channel, err)
		return nil, err
	}
	if err := s.storeSession(ctx, channel, session); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *UpstreamChannelService) recordLoginFailure(ctx context.Context, channel *UpstreamChannel, err error) {
	if channel == nil || channel.ID <= 0 || err == nil {
		return
	}
	if updateErr := s.repo.RecordUpstreamChannelLoginFailure(ctx, UpstreamChannelLoginFailure{
		ChannelID:           channel.ID,
		ExpectedSiteKind:    channel.SiteKind,
		ExpectedSiteURL:     channel.SiteURL,
		ExpectedUsername:    channel.Username,
		ExpectedPassword:    channel.Password,
		ExpectedAccessToken: channel.AccessToken,
		RecordedAt:          time.Now().UTC(),
		LastLoginError:      truncateUpstreamChannelText(err.Error()),
	}); updateErr != nil {
		slog.Warn("upstream_channel_login_record_failed", "channel", channel.ID, "error", updateErr)
	}
}

func (s *UpstreamChannelService) storeSession(ctx context.Context, channel *UpstreamChannel, session *UpstreamChannelSession) error {
	if session == nil {
		return errors.New("empty upstream session")
	}
	access, err := s.encrypt(session.AccessToken)
	if err != nil {
		return err
	}
	refresh, err := s.encrypt(session.RefreshToken)
	if err != nil {
		return err
	}
	expectedAccessToken := channel.AccessToken
	expires := session.ExpiresAt.UTC()
	now := time.Now().UTC()
	if channel.ID <= 0 {
		channel.AccessToken = access
		channel.RefreshToken = refresh
		channel.SessionExpiresAt = &expires
		channel.LastLoginAt = &now
		channel.LastLoginError = ""
		channel.SessionError = ""
		return s.repo.CreateUpstreamChannel(ctx, channel)
	}
	applied, err := s.repo.UpdateUpstreamChannelSession(ctx, UpstreamChannelSessionUpdate{
		ChannelID:           channel.ID,
		ExpectedSiteKind:    channel.SiteKind,
		ExpectedSiteURL:     channel.SiteURL,
		ExpectedUsername:    channel.Username,
		ExpectedPassword:    channel.Password,
		ExpectedAccessToken: expectedAccessToken,
		UpdateTokens:        true,
		AccessToken:         access,
		RefreshToken:        refresh,
		SessionExpiresAt:    &expires,
		LastLoginAt:         &now,
		LastLoginError:      "",
		SessionError:        "",
	})
	if err != nil {
		return err
	}
	if !applied {
		return errors.New("channel settings changed during login; please retry")
	}
	channel.AccessToken = access
	channel.RefreshToken = refresh
	channel.SessionExpiresAt = &expires
	channel.LastLoginAt = &now
	channel.LastLoginError = ""
	channel.SessionError = ""
	return nil
}

func newAPISessionFromCreds(channel *UpstreamChannel, creds upstreamChannelCredentials) (*UpstreamChannelSession, bool) {
	authKind, secret := parseNewAPISessionSecret(creds.accessToken)
	if secret == "" {
		return nil, false
	}
	var uid int64
	if channel != nil && channel.AuthUserID != nil {
		uid = *channel.AuthUserID
	}
	sess := &UpstreamChannelSession{
		AccessToken: secret,
		ExpiresAt:   creds.expiresAt,
		UserID:      uid,
		AuthKind:    authKind,
	}
	if authKind == newAPIAuthKindToken {
		sess.ExpiresAt = time.Time{}
	}
	return sess, true
}

// session returns a usable session, refreshing or logging in as needed.
func (s *UpstreamChannelService) session(ctx context.Context, channel *UpstreamChannel) (*UpstreamChannelSession, error) {
	if channel == nil {
		return nil, errors.New("channel is required")
	}
	proxyURL, err := s.checkProxyURL(ctx, channel.ProxyURL)
	if err != nil {
		return nil, err
	}
	creds, err := s.credentials(channel)
	if err != nil {
		return nil, err
	}

	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		if current, ok := newAPISessionFromCreds(channel, creds); ok {
			if current.AuthKind == newAPIAuthKindToken {
				if current.UserID <= 0 {
					return nil, errInvalidUpstreamChannel("auth_user_id (New-Api-User) is required for New API access token")
				}
				return current, nil
			}
			if !current.Expired(time.Now().UTC()) {
				return current, nil
			}
		}
		if _, err := s.Login(ctx, channel.ID); err != nil {
			return nil, err
		}
		reloaded, err := s.Get(ctx, channel.ID)
		if err != nil {
			return nil, err
		}
		creds, err = s.credentials(reloaded)
		if err != nil {
			return nil, err
		}
		*channel = *reloaded
		sess, ok := newAPISessionFromCreds(reloaded, creds)
		if !ok {
			return nil, errors.New("new-api session unavailable after login")
		}
		return sess, nil
	}

	current := &UpstreamChannelSession{
		AccessToken:  creds.accessToken,
		RefreshToken: creds.refreshToken,
		ExpiresAt:    creds.expiresAt,
	}
	if !current.Expired(time.Now().UTC()) {
		return current, nil
	}
	if strings.TrimSpace(current.RefreshToken) == "" {
		if _, err := s.Login(ctx, channel.ID); err != nil {
			return nil, err
		}
		reloaded, err := s.Get(ctx, channel.ID)
		if err != nil {
			return nil, err
		}
		creds, err = s.credentials(reloaded)
		if err != nil {
			return nil, err
		}
		*channel = *reloaded
		return &UpstreamChannelSession{AccessToken: creds.accessToken, RefreshToken: creds.refreshToken, ExpiresAt: creds.expiresAt}, nil
	}
	refreshed, err := s.client.RefreshSession(ctx, channel.SiteURL, proxyURL, current)
	if err == nil {
		if storeErr := s.storeSession(ctx, channel, refreshed); storeErr == nil {
			return refreshed, nil
		}
	}
	if _, loginErr := s.Login(ctx, channel.ID); loginErr != nil {
		return nil, loginErr
	}
	reloaded, err := s.Get(ctx, channel.ID)
	if err != nil {
		return nil, err
	}
	creds, err = s.credentials(reloaded)
	if err != nil {
		return nil, err
	}
	*channel = *reloaded
	return &UpstreamChannelSession{AccessToken: creds.accessToken, RefreshToken: creds.refreshToken, ExpiresAt: creds.expiresAt}, nil
}

func (s *UpstreamChannelService) retryNewAPIOnUnauthorized(
	ctx context.Context,
	channel *UpstreamChannel,
	session *UpstreamChannelSession,
	callErr error,
) (*UpstreamChannelSession, bool) {
	if callErr == nil || channel == nil || session == nil {
		return nil, false
	}
	if channel.SiteKind != UpstreamChannelSiteKindNewAPI ||
		session.AuthKind != newAPIAuthKindCookie ||
		strings.TrimSpace(channel.Password) == "" ||
		upstreamHTTPStatus(callErr) != http.StatusUnauthorized {
		return nil, false
	}
	if _, loginErr := s.Login(ctx, channel.ID); loginErr != nil {
		return nil, false
	}
	reloaded, err := s.Get(ctx, channel.ID)
	if err != nil {
		return nil, false
	}
	creds, err := s.credentials(reloaded)
	if err != nil {
		return nil, false
	}
	*channel = *reloaded
	fresh, ok := newAPISessionFromCreds(reloaded, creds)
	if !ok {
		return nil, false
	}
	return fresh, true
}

// Balance reads the upstream wallet balance.
func (s *UpstreamChannelService) Balance(ctx context.Context, id int64) (float64, error) {
	detail, err := s.BalanceDetail(ctx, id)
	if err != nil {
		return 0, err
	}
	return detail.Balance, nil
}

// BalanceDetail reads the upstream wallet balance and site-specific metadata.
func (s *UpstreamChannelService) BalanceDetail(ctx context.Context, id int64) (*UpstreamBalanceDetail, error) {
	channel, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	proxyURL, err := s.checkProxyURL(ctx, channel.ProxyURL)
	if err != nil {
		return nil, err
	}
	session, err := s.session(ctx, channel)
	if err != nil {
		return nil, err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		profile, err := s.client.NewAPISelf(ctx, channel.SiteURL, proxyURL, session)
		if fresh, retry := s.retryNewAPIOnUnauthorized(ctx, channel, session, err); retry {
			profile, err = s.client.NewAPISelf(ctx, channel.SiteURL, proxyURL, fresh)
		}
		if err != nil {
			return nil, err
		}
		used := profile.UsedUSD
		reqCount := profile.RequestCount
		qpu := profile.QuotaPerUnit
		return &UpstreamBalanceDetail{
			ChannelID:    id,
			SiteKind:     channel.SiteKind,
			Balance:      profile.BalanceUSD,
			UsedBalance:  &used,
			RequestCount: &reqCount,
			Group:        profile.Group,
			QuotaPerUnit: &qpu,
			Unit:         "USD",
			SystemName:   profile.SystemName,
			FetchedAt:    time.Now().UTC(),
		}, nil
	}
	balance, err := s.client.Balance(ctx, channel.SiteURL, proxyURL, session)
	if err != nil {
		return nil, err
	}
	return &UpstreamBalanceDetail{
		ChannelID: id,
		SiteKind:  channel.SiteKind,
		Balance:   balance,
		FetchedAt: time.Now().UTC(),
	}, nil
}

// ListAnnouncements pages the synced announcements.
func (s *UpstreamChannelService) ListAnnouncements(ctx context.Context, channelID int64, page, pageSize int) ([]UpstreamAnnouncementRecord, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, errors.New("upstream channel service unavailable")
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > upstreamChannelMaxPageSize {
		pageSize = upstreamChannelMaxPageSize
	}
	return s.repo.ListUpstreamAnnouncements(ctx, channelID, page, pageSize)
}

// SyncAnnouncements pulls announcements and pushes only the ones that are new
// after the first baseline sync.
func (s *UpstreamChannelService) SyncAnnouncements(ctx context.Context, id int64) (UpstreamAnnouncementSyncResult, error) {
	result := UpstreamAnnouncementSyncResult{ChannelID: id}
	channel, err := s.Get(ctx, id)
	if err != nil {
		return result, err
	}
	proxyURL, err := s.checkProxyURL(ctx, channel.ProxyURL)
	if err != nil {
		return result, err
	}
	var items []UpstreamAnnouncement
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		var session *UpstreamChannelSession
		session, err = s.session(ctx, channel)
		if err != nil {
			return result, err
		}
		items, err = s.client.NewAPIAnnouncements(ctx, channel.SiteURL, proxyURL, session)
		if fresh, retry := s.retryNewAPIOnUnauthorized(ctx, channel, session, err); retry {
			items, err = s.client.NewAPIAnnouncements(ctx, channel.SiteURL, proxyURL, fresh)
		}
	} else {
		var session *UpstreamChannelSession
		session, err = s.session(ctx, channel)
		if err != nil {
			return result, err
		}
		items, err = s.client.Announcements(ctx, channel.SiteURL, proxyURL, session)
	}
	if err != nil {
		if updateErr := s.repo.UpdateUpstreamChannelSyncState(
			ctx, id, channel.SiteKind, channel.SiteURL, nil, truncateUpstreamChannelText(err.Error()),
		); updateErr != nil {
			slog.Warn("upstream_channel_sync_record_failed", "channel", id, "error", updateErr)
		}
		return result, err
	}
	result.Fetched = len(items)
	baseline, err := s.repo.CountUpstreamAnnouncements(ctx, id)
	if err != nil {
		return result, err
	}
	added, updated, addedKeys, err := s.repo.UpsertUpstreamAnnouncements(ctx, id, items)
	if err != nil {
		return result, err
	}
	result.Added, result.Updated = added, updated
	if baseline == 0 && added > 0 {
		// First sync: record the baseline, do not push a backlog to the phone.
		result.Seeded = added
		if err := s.repo.MarkUpstreamAnnouncementsPushed(ctx, id); err != nil {
			slog.Warn("upstream_channel_announcement_seed_failed", "channel", id, "error", err)
		}
	} else if added > 0 {
		newItems := filterAnnouncementsBySourceKeys(items, addedKeys)
		result.Pushed = s.publishAnnouncements(ctx, channel, newItems, false)
		if result.Pushed > 0 {
			if err := s.repo.MarkUpstreamAnnouncementsPushed(ctx, id); err != nil {
				slog.Warn("upstream_channel_announcement_mark_pushed_failed", "channel", id, "error", err)
			}
		}
	}
	syncedAt := time.Now().UTC()
	if err := s.repo.UpdateUpstreamChannelSyncState(ctx, id, channel.SiteKind, channel.SiteURL, &syncedAt, ""); err != nil {
		slog.Warn("upstream_channel_sync_state_failed", "channel", id, "error", err)
	}
	return result, nil
}

func filterAnnouncementsBySourceKeys(items []UpstreamAnnouncement, keys []string) []UpstreamAnnouncement {
	if len(items) == 0 || len(keys) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		allowed[key] = struct{}{}
	}
	// Walk backwards so duplicate source_keys keep the last entry, matching
	// PostgreSQL's ON CONFLICT DO UPDATE final row semantics.
	rev := make([]UpstreamAnnouncement, 0, len(allowed))
	for i := len(items) - 1; i >= 0; i-- {
		if _, ok := allowed[items[i].SourceKey]; ok {
			delete(allowed, items[i].SourceKey)
			rev = append(rev, items[i])
		}
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func (s *UpstreamChannelService) publishAnnouncements(ctx context.Context, channel *UpstreamChannel, items []UpstreamAnnouncement, all bool) int {
	if s.hub == nil || len(items) == 0 {
		return 0
	}
	pushed := 0
	for _, item := range items {
		if !all && item.PublishedAt != nil && item.PublishedAt.Before(time.Now().UTC().Add(-7*24*time.Hour)) {
			continue
		}
		body := truncateUpstreamChannelText(item.Content)
		if len(body) > 600 {
			body = body[:600] + "..."
		}
		result := s.hub.Publish(ctx, NotificationMessage{
			EventKind: "upstream_announcement",
			DedupeKey: fmt.Sprintf("upstream:announcement:%d:%s", channel.ID, item.SourceKey),
			Title:     fmt.Sprintf("[%s] %s", channel.Name, item.Title),
			Body:      body,
			Level:     NotificationLevelInfo,
			Group:     "upstream",
			Target:    NotificationTargetAdmins,
		})
		if !result.Suppressed && len(result.Delivered) > 0 {
			pushed++
		}
	}
	return pushed
}

// Start runs the announcement sync loop. Leadership makes several gateway
// instances share one pass.
func (s *UpstreamChannelService) Start(ctx context.Context) {
	if s == nil || s.repo == nil {
		return
	}
	go func() {
		timer := time.NewTimer(2 * time.Minute)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.syncAll(ctx)
		}
		ticker := time.NewTicker(upstreamChannelAnnouncementTTL)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.syncAll(ctx)
			}
		}
	}()
}

func (s *UpstreamChannelService) syncAll(ctx context.Context) {
	release, ok := tryAcquireSingletonLeaderLock(ctx, s.lockCache, s.db, upstreamChannelSyncLeaderKey, s.instanceID, upstreamChannelSyncLeaderTTL)
	if !ok {
		return
	}
	defer release()
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	channels, err := s.repo.ListUpstreamChannelsForSync(runCtx)
	if err != nil {
		slog.Warn("upstream_channel_sync_list_failed", "error", err)
		return
	}
	for _, channel := range channels {
		if !channel.SyncAnnouncements || channel.Status != UpstreamChannelStatusActive {
			continue
		}
		if _, err := s.SyncAnnouncements(runCtx, channel.ID); err != nil {
			slog.Warn("upstream_channel_sync_failed", "channel", channel.ID, "error", err)
		}
	}
}

func (s *UpstreamChannelService) channelSession(ctx context.Context, id int64) (*UpstreamChannel, *UpstreamChannelSession, string, error) {
	channel, err := s.Get(ctx, id)
	if err != nil {
		return nil, nil, "", err
	}
	if channel.Status != UpstreamChannelStatusActive {
		return nil, nil, "", errors.New("channel is disabled")
	}
	proxyURL, err := s.checkProxyURL(ctx, channel.ProxyURL)
	if err != nil {
		return nil, nil, "", err
	}
	session, err := s.session(ctx, channel)
	if err != nil {
		return nil, nil, "", err
	}
	return channel, session, proxyURL, nil
}

func (s *UpstreamChannelService) requireSub2APISession(ctx context.Context, id int64, operation string) (*UpstreamChannel, *UpstreamChannelSession, string, error) {
	channel, err := s.Get(ctx, id)
	if err != nil {
		return nil, nil, "", err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		return nil, nil, "", errUnsupportedForSiteKind(channel.SiteKind, operation)
	}
	if channel.Status != UpstreamChannelStatusActive {
		return nil, nil, "", errors.New("channel is disabled")
	}
	proxyURL, err := s.checkProxyURL(ctx, channel.ProxyURL)
	if err != nil {
		return nil, nil, "", err
	}
	session, err := s.session(ctx, channel)
	if err != nil {
		return nil, nil, "", err
	}
	return channel, session, proxyURL, nil
}

// APIKeys pages the upstream keys.
func (s *UpstreamChannelService) APIKeys(ctx context.Context, id int64, query UpstreamAPIKeyQuery) (*UpstreamAPIKeyPage, error) {
	channel, session, proxyURL, err := s.channelSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		page, callErr := s.client.NewAPIListAPIKeys(ctx, channel.SiteURL, proxyURL, session, query)
		if fresh, retry := s.retryNewAPIOnUnauthorized(ctx, channel, session, callErr); retry {
			page, callErr = s.client.NewAPIListAPIKeys(ctx, channel.SiteURL, proxyURL, fresh, query)
		}
		return page, callErr
	}
	return s.client.ListAPIKeys(ctx, channel.SiteURL, proxyURL, session, query)
}

// APIKeyGroups lists bindable groups.
func (s *UpstreamChannelService) APIKeyGroups(ctx context.Context, id int64) ([]UpstreamAPIKeyGroup, error) {
	channel, session, proxyURL, err := s.channelSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		groups, callErr := s.client.NewAPIAPIKeyGroups(ctx, channel.SiteURL, proxyURL, session)
		if fresh, retry := s.retryNewAPIOnUnauthorized(ctx, channel, session, callErr); retry {
			groups, callErr = s.client.NewAPIAPIKeyGroups(ctx, channel.SiteURL, proxyURL, fresh)
		}
		return groups, callErr
	}
	return s.client.APIKeyGroups(ctx, channel.SiteURL, proxyURL, session)
}

// CreateAPIKey creates one key upstream.
func (s *UpstreamChannelService) CreateAPIKey(ctx context.Context, id int64, req UpstreamAPIKeyCreateRequest) (*UpstreamAPIKey, error) {
	channel, session, proxyURL, err := s.channelSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		created, callErr := s.client.NewAPICreateAPIKey(ctx, channel.SiteURL, proxyURL, session, req)
		if fresh, retry := s.retryNewAPIOnUnauthorized(ctx, channel, session, callErr); retry {
			created, callErr = s.client.NewAPICreateAPIKey(ctx, channel.SiteURL, proxyURL, fresh, req)
		}
		return created, callErr
	}
	return s.client.CreateAPIKey(ctx, channel.SiteURL, proxyURL, session, req)
}

// UpdateAPIKey edits one key upstream.
func (s *UpstreamChannelService) UpdateAPIKey(ctx context.Context, id, keyID int64, req UpstreamAPIKeyUpdateRequest) (*UpstreamAPIKey, error) {
	channel, session, proxyURL, err := s.channelSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		updated, callErr := s.client.NewAPIUpdateAPIKey(ctx, channel.SiteURL, proxyURL, session, keyID, req)
		if fresh, retry := s.retryNewAPIOnUnauthorized(ctx, channel, session, callErr); retry {
			updated, callErr = s.client.NewAPIUpdateAPIKey(ctx, channel.SiteURL, proxyURL, fresh, keyID, req)
		}
		return updated, callErr
	}
	return s.client.UpdateAPIKey(ctx, channel.SiteURL, proxyURL, session, keyID, req)
}

// DeleteAPIKey removes one key upstream.
func (s *UpstreamChannelService) DeleteAPIKey(ctx context.Context, id, keyID int64) error {
	channel, session, proxyURL, err := s.channelSession(ctx, id)
	if err != nil {
		return err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		callErr := s.client.NewAPIDeleteAPIKey(ctx, channel.SiteURL, proxyURL, session, keyID)
		if fresh, retry := s.retryNewAPIOnUnauthorized(ctx, channel, session, callErr); retry {
			callErr = s.client.NewAPIDeleteAPIKey(ctx, channel.SiteURL, proxyURL, fresh, keyID)
		}
		return callErr
	}
	return s.client.DeleteAPIKey(ctx, channel.SiteURL, proxyURL, session, keyID)
}

// RevealAPIKey reads the full key value. The caller must audit and must not
// cache it.
func (s *UpstreamChannelService) RevealAPIKey(ctx context.Context, id, keyID int64) (string, error) {
	channel, session, proxyURL, err := s.channelSession(ctx, id)
	if err != nil {
		return "", err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		val, callErr := s.client.NewAPIRevealAPIKey(ctx, channel.SiteURL, proxyURL, session, keyID)
		if fresh, retry := s.retryNewAPIOnUnauthorized(ctx, channel, session, callErr); retry {
			val, callErr = s.client.NewAPIRevealAPIKey(ctx, channel.SiteURL, proxyURL, fresh, keyID)
		}
		return val, callErr
	}
	return s.client.RevealAPIKey(ctx, channel.SiteURL, proxyURL, session, keyID)
}

// RechargeInfo reads the recharge form.
func (s *UpstreamChannelService) RechargeInfo(ctx context.Context, id int64) (*UpstreamRechargeInfo, error) {
	channel, session, proxyURL, err := s.requireSub2APISession(ctx, id, "online recharge")
	if err != nil {
		return nil, err
	}
	return s.client.RechargeInfo(ctx, channel.SiteURL, proxyURL, session)
}

// CreateRecharge creates a real upstream balance order. confirm must be true.
func (s *UpstreamChannelService) CreateRecharge(ctx context.Context, id int64, req UpstreamRechargeRequest, confirm bool) (*UpstreamPaymentLaunch, error) {
	channel, session, proxyURL, err := s.requireSub2APISession(ctx, id, "online recharge")
	if err != nil {
		return nil, err
	}
	if !confirm {
		return nil, errInvalidUpstreamChannel("creating a recharge order spends real money; pass confirm=true")
	}
	return s.client.CreateRecharge(ctx, channel.SiteURL, proxyURL, session, req)
}

// Redeem applies one redeem code upstream.
func (s *UpstreamChannelService) Redeem(ctx context.Context, id int64, code string, confirm bool) (*UpstreamRedeemResult, error) {
	if !confirm {
		return nil, errInvalidUpstreamChannel("redeeming a code changes the upstream account; pass confirm=true")
	}
	channel, session, proxyURL, err := s.channelSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if channel.SiteKind == UpstreamChannelSiteKindNewAPI {
		res, callErr := s.client.NewAPIRedeem(ctx, channel.SiteURL, proxyURL, session, code)
		if fresh, retry := s.retryNewAPIOnUnauthorized(ctx, channel, session, callErr); retry {
			res, callErr = s.client.NewAPIRedeem(ctx, channel.SiteURL, proxyURL, fresh, code)
		}
		return res, callErr
	}
	return s.client.Redeem(ctx, channel.SiteURL, proxyURL, session, code)
}

// SubscriptionInfo reads the plans on sale.
func (s *UpstreamChannelService) SubscriptionInfo(ctx context.Context, id int64) (*UpstreamSubscriptionInfo, error) {
	channel, session, proxyURL, err := s.requireSub2APISession(ctx, id, "subscriptions")
	if err != nil {
		return nil, err
	}
	return s.client.SubscriptionInfo(ctx, channel.SiteURL, proxyURL, session)
}

// SubscriptionUsage lists active subscriptions.
func (s *UpstreamChannelService) SubscriptionUsage(ctx context.Context, id int64) ([]UpstreamSubscriptionUsage, error) {
	channel, session, proxyURL, err := s.requireSub2APISession(ctx, id, "subscriptions")
	if err != nil {
		return nil, err
	}
	return s.client.SubscriptionUsage(ctx, channel.SiteURL, proxyURL, session)
}

// CreateSubscription buys a subscription upstream. confirm must be true.
func (s *UpstreamChannelService) CreateSubscription(ctx context.Context, id int64, req UpstreamSubscriptionRequest, confirm bool) (*UpstreamPaymentLaunch, error) {
	channel, session, proxyURL, err := s.requireSub2APISession(ctx, id, "subscriptions")
	if err != nil {
		return nil, err
	}
	if !confirm {
		return nil, errInvalidUpstreamChannel("buying a subscription spends real money; pass confirm=true")
	}
	return s.client.CreateSubscription(ctx, channel.SiteURL, proxyURL, session, req)
}

// SetLeaderLock injects cross-instance coordination for the sync loop.
func (s *UpstreamChannelService) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if s == nil {
		return
	}
	s.lockCache = lockCache
	s.db = db
}
