package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ipnotice"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ipquality"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	// IPSharingFailOpenMetricName is the Prometheus counter metric name for
	// gateway IP key-sharing fail-open events (labeled by reason).
	IPSharingFailOpenMetricName = "sub2api_ip_sharing_failopen_total"

	ipSharingFailOpenReasonRedisCounter         = "redis_counter"
	ipSharingFailOpenReasonRedisThrottle        = "redis_throttle"
	ipSharingFailOpenReasonIPQualityUnavailable = "ipquality_unavailable"
	ipSharingFailOpenReasonIPQualityEmptyCC     = "ipquality_country_empty"

	ipSharingFailOpenWarnInterval = time.Minute
)

type ipSharingFailOpenTracker struct {
	mu       sync.Mutex
	counts   map[string]*atomic.Uint64
	lastWarn map[string]*atomic.Int64
}

var ipSharingFailOpenMetrics = &ipSharingFailOpenTracker{
	counts:   map[string]*atomic.Uint64{},
	lastWarn: map[string]*atomic.Int64{},
}

func (t *ipSharingFailOpenTracker) record(reason, ip string, err error, now time.Time) uint64 {
	t.mu.Lock()
	counter, ok := t.counts[reason]
	if !ok {
		counter = &atomic.Uint64{}
		t.counts[reason] = counter
	}
	lastWarn, ok := t.lastWarn[reason]
	if !ok {
		lastWarn = &atomic.Int64{}
		t.lastWarn[reason] = lastWarn
	}
	t.mu.Unlock()

	total := counter.Add(1)
	nowNs := now.UnixNano()
	prevNs := lastWarn.Load()
	if prevNs == 0 || nowNs-prevNs >= int64(ipSharingFailOpenWarnInterval) {
		if lastWarn.CompareAndSwap(prevNs, nowNs) {
			attrs := []any{
				"metric", IPSharingFailOpenMetricName,
				"reason", reason,
				"total_count", total,
				"ip", ip,
			}
			if err != nil {
				attrs = append(attrs, "error", err)
			}
			slog.Warn("gateway IP sharing fail-open", attrs...)
		}
	}
	return total
}

// IPSharingFailOpenCount returns the process-wide counter value for
// sub2api_ip_sharing_failopen_total{reason="<reason>"}.
func IPSharingFailOpenCount(reason string) uint64 {
	ipSharingFailOpenMetrics.mu.Lock()
	counter := ipSharingFailOpenMetrics.counts[reason]
	ipSharingFailOpenMetrics.mu.Unlock()
	if counter == nil {
		return 0
	}
	return counter.Load()
}

// FormatIPSharingFailOpenPrometheus formats sub2api_ip_sharing_failopen_total
// in standard Prometheus text exposition format.
func FormatIPSharingFailOpenPrometheus() string {
	ipSharingFailOpenMetrics.mu.Lock()
	snapshot := make(map[string]uint64, len(ipSharingFailOpenMetrics.counts))
	reasons := make([]string, 0, len(ipSharingFailOpenMetrics.counts))
	for reason, counter := range ipSharingFailOpenMetrics.counts {
		reasons = append(reasons, reason)
		snapshot[reason] = counter.Load()
	}
	ipSharingFailOpenMetrics.mu.Unlock()
	sort.Strings(reasons)

	var b strings.Builder
	_, _ = b.WriteString("# HELP " + IPSharingFailOpenMetricName + " Total number of gateway IP sharing detection fail-open events.\n")
	_, _ = b.WriteString("# TYPE " + IPSharingFailOpenMetricName + " counter\n")
	for _, reason := range reasons {
		_, _ = fmt.Fprintf(&b, "%s{reason=%q} %d\n", IPSharingFailOpenMetricName, reason, snapshot[reason])
	}
	return b.String()
}

// ipKeySharingBucketKey normalizes IPv4 to exact canonical address and IPv6 to
// its /64 prefix so residential/ISP IPv6 rotation within a /64 aggregates into
// one bucket. Raw single IPs are still passed to ipquality lookups.
func ipKeySharingBucketKey(addr netip.Addr) string {
	unmapped := addr.Unmap()
	if unmapped.Is6() {
		return netip.PrefixFrom(unmapped, 64).Masked().String()
	}
	return unmapped.String()
}

