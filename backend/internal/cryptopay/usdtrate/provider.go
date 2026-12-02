// Package usdtrate resolves the USDT/CNY credit conversion rate from OKX's
// public C2C order book and caches the lowest-10 sell-order average for 10
// minutes.
//
// Like nativeprice, the provider is fail-closed: when OKX is unreachable or
// returns malformed data, Quote returns ErrUnavailable instead of inventing a
// rate or falling back to an expired cache entry, leaving pending deposits
// intact for the next scan pass.
package usdtrate

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/shopspring/decimal"
	"golang.org/x/sync/singleflight"
)

const (
	// DefaultOKXC2CURL is OKX's public C2C USDT/CNY sell-side order book
	// (merchants selling USDT to buyers paying CNY).
	DefaultOKXC2CURL = "https://www.okx.com/v3/c2c/tradingOrders/books?quoteCurrency=cny&baseCurrency=usdt&side=sell&paymentMethod=all&userType=all&showTrade=false&receivingAds=false&showFollow=false&showAlreadyTraded=false&isAbleFilter=false"

	// CacheTTL caches each lowest-10 average for 10 minutes.
	CacheTTL = 10 * time.Minute

	// LowestOrderCount is the number of lowest-priced C2C orders averaged.
	LowestOrderCount = 10

	// SourceCustom and SourceOKXC2C identify the credit rate origin in order
	// snapshots and API responses.
	SourceCustom = "custom"
	SourceOKXC2C = "okx_c2c"

	requestTimeout   = 8 * time.Second
	maxAttempts      = 3
	defaultBackoff   = 150 * time.Millisecond
	maxBodyBytes     = 2 << 20
	maxValidRate     = 1000
	defaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	// ErrUnavailable means no fresh OKX C2C rate could be obtained. Callers
	// must fail closed rather than crediting on a guessed or stale rate.
	ErrUnavailable = errors.New("usdt c2c rate unavailable")
	// errRedirectNotAllowed marks a 3xx redirect rejected by CheckRedirect.
	errRedirectNotAllowed = errors.New("redirects are not allowed")
)

// Quote is one USDT/CNY credit rate observation averaged from the lowest
// OKX C2C sell orders.
type Quote struct {
	Rate         decimal.Decimal
	At           time.Time
	ExpiresAt    time.Time
	Source       string
	SampleCount  int
	TotalOrders  int
	SamplePrices []string
	Cached       bool
}

// Age returns how old the quote is at now. A zero At counts as infinitely old.
func (q Quote) Age(now time.Time) time.Duration {
	if q.At.IsZero() {
		return 1 << 62
	}
	return now.Sub(q.At)
}

// Usable reports whether the quote is positive and still within ttl at now.
func (q Quote) Usable(now time.Time, ttl time.Duration) bool {
	if ttl <= 0 {
		ttl = CacheTTL
	}
	return q.Rate.Sign() > 0 && !q.At.IsZero() && q.Age(now) < ttl
}

func (q Quote) clone(cached bool) Quote {
	out := q
	out.Cached = cached
	if len(q.SamplePrices) > 0 {
		out.SamplePrices = slices.Clone(q.SamplePrices)
	}
	return out
}

// allowPrivateForTest is toggled only by scoped unit tests exercising local
// httptest fixtures; production always stays false.
var allowPrivateForTest atomic.Bool

// SetAllowPrivateForTest allows local loopback endpoints in unit tests and
// returns a restore function.
func SetAllowPrivateForTest(allow bool) func() {
	previous := allowPrivateForTest.Swap(allow)
	return func() { allowPrivateForTest.Store(previous) }
}

// Provider fetches and caches OKX C2C lowest-10 USDT/CNY average quotes.
type Provider struct {
	endpoint     string
	client       *http.Client
	customClient bool
	cacheTTL     time.Duration
	now          func() time.Time
	sleep        func(time.Duration)
	sleepBase    time.Duration
	onMissEnter  func()

	mu          sync.Mutex
	cachedQuote Quote
	hasCache    bool

	sf singleflight.Group
}

// Option customises a Provider for tests.
type Option func(*Provider)

// WithHTTPClient replaces the default HTTP client (tests).
func WithHTTPClient(client *http.Client) Option {
	return func(p *Provider) {
		if client != nil {
			p.client = client
			p.customClient = true
		}
	}
}

