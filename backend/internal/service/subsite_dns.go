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

func (r *defaultSubsiteDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	if r == nil || r.resolver == nil {
		return net.DefaultResolver.LookupTXT(ctx, name)
	}
	return r.resolver.LookupTXT(ctx, name)
}

func (r *defaultSubsiteDNSResolver) LookupCNAME(ctx context.Context, host string) (string, error) {
	if r == nil || r.resolver == nil {
		return net.DefaultResolver.LookupCNAME(ctx, host)
	}
	return r.resolver.LookupCNAME(ctx, host)
}

// VerifySubsiteDomainDNS checks whether domain proves ownership via either:
//  1. TXT record at _kedaya-verify.<domain> containing expectedToken (or "kedaya-verify=<token>"); OR
//  2. CNAME record on <domain> pointing to expectedCnameTarget (when configured).
func VerifySubsiteDomainDNS(
	ctx context.Context,
	resolver SubsiteDNSResolver,
	domain string,
	expectedToken string,
	expectedCnameTarget string,
) (method string, verified bool, err error) {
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
	var lastErr error
	if token != "" {
		txtHost := SubsiteDNSVerifyTXTPrefix + normalizedDomain
		records, txtErr := resolver.LookupTXT(lookupCtx, txtHost)
		if txtErr == nil {
			prefixed := "kedaya-verify=" + token
			for _, rec := range records {
				val := strings.TrimSpace(rec)
				if val == token || val == prefixed {
					return "txt", true, nil
				}
			}
		} else {
			lastErr = txtErr
		}
	}

	cnameTarget := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(expectedCnameTarget), "."))
	if cnameTarget != "" {
		gotCNAME, cnameErr := resolver.LookupCNAME(lookupCtx, normalizedDomain)
		if cnameErr == nil {
			normalizedGot := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(gotCNAME), "."))
			if normalizedGot == cnameTarget {
				return "cname", true, nil
			}
		} else if lastErr == nil {
			lastErr = cnameErr
		}
	}

	return "", false, lastErr
}
