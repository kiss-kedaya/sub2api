package service

import (
	"context"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

// ModelAvailabilityDiagnosis describes whether the requested model can be
// served by any persistently eligible account in the group (active with its
// schedulable setting enabled), ignoring transient state such as rate limits,
// overload, temporary unschedulability, and runtime blocks. Handlers use this
// on the "no available accounts" error path to distinguish 404
// model_not_found from 503 service_unavailable.
type ModelAvailabilityDiagnosis struct {
	// HasAccountsInPool is true if the group has at least one persistently
	// eligible account on the queried platform (or, for Anthropic/Gemini, on
	// the platform plus mixed-scheduled Antigravity accounts).
	HasAccountsInPool bool
	// HasModelSupport is true if at least one account's model mapping admits
	// the requested model.
	HasModelSupport bool
	// AvailableModels is a best-effort, sorted and deduplicated list of the
	// model mapping keys of every account in the pool. It is filled only when
	// the pool exists but no account admits the requested model. It is NOT
	// narrowed by the group model allowlist and NOT capped: callers must filter
	// it to what the requesting group exposes (and cap it) before it reaches an
	// API caller, otherwise it reveals aliases the allowlist hides.
	AvailableModels []string
}

// collectAvailableModelKeys records mapping keys (public model names/patterns)
// from the diagnosis candidate pool. Accounts with an empty mapping accept any
// model, so HasModelSupport short-circuits before this matters; callers still
// guard because persisted rows can be inconsistent.
func collectAvailableModelKeys(accounts []Account) []string {
	return collectFilteredAvailableModelKeys(accounts, false)
}

func collectFilteredAvailableModelKeys(accounts []Account, skipUnmixedAntigravity bool) []string {
	var set map[string]struct{}
	for i := range accounts {
		if skipUnmixedAntigravity && accounts[i].Platform == PlatformAntigravity && !accounts[i].IsMixedSchedulingEnabled() {
			continue
		}
		for key := range accounts[i].GetModelMapping() {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if set == nil {
				set = make(map[string]struct{})
			}
			set[key] = struct{}{}
		}
	}
	if len(set) == 0 {
		return nil
	}
	models := make([]string, 0, len(set))
	for model := range set {
		models = append(models, model)
	}
	sort.Strings(models)
	return models
}

// ModelAvailabilityDiagnoser is implemented by gateway services that can
// report whether the requested model is configured to be served by any
// account. Both *GatewayService and *OpenAIGatewayService implement this so
// handlers in either package can share a single classifier.
type ModelAvailabilityDiagnoser interface {
	DiagnoseModelAvailabilityForPlatform(
		ctx context.Context,
		groupID *int64,
		requestedModel string,
		platform string,
	) ModelAvailabilityDiagnosis
}

// DiagnoseModelAvailabilityForPlatform inspects accounts enabled for scheduling
// by persistent configuration and returns whether the requested model is
// configured to be served by any of them. The dedicated repository query
// bypasses scheduler snapshots and deliberately ignores transient rate-limit,
// overload, temporary-unschedulable, expiry, quota, and runtime-block state.
//
// Safe to call on the error path: returns {true,true} on any internal failure
// or when the inputs preclude meaningful diagnosis (empty model, etc.), so
// callers stay on the 503 fallback branch.
func (s *GatewayService) DiagnoseModelAvailabilityForPlatform(
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	platform string,
) ModelAvailabilityDiagnosis {
	if s == nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" {
		// No model specified — cannot decide model_not_found. Caller falls back to 503.
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	if strings.TrimSpace(platform) == "" {
		// Without a platform we cannot scope the lookup; bail out to the
		// 503 branch rather than make an unscoped scan.
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	if schedulerSnapshotOnlyFromContext(ctx) {
		return diagnoseModelAvailabilityFromSchedulerSnapshot(s.schedulerSnapshot, ctx, groupID, requestedModel, platform, func(acc *Account) bool {
			return s.isModelConfiguredByAccountWithContext(ctx, acc, requestedModel)
		})
	}
	if s.accountRepo == nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}

	useMixed := platform == PlatformAnthropic || platform == PlatformGemini
	platforms := []string{platform}
	if useMixed {
		platforms = append(platforms, PlatformAntigravity)
	}

	queryGroupID := groupID
	includeGrouped := false
	if useMixed {
		// Preserve the generic scheduler's scope rules: an explicit group wins
		// for mixed scheduling, while group-less simple mode scans all accounts.
		if groupID == nil && s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
			includeGrouped = true
		}
	} else if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		queryGroupID = nil
		includeGrouped = true
	}

	key := newModelAvailabilityDiagnosisCacheKey(ctx, platform, requestedModel, queryGroupID, includeGrouped, true)
	return s.modelAvailabilityDiagCache.getOrLoad(key, func() (ModelAvailabilityDiagnosis, bool) {
		accounts, err := s.accountRepo.ListModelAvailabilityCandidates(ctx, queryGroupID, platforms, includeGrouped)
		if err != nil {
			// Conservative fallback: pretend everything is fine so the caller
			// returns 503 (we don't want to flip to 404 just because a lookup
			// hiccup'd). Do not cache the failure: the next request retries.
			return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}, false
		}

		diag := ModelAvailabilityDiagnosis{}
		for i := range accounts {
			if useMixed && accounts[i].Platform == PlatformAntigravity && !accounts[i].IsMixedSchedulingEnabled() {
				continue
			}
			diag.HasAccountsInPool = true
			if s.isModelConfiguredByAccountWithContext(ctx, &accounts[i], requestedModel) {
				diag.HasModelSupport = true
				return diag, true
			}
		}
		if diag.HasAccountsInPool {
			diag.AvailableModels = collectFilteredAvailableModelKeys(accounts, useMixed)
		}
		return diag, true
	})
}

func diagnoseModelAvailabilityFromSchedulerSnapshot(
	snapshot *SchedulerSnapshotService,
	ctx context.Context,
	groupID *int64,
	requestedModel string,
	platform string,
	supports func(*Account) bool,
) ModelAvailabilityDiagnosis {
	if snapshot == nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" || strings.TrimSpace(platform) == "" {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	// Read the persistently configured pool (active + schedulable=true) from the
	// snapshot without dropping transiently cooling/rate-limited/overloaded
	// accounts. Filtering by IsSchedulable() here would misclassify a temporary
	// circuit-breaker or rate-limit window on the sole supporting account as a
	// permanent 404 model_not_found.
	accounts, _, err := snapshot.listConfiguredPoolAccountsSnapshotReadOnly(ctx, groupID, platform, false)
	if err != nil {
		// Cache not ready or snapshot miss stays on 503. A 404 here would be
		// a false "model missing" while the real pool is still warming up.
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	diag := ModelAvailabilityDiagnosis{}
	useMixed := platform == PlatformAnthropic || platform == PlatformGemini
	eligible := make([]Account, 0, len(accounts))
	for i := range accounts {
		if useMixed && accounts[i].Platform == PlatformAntigravity && !accounts[i].IsMixedSchedulingEnabled() {
			continue
		}
		eligible = append(eligible, accounts[i])
		diag.HasAccountsInPool = true
		supported := false
		if supports != nil {
			supported = supports(&accounts[i])
		} else {
			supported = accounts[i].isModelConfigured(requestedModel)
		}
		if supported {
			diag.HasModelSupport = true
			return diag
		}
	}
	if diag.HasAccountsInPool {
		diag.AvailableModels = collectAvailableModelKeys(eligible)
	}
	return diag
}
