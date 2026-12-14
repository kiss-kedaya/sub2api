package email

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
)

const (
	SMTPPrimaryRelayID = "primary"

	SMTPDispatchStrategyFailover           = "failover"
	SMTPDispatchStrategyWeightedRoundRobin = "weighted_round_robin"

	defaultSMTPRelayPriority     = 10
	maxSMTPRelayPriority         = 1000
	defaultSMTPRelayWeight       = 1
	maxSMTPRelayWeight           = 100
	defaultSMTPRelayMaxPerMinute = 30
	defaultSMTPRelayMaxPerHour   = 300
	maxSMTPRelayPerMinuteCap     = 10000
	maxSMTPRelayPerHourCap       = 100000
	maxSMTPRelaysCount           = 20

	smtpConfigCacheTTL = 15 * time.Second
)

var (
	// ErrAllSMTPRelaysUnavailable is returned when all configured SMTP relays are
	// in cooldown or rate-limited and no relay could accept the email.
	ErrAllSMTPRelaysUnavailable = errors.New("all smtp relays unavailable or rate limited")

	smtpRelayCooldownLadder = []time.Duration{
		30 * time.Second,
		2 * time.Minute,
		10 * time.Minute,
		30 * time.Minute,
	}
)

type transactionalEmailContextKey struct{}

// WithTransactionalEmail marks a context as carrying a transactional email
// (such as auth verification codes, password resets, payment receipts, or ticket
// notifications) so the relay scheduler may bypass soft hourly/minute caps when
// all healthy relays are saturated.
func WithTransactionalEmail(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, transactionalEmailContextKey{}, true)
}

func isTransactionalEmailContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(transactionalEmailContextKey{}).(bool)
	return v
}

type cloudflareEligibleEmailContextKey struct{}

// WithCloudflareEligibleEmail marks a context as eligible to route through
// platform Cloudflare Email Sending relays. Platform Cloudflare relays are
// strictly dedicated to registration verification codes and password reset
// emails so daily/monthly Cloudflare quota is reserved for core auth flows.
func WithCloudflareEligibleEmail(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, cloudflareEligibleEmailContextKey{}, true)
}

func isCloudflareEligibleEmailContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(cloudflareEligibleEmailContextKey{}).(bool)
	return v
}

// IsCloudflareEligibleEmailEvent reports whether an email notification event
// may use platform Cloudflare Email Sending relays (registration verification
// code and password reset only).
func IsCloudflareEligibleEmailEvent(event string) bool {
	switch strings.ToLower(strings.TrimSpace(event)) {
	case NotificationEmailEventAuthVerifyCode, NotificationEmailEventAuthPasswordReset:
		return true
	default:
		return false
	}
}

type deprioritizedRelayIDsContextKey struct{}

// WithDeprioritizedRelayIDs marks relay IDs that were already used for an earlier
// delivery attempt of the same verification code or password reset request.
// On resends, the platform relay pool prefers untried healthy relays first and
// keeps previously-tried relays as ordered fallbacks (oldest-tried first) so a
// silent downstream bounce/spam-drop on one provider does not trap retries on
// the exact same relay.
func WithDeprioritizedRelayIDs(ctx context.Context, relayIDs []string) context.Context {
	if len(relayIDs) == 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cleaned := make([]string, 0, len(relayIDs))
	for _, id := range relayIDs {
		if norm := strings.ToLower(strings.TrimSpace(id)); norm != "" {
			cleaned = append(cleaned, norm)
		}
	}
	if len(cleaned) == 0 {
		return ctx
	}
	return context.WithValue(ctx, deprioritizedRelayIDsContextKey{}, cleaned)
}

func deprioritizedRelayIDsFromContext(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	ids, _ := ctx.Value(deprioritizedRelayIDsContextKey{}).([]string)
	return ids
}

type deliveredRelayRecorderContextKey struct{}

// WithDeliveredRelayRecorder attaches a sink that receives the platform relay ID
// which accepted the email, allowing verification-code/reset resend flows to
// rotate to a different relay on subsequent user retries.
func WithDeliveredRelayRecorder(ctx context.Context, dst *string) context.Context {
	if dst == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, deliveredRelayRecorderContextKey{}, dst)
}

func recordDeliveredRelay(ctx context.Context, relayID string) {
	if ctx == nil || strings.TrimSpace(relayID) == "" {
		return
	}
	if dst, ok := ctx.Value(deliveredRelayRecorderContextKey{}).(*string); ok && dst != nil {
		*dst = strings.TrimSpace(relayID)
	}
}

func emailRecipientDomain(addr string) string {
	trimmed := strings.TrimSpace(addr)
	if at := strings.LastIndexByte(trimmed, '@'); at >= 0 && at < len(trimmed)-1 {
		return strings.ToLower(strings.Trim(trimmed[at+1:], "> \t"))
	}
	return ""
}

// buildTriedRelayRank maps normalized relay ID -> recency index in triedIDs.
// Lower rank means tried earlier (preferred fallback); -1 means untried.
func buildTriedRelayRank(triedIDs []string) map[string]int {
	if len(triedIDs) == 0 {
		return nil
	}
	ranks := make(map[string]int, len(triedIDs))
	for idx, id := range triedIDs {
		if norm := strings.ToLower(strings.TrimSpace(id)); norm != "" {
			ranks[norm] = idx
		}
	}
	return ranks
}

func relayTriedRank(relay SMTPRelayConfig, ranks map[string]int) int {
	if len(ranks) == 0 {
		return -1
	}
	if rank, ok := ranks[strings.ToLower(strings.TrimSpace(relay.ID))]; ok {
		return rank
	}
	return -1
}

// relaySenderDomain returns the normalized lowercase domain portion of the
// relay's effective From address (falling back to primary SMTP From when empty).
func relaySenderDomain(relay SMTPRelayConfig, primary *SMTPConfig) string {
	return emailRecipientDomain(relay.effectiveFrom(primary))
}

// buildTriedSenderDomains collects normalized sender domains for all relays in
// relays that appear in triedRanks so resends can prefer an untried sender
// domain (escaping domain-level ISP rate limits like Gmail 421 4.7.28).
func buildTriedSenderDomains(relays []SMTPRelayConfig, primary *SMTPConfig, ranks map[string]int) map[string]struct{} {
	if len(ranks) == 0 {
		return nil
	}
	var domains map[string]struct{}
	for _, r := range relays {
		if relayTriedRank(r, ranks) < 0 {
			continue
		}
		if dom := relaySenderDomain(r, primary); dom != "" {
			if domains == nil {
				domains = make(map[string]struct{}, len(ranks))
			}
			domains[dom] = struct{}{}
		}
	}
	return domains
}

func isRelayOnFreshSenderDomain(relay SMTPRelayConfig, primary *SMTPConfig, triedDomains map[string]struct{}) bool {
	if len(triedDomains) == 0 {
		return false
	}
	dom := relaySenderDomain(relay, primary)
	if dom == "" {
		return false
	}
	_, alreadyTried := triedDomains[dom]
	return !alreadyTried
}

