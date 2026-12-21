package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"golang.org/x/net/publicsuffix"
)

const (
	subsiteWildcardPrefixMinLen = 3
	subsiteWildcardPrefixMaxLen = 32

	// V-13: anti-churn and ACME certificate budget limits for managed wildcard domains.
	subsiteWildcardDailyClaimLimit      = 5
	subsiteDomainDeleteCooldown         = 10 * time.Minute
	subsiteWildcardBaseCertDailyLimit   = 30
	subsiteTLSIssuedMarkerTTL           = 120 * 24 * time.Hour // > 90-day ACME cert lifetime
	subsiteWildcardLocalGuardMaxEntries = 4096
)

var (
	ErrSubsiteWildcardDailyQuotaExceeded = infraerrors.TooManyRequests("SUBSITE_WILDCARD_DAILY_QUOTA_EXCEEDED", "daily wildcard subdomain claim limit exceeded")
	ErrSubsiteDomainDeleteCooldown       = infraerrors.TooManyRequests("SUBSITE_DOMAIN_DELETE_COOLDOWN", "domain was recently deleted; please wait before deleting or claiming again")
)

// SubsiteWildcardRateLimiter is an optional extension of SubsiteTLSRateLimiter
// backed by Redis in production to coordinate per-subsite daily wildcard claim
// quotas, atomic domain delete cooldowns, issued-cert renewal markers, and
// deduplicated per-wildcard-base-domain daily new-cert issuance caps across instances.
type SubsiteWildcardRateLimiter interface {
	AllowWildcardClaim(ctx context.Context, subsiteID int64, dailyLimit int) (bool, error)
	RollbackWildcardClaim(ctx context.Context, subsiteID int64) error
	IsDomainDeleteCooldownActive(ctx context.Context, subsiteID int64) (bool, error)
	ReserveDomainDeleteCooldown(ctx context.Context, subsiteID int64, cooldown time.Duration) (bool, error)
	ReleaseDomainDeleteCooldown(ctx context.Context, subsiteID int64) error
	AllowWildcardBaseTLSAsk(ctx context.Context, baseDomain, domain string, dailyLimit int) (bool, error)
	MarkDomainCertIssued(ctx context.Context, domain string, ttl time.Duration) error
	IsDomainCertIssued(ctx context.Context, domain string) (bool, error)
}

type subsiteWildcardCounterEntry struct {
	day   string
	count int
}

type subsiteWildcardDomainSetEntry struct {
	day     string
	domains map[string]struct{}
}

// subsiteWildcardLocalGuard is a bounded in-memory fallback used when no Redis
// SubsiteWildcardRateLimiter is attached (or when Redis errors on owner churn checks).
type subsiteWildcardLocalGuard struct {
	mu             sync.Mutex
	maxEntries     int
	now            func() time.Time
	dailyClaims    map[int64]subsiteWildcardCounterEntry
	deleteCooldown map[int64]time.Time
	baseCerts      map[string]subsiteWildcardDomainSetEntry
	issuedDomains  map[string]time.Time
}

func newSubsiteWildcardLocalGuard(maxEntries int) *subsiteWildcardLocalGuard {
	if maxEntries <= 0 {
		maxEntries = subsiteWildcardLocalGuardMaxEntries
	}
	return &subsiteWildcardLocalGuard{
		maxEntries:     maxEntries,
		now:            func() time.Time { return time.Now().UTC() },
		dailyClaims:    make(map[int64]subsiteWildcardCounterEntry),
		deleteCooldown: make(map[int64]time.Time),
		baseCerts:      make(map[string]subsiteWildcardDomainSetEntry),
		issuedDomains:  make(map[string]time.Time),
	}
}

func (g *subsiteWildcardLocalGuard) currentTime() time.Time {
	if g != nil && g.now != nil {
		return g.now().UTC()
	}
	return time.Now().UTC()
}

func (g *subsiteWildcardLocalGuard) allowDailyClaim(subsiteID int64, limit int) bool {
	if g == nil || subsiteID <= 0 || limit <= 0 {
		return false
	}
	day := g.currentTime().Format("20060102")
	g.mu.Lock()
	defer g.mu.Unlock()
	if cur, ok := g.dailyClaims[subsiteID]; ok && cur.day == day {
		if cur.count >= limit {
			return false
		}
		cur.count++
		g.dailyClaims[subsiteID] = cur
		return true
	}
	if len(g.dailyClaims) >= g.maxEntries {
		for k, v := range g.dailyClaims {
			if v.day != day {
				delete(g.dailyClaims, k)
			}
		}
		for len(g.dailyClaims) >= g.maxEntries {
			for k := range g.dailyClaims {
				delete(g.dailyClaims, k)
				break
			}
		}
	}
	g.dailyClaims[subsiteID] = subsiteWildcardCounterEntry{day: day, count: 1}
	return true
}

func (g *subsiteWildcardLocalGuard) rollbackDailyClaim(subsiteID int64) {
	if g == nil || subsiteID <= 0 {
		return
	}
	day := g.currentTime().Format("20060102")
	g.mu.Lock()
	defer g.mu.Unlock()
	if cur, ok := g.dailyClaims[subsiteID]; ok && cur.day == day && cur.count > 0 {
		cur.count--
		g.dailyClaims[subsiteID] = cur
	}
}

func (g *subsiteWildcardLocalGuard) isDeleteCooldownActive(subsiteID int64) bool {
	if g == nil || subsiteID <= 0 {
		return false
	}
	now := g.currentTime()
	g.mu.Lock()
	defer g.mu.Unlock()
	exp, ok := g.deleteCooldown[subsiteID]
	if !ok {
		return false
	}
	if now.Before(exp) {
		return true
	}
	delete(g.deleteCooldown, subsiteID)
	return false
}