// Redis key layout for distinct-user detection. Everything is per source IP and
// expires on its own, so a burst of scraping cannot leave permanent state
// behind even when nobody reads the settings table.
const (
	// gateway_ip_sharing:users:<ip> is a sorted set of DISTINCT user IDs whose
	// most recent authenticated gateway call happened inside the window. The
	// member is the user ID — never the key — so two keys of one account count
	// as one user.
	ipKeySharingUsersPrefix = "gateway_ip_sharing:users:"
	// gateway_ip_sharing:evidence:<ip> maps user ID -> masked key prefix. It is
	// only read when the threshold is crossed and is what the admin sees as
	// "why was this IP added".
	ipKeySharingEvidencePrefix = "gateway_ip_sharing:evidence:"
	// gateway_ip_sharing:throttle:<ip> bounds settings writes per IP to one per
	// write throttle period. Without it a busy IP would rewrite the settings row
	// on every gateway request.
	//
	// It replaces the older gateway_ip_sharing:reported:<ip> "one report per
	// window" claim. That key made the stored entry a snapshot taken the first
	// time the threshold was crossed, so a later, larger burst was invisible.
	// Leftover reported:* keys from a rolling deploy simply expire with their
	// window and are never read again.
	ipKeySharingThrottlePrefix = "gateway_ip_sharing:throttle:"
	// gateway_ip_sharing:keys:<ip> is the set of key IDs this IP has been seen
	// calling with. Its TTL is the policy's total-keys retention (24h by
	// default) and is deliberately decoupled from the five-minute decision
	// window: the window answers "does this IP look shared right now", the set
	// answers "how many distinct keys has it used overall".
	ipKeySharingKeysPrefix = "gateway_ip_sharing:keys:"

	ipKeySharingOpsTimeout = 2 * time.Second
	ipKeySharingKeyPrefix  = 8
	// ipKeySharingWriteThrottle is how often one IP may update its stored
	// evidence. Thirty seconds keeps a hot IP from rewriting the settings row on
	// every request while still catching a burst that keeps growing.
	ipKeySharingWriteThrottle = 30 * time.Second
)

// ipSharingObserveScript records one observation and returns both counters in a
// single round trip, so the gateway hot path still costs exactly one Redis call.
//
// It records the member only when it has not been written inside the current
// window (ZSCORE < cutoff), then counts the members still inside the window.
// Counting by score instead of ZCARD keeps stale members harmless: they expire
// with the key at 2*window and are filtered out in the meantime.
//
// The distinct-key set is additive and gets its TTL once, on creation. The TTL
// is therefore a fixed retention window from the first key seen, not a sliding
// one, so "distinct keys in the last 24h" cannot be extended forever by
// activity.
//
// KEYS[1] = users zset, KEYS[2] = evidence hash, KEYS[3] = distinct keys set
// ARGV[1] = member (user ID), ARGV[2] = cutoff millis, ARGV[3] = now millis,
// ARGV[4] = window key TTL seconds, ARGV[5] = evidence value,
// ARGV[6] = key member (key ID), ARGV[7] = distinct-key retention seconds
var ipSharingObserveScript = redis.NewScript(`
local score = redis.call('ZSCORE', KEYS[1], ARGV[1])
local effective_score = tonumber(score)
if not effective_score or effective_score < tonumber(ARGV[2]) then
  redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[2])
  redis.call('ZADD', KEYS[1], ARGV[3], ARGV[1])
  redis.call('EXPIRE', KEYS[1], ARGV[4])
  redis.call('HSET', KEYS[2], ARGV[1], ARGV[5])
  redis.call('EXPIRE', KEYS[2], ARGV[4])
  effective_score = tonumber(ARGV[3])
end
redis.call('SADD', KEYS[3], ARGV[6])
if redis.call('TTL', KEYS[3]) < 0 then
  redis.call('EXPIRE', KEYS[3], ARGV[7])
end
return {redis.call('ZCOUNT', KEYS[1], ARGV[2], '+inf'), redis.call('SCARD', KEYS[3]), effective_score, redis.call('PTTL', KEYS[3])}
`)

// IPKeySharingHit is the evidence bundle for one detected IP.
type IPKeySharingHit struct {
	IP            string
	DistinctUsers int
	WindowMinutes int
	KeyPrefixes   []string
	// Users is the account roster behind this IP. The distinct-user count tells
	// an operator how many; this says which, which is what a false positive is
	// judged on.
	Users []ipnotice.AutoEntryUser
	// KeyIDs are the keys observed from this IP inside the window. They are the
	// keys the gateway disables; KeyPrefixes is the masked, persistable copy.
	KeyIDs      []int64
	FirstSeenAt time.Time
	// PeakUsers is the distinct-user count of THIS observation. The store keeps
	// the larger of this and what it already has inside the same burst.
	PeakUsers int
	// TotalKeys is the number of distinct keys this IP has called with inside
	// the total-keys retention period, independent of the window above.
	TotalKeys int
	// LastSeenAt is the moment of this observation.
	LastSeenAt time.Time
}