// reorderRelaysForResend moves untried relays ahead of previously-tried relays.
// Among untried relays, relays on a fresh sender domain (one not yet tried for
// this code/reset flow) come before relays sharing an already-tried sender
// domain, and for Cloudflare-eligible auth emails untried fresh-domain
// Cloudflare relays are preferred ahead of untried fresh-domain SMTP relays.
// Previously-tried relays stay ordered oldest-tried first as fallback.
func reorderRelaysForResend(relays []SMTPRelayConfig, primary *SMTPConfig, ranks map[string]int, cloudflareEligible bool) ([]SMTPRelayConfig, map[string]struct{}) {
	if len(relays) <= 1 || len(ranks) == 0 {
		return relays, nil
	}
	triedDomains := buildTriedSenderDomains(relays, primary, ranks)
	untriedFreshCF := make([]SMTPRelayConfig, 0, len(relays))
	untriedFreshOther := make([]SMTPRelayConfig, 0, len(relays))
	untriedSameDomain := make([]SMTPRelayConfig, 0, len(relays))
	tried := make([]SMTPRelayConfig, 0, len(relays))
	for _, r := range relays {
		if relayTriedRank(r, ranks) >= 0 {
			tried = append(tried, r)
			continue
		}
		if isRelayOnFreshSenderDomain(r, primary, triedDomains) {
			if cloudflareEligible && NormalizeEmailRelayProvider(r.Provider) == EmailRelayProviderCloudflare {
				untriedFreshCF = append(untriedFreshCF, r)
			} else {
				untriedFreshOther = append(untriedFreshOther, r)
			}
		} else {
			untriedSameDomain = append(untriedSameDomain, r)
		}
	}
	if len(tried) == 0 {
		return relays, nil
	}
	sort.SliceStable(tried, func(i, j int) bool {
		return relayTriedRank(tried[i], ranks) < relayTriedRank(tried[j], ranks)
	})
	out := make([]SMTPRelayConfig, 0, len(relays))
	out = append(out, untriedFreshCF...)
	out = append(out, untriedFreshOther...)
	out = append(out, untriedSameDomain...)
	out = append(out, tried...)
	return out, triedDomains
}

// SMTPRelayConfig describes one backup email relay stored in settings[smtp_relays].
type SMTPRelayConfig struct {
	ID                      string `json:"id"`
	Name                    string `json:"name"`
	Provider                string `json:"provider,omitempty"`
	AccountID               string `json:"account_id,omitempty"`
	Enabled                 bool   `json:"enabled"`
	Priority                int    `json:"priority"`
	Weight                  int    `json:"weight"`
	Host                    string `json:"host"`
	Port                    int    `json:"port"`
	Username                string `json:"username"`
	Password                string `json:"password,omitempty"`
	PasswordConfigured      bool   `json:"password_configured,omitempty"`
	EncryptedPasswordOpaque string `json:"-"`
	From                    string `json:"from"`
	FromName                string `json:"from_name"`
	UseTLS                  bool   `json:"use_tls"`
	MaxPerMinute            int    `json:"max_per_minute"`
	MaxPerHour              int    `json:"max_per_hour"`
}

// SMTPRelayStatus describes live runtime health and throughput stats for an email relay.
type SMTPRelayStatus struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Provider            string     `json:"provider"`
	AccountID           string     `json:"account_id,omitempty"`
	Host                string     `json:"host"`
	Port                int        `json:"port"`
	Priority            int        `json:"priority"`
	Weight              int        `json:"weight"`
	Enabled             bool       `json:"enabled"`
	Healthy             bool       `json:"healthy"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	CooldownUntil       *time.Time `json:"cooldown_until,omitempty"`
	LastErrorClass      string     `json:"last_error_class,omitempty"`
	SentLastMinute      int        `json:"sent_last_minute"`
	SentLastHour        int        `json:"sent_last_hour"`
	FailedLastHour      int        `json:"failed_last_hour"`
}

// NormalizeSMTPDispatchStrategy normalizes the SMTP dispatch strategy setting.
func NormalizeSMTPDispatchStrategy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SMTPDispatchStrategyWeightedRoundRobin:
		return SMTPDispatchStrategyWeightedRoundRobin
	default:
		return SMTPDispatchStrategyFailover
	}
}

// IsValidSMTPDispatchStrategy reports whether raw is a recognized dispatch strategy.
func IsValidSMTPDispatchStrategy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", SMTPDispatchStrategyFailover, SMTPDispatchStrategyWeightedRoundRobin:
		return true
	default:
		return false
	}
}

// SameSMTPOrigin compares two SMTP (host, port) origins case-insensitively with
// port 587 normalization. Used to enforce credential-origin binding so stored
// SMTP passwords are never reused when the target host or port changes.
func SameSMTPOrigin(hostA string, portA int, hostB string, portB int) bool {
	a := strings.ToLower(strings.TrimSpace(hostA))
	b := strings.ToLower(strings.TrimSpace(hostB))
	if a == "" || b == "" {
		return false
	}
	if portA <= 0 {
		portA = 587
	}
	if portB <= 0 {
		portB = 587
	}
	return a == b && portA == portB
}

// SameSMTPRelayOrigin compares two relay origins to enforce credential-origin binding
// across both SMTP (host, port) and Cloudflare Email Service (account_id).
func SameSMTPRelayOrigin(a, b SMTPRelayConfig) bool {
	provA := NormalizeEmailRelayProvider(a.Provider)
	provB := NormalizeEmailRelayProvider(b.Provider)
	if provA != provB {
		return false
	}
	if provA == EmailRelayProviderCloudflare {
		accA := strings.TrimSpace(a.AccountID)
		accB := strings.TrimSpace(b.AccountID)
		return accA != "" && accB != "" && strings.EqualFold(accA, accB)
	}
	return SameSMTPOrigin(a.Host, a.Port, b.Host, b.Port)
}

// GenerateSMTPRelayID generates a short random identifier for a newly added relay.
func GenerateSMTPRelayID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("relay-%d", time.Now().UnixNano())
	}
	return "relay-" + hex.EncodeToString(b)
}

func normalizeSMTPRelayItem(item SMTPRelayConfig, priorityExplicit bool) SMTPRelayConfig {
	item.ID = strings.TrimSpace(item.ID)
	item.Name = strings.TrimSpace(item.Name)
	item.Provider = NormalizeEmailRelayProvider(item.Provider)
	item.AccountID = strings.TrimSpace(item.AccountID)
	item.Host = strings.TrimSpace(item.Host)
	item.Username = strings.TrimSpace(item.Username)
	item.Password = strings.TrimSpace(item.Password)
	item.From = strings.TrimSpace(item.From)
	item.FromName = strings.TrimSpace(item.FromName)
	if !priorityExplicit {
		item.Priority = defaultSMTPRelayPriority
	} else if item.Priority < 0 {
		item.Priority = 0
	} else if item.Priority > maxSMTPRelayPriority {
		item.Priority = maxSMTPRelayPriority
	}
	if item.Weight <= 0 {
		item.Weight = defaultSMTPRelayWeight
	} else if item.Weight > maxSMTPRelayWeight {
		item.Weight = maxSMTPRelayWeight
	}
	if item.Provider == EmailRelayProviderCloudflare {
		item.Host = cloudflareEmailAPIHost
		item.Port = 443
		item.Username = ""
		item.UseTLS = true
	} else {
		item.AccountID = ""
		if item.Port <= 0 {
			item.Port = 587
		} else if item.Port > 65535 {
			item.Port = 65535
		}
	}
	if item.MaxPerMinute < 0 {
		item.MaxPerMinute = 0
	} else if item.MaxPerMinute > maxSMTPRelayPerMinuteCap {
		item.MaxPerMinute = maxSMTPRelayPerMinuteCap
	}
	if item.MaxPerHour < 0 {
		item.MaxPerHour = 0
	} else if item.MaxPerHour > maxSMTPRelayPerHourCap {
		item.MaxPerHour = maxSMTPRelayPerHourCap
	}
	item.PasswordConfigured = item.Password != ""
	return item
}

type rawSMTPRelayJSON struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Provider     string `json:"provider,omitempty"`
	AccountID    string `json:"account_id,omitempty"`
	Enabled      bool   `json:"enabled"`
	Priority     *int   `json:"priority"`
	Weight       int    `json:"weight"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Username     string `json:"username"`
	Password     string `json:"password,omitempty"`
	From         string `json:"from"`
	FromName     string `json:"from_name"`
	UseTLS       bool   `json:"use_tls"`
	MaxPerMinute int    `json:"max_per_minute"`
	MaxPerHour   int    `json:"max_per_hour"`
}

