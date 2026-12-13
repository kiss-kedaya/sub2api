package service

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
)

// accountsSupportingRequestedModel keeps mapped accounts that actually serve
// the model. Empty-mapping accounts are used only when no mapped sibling in
// this pool advertises the model. That stops an empty OpenAI mapping from
// stealing traffic meant for a mapped Gemini/OpenAI-compat account.
//
// Empty-mapping accounts still go through IsModelSupported: CN/OAuth defaults
// may reject a foreign family even without an explicit mapping. Those accounts
// must not keep the request on a 503 capacity path.
func accountsSupportingRequestedModel(accounts []Account, requestedModel string) []Account {
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" || len(accounts) == 0 {
		return accounts
	}
	matched := make([]Account, 0, len(accounts))
	var unmapped []Account
	for i := range accounts {
		account := &accounts[i]
		mapping := account.GetModelMapping()
		supported := account.IsModelSupported(requestedModel)
		if !supported {
			normalized := normalizeRequestedModelForAccountLookupPtr(account, requestedModel)
			if normalized != requestedModel {
				supported = account.IsModelSupported(normalized)
			}
		}
		if len(mapping) == 0 {
			if supported {
				// An empty whitelist means "no restriction": it must compete
				// with mapped siblings instead of only being a last resort.
				// OpenAI keeps the fallback rule so an unrestricted OpenAI
				// account cannot steal traffic from a mapped sibling.
				if account.Platform == PlatformOpenAI {
					unmapped = append(unmapped, *account)
				} else {
					matched = append(matched, *account)
				}
			}
			continue
		}
		if supported {
			matched = append(matched, *account)
		}
	}
	if len(matched) > 0 {
		return matched
	}
	return unmapped
}

func normalizeRequestedModelForAccountLookupPtr(account *Account, requestedModel string) string {
	if account == nil || account.Platform != PlatformAnthropic || account.Type == AccountTypeAPIKey {
		return requestedModel
	}
	normalized := claude.NormalizeModelID(requestedModel)
	if account.Type == AccountTypeServiceAccount {
		return normalizeVertexAnthropicModelID(normalized)
	}
	return normalized
}

// filterAccountsSupportingRequestedModel reports how many accounts were dropped
// solely because they cannot serve the requested model. Callers use that count
// to emit model_not_supported=N instead of pool=0, so handlers can return 404
// instead of a retryable 503.
func filterAccountsSupportingRequestedModel(accounts []Account, requestedModel string) (filtered []Account, unsupported int) {
	if len(accounts) == 0 || strings.TrimSpace(requestedModel) == "" {
		return accounts, 0
	}
	filtered = accountsSupportingRequestedModel(accounts, requestedModel)
	unsupported = len(accounts) - len(filtered)
	if unsupported < 0 {
		unsupported = 0
	}
	return filtered, unsupported
}

// filterAccountPtrsSupportingRequestedModel performs the same model-support
// filtering directly on a caller-owned []*Account slice in place with zero
// Account struct value copies and zero supported-ID map allocations.
func filterAccountPtrsSupportingRequestedModel(accounts []*Account, requestedModel string) (filtered []*Account, unsupported int) {
	requestedModel = strings.TrimSpace(requestedModel)
	if len(accounts) == 0 || requestedModel == "" {
		return accounts, 0
	}
	origLen := len(accounts)
	matchedLen := 0
	var unmapped []*Account
	for i := 0; i < origLen; i++ {
		account := accounts[i]
		if account == nil {
			continue
		}
		mapping := account.GetModelMapping()
		supported := account.IsModelSupported(requestedModel)
		if !supported {
			normalized := normalizeRequestedModelForAccountLookupPtr(account, requestedModel)
			if normalized != requestedModel {
				supported = account.IsModelSupported(normalized)
			}
		}
		if len(mapping) == 0 {
			if supported {
				if account.Platform == PlatformOpenAI {
					unmapped = append(unmapped, account)
				} else {
					accounts[matchedLen] = account
					matchedLen++
				}
			}
			continue
		}
		if supported {
			accounts[matchedLen] = account
			matchedLen++
		}
	}
	if matchedLen > 0 {
		clear(accounts[matchedLen:])
		return accounts[:matchedLen], origLen - matchedLen
	}
	return unmapped, origLen - len(unmapped)
}

func noAvailableAccountsDueToModelSupport(requestedModel string, unsupportedCount int) error {
	stats := openAISelectionFilterStats{pool: unsupportedCount}
	if unsupportedCount > 0 {
		stats.reasons = map[string]int{"model_not_supported": unsupportedCount}
	}
	return noAvailableOpenAISelectionError(requestedModel, false, stats, "")
}
