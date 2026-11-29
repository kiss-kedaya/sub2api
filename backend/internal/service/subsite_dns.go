package service

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	// SubsiteDNSVerifyTXTPrefix is the DNS TXT record prefix checked to verify
	// domain ownership before issuing On-Demand TLS certificates.
	SubsiteDNSVerifyTXTPrefix    = "_kedaya-verify."
	subsiteDNSLookupTimeout      = 5 * time.Second
	subsiteDNSFallbackTimeout    = 3 * time.Second
	subsiteDNSFallbackDialWindow = 2 * time.Second
)

// subsiteFallbackDNSServers are well-known public anycast resolvers queried only
// when the host's default recursive resolver misses or serves stale NXDOMAIN /
// single-TXT RRset cache (e.g. DNSPod / Alibaba DNS propagation vs ISP cache).
var subsiteFallbackDNSServers = []string{
	"119.29.29.29:53",
	"223.5.5.5:53",
	"1.1.1.1:53",
	"8.8.8.8:53",
}

// SubsiteDNSResolver abstracts DNS TXT / CNAME lookups so ownership verification
// can be tested deterministically without external network calls.
type SubsiteDNSResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
}

type subsiteFallbackDNSResolver interface {
	LookupTXTFallback(ctx context.Context, name string) ([]string, error)
	LookupCNAMEFallback(ctx context.Context, host string) ([]string, error)
}

type defaultSubsiteDNSResolver struct {
	resolver        *net.Resolver
	fallbackServers []string
}

// NewDefaultSubsiteDNSResolver returns the standard net.DefaultResolver wrapper
// with public-resolver fallback for stale recursive DNS cache resilience.
func NewDefaultSubsiteDNSResolver() SubsiteDNSResolver {
	return &defaultSubsiteDNSResolver{
		resolver:        net.DefaultResolver,
		fallbackServers: subsiteFallbackDNSServers,
	}
}

func ensureAbsoluteDNSName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.HasSuffix(trimmed, ".") {
		return trimmed
	}
	return trimmed + "."
}

func newSubsiteDirectDNSResolver(serverAddr string) *net.Resolver {
	dialer := &net.Dialer{Timeout: subsiteDNSFallbackDialWindow}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, serverAddr)
		},
	}
}

func (r *defaultSubsiteDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	fqdn := ensureAbsoluteDNSName(name)
	if r == nil || r.resolver == nil {
		return net.DefaultResolver.LookupTXT(ctx, fqdn)
	}
	return r.resolver.LookupTXT(ctx, fqdn)
}

func (r *defaultSubsiteDNSResolver) LookupCNAME(ctx context.Context, host string) (string, error) {
	fqdn := ensureAbsoluteDNSName(host)
	if r == nil || r.resolver == nil {
		return net.DefaultResolver.LookupCNAME(ctx, fqdn)
	}
	return r.resolver.LookupCNAME(ctx, fqdn)
}

func (r *defaultSubsiteDNSResolver) LookupTXTFallback(ctx context.Context, name string) ([]string, error) {
	if r == nil || len(r.fallbackServers) == 0 {
		return nil, nil
	}
	fqdn := ensureAbsoluteDNSName(name)
	fallbackCtx, cancel := context.WithTimeout(ctx, subsiteDNSFallbackTimeout)
	defer cancel()

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		merged   []string
		seen     = make(map[string]struct{})
		firstErr error
	)
	for _, srv := range r.fallbackServers {
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			recs, err := newSubsiteDirectDNSResolver(addr).LookupTXT(fallbackCtx, fqdn)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			for _, rec := range recs {
				if _, dup := seen[rec]; dup {
					continue
				}
				seen[rec] = struct{}{}
				merged = append(merged, rec)
			}
		}(srv)
	}
	wg.Wait()
	if len(merged) > 0 {
		return merged, nil
	}
	return nil, firstErr
}

func (r *defaultSubsiteDNSResolver) LookupCNAMEFallback(ctx context.Context, host string) ([]string, error) {
	if r == nil || len(r.fallbackServers) == 0 {
		return nil, nil
	}
	fqdn := ensureAbsoluteDNSName(host)
	fallbackCtx, cancel := context.WithTimeout(ctx, subsiteDNSFallbackTimeout)
	defer cancel()

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		merged   []string
		seen     = make(map[string]struct{})
		firstErr error
	)
	for _, srv := range r.fallbackServers {
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			cname, err := newSubsiteDirectDNSResolver(addr).LookupCNAME(fallbackCtx, fqdn)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			cname = strings.TrimSpace(cname)
			if cname == "" {
				return
			}
			if _, dup := seen[cname]; dup {
				return
			}
			seen[cname] = struct{}{}
			merged = append(merged, cname)
		}(srv)
	}
	wg.Wait()
	if len(merged) > 0 {
		return merged, nil
	}
	return nil, firstErr
}