// ParseSMTPRelays parses and normalizes the smtp_relays JSON setting value,
// decrypting any at-rest encrypted relay passwords while keeping historical
// plaintext passwords readable. Invalid JSON yields an empty slice so a
// malformed value never breaks settings load. If an encrypted password cannot
// be decrypted, that relay is skipped (fail-closed, never leaking ciphertext).
func ParseSMTPRelays(raw string) []SMTPRelayConfig {
	relays, _, _ := parseSMTPRelays(raw, smtpRelayParseSkipBroken)
	return relays
}

// ParseSMTPRelaysStrict parses and normalizes the smtp_relays JSON setting
// value, decrypting any at-rest encrypted relay passwords. Historical plaintext
// passwords pass through unchanged. If an enc:v2: relay password cannot be
// decrypted (missing/wrong key or corrupt ciphertext), it fails closed.
func ParseSMTPRelaysStrict(raw string) ([]SMTPRelayConfig, error) {
	relays, _, err := parseSMTPRelays(raw, smtpRelayParseStrict)
	return relays, err
}

// ParseSMTPRelaysForAdmin parses smtp_relays for admin settings read/update flows.
// Undecryptable relays stay visible with Password="" and PasswordConfigured=true
// while preserving the raw opaque ciphertext in EncryptedPasswordOpaque (json:"-")
// so admins are never locked out of settings and untouched relays are not silently dropped.
func ParseSMTPRelaysForAdmin(raw string) []SMTPRelayConfig {
	relays, _, _ := parseSMTPRelays(raw, smtpRelayParsePreserveOpaque)
	return relays
}

type smtpRelayParseMode int

const (
	smtpRelayParseSkipBroken smtpRelayParseMode = iota
	smtpRelayParseStrict
	smtpRelayParsePreserveOpaque
)

func parseSMTPRelays(raw string, mode smtpRelayParseMode) ([]SMTPRelayConfig, map[string]error, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return []SMTPRelayConfig{}, nil, nil
	}
	var rawItems []rawSMTPRelayJSON
	if err := json.Unmarshal([]byte(trimmed), &rawItems); err != nil {
		slog.Warn("failed to parse smtp_relays setting", "error", err)
		return []SMTPRelayConfig{}, nil, nil
	}
	out := make([]SMTPRelayConfig, 0, len(rawItems))
	var relayErrs map[string]error
	seen := make(map[string]struct{}, len(rawItems))
	for _, r := range rawItems {
		if len(out) >= maxSMTPRelaysCount {
			break
		}
		id := strings.TrimSpace(r.ID)
		if id == "" || strings.EqualFold(id, SMTPPrimaryRelayID) {
			continue
		}
		idKey := strings.ToLower(id)
		if _, dup := seen[idKey]; dup {
			continue
		}
		seen[idKey] = struct{}{}

		password := strings.TrimSpace(r.Password)
		opaqueCipher := ""
		if password != "" {
			decrypted, err := atrest.DecryptString(password)
			if err != nil {
				decErr := fmt.Errorf("decrypt smtp relay %s password: %w", id, err)
				if mode == smtpRelayParseStrict {
					return nil, nil, decErr
				}
				if relayErrs == nil {
					relayErrs = make(map[string]error)
				}
				relayErrs[idKey] = decErr
				if mode == smtpRelayParsePreserveOpaque {
					slog.Error("failed to decrypt smtp relay password; preserving opaque ciphertext for admin repair", "relay_id", id, "error", err)
					opaqueCipher = password
					password = ""
				} else {
					slog.Error("failed to decrypt smtp relay password; skipping relay", "relay_id", id, "error", err)
					continue
				}
			} else {
				password = decrypted
			}
		}

		priorityExplicit := r.Priority != nil
		priority := defaultSMTPRelayPriority
		if priorityExplicit {
			priority = *r.Priority
		}
		item := normalizeSMTPRelayItem(SMTPRelayConfig{
			ID:           id,
			Name:         r.Name,
			Provider:     r.Provider,
			AccountID:    r.AccountID,
			Enabled:      r.Enabled,
			Priority:     priority,
			Weight:       r.Weight,
			Host:         r.Host,
			Port:         r.Port,
			Username:     r.Username,
			Password:     password,
			From:         r.From,
			FromName:     r.FromName,
			UseTLS:       r.UseTLS,
			MaxPerMinute: r.MaxPerMinute,
			MaxPerHour:   r.MaxPerHour,
		}, priorityExplicit)
		if opaqueCipher != "" {
			item.EncryptedPasswordOpaque = opaqueCipher
			item.PasswordConfigured = true
		}
		out = append(out, item)
	}
	return out, relayErrs, nil
}

// MarshalSMTPRelaysForStorage serializes relays for persistence in settings[smtp_relays].
// When at-rest sealing is enabled (SUB2API_ATREST_ENABLED=true with a valid key),
// relay passwords are encrypted as enc:v2: ciphertexts while keeping non-secret
// relay fields readable JSON. When sealing is disabled, passwords stay plaintext
// (rejecting ambiguous enc:v2:-prefixed plaintext that would brick reads).
// Untouched opaque ciphertexts preserved via EncryptedPasswordOpaque are written back verbatim.
func MarshalSMTPRelaysForStorage(relays []SMTPRelayConfig) (string, error) {
	if len(relays) == 0 {
		return "[]", nil
	}
	stored := make([]SMTPRelayConfig, 0, len(relays))
	for _, r := range relays {
		norm := normalizeSMTPRelayItem(r, true)
		norm.PasswordConfigured = false
		norm.EncryptedPasswordOpaque = ""
		if norm.Password != "" {
			if atrest.Enabled() {
				encrypted, err := atrest.EncryptString(norm.Password)
				if err != nil {
					return "", fmt.Errorf("encrypt smtp relay %s password: %w", norm.ID, err)
				}
				norm.Password = encrypted
			} else if atrest.IsEncrypted(norm.Password) {
				return "", fmt.Errorf("smtp relay %s password cannot start with %q while at-rest encryption is disabled", norm.ID, atrest.Prefix)
			}
		} else if opaque := strings.TrimSpace(r.EncryptedPasswordOpaque); opaque != "" {
			norm.Password = opaque
		}
		stored = append(stored, norm)
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return "", fmt.Errorf("marshal smtp relays: %w", err)
	}
	return string(raw), nil
}

// CloneSMTPRelaysMasked returns a copy of relays with plaintext passwords removed
// and PasswordConfigured populated.
func CloneSMTPRelaysMasked(relays []SMTPRelayConfig) []SMTPRelayConfig {
	out := make([]SMTPRelayConfig, 0, len(relays))
	for _, r := range relays {
		masked := r
		masked.PasswordConfigured = strings.TrimSpace(r.Password) != "" || strings.TrimSpace(r.EncryptedPasswordOpaque) != "" || r.PasswordConfigured
		masked.Password = ""
		masked.EncryptedPasswordOpaque = ""
		out = append(out, masked)
	}
	return out
}

func (r SMTPRelayConfig) effectiveMaxPerMinute() int {
	if r.MaxPerMinute > 0 {
		return r.MaxPerMinute
	}
	return defaultSMTPRelayMaxPerMinute
}

func (r SMTPRelayConfig) effectiveMaxPerHour() int {
	if r.MaxPerHour > 0 {
		return r.MaxPerHour
	}
	return defaultSMTPRelayMaxPerHour
}

func (r SMTPRelayConfig) effectiveFrom(primary *SMTPConfig) string {
	if from := strings.TrimSpace(r.From); from != "" {
		return from
	}
	if primary != nil {
		return strings.TrimSpace(primary.From)
	}
	return ""
}

func (r SMTPRelayConfig) isConfigured(primary *SMTPConfig) bool {
	if NormalizeEmailRelayProvider(r.Provider) == EmailRelayProviderCloudflare {
		return IsValidCloudflareAccountID(r.AccountID) &&
			strings.TrimSpace(r.Password) != "" &&
			r.effectiveFrom(primary) != ""
	}
	return strings.TrimSpace(r.Host) != ""
}

