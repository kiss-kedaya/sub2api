package email

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// ErrEmailRecipientUnroutable is returned when a recipient email domain cannot
// legally or technically receive external mail (RFC 2606/6761 reserved domains,
// RFC 7505 Null MX, NXDOMAIN / missing MX, or MX pointing exclusively to the
// platform's own outbound-only SMTP relay hosts).
//
// Rejecting these recipients before dialing Cloudflare Email Sending or SMTP
// prevents 48-hour transport_none / upstream_null_mx bounce storms that degrade
// sender reputation.
var ErrEmailRecipientUnroutable = errors.New("recipient email domain cannot receive mail")

const (
	recipientMXLookupTimeout = 2 * time.Second
	recipientMXPositiveTTL   = 10 * time.Minute
	recipientMXNegativeTTL   = 5 * time.Minute
	recipientMXCacheMaxSize  = 8192
)

type recipientMXLookupFunc func(ctx context.Context, domain string) ([]*net.MX, error)

type recipientMXCacheEntry struct {
	hosts     []string // lowercased, trailing-dot stripped MX hosts (empty if Null MX or missing)
	routable  bool
	reason    string
	expiresAt time.Time
}

var (
	recipientMXLookupMu       sync.RWMutex
	recipientMXLookupOverride recipientMXLookupFunc

	recipientMXCacheMu sync.RWMutex
	recipientMXCache   = make(map[string]recipientMXCacheEntry)
	recipientMXSF      singleflight.Group
)

// SetRecipientMXLookupForTest installs a deterministic MX lookup function for
// unit tests and clears the MX cache. Pass nil to restore net.DefaultResolver.
func SetRecipientMXLookupForTest(fn func(ctx context.Context, domain string) ([]*net.MX, error)) {
	recipientMXLookupMu.Lock()
	recipientMXLookupOverride = fn
	recipientMXLookupMu.Unlock()

	recipientMXCacheMu.Lock()
	clear(recipientMXCache)
	recipientMXCacheMu.Unlock()
}

func currentRecipientMXLookup() (recipientMXLookupFunc, bool) {
	recipientMXLookupMu.RLock()
	fn := recipientMXLookupOverride
	recipientMXLookupMu.RUnlock()
	if fn != nil {
		return fn, true
	}
	return net.DefaultResolver.LookupMX, false
}

func isCloudflareEmailBaseURLOverridden() bool {
	cloudflareEmailBaseURLMu.RLock()
	overridden := cloudflareEmailBaseURLOverride != ""
	cloudflareEmailBaseURLMu.RUnlock()
	return overridden
}

// shouldEnforceRecipientDeliverabilityGuard returns true in production (and
// whenever a test explicitly installs an MX lookup override), while letting
// local mock-server unit tests (which set SMTPAllowPrivateTargetsFlag or
// override the Cloudflare API base URL with @example.com fixtures) pass
// without touching live DNS.
func shouldEnforceRecipientDeliverabilityGuard() bool {
	if _, overridden := currentRecipientMXLookup(); overridden {
		return true
	}
	if SMTPAllowPrivateTargetsFlag.Load() || isCloudflareEmailBaseURLOverridden() {
		return false
	}
	return true
}

// IsUnroutableDeliverabilityDomain reports whether recipient uses a reserved
// synthetic/documentation/test domain (RFC 2606 / RFC 6761) that can never
// receive real external mail:
// localhost, localhost.localdomain, *.local, *.invalid, *.test, *.example,
// example.com, example.net, example.org (and subdomains), test.com (and subdomains).
func IsUnroutableDeliverabilityDomain(recipient string) bool {
	if IsUnroutableSyntheticEmailDomain(recipient) {
		return true
	}
	domain := extractNormalizedRecipientDomain(recipient)
	if domain == "" {
		return false
	}
	switch domain {
	case "example.com", "example.net", "example.org", "test.com", "localhost.localdomain":
		return true
	}
	return strings.HasSuffix(domain, ".example.com") ||
		strings.HasSuffix(domain, ".example.net") ||
		strings.HasSuffix(domain, ".example.org") ||
		strings.HasSuffix(domain, ".test.com")
}

func extractNormalizedRecipientDomain(recipient string) string {
	addr := strings.TrimSpace(recipient)
	if addr == "" {
		return ""
	}
	if parsed, err := mail.ParseAddress(addr); err == nil && strings.TrimSpace(parsed.Address) != "" {
		addr = strings.TrimSpace(parsed.Address)
	}
	at := strings.LastIndexByte(addr, '@')
	if at < 0 || at >= len(addr)-1 {
		return ""
	}
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(addr[at+1:]), "."))
}

// collectPlatformOutboundSMTPHosts collects normalized hostnames of configured
// platform SMTP relays (e.g. mail1.example, mail2.example). Sending mail to a
// recipient domain whose MX points exclusively to our own outbound-only SMTP
// relays (where inbound port 25 is closed) guarantees a transport_none bounce.
func collectPlatformOutboundSMTPHosts(snap *smtpPoolSnapshot) map[string]struct{} {
	if snap == nil {
		return nil
	}
	hosts := make(map[string]struct{}, len(snap.relays)+1)
	addHost := func(raw string) {
		h := strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), "."))
		if h == "" || h == cloudflareEmailAPIHost || net.ParseIP(h) != nil {
			return
		}
		hosts[h] = struct{}{}
	}
	if snap.primary != nil {
		addHost(snap.primary.Host)
	}
	for _, r := range snap.relays {
		if NormalizeEmailRelayProvider(r.Provider) == EmailRelayProviderSMTP {
			addHost(r.Host)
		}
	}
	if len(hosts) == 0 {
		return nil
	}
	return hosts
}

