package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// upstreamSameHostProbeStaggerDelay inserts a brief cancellable pause between
// consecutive network probes targeting the same upstream host in scheduled
// runs so multiple keys on one relay do not fire back-to-back bursts.
// Kept as a var so unit tests can shrink it.
var upstreamSameHostProbeStaggerDelay = 500 * time.Millisecond

type upstreamProbeBatchContextKey struct{}
type upstreamProbeNetworkCounterKey struct{}

// withUpstreamProbeBatchDedup tags a manual batch probe run with an opaque
// identifier so peers sharing a proven wallet or exact API key within the same
// batch reuse the live balance read performed earlier in that batch.
func withUpstreamProbeBatchDedup(ctx context.Context, batchID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, upstreamProbeBatchContextKey{}, batchID)
}

func upstreamProbeBatchID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(upstreamProbeBatchContextKey{}).(string)
	return id
}

func withUpstreamProbeNetworkCounter(ctx context.Context) (context.Context, *atomic.Int32) {
	if ctx == nil {
		ctx = context.Background()
	}
	counter := &atomic.Int32{}
	return context.WithValue(ctx, upstreamProbeNetworkCounterKey{}, counter), counter
}

func recordUpstreamProbeNetworkCall(ctx context.Context) {
	if ctx == nil {
		return
	}
	if counter, ok := ctx.Value(upstreamProbeNetworkCounterKey{}).(*atomic.Int32); ok && counter != nil {
		counter.Add(1)
	}
}

type upstreamBalanceSharedEntry struct {
	donorAccountID int64
	observedAt     time.Time
	upstreamKind   string
	source         string
	httpStatus     int
	batchID        string
	data           map[string]any
}

func upstreamProbeResolvedBaseURL(account *Account) string {
	if account == nil {
		return ""
	}
	baseURL := account.GetCredential("base_url")
	if account.IsCNProvider() && account.IsAdaptiveAPIProtocol() {
		baseURL = account.GetCNProtocolBaseURL(APIProtocolChatCompletions)
	}
	if account.Platform == PlatformOpenAI && strings.TrimSpace(baseURL) == "" {
		return "https://api.openai.com"
	}
	return strings.TrimSpace(baseURL)
}

// upstreamProbeSiteKey returns a canonical origin key (scheme://host[:port])
// used to serialize and stagger probes aimed at the same upstream host.
func upstreamProbeSiteKey(account *Account) string {
	if account == nil {
		return ""
	}
	return upstreamProbeSiteKeyFromURL(upstreamProbeResolvedBaseURL(account), account.ID)
}

func upstreamProbeSiteKeyFromURL(rawBaseURL string, fallbackAccountID int64) string {
	trimmed := strings.TrimSpace(rawBaseURL)
	if trimmed != "" {
		if parsed, err := url.Parse(trimmed); err == nil && parsed.Hostname() != "" {
			scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
			if scheme == "" {
				scheme = "https"
			}
			host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
			port := parsed.Port()
			if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
				port = ""
			}
			authority := host
			if port != "" {
				authority = net.JoinHostPort(host, port)
			} else if strings.Contains(host, ":") {
				authority = "[" + host + "]"
			}
			if authority != "" {
				return scheme + "://" + authority
			}
		}
	}
	if fallbackAccountID > 0 {
		return fmt.Sprintf("account:%d", fallbackAccountID)
	}
	return ""
}

func upstreamProbeSubsiteScope(account *Account) string {
	if account == nil || account.SubsiteID == nil {
		return "main"
	}
	return "subsite:" + strconv.FormatInt(*account.SubsiteID, 10)
}

// upstreamWalletRouteProof computes the authenticated per-account route proof
// stored inside snapshot.Balance.Data["wallet_route_identity"]. Using the
// trimmed base URL keeps probe writes aligned with opsBalanceWalletIdentity.
func upstreamWalletRouteProof(account *Account, target upstreamBillingProbeTarget, baseURL string) string {
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	id := upstreamNewAPIResponseIdentity(account, target, trimmedBase, false)
	return fmt.Sprintf("v2:%x", id)
}