func (r SMTPRelayConfig) configFingerprint(primary *SMTPConfig) string {
	passHash := sha256.Sum256([]byte(strings.TrimSpace(r.Password)))
	provider := NormalizeEmailRelayProvider(r.Provider)
	from := strings.ToLower(r.effectiveFrom(primary))
	if provider == EmailRelayProviderCloudflare {
		return fmt.Sprintf("cf|%t|%s|%s|%x",
			r.Enabled,
			strings.ToLower(strings.TrimSpace(r.AccountID)),
			from,
			passHash[:8],
		)
	}
	port := r.Port
	if port <= 0 {
		port = 587
	}
	return fmt.Sprintf("smtp|%t|%s:%d|%s|%s|%t|%x",
		r.Enabled,
		strings.ToLower(strings.TrimSpace(r.Host)),
		port,
		strings.TrimSpace(r.Username),
		from,
		r.UseTLS,
		passHash[:8],
	)
}

func (r SMTPRelayConfig) runtimeKey() string {
	if NormalizeEmailRelayProvider(r.Provider) == EmailRelayProviderCloudflare {
		return strings.ToLower(strings.TrimSpace(r.ID)) + "|cloudflare:" + strings.ToLower(strings.TrimSpace(r.AccountID))
	}
	port := r.Port
	if port <= 0 {
		port = 587
	}
	return strings.ToLower(strings.TrimSpace(r.ID)) + "|" + strings.ToLower(strings.TrimSpace(r.Host)) + ":" + strconv.Itoa(port)
}

func (r SMTPRelayConfig) toSMTPConfig(primary *SMTPConfig) *SMTPConfig {
	from := r.effectiveFrom(primary)
	fromName := strings.TrimSpace(r.FromName)
	if fromName == "" && primary != nil {
		fromName = primary.FromName
	}
	provider := NormalizeEmailRelayProvider(r.Provider)
	if provider == EmailRelayProviderCloudflare {
		return &SMTPConfig{
			Provider:  EmailRelayProviderCloudflare,
			AccountID: strings.TrimSpace(r.AccountID),
			Host:      cloudflareEmailAPIHost,
			Port:      443,
			Password:  strings.TrimSpace(r.Password),
			From:      from,
			FromName:  fromName,
			UseTLS:    true,
		}
	}
	port := r.Port
	if port <= 0 {
		port = 587
	}
	return &SMTPConfig{
		Provider: EmailRelayProviderSMTP,
		Host:     strings.TrimSpace(r.Host),
		Port:     port,
		Username: strings.TrimSpace(r.Username),
		Password: strings.TrimSpace(r.Password),
		From:     from,
		FromName: fromName,
		UseTLS:   r.UseTLS,
	}
}

type smtpPoolSnapshot struct {
	primary     *SMTPConfig
	relays      []SMTPRelayConfig
	relayErrors map[string]error
	strategy    string
	loadedAt    time.Time
}

type smtpRelayRuntimeState struct {
	configFingerprint   string
	consecutiveFailures int
	cooldownUntil       time.Time
	lastErrorClass      string
	inFlight            int
	sentTimestamps      []time.Time
	failedTimestamps    []time.Time
}

type wrrTierKey struct {
	priority   int
	cloudflare bool
}

type smtpRelayPool struct {
	mu         sync.Mutex
	states     map[string]*smtpRelayRuntimeState
	wrrWeights map[wrrTierKey]map[string]int
	now        func() time.Time
}

func newSMTPRelayPool() *smtpRelayPool {
	return &smtpRelayPool{
		states:     make(map[string]*smtpRelayRuntimeState),
		wrrWeights: make(map[wrrTierKey]map[string]int),
		now:        time.Now,
	}
}

func (p *smtpRelayPool) currentTime() time.Time {
	if p != nil {
		p.mu.Lock()
		fn := p.now
		p.mu.Unlock()
		if fn != nil {
			return fn()
		}
	}
	return time.Now()
}

func (p *smtpRelayPool) stateLocked(key string) *smtpRelayRuntimeState {
	if p.states == nil {
		p.states = make(map[string]*smtpRelayRuntimeState)
	}
	st, ok := p.states[key]
	if !ok {
		st = &smtpRelayRuntimeState{}
		p.states[key] = st
	}
	return st
}

func pruneTimestampsOlderThan(ts []time.Time, cutoff time.Time) []time.Time {
	if len(ts) == 0 {
		return ts
	}
	idx := 0
	for idx < len(ts) && ts[idx].Before(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	if idx >= len(ts) {
		return ts[:0]
	}
	remaining := copy(ts, ts[idx:])
	return ts[:remaining]
}

func countTimestampsSince(ts []time.Time, cutoff time.Time) int {
	count := 0
	for i := len(ts) - 1; i >= 0; i-- {
		if ts[i].Before(cutoff) {
			break
		}
		count++
	}
	return count
}

func (p *smtpRelayPool) orderTier(priority int, tierIsCF bool, tier []SMTPRelayConfig, strategy string) []SMTPRelayConfig {
	out := make([]SMTPRelayConfig, len(tier))
	copy(out, tier)
	if len(out) <= 1 || strategy != SMTPDispatchStrategyWeightedRoundRobin {
		return out
	}
	totalWeight := 0
	weights := make([]int, len(out))
	keys := make([]string, len(out))
	for i, r := range out {
		w := r.Weight
		if w <= 0 {
			w = 1
		}
		weights[i] = w
		keys[i] = r.runtimeKey()
		totalWeight += w
	}
	if totalWeight <= 0 {
		return out
	}

	// Nginx-style smooth weighted round-robin: advance each relay's current weight
	// by its configured weight, pick the highest current weight as primary, subtract
	// totalWeight from the winner, and order remaining failover candidates by
	// descending current weight so traffic interleaves smoothly instead of bursting.
	tierKey := wrrTierKey{priority: priority, cloudflare: tierIsCF}
	p.mu.Lock()
	if p.wrrWeights == nil {
		p.wrrWeights = make(map[wrrTierKey]map[string]int)
	}
	cwMap := p.wrrWeights[tierKey]
	if cwMap == nil {
		cwMap = make(map[string]int, len(out))
		p.wrrWeights[tierKey] = cwMap
	}
	bestIdx := 0
	bestCW := 0
	for i, key := range keys {
		cw := cwMap[key] + weights[i]
		cwMap[key] = cw
		if i == 0 || cw > bestCW {
			bestIdx = i
			bestCW = cw
		}
	}
	cwMap[keys[bestIdx]] -= totalWeight

	snapshotCW := make([]int, len(out))
	for i, key := range keys {
		snapshotCW[i] = cwMap[key]
	}
	if len(cwMap) > len(out) {
		active := make(map[string]struct{}, len(keys))
		for _, key := range keys {
			active[key] = struct{}{}
		}
		for key := range cwMap {
			if _, ok := active[key]; !ok {
				delete(cwMap, key)
			}
		}
	}
	p.mu.Unlock()

	orderIdx := make([]int, len(out))
	for i := range out {
		orderIdx[i] = i
	}
	sort.SliceStable(orderIdx, func(a, b int) bool {
		ia, ib := orderIdx[a], orderIdx[b]
		if ia == bestIdx {
			return true
		}
		if ib == bestIdx {
			return false
		}
		return snapshotCW[ia] > snapshotCW[ib]
	})
	ordered := make([]SMTPRelayConfig, len(out))
	for pos, idx := range orderIdx {
		ordered[pos] = out[idx]
	}
	return ordered
}

func syncRelayConfigLocked(st *smtpRelayRuntimeState, fp string) {
	if fp == "" {
		return
	}
	if st.configFingerprint != "" && st.configFingerprint != fp {
		st.consecutiveFailures = 0
		st.cooldownUntil = time.Time{}
		st.lastErrorClass = ""
	}
	st.configFingerprint = fp
}

// tryAcquireSlot atomically checks relay cooldown and per-minute/per-hour caps
// (including currently in-flight sends) and reserves one slot when admitted.
// When bypassSoftCap is true, soft minute/hour caps are ignored (still respects cooldown).
func (p *smtpRelayPool) tryAcquireSlot(relay SMTPRelayConfig, primary *SMTPConfig, now time.Time, bypassSoftCap bool) (acquired bool, inCooldown bool, rateLimited bool, hourlyLoad int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.stateLocked(relay.runtimeKey())
	syncRelayConfigLocked(st, relay.configFingerprint(primary))
	hourCutoff := now.Add(-time.Hour)
	st.sentTimestamps = pruneTimestampsOlderThan(st.sentTimestamps, hourCutoff)
	st.failedTimestamps = pruneTimestampsOlderThan(st.failedTimestamps, hourCutoff)

	if !st.cooldownUntil.IsZero() && now.Before(st.cooldownUntil) {
		return false, true, false, len(st.sentTimestamps) + st.inFlight
	}
	sentMin := countTimestampsSince(st.sentTimestamps, now.Add(-time.Minute)) + st.inFlight
	sentHour := len(st.sentTimestamps) + st.inFlight
	if !bypassSoftCap && (sentMin >= relay.effectiveMaxPerMinute() || sentHour >= relay.effectiveMaxPerHour()) {
		return false, false, true, sentHour
	}
	st.inFlight++
	return true, false, false, sentHour + 1
}

func (p *smtpRelayPool) releaseSlot(relay SMTPRelayConfig) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.stateLocked(relay.runtimeKey())
	if st.inFlight > 0 {
		st.inFlight--
	}
}

