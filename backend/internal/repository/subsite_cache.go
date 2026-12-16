package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	subsiteChangedChannel           = "subsite:changed"
	subsiteOAuthTicketKeyPrefix     = "subsite:oauth:ticket:"
	subsiteTLSAskDomainKeyPrefix    = "subsite:tls_ask:domain:"
	subsiteTLSAskGlobalKeyPrefix    = "subsite:tls_ask:global:"
	subsiteTLSAskWCBaseKeyPrefix    = "subsite:tls_ask:wc_base:"
	subsiteTLSIssuedKeyPrefix       = "subsite:tls_issued:"
	subsiteWildcardClaimKeyPrefix   = "subsite:wildcard:claim:"
	subsiteDomainDeleteCDKeyPrefix  = "subsite:domain:del_cd:"
	subsiteTLSAskDomainWindowSecs   = 24 * 60 * 60
	subsiteTLSAskGlobalWindowSecs   = 60
	subsiteSecurityVersionKeyPrefix = "subsite:security:ver:"
	subsiteSecurityVersionTTL       = 7 * 24 * time.Hour
)

// Hoisted package-level Lua script for single-key atomic daily counter enforcement.
var subsiteDailyCounterScript = redis.NewScript(`
local key = KEYS[1]
local limit = tonumber(ARGV[1])
local ttl = tonumber(ARGV[2])

local cur = tonumber(redis.call('GET', key) or '0')
if cur >= limit then
    return 0
end
local nextVal = redis.call('INCR', key)
if nextVal == 1 then
    redis.call('EXPIRE', key, ttl)
end
return 1
`)

// Hoisted package-level Lua script to roll back a reserved daily claim slot when DB creation fails.
var subsiteDailyCounterDecrementScript = redis.NewScript(`
local key = KEYS[1]
local cur = tonumber(redis.call('GET', key) or '0')
if cur > 0 then
    return redis.call('DECR', key)
end
return 0
`)

// Hoisted package-level Lua script for deduplicated per-(baseDomain, day) domain set caps.
// Retries or multi-node TLS asks for an already-admitted domain today succeed without consuming
// an additional slot out of the daily base-domain new-certificate budget.
var subsiteDailyDomainSetScript = redis.NewScript(`
local key = KEYS[1]
local domain = ARGV[1]
local limit = tonumber(ARGV[2])
local ttl = tonumber(ARGV[3])

if redis.call('SISMEMBER', key, domain) == 1 then
    return 1
end
local cur = tonumber(redis.call('SCARD', key) or '0')
if cur >= limit then
    return 0
end
local added = redis.call('SADD', key, domain)
if added == 1 and cur == 0 then
    redis.call('EXPIRE', key, ttl)
elseif redis.call('TTL', key) < 0 then
    redis.call('EXPIRE', key, ttl)
end
return 1
`)

// Hoisted package-level Lua script so we never send raw EVAL per call (AGENTS.md invariant).
// Atomically checks and increments both per-domain 24h counter and global 1m counter;
// if either limit is exceeded, neither counter is left incremented above limit.
var subsiteTLSAskRateLimitScript = redis.NewScript(`
local domainKey = KEYS[1]
local globalKey = KEYS[2]
local domainLimit = tonumber(ARGV[1])
local globalLimit = tonumber(ARGV[2])
local domainTTL = tonumber(ARGV[3])
local globalTTL = tonumber(ARGV[4])

local curDomain = tonumber(redis.call('GET', domainKey) or '0')
if curDomain >= domainLimit then
    return 0
end
local curGlobal = tonumber(redis.call('GET', globalKey) or '0')
if curGlobal >= globalLimit then
    return 0
end

local nextDomain = redis.call('INCR', domainKey)
if nextDomain == 1 then
    redis.call('EXPIRE', domainKey, domainTTL)
end
local nextGlobal = redis.call('INCR', globalKey)
if nextGlobal == 1 then
    redis.call('EXPIRE', globalKey, globalTTL)
end
return 1
`)

type subsiteCacheBus struct {
	rdb *redis.Client
}

// NewSubsiteCacheBus builds the Redis Pub/Sub cross-instance invalidation bus for subsites.
func NewSubsiteCacheBus(rdb *redis.Client) service.SubsiteCacheBus {
	if rdb == nil {
		return nil
	}
	return &subsiteCacheBus{rdb: rdb}
}