// CheckRecipientDeliverability validates that the recipient domain is not a
// reserved synthetic/test domain and advertises at least one usable external
// DNS MX record before handing the message to Cloudflare Email Sending or SMTP.
//
// Transient DNS errors (timeout, SERVFAIL, temporary) fail open so legitimate
// users are never blocked by resolver hiccups.
func CheckRecipientDeliverability(ctx context.Context, recipient string, ownRelayHosts map[string]struct{}) error {
	if !shouldEnforceRecipientDeliverabilityGuard() {
		return nil
	}
	domain := extractNormalizedRecipientDomain(recipient)
	if domain == "" {
		return nil
	}
	if IsUnroutableDeliverabilityDomain(domain) || IsUnroutableDeliverabilityDomain(recipient) {
		slog.Warn("email deliverability guard rejected reserved/synthetic recipient domain",
			"recipient_domain", domain,
			"recipient_hash", notificationEmailHash(recipient),
		)
		return fmt.Errorf("%w: reserved domain %s", ErrEmailRecipientUnroutable, domain)
	}

	entry, ok := lookupRecipientDomainMXCached(ctx, domain)
	if !ok {
		// Transient DNS error: fail open.
		return nil
	}
	if !entry.routable {
		slog.Warn("email deliverability guard rejected unroutable recipient domain",
			"recipient_domain", domain,
			"reason", entry.reason,
			"recipient_hash", notificationEmailHash(recipient),
		)
		return fmt.Errorf("%w: %s (%s)", ErrEmailRecipientUnroutable, domain, entry.reason)
	}
	if len(ownRelayHosts) > 0 && len(entry.hosts) > 0 && allMXHostsOwned(entry.hosts, ownRelayHosts) {
		slog.Warn("email deliverability guard rejected recipient domain routed solely to platform outbound-only relays",
			"recipient_domain", domain,
			"mx_hosts", strings.Join(entry.hosts, ","),
			"recipient_hash", notificationEmailHash(recipient),
		)
		return fmt.Errorf("%w: %s (self outbound-only relay MX)", ErrEmailRecipientUnroutable, domain)
	}
	return nil
}

func allMXHostsOwned(mxHosts []string, ownRelayHosts map[string]struct{}) bool {
	if len(mxHosts) == 0 || len(ownRelayHosts) == 0 {
		return false
	}
	for _, h := range mxHosts {
		if _, owned := ownRelayHosts[h]; !owned {
			return false
		}
	}
	return true
}

func lookupRecipientDomainMXCached(ctx context.Context, domain string) (recipientMXCacheEntry, bool) {
	now := time.Now()
	recipientMXCacheMu.RLock()
	cached, exists := recipientMXCache[domain]
	recipientMXCacheMu.RUnlock()
	if exists && now.Before(cached.expiresAt) {
		return cached, true
	}

	res, err, _ := recipientMXSF.Do(domain, func() (any, error) {
		now := time.Now()
		recipientMXCacheMu.RLock()
		cached, exists := recipientMXCache[domain]
		recipientMXCacheMu.RUnlock()
		if exists && now.Before(cached.expiresAt) {
			return cached, nil
		}

		lookupFn, _ := currentRecipientMXLookup()
		baseCtx := ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		lookupCtx, cancel := context.WithTimeout(baseCtx, recipientMXLookupTimeout)
		defer cancel()

		mxs, lookupErr := lookupFn(lookupCtx, domain)
		if lookupErr != nil {
			var dnsErr *net.DNSError
			if errors.As(lookupErr, &dnsErr) && dnsErr.IsNotFound {
				entry := recipientMXCacheEntry{
					routable:  false,
					reason:    "no_mx_record",
					expiresAt: time.Now().Add(recipientMXNegativeTTL),
				}
				storeRecipientMXCacheEntry(domain, entry)
				return entry, nil
			}
			// Transient error (timeout / SERVFAIL / temporary): fail open without caching.
			return recipientMXCacheEntry{}, lookupErr
		}

		validHosts := make([]string, 0, len(mxs))
		hasNullMX := false
		for _, mx := range mxs {
			if mx == nil {
				continue
			}
			rawHost := strings.TrimSpace(mx.Host)
			if rawHost == "" || rawHost == "." {
				hasNullMX = true
				continue
			}
			host := strings.ToLower(strings.TrimRight(rawHost, "."))
			if host == "" || host == "localhost" {
				continue
			}
			validHosts = append(validHosts, host)
		}

		if len(validHosts) == 0 {
			reason := "no_mx_record"
			if hasNullMX {
				reason = "null_mx"
			}
			entry := recipientMXCacheEntry{
				routable:  false,
				reason:    reason,
				expiresAt: time.Now().Add(recipientMXNegativeTTL),
			}
			storeRecipientMXCacheEntry(domain, entry)
			return entry, nil
		}

		entry := recipientMXCacheEntry{
			hosts:     validHosts,
			routable:  true,
			expiresAt: time.Now().Add(recipientMXPositiveTTL),
		}
		storeRecipientMXCacheEntry(domain, entry)
		return entry, nil
	})
	if err != nil {
		return recipientMXCacheEntry{}, false
	}
	entry, ok := res.(recipientMXCacheEntry)
	return entry, ok
}

func storeRecipientMXCacheEntry(domain string, entry recipientMXCacheEntry) {
	recipientMXCacheMu.Lock()
	defer recipientMXCacheMu.Unlock()
	if len(recipientMXCache) >= recipientMXCacheMaxSize {
		now := time.Now()
		for k, v := range recipientMXCache {
			if !now.Before(v.expiresAt) {
				delete(recipientMXCache, k)
			}
		}
		if len(recipientMXCache) >= recipientMXCacheMaxSize {
			clear(recipientMXCache)
		}
	}
	recipientMXCache[domain] = entry
}
