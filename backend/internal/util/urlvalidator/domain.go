package urlvalidator

import (
	"errors"
	"net"
	"net/netip"
	"strings"

	"golang.org/x/net/idna"
)

// ErrInvalidPublicDomain is returned when a domain fails public FQDN normalization.
var ErrInvalidPublicDomain = errors.New("invalid public domain")

// NormalizePublicDomain validates and normalizes a domain into a lowercase ASCII/Punycode FQDN.
// It rejects canonical IP literals (IPv4/IPv6), non-canonical IPv4 literals (127.1, 2130706433,
// 0x7f000001, 0177.0.0.1), wildcards, localhost/internal/local/invalid/arpa suffixes,
// ports, schemes, paths, and control characters or backslashes.
func NormalizePublicDomain(raw string) (string, error) {
	if HasControlOrBackslash(raw) {
		return "", ErrInvalidPublicDomain
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrInvalidPublicDomain
	}
	if strings.ContainsAny(trimmed, " \t:/?#@*\\[]%") {
		return "", ErrInvalidPublicDomain
	}
	// Allow a single DNS FQDN trailing dot, but reject leading/double/multiple trailing dots.
	trimmed = strings.TrimSuffix(trimmed, ".")
	if trimmed == "" || strings.HasPrefix(trimmed, ".") || strings.HasSuffix(trimmed, ".") || strings.Contains(trimmed, "..") {
		return "", ErrInvalidPublicDomain
	}

	ascii, err := idna.Lookup.ToASCII(trimmed)
	if err != nil {
		return "", ErrInvalidPublicDomain
	}
	ascii = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(ascii), "."))
	if ascii == "" || len(ascii) > 253 {
		return "", ErrInvalidPublicDomain
	}

	// Reject any canonical IP literal (IPv4 or IPv6) or non-canonical IPv4 shorthand/hex/octal/integer.
	if _, err := netip.ParseAddr(ascii); err == nil {
		return "", ErrInvalidPublicDomain
	}
	if net.ParseIP(ascii) != nil || IsNonCanonicalIPv4Host(ascii) {
		return "", ErrInvalidPublicDomain
	}

	if ascii == "localhost" ||
		strings.HasSuffix(ascii, ".localhost") ||
		strings.HasSuffix(ascii, ".local") ||
		strings.HasSuffix(ascii, ".internal") ||
		strings.HasSuffix(ascii, ".invalid") ||
		strings.HasSuffix(ascii, ".arpa") {
		return "", ErrInvalidPublicDomain
	}

	labels := strings.Split(ascii, ".")
	if len(labels) < 2 {
		return "", ErrInvalidPublicDomain
	}
	// TLD must not be all-numeric (blocks 127.1, 10.0.0.1, etc.) and must be >= 2 chars.
	tld := labels[len(labels)-1]
	if len(tld) < 2 || isAllASCIIDigits(tld) {
		return "", ErrInvalidPublicDomain
	}

	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", ErrInvalidPublicDomain
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", ErrInvalidPublicDomain
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", ErrInvalidPublicDomain
			}
		}
	}

	return ascii, nil
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