func (b *subsiteCacheBus) PublishSubsiteChanged(ctx context.Context) error {
	return b.rdb.Publish(ctx, subsiteChangedChannel, "subsite-changed").Err()
}

func (b *subsiteCacheBus) SubscribeSubsiteChanged(ctx context.Context, handler func()) error {
	if handler == nil {
		return nil
	}
	pubsub := b.rdb.Subscribe(ctx, subsiteChangedChannel)
	if _, err := pubsub.Receive(ctx); err != nil {
		_ = pubsub.Close()
		return fmt.Errorf("subscribe to subsite changed: %w", err)
	}
	defer func() {
		if err := pubsub.Close(); err != nil {
			log.Printf("Warning: failed to close subsite cache invalidation pubsub: %v", err)
		}
	}()

	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-ch:
			if !ok {
				return nil
			}
			handler()
		}
	}
}

type subsiteTLSRateLimiter struct {
	rdb *redis.Client
}

// NewSubsiteTLSRateLimiter builds the Redis-backed dual-window rate limiter for /internal/subsites/tls-ask.
func NewSubsiteTLSRateLimiter(rdb *redis.Client) service.SubsiteTLSRateLimiter {
	return &subsiteTLSRateLimiter{rdb: rdb}
}

func (l *subsiteTLSRateLimiter) AllowTLSAsk(ctx context.Context, domain string, perDomainPerDay int, globalPerMinute int) (bool, error) {
	if l == nil || l.rdb == nil {
		return false, errors.New("subsite tls-ask rate limiter redis unavailable")
	}
	if perDomainPerDay <= 0 || globalPerMinute <= 0 {
		return false, nil
	}
	now := time.Now().UTC()
	domainKey := subsiteTLSAskDomainKeyPrefix + strings.ToLower(strings.TrimSpace(domain)) + ":" + now.Format("20060102")
	globalKey := subsiteTLSAskGlobalKeyPrefix + now.Format("200601021504")

	res, err := subsiteTLSAskRateLimitScript.Run(
		ctx,
		l.rdb,
		[]string{domainKey, globalKey},
		perDomainPerDay,
		globalPerMinute,
		subsiteTLSAskDomainWindowSecs,
		subsiteTLSAskGlobalWindowSecs,
	).Int()
	if err != nil {
		// Fail-closed on Redis error so an outage cannot open an ACME certificate flood.
		return false, fmt.Errorf("subsite tls-ask rate limit: %w", err)
	}
	return res == 1, nil
}

// AllowWildcardClaim enforces a per-subsite daily wildcard subdomain claim cap in Redis.
func (l *subsiteTLSRateLimiter) AllowWildcardClaim(ctx context.Context, subsiteID int64, dailyLimit int) (bool, error) {
	if l == nil || l.rdb == nil {
		return false, errors.New("subsite wildcard rate limiter redis unavailable")
	}
	if subsiteID <= 0 || dailyLimit <= 0 {
		return false, nil
	}
	key := subsiteWildcardClaimKeyPrefix + strconv.FormatInt(subsiteID, 10) + ":" + time.Now().UTC().Format("20060102")
	res, err := subsiteDailyCounterScript.Run(ctx, l.rdb, []string{key}, dailyLimit, subsiteTLSAskDomainWindowSecs).Int()
	if err != nil {
		return false, fmt.Errorf("subsite wildcard claim rate limit: %w", err)
	}
	return res == 1, nil
}

// RollbackWildcardClaim releases a reserved daily wildcard claim slot when DB insertion fails
// (e.g. duplicate prefix or per-subsite quota exceeded) so legitimate owners are not locked out.
func (l *subsiteTLSRateLimiter) RollbackWildcardClaim(ctx context.Context, subsiteID int64) error {
	if l == nil || l.rdb == nil {
		return errors.New("subsite wildcard rate limiter redis unavailable")
	}
	if subsiteID <= 0 {
		return nil
	}
	key := subsiteWildcardClaimKeyPrefix + strconv.FormatInt(subsiteID, 10) + ":" + time.Now().UTC().Format("20060102")
	if err := subsiteDailyCounterDecrementScript.Run(ctx, l.rdb, []string{key}).Err(); err != nil {
		return fmt.Errorf("subsite wildcard claim rollback: %w", err)
	}
	return nil
}

