// Package usdtrate resolves the USDT/CNY credit conversion rate from Binance
// and OKX public C2C sell-USDT order books and caches the combined top-5
// trimmed average for 10 minutes.
//
// For each exchange independently, valid tradable sell-USDT quotes are sorted
// descending (highest CNY/USDT first), the top 5 quotes are taken, and when at
// least 3 quotes are present the single highest and single lowest extremes are
// dropped before averaging the middle quotes (5 -> middle 3, 4 -> middle 2,
// 3 -> middle 1; 1 or 2 -> keep all).
//
// Like nativeprice, the provider is fail-closed: when all configured exchanges
// are unreachable or return malformed data, Quote returns ErrUnavailable
// instead of inventing a rate or falling back to an expired cache entry,
// leaving pending deposits intact for the next scan pass. When both exchanges
// are configured and one experiences a transient failure, the provider degrades
// gracefully to the healthy exchange's top-5 trimmed average.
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
	// DefaultOKXC2CURL is OKX's public C2C USDT/CNY sell-USDT order book
	// (side=buy returns merchant buy ads, corresponding to OKX's "Sell USDT / 卖出"
	// tab, under JSON path data.buy).
	DefaultOKXC2CURL = "https://www.okx.com/v3/c2c/tradingOrders/books?quoteCurrency=cny&baseCurrency=usdt&side=buy&paymentMethod=all&userType=all&showTrade=false&receivingAds=false&showFollow=false&showAlreadyTraded=false&isAbleFilter=false"

	// LegacyDefaultOKXC2CURL is the previous default OKX C2C buy-USDT URL
	// (side=sell). Stored configs persisted this exact default string under older
	// releases; config normalization and Provider constructors transparently
	// upgrade it to DefaultOKXC2CURL without requiring a DB migration.
	LegacyDefaultOKXC2CURL = "https://www.okx.com/v3/c2c/tradingOrders/books?quoteCurrency=cny&baseCurrency=usdt&side=sell&paymentMethod=all&userType=all&showTrade=false&receivingAds=false&showFollow=false&showAlreadyTraded=false&isAbleFilter=false"

	// DefaultBinanceC2CURL is Binance's public C2C USDT/CNY order-book search
	// endpoint (tradeType=SELL: takers selling USDT to merchants for CNY).
	DefaultBinanceC2CURL = "https://p2p.binance.com/bapi/c2c/v2/friendly/c2c/adv/search"

	// CacheTTL caches each C2C average quote for 10 minutes.
	CacheTTL = 10 * time.Minute

	// PerExchangeOrderCount is the number of highest-priced sell-USDT C2C orders
	// selected per exchange before dropping 1 highest and 1 lowest extreme.
	PerExchangeOrderCount = 5

	// SourceCustom and SourceOKXC2C identify the credit rate origin in order
	// snapshots and API responses.
	SourceCustom = "custom"
	SourceOKXC2C = "okx_c2c"

	requestTimeout       = 8 * time.Second
	defaultDualPeerGrace = 3 * time.Second
	maxAttempts          = 3
	defaultBackoff       = 150 * time.Millisecond
	maxBodyBytes         = 2 << 20
	maxAPICodeLen        = 32
	maxValidRate         = 1000
	defaultUserAgent     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	// ErrUnavailable means no fresh C2C USDT/CNY rate could be obtained. Callers
	// must fail closed rather than crediting on a guessed or stale rate.
	ErrUnavailable = errors.New("usdt c2c rate unavailable")
	// errRedirectNotAllowed marks a 3xx redirect rejected by CheckRedirect.
	errRedirectNotAllowed = errors.New("redirects are not allowed")

	// binanceC2CRequestBody queries Binance C2C for the first 20 USDT->CNY
	// sell-USDT ads (tradeType=SELL returns merchant buy ads, i.e. Binance's
	// "Sell USDT / 卖币" tab). Requesting 20 rows ensures promoted or untradable
	// ads never starve the top-5 highest-priced tradable offers.
	binanceC2CRequestBody = []byte(`{"fiat":"CNY","page":1,"rows":20,"tradeType":"SELL","asset":"USDT","countries":[],"proMerchantAds":false,"shieldMerchantAds":false,"publisherType":null,"payTypes":[]}`)
)