func (p *smtpRelayPool) recordSuccess(relay SMTPRelayConfig, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.stateLocked(relay.runtimeKey())
	if st.inFlight > 0 {
		st.inFlight--
	}
	hourCutoff := now.Add(-time.Hour)
	st.sentTimestamps = pruneTimestampsOlderThan(st.sentTimestamps, hourCutoff)
	st.failedTimestamps = pruneTimestampsOlderThan(st.failedTimestamps, hourCutoff)
	st.sentTimestamps = append(st.sentTimestamps, now)
	st.consecutiveFailures = 0
	st.cooldownUntil = time.Time{}
	st.lastErrorClass = ""
}

func (p *smtpRelayPool) recordFailure(relay SMTPRelayConfig, errClass string, initialCooldown time.Duration, now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.stateLocked(relay.runtimeKey())
	if st.inFlight > 0 {
		st.inFlight--
	}
	hourCutoff := now.Add(-time.Hour)
	st.sentTimestamps = pruneTimestampsOlderThan(st.sentTimestamps, hourCutoff)
	st.failedTimestamps = pruneTimestampsOlderThan(st.failedTimestamps, hourCutoff)
	st.failedTimestamps = append(st.failedTimestamps, now)
	st.consecutiveFailures++
	st.lastErrorClass = errClass

	cooldown := smtpCooldownForFailure(st.consecutiveFailures, initialCooldown)
	st.cooldownUntil = now.Add(cooldown)
	return cooldown
}

func (p *smtpRelayPool) statusFor(relay SMTPRelayConfig, primary *SMTPConfig, now time.Time) SMTPRelayStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.stateLocked(relay.runtimeKey())
	syncRelayConfigLocked(st, relay.configFingerprint(primary))
	hourCutoff := now.Add(-time.Hour)
	st.sentTimestamps = pruneTimestampsOlderThan(st.sentTimestamps, hourCutoff)
	st.failedTimestamps = pruneTimestampsOlderThan(st.failedTimestamps, hourCutoff)

	inCooldown := !st.cooldownUntil.IsZero() && now.Before(st.cooldownUntil)
	status := SMTPRelayStatus{
		ID:                  relay.ID,
		Name:                relay.Name,
		Provider:            NormalizeEmailRelayProvider(relay.Provider),
		AccountID:           relay.AccountID,
		Host:                relay.Host,
		Port:                relay.Port,
		Priority:            relay.Priority,
		Weight:              relay.Weight,
		Enabled:             relay.Enabled,
		Healthy:             relay.Enabled && relay.isConfigured(primary) && !inCooldown,
		ConsecutiveFailures: st.consecutiveFailures,
		LastErrorClass:      st.lastErrorClass,
		SentLastMinute:      countTimestampsSince(st.sentTimestamps, now.Add(-time.Minute)),
		SentLastHour:        len(st.sentTimestamps),
		FailedLastHour:      len(st.failedTimestamps),
	}
	if inCooldown {
		t := st.cooldownUntil
		status.CooldownUntil = &t
	}
	return status
}

func smtpCooldownForFailure(consecutiveFailures int, initialCooldown time.Duration) time.Duration {
	if consecutiveFailures <= 1 && initialCooldown > 0 {
		return initialCooldown
	}
	startIdx := 0
	for i, step := range smtpRelayCooldownLadder {
		if step >= initialCooldown {
			startIdx = i
			break
		}
		if i == len(smtpRelayCooldownLadder)-1 {
			startIdx = i
		}
	}
	idx := startIdx + consecutiveFailures - 1
	if idx < startIdx {
		idx = startIdx
	}
	if idx >= len(smtpRelayCooldownLadder) {
		idx = len(smtpRelayCooldownLadder) - 1
	}
	cooldown := smtpRelayCooldownLadder[idx]
	if initialCooldown > cooldown {
		return initialCooldown
	}
	return cooldown
}

// stripAngleBracketAddresses removes echoed SMTP addresses like "<rate@example.com>"
// before diagnostic keyword matching so an invalid recipient whose local-part or domain
// contains words like "rate", "quota", or "policy" cannot misclassify as a relay error.
func stripAngleBracketAddresses(s string) string {
	if !strings.ContainsRune(s, '<') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	inAngle := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '<' {
			inAngle = true
			continue
		}
		if ch == '>' && inAngle {
			inAngle = false
			continue
		}
		if !inAngle {
			_ = b.WriteByte(ch)
		}
	}
	return b.String()
}

