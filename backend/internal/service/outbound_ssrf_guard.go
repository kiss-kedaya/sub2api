package service

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

const (
	ssrfIdleConnTimeout       = 30 * time.Second
	ssrfTLSHandshakeTimeout   = 10 * time.Second
	ssrfResponseHeaderTimeout = 30 * time.Second
)

var outboundBlockedHostnames = map[string]struct{}{
	"localhost":                  {},
	"localhost.localdomain":      {},
	"metadata":                   {},
	"metadata.google.internal":   {},
	"metadata.goog":              {},
	"instance-data":              {},
	"instance-data.ec2.internal": {},
}

var outboundSafeDialContext = urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{
	AllowPrivate:      false,
	AllowInsecureHTTP: true,
})

var outboundBaseRedirectGuard = urlvalidator.NewRedirectGuard(urlvalidator.OutboundPolicy{
	AllowPrivate:      false,
	AllowInsecureHTTP: true,
})

// isBlockedHostname reports whether hostname hits the local/metadata deny list.
func isBlockedHostname(hostname string) bool {
	hostname = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(hostname)), ".")
	if hostname == "" {
		return true
	}
	if _, blocked := outboundBlockedHostnames[hostname]; blocked {
		return true
	}
	return urlvalidator.IsBlockedHost(hostname)
}

// isPrivateIP reports whether ip falls in a non-public range.
func isPrivateIP(ip net.IP) bool {
	return !urlvalidator.IsPublicNetIP(ip)
}

// outboundHostIsPublic reports whether an admin-configured outbound host is public.
func outboundHostIsPublic(ctx context.Context, host string) bool {
	return !isBlockedHostname(host) && urlvalidator.ValidateOutboundHost(ctx, host, false) == nil
}

// safeDialContext re-validates resolved IPs at dial time to prevent DNS rebinding.
func safeDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, urlvalidator.ErrOutboundTargetNotAllowed
	}
	if isBlockedHostname(host) {
		return nil, urlvalidator.ErrOutboundTargetNotAllowed
	}
	return outboundSafeDialContext(ctx, network, address)
}

func outboundRedirectGuard(req *http.Request, via []*http.Request) error {
	if req == nil || req.URL == nil || isBlockedHostname(req.URL.Hostname()) {
		return urlvalidator.ErrOutboundTargetNotAllowed
	}
	if err := outboundBaseRedirectGuard(req, via); err != nil {
		return err
	}
	if len(via) > 0 {
		nextOrigin := urlvalidator.CanonicalOrigin(req.URL)
		for _, prev := range via {
			if prev != nil && prev.URL != nil && urlvalidator.CanonicalOrigin(prev.URL) != nextOrigin {
				urlvalidator.StripCrossOriginRedirectCredentials(req)
				for k := range req.Header {
					switch strings.ToLower(strings.TrimSpace(k)) {
					case "content-type", "accept", "accept-encoding", "user-agent", "anthropic-version":
					default:
						delete(req.Header, k)
					}
				}
				break
			}
		}
	}
	return nil
}

// newSSRFSafeHTTPClient returns an http.Client with safeDialContext and redirect guards.
func newSSRFSafeHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{
		DialContext:           safeDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       ssrfIdleConnTimeout,
		TLSHandshakeTimeout:   ssrfTLSHandshakeTimeout,
		ResponseHeaderTimeout: ssrfResponseHeaderTimeout,
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     servertiming.WrapRoundTripper(tr),
		CheckRedirect: outboundRedirectGuard,
	}
}

// sameURLOrigin reports whether two HTTP(S) URLs share the exact same
// normalized origin (scheme, lowercased hostname, and effective port) and carry
// no userinfo. Any parse failure or missing scheme/host returns false.
func sameURLOrigin(rawA, rawB string) bool {
	uA, errA := url.Parse(strings.TrimSpace(rawA))
	uB, errB := url.Parse(strings.TrimSpace(rawB))
	if errA != nil || errB != nil || uA == nil || uB == nil {
		return false
	}
	if uA.User != nil || uB.User != nil {
		return false
	}
	schemeA := strings.ToLower(strings.TrimSpace(uA.Scheme))
	schemeB := strings.ToLower(strings.TrimSpace(uB.Scheme))
	hostA := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(uA.Hostname())), ".")
	hostB := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(uB.Hostname())), ".")
	if schemeA == "" || schemeB == "" || hostA == "" || hostB == "" {
		return false
	}
	if schemeA != schemeB || hostA != hostB {
		return false
	}
	return effectiveURLPort(schemeA, uA.Port()) == effectiveURLPort(schemeB, uB.Port())
}

func effectiveURLPort(scheme, port string) string {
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

func cloneInt64Pointer(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

// cloneHTTPClientWithoutRedirects returns a shallow copy of client sharing its
// pooled Transport while disabling all automatic HTTP redirects so credential-
// bearing outbound requests cannot be redirected to internal or foreign hosts.
func cloneHTTPClientWithoutRedirects(client *http.Client) *http.Client {
	if client == nil {
		return nil
	}
	cloned := *client
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cloned
}
