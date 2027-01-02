package service

import (
	"context"
	"net"
	"net/http"
	"strings"
)

// HTTPUpstreamProfile marks HTTP upstream requests that need provider-specific
// transport policy.
type HTTPUpstreamProfile string

const (
	HTTPUpstreamProfileDefault       HTTPUpstreamProfile = ""
	HTTPUpstreamProfileOpenAI        HTTPUpstreamProfile = "openai"
	HTTPUpstreamProfileOpenAIImages  HTTPUpstreamProfile = "openai_images"
	HTTPUpstreamProfileOpenAIHarvest HTTPUpstreamProfile = "openai_harvest"
	HTTPUpstreamProfileGrok          HTTPUpstreamProfile = "grok"
	HTTPUpstreamProfileLongStream    HTTPUpstreamProfile = "long_stream"
	// DeepSeek tools have their own request deadlines; never add a shorter header timer.
	HTTPUpstreamProfileDeepSeekTools HTTPUpstreamProfile = "deepseek_tools"
)

type httpUpstreamProfileContextKey struct{}
type httpUpstreamDisableRedirectsContextKey struct{}
type httpUpstreamAllowRedirectsContextKey struct{}
type httpUpstreamPublicHostsOnlyContextKey struct{}
type httpUpstreamDisableRequestGzipContextKey struct{}

// WithHTTPUpstreamProfile injects an upstream transport profile into ctx.
func WithHTTPUpstreamProfile(ctx context.Context, profile HTTPUpstreamProfile) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if profile == HTTPUpstreamProfileDefault {
		return ctx
	}
	return context.WithValue(ctx, httpUpstreamProfileContextKey{}, profile)
}

// HTTPUpstreamProfileFromContext resolves the upstream transport profile from ctx.
func HTTPUpstreamProfileFromContext(ctx context.Context) HTTPUpstreamProfile {
	if ctx == nil {
		return HTTPUpstreamProfileDefault
	}
	profile, ok := ctx.Value(httpUpstreamProfileContextKey{}).(HTTPUpstreamProfile)
	if !ok {
		return HTTPUpstreamProfileDefault
	}
	switch profile {
	case HTTPUpstreamProfileOpenAI, HTTPUpstreamProfileOpenAIImages, HTTPUpstreamProfileOpenAIHarvest, HTTPUpstreamProfileGrok, HTTPUpstreamProfileLongStream, HTTPUpstreamProfileDeepSeekTools:
		return profile
	default:
		return HTTPUpstreamProfileDefault
	}
}

// WithHTTPUpstreamRedirectsDisabled prevents credential-bearing probes from
// following redirects through the shared upstream client.
func WithHTTPUpstreamRedirectsDisabled(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, httpUpstreamDisableRedirectsContextKey{}, true)
}

func HTTPUpstreamRedirectsDisabled(ctx context.Context) bool {
	return ctx != nil && ctx.Value(httpUpstreamDisableRedirectsContextKey{}) == true
}

// WithHTTPUpstreamRedirectsAllowed explicitly opts a request into following
// guarded HTTP redirects (for example signed media CDN downloads). The shared
// upstream client refuses automatic 3xx redirects by default; even when opted
// in, WithHTTPUpstreamRedirectsDisabled always takes precedence, non-http(s)
// schemes and https->http downgrades are rejected, and sensitive auth headers
// are stripped across origins.
func WithHTTPUpstreamRedirectsAllowed(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, httpUpstreamAllowRedirectsContextKey{}, true)
}

func HTTPUpstreamRedirectsAllowed(ctx context.Context) bool {
	return ctx != nil && ctx.Value(httpUpstreamAllowRedirectsContextKey{}) == true
}

// WithHTTPUpstreamPublicHostsOnly marks a request whose destination, and every
// redirect hop after it, must resolve to a public address. The shared upstream
// client enforces it regardless of the security.url_allowlist configuration
// (before the request, on every redirect hop and, for direct connections, again
// when dialing, so a DNS answer that changes in between cannot reach a private
// address); use it for fetches whose URL comes from an untrusted source.
func WithHTTPUpstreamPublicHostsOnly(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, httpUpstreamPublicHostsOnlyContextKey{}, true)
}

func HTTPUpstreamPublicHostsOnly(ctx context.Context) bool {
	return ctx != nil && ctx.Value(httpUpstreamPublicHostsOnlyContextKey{}) == true
}

// WithHTTPUpstreamRequestGzipDisabled disables opt-in upstream request body gzip
// compression for this request (used by strict passthrough paths that must
// forward client bodies and framing headers verbatim).
func WithHTTPUpstreamRequestGzipDisabled(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, httpUpstreamDisableRequestGzipContextKey{}, true)
}

func HTTPUpstreamRequestGzipDisabled(ctx context.Context) bool {
	return ctx != nil && ctx.Value(httpUpstreamDisableRequestGzipContextKey{}) == true
}

// IsOfficialGoogleUpstreamHost reports whether host (bare host or host:port)
// targets an official Google API host (*.googleapis.com) such as
// generativelanguage.googleapis.com, cloudcode-pa.googleapis.com,
// daily-cloudcode-pa.googleapis.com, or (*-)aiplatform.googleapis.com.
func IsOfficialGoogleUpstreamHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if strings.HasPrefix(h, "[") {
		if idx := strings.IndexByte(h, ']'); idx > 1 {
			h = h[1:idx]
		}
	} else if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	}
	h = strings.TrimSuffix(h, ".")
	if h == "" || strings.HasPrefix(h, ".") || strings.Contains(h, "..") {
		return false
	}
	return h == "googleapis.com" || strings.HasSuffix(h, ".googleapis.com")
}

// withOfficialGoogleLongStreamProfile attaches HTTPUpstreamProfileLongStream
// (HTTP/2 + 10s/5s PING keepalive) strictly when req targets an official Google
// host. Third-party Gemini relays and custom base_urls keep the default profile
// so slow first-byte relays that mishandle HTTP/2 PING are never aborted.
func withOfficialGoogleLongStreamProfile(req *http.Request) *http.Request {
	if req == nil || req.URL == nil || !IsOfficialGoogleUpstreamHost(req.URL.Hostname()) {
		return req
	}
	return req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileLongStream))
}

// WithSelfOperatedAccountOutboundGuard enforces public-hosts-only dialing and
// disables automatic 3xx redirects whenever account belongs to a subsite's
// self-operated pool (account.SubsiteID != nil).
func WithSelfOperatedAccountOutboundGuard(ctx context.Context, account *Account) context.Context {
	if account == nil || account.SubsiteID == nil {
		return ctx
	}
	return WithHTTPUpstreamPublicHostsOnly(WithHTTPUpstreamRedirectsDisabled(ctx))
}

func applySelfOperatedAccountOutboundGuard(req *http.Request, account *Account) *http.Request {
	if req == nil || account == nil || account.SubsiteID == nil {
		return req
	}
	return req.WithContext(WithSelfOperatedAccountOutboundGuard(req.Context(), account))
}