// IsDomainDeleteCooldownActive checks whether a subsite recently deleted a domain.
func (l *subsiteTLSRateLimiter) IsDomainDeleteCooldownActive(ctx context.Context, subsiteID int64) (bool, error) {
	if l == nil || l.rdb == nil {
		return false, errors.New("subsite domain delete cooldown redis unavailable")
	}
	if subsiteID <= 0 {
		return false, nil
	}
	key := subsiteDomainDeleteCDKeyPrefix + strconv.FormatInt(subsiteID, 10)
	exists, err := l.rdb.Exists(ctx, key).Result()
	if err != nil {
		return false, fmt.Errorf("subsite domain delete cooldown check: %w", err)
	}
	return exists > 0, nil
}

// ReserveDomainDeleteCooldown atomically reserves a short cooldown window via SET NX
// before domain deletion so concurrent delete requests cannot race past the churn guard.
func (l *subsiteTLSRateLimiter) ReserveDomainDeleteCooldown(ctx context.Context, subsiteID int64, cooldown time.Duration) (bool, error) {
	if l == nil || l.rdb == nil {
		return false, errors.New("subsite domain delete cooldown redis unavailable")
	}
	if subsiteID <= 0 || cooldown <= 0 {
		return false, nil
	}
	key := subsiteDomainDeleteCDKeyPrefix + strconv.FormatInt(subsiteID, 10)
	acquired, err := l.rdb.SetNX(ctx, key, "1", cooldown).Result()
	if err != nil {
		return false, fmt.Errorf("subsite domain delete cooldown reserve: %w", err)
	}
	return acquired, nil
}

// ReleaseDomainDeleteCooldown releases a reserved delete cooldown when DB deletion fails.
func (l *subsiteTLSRateLimiter) ReleaseDomainDeleteCooldown(ctx context.Context, subsiteID int64) error {
	if l == nil || l.rdb == nil {
		return errors.New("subsite domain delete cooldown redis unavailable")
	}
	if subsiteID <= 0 {
		return nil
	}
	key := subsiteDomainDeleteCDKeyPrefix + strconv.FormatInt(subsiteID, 10)
	if err := l.rdb.Del(ctx, key).Err(); err != nil {
		return fmt.Errorf("subsite domain delete cooldown release: %w", err)
	}
	return nil
}

// MarkDomainCertIssued records that a domain already has an issued TLS certificate so
// transient HTTPS probe errors flipping cert_status to "error" never block future renewals.
func (l *subsiteTLSRateLimiter) MarkDomainCertIssued(ctx context.Context, domain string, ttl time.Duration) error {
	if l == nil || l.rdb == nil {
		return errors.New("subsite tls issued marker redis unavailable")
	}
	norm := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if norm == "" || ttl <= 0 {
		return nil
	}
	key := subsiteTLSIssuedKeyPrefix + norm
	if err := l.rdb.Set(ctx, key, "1", ttl).Err(); err != nil {
		return fmt.Errorf("subsite tls issued marker set: %w", err)
	}
	return nil
}

// IsDomainCertIssued reports whether a domain has a previously observed issued TLS certificate.
func (l *subsiteTLSRateLimiter) IsDomainCertIssued(ctx context.Context, domain string) (bool, error) {
	if l == nil || l.rdb == nil {
		return false, errors.New("subsite tls issued marker redis unavailable")
	}
	norm := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if norm == "" {
		return false, nil
	}
	key := subsiteTLSIssuedKeyPrefix + norm
	exists, err := l.rdb.Exists(ctx, key).Result()
	if err != nil {
		return false, fmt.Errorf("subsite tls issued marker check: %w", err)
	}
	return exists > 0, nil
}