// canonicalExactBalanceRoute normalizes the resolved Sub2API balance endpoint
// URL (preserving non-root versioned path prefixes such as /tenant/v2 vs
// /tenant/v2/v1) so exact-key balance reuse only shares observations between
// accounts that hit the exact same upstream route.
func canonicalExactBalanceRoute(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	endpoint := buildOpenAIEndpointURL(trimmed, upstreamBalanceProbePath)
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" {
		return ""
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return ""
		}
		if (u.Scheme == "https" && n == 443) || (u.Scheme == "http" && n == 80) {
			port = ""
		}
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/")
}

// upstreamExactKeyBalanceCacheKey uniquely identifies one upstream balance
// request credential & resolved route (subsite, resolved endpoint route, API
// key, effective headers, and proxy URL) independent of local platform label.
// Two accounts using the exact same API key on the same effective route (e.g.
// https://relay.example and https://relay.example/v1) safely share one balance
// read, while distinct path routes (/tenant/v2 vs /tenant/v2/v1) stay isolated.
func upstreamExactKeyBalanceCacheKey(account *Account, target upstreamBillingProbeTarget, baseURL string) string {
	if account == nil || target.apiKey == "" {
		return ""
	}
	route := canonicalExactBalanceRoute(baseURL)
	if route == "" {
		return ""
	}
	headers := make(http.Header)
	headers.Set("Accept", "application/json")
	headers.Set("Authorization", "Bearer "+target.apiKey)
	account.ApplyHeaderOverrides(context.Background(), headers)
	identity := map[string]any{
		"subsite":           upstreamProbeSubsiteScope(account),
		"route":             route,
		"api_key":           target.apiKey,
		"effective_headers": headers,
		"effective_proxy":   target.proxyURL,
	}
	raw, _ := json.Marshal(identity)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// upstreamSharedWalletCacheKey returns a tenant-scoped shared wallet cache key
// only when account already carries an authenticated wallet_route_identity
// proof matching its current credentials, headers, proxy, and base URL.
func upstreamSharedWalletCacheKey(account *Account) string {
	walletID := opsBalanceWalletIdentity(account)
	if walletID == "" {
		return ""
	}
	return upstreamProbeSubsiteScope(account) + ":" + walletID
}

func (s *UpstreamBillingProbeService) siteGateFor(siteKey string) chan struct{} {
	if siteKey == "" {
		return nil
	}
	if existing, ok := s.siteGates.Load(siteKey); ok {
		if gate, ok := existing.(chan struct{}); ok {
			return gate
		}
	}
	created := make(chan struct{}, 1)
	actual, _ := s.siteGates.LoadOrStore(siteKey, created)
	gate, _ := actual.(chan struct{})
	return gate
}

func (s *UpstreamBillingProbeService) acquireSiteGate(ctx context.Context, siteKey string) (func(), bool, bool) {
	gate := s.siteGateFor(siteKey)
	if gate == nil {
		return func() {}, false, true
	}
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, false, true
	default:
	}
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, true, true
	case <-ctx.Done():
		return nil, true, false
	}
}

func cloneBalanceValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, val := range typed {
			out[k] = cloneBalanceValue(val)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(typed))
		for i, item := range typed {
			if cloned, ok := cloneBalanceValue(item).(map[string]any); ok {
				out[i] = cloned
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneBalanceValue(item)
		}
		return out
	default:
		return v
	}
}

func cloneBalanceData(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out, _ := cloneBalanceValue(src).(map[string]any)
	return out
}