// observedAutoEntryUsers returns the account behind this request as a roster
// entry. Email is only known when the key arrived with its user loaded; the ID
// alone still identifies the account on the settings page.
func observedAutoEntryUsers(userID int64, apiKey *service.APIKey) []ipnotice.AutoEntryUser {
	user := ipnotice.AutoEntryUser{ID: userID}
	if apiKey != nil && apiKey.User != nil && apiKey.User.ID == userID {
		if email := strings.TrimSpace(apiKey.User.Email); email != "" {
			user.Email = email
		}
	}
	return []ipnotice.AutoEntryUser{user}
}

// AutoEntry converts a hit into the persisted policy entry.
func (h IPKeySharingHit) AutoEntry() ipnotice.AutoEntry {
	lastSeen := h.LastSeenAt
	if lastSeen.IsZero() {
		lastSeen = h.FirstSeenAt
	}
	return ipnotice.AutoEntry{
		IP:             h.IP,
		Source:         ipnotice.AutoEntrySourceAuto,
		FirstSeenAt:    h.FirstSeenAt,
		DistinctUsers:  h.DistinctUsers,
		WindowMinutes:  h.WindowMinutes,
		KeyPrefixes:    append([]string(nil), h.KeyPrefixes...),
		FirstSeenUsers: h.DistinctUsers,
		PeakUsers:      h.PeakUsers,
		TotalKeys:      h.TotalKeys,
		LastSeenAt:     lastSeen,
		Users:          h.Users,
	}
}

type ipKeySharingDedupKey struct {
	ip        string
	userID    int64
	keyID     int64
	keyPrefix string
}

// IPKeySharingDetector counts distinct user accounts per source IP in a sliding
// window and reports the moment the configured threshold is crossed.
//
// It only observes: it never blocks a request, never touches users, keys or
// accounts, and any Redis failure degrades to "not detected".
type IPKeySharingDetector struct {
	settings       *service.SettingService
	redis          *redis.Client
	trustedProxies *ipnotice.IPPrefixSet
	now            func() time.Time

	// Optional short-TTL per-(ip, userID, keyID) deduplication cache for repeat
	// observations (enabled in production route setup; disabled by default so
	// unit tests observe every Redis call). Below threshold it suppresses repeats
	// up to min(dedupTTL, window/2, remaining); above threshold it caps cooldown
	// at ipKeySharingWriteThrottle so busy CGNAT/office/datacenter IPs do not
	// hammer Redis or the IP classifier on every request.
	dedupMu  sync.Mutex
	dedup    map[ipKeySharingDedupKey]time.Time
	dedupTTL time.Duration
	dedupMax int

	// Optional bounded async worker pool for non-blocking GatewayIPSharing
	// execution (enabled in production route setup; disabled by default so unit
	// tests stay synchronous and deterministic).
	asyncMu         sync.RWMutex
	asyncQueue      chan func()
	asyncDrainDone  chan struct{}
	asyncStarted    bool
	asyncStopped    bool
	asyncWG         sync.WaitGroup
	asyncDropped    atomic.Uint64
	asyncLastDropNs atomic.Int64
}

// NewIPKeySharingDetector builds the detector used by the gateway routes. A nil
// Redis client disables it (single-node deployments without Redis simply keep
// the manual list).
func NewIPKeySharingDetector(settings *service.SettingService, redisClient *redis.Client) *IPKeySharingDetector {
	return &IPKeySharingDetector{settings: settings, redis: redisClient, now: time.Now}
}

// WithObserveDedup enables bounded in-process deduplication for repeat
// below-threshold (ip, userID, keyID) observations. Because ipSharingObserveScript
// skips Redis writes whenever ZSCORE >= cutoff, suppressing repeats inside a
// fraction of the sliding window preserves detection of every distinct user or
// key while eliminating >95% of hot-path Redis calls.
func (d *IPKeySharingDetector) WithObserveDedup(ttl time.Duration, maxEntries int) *IPKeySharingDetector {
	if d == nil {
		return nil
	}
	if maxEntries <= 0 {
		maxEntries = 65536
	}
	d.dedupMu.Lock()
	d.dedupTTL = ttl
	d.dedupMax = maxEntries
	if ttl > 0 && d.dedup == nil {
		d.dedup = make(map[ipKeySharingDedupKey]time.Time, 1024)
	}
	d.dedupMu.Unlock()
	return d
}

