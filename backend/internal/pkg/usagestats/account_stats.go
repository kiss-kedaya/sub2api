package usagestats

import "math"

// AccountStats 账号使用统计
//
// cost: 账号口径费用（使用 total_cost * account_rate_multiplier）
// standard_cost: 标准费用（使用 total_cost，不含倍率）
// user_cost: 用户/API Key 口径费用（使用 actual_cost，受分组倍率影响）
type AccountStats struct {
	Requests     int64   `json:"requests"`
	Tokens       int64   `json:"tokens"`
	Cost         float64 `json:"cost"`
	StandardCost float64 `json:"standard_cost"`
	UserCost     float64 `json:"user_cost"`
}

// AccountCacheStats represents prompt-cache hit telemetry for an account over
// a short rolling window (e.g. 5m / 15m / 60m), optionally scoped to one group.
//
// CacheRate follows the canonical ChannelMonitorV2 token-weighted ratio in [0, 1]:
//
//	cache_read_tokens / (input_tokens + cache_creation_tokens + cache_read_tokens)
//
// Both CacheRate and RequestHitRate are nil when their denominator is zero so
// callers distinguish idle accounts from active accounts with 0% cache hits.
type AccountCacheStats struct {
	Requests            int64    `json:"requests"`
	CacheHitRequests    int64    `json:"cache_hit_requests"`
	InputTokens         int64    `json:"input_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CacheRate           *float64 `json:"cache_rate"`
	RequestHitRate      *float64 `json:"request_hit_rate"`
}

// ComputeCacheRate computes the canonical token-weighted prompt-cache hit ratio in [0, 1].
func ComputeCacheRate(inputTokens, cacheCreationTokens, cacheReadTokens int64) *float64 {
	if inputTokens < 0 {
		inputTokens = 0
	}
	if cacheCreationTokens < 0 {
		cacheCreationTokens = 0
	}
	if cacheReadTokens < 0 {
		cacheReadTokens = 0
	}
	denom := inputTokens + cacheCreationTokens + cacheReadTokens
	if denom <= 0 {
		return nil
	}
	rate := float64(cacheReadTokens) / float64(denom)
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return nil
	}
	if rate < 0 {
		rate = 0
	} else if rate > 1 {
		rate = 1
	}
	return &rate
}

// ComputeRequestHitRate computes the fraction of requests with cache_read_tokens > 0 in [0, 1].
func ComputeRequestHitRate(hitRequests, requests int64) *float64 {
	if requests <= 0 {
		return nil
	}
	if hitRequests < 0 {
		hitRequests = 0
	}
	rate := float64(hitRequests) / float64(requests)
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return nil
	}
	if rate < 0 {
		rate = 0
	} else if rate > 1 {
		rate = 1
	}
	return &rate
}

// Finalize populates CacheRate and RequestHitRate from the raw counters.
func (s *AccountCacheStats) Finalize() {
	if s == nil {
		return
	}
	s.CacheRate = ComputeCacheRate(s.InputTokens, s.CacheCreationTokens, s.CacheReadTokens)
	s.RequestHitRate = ComputeRequestHitRate(s.CacheHitRequests, s.Requests)
}
