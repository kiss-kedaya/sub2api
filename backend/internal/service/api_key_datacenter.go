package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ipquality"
)

const (
	defaultDatacenterIPBlockCooldown   = 10 * time.Second
	datacenterIPBlockHistoryMaxEntries = 1024
)

var ErrDatacenterIPBlockRateLimited = infraerrors.TooManyRequests(
	"DATACENTER_IP_BLOCK_RATE_LIMITED",
	"datacenter IP check was recently triggered for this API key, please retry shortly",
)

type apiKeyRecentIPLister interface {
	ListRecentIPAddresses(ctx context.Context, apiKeyID int64, limit int) ([]string, error)
}

// datacenterIPClassifier reports which of ips ip-api flags as hosting/proxy.
// It is a field type so tests can replace the third-party lookup.
type datacenterIPClassifier func(ctx context.Context, ips []string) map[string]bool

// classifyDatacenterIPs 默认走 ipquality；失败/未知一律放行（返回空集合）。
func (s *APIKeyService) classifyDatacenterIPs(ctx context.Context, ips []string) map[string]bool {
	if s != nil && s.datacenterClassifier != nil {
		return s.datacenterClassifier(ctx, ips)
	}
	return ipquality.ClassifyDatacenterIPs(ctx, ips)
}

func (s *APIKeyService) datacenterCooldown() time.Duration {
	if s != nil && s.datacenterBlockCooldown > 0 {
		return s.datacenterBlockCooldown
	}
	return defaultDatacenterIPBlockCooldown
}

func (s *APIKeyService) datacenterNow() time.Time {
	if s != nil && s.datacenterBlockNow != nil {
		return s.datacenterBlockNow()
	}
	return time.Now()
}

// acquireDatacenterBlockSlot prevents concurrent or rapid repeat re-checks on
// the same API key from triggering high-frequency usage_logs scans and
// third-party ipquality lookup storms (even if Redis rate limiting fails open).
func (s *APIKeyService) acquireDatacenterBlockSlot(keyID int64) (func(succeeded bool), error) {
	cooldown := s.datacenterCooldown()
	now := s.datacenterNow()

	s.datacenterBlockMu.Lock()
	if s.datacenterBlockInFlight == nil {
		s.datacenterBlockInFlight = make(map[int64]struct{})
	}
	if _, busy := s.datacenterBlockInFlight[keyID]; busy {
		s.datacenterBlockMu.Unlock()
		return nil, ErrDatacenterIPBlockRateLimited
	}
	if lastAt, ok := s.datacenterBlockLastAt[keyID]; ok && now.Sub(lastAt) < cooldown {
		s.datacenterBlockMu.Unlock()
		return nil, ErrDatacenterIPBlockRateLimited
	}
	s.datacenterBlockInFlight[keyID] = struct{}{}
	s.datacenterBlockMu.Unlock()

	return func(succeeded bool) {
		doneAt := s.datacenterNow()
		s.datacenterBlockMu.Lock()
		delete(s.datacenterBlockInFlight, keyID)
		if succeeded {
			if s.datacenterBlockLastAt == nil {
				s.datacenterBlockLastAt = make(map[int64]time.Time)
			}
			s.datacenterBlockLastAt[keyID] = doneAt
			if len(s.datacenterBlockLastAt) > datacenterIPBlockHistoryMaxEntries {
				for id, ts := range s.datacenterBlockLastAt {
					if doneAt.Sub(ts) >= cooldown {
						delete(s.datacenterBlockLastAt, id)
					}
				}
			}
		}
		s.datacenterBlockMu.Unlock()
	}, nil
}

// BlockDatacenterIPs appends the key's recent hosting/proxy IPs to its
// existing IP blacklist. It never removes entries and fails open when the
// classifier cannot be reached.
func (s *APIKeyService) BlockDatacenterIPs(ctx context.Context, id, userID int64) ([]string, int, error) {
	apiKey, err := s.apiKeyRepo.GetByID(ctx, id)
	if err != nil {
		return nil, 0, fmt.Errorf("get api key: %w", err)
	}
	if apiKey.UserID != userID {
		return nil, 0, ErrInsufficientPerms
	}
	if apiKey.TeamID != nil {
		return nil, 0, ErrAPIKeyNotFound
	}
	release, err := s.acquireDatacenterBlockSlot(apiKey.ID)
	if err != nil {
		return nil, 0, err
	}
	added, checked, err := s.AppendDatacenterIPsToBlacklist(ctx, apiKey)
	release(err == nil)
	return added, checked, err
}

// AppendDatacenterIPsToBlacklist is the shared core of the one-shot endpoint and
// the periodic runner: it classifies the key's most recent client IPs and
// appends the hosting/proxy ones to apiKey.IPBlacklist. It performs no ownership
// check, so callers must load (or re-load) the key they are allowed to write.
//
// Contract: append-only, never removes an entry; an empty classification or a
// failed upstream lookup writes nothing and reports no error so the key keeps
// working. added is sorted for stable output; checked is the number of recent
// IPs inspected.
func (s *APIKeyService) AppendDatacenterIPsToBlacklist(ctx context.Context, apiKey *APIKey) ([]string, int, error) {
	if s == nil || apiKey == nil || apiKey.ID <= 0 {
		return nil, 0, nil
	}
	lister, ok := s.apiKeyRepo.(apiKeyRecentIPLister)
	if !ok {
		return nil, 0, fmt.Errorf("recent IP lookup is unavailable")
	}
	ips, err := lister.ListRecentIPAddresses(ctx, apiKey.ID, 200)
	if err != nil {
		return nil, 0, fmt.Errorf("list recent IPs: %w", err)
	}
	if len(ips) == 0 {
		return nil, 0, nil
	}
	blocked := make(map[string]struct{}, len(apiKey.IPBlacklist))
	for _, pattern := range apiKey.IPBlacklist {
		blocked[strings.TrimSpace(pattern)] = struct{}{}
	}
	// Skip IPs already present in the blacklist before calling the external
	// classifier to avoid redundant third-party lookups on repeated sweeps.
	candidates := make([]string, 0, len(ips))
	for _, rawIP := range ips {
		trimmed := strings.TrimSpace(rawIP)
		if trimmed == "" {
			continue
		}
		if _, exists := blocked[trimmed]; exists {
			continue
		}
		candidates = append(candidates, trimmed)
	}
	if len(candidates) == 0 {
		return nil, len(ips), nil
	}
	datacenter := s.classifyDatacenterIPs(ctx, candidates)
	if len(datacenter) == 0 {
		return nil, len(ips), nil
	}
	added := make([]string, 0, len(datacenter))
	for candidate := range datacenter {
		if _, exists := blocked[candidate]; exists {
			continue
		}
		blocked[candidate] = struct{}{}
		apiKey.IPBlacklist = append(apiKey.IPBlacklist, candidate)
		added = append(added, candidate)
	}
	if len(added) == 0 {
		return nil, len(ips), nil
	}
	if invalid := ip.ValidateIPPatterns(apiKey.IPBlacklist); len(invalid) > 0 {
		return nil, len(ips), fmt.Errorf("%w: %v", ErrInvalidIPPattern, invalid)
	}
	apiKey.CompiledIPBlacklist = ip.CompileIPRules(apiKey.IPBlacklist)
	if err := s.apiKeyRepo.Update(ctx, apiKey, APIKeyUpdateFields{IPRules: true}); err != nil {
		return nil, len(ips), fmt.Errorf("update api key: %w", err)
	}
	s.InvalidateAuthCacheForAPIKey(ctx, apiKey)
	sort.Strings(added)
	return added, len(ips), nil
}