// classifySMTPError categorizes an SMTP send error into an error class,
// whether it is a permanent recipient-only rejection (which must neither trip
// relay health nor trigger failover), and the initial cooldown duration.
func classifySMTPError(err error, recipients ...string) (class string, recipientOnly bool, initialCooldown time.Duration) {
	if err == nil {
		return "", false, 0
	}
	if errors.Is(err, ErrEmailRecipientUnroutable) {
		return "recipient_invalid", true, 0
	}
	if IsSMTPSecurityRejection(err) {
		return "policy_blocked", false, 10 * time.Minute
	}
	var cfErr *cloudflareEmailAPIError
	if errors.As(err, &cfErr) && cfErr != nil {
		return classifyCloudflareEmailAPIError(cfErr)
	}

	msg := strings.ToLower(err.Error())
	diagMsg := stripAngleBracketAddresses(msg)
	for _, rcpt := range recipients {
		bare := strings.ToLower(strings.TrimSpace(strings.Trim(rcpt, "<>")))
		if bare != "" {
			diagMsg = strings.ReplaceAll(diagMsg, bare, "")
		}
	}
	var tpErr *textproto.Error
	code := 0
	if errors.As(err, &tpErr) && tpErr != nil {
		code = tpErr.Code
	}

	// Auth failures: start cooldown at 10m.
	if code == 535 || code == 530 || code == 534 ||
		strings.Contains(msg, "smtp auth:") ||
		strings.Contains(diagMsg, "535 ") || strings.Contains(diagMsg, "535-") ||
		strings.Contains(diagMsg, "authentication failed") ||
		strings.Contains(diagMsg, "auth failed") {
		return "auth_failed", false, 10 * time.Minute
	}

	// Explicit relay/IP/blacklist/policy/rate signals are NEVER recipient-only,
	// even if the SMTP code is 550 (e.g. Gmail 550-5.2.1 rate limit or 550 5.7.1 spam).
	hasHardIPReject := code == 554 ||
		strings.Contains(diagMsg, "554 ") || strings.Contains(diagMsg, "554-") ||
		strings.Contains(diagMsg, "blacklist") || strings.Contains(diagMsg, "blocklist") ||
		strings.Contains(diagMsg, "barracuda") || strings.Contains(diagMsg, "spamhaus") ||
		strings.Contains(diagMsg, "rbl") || strings.Contains(diagMsg, "ip banned") ||
		strings.Contains(diagMsg, "ip blocked") || strings.Contains(diagMsg, "ip rejected")
	if hasHardIPReject {
		return "ip_rejected", false, 10 * time.Minute
	}

	hasRateOrPolicySignal := code == 421 || code == 450 || code == 451 || code == 452 ||
		strings.Contains(diagMsg, "421 ") || strings.Contains(diagMsg, "421-") ||
		strings.Contains(diagMsg, "450 ") || strings.Contains(diagMsg, "450-") ||
		strings.Contains(diagMsg, "451 ") || strings.Contains(diagMsg, "451-") ||
		strings.Contains(diagMsg, "452 ") || strings.Contains(diagMsg, "452-") ||
		strings.Contains(diagMsg, "5.2.1") || strings.Contains(diagMsg, "4.7.") || strings.Contains(diagMsg, "5.7.") ||
		strings.Contains(diagMsg, "rate limit") || strings.Contains(diagMsg, "rate-limit") ||
		strings.Contains(diagMsg, "unusual rate") || strings.Contains(diagMsg, "too many") ||
		strings.Contains(diagMsg, "throttl") || strings.Contains(diagMsg, "over quota") ||
		strings.Contains(diagMsg, "quota exceeded") || strings.Contains(diagMsg, "limit exceeded") ||
		strings.Contains(diagMsg, "sending limit") || strings.Contains(diagMsg, "daily limit") ||
		strings.Contains(diagMsg, "spam") || strings.Contains(diagMsg, "policy") ||
		strings.Contains(diagMsg, "reputation") || strings.Contains(diagMsg, "blocked") ||
		strings.Contains(diagMsg, "banned") || strings.Contains(diagMsg, "spf") ||
		strings.Contains(diagMsg, "dkim") || strings.Contains(diagMsg, "dmarc") ||
		strings.Contains(diagMsg, "relay access denied") || strings.Contains(diagMsg, "relaying denied")
	if hasRateOrPolicySignal {
		return "rate_or_policy", false, 30 * time.Second
	}

	// Permanent recipient-only rejections: only suppress failover when the error is
	// from the RCPT stage (never MAIL FROM / AUTH / DATA sender rejections such as
	// "smtp mail: 553 Sender address rejected: not owned by user").
	isSenderOrNonRcptStage := strings.HasPrefix(msg, "smtp mail:") ||
		strings.HasPrefix(msg, "smtp auth:") ||
		strings.HasPrefix(msg, "smtp data:") ||
		strings.HasPrefix(msg, "close writer:")
	hasSenderRejectHint := strings.Contains(diagMsg, "sender") ||
		strings.Contains(diagMsg, "mail from") ||
		strings.Contains(diagMsg, "from address") ||
		strings.Contains(diagMsg, "not owned") ||
		strings.Contains(diagMsg, "authorized user")
	if !isSenderOrNonRcptStage && !hasSenderRejectHint {
		if code == 553 || strings.Contains(diagMsg, "553 ") || strings.Contains(diagMsg, "553-") {
			return "recipient_invalid", true, 0
		}
		if code == 550 || code == 551 ||
			strings.Contains(diagMsg, "550 ") || strings.Contains(diagMsg, "550-") ||
			strings.Contains(diagMsg, "551 ") || strings.Contains(diagMsg, "551-") {
			if strings.Contains(diagMsg, "5.1.1") || strings.Contains(diagMsg, "5.1.2") ||
				strings.Contains(diagMsg, "5.1.3") || strings.Contains(diagMsg, "5.1.6") ||
				strings.Contains(diagMsg, "user unknown") || strings.Contains(diagMsg, "no such user") ||
				strings.Contains(diagMsg, "unknown user") || strings.Contains(diagMsg, "mailbox unavailable") ||
				strings.Contains(diagMsg, "mailbox not found") || strings.Contains(diagMsg, "invalid recipient") ||
				strings.Contains(diagMsg, "does not exist") || strings.Contains(diagMsg, "bad destination") ||
				strings.Contains(diagMsg, "recipient address rejected") || strings.Contains(diagMsg, "recipient not found") {
				return "recipient_invalid", true, 0
			}
		}
	}

	// Transport / network / TLS errors.
	if strings.Contains(diagMsg, "dial") || strings.Contains(diagMsg, "timeout") ||
		strings.Contains(diagMsg, "deadline exceeded") || strings.Contains(diagMsg, "tls") ||
		strings.Contains(diagMsg, "x509") || strings.Contains(diagMsg, "eof") ||
		strings.Contains(diagMsg, "connection refused") || strings.Contains(diagMsg, "reset by peer") ||
		strings.Contains(diagMsg, "broken pipe") || strings.Contains(diagMsg, "no such host") ||
		strings.Contains(diagMsg, "unreachable") {
		return "transport_error", false, 30 * time.Second
	}

	return "smtp_error", false, 30 * time.Second
}

func (s *EmailService) ensureRelayPool() *smtpRelayPool {
	s.relayPoolOnce.Do(func() {
		if s.relayPool == nil {
			s.relayPool = newSMTPRelayPool()
		}
	})
	return s.relayPool
}

// SetRelayPoolNowForTest overrides the relay pool's clock function (intended for tests).
func (s *EmailService) SetRelayPoolNowForTest(fn func() time.Time) {
	if s == nil {
		return
	}
	pool := s.ensureRelayPool()
	pool.mu.Lock()
	pool.now = fn
	pool.mu.Unlock()
}

// InvalidateConfigCache drops the in-process SMTP configuration cache so
// subsequent sends immediately pick up updated primary SMTP or relay pool settings.
func (s *EmailService) InvalidateConfigCache() {
	if s == nil {
		return
	}
	s.configCacheMu.Lock()
	s.configCacheGen++
	s.configCache = nil
	s.configCacheMu.Unlock()
}

func (s *EmailService) getPlatformSMTPPool(ctx context.Context) (*smtpPoolSnapshot, error) {
	if s == nil || s.settingRepo == nil {
		return nil, ErrEmailNotConfigured
	}
	now := s.ensureRelayPool().currentTime()

	s.configCacheMu.RLock()
	cached := s.configCache
	gen := s.configCacheGen
	s.configCacheMu.RUnlock()
	if cached != nil && now.Sub(cached.loadedAt) < smtpConfigCacheTTL {
		return cached, nil
	}

	keys := []string{
		SettingKeySMTPHost,
		SettingKeySMTPPort,
		SettingKeySMTPUsername,
		SettingKeySMTPPassword,
		SettingKeySMTPFrom,
		SettingKeySMTPFromName,
		SettingKeySMTPUseTLS,
		SettingKeySMTPRelays,
		SettingKeySMTPDispatchStrategy,
	}
	settings, err := s.settingRepo.GetMultiple(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("get smtp settings: %w", err)
	}

	var primary *SMTPConfig
	host := strings.TrimSpace(settings[SettingKeySMTPHost])
	if host != "" {
		port := 587
		if portStr := strings.TrimSpace(settings[SettingKeySMTPPort]); portStr != "" {
			if p, err := strconv.Atoi(portStr); err == nil && p > 0 {
				port = p
			}
		}
		primary = &SMTPConfig{
			Host:     host,
			Port:     port,
			Username: strings.TrimSpace(settings[SettingKeySMTPUsername]),
			Password: strings.TrimSpace(settings[SettingKeySMTPPassword]),
			From:     strings.TrimSpace(settings[SettingKeySMTPFrom]),
			FromName: strings.TrimSpace(settings[SettingKeySMTPFromName]),
			UseTLS:   settings[SettingKeySMTPUseTLS] == "true",
		}
	}

	relays, relayErrors, _ := parseSMTPRelays(settings[SettingKeySMTPRelays], smtpRelayParseSkipBroken)

	snap := &smtpPoolSnapshot{
		primary:     primary,
		relays:      relays,
		relayErrors: relayErrors,
		strategy:    NormalizeSMTPDispatchStrategy(settings[SettingKeySMTPDispatchStrategy]),
		loadedAt:    now,
	}

	s.configCacheMu.Lock()
	if s.configCacheGen == gen {
		s.configCache = snap
	}
	s.configCacheMu.Unlock()
	return snap, nil
}

