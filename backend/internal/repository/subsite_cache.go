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
	subsiteTLSAskDomainWindowSecs   = 24 * 60 * 60
	subsiteTLSAskGlobalWindowSecs   = 60
	subsiteSecurityVersionKeyPrefix = "subsite:security:ver:"
	subsiteSecurityVersionTTL       = 7 * 24 * time.Hour
)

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