// AllowWildcardBaseTLSAsk enforces a deduplicated per-(wildcard_base_domain, day) daily cap on
// new (non-active) cert asks. Repeated asks for the same domain within the UTC day reuse its slot.
func (l *subsiteTLSRateLimiter) AllowWildcardBaseTLSAsk(ctx context.Context, baseDomain, domain string, dailyLimit int) (bool, error) {
	if l == nil || l.rdb == nil {
		return false, errors.New("subsite wildcard tls-ask rate limiter redis unavailable")
	}
	normBase := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(baseDomain), "."))
	normDomain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if normBase == "" || normDomain == "" || dailyLimit <= 0 {
		return false, nil
	}
	key := subsiteTLSAskWCBaseKeyPrefix + normBase + ":" + time.Now().UTC().Format("20060102")
	res, err := subsiteDailyDomainSetScript.Run(ctx, l.rdb, []string{key}, normDomain, dailyLimit, subsiteTLSAskDomainWindowSecs).Int()
	if err != nil {
		return false, fmt.Errorf("subsite wildcard base tls-ask rate limit: %w", err)
	}
	return res == 1, nil
}

type subsiteOAuthTicketStore struct {
	rdb *redis.Client
}

// NewSubsiteOAuthTicketStore builds the Redis-backed 30s single-use OAuth ticket store.
func NewSubsiteOAuthTicketStore(rdb *redis.Client) service.SubsiteOAuthTicketStore {
	if rdb == nil {
		return nil
	}
	return &subsiteOAuthTicketStore{rdb: rdb}
}

func (s *subsiteOAuthTicketStore) StoreSubsiteOAuthTicket(ctx context.Context, ticketHash string, ticket *service.SubsiteOAuthTicket, ttl time.Duration) error {
	if s == nil || s.rdb == nil {
		return service.ErrSubsiteOAuthUnavailable
	}
	payload, err := json.Marshal(ticket)
	if err != nil {
		return fmt.Errorf("marshal subsite oauth ticket: %w", err)
	}
	return s.rdb.Set(ctx, subsiteOAuthTicketKeyPrefix+ticketHash, payload, ttl).Err()
}

func (s *subsiteOAuthTicketStore) ConsumeSubsiteOAuthTicket(ctx context.Context, ticketHash string) (*service.SubsiteOAuthTicket, error) {
	if s == nil || s.rdb == nil {
		return nil, service.ErrSubsiteOAuthUnavailable
	}
	raw, err := s.rdb.GetDel(ctx, subsiteOAuthTicketKeyPrefix+ticketHash).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, service.ErrSubsiteOAuthTicketInvalid
		}
		return nil, fmt.Errorf("consume subsite oauth ticket: %w", err)
	}
	var ticket service.SubsiteOAuthTicket
	if err := json.Unmarshal(raw, &ticket); err != nil {
		return nil, service.ErrSubsiteOAuthTicketInvalid
	}
	return &ticket, nil
}

type subsiteSecurityVersionStore struct {
	rdb *redis.Client
}

// NewSubsiteSecurityVersionStore builds the Redis-backed cross-instance version store
// for subsite security config cache invalidation.
func NewSubsiteSecurityVersionStore(rdb *redis.Client) service.SubsiteSecurityVersionStore {
	if rdb == nil {
		return nil
	}
	return &subsiteSecurityVersionStore{rdb: rdb}
}

func (s *subsiteSecurityVersionStore) GetVersion(ctx context.Context, subsiteID int64) (string, bool) {
	if s == nil || s.rdb == nil || subsiteID <= 0 {
		return "", false
	}
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	rCtx, cancel := context.WithTimeout(baseCtx, 500*time.Millisecond)
	defer cancel()
	ver, err := s.rdb.Get(rCtx, subsiteSecurityVersionKeyPrefix+strconv.FormatInt(subsiteID, 10)).Result()
	if err == nil {
		return ver, true
	}
	if errors.Is(err, redis.Nil) {
		return "0", true
	}
	return "", false
}

func (s *subsiteSecurityVersionStore) BumpVersion(ctx context.Context, subsiteID int64) error {
	if s == nil || s.rdb == nil || subsiteID <= 0 {
		return nil
	}
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	rCtx, cancel := context.WithTimeout(baseCtx, 2*time.Second)
	defer cancel()
	key := subsiteSecurityVersionKeyPrefix + strconv.FormatInt(subsiteID, 10)
	pipe := s.rdb.Pipeline()
	pipe.Incr(rCtx, key)
	pipe.Expire(rCtx, key, subsiteSecurityVersionTTL)
	_, err := pipe.Exec(rCtx)
	return err
}