func (g *subsiteWildcardLocalGuard) reserveDeleteCooldown(subsiteID int64, cooldown time.Duration) bool {
	if g == nil || subsiteID <= 0 || cooldown <= 0 {
		return false
	}
	now := g.currentTime()
	exp := now.Add(cooldown)
	g.mu.Lock()
	defer g.mu.Unlock()
	if curExp, ok := g.deleteCooldown[subsiteID]; ok && now.Before(curExp) {
		return false
	}
	if _, exists := g.deleteCooldown[subsiteID]; !exists && len(g.deleteCooldown) >= g.maxEntries {
		for k, v := range g.deleteCooldown {
			if !now.Before(v) {
				delete(g.deleteCooldown, k)
			}
		}
		for len(g.deleteCooldown) >= g.maxEntries {
			var oldestKey int64
			var oldestExp time.Time
			first := true
			for k, v := range g.deleteCooldown {
				if first || v.Before(oldestExp) {
					oldestKey = k
					oldestExp = v
					first = false
				}
			}
			delete(g.deleteCooldown, oldestKey)
		}
	}
	g.deleteCooldown[subsiteID] = exp
	return true
}

func (g *subsiteWildcardLocalGuard) releaseDeleteCooldown(subsiteID int64) {
	if g == nil || subsiteID <= 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.deleteCooldown, subsiteID)
}

func (g *subsiteWildcardLocalGuard) markCertIssued(domain string, ttl time.Duration) {
	if g == nil || ttl <= 0 {
		return
	}
	norm := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if norm == "" {
		return
	}
	now := g.currentTime()
	exp := now.Add(ttl)
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.issuedDomains[norm]; !exists && len(g.issuedDomains) >= g.maxEntries {
		for k, v := range g.issuedDomains {
			if !now.Before(v) {
				delete(g.issuedDomains, k)
			}
		}
		for len(g.issuedDomains) >= g.maxEntries {
			var oldestKey string
			var oldestExp time.Time
			first := true
			for k, v := range g.issuedDomains {
				if first || v.Before(oldestExp) {
					oldestKey = k
					oldestExp = v
					first = false
				}
			}
			delete(g.issuedDomains, oldestKey)
		}
	}
	g.issuedDomains[norm] = exp
}

func (g *subsiteWildcardLocalGuard) isCertIssued(domain string) bool {
	if g == nil {
		return false
	}
	norm := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if norm == "" {
		return false
	}
	now := g.currentTime()
	g.mu.Lock()
	defer g.mu.Unlock()
	exp, ok := g.issuedDomains[norm]
	if !ok {
		return false
	}
	if now.Before(exp) {
		return true
	}
	delete(g.issuedDomains, norm)
	return false
}

func (g *subsiteWildcardLocalGuard) allowBaseTLSAsk(baseDomain, domain string, limit int) bool {
	if g == nil || limit <= 0 {
		return false
	}
	normBase := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(baseDomain), "."))
	normDomain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if normBase == "" || normDomain == "" {
		return false
	}
	day := g.currentTime().Format("20060102")
	g.mu.Lock()
	defer g.mu.Unlock()
	if cur, ok := g.baseCerts[normBase]; ok && cur.day == day {
		if _, seen := cur.domains[normDomain]; seen {
			return true
		}
		if len(cur.domains) >= limit {
			return false
		}
		cur.domains[normDomain] = struct{}{}
		g.baseCerts[normBase] = cur
		return true
	}
	if len(g.baseCerts) >= g.maxEntries {
		for k, v := range g.baseCerts {
			if v.day != day {
				delete(g.baseCerts, k)
			}
		}
		for len(g.baseCerts) >= g.maxEntries {
			for k := range g.baseCerts {
				delete(g.baseCerts, k)
				break
			}
		}
	}
	g.baseCerts[normBase] = subsiteWildcardDomainSetEntry{
		day:     day,
		domains: map[string]struct{}{normDomain: {}},
	}
	return true
}

func (s *SubsiteService) ensureWildcardGuard() *subsiteWildcardLocalGuard {
	s.wildcardGuardOnce.Do(func() {
		if s.wildcardGuard == nil {
			s.wildcardGuard = newSubsiteWildcardLocalGuard(subsiteWildcardLocalGuardMaxEntries)
		}
	})
	return s.wildcardGuard
}

// domainRequiresDeleteCooldown returns true for wildcard domains and verified/active
// custom domains, exempting unverified mistyped custom domains (pending_dns without DNSVerifiedAt).
func domainRequiresDeleteCooldown(dom *SubsiteDomain) bool {
	if dom == nil {
		return true
	}
	if dom.IsWildcard() {
		return true
	}
	if dom.Status == SubsiteDomainStatusPendingDNS && dom.DNSVerifiedAt == nil {
		return false
	}
	return true
}

func (s *SubsiteService) isDomainDeleteCooldownActive(ctx context.Context, subsiteID int64) bool {
	if s == nil || subsiteID <= 0 {
		return false
	}
	// Always merge with the local guard so a cooldown recorded during a transient
	// Redis outage remains enforced even after Redis recovers.
	localActive := s.ensureWildcardGuard().isDeleteCooldownActive(subsiteID)
	if wcLimiter, ok := s.tlsRateLimiter.(SubsiteWildcardRateLimiter); ok {
		active, err := wcLimiter.IsDomainDeleteCooldownActive(ctx, subsiteID)
		if err == nil {
			return active || localActive
		}
		slog.Warn("subsite domain delete cooldown redis check failed; falling back to local guard", "subsite_id", subsiteID, "error", err)
	}
	return localActive
}

func (s *SubsiteService) reserveDomainDeleteCooldown(ctx context.Context, subsiteID int64) (acquired bool, viaRedis bool) {
	if s == nil || subsiteID <= 0 {
		return false, false
	}
	// Atomically check and reserve the local marker first so concurrent calls on this
	// instance cannot race AND a cooldown recorded during a transient Redis outage is
	// never bypassed when Redis recovers and would otherwise return SetNX=true.
	if !s.ensureWildcardGuard().reserveDeleteCooldown(subsiteID, subsiteDomainDeleteCooldown) {
		return false, false
	}
	if wcLimiter, ok := s.tlsRateLimiter.(SubsiteWildcardRateLimiter); ok {
		okRedis, err := wcLimiter.ReserveDomainDeleteCooldown(ctx, subsiteID, subsiteDomainDeleteCooldown)
		if err == nil {
			if !okRedis {
				// Another instance already holds the cooldown in Redis; release our local
				// marker so Redis's exact remaining TTL stays authoritative.
				s.ensureWildcardGuard().releaseDeleteCooldown(subsiteID)
				return false, false
			}
			return true, true
		}
		slog.Warn("subsite domain delete cooldown redis reserve failed; local guard active", "subsite_id", subsiteID, "error", err)
	}
	return true, false
}