func trimSubsiteTXTQuotes(s string) string {
	s = strings.TrimSpace(s)
	for len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') || (first == '\'' && last == '\'') || (first == '`' && last == '`') {
			s = strings.TrimSpace(s[1 : len(s)-1])
			continue
		}
		break
	}
	return s
}

func matchSubsiteVerifyTXTToken(rawCandidate, token string) bool {
	val := trimSubsiteTXTQuotes(rawCandidate)
	if val == "" {
		return false
	}
	if val == token {
		return true
	}
	const prefix = "kedaya-verify="
	if len(val) > len(prefix) && strings.EqualFold(val[:len(prefix)], prefix) {
		return trimSubsiteTXTQuotes(val[len(prefix):]) == token
	}
	return false
}

// matchSubsiteVerifyTXTRecord checks a single TXT RR string against expectedToken,
// tolerating surrounding quotes and multiple space/semicolon/comma/newline-delimited
// verification entries inside one record alongside multiple separate TXT records.
func matchSubsiteVerifyTXTRecord(record, token string) bool {
	trimmed := trimSubsiteTXTQuotes(record)
	if matchSubsiteVerifyTXTToken(trimmed, token) {
		return true
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool {
		switch r {
		case ' ', '\t', '\r', '\n', ';', ',':
			return true
		default:
			return false
		}
	})
	for _, part := range parts {
		if matchSubsiteVerifyTXTToken(part, token) {
			return true
		}
	}
	return false
}

func recordsContainSubsiteVerifyToken(records []string, token string) bool {
	for _, rec := range records {
		if matchSubsiteVerifyTXTRecord(rec, token) {
			return true
		}
	}
	return false
}

// VerifySubsiteDomainDNS verifies domain ownership strictly via a TXT record at
// _kedaya-verify.<domain>. containing expectedToken (or "kedaya-verify=<token>").
// Always queries an absolute FQDN (with trailing dot) so Go's resolver never
// applies /etc/resolv.conf search suffixes, tolerates multiple TXT records and
// quoted/delimited values, falls back to public DNS resolvers on stale local
// cache misses, and never accepts a stale shared CNAME record alone as proof.
func VerifySubsiteDomainDNS(
	ctx context.Context,
	resolver SubsiteDNSResolver,
	domain string,
	expectedToken string,
	expectedCnameTarget string,
) (method string, verified bool, err error) {
	_ = expectedCnameTarget
	normalizedDomain, normErr := NormalizeSubsiteDomain(domain)
	if normErr != nil {
		return "", false, normErr
	}
	if resolver == nil {
		resolver = NewDefaultSubsiteDNSResolver()
	}

	lookupCtx, cancel := context.WithTimeout(ctx, subsiteDNSLookupTimeout)
	defer cancel()

	token := strings.TrimSpace(expectedToken)
	if token == "" {
		return "", false, nil
	}

	txtHost := ensureAbsoluteDNSName(SubsiteDNSVerifyTXTPrefix + normalizedDomain)
	records, txtErr := resolver.LookupTXT(lookupCtx, txtHost)
	if txtErr == nil && recordsContainSubsiteVerifyToken(records, token) {
		return "txt", true, nil
	}

	// If the host's default resolver returned NXDOMAIN or a stale single-TXT RRset
	// (e.g. user added a second TXT record while ISP/systemd-resolved cached the old
	// RRset), query public anycast DNS resolvers before failing verification.
	if fallback, ok := resolver.(subsiteFallbackDNSResolver); ok {
		if fbRecords, fbErr := fallback.LookupTXTFallback(ctx, txtHost); fbErr == nil {
			if recordsContainSubsiteVerifyToken(fbRecords, token) {
				return "txt", true, nil
			}
			// Fallback succeeded cleanly (no network error), so return unverified nil err.
			return "", false, nil
		}
	}

	if txtErr != nil {
		return "", false, txtErr
	}
	return "", false, nil
}