// Quote is one USDT/CNY credit rate observation computed from Binance and OKX
// C2C sell-USDT order books (or a single exchange when only one is configured
// or healthy).
//
// SamplePrices, SampleCount, OKXSampleCount, and BinanceSampleCount report the
// exact trimmed quotes that entered the mean (up to 3 per exchange / 6 combined
// after taking top 5 descending and dropping 1 highest + 1 lowest extreme when
// >= 3 quotes exist), sorted descending from highest to lowest price.
// TotalOrders reports the total number of valid tradable orders parsed across
// exchanges.
type Quote struct {
	Rate               decimal.Decimal
	OKXRate            *decimal.Decimal
	BinanceRate        *decimal.Decimal
	OKXSampleCount     int
	BinanceSampleCount int
	At                 time.Time
	ExpiresAt          time.Time
	Source             string
	SampleCount        int
	TotalOrders        int
	SamplePrices       []string
	Cached             bool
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
	if q.OKXRate != nil {
		v := *q.OKXRate
		out.OKXRate = &v
	}
	if q.BinanceRate != nil {
		v := *q.BinanceRate
		out.BinanceRate = &v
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

// Provider fetches and caches Binance + OKX C2C USDT/CNY average quotes.
type Provider struct {
	endpoint        string
	binanceEndpoint string
	client          *http.Client
	customClient    bool
	cacheTTL        time.Duration
	dualPeerGrace   time.Duration
	now             func() time.Time
	sleep           func(time.Duration)
	sleepBase       time.Duration
	onMissEnter     func()

	mu          sync.Mutex
	cachedQuote Quote
	hasCache    bool

	sf singleflight.Group
}

// Option customises a Provider.
type Option func(*Provider)

// WithBinanceEndpoint configures or overrides the Binance C2C endpoint URL.
// Passing an empty string disables the Binance feed (single-OKX mode).
func WithBinanceEndpoint(endpoint string) Option {
	return func(p *Provider) {
		p.binanceEndpoint = strings.TrimSpace(endpoint)
	}
}

// WithDualPeerGrace bounds how long dual-exchange fetches wait for the slower
// peer after the first exchange succeeds before cancelling the slow peer and
// degrading to the healthy exchange's top-5 trimmed average.
func WithDualPeerGrace(d time.Duration) Option {
	return func(p *Provider) {
		if d > 0 {
			p.dualPeerGrace = d
		}
	}
}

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

// New builds a Provider. When endpoint is empty, DefaultOKXC2CURL, or
// LegacyDefaultOKXC2CURL, Binance C2C is also enabled with DefaultBinanceC2CURL
// (dual-exchange mode) and legacy default URLs are upgraded to DefaultOKXC2CURL.
// When a custom non-default OKX endpoint is passed without WithBinanceEndpoint,
// binanceEndpoint stays empty (single-source OKX mode) so existing local
// httptest suites never dial live Binance.
func New(endpoint string, opts ...Option) *Provider {
	endpoint = strings.TrimSpace(endpoint)
	binanceEndpoint := ""
	if endpoint == "" || endpoint == DefaultOKXC2CURL || endpoint == LegacyDefaultOKXC2CURL {
		endpoint = DefaultOKXC2CURL
		binanceEndpoint = DefaultBinanceC2CURL
	}
	p := &Provider{
		endpoint:        endpoint,
		binanceEndpoint: binanceEndpoint,
		client:          defaultHTTPClient(),
		cacheTTL:        CacheTTL,
		dualPeerGrace:   defaultDualPeerGrace,
		now:             time.Now,
		sleepBase:       defaultBackoff,
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// NewDual builds a dual-exchange Provider backed by both OKX and Binance C2C
// order books. Empty endpoints (or LegacyDefaultOKXC2CURL) default to
// DefaultOKXC2CURL and DefaultBinanceC2CURL respectively.
func NewDual(okxEndpoint, binanceEndpoint string, opts ...Option) *Provider {
	okxEndpoint = strings.TrimSpace(okxEndpoint)
	if okxEndpoint == "" || okxEndpoint == LegacyDefaultOKXC2CURL {
		okxEndpoint = DefaultOKXC2CURL
	}
	binanceEndpoint = strings.TrimSpace(binanceEndpoint)
	if binanceEndpoint == "" {
		binanceEndpoint = DefaultBinanceC2CURL
	}
	p := &Provider{
		endpoint:        okxEndpoint,
		binanceEndpoint: binanceEndpoint,
		client:          defaultHTTPClient(),
		cacheTTL:        CacheTTL,
		dualPeerGrace:   defaultDualPeerGrace,
		now:             time.Now,
		sleepBase:       defaultBackoff,
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Endpoint returns the configured OKX endpoint URL.
func (p *Provider) Endpoint() string {
	if p == nil {
		return ""
	}
	return p.endpoint
}

// BinanceEndpoint returns the configured Binance endpoint URL (empty in
// single-OKX mode).
func (p *Provider) BinanceEndpoint() string {
	if p == nil {
		return ""
	}
	return p.binanceEndpoint
}

// Quote returns a fresh Binance + OKX C2C average (or single-exchange quote
// when only one source is configured/healthy), serving the cached quote when
// younger than CacheTTL (10 minutes). Concurrent cache misses coalesce into
// one upstream fetch. Any refresh failure returns ErrUnavailable.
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

// Refresh bypasses the cache and fetches a fresh C2C quote, updating the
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
		quote, err := p.fetchQuote(fetchCtx)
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

type exchangeQuote struct {
	avg          decimal.Decimal
	samplePrices []decimal.Decimal
	totalOrders  int
	observedAt   time.Time
}

func (p *Provider) fetchQuote(ctx context.Context) (Quote, error) {
	hasOKX := p.endpoint != ""
	hasBinance := p.binanceEndpoint != ""
	if !hasOKX && !hasBinance {
		return Quote{}, fmt.Errorf("%w: no exchange endpoints configured", ErrUnavailable)
	}

	if hasOKX && !hasBinance {
		res, err := p.fetchExchangeWithRetry(ctx, p.endpoint, PerExchangeOrderCount, p.fetchOKX)
		if err != nil {
			return Quote{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return p.buildSingleExchangeQuote(res, true), nil
	}

	if !hasOKX && hasBinance {
		res, err := p.fetchExchangeWithRetry(ctx, p.binanceEndpoint, PerExchangeOrderCount, p.fetchBinance)
		if err != nil {
			return Quote{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return p.buildSingleExchangeQuote(res, false), nil
	}

	// Dual-exchange mode: fetch OKX (top 5 trimmed) and Binance (top 5 trimmed)
	// in parallel under independent cancellable child contexts. Once either
	// exchange succeeds, give the slower peer at most dualPeerGrace before
	// cancelling it so a single hanging/packet-dropping exchange never stalls
	// callers past their deadline.
	okxCtx, cancelOKX := context.WithCancel(ctx)
	defer cancelOKX()
	binanceCtx, cancelBinance := context.WithCancel(ctx)
	defer cancelBinance()

	type exchangeOutcome struct {
		isOKX bool
		res   exchangeQuote
		err   error
	}
	results := make(chan exchangeOutcome, 2)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		res, err := p.fetchExchangeWithRetry(okxCtx, p.endpoint, PerExchangeOrderCount, p.fetchOKX)
		results <- exchangeOutcome{isOKX: true, res: res, err: err}
	}()
	go func() {
		defer wg.Done()
		res, err := p.fetchExchangeWithRetry(binanceCtx, p.binanceEndpoint, PerExchangeOrderCount, p.fetchBinance)
		results <- exchangeOutcome{isOKX: false, res: res, err: err}
	}()

	var (
		okxRes, binanceRes exchangeQuote
		okxErr, binanceErr error
	)
	record := func(o exchangeOutcome) {
		if o.isOKX {
			okxRes, okxErr = o.res, o.err
		} else {
			binanceRes, binanceErr = o.res, o.err
		}
	}

	first := <-results
	record(first)

	if first.err == nil {
		grace := p.dualPeerGrace
		if grace <= 0 {
			grace = defaultDualPeerGrace
		}
		timer := time.NewTimer(grace)
		select {
		case second := <-results:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			record(second)
		case <-timer.C:
			if first.isOKX {
				cancelBinance()
			} else {
				cancelOKX()
			}
			second := <-results
			record(second)
		}
	} else {
		second := <-results
		record(second)
	}
	wg.Wait()

	switch {
	case okxErr == nil && binanceErr == nil:
		okxAvg := okxRes.avg
		binanceAvg := binanceRes.avg
		avg := okxAvg.Add(binanceAvg).Div(decimal.NewFromInt(2)).Round(4)
		if avg.Sign() <= 0 {
			return Quote{}, fmt.Errorf("%w: computed combined average rate is non-positive", ErrUnavailable)
		}
		combined := make([]decimal.Decimal, 0, len(okxRes.samplePrices)+len(binanceRes.samplePrices))
		combined = append(combined, okxRes.samplePrices...)
		combined = append(combined, binanceRes.samplePrices...)
		slices.SortFunc(combined, func(a, b decimal.Decimal) int {
			return b.Cmp(a)
		})
		samplePrices := make([]string, 0, len(combined))
		for _, price := range combined {
			samplePrices = append(samplePrices, price.String())
		}
		observedAt := earliestObservedAt(okxRes.observedAt, binanceRes.observedAt, p.now().UTC())
		return Quote{
			Rate:               avg,
			OKXRate:            &okxAvg,
			BinanceRate:        &binanceAvg,
			OKXSampleCount:     len(okxRes.samplePrices),
			BinanceSampleCount: len(binanceRes.samplePrices),
			At:                 observedAt,
			ExpiresAt:          observedAt.Add(p.cacheTTL),
			Source:             SourceOKXC2C,
			SampleCount:        len(combined),
			TotalOrders:        okxRes.totalOrders + binanceRes.totalOrders,
			SamplePrices:       samplePrices,
			Cached:             false,
		}, nil
	case okxErr == nil:
		return p.buildSingleExchangeQuote(okxRes, true), nil
	case binanceErr == nil:
		return p.buildSingleExchangeQuote(binanceRes, false), nil
	default:
		return Quote{}, fmt.Errorf("%w: okx: %v; binance: %v", ErrUnavailable, okxErr, binanceErr)
	}
}

func earliestObservedAt(a, b, fallback time.Time) time.Time {
	switch {
	case !a.IsZero() && !b.IsZero():
		if b.Before(a) {
			return b.UTC()
		}
		return a.UTC()
	case !a.IsZero():
		return a.UTC()
	case !b.IsZero():
		return b.UTC()
	default:
		return fallback.UTC()
	}
}

func (p *Provider) buildSingleExchangeQuote(res exchangeQuote, isOKX bool) Quote {
	observedAt := res.observedAt.UTC()
	if observedAt.IsZero() {
		observedAt = p.now().UTC()
	}
	avg := res.avg
	samplePrices := make([]string, 0, len(res.samplePrices))
	for _, price := range res.samplePrices {
		samplePrices = append(samplePrices, price.String())
	}
	q := Quote{
		Rate:         avg,
		At:           observedAt,
		ExpiresAt:    observedAt.Add(p.cacheTTL),
		Source:       SourceOKXC2C,
		SampleCount:  len(res.samplePrices),
		TotalOrders:  res.totalOrders,
		SamplePrices: samplePrices,
		Cached:       false,
	}
	if isOKX {
		q.OKXRate = &avg
		q.OKXSampleCount = len(res.samplePrices)
	} else {
		q.BinanceRate = &avg
		q.BinanceSampleCount = len(res.samplePrices)
	}
	return q
}

func (p *Provider) fetchExchangeWithRetry(
	ctx context.Context,
	endpoint string,
	sampleLimit int,
	fetchFn func(context.Context, string, int) (exchangeQuote, error),
) (exchangeQuote, error) {
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			delay := p.sleepBase * time.Duration(1<<(attempt-1))
			if err := sleepWithContext(ctx, p.sleep, delay); err != nil {
				lastErr = err
				break
			}
		}
		res, err := fetchFn(ctx, endpoint, sampleLimit)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if errors.Is(err, urlvalidator.ErrOutboundTargetNotAllowed) || errors.Is(err, errRedirectNotAllowed) || ctx.Err() != nil {
			break
		}
	}
	return exchangeQuote{}, lastErr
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

// apiCode accepts both numeric codes (e.g. {"code":0}) and string codes
// (e.g. {"code":"0"}, {"code":"000000"}), rejecting null, booleans, floats,
// and objects.
type apiCode string

func (c *apiCode) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("missing c2c api code")
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		code := strings.TrimSpace(s)
		if len(code) > maxAPICodeLen {
			return fmt.Errorf("c2c api code exceeds %d bytes", maxAPICodeLen)
		}
		*c = apiCode(code)
		return nil
	}
	var num json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&num); err != nil {
		return err
	}
	rawNum := num.String()
	if len(rawNum) > maxAPICodeLen {
		return fmt.Errorf("c2c api numeric code exceeds %d bytes", maxAPICodeLen)
	}
	if _, err := strconv.ParseInt(rawNum, 10, 64); err != nil {
		return fmt.Errorf("invalid c2c api numeric code %q", rawNum)
	}
	*c = apiCode(rawNum)
	return nil
}

func isOKXSuccessCode(code apiCode) bool {
	return strings.TrimSpace(string(code)) == "0"
}

func isBinanceSuccessCode(code apiCode) bool {
	s := strings.TrimSpace(string(code))
	return s == "000000" || s == "0"
}

type okxC2COrder struct {
	Price string `json:"price"`
}

type okxC2CResponse struct {
	Code apiCode `json:"code"`
	Msg  string  `json:"msg"`
	Data struct {
		Buy  []okxC2COrder `json:"buy"`
		Sell []okxC2COrder `json:"sell"`
	} `json:"data"`
}

type binanceC2CResponse struct {
	Code    apiCode `json:"code"`
	Success bool    `json:"success"`
	Message string  `json:"message"`
	Data    []struct {
		Adv struct {
			Price      string `json:"price"`
			IsTradable *bool  `json:"isTradable"`
		} `json:"adv"`
	} `json:"data"`
}

// NormalizeURL rejects control characters and backslashes, trims surrounding
// whitespace (including Unicode spaces), validates the resulting public HTTPS
// URL, and returns the exact normalized string to store and request.
func NormalizeURL(raw string) (string, error) {
	if urlvalidator.HasControlOrBackslash(raw) {
		return "", fmt.Errorf("usdt c2c price url contains invalid characters")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("usdt c2c price url must not be empty")
	}
	if err := ValidateURL(trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

// ValidateURL checks whether raw is a safe public HTTPS URL (or loopback HTTP
// under SetAllowPrivateForTest) suitable for fetching C2C USDT/CNY rates.
func ValidateURL(raw string) error {
	if urlvalidator.HasControlOrBackslash(raw) {
		return fmt.Errorf("usdt c2c price url contains invalid characters")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("usdt c2c price url must not be empty")
	}
	allowPrivate := allowPrivateForTest.Load()
	validated, err := urlvalidator.ValidateHTTPURL(trimmed, allowPrivate, urlvalidator.ValidationOptions{
		AllowPrivate: allowPrivate,
	})
	if err != nil {
		return fmt.Errorf("usdt c2c price url must be a public absolute https URL")
	}
	parsed, err := url.Parse(validated)
	if err != nil || parsed.Hostname() == "" || parsed.Opaque != "" || parsed.Fragment != "" {
		return fmt.Errorf("usdt c2c price url must be a public absolute https URL")
	}
	if !allowPrivate && parsed.Scheme != "https" {
		return fmt.Errorf("usdt c2c price url must use https")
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
		} else if urlvalidator.IsNonCanonicalIPv4Host(host) {
			return urlvalidator.ErrOutboundTargetNotAllowed
		}
	}
	return nil
}

func (p *Provider) validateOutbound(ctx context.Context, endpoint string) error {
	if err := ValidateURL(endpoint); err != nil {
		return err
	}
	if !p.customClient {
		allowPrivate := allowPrivateForTest.Load()
		if _, err := urlvalidator.ValidateOutboundURL(ctx, endpoint, urlvalidator.OutboundPolicy{
			AllowInsecureHTTP: allowPrivate,
			AllowPrivate:      allowPrivate,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (p *Provider) doRequest(ctx context.Context, method, endpoint string, body []byte, contentType string) ([]byte, error) {
	if err := p.validateOutbound(ctx, endpoint); err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, endpoint, bodyReader)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			return nil, fmt.Errorf("build request: %w", urlErr.Err)
		}
		return nil, fmt.Errorf("build request: %w", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := p.client.Do(req) //nolint:gosec // G704: endpoint validated via ValidateURL/ValidateOutboundURL and dialed via urlvalidator.NewSafeDialContext with redirects disabled
	if err != nil {
		// Unwrap *url.Error so private mirror query tokens never leak in errors.
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			return nil, fmt.Errorf("request: %w", urlErr.Err)
		}
		return nil, fmt.Errorf("request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, fmt.Errorf("status %d: %w", resp.StatusCode, errRedirectNotAllowed)
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if len(rawBody) > maxBodyBytes {
		return nil, fmt.Errorf("response body exceeds %d bytes", maxBodyBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return rawBody, nil
}

// averageTopTrimmedPrices sorts all valid prices descending (highest first),
// selects the top min(len(prices), topLimit) quotes, drops one highest and one
// lowest extreme when at least 3 quotes are present (5 -> middle 3, 4 ->
// middle 2, 3 -> middle 1; 1 or 2 -> keep all), and returns their pure-decimal
// arithmetic mean rounded to 4 decimal places.
func averageTopTrimmedPrices(prices []decimal.Decimal, topLimit int) (exchangeQuote, error) {
	if len(prices) == 0 {
		return exchangeQuote{}, fmt.Errorf("no valid prices")
	}
	if topLimit <= 0 {
		topLimit = PerExchangeOrderCount
	}
	slices.SortFunc(prices, func(a, b decimal.Decimal) int {
		return b.Cmp(a)
	})
	topCount := min(topLimit, len(prices))
	top := prices[:topCount]
	var used []decimal.Decimal
	if len(top) >= 3 {
		used = slices.Clone(top[1 : len(top)-1])
	} else {
		used = slices.Clone(top)
	}

	sum := decimal.Zero
	for _, price := range used {
		sum = sum.Add(price)
	}
	avg := sum.Div(decimal.NewFromInt(int64(len(used)))).Round(4)
	if avg.Sign() <= 0 {
		return exchangeQuote{}, fmt.Errorf("computed average rate is non-positive")
	}
	return exchangeQuote{
		avg:          avg,
		samplePrices: used,
		totalOrders:  len(prices),
	}, nil
}

func (p *Provider) fetchOKX(ctx context.Context, endpoint string, sampleLimit int) (exchangeQuote, error) {
	body, err := p.doRequest(ctx, http.MethodGet, endpoint, nil, "")
	if err != nil {
		return exchangeQuote{}, err
	}
	var decoded okxC2CResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return exchangeQuote{}, fmt.Errorf("decode body: %w", err)
	}
	if !isOKXSuccessCode(decoded.Code) {
		return exchangeQuote{}, fmt.Errorf("okx c2c api returned code %q", strings.TrimSpace(string(decoded.Code)))
	}
	// Primary: data.buy (OKX side=buy -> merchant buy ads = user "Sell USDT" tab).
	// Fallback: data.sell when a custom mirror/override only populates data.sell.
	orders := decoded.Data.Buy
	if len(orders) == 0 {
		orders = decoded.Data.Sell
	}
	maxRate := decimal.NewFromInt(maxValidRate)
	prices := make([]decimal.Decimal, 0, len(orders))
	for _, entry := range orders {
		parsedPrice, ok := parseBoundedPrice(entry.Price, maxRate)
		if !ok {
			continue
		}
		prices = append(prices, parsedPrice)
	}
	if len(prices) == 0 {
		return exchangeQuote{}, fmt.Errorf("okx c2c response contained no valid prices")
	}
	res, err := averageTopTrimmedPrices(prices, sampleLimit)
	if err != nil {
		return exchangeQuote{}, err
	}
	res.observedAt = p.now().UTC()
	return res, nil
}

func (p *Provider) fetchBinance(ctx context.Context, endpoint string, sampleLimit int) (exchangeQuote, error) {
	body, err := p.doRequest(ctx, http.MethodPost, endpoint, binanceC2CRequestBody, "application/json")
	if err != nil {
		return exchangeQuote{}, err
	}
	var decoded binanceC2CResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return exchangeQuote{}, fmt.Errorf("decode body: %w", err)
	}
	if !decoded.Success || !isBinanceSuccessCode(decoded.Code) {
		return exchangeQuote{}, fmt.Errorf("binance c2c api returned code %q success=%t", strings.TrimSpace(string(decoded.Code)), decoded.Success)
	}
	maxRate := decimal.NewFromInt(maxValidRate)
	prices := make([]decimal.Decimal, 0, len(decoded.Data))
	for _, entry := range decoded.Data {
		if entry.Adv.IsTradable != nil && !*entry.Adv.IsTradable {
			continue
		}
		parsedPrice, ok := parseBoundedPrice(entry.Adv.Price, maxRate)
		if !ok {
			continue
		}
		prices = append(prices, parsedPrice)
	}
	if len(prices) == 0 {
		return exchangeQuote{}, fmt.Errorf("binance c2c response contained no valid sell prices")
	}
	res, err := averageTopTrimmedPrices(prices, sampleLimit)
	if err != nil {
		return exchangeQuote{}, err
	}
	res.observedAt = p.now().UTC()
	return res, nil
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