// WithClock replaces the wall clock (tests).
func WithClock(now func() time.Time) Option {
	return func(p *Provider) {
		if now != nil {
			p.now = now
		}
	}
}

// WithBackoff replaces the first retry delay (tests).
func WithBackoff(base time.Duration) Option {
	return func(p *Provider) {
		if base > 0 {
			p.sleepBase = base
		}
	}
}

// WithCacheTTL overrides the default 10-minute cache TTL (tests).
func WithCacheTTL(ttl time.Duration) Option {
	return func(p *Provider) {
		if ttl > 0 {
			p.cacheTTL = ttl
		}
	}
}

func defaultHTTPClient() *http.Client {
	allowPrivate := allowPrivateForTest.Load()
	policy := urlvalidator.OutboundPolicy{
		AllowInsecureHTTP: allowPrivate,
		AllowPrivate:      allowPrivate,
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           urlvalidator.NewSafeDialContext(policy),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: requestTimeout,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{
		Timeout:   requestTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// New builds a Provider. An empty endpoint uses DefaultOKXC2CURL.
func New(endpoint string, opts ...Option) *Provider {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		endpoint = DefaultOKXC2CURL
	}
	p := &Provider{
		endpoint:  endpoint,
		client:    defaultHTTPClient(),
		cacheTTL:  CacheTTL,
		now:       time.Now,
		sleepBase: defaultBackoff,
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Endpoint returns the configured endpoint URL.
func (p *Provider) Endpoint() string {
	if p == nil {
		return ""
	}
	return p.endpoint
}

// Quote returns a fresh OKX C2C lowest-10 average, serving the cached quote
// when younger than CacheTTL (10 minutes). Concurrent cache misses coalesce
// into one upstream request. Any refresh failure returns ErrUnavailable.
func (p *Provider) Quote(ctx context.Context) (Quote, error) {
	if p == nil {
		return Quote{}, fmt.Errorf("%w: provider not initialized", ErrUnavailable)
	}
	now := p.now()
	if quote, ok := p.cached(now); ok {
		return quote, nil
	}
	return p.fetchSingleflight(ctx, "quote", true)
}

// Refresh bypasses the cache and fetches a fresh OKX C2C quote, updating the
// cache only when the fetch succeeds.
func (p *Provider) Refresh(ctx context.Context) (Quote, error) {
	if p == nil {
		return Quote{}, fmt.Errorf("%w: provider not initialized", ErrUnavailable)
	}
	return p.fetchSingleflight(ctx, "refresh", false)
}

func (p *Provider) fetchSingleflight(ctx context.Context, key string, allowCacheRecheck bool) (Quote, error) {
	if err := ctx.Err(); err != nil {
		return Quote{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if p.onMissEnter != nil {
		p.onMissEnter()
	}
	ch := p.sf.DoChan(key, func() (any, error) {
		if allowCacheRecheck {
			if quote, ok := p.cached(p.now()); ok {
				return quote, nil
			}
		}
		budget := time.Duration(maxAttempts)*requestTimeout + 2*time.Second
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
		defer cancel()
		quote, err := p.fetchWithRetry(fetchCtx)
		if err != nil {
			return Quote{}, err
		}
		p.store(quote)
		return quote, nil
	})
	select {
	case <-ctx.Done():
		return Quote{}, fmt.Errorf("%w: %v", ErrUnavailable, ctx.Err())
	case res := <-ch:
		if res.Err != nil {
			return Quote{}, res.Err
		}
		quote, ok := res.Val.(Quote)
		if !ok {
			return Quote{}, fmt.Errorf("%w: unexpected quote result", ErrUnavailable)
		}
		return quote.clone(quote.Cached), nil
	}
}

func (p *Provider) fetchWithRetry(ctx context.Context) (Quote, error) {
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			delay := p.sleepBase * time.Duration(1<<(attempt-1))
			if err := sleepWithContext(ctx, p.sleep, delay); err != nil {
				lastErr = err
				break
			}
		}
		quote, err := p.fetch(ctx)
		if err == nil {
			return quote, nil
		}
		lastErr = err
		if errors.Is(err, urlvalidator.ErrOutboundTargetNotAllowed) || errors.Is(err, errRedirectNotAllowed) || ctx.Err() != nil {
			break
		}
	}
	return Quote{}, fmt.Errorf("%w: %v", ErrUnavailable, lastErr)
}

func sleepWithContext(ctx context.Context, sleepFn func(time.Duration), d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if sleepFn != nil {
		// Custom test sleep hooks run synchronously and return immediately.
		if err := ctx.Err(); err != nil {
			return err
		}
		sleepFn(d)
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (p *Provider) cached(now time.Time) (Quote, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.hasCache {
		return Quote{}, false
	}
	if !p.cachedQuote.Usable(now, p.cacheTTL) {
		p.hasCache = false
		p.cachedQuote = Quote{}
		return Quote{}, false
	}
	return p.cachedQuote.clone(true), true
}

func (p *Provider) store(quote Quote) {
	p.mu.Lock()
	if !p.hasCache || !quote.At.Before(p.cachedQuote.At) {
		p.cachedQuote = quote.clone(false)
		p.hasCache = true
	}
	p.mu.Unlock()
}

// okxAPICode accepts both OKX's live numeric code ({"code":0}) and legacy
// string code ({"code":"0"}), rejecting null, booleans, floats, and objects.
type okxAPICode string

func (c *okxAPICode) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("missing okx api code")
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*c = okxAPICode(strings.TrimSpace(s))
		return nil
	}
	var num json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&num); err != nil {
		return err
	}
	if _, err := strconv.ParseInt(num.String(), 10, 64); err != nil {
		return fmt.Errorf("invalid okx api numeric code %q", num.String())
	}
	*c = okxAPICode(num.String())
	return nil
}

type okxC2CResponse struct {
	Code okxAPICode `json:"code"`
	Msg  string     `json:"msg"`
	Data struct {
		Sell []struct {
			Price string `json:"price"`
		} `json:"sell"`
	} `json:"data"`
}

func containsControlOrBackslash(raw string) bool {
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b < 0x20 || b == 0x7f || b == '\\' {
			return true
		}
	}
	return false
}

func isNonCanonicalIPv4Host(host string) bool {
	if host == "" {
		return false
	}
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		if _, err := strconv.ParseUint(part, 0, 64); err == nil {
			continue
		}
		allDigits := true
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				allDigits = false
				break
			}
		}
		if !allDigits {
			return false
		}
	}
	return true
}