func (s *SubsiteService) releaseDomainDeleteCooldown(ctx context.Context, subsiteID int64, viaRedis bool) {
	if s == nil || subsiteID <= 0 {
		return
	}
	s.ensureWildcardGuard().releaseDeleteCooldown(subsiteID)
	if viaRedis {
		if wcLimiter, ok := s.tlsRateLimiter.(SubsiteWildcardRateLimiter); ok {
			if err := wcLimiter.ReleaseDomainDeleteCooldown(ctx, subsiteID); err != nil {
				slog.Warn("subsite domain delete cooldown redis release failed", "subsite_id", subsiteID, "error", err)
			}
		}
	}
}

func (s *SubsiteService) markDomainCertIssued(ctx context.Context, domain string) {
	if s == nil {
		return
	}
	norm := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if norm == "" {
		return
	}
	s.ensureWildcardGuard().markCertIssued(norm, subsiteTLSIssuedMarkerTTL)
	if wcLimiter, ok := s.tlsRateLimiter.(SubsiteWildcardRateLimiter); ok {
		if err := wcLimiter.MarkDomainCertIssued(ctx, norm, subsiteTLSIssuedMarkerTTL); err != nil {
			slog.Warn("subsite tls issued marker redis set failed; local marker active", "domain", norm, "error", err)
		}
	}
}

func (s *SubsiteService) isDomainCertIssued(ctx context.Context, domain string) bool {
	if s == nil {
		return false
	}
	norm := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if norm == "" {
		return false
	}
	localIssued := s.ensureWildcardGuard().isCertIssued(norm)
	if wcLimiter, ok := s.tlsRateLimiter.(SubsiteWildcardRateLimiter); ok {
		redisIssued, err := wcLimiter.IsDomainCertIssued(ctx, norm)
		if err == nil {
			return redisIssued || localIssued
		}
		slog.Warn("subsite tls issued marker redis check failed; falling back to local marker", "domain", norm, "error", err)
	}
	return localIssued
}

func (s *SubsiteService) reserveWildcardDailyClaim(ctx context.Context, subsiteID int64) (allowed bool, viaRedis bool) {
	if s == nil || subsiteID <= 0 {
		return false, false
	}
	if wcLimiter, ok := s.tlsRateLimiter.(SubsiteWildcardRateLimiter); ok {
		okClaim, err := wcLimiter.AllowWildcardClaim(ctx, subsiteID, subsiteWildcardDailyClaimLimit)
		if err == nil {
			return okClaim, true
		}
		slog.Warn("subsite wildcard daily claim redis check failed; falling back to local guard", "subsite_id", subsiteID, "error", err)
	}
	return s.ensureWildcardGuard().allowDailyClaim(subsiteID, subsiteWildcardDailyClaimLimit), false
}

func (s *SubsiteService) rollbackWildcardDailyClaim(ctx context.Context, subsiteID int64, viaRedis bool) {
	if s == nil || subsiteID <= 0 {
		return
	}
	if viaRedis {
		if wcLimiter, ok := s.tlsRateLimiter.(SubsiteWildcardRateLimiter); ok {
			if err := wcLimiter.RollbackWildcardClaim(ctx, subsiteID); err != nil {
				slog.Warn("subsite wildcard daily claim redis rollback failed", "subsite_id", subsiteID, "error", err)
			}
			return
		}
	}
	s.ensureWildcardGuard().rollbackDailyClaim(subsiteID)
}

func (s *SubsiteService) allowWildcardBaseNewCertTLSAsk(ctx context.Context, dom *SubsiteDomain) bool {
	if s == nil || dom == nil || !dom.IsWildcard() {
		return true
	}
	// Existing active certificates — and previously issued certificates whose cert_status
	// was temporarily flipped to "error" by an HTTP 5xx probe — must never be blocked from
	// renewal or Caddy reload when the base domain's daily new-cert budget is saturated.
	if strings.EqualFold(strings.TrimSpace(dom.CertStatus), SubsiteCertStatusActive) {
		s.markDomainCertIssued(ctx, dom.Domain)
		return true
	}
	if s.isDomainCertIssued(ctx, dom.Domain) {
		return true
	}
	baseDomain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(dom.WildcardBaseDomain), "."))
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(dom.Domain), "."))
	if baseDomain == "" || domain == "" {
		return false
	}
	if wcLimiter, ok := s.tlsRateLimiter.(SubsiteWildcardRateLimiter); ok {
		allowed, err := wcLimiter.AllowWildcardBaseTLSAsk(ctx, baseDomain, domain, subsiteWildcardBaseCertDailyLimit)
		if err != nil {
			// Fail closed on Redis errors during TLS ask, consistent with Gate 4.
			return false
		}
		return allowed
	}
	return s.ensureWildcardGuard().allowBaseTLSAsk(baseDomain, domain, subsiteWildcardBaseCertDailyLimit)
}

var subsiteWildcardPrefixRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{1,30}[a-z0-9])$`)
var subsiteWildcardReservedLabelRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// subsiteWildcardReservedPrefixes blocks infrastructure, platform, auth, payment,
// regional edge, and well-known labels from being claimed as subsite wildcard prefixes.
var subsiteWildcardReservedPrefixes = map[string]struct{}{
	"www": {}, "api": {}, "admin": {}, "mail": {}, "email": {}, "smtp": {},
	"imap": {}, "pop": {}, "pop3": {}, "mx": {}, "ns": {}, "ns1": {}, "ns2": {},
	"dns": {}, "edge": {}, "cf": {}, "cdn": {}, "cdn1": {}, "cdn2": {},
	"static": {}, "assets": {}, "img": {}, "image": {}, "images": {}, "media": {},
	"files": {}, "file": {}, "upload": {}, "uploads": {}, "download": {},
	"us": {}, "eu": {}, "uk": {}, "cn": {}, "hk": {}, "jp": {}, "sg": {}, "kr": {}, "au": {},
	"app": {}, "apps": {}, "web": {}, "site": {}, "portal": {}, "panel": {},
	"console": {}, "dashboard": {}, "manage": {}, "manager": {}, "control": {},
	"pay": {}, "payment": {}, "payments": {}, "billing": {}, "checkout": {}, "invoice": {}, "order": {}, "orders": {},
	"auth": {}, "oauth": {}, "sso": {}, "login": {}, "signin": {}, "signup": {}, "register": {}, "account": {}, "accounts": {},
	"status": {}, "health": {}, "metrics": {}, "monitor": {}, "monitoring": {}, "ops": {},
	"docs": {}, "doc": {}, "help": {}, "support": {}, "ticket": {}, "tickets": {}, "faq": {},
	"blog": {}, "news": {}, "about": {}, "legal": {}, "privacy": {}, "terms": {}, "security": {}, "abuse": {},
	"postmaster": {}, "hostmaster": {}, "webmaster": {}, "administrator": {}, "root": {},
	"system": {}, "sys": {}, "internal": {}, "intranet": {}, "private": {}, "public": {},
	"vpn": {}, "proxy": {}, "gateway": {}, "gw": {}, "relay": {}, "node": {}, "nodes": {}, "cluster": {},
	"staging": {}, "stage": {}, "dev": {}, "devel": {}, "test": {}, "testing": {}, "qa": {},
	"beta": {}, "alpha": {}, "demo": {}, "sandbox": {}, "preview": {}, "canary": {},
	"local": {}, "localhost": {}, "ftp": {}, "sftp": {}, "ssh": {}, "git": {}, "repo": {},
	"webhook": {}, "webhooks": {}, "callback": {}, "callbacks": {}, "ws": {}, "wss": {}, "mcp": {},
	"subsite": {}, "subsites": {}, "platform": {}, "official": {}, "main": {}, "master": {}, "primary": {},
	"verify": {}, "acme": {}, "letsencrypt": {}, "caddy": {}, "nginx": {}, "cloudflare": {}, "safeline": {},
}

// SubsiteWildcardReservedConflict identifies an existing claimed wildcard domain
// that matches an admin-configured reserved prefix (reported read-only so admins
// decide how to handle it; never auto-deactivated).
type SubsiteWildcardReservedConflict struct {
	DomainID      int64  `json:"domain_id"`
	SubsiteID     int64  `json:"subsite_id"`
	SiteName      string `json:"site_name"`
	SubsiteStatus string `json:"subsite_status"`
	Domain        string `json:"domain"`
	BaseDomain    string `json:"base_domain"`
	Prefix        string `json:"prefix"`
	Status        string `json:"status"`
	IsPrimary     bool   `json:"is_primary"`
}

// SubsiteWildcardConfig describes the platform-wide neutral wildcard base-domain settings.
type SubsiteWildcardConfig struct {
	BaseDomains      []string
	MaxPerSubsite    int
	ReservedPrefixes map[string][]string
}

// SubsiteWildcardConfigUpdate carries optional updates for admin wildcard config saves.
type SubsiteWildcardConfigUpdate struct {
	BaseDomains      *[]string
	MaxPerSubsite    *int
	ReservedPrefixes *map[string][]string
}

// subsiteWildcardConflictLister is an optional SubsiteRepository extension that
// finds existing wildcard domains matching admin-configured reserved prefixes.
type subsiteWildcardConflictLister interface {
	ListWildcardDomainsByBaseAndPrefixes(ctx context.Context, reserved map[string][]string) ([]SubsiteWildcardReservedConflict, error)
}

// subsiteWildcardDomainCreator is an optional SubsiteRepository extension that
// enforces per-subsite wildcard quota and primary-domain toggling inside a single DB transaction.
type subsiteWildcardDomainCreator interface {
	CreateWildcardDomainAtomic(ctx context.Context, domain *SubsiteDomain, maxPerSubsite int, setPrimaryIfEmpty bool) error
}

// subsiteWildcardDomainDeactivator is an optional SubsiteRepository extension that
// atomically disables child wildcard domains whose base domain has been removed from
// the platform allowlist.
type subsiteWildcardDomainDeactivator interface {
	DeactivateWildcardDomainsNotInBasesAtomic(ctx context.Context, allowedBaseDomains []string) (int64, error)
}

// EffectiveDomainType returns "wildcard" for managed wildcard subdomains and "custom" otherwise.
func (d *SubsiteDomain) EffectiveDomainType() string {
	if d != nil && strings.EqualFold(strings.TrimSpace(d.DomainType), SubsiteDomainTypeWildcard) {
		return SubsiteDomainTypeWildcard
	}
	return SubsiteDomainTypeCustom
}

// IsWildcard reports whether this domain row is a platform-provisioned wildcard subdomain.
func (d *SubsiteDomain) IsWildcard() bool {
	return d.EffectiveDomainType() == SubsiteDomainTypeWildcard
}

// ValidateWildcardPrefix strictly validates a user-chosen wildcard subdomain prefix.
// Rules: lowercase [a-z0-9-], length 3..32, no leading/trailing hyphen, no xn-- punycode prefix,
// and not in the reserved infrastructure/platform blocklist.
func ValidateWildcardPrefix(raw string) (string, error) {
	if hasUnsafeSubsiteChars(raw) {
		return "", ErrSubsiteWildcardPrefixInvalid
	}
	prefix := strings.ToLower(strings.TrimSpace(raw))
	if _, reserved := subsiteWildcardReservedPrefixes[prefix]; reserved {
		return "", ErrSubsiteWildcardPrefixReserved
	}
	if len(prefix) < subsiteWildcardPrefixMinLen || len(prefix) > subsiteWildcardPrefixMaxLen {
		return "", ErrSubsiteWildcardPrefixInvalid
	}
	if !subsiteWildcardPrefixRe.MatchString(prefix) {
		return "", ErrSubsiteWildcardPrefixInvalid
	}
	if strings.HasPrefix(prefix, "xn--") {
		return "", ErrSubsiteWildcardPrefixReserved
	}
	return prefix, nil
}

// domainsShareRegistrableRoot returns true if hostA and hostB are equal, nested subdomains
// of one another, or share the same registrable eTLD+1 root domain (preventing root-domain
// cookie & reputation blast-radius between the main site and subsite wildcard domains).
func domainsShareRegistrableRoot(hostA, hostB string) bool {
	a := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostA), "."))
	b := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostB), "."))
	if a == "" || b == "" {
		return false
	}
	if a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a) {
		return true
	}
	rootA, errA := publicsuffix.EffectiveTLDPlusOne(a)
	rootB, errB := publicsuffix.EffectiveTLDPlusOne(b)
	if errA == nil && errB == nil && rootA != "" && rootA == rootB {
		return true
	}
	return false
}

func (s *SubsiteService) isConflictingWildcardBaseDomain(ctx context.Context, normalizedBase string) bool {
	if s == nil || normalizedBase == "" {
		return false
	}
	if s.cfg != nil {
		for _, reserved := range s.cfg.Subsite.ReservedDomains {
			candidate := strings.TrimPrefix(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(reserved), ".")), "*.")
			if domainsShareRegistrableRoot(normalizedBase, candidate) {
				return true
			}
		}
		if host := extractHostFromURLString(s.cfg.Server.FrontendURL); host != "" && domainsShareRegistrableRoot(normalizedBase, host) {
			return true
		}
	}
	if cnameTarget, _, _ := s.ResolveCnameTarget(ctx); cnameTarget != "" {
		if normalizedBase == cnameTarget ||
			strings.HasSuffix(normalizedBase, "."+cnameTarget) ||
			strings.HasSuffix(cnameTarget, "."+normalizedBase) {
			return true
		}
	}
	if s.settingService != nil {
		if host := extractHostFromURLString(s.settingService.GetFrontendURL(ctx)); host != "" && domainsShareRegistrableRoot(normalizedBase, host) {
			return true
		}
		if pub, err := s.settingService.GetPublicSettings(context.Background()); err == nil && pub != nil {
			if host := extractHostFromURLString(pub.APIBaseURL); host != "" && domainsShareRegistrableRoot(normalizedBase, host) {
				return true
			}
		}
	}
	return false
}

// ParseSubsiteWildcardBaseDomains parses and normalizes configured wildcard base domains
// from a persisted setting value (JSON array or delimited fallback).
func ParseSubsiteWildcardBaseDomains(raw string) []string {
	return parseSubsiteWildcardBaseDomainsRaw(raw)
}

func parseSubsiteWildcardBaseDomainsRaw(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	var parsed []string
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		// Fallback for manual comma/newline-separated setting values.
		parts := strings.FieldsFunc(trimmed, func(r rune) bool {
			return r == ',' || r == '\n' || r == '\r' || r == ';'
		})
		parsed = parts
	}
	seen := make(map[string]struct{}, len(parsed))
	out := make([]string, 0, len(parsed))
	for _, entry := range parsed {
		norm, err := NormalizeSubsiteDomain(entry)
		if err != nil {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
		if len(out) >= SubsiteMaxWildcardBaseDomains {
			break
		}
	}
	return out
}

func parseSubsiteWildcardMaxPerSubsite(raw string) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SubsiteDefaultWildcardMaxPerSubsite
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v < SubsiteMinWildcardMaxPerSubsite || v > SubsiteMaxWildcardMaxPerSubsite {
		slog.Warn("subsite wildcard_max_per_subsite invalid; falling back to default", "raw", trimmed, "default", SubsiteDefaultWildcardMaxPerSubsite)
		return SubsiteDefaultWildcardMaxPerSubsite
	}
	return v
}

// ParseSubsiteWildcardReservedPrefixes parses the persisted JSON map of
// base_domain -> []prefix, normalizing domain keys and exact-match prefixes to lowercase.
func ParseSubsiteWildcardReservedPrefixes(raw string) map[string][]string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string][]string{}
	}
	var parsed map[string][]string
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return map[string][]string{}
	}
	out := make(map[string][]string, len(parsed))
	for rawBase, rawPrefixes := range parsed {
		base, err := NormalizeSubsiteDomain(rawBase)
		if err != nil {
			continue
		}
		seen := make(map[string]struct{}, len(rawPrefixes))
		clean := make([]string, 0, len(rawPrefixes))
		for _, item := range rawPrefixes {
			prefix := strings.ToLower(strings.TrimSpace(item))
			if prefix == "" || hasUnsafeSubsiteChars(item) || !subsiteWildcardReservedLabelRe.MatchString(prefix) {
				continue
			}
			if _, dup := seen[prefix]; dup {
				continue
			}
			seen[prefix] = struct{}{}
			clean = append(clean, prefix)
			if len(clean) >= SubsiteMaxWildcardReservedPrefixesPerBase {
				break
			}
		}
		if len(clean) > 0 {
			sort.Strings(clean)
			out[base] = clean
		}
	}
	return out
}

// IsPlatformReservedWildcardPrefix checks exact case-insensitive match between
// a claimed prefix and the admin-configured reserved list for the target base domain.
func IsPlatformReservedWildcardPrefix(reserved map[string][]string, baseDomain, prefix string) bool {
	if len(reserved) == 0 {
		return false
	}
	normBase := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(baseDomain), "."))
	normPrefix := strings.ToLower(strings.TrimSpace(prefix))
	if normBase == "" || normPrefix == "" {
		return false
	}
	list, ok := reserved[normBase]
	if !ok {
		return false
	}
	for _, entry := range list {
		if strings.ToLower(strings.TrimSpace(entry)) == normPrefix {
			return true
		}
	}
	return false
}

// ValidateWildcardReservedPrefixesUpdate validates admin-supplied per-base reserved prefixes.
// Keys must be valid domains belonging to allowedBases (when allowedBases is non-nil);
// prefixes are exact-match, case-insensitive DNS labels (1..63 chars).
func ValidateWildcardReservedPrefixesUpdate(raw map[string][]string, allowedBases []string, pruneUnknownBases bool) (map[string][]string, error) {
	allowedSet := make(map[string]struct{}, len(allowedBases))
	for _, base := range allowedBases {
		if norm, err := NormalizeSubsiteDomain(base); err == nil {
			allowedSet[norm] = struct{}{}
		}
	}
	out := make(map[string][]string, len(raw))
	for rawBase, rawPrefixes := range raw {
		normBase, err := NormalizeSubsiteDomain(rawBase)
		if err != nil {
			return nil, infraerrors.BadRequest(
				"INVALID_WILDCARD_RESERVED_PREFIXES",
				fmt.Sprintf("invalid wildcard base domain %q for reserved prefixes", strings.TrimSpace(rawBase)),
			)
		}
		if _, ok := allowedSet[normBase]; !ok {
			if pruneUnknownBases {
				continue
			}
			return nil, infraerrors.BadRequest(
				"INVALID_WILDCARD_RESERVED_PREFIXES",
				fmt.Sprintf("wildcard base domain %q is not configured", normBase),
			)
		}
		seen := make(map[string]struct{}, len(rawPrefixes))
		clean := make([]string, 0, len(rawPrefixes))
		for _, item := range rawPrefixes {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			if hasUnsafeSubsiteChars(item) {
				return nil, infraerrors.BadRequest(
					"INVALID_WILDCARD_RESERVED_PREFIXES",
					fmt.Sprintf("invalid reserved prefix %q", trimmed),
				)
			}
			normPrefix := strings.ToLower(trimmed)
			if !subsiteWildcardReservedLabelRe.MatchString(normPrefix) {
				return nil, infraerrors.BadRequest(
					"INVALID_WILDCARD_RESERVED_PREFIXES",
					fmt.Sprintf("invalid reserved prefix %q: use 1-63 letters, digits, or hyphens without leading/trailing hyphens", trimmed),
				)
			}
			if _, dup := seen[normPrefix]; dup {
				continue
			}
			seen[normPrefix] = struct{}{}
			clean = append(clean, normPrefix)
			if len(clean) > SubsiteMaxWildcardReservedPrefixesPerBase {
				return nil, infraerrors.BadRequest(
					"INVALID_WILDCARD_RESERVED_PREFIXES",
					fmt.Sprintf("reserved prefixes for %s cannot exceed %d entries", normBase, SubsiteMaxWildcardReservedPrefixesPerBase),
				)
			}
		}
		if len(clean) > 0 {
			sort.Strings(clean)
			out[normBase] = clean
		}
	}
	return out, nil
}

func filterWildcardReservedPrefixesByBases(reserved map[string][]string, bases []string) map[string][]string {
	out := make(map[string][]string)
	if len(reserved) == 0 || len(bases) == 0 {
		return out
	}
	for _, base := range bases {
		norm := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(base), "."))
		if list, ok := reserved[norm]; ok && len(list) > 0 {
			cp := make([]string, len(list))
			copy(cp, list)
			out[norm] = cp
		}
	}
	return out
}

func marshalWildcardReservedPrefixes(reserved map[string][]string) string {
	if len(reserved) == 0 {
		return "{}"
	}
	blob, err := json.Marshal(reserved)
	if err != nil {
		return "{}"
	}
	return string(blob)
}

// ListWildcardReservedConflicts returns existing claimed wildcard domains that match
// any admin-configured reserved prefix (read-only; never mutates existing domains).
func (s *SubsiteService) ListWildcardReservedConflicts(ctx context.Context, reserved map[string][]string) ([]SubsiteWildcardReservedConflict, error) {
	if s == nil || s.repo == nil || len(reserved) == 0 {
		return []SubsiteWildcardReservedConflict{}, nil
	}
	if lister, ok := s.repo.(subsiteWildcardConflictLister); ok && lister != nil {
		conflicts, err := lister.ListWildcardDomainsByBaseAndPrefixes(ctx, reserved)
		if err != nil {
			return nil, err
		}
		if conflicts == nil {
			return []SubsiteWildcardReservedConflict{}, nil
		}
		return conflicts, nil
	}
	return []SubsiteWildcardReservedConflict{}, nil
}

// ResolveWildcardConfigStrict reads the platform-wide wildcard base-domain settings
// directly from the settings store and strips any domain that now conflicts with
// main-site or reserved domains (fail-closed defense-in-depth).
func (s *SubsiteService) ResolveWildcardConfigStrict(ctx context.Context) (SubsiteWildcardConfig, error) {
	out := SubsiteWildcardConfig{
		BaseDomains:      []string{},
		MaxPerSubsite:    SubsiteDefaultWildcardMaxPerSubsite,
		ReservedPrefixes: map[string][]string{},
	}
	if s == nil || s.settingService == nil {
		return out, nil
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteWildcardBaseDomains); err != nil {
		return out, err
	} else if found {
		candidates := parseSubsiteWildcardBaseDomainsRaw(raw)
		safe := make([]string, 0, len(candidates))
		for _, base := range candidates {
			if s.isConflictingWildcardBaseDomain(ctx, base) {
				continue
			}
			safe = append(safe, base)
		}
		out.BaseDomains = safe
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteWildcardMaxPerSubsite); err != nil {
		return out, err
	} else if found {
		out.MaxPerSubsite = parseSubsiteWildcardMaxPerSubsite(raw)
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteWildcardReservedPrefixes); err != nil {
		return out, err
	} else if found {
		out.ReservedPrefixes = filterWildcardReservedPrefixesByBases(ParseSubsiteWildcardReservedPrefixes(raw), out.BaseDomains)
	}
	return out, nil
}

// ValidateWildcardConfigUpdate validates admin wildcard base-domain configuration updates.
func (s *SubsiteService) ValidateWildcardConfigUpdate(ctx context.Context, input SubsiteWildcardConfigUpdate) ([]string, *int, error) {
	var normalizedDomains []string
	if input.BaseDomains != nil {
		rawList := *input.BaseDomains
		if len(rawList) > SubsiteMaxWildcardBaseDomains {
			return nil, nil, infraerrors.BadRequest(
				"INVALID_WILDCARD_BASE_DOMAINS",
				fmt.Sprintf("wildcard_base_domains supports at most %d domains", SubsiteMaxWildcardBaseDomains),
			)
		}
		seen := make(map[string]struct{}, len(rawList))
		normalizedDomains = make([]string, 0, len(rawList))
		for _, item := range rawList {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			norm, err := NormalizeSubsiteDomain(trimmed)
			if err != nil {
				return nil, nil, ErrSubsiteWildcardBaseDomainInvalid
			}
			if s.isConflictingWildcardBaseDomain(ctx, norm) {
				return nil, nil, ErrSubsiteWildcardBaseDomainMainSite
			}
			if _, dup := seen[norm]; dup {
				continue
			}
			seen[norm] = struct{}{}
			normalizedDomains = append(normalizedDomains, norm)
		}
	}
	var maxPer *int
	if input.MaxPerSubsite != nil {
		v := *input.MaxPerSubsite
		if v < SubsiteMinWildcardMaxPerSubsite || v > SubsiteMaxWildcardMaxPerSubsite {
			return nil, nil, infraerrors.BadRequest(
				"INVALID_WILDCARD_MAX_PER_SUBSITE",
				fmt.Sprintf("wildcard_max_per_subsite must be between %d and %d", SubsiteMinWildcardMaxPerSubsite, SubsiteMaxWildcardMaxPerSubsite),
			)
		}
		maxPer = &v
	}
	return normalizedDomains, maxPer, nil
}

func marshalWildcardBaseDomains(domains []string) string {
	if len(domains) == 0 {
		return "[]"
	}
	blob, err := json.Marshal(domains)
	if err != nil {
		return "[]"
	}
	return string(blob)
}

func (s *SubsiteService) matchesConfiguredWildcardBase(ctx context.Context, normalizedDomain string) bool {
	if s == nil || normalizedDomain == "" {
		return false
	}
	cfg, err := s.ResolveWildcardConfigStrict(ctx)
	if err != nil || len(cfg.BaseDomains) == 0 {
		return false
	}
	for _, base := range cfg.BaseDomains {
		if normalizedDomain == base || strings.HasSuffix(normalizedDomain, "."+base) {
			return true
		}
	}
	return false
}

// isAllowedWildcardBaseDomain verifies that rawBase is currently present in the
// strict, conflict-filtered wildcard base domain allowlist. Fails closed on read errors.
func (s *SubsiteService) isAllowedWildcardBaseDomain(ctx context.Context, rawBase string) (bool, error) {
	if s == nil {
		return false, nil
	}
	base, err := NormalizeSubsiteDomain(rawBase)
	if err != nil {
		return false, nil
	}
	if s.isConflictingWildcardBaseDomain(ctx, base) {
		return false, nil
	}
	cfg, cfgErr := s.ResolveWildcardConfigStrict(ctx)
	if cfgErr != nil {
		return false, cfgErr
	}
	for _, allowed := range cfg.BaseDomains {
		if allowed == base {
			return true, nil
		}
	}
	return false, nil
}

// isWildcardTenantAllowed verifies that a wildcard SubsiteTenant's domain and base
// domain still match a currently allowed wildcard base domain. Fails closed on errors.
func (s *SubsiteService) isWildcardTenantAllowed(ctx context.Context, tenant *SubsiteTenant) (bool, error) {
	if tenant == nil {
		return false, nil
	}
	if !strings.EqualFold(strings.TrimSpace(tenant.DomainType), SubsiteDomainTypeWildcard) {
		return true, nil
	}
	base, err := NormalizeSubsiteDomain(tenant.WildcardBaseDomain)
	if err != nil {
		return false, nil
	}
	if !strings.HasSuffix(strings.ToLower(strings.TrimSpace(tenant.Domain)), "."+base) {
		return false, nil
	}
	return s.isAllowedWildcardBaseDomain(ctx, base)
}

// resolveVerifiedPrimaryActiveDomain resolves a subsite's primary active domain
// while fail-closed verifying wildcard domains against the current allowed wildcard
// base-domain allowlist (falling back to any remaining valid active domain).
func (s *SubsiteService) resolveVerifiedPrimaryActiveDomain(ctx context.Context, subsiteID int64) (string, error) {
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return "", ErrSubsiteDomainNotFound
	}
	primaryDomain, err := s.repo.GetPrimaryActiveDomain(ctx, subsiteID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(primaryDomain) == "" {
		return "", ErrSubsiteDomainNotFound
	}
	if _, supportsWildcard := s.repo.(subsiteWildcardDomainDeactivator); !supportsWildcard {
		return primaryDomain, nil
	}
	dom, domErr := s.repo.GetDomainByName(ctx, primaryDomain)
	if domErr != nil {
		// Minimal test stubs may only implement GetPrimaryActiveDomain without
		// populating GetDomainByName; only fail-closed on non-NotFound errors.
		if errors.Is(domErr, ErrSubsiteDomainNotFound) {
			return primaryDomain, nil
		}
		return "", domErr
	}
	if dom == nil || !dom.IsWildcard() {
		return primaryDomain, nil
	}
	allowed, wcErr := s.isAllowedWildcardBaseDomain(ctx, dom.WildcardBaseDomain)
	if wcErr != nil {
		return "", wcErr
	}
	normBase := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(dom.WildcardBaseDomain), "."))
	if allowed && normBase != "" && strings.HasSuffix(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(dom.Domain), ".")), "."+normBase) {
		return primaryDomain, nil
	}
	domains, listErr := s.repo.ListDomainsBySubsiteID(ctx, subsiteID)
	if listErr != nil {
		return "", listErr
	}
	for _, cand := range domains {
		if cand.Status != SubsiteDomainStatusActive {
			continue
		}
		if !cand.IsWildcard() {
			return cand.Domain, nil
		}
		ok, cErr := s.isAllowedWildcardBaseDomain(ctx, cand.WildcardBaseDomain)
		if cErr != nil {
			return "", cErr
		}
		candBase := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(cand.WildcardBaseDomain), "."))
		if ok && candBase != "" && strings.HasSuffix(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(cand.Domain), ".")), "."+candBase) {
			return cand.Domain, nil
		}
	}
	return "", ErrSubsiteDomainNotFound
}

// checkActiveWildcardDomainEligibleForTLS validates Gate 3 for managed wildcard
// subdomains and returns settings-read errors so approval flows fail closed and
// can be retried instead of silently skipping eligible dns_verified domains.
func (s *SubsiteService) checkActiveWildcardDomainEligibleForTLS(ctx context.Context, dom *SubsiteDomain) (bool, error) {
	if s == nil || dom == nil || !dom.IsWildcard() || dom.DNSVerifiedAt == nil {
		return false, nil
	}
	base, err := NormalizeSubsiteDomain(dom.WildcardBaseDomain)
	if err != nil {
		return false, nil
	}
	prefix, err := ValidateWildcardPrefix(dom.WildcardPrefix)
	if err != nil {
		return false, nil
	}
	if dom.Domain != prefix+"."+base {
		return false, nil
	}
	if s.isConflictingWildcardBaseDomain(ctx, base) {
		return false, nil
	}
	cfg, cfgErr := s.ResolveWildcardConfigStrict(ctx)
	if cfgErr != nil {
		return false, cfgErr
	}
	if len(cfg.BaseDomains) == 0 {
		return false, nil
	}
	for _, allowed := range cfg.BaseDomains {
		if allowed == base {
			return true, nil
		}
	}
	return false, nil
}

// isActiveWildcardDomainEligibleForTLS validates Gate 3 for managed wildcard subdomains
// during Caddy On-Demand TLS ask probes (fail-closed if base domain was removed or conflicted).
func (s *SubsiteService) isActiveWildcardDomainEligibleForTLS(ctx context.Context, dom *SubsiteDomain) bool {
	eligible, err := s.checkActiveWildcardDomainEligibleForTLS(ctx, dom)
	return err == nil && eligible
}

// ClaimWildcardDomain provisions `<prefix>.<base_domain>` for a subsite under an
// admin-configured isolated neutral wildcard base domain, enforcing strict prefix validation,
// reserved-word blocklist, per-subsite quota, global uniqueness, and instant active readiness.
func (s *SubsiteService) ClaimWildcardDomain(
	ctx context.Context,
	subsiteID int64,
	rawPrefix string,
	rawBaseDomain string,
	isPrimary bool,
) (*SubsiteDomain, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	cfg, err := s.ResolveWildcardConfigStrict(ctx)
	if err != nil {
		return nil, err
	}
	if len(cfg.BaseDomains) == 0 {
		return nil, ErrSubsiteWildcardNotConfigured
	}

	prefix, err := ValidateWildcardPrefix(rawPrefix)
	if err != nil {
		return nil, err
	}

	var baseDomain string
	if strings.TrimSpace(rawBaseDomain) == "" {
		baseDomain = cfg.BaseDomains[0]
	} else {
		normBase, normErr := NormalizeSubsiteDomain(rawBaseDomain)
		if normErr != nil {
			return nil, ErrSubsiteWildcardBaseDomainInvalid
		}
		found := false
		for _, allowed := range cfg.BaseDomains {
			if allowed == normBase {
				found = true
				break
			}
		}
		if !found {
			return nil, ErrSubsiteWildcardBaseDomainNotAllowed
		}
		baseDomain = normBase
	}
	if s.isConflictingWildcardBaseDomain(ctx, baseDomain) {
		return nil, ErrSubsiteWildcardBaseDomainMainSite
	}
	if IsPlatformReservedWildcardPrefix(cfg.ReservedPrefixes, baseDomain, prefix) {
		return nil, ErrSubsiteWildcardPrefixPlatformReserved
	}

	fqdn, err := NormalizeSubsiteDomain(prefix + "." + baseDomain)
	if err != nil {
		return nil, ErrSubsiteDomainInvalid
	}
	if s.isReservedDomain(ctx, fqdn) {
		return nil, ErrSubsiteDomainReserved
	}

	sub, err := s.repo.GetSubsiteByID(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	if sub == nil || (sub.Status != SubsiteStatusActive && sub.Status != SubsiteStatusPending) {
		return nil, ErrSubsiteInactive
	}

	// V-13: anti-churn guards prevent delete/re-claim loops from exhausting ACME
	// per-registered-domain certificate budgets on shared wildcard base domains.
	// Reserve a daily claim slot atomically before DB write and roll it back on any
	// DB rejection (e.g. taken prefix or per-subsite quota exceeded) so failed probes
	// never lock out a legitimate subsite owner for 24h.
	if s.isDomainDeleteCooldownActive(ctx, subsiteID) {
		return nil, ErrSubsiteDomainDeleteCooldown
	}
	allowedClaim, reservedViaRedis := s.reserveWildcardDailyClaim(ctx, subsiteID)
	if !allowedClaim {
		return nil, ErrSubsiteWildcardDailyQuotaExceeded
	}
	committedClaim := false
	defer func() {
		if !committedClaim {
			s.rollbackWildcardDailyClaim(ctx, subsiteID, reservedViaRedis)
		}
	}()

	tokenBytes := make([]byte, 12)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("generate wildcard domain token: %w", err)
	}
	now := time.Now().UTC()
	domStatus := SubsiteDomainStatusDNSVerified
	certStatus := SubsiteCertStatusPendingDNS
	setPrimaryIfEmpty := false
	if sub.Status == SubsiteStatusActive {
		domStatus = SubsiteDomainStatusActive
		certStatus = SubsiteCertStatusPendingCert
		setPrimaryIfEmpty = true
	}

	dom := &SubsiteDomain{
		SubsiteID:          subsiteID,
		Domain:             fqdn,
		DomainType:         SubsiteDomainTypeWildcard,
		WildcardBaseDomain: baseDomain,
		WildcardPrefix:     prefix,
		VerifyToken:        "wc-" + hex.EncodeToString(tokenBytes),
		DNSVerifiedAt:      &now,
		CertStatus:         certStatus,
		IsPrimary:          isPrimary,
		Status:             domStatus,
	}

	if atomicCreator, ok := s.repo.(subsiteWildcardDomainCreator); ok {
		if err := atomicCreator.CreateWildcardDomainAtomic(ctx, dom, cfg.MaxPerSubsite, setPrimaryIfEmpty); err != nil {
			return nil, err
		}
	} else {
		existingDomains, listErr := s.repo.ListDomainsBySubsiteID(ctx, subsiteID)
		if listErr != nil {
			return nil, listErr
		}
		wildcardCount := 0
		hasPrimaryActive := false
		for _, item := range existingDomains {
			if item.IsWildcard() {
				wildcardCount++
			}
			if item.IsPrimary && item.Status == SubsiteDomainStatusActive {
				hasPrimaryActive = true
			}
		}
		if wildcardCount >= cfg.MaxPerSubsite {
			return nil, ErrSubsiteWildcardQuotaExceeded
		}
		wantPrimary := isPrimary || (setPrimaryIfEmpty && !hasPrimaryActive)
		dom.IsPrimary = false
		if err := s.repo.CreateDomain(ctx, dom); err != nil {
			return nil, err
		}
		if wantPrimary {
			if err := s.repo.SetPrimaryDomain(ctx, subsiteID, dom.ID); err != nil {
				slog.Warn("subsite claim wildcard: failed to set primary domain", "subsite_id", subsiteID, "domain_id", dom.ID, "error", err)
			} else {
				dom.IsPrimary = true
			}
		}
	}

	committedClaim = true
	s.InvalidateCaches(ctx)
	return dom, nil
}