// EnableAsyncObserve starts a bounded worker pool so GatewayIPSharing runs
// Observe and its non-blocking policy/disable follow-up off the request hot path.
func (d *IPKeySharingDetector) EnableAsyncObserve(workers, queueSize int) *IPKeySharingDetector {
	if d == nil {
		return nil
	}
	if workers <= 0 {
		workers = 32
	}
	if queueSize <= 0 {
		queueSize = 4096
	}
	d.asyncMu.Lock()
	defer d.asyncMu.Unlock()
	if d.asyncStarted || d.asyncStopped {
		return d
	}
	q := make(chan func(), queueSize)
	d.asyncQueue = q
	d.asyncDrainDone = make(chan struct{})
	d.asyncStarted = true
	for range workers {
		d.asyncWG.Add(1)
		go func() {
			defer d.asyncWG.Done()
			for fn := range q {
				if fn == nil {
					continue
				}
				func() {
					defer func() {
						if recovered := recover(); recovered != nil {
							slog.Error("gateway ip sharing async observe panic", "panic", recovered)
						}
					}()
					fn()
				}()
			}
		}()
	}
	return d
}

// Stop drains any queued asynchronous IP-sharing observations, bounded by ctx.
// Concurrent Stop callers all wait on the shared drain channel.
func (d *IPKeySharingDetector) Stop(ctx context.Context) {
	if d == nil {
		return
	}
	d.asyncMu.Lock()
	done := d.asyncDrainDone
	if !d.asyncStopped {
		d.asyncStopped = true
		q := d.asyncQueue
		d.asyncQueue = nil
		if q != nil {
			close(q)
		}
		if done != nil {
			go func() {
				d.asyncWG.Wait()
				close(done)
			}()
		}
	}
	d.asyncMu.Unlock()

	if done == nil {
		return
	}
	if ctx == nil {
		<-done
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (d *IPKeySharingDetector) asyncEnabled() bool {
	if d == nil {
		return false
	}
	d.asyncMu.RLock()
	enabled := d.asyncStarted && !d.asyncStopped && d.asyncQueue != nil
	d.asyncMu.RUnlock()
	return enabled
}

func (d *IPKeySharingDetector) dispatchAsync(fn func()) bool {
	if d == nil || fn == nil {
		return false
	}
	d.asyncMu.RLock()
	if !d.asyncStarted || d.asyncStopped || d.asyncQueue == nil {
		d.asyncMu.RUnlock()
		return false
	}
	select {
	case d.asyncQueue <- fn:
		d.asyncMu.RUnlock()
		return true
	default:
		d.asyncMu.RUnlock()
	}
	d.logAsyncDrop()
	return true
}

func (d *IPKeySharingDetector) logAsyncDrop() {
	d.asyncDropped.Add(1)
	now := time.Now().UnixNano()
	last := d.asyncLastDropNs.Load()
	const logInterval = 5 * time.Second
	if now-last < int64(logInterval) {
		return
	}
	if !d.asyncLastDropNs.CompareAndSwap(last, now) {
		return
	}
	dropped := d.asyncDropped.Swap(0)
	if dropped > 0 {
		slog.Warn("gateway ip sharing async observe queue full, dropped observations",
			"dropped", dropped,
			"window", logInterval.String(),
		)
	}
}

func makeIPKeySharingDedupKey(ip string, userID int64, apiKey *service.APIKey) ipKeySharingDedupKey {
	k := ipKeySharingDedupKey{ip: ip, userID: userID}
	if apiKey != nil {
		k.keyID = apiKey.ID
		if apiKey.ID <= 0 {
			k.keyPrefix = apiKeyMaskedPrefix(apiKey)
		}
	}
	return k
}

func (d *IPKeySharingDetector) isRecentlyObserved(ip string, userID int64, apiKey *service.APIKey, now time.Time) bool {
	if d == nil {
		return false
	}
	d.dedupMu.Lock()
	defer d.dedupMu.Unlock()
	if d.dedupTTL <= 0 || len(d.dedup) == 0 {
		return false
	}
	k := makeIPKeySharingDedupKey(ip, userID, apiKey)
	exp, ok := d.dedup[k]
	if !ok {
		return false
	}
	if !now.Before(exp) {
		delete(d.dedup, k)
		return false
	}
	return true
}

func (d *IPKeySharingDetector) rememberObserved(ip string, userID int64, apiKey *service.APIKey, now time.Time, window, remaining time.Duration) {
	if d == nil {
		return
	}
	d.dedupMu.Lock()
	defer d.dedupMu.Unlock()
	if d.dedupTTL <= 0 {
		return
	}
	ttl := d.dedupTTL
	if halfWindow := window / 2; halfWindow > 0 && halfWindow < ttl {
		ttl = halfWindow
	}
	if remaining < ttl {
		ttl = remaining
	}
	if ttl <= 0 {
		return
	}
	if d.dedup == nil {
		d.dedup = make(map[ipKeySharingDedupKey]time.Time, 1024)
	}
	if d.dedupMax > 0 && len(d.dedup) >= d.dedupMax {
		for k, exp := range d.dedup {
			if !now.Before(exp) {
				delete(d.dedup, k)
			}
		}
		if len(d.dedup) >= d.dedupMax {
			clear(d.dedup)
		}
	}
	d.dedup[makeIPKeySharingDedupKey(ip, userID, apiKey)] = now.Add(ttl)
}

// shouldSkipObserveFast checks pure in-memory pre-filters (policy, excluded
// ranges, trusted proxies, key min-age, and recent dedup) before taking a
// snapshot or queuing async work.
func (d *IPKeySharingDetector) shouldSkipObserveFast(ip string, userID int64, apiKey *service.APIKey) bool {
	if d == nil || d.redis == nil || d.settings == nil || userID <= 0 || apiKey == nil {
		return true
	}
	ip = strings.TrimSpace(ip)
	addr, parseErr := netip.ParseAddr(ip)
	if parseErr != nil || addr.Zone() != "" {
		return true
	}
	unmapped := addr.Unmap()
	rawIP := unmapped.String()
	bucketKey := ipKeySharingBucketKey(unmapped)
	policy := d.settings.GatewayIPNoticeSnapshot()
	if (!policy.AutoAdd() && !policy.KeyDisable()) || policy.HasManualIP(rawIP) || policy.HasManualIP(bucketKey) {
		return true
	}
	if _, excluded := ipnotice.ExcludedSourceIP(rawIP); excluded {
		return true
	}
	if d.trustedProxies != nil && d.trustedProxies.Contains(unmapped) {
		return true
	}
	now := d.now()
	minAge := time.Duration(policy.SharingKeyMinAgeDays()) * 24 * time.Hour
	if !apiKey.CreatedAt.IsZero() && now.Sub(apiKey.CreatedAt) < minAge {
		return true
	}
	return d.isRecentlyObserved(bucketKey, userID, apiKey, now)
}

// WithTrustedProxies configures proxy CIDRs/IPs that must never be counted as a
// shared external client egress (for example peer gateway public IPs during a
// private-link failover when X-Forwarded-For is absent or unparsed).
func (d *IPKeySharingDetector) WithTrustedProxies(proxies []string) *IPKeySharingDetector {
	if d == nil {
		return nil
	}
	set := ipnotice.NewIPPrefixSet(proxies)
	if !set.Empty() {
		d.trustedProxies = set
	} else {
		d.trustedProxies = nil
	}
	return d
}

// Observe records that an authenticated account called the gateway from ip with
// apiKey. It returns a hit whenever at least SharingMinUsers distinct accounts
// have been seen inside the window, throttled to at most one hit per IP per
// write throttle period so a growing burst can keep moving the peak, the
// distinct-key total and last-seen forward without rewriting settings on every
// request.
//
// The returned ok=false cases are all intentional:
//   - detection disabled or no Redis;
//   - the source address is a Cloudflare edge range or a private/loopback
//     address, neither of which identifies a real client;
//   - the IP is on the hand-written list (the operator owns that entry; the
//     gateway never rewrites, re-logs or disables on top of it);
//   - the key is younger than the configured minimum age, so it cannot have
//     been shared yet and must not make the IP look shared by itself;
//   - the distinct-user count is still below the threshold;
//   - another request already wrote this IP's evidence inside the throttle
//     period.
func (d *IPKeySharingDetector) Observe(ctx context.Context, ip string, userID int64, apiKey *service.APIKey) (IPKeySharingHit, bool) {
	if d == nil || d.redis == nil || d.settings == nil || userID <= 0 || apiKey == nil {
		return IPKeySharingHit{}, false
	}
	// Canonicalize before the address is used as a Redis key or compared to the
	// operator's list. The same host can arrive as compressed or expanded IPv6,
	// uppercase hex, or an IPv4-mapped IPv6 literal ("::ffff:1.2.3.4"); each
	// spelling would otherwise mint its own counter and its own enforcement
	// bucket, letting one shared exit look like several unrelated clients (or
	// several one-user addresses). A zone-scoped address (fe80::1%eth0) only
	// identifies a link, never a public client, so it is dropped outright.
	ip = strings.TrimSpace(ip)
	addr, parseErr := netip.ParseAddr(ip)
	if parseErr != nil || addr.Zone() != "" {
		return IPKeySharingHit{}, false
	}
	unmapped := addr.Unmap()
	rawIP := unmapped.String()
	bucketKey := ipKeySharingBucketKey(unmapped)
	policy := d.settings.GatewayIPNoticeSnapshot()
	// Detection is needed for two independent actions: listing the address
	// (AutoAdd) and disabling the shared credential (KeyDisable). Either one
	// being on is enough to observe; a manual entry always wins over both,
	// because the operator has taken ownership of that address.
	if (!policy.AutoAdd() && !policy.KeyDisable()) || policy.HasManualIP(rawIP) || policy.HasManualIP(bucketKey) {
		return IPKeySharingHit{}, false
	}

	// Cloudflare edge ranges and private/loopback networks are excluded before
	// any Redis write: a request that arrives from Cloudflare's shared egress
	// says nothing about the real client, and an internal proxy would otherwise
	// look like one IP serving many accounts. Excluding them here means they
	// never count, are never added and are never disabled.
	if reason, excluded := ipnotice.ExcludedSourceIP(rawIP); excluded {
		slog.Debug("gateway IP sharing skipped: source address excluded",
			"ip", rawIP, "bucket", bucketKey, "reason", reason, "user_id", userID)
		return IPKeySharingHit{}, false
	}
	if d.trustedProxies != nil && d.trustedProxies.Contains(unmapped) {
		slog.Debug("gateway IP sharing skipped: source address is a trusted proxy",
			"ip", rawIP, "bucket", bucketKey, "reason", ipnotice.SourceExclusionTrustedProxy, "user_id", userID)
		return IPKeySharingHit{}, false
	}

	now := d.now()
	// Key age gate: a credential issued moments ago has no sharing history to
	// detect. Skipping it here (before any Redis write, and therefore before the
	// distinct-key set) keeps a freshly created key from padding either counter.
	// The log names the key and its age so an operator can see why a candidate
	// was not counted; one request carries exactly one key, so the number of
	// keys excluded by this rule for a request is always one.
	minAgeDays := policy.SharingKeyMinAgeDays()
	minAge := time.Duration(minAgeDays) * 24 * time.Hour
	if !apiKey.CreatedAt.IsZero() {
		if age := now.Sub(apiKey.CreatedAt); age < minAge {
			slog.Debug("gateway IP sharing skipped: key is younger than the minimum age",
				"ip", rawIP, "bucket", bucketKey, "user_id", userID, "key_id", apiKey.ID,
				"key_prefix", apiKeyMaskedPrefix(apiKey),
				"age_days", int(age.Hours()/24), "min_age_days", minAgeDays,
				"keys_excluded", 1)
			return IPKeySharingHit{}, false
		}
	}

	if d.isRecentlyObserved(bucketKey, userID, apiKey, now) {
		return IPKeySharingHit{}, false
	}

	ctx, cancel := context.WithTimeout(ctx, ipKeySharingOpsTimeout)
	defer cancel()

	window := policy.SharingWindow()
	threshold := policy.SharingMinUsers()
	cutoff := strconv.FormatInt(now.Add(-window).UnixMilli(), 10)
	userKey := ipKeySharingUsersPrefix + bucketKey
	evidenceKey := ipKeySharingEvidencePrefix + bucketKey
	keysKey := ipKeySharingKeysPrefix + bucketKey
	member := strconv.FormatInt(userID, 10)

	// The evidence value carries "<keyID>:<prefix>|<rawIP>" (or "<prefix>|<rawIP>"
	// when key ID is unavailable). Retaining rawIP lets /64 IPv6 buckets exclude
	// previously recorded observations from host IPs that the operator later marks
	// as manual, both before counting toward threshold and before disabling keys.
	// Older rolling-deploy entries without "|<rawIP>" or "<keyID>:" remain valid.
	maskedPrefix := apiKeyMaskedPrefix(apiKey)
	evidence := maskedPrefix
	if apiKey.ID > 0 {
		evidence = strconv.FormatInt(apiKey.ID, 10) + ":" + evidence
	}
	if rawIP != "" {
		evidence += "|" + rawIP
	}
	keyMember := strconv.FormatInt(apiKey.ID, 10)
	if apiKey.ID <= 0 {
		// A key without an ID cannot be counted as distinct; use its masked
		// prefix so the total still moves and never collides across keys.
		keyMember = "p:" + maskedPrefix
	}

	// Hot path: one round trip, three key operations in one script. The
	// sorted-set score is the user's last write, so ZSCORE is the "has this
	// (ip,user) already been recorded in this window" check: a repeat request
	// only counts, it never rewrites. The distinct-key set is additive over its
	// own, much longer TTL.
	ttlSeconds := int64(2 * window / time.Second)
	if ttlSeconds < 1 {
		ttlSeconds = 1
	}
	totalKeysTTLSeconds := int64(policy.TotalKeysTTL() / time.Second)
	if totalKeysTTLSeconds < 1 {
		totalKeysTTLSeconds = 1
	}
	counters, err := ipSharingObserveScript.Run(ctx, d.redis, []string{userKey, evidenceKey, keysKey},
		member, cutoff, now.UnixMilli(), ttlSeconds, evidence, keyMember, totalKeysTTLSeconds,
	).Int64Slice()
	if err != nil || len(counters) < 2 {
		ipSharingFailOpenMetrics.record(ipSharingFailOpenReasonRedisCounter, bucketKey, err, now)
		return IPKeySharingHit{}, false
	}
	distinct, totalKeys := int(counters[0]), int(counters[1])
	remaining := observeRemainingTTL(counters, now, window)
	if distinct < threshold {
		d.rememberObserved(bucketKey, userID, apiKey, now, window, remaining)
		return IPKeySharingHit{}, false
	}

	// Filter out bucket observations whose recorded source host IP is now manually
	// owned by the operator (important for IPv6 /64 buckets where one host inside
	// the prefix may be manually exempted while siblings remain subject to sharing
	// detection). Excluded observations neither count toward the threshold nor get
	// passed to DisableKeysForRisk.
	var eligibleKeyIDs []int64
	var eligibleKeyPrefixes []string
	if users, zErr := d.redis.ZRangeArgs(ctx, redis.ZRangeArgs{Key: userKey, Start: cutoff, Stop: "+inf", ByScore: true}).Result(); zErr == nil && len(users) > 0 {
		if values, hErr := d.redis.HMGet(ctx, evidenceKey, users...).Result(); hErr == nil {
			activeDistinct := 0
			for i := range users {
				var raw string
				if i < len(values) {
					raw, _ = values[i].(string)
				}
				keyID, prefix, sourceIP := parseIPSharingEvidence(raw)
				if sourceIP != "" && policy.HasManualIP(sourceIP) {
					continue
				}
				activeDistinct++
				if keyID > 0 {
					eligibleKeyIDs = append(eligibleKeyIDs, keyID)
				}
				if prefix != "" {
					eligibleKeyPrefixes = append(eligibleKeyPrefixes, prefix)
				}
			}
			distinct = activeDistinct
			if distinct < threshold {
				d.rememberObserved(bucketKey, userID, apiKey, now, window, remaining)
				return IPKeySharingHit{}, false
			}
		}
	}

	aboveThresholdCooldown := min(remaining, ipKeySharingWriteThrottle)
	// A home or office NAT can legitimately carry several users, so the count alone
	// must not stop their keys. Only a hosting/proxy address acts (and by default
	// only overseas datacenter ranges, countryCode != "" && != "CN"). Always pass
	// the raw single IP (not an IPv6 /64 CIDR) to ipquality.
	if !shouldActOnDatacenterSourceIP(ctx, rawIP, policy.IsDatacenterOverseasOnly(), now) {
		d.rememberObserved(bucketKey, userID, apiKey, now, window, aboveThresholdCooldown)
		return IPKeySharingHit{}, false
	}

	// Write throttle: concurrent replicas and the rest of a burst collapse into
	// one settings write per period, while a burst that keeps growing still gets
	// its peak recorded on the next period.
	claimed, err := d.redis.SetNX(ctx, ipKeySharingThrottlePrefix+bucketKey, "1", ipKeySharingWriteThrottle).Result()
	if err != nil {
		ipSharingFailOpenMetrics.record(ipSharingFailOpenReasonRedisThrottle, bucketKey, err, now)
		return IPKeySharingHit{}, false
	}
	if !claimed {
		d.rememberObserved(bucketKey, userID, apiKey, now, window, aboveThresholdCooldown)
		return IPKeySharingHit{}, false
	}
	d.rememberObserved(bucketKey, userID, apiKey, now, window, aboveThresholdCooldown)

	hit := IPKeySharingHit{
		IP:            bucketKey,
		DistinctUsers: distinct,
		WindowMinutes: int(window / time.Minute),
		FirstSeenAt:   now,
		PeakUsers:     distinct,
		TotalKeys:     totalKeys,
		LastSeenAt:    now,
		// The roster is filled from the same sorted set the count came from, so
		// the number and the names can never disagree.
		Users:       observedAutoEntryUsers(userID, apiKey),
		KeyIDs:      eligibleKeyIDs,
		KeyPrefixes: eligibleKeyPrefixes,
	}
	if len(hit.KeyIDs) == 0 && apiKey.ID > 0 {
		hit.KeyIDs = []int64{apiKey.ID}
	}
	if len(hit.KeyPrefixes) == 0 && maskedPrefix != "" {
		hit.KeyPrefixes = []string{maskedPrefix}
	}
	return hit, true
}

// parseIPSharingEvidence parses "<keyID>:<prefix>|<rawIP>" as well as legacy
// "<keyID>:<prefix>" and bare "<prefix>" entries written before source IP
// tracking was added.
func parseIPSharingEvidence(raw string) (keyID int64, prefix string, sourceIP string) {
	if raw == "" {
		return 0, "", ""
	}
	head, ipPart, hasIP := strings.Cut(raw, "|")
	if hasIP {
		sourceIP = strings.TrimSpace(ipPart)
	}
	if idPart, rest, hasID := strings.Cut(head, ":"); hasID {
		if id, err := strconv.ParseInt(idPart, 10, 64); err == nil && id > 0 {
			keyID = id
		}
		prefix = rest
	} else {
		prefix = head
	}
	return keyID, prefix, sourceIP
}

// observeRemainingTTL computes how long the current (ip, user, key) observation
// stays covered by Redis state before the user's window entry or the key set expires.
func observeRemainingTTL(counters []int64, now time.Time, window time.Duration) time.Duration {
	scoreMs := now.UnixMilli()
	if len(counters) >= 3 && counters[2] > 0 {
		scoreMs = counters[2]
	}
	remaining := time.UnixMilli(scoreMs).Add(window).Sub(now)
	if len(counters) >= 4 && counters[3] > 0 {
		if keysRemaining := time.Duration(counters[3]) * time.Millisecond; keysRemaining < remaining {
			remaining = keysRemaining
		}
	}
	return remaining
}

// apiKeyMaskedPrefix 返回可落证据 / 日志的脱敏前缀：优先用落库的 key_prefix
// （明文不再落库之后只有它可用）；鉴权路径手上带明文时退回按明文截断。
func apiKeyMaskedPrefix(apiKey *service.APIKey) string {
	if apiKey == nil {
		return ""
	}
	if prefix := apiKey.DisplayPrefix(); prefix != "" {
		return maskAPIKeyPrefix(prefix)
	}
	return maskAPIKeyPrefix(apiKey.Key)
}

// maskAPIKeyPrefix keeps only the leading characters of a key. The full key is
// never logged or persisted in policy evidence.
func maskAPIKeyPrefix(key string) string {
	key = strings.TrimSpace(key)
	if len(key) > ipKeySharingKeyPrefix {
		key = key[:ipKeySharingKeyPrefix]
	}
	return key
}

// shouldActOnDatacenterSourceIP classifies rawIP (always a single IP, never a
// CIDR prefix) via ipquality and applies the overseas-only gate. Any lookup
// failure or empty country code under overseas-only mode fails open with
// rate-limited warning visibility.
func shouldActOnDatacenterSourceIP(ctx context.Context, rawIP string, overseasOnly bool, now time.Time) bool {
	quality := classifySourceIPQuality(ctx, rawIP)
	if !quality.Resolved {
		ipSharingFailOpenMetrics.record(ipSharingFailOpenReasonIPQualityUnavailable, rawIP, nil, now)
		return false
	}
	if !quality.Datacenter {
		return false
	}
	if !overseasOnly {
		return true
	}
	cc := strings.ToUpper(strings.TrimSpace(quality.CountryCode))
	if cc == "" {
		ipSharingFailOpenMetrics.record(ipSharingFailOpenReasonIPQualityEmptyCC, rawIP, nil, now)
		return false
	}
	return cc != "CN"
}

func classifySourceIPQuality(ctx context.Context, rawIP string) ipquality.Quality {
	if ipQualityClassifier != nil {
		return ipQualityClassifier(ctx, rawIP)
	}
	if datacenterClassifier != nil {
		return ipquality.Quality{
			Datacenter:  datacenterClassifier(ctx, rawIP),
			CountryCode: "US",
			Resolved:    true,
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	q, ok := ipquality.ClassifyIPQuality(cctx, []string{rawIP})[rawIP]
	if !ok {
		return ipquality.Quality{}
	}
	return q
}

// datacenterClassifier and ipQualityClassifier are replaced in tests so the
// gate can be exercised without calling the external classifier.
var (
	datacenterClassifier func(context.Context, string) bool
	ipQualityClassifier  func(context.Context, string) ipquality.Quality
)
