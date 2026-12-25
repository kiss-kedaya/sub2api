package payment

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// EnvPaymentProviderAllowedHosts restricts outbound payment provider apiBase
// hostnames (comma-separated lowercase hostnames, e.g. "pay.example.com,pay2.example.org").
// When non-empty, config save, runtime provider construction, checkout, and
// load-balancer candidate selection all reject any apiBase whose parsed
// hostname is not in the allowlist.
const EnvPaymentProviderAllowedHosts = "PAYMENT_PROVIDER_ALLOWED_HOSTS"

// ParseProviderAllowedHosts parses EnvPaymentProviderAllowedHosts. active is
// false only when the variable is unset/blank; a malformed non-empty value
// yields an active but empty set so every apiBase fails closed.
func ParseProviderAllowedHosts() (allowed map[string]struct{}, active bool) {
	raw := strings.TrimSpace(os.Getenv(EnvPaymentProviderAllowedHosts))
	if raw == "" {
		return nil, false
	}
	allowed = make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		host := strings.TrimSpace(part)
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
		host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if host == "" {
			continue
		}
		if strings.ContainsAny(host, "/*?@#\\ \t\r\n") {
			continue
		}
		if strings.Contains(host, ":") {
			if addr, err := netip.ParseAddr(host); err != nil {
				continue
			} else {
				host = addr.String()
			}
		}
		allowed[host] = struct{}{}
	}
	return allowed, true
}

func hasControlOrBackslashChar(raw string) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f || raw[i] == '\\' {
			return true
		}
	}
	return false
}

// ValidateProviderAllowedHosts enforces EnvPaymentProviderAllowedHosts against
// every apiBase entry (case-insensitive) in config. Empty/unset env var keeps
// default behavior; non-empty env var fails closed on disallowed or malformed URLs.
func ValidateProviderAllowedHosts(_ string, config map[string]string) error {
	allowed, active := ParseProviderAllowedHosts()
	return validateProviderAllowedHostsWithSet(config, allowed, active)
}

func validateProviderAllowedHostsWithSet(config map[string]string, allowed map[string]struct{}, active bool) error {
	if !active || len(config) == 0 {
		return nil
	}
	for k, rawVal := range config {
		if !strings.EqualFold(strings.TrimSpace(k), "apibase") {
			continue
		}
		trimmed := strings.TrimSpace(rawVal)
		if trimmed == "" {
			continue
		}
		if hasControlOrBackslashChar(trimmed) {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase URL is invalid under %s policy", EnvPaymentProviderAllowedHosts),
			)
		}
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Opaque != "" || parsed.User != nil {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase URL is invalid under %s policy", EnvPaymentProviderAllowedHosts),
			)
		}
		scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
		if scheme != "http" && scheme != "https" {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase scheme must be http or https under %s policy", EnvPaymentProviderAllowedHosts),
			)
		}
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
		if addr, addrErr := netip.ParseAddr(host); addrErr == nil {
			host = addr.String()
		}
		if host == "" {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase host is empty under %s policy", EnvPaymentProviderAllowedHosts),
			)
		}
		if _, ok := allowed[host]; !ok {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase host %q is not in %s allowlist", host, EnvPaymentProviderAllowedHosts),
			)
		}
	}
	return nil
}