func (s *UpstreamBillingProbeService) recordSharedBalanceObservation(
	ctx context.Context,
	account *Account,
	target upstreamBillingProbeTarget,
	baseURL string,
	snapshot *UpstreamBillingProbeSnapshot,
) {
	if s == nil || account == nil || snapshot == nil || snapshot.Balance == nil {
		return
	}
	bal := snapshot.Balance
	if bal.Status != UpstreamBillingProbeStatusOK || bal.Data == nil || bal.ReceivedAt == nil || bal.ReceivedAt.IsZero() {
		return
	}
	// Custom usage extractors are configured per account with arbitrary endpoints
	// and extraction rules; never publish them into shared credential/wallet caches.
	if bal.Source == UpstreamBalanceSourceCustomUsage || opsConfiguredCustomUsage(account) {
		return
	}
	entry := upstreamBalanceSharedEntry{
		donorAccountID: account.ID,
		observedAt:     bal.ReceivedAt.UTC(),
		upstreamKind:   normalizeUpstreamKind(snapshot.UpstreamKind),
		source:         bal.Source,
		httpStatus:     bal.HTTPStatus,
		batchID:        upstreamProbeBatchID(ctx),
		data:           cloneBalanceData(bal.Data),
	}

	if exactKey := upstreamExactKeyBalanceCacheKey(account, target, baseURL); exactKey != "" {
		s.sameKeyBalanceCache.Store(exactKey, entry)
	}

	// Only share wallet-level observations across different API keys when the
	// donor actually carries a finite wallet_balance and has a proven wallet
	// identity on this authenticated route.
	if _, hasWallet := opsNumber(bal.Data["wallet_balance"]); !hasWallet {
		return
	}
	// Evaluate wallet identity against the newly written snapshot so a freshly
	// proven donor immediately publishes to its shared wallet cache entry.
	donorAccount := *account
	donorAccount.Extra = make(map[string]any, len(account.Extra)+1)
	for k, v := range account.Extra {
		donorAccount.Extra[k] = v
	}
	donorAccount.Extra[UpstreamBillingProbeExtraKey] = snapshot
	if walletKey := upstreamSharedWalletCacheKey(&donorAccount); walletKey != "" {
		s.sharedWalletCache.Store(walletKey, entry)
	}
}

func (s *UpstreamBillingProbeService) evictSharedBalanceOnAuthFailure(
	account *Account,
	target upstreamBillingProbeTarget,
	baseURL string,
) {
	if s == nil || account == nil {
		return
	}
	if exactKey := upstreamExactKeyBalanceCacheKey(account, target, baseURL); exactKey != "" {
		s.sameKeyBalanceCache.Delete(exactKey)
	}
}

func upstreamSharedEntryReusable(ctx context.Context, entry upstreamBalanceSharedEntry, balanceIntervalMinutes int, now time.Time) bool {
	if entry.observedAt.IsZero() || entry.observedAt.After(now) {
		return false
	}
	if batchID := upstreamProbeBatchID(ctx); batchID != "" {
		return entry.batchID == batchID && now.Sub(entry.observedAt) < time.Duration(balanceIntervalMinutes)*time.Minute
	}
	if !upstreamProbeIsAutomated(ctx) {
		return false
	}
	ttl := time.Duration(balanceIntervalMinutes) * time.Minute
	if ttl < upstreamBillingProbeMinIntervalMinutes*time.Minute {
		ttl = upstreamBillingProbeMinIntervalMinutes * time.Minute
	}
	return now.Sub(entry.observedAt) < ttl
}