// GetPrimarySMTPConfig loads the primary platform SMTP configuration directly
// (excluding backup relays). Used by admin test endpoints when no relay_id is specified.
func (s *EmailService) GetPrimarySMTPConfig(ctx context.Context) (*SMTPConfig, error) {
	snap, err := s.getPlatformSMTPPool(ctx)
	if err != nil {
		return nil, err
	}
	if snap.primary == nil {
		return nil, ErrEmailNotConfigured
	}
	cp := *snap.primary
	return &cp, nil
}

// GetSavedSMTPRelayByID looks up a saved backup SMTP relay configuration by ID.
func (s *EmailService) GetSavedSMTPRelayByID(ctx context.Context, relayID string) (*SMTPConfig, error) {
	id := strings.TrimSpace(relayID)
	if id == "" || strings.EqualFold(id, SMTPPrimaryRelayID) {
		return s.GetPrimarySMTPConfig(ctx)
	}
	snap, err := s.getPlatformSMTPPool(ctx)
	if err != nil {
		return nil, err
	}
	if decErr, broken := snap.relayErrors[strings.ToLower(id)]; broken {
		return nil, decErr
	}
	for _, r := range snap.relays {
		if strings.EqualFold(r.ID, id) {
			return r.toSMTPConfig(snap.primary), nil
		}
	}
	return nil, ErrEmailNotConfigured
}

func buildEffectiveSMTPRelays(snap *smtpPoolSnapshot, includeDisabled bool) []SMTPRelayConfig {
	if snap == nil {
		return nil
	}
	relays := make([]SMTPRelayConfig, 0, len(snap.relays)+1)
	if snap.primary != nil && strings.TrimSpace(snap.primary.Host) != "" {
		relays = append(relays, SMTPRelayConfig{
			ID:                 SMTPPrimaryRelayID,
			Name:               "Primary SMTP",
			Provider:           EmailRelayProviderSMTP,
			Enabled:            true,
			Priority:           0,
			Weight:             defaultSMTPRelayWeight,
			Host:               snap.primary.Host,
			Port:               snap.primary.Port,
			Username:           snap.primary.Username,
			Password:           snap.primary.Password,
			PasswordConfigured: snap.primary.Password != "",
			From:               snap.primary.From,
			FromName:           snap.primary.FromName,
			UseTLS:             snap.primary.UseTLS,
			MaxPerMinute:       defaultSMTPRelayMaxPerMinute,
			MaxPerHour:         defaultSMTPRelayMaxPerHour,
		})
	}
	seen := map[string]struct{}{SMTPPrimaryRelayID: {}}
	for _, r := range snap.relays {
		if !includeDisabled && (!r.Enabled || !r.isConfigured(snap.primary)) {
			continue
		}
		idKey := strings.ToLower(strings.TrimSpace(r.ID))
		if idKey == "" {
			continue
		}
		if _, dup := seen[idKey]; dup {
			continue
		}
		seen[idKey] = struct{}{}
		relays = append(relays, r)
	}
	sort.SliceStable(relays, func(i, j int) bool {
		return relays[i].Priority < relays[j].Priority
	})
	return relays
}

// GetSMTPRelayStatuses returns runtime health and hourly throughput metrics for
// the primary SMTP server and all configured backup relays.
func (s *EmailService) GetSMTPRelayStatuses(ctx context.Context) []SMTPRelayStatus {
	if s == nil {
		return []SMTPRelayStatus{}
	}
	snap, err := s.getPlatformSMTPPool(ctx)
	if err != nil || snap == nil {
		return []SMTPRelayStatus{}
	}
	pool := s.ensureRelayPool()
	now := pool.currentTime()
	all := buildEffectiveSMTPRelays(snap, true)
	statuses := make([]SMTPRelayStatus, 0, len(all))
	for _, r := range all {
		statuses = append(statuses, pool.statusFor(r, snap.primary, now))
	}
	return statuses
}