// NormalizeURL rejects control characters and backslashes, trims surrounding
// whitespace (including Unicode spaces), validates the resulting public HTTPS
// URL, and returns the exact normalized string to store and request.
func NormalizeURL(raw string) (string, error) {
	if containsControlOrBackslash(raw) {
		return "", fmt.Errorf("okx c2c price url contains invalid characters")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("okx c2c price url must not be empty")
	}
	if err := ValidateURL(trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

// ValidateURL checks whether raw is a safe public HTTPS URL (or loopback HTTP
// under SetAllowPrivateForTest) suitable for fetching OKX C2C rates.
func ValidateURL(raw string) error {
	if containsControlOrBackslash(raw) {
		return fmt.Errorf("okx c2c price url contains invalid characters")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("okx c2c price url must not be empty")
	}
	allowPrivate := allowPrivateForTest.Load()
	validated, err := urlvalidator.ValidateHTTPURL(trimmed, allowPrivate, urlvalidator.ValidationOptions{
		AllowPrivate: allowPrivate,
	})
	if err != nil {
		return fmt.Errorf("okx c2c price url must be a public absolute https URL")
	}
	parsed, err := url.Parse(validated)
	if err != nil || parsed.Hostname() == "" || parsed.Opaque != "" || parsed.Fragment != "" {
		return fmt.Errorf("okx c2c price url must be a public absolute https URL")
	}
	if !allowPrivate && parsed.Scheme != "https" {
		return fmt.Errorf("okx c2c price url must use https")
	}
	if !allowPrivate {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
		if urlvalidator.IsBlockedHost(host) || host == "metadata.google.internal" || host == "metadata.goog" || host == "instance-data" {
			return urlvalidator.ErrOutboundTargetNotAllowed
		}
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			if !urlvalidator.IsPublicResolvedIP(ip) {
				return urlvalidator.ErrOutboundTargetNotAllowed
			}
		} else if isNonCanonicalIPv4Host(host) {
			return urlvalidator.ErrOutboundTargetNotAllowed
		}
	}
	return nil
}

func (p *Provider) fetch(ctx context.Context) (Quote, error) {
	if err := ValidateURL(p.endpoint); err != nil {
		return Quote{}, err
	}
	if !p.customClient {
		allowPrivate := allowPrivateForTest.Load()
		if _, err := urlvalidator.ValidateOutboundURL(ctx, p.endpoint, urlvalidator.OutboundPolicy{
			AllowInsecureHTTP: allowPrivate,
			AllowPrivate:      allowPrivate,
		}); err != nil {
			return Quote{}, err
		}
	}
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.endpoint, nil)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			return Quote{}, fmt.Errorf("build request: %w", urlErr.Err)
		}
		return Quote{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := p.client.Do(req)
	if err != nil {
		// Unwrap *url.Error so private mirror query tokens never leak in errors.
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			return Quote{}, fmt.Errorf("request: %w", urlErr.Err)
		}
		return Quote{}, fmt.Errorf("request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return Quote{}, fmt.Errorf("status %d: %w", resp.StatusCode, errRedirectNotAllowed)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return Quote{}, fmt.Errorf("read body: %w", err)
	}
	if len(body) > maxBodyBytes {
		return Quote{}, fmt.Errorf("response body exceeds %d bytes", maxBodyBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return Quote{}, fmt.Errorf("status %d", resp.StatusCode)
	}

	var decoded okxC2CResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return Quote{}, fmt.Errorf("decode body: %w", err)
	}
	if strings.TrimSpace(string(decoded.Code)) != "0" {
		return Quote{}, fmt.Errorf("okx c2c api returned code %q", strings.TrimSpace(string(decoded.Code)))
	}

	maxRate := decimal.NewFromInt(maxValidRate)
	prices := make([]decimal.Decimal, 0, len(decoded.Data.Sell))
	for _, entry := range decoded.Data.Sell {
		parsedPrice, ok := parseBoundedPrice(entry.Price, maxRate)
		if !ok {
			continue
		}
		prices = append(prices, parsedPrice)
	}
	if len(prices) == 0 {
		return Quote{}, fmt.Errorf("okx c2c response contained no valid sell prices")
	}

	slices.SortFunc(prices, func(a, b decimal.Decimal) int {
		return a.Cmp(b)
	})
	sampleCount := min(LowestOrderCount, len(prices))
	lowest := prices[:sampleCount]

	sum := decimal.Zero
	samplePrices := make([]string, 0, sampleCount)
	for _, price := range lowest {
		sum = sum.Add(price)
		samplePrices = append(samplePrices, price.String())
	}
	avg := sum.Div(decimal.NewFromInt(int64(sampleCount))).Round(4)
	if avg.Sign() <= 0 {
		return Quote{}, fmt.Errorf("computed average rate is non-positive")
	}

	observedAt := p.now().UTC()
	return Quote{
		Rate:         avg,
		At:           observedAt,
		ExpiresAt:    observedAt.Add(p.cacheTTL),
		Source:       SourceOKXC2C,
		SampleCount:  sampleCount,
		TotalOrders:  len(prices),
		SamplePrices: samplePrices,
		Cached:       false,
	}, nil
}

const (
	maxPriceStringLen  = 24
	maxPriceIntDigits  = 6
	maxPriceFracDigits = 8
)

// parseBoundedPrice parses an unsigned plain decimal string (e.g. "6.62") and
// rejects scientific notation (e.g. "1e99999999") or extreme scales before any
// decimal arithmetic can allocate large powers of ten (CWE-400).
func parseBoundedPrice(raw string, maxRate decimal.Decimal) (decimal.Decimal, bool) {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > maxPriceStringLen {
		return decimal.Zero, false
	}
	intDigits, fracDigits := 0, 0
	seenDot := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == '.' {
			if seenDot {
				return decimal.Zero, false
			}
			seenDot = true
			continue
		}
		if b < '0' || b > '9' {
			return decimal.Zero, false
		}
		if seenDot {
			fracDigits++
		} else {
			intDigits++
		}
	}
	if (intDigits == 0 && fracDigits == 0) || intDigits > maxPriceIntDigits || fracDigits > maxPriceFracDigits {
		return decimal.Zero, false
	}
	parsed, err := decimal.NewFromString(s)
	if err != nil || parsed.Sign() <= 0 || parsed.GreaterThan(maxRate) {
		return decimal.Zero, false
	}
	return parsed, true
}