// tryReuseSharedBalance attempts to satisfy a balance read from a fresh
// observation captured by either:
//  1. An account with the exact same API key, site, headers, proxy, and subsite.
//  2. A sibling account that shares the exact same proven wallet identity
//     (provider + site + user_id + public route + subsite, where BOTH donor and
//     consumer hold valid wallet_route_identity proofs).
//
// In case (2), ONLY shared wallet-level fields (wallet_balance, wallet_used,
// wallet_status, unit metadata) are updated; per-key fields (quota_used,
// quota_limit, key-scoped remaining, unlimited, plan_name, expires_at, windows,
// and this account's own wallet_route_identity) are strictly preserved.
func (s *UpstreamBillingProbeService) tryReuseSharedBalance(
	ctx context.Context,
	account *Account,
	target upstreamBillingProbeTarget,
	baseURL string,
	balanceIntervalMinutes int,
	now time.Time,
	previous *UpstreamBillingProbeSnapshot,
	snapshot *UpstreamBillingProbeSnapshot,
) bool {
	if s == nil || account == nil || snapshot == nil {
		return false
	}
	if !upstreamProbeIsAutomated(ctx) && upstreamProbeBatchID(ctx) == "" {
		return false
	}
	// Accounts with an active custom usage extractor have account-specific
	// endpoints/extractors and must never bypass them via shared probe caches.
	if opsConfiguredCustomUsage(account) {
		return false
	}
	// Never mask a previous auth/IP rejection (401/403) with a cached peer
	// reading: a rejected account must prove recovery directly against the
	// upstream once its backoff elapses.
	if previous != nil && previous.Balance != nil &&
		(previous.Balance.LastError == "invalid_key" || previous.Balance.LastError == "ip_forbidden") {
		return false
	}

	// 1. Exact same API key + resolved route + subsite: full balance payload is identical,
	// unless the current probe already proved a conflicting upstream kind (e.g. relay
	// migrated from New API to Sub2API and /v1/sub2api/billing just succeeded).
	provedKind := ""
	if snapshot.Status == UpstreamBillingProbeStatusOK {
		provedKind = normalizeUpstreamKind(snapshot.UpstreamKind)
	}
	if exactKey := upstreamExactKeyBalanceCacheKey(account, target, baseURL); exactKey != "" {
		if raw, ok := s.sameKeyBalanceCache.Load(exactKey); ok {
			if entry, ok := raw.(upstreamBalanceSharedEntry); ok &&
				entry.donorAccountID != account.ID &&
				entry.source != UpstreamBalanceSourceCustomUsage &&
				(provedKind == "" || entry.upstreamKind == "" || entry.upstreamKind == provedKind) &&
				upstreamSharedEntryReusable(ctx, entry, balanceIntervalMinutes, now) {
				cloned := cloneBalanceData(entry.data)
				// Stamp THIS account's own route proof (includes local platform).
				cloned["wallet_route_identity"] = upstreamWalletRouteProof(account, target, baseURL)
				if provedKind == "" && entry.upstreamKind != "" {
					snapshot.UpstreamKind = entry.upstreamKind
				}
				nextAt := entry.observedAt.Add(nextProbeDelay(balanceIntervalMinutes, 0))
				if !nextAt.After(now) {
					nextAt = now.Add(nextProbeDelay(balanceIntervalMinutes, 0))
				}
				snapshot.Balance = &UpstreamBalanceSnapshot{
					Status:        UpstreamBillingProbeStatusOK,
					Data:          cloned,
					ReceivedAt:    probeTimePtr(entry.observedAt),
					FreshUntil:    probeTimePtr(entry.observedAt.Add(2 * time.Duration(balanceIntervalMinutes) * time.Minute)),
					LastAttemptAt: now,
					NextProbeAt:   probeTimePtr(nextAt),
					HTTPStatus:    entry.httpStatus,
					Source:        entry.source,
				}
				return true
			}
		}
	}

	// 2. Different API key on the same proven shared wallet: consumer must
	// already hold its own valid wallet_route_identity proof and prior OK
	// balance snapshot (never masking an invalid_key/ip_forbidden rejection)
	// so per-key fields are never fabricated or mixed.
	if previous == nil || previous.Balance == nil || previous.Balance.Data == nil || previous.Balance.ReceivedAt == nil {
		return false
	}
	if previous.Balance.Status != UpstreamBillingProbeStatusOK && previous.Balance.Status != UpstreamBillingProbeStatusPending {
		return false
	}
	if previous.Balance.LastError == "invalid_key" || previous.Balance.LastError == "ip_forbidden" {
		return false
	}
	if previous.Balance.Source == UpstreamBalanceSourceCustomUsage {
		return false
	}
	walletKey := upstreamSharedWalletCacheKey(account)
	if walletKey == "" {
		return false
	}
	raw, ok := s.sharedWalletCache.Load(walletKey)
	if !ok {
		return false
	}
	entry, ok := raw.(upstreamBalanceSharedEntry)
	if !ok ||
		entry.donorAccountID == account.ID ||
		entry.source == UpstreamBalanceSourceCustomUsage ||
		!upstreamSharedEntryReusable(ctx, entry, balanceIntervalMinutes, now) {
		return false
	}
	effectiveKind := normalizeUpstreamKind(snapshot.UpstreamKind)
	if effectiveKind == "" {
		effectiveKind = normalizeUpstreamKind(previous.UpstreamKind)
	}
	if effectiveKind != "" && entry.upstreamKind != "" && effectiveKind != entry.upstreamKind {
		return false
	}
	if effectiveKind == "" {
		effectiveKind = entry.upstreamKind
	}
	// Only skip live probing via shared-wallet reuse when this key is purely
	// backed by the shared wallet (no independent per-key quota cap/remaining/
	// subscription windows). Keys with per-key limits must run their own live
	// probe so stale per-key balances are never stamped with fresh timestamps.
	if !canReuseSharedWalletWithoutLiveProbe(effectiveKind, previous.Balance.Data) {
		return false
	}
	donorWalletBalance, hasWallet := opsNumber(entry.data["wallet_balance"])
	if !hasWallet {
		return false
	}

	// Start strictly from THIS account's own previous balance data so per-key
	// metadata (plan_name, expires_at, wallet_route_identity) stays isolated.
	merged := cloneBalanceData(previous.Balance.Data)
	merged["wallet_balance"] = donorWalletBalance
	merged["wallet_status"] = "available"
	if donorWalletUsed, ok := opsNumber(entry.data["wallet_used"]); ok {
		merged["wallet_used"] = donorWalletUsed
	} else {
		delete(merged, "wallet_used")
	}
	for _, field := range []string{"wallet_unit", "unit", "unit_assumed", "quota_per_unit"} {
		if val, exists := entry.data[field]; exists {
			merged[field] = cloneBalanceValue(val)
		}
	}
	// On Sub2API unrestricted wallet-mode keys (no per-key quota_limit or
	// windows), `remaining` mirrors the shared user wallet balance.
	if effectiveKind == UpstreamKindSub2API && isSub2APIWalletModeBalanceData(merged) {
		merged["remaining"] = donorWalletBalance
	}
	// Re-assert THIS account's own authenticated route proof.
	merged["wallet_route_identity"] = upstreamWalletRouteProof(account, target, baseURL)

	if entry.upstreamKind != "" && snapshot.UpstreamKind == "" {
		snapshot.UpstreamKind = entry.upstreamKind
	}
	source := previous.Balance.Source
	if source == "" {
		source = entry.source
	}
	nextAt := entry.observedAt.Add(nextProbeDelay(balanceIntervalMinutes, 0))
	if !nextAt.After(now) {
		nextAt = now.Add(nextProbeDelay(balanceIntervalMinutes, 0))
	}
	snapshot.Balance = &UpstreamBalanceSnapshot{
		Status:        UpstreamBillingProbeStatusOK,
		Data:          merged,
		ReceivedAt:    probeTimePtr(entry.observedAt),
		FreshUntil:    probeTimePtr(entry.observedAt.Add(2 * time.Duration(balanceIntervalMinutes) * time.Minute)),
		LastAttemptAt: now,
		NextProbeAt:   probeTimePtr(nextAt),
		HTTPStatus:    entry.httpStatus,
		Source:        source,
	}
	return true
}

