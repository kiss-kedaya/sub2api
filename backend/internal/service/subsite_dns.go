package service

import (
	"context"
	"net"
	"strings"
	"time"
)

const (
	// SubsiteDNSVerifyTXTPrefix is the DNS TXT record prefix checked to verify
	// domain ownership before issuing On-Demand TLS certificates.
	SubsiteDNSVerifyTXTPrefix = "_kedaya-verify."
	subsiteDNSLookupTimeout   = 5 * time.Second
)

// SubsiteDNSResolver abstracts DNS TXT / CNAME lookups so ownership verification
// can be tested deterministically without external network calls.
type SubsiteDNSResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
}

type defaultSubsiteDNSResolver struct {
	resolver *net.Resolver
}

// NewDefaultSubsiteDNSResolver returns the standard net.DefaultResolver wrapper.
func NewDefaultSubsiteDNSResolver() SubsiteDNSResolver {
	return &defaultSubsiteDNSResolver{resolver: net.DefaultResolver}
}

func ensureAbsoluteDNSName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.HasSuffix(trimmed, ".") {
		return trimmed
	}
	return trimmed + "."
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

// VerifySubsiteDomainDNS verifies domain ownership strictly via a TXT record at
// _kedaya-verify.<domain>. containing expectedToken (or "kedaya-verify=<token>").
// Always queries an absolute FQDN (with trailing dot) so Go's resolver never
// applies /etc/resolv.conf search suffixes, and never accepts a stale shared
// CNAME record alone as ownership proof.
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
	if txtErr != nil {
		return "", false, txtErr
	}
	prefixed := "kedaya-verify=" + token
	for _, rec := range records {
		val := strings.TrimSpace(rec)
		if val == token || val == prefixed {
			return "txt", true, nil
		}
	}

	return "", false, nil
}