// SendViaPlatformPool delivers an email through the configured platform SMTP/Cloudflare relay pool.
func (s *EmailService) SendViaPlatformPool(ctx context.Context, to, subject, body string) error {
	snap, err := s.getPlatformSMTPPool(ctx)
	if err != nil {
		return err
	}
	effective := buildEffectiveSMTPRelays(snap, false)
	cloudflareEligible := isCloudflareEligibleEmailContext(ctx)
	if !cloudflareEligible && len(effective) > 0 {
		filtered := make([]SMTPRelayConfig, 0, len(effective))
		for _, r := range effective {
			if NormalizeEmailRelayProvider(r.Provider) == EmailRelayProviderCloudflare {
				continue
			}
			filtered = append(filtered, r)
		}
		effective = filtered
	} else if cloudflareEligible && len(effective) > 1 {
		// When an auth email (registration verify code / password reset) shares a
		// priority tier between Cloudflare Email Sending and standard SMTP (for
		// example, both at priority 0 because Primary SMTP is fixed at priority 0),
		// prefer Cloudflare relays first within that priority tier and fail over to
		// standard SMTP relays if Cloudflare is throttled or unavailable.
		sort.SliceStable(effective, func(i, j int) bool {
			if effective[i].Priority != effective[j].Priority {
				return effective[i].Priority < effective[j].Priority
			}
			iCF := NormalizeEmailRelayProvider(effective[i].Provider) == EmailRelayProviderCloudflare
			jCF := NormalizeEmailRelayProvider(effective[j].Provider) == EmailRelayProviderCloudflare
			return iCF && !jCF
		})
	}
	if len(effective) == 0 {
		if len(snap.relayErrors) > 0 {
			ids := make([]string, 0, len(snap.relayErrors))
			for id := range snap.relayErrors {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			return snap.relayErrors[ids[0]]
		}
		return ErrEmailNotConfigured
	}
	// Validate the recipient once up front so a malformed/header-injection recipient
	// never consumes relay slots or trips health cooldowns across the whole pool.
	if ContainsSMTPUnsafeChars(to) {
		return fmt.Errorf("invalid SMTP recipient address: contains a line break")
	}
	recipientAddress, err := ParseSMTPAddress(to, "recipient")
	if err != nil {
		return err
	}
	envelopeTo := recipientAddress.Address
	if err := CheckRecipientDeliverability(ctx, envelopeTo, collectPlatformOutboundSMTPHosts(snap)); err != nil {
		return err
	}
	recipientDomain := emailRecipientDomain(envelopeTo)

	triedRanks := buildTriedRelayRank(deprioritizedRelayIDsFromContext(ctx))
	effective, triedDomains := reorderRelaysForResend(effective, snap.primary, triedRanks, cloudflareEligible)

	pool := s.ensureRelayPool()
	transactional := isTransactionalEmailContext(ctx)

	type softCappedCandidate struct {
		relay       SMTPRelayConfig
		hourlySent  int
		triedRank   int
		freshDomain bool
	}
	var softCapped []softCappedCandidate
	var lastErr error

	// Group effective relays into tiers (preserving untried-fresh-domain -> untried-same-domain -> tried ordering on resends).
	for i := 0; i < len(effective); {
		if ctx != nil && ctx.Err() != nil {
			if lastErr != nil {
				return lastErr
			}
			return ctx.Err()
		}
		priority := effective[i].Priority
		tierIsCF := NormalizeEmailRelayProvider(effective[i].Provider) == EmailRelayProviderCloudflare
		tierTriedRank := relayTriedRank(effective[i], triedRanks)
		tierFreshDomain := tierTriedRank < 0 && isRelayOnFreshSenderDomain(effective[i], snap.primary, triedDomains)
		j := i + 1
		if tierTriedRank < 0 {
			for j < len(effective) && effective[j].Priority == priority &&
				relayTriedRank(effective[j], triedRanks) < 0 &&
				isRelayOnFreshSenderDomain(effective[j], snap.primary, triedDomains) == tierFreshDomain &&
				(!cloudflareEligible || (NormalizeEmailRelayProvider(effective[j].Provider) == EmailRelayProviderCloudflare) == tierIsCF) {
				j++
			}
		}
		var orderedTier []SMTPRelayConfig
		if tierTriedRank < 0 {
			orderedTier = pool.orderTier(priority, tierIsCF, effective[i:j], snap.strategy)
		} else {
			orderedTier = effective[i:j]
		}
		for _, relay := range orderedTier {
			if ctx != nil && ctx.Err() != nil {
				if lastErr != nil {
					return lastErr
				}
				return ctx.Err()
			}
			acquired, inCooldown, rateLimited, hourlyLoad := pool.tryAcquireSlot(relay, snap.primary, pool.currentTime(), false)
			if inCooldown {
				continue
			}
			if rateLimited || !acquired {
				rTriedRank := relayTriedRank(relay, triedRanks)
				softCapped = append(softCapped, softCappedCandidate{
					relay:       relay,
					hourlySent:  hourlyLoad,
					triedRank:   rTriedRank,
					freshDomain: rTriedRank < 0 && isRelayOnFreshSenderDomain(relay, snap.primary, triedDomains),
				})
				continue
			}

			relayCfg := s.applySubsiteSMTPFromName(ctx, relay.toSMTPConfig(snap.primary), true)
			sendErr := s.SendEmailWithConfigContext(ctx, relayCfg, to, subject, body)
			if sendErr == nil {
				pool.recordSuccess(relay, pool.currentTime())
				recordDeliveredRelay(ctx, relay.ID)
				return nil
			}
			// Never penalize relays or fail over when caller context was canceled/expired.
			if ctx != nil && ctx.Err() != nil {
				pool.releaseSlot(relay)
				return sendErr
			}
			// Never fail over after an ambiguous post-DATA close error where the relay
			// may already have accepted and queued the message (prevents duplicate delivery).
			if IsAmbiguousSMTPSubmissionError(sendErr) {
				pool.releaseSlot(relay)
				slog.Error("smtp relay ambiguous submission result; skipping failover to avoid duplicate delivery",
					"relay_id", relay.ID,
					"provider", NormalizeEmailRelayProvider(relay.Provider),
					"relay_host", relay.Host,
					"relay_port", relay.Port,
					"recipient_domain", recipientDomain,
					"recipient_hash", notificationEmailHash(to),
					"error", sendErr,
				)
				return sendErr
			}
			errClass, recipientOnly, initialCooldown := classifySMTPError(sendErr, envelopeTo)
			if recipientOnly {
				pool.releaseSlot(relay)
				return sendErr
			}
			cooldown := pool.recordFailure(relay, errClass, initialCooldown, pool.currentTime())
			slog.Error("smtp relay send failed, failing over",
				"relay_id", relay.ID,
				"provider", NormalizeEmailRelayProvider(relay.Provider),
				"relay_host", relay.Host,
				"relay_port", relay.Port,
				"error_class", errClass,
				"cooldown_seconds", int(cooldown.Seconds()),
				"recipient_domain", recipientDomain,
				"recipient_hash", notificationEmailHash(to),
				"error", sendErr,
			)
			lastErr = sendErr
		}
		i = j
	}

	// Transactional emails (verify codes, password resets, payment receipts, etc.)
	// may bypass soft per-minute/per-hour caps when all healthy relays are at soft cap.
	if transactional && len(softCapped) > 0 {
		sort.SliceStable(softCapped, func(i, j int) bool {
			iTried := softCapped[i].triedRank >= 0
			jTried := softCapped[j].triedRank >= 0
			if iTried != jTried {
				return !iTried
			}
			if !iTried && softCapped[i].freshDomain != softCapped[j].freshDomain {
				return softCapped[i].freshDomain
			}
			if !iTried && cloudflareEligible {
				iCF := NormalizeEmailRelayProvider(softCapped[i].relay.Provider) == EmailRelayProviderCloudflare
				jCF := NormalizeEmailRelayProvider(softCapped[j].relay.Provider) == EmailRelayProviderCloudflare
				if softCapped[i].freshDomain && iCF != jCF {
					return iCF
				}
			}
			if iTried && softCapped[i].triedRank != softCapped[j].triedRank {
				return softCapped[i].triedRank < softCapped[j].triedRank
			}
			if softCapped[i].relay.Priority != softCapped[j].relay.Priority {
				return softCapped[i].relay.Priority < softCapped[j].relay.Priority
			}
			return softCapped[i].hourlySent < softCapped[j].hourlySent
		})
		for _, cand := range softCapped {
			if ctx != nil && ctx.Err() != nil {
				if lastErr != nil {
					return lastErr
				}
				return ctx.Err()
			}
			acquired, _, _, _ := pool.tryAcquireSlot(cand.relay, snap.primary, pool.currentTime(), true)
			if !acquired {
				continue
			}
			relayCfg := s.applySubsiteSMTPFromName(ctx, cand.relay.toSMTPConfig(snap.primary), true)
			sendErr := s.SendEmailWithConfigContext(ctx, relayCfg, to, subject, body)
			if sendErr == nil {
				pool.recordSuccess(cand.relay, pool.currentTime())
				recordDeliveredRelay(ctx, cand.relay.ID)
				return nil
			}
			if ctx != nil && ctx.Err() != nil {
				pool.releaseSlot(cand.relay)
				return sendErr
			}
			if IsAmbiguousSMTPSubmissionError(sendErr) {
				pool.releaseSlot(cand.relay)
				slog.Error("smtp transactional ambiguous submission result; skipping failover",
					"relay_id", cand.relay.ID,
					"provider", NormalizeEmailRelayProvider(cand.relay.Provider),
					"relay_host", cand.relay.Host,
					"relay_port", cand.relay.Port,
					"recipient_domain", recipientDomain,
					"recipient_hash", notificationEmailHash(to),
					"error", sendErr,
				)
				return sendErr
			}
			errClass, recipientOnly, initialCooldown := classifySMTPError(sendErr, envelopeTo)
			if recipientOnly {
				pool.releaseSlot(cand.relay)
				return sendErr
			}
			cooldown := pool.recordFailure(cand.relay, errClass, initialCooldown, pool.currentTime())
			slog.Error("smtp transactional soft-cap bypass send failed",
				"relay_id", cand.relay.ID,
				"provider", NormalizeEmailRelayProvider(cand.relay.Provider),
				"relay_host", cand.relay.Host,
				"relay_port", cand.relay.Port,
				"error_class", errClass,
				"cooldown_seconds", int(cooldown.Seconds()),
				"recipient_domain", recipientDomain,
				"recipient_hash", notificationEmailHash(to),
				"error", sendErr,
			)
			lastErr = sendErr
		}
	}

	if lastErr != nil {
		return lastErr
	}
	return ErrAllSMTPRelaysUnavailable
}