func isSub2APIWalletModeBalanceData(data map[string]any) bool {
	if data == nil {
		return false
	}
	if mode, _ := data["mode"].(string); mode == "quota_limited" {
		return false
	}
	if _, hasQuotaLimit := data["quota_limit"]; hasQuotaLimit {
		return false
	}
	if _, hasWindows := data["windows"]; hasWindows {
		return false
	}
	if unlimited, _ := data["unlimited"].(bool); unlimited {
		return false
	}
	return true
}

// canReuseSharedWalletWithoutLiveProbe reports whether an account's spendable
// balance depends solely on the shared wallet rather than independent per-key
// quotas or windows, making it safe to reuse a sibling's wallet observation and
// advance ReceivedAt/FreshUntil/NextProbeAt without masking stale per-key stats.
func canReuseSharedWalletWithoutLiveProbe(upstreamKind string, data map[string]any) bool {
	if data == nil {
		return false
	}
	if mode, _ := data["mode"].(string); mode == "quota_limited" {
		return false
	}
	if _, hasQuotaLimit := data["quota_limit"]; hasQuotaLimit {
		return false
	}
	if _, hasWindows := data["windows"]; hasWindows {
		return false
	}
	if unlimited, _ := data["unlimited"].(bool); unlimited {
		// On Sub2API, unlimited=true comes from a subscription (-1 remaining),
		// not a shared wallet. On New API, unlimited_quota=true has no per-key
		// remaining cap and is bounded solely by the shared user wallet.
		if upstreamKind == UpstreamKindSub2API {
			return false
		}
		if _, hasRemaining := data["remaining"]; hasRemaining {
			return false
		}
		return true
	}
	if upstreamKind == UpstreamKindSub2API {
		if _, hasQuotaUsed := data["quota_used"]; hasQuotaUsed {
			return false
		}
		return isSub2APIWalletModeBalanceData(data)
	}
	if _, hasRemaining := data["remaining"]; hasRemaining {
		return false
	}
	if _, hasQuotaUsed := data["quota_used"]; hasQuotaUsed {
		return false
	}
	_, hasWallet := opsNumber(data["wallet_balance"])
	return hasWallet
}
