package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/chanshui"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

var (
	errSubsiteUpstreamURLFormat    = errors.New("account upstream base URL must use HTTPS without query, fragment, or embedded credentials")
	errSubsiteUpstreamURLDNSFailed = errors.New("account upstream base URL DNS resolution failed or timed out")
	errSubsiteUpstreamURLNotPublic = errors.New("account upstream base URL must resolve to a public address")
)

// ChanshuiQualityPausesExtraKey marks per-plan ownership of an account pause;
// multiple failing plans must each pass before the account can resume.
const ChanshuiQualityPausesExtraKey = "chanshui_quality_pauses"

// scheduledQualityReasonPrefix is the legacy pause-reason stamp from the
// removed pelican reviewer. Only cleanup of stored history still reads it.
const scheduledQualityReasonPrefix = "scheduled_quality_check:"

func HasChanshuiQualityPause(account *Account) bool {
	if account == nil {
		return false
	}
	pauses, _ := account.Extra[ChanshuiQualityPausesExtraKey].(map[string]any)
	return len(pauses) > 0
}

// normalizeScheduledQualityProvider validates the plan's quality provider.
// The pelican visual reviewer was removed: legacy rows degrade to plain
// connectivity plans instead of re-enabling a deleted evaluator.
func normalizeScheduledQualityProvider(plan *ScheduledTestPlan) error {
	if plan == nil {
		return fmt.Errorf("scheduled test plan is required")
	}
	provider := strings.ToLower(strings.TrimSpace(plan.QualityProvider))
	switch provider {
	case "", QualityProviderChanshui:
		plan.QualityProvider = QualityProviderChanshui
		return plan.QualityConfig.Normalize(plan.ModelID)
	case QualityProviderProbe:
		plan.QualityProvider = QualityProviderProbe
		if !plan.QualityCheckEnabled {
			return nil
		}
		if err := plan.QualityConfig.NormalizeProbe(plan.ModelID); err != nil {
			return err
		}
		return validateAnthropicProbeReasoningBudget(plan.ModelID, plan.QualityConfig)
	default:
		plan.QualityProvider = QualityProviderChanshui
		plan.QualityCheckEnabled = false
		return nil
	}
}

func isProbeQualityProvider(provider string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), QualityProviderProbe)
}

// chanshuiDecisionConfigHash fingerprints the model+config pair so a pending
// audit can only apply its decision while the policy that created it is
// unchanged.
func chanshuiDecisionConfigHash(plan *ScheduledTestPlan) string {
	if plan == nil {
		return ""
	}
	copyPlan := *plan
	if err := normalizeScheduledQualityProvider(&copyPlan); err != nil {
		return ""
	}
	return chanshui.DecisionConfigHash(copyPlan.ModelID, copyPlan.QualityConfig)
}

// chanshuiUpstreamForContext resolves the audit target from the pinned account: the
// account's own upstream base URL and key are sent to the audit service.
func chanshuiUpstreamForContext(ctx context.Context, account *Account, config ChanshuiConfig) (string, string, string, error) {
	if account == nil || account.Type != AccountTypeAPIKey || account.IsCredentialShadow() {
		return "", "", "", fmt.Errorf("quality check requires a directly configured API-key account")
	}
	key := strings.TrimSpace(account.GetCredential("api_key"))
	if key == "" {
		return "", "", "", fmt.Errorf("account has no upstream API key")
	}
	protocol := config.Protocol
	base := resolveScheduledAccountUpstreamBaseURL(account, protocol)
	if account.SubsiteID != nil {
		validated, err := validateSubsiteScheduledUpstreamURL(ctx, base)
		if err != nil {
			return "", "", "", err
		}
		return validated, key, protocol, nil
	}
	u, err := customUsageValidateURL(base)
	if err != nil || u.RawQuery != "" {
		return "", "", "", fmt.Errorf("account needs a public upstream base URL")
	}
	return base, key, protocol, nil
}

func resolveScheduledAccountUpstreamBaseURL(account *Account, protocol string) string {
	if account == nil {
		return ""
	}
	base := strings.TrimSpace(account.GetCredential("base_url"))
	switch {
	case account.IsAdaptiveAPIProtocol():
		selected := APIProtocolChatCompletions
		switch protocol {
		case "anthropic":
			selected = APIProtocolAnthropic
		case "openai":
			selected = APIProtocolResponses
		}
		base = account.GetCNProtocolBaseURL(selected)
	case account.IsAnthropicProtocol():
		base = account.GetAnthropicProtocolBaseURL()
	case account.Platform == PlatformAnthropic:
		base = account.GetBaseURL()
	case account.Platform == PlatformGrok:
		base = account.GetGrokBaseURL()
	case base == "":
		base = account.GetOpenAIBaseURL()
	}
	return strings.TrimSpace(base)
}

func validateSubsiteScheduledUpstreamURL(ctx context.Context, raw string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := urlvalidator.ValidateURLFormat(raw, false); err != nil {
		return "", errSubsiteUpstreamURLFormat
	}
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.User != nil || strings.ContainsAny(trimmed, "?#") {
		return "", errSubsiteUpstreamURLFormat
	}

	validated, err := urlvalidator.ValidateOutboundURL(ctx, raw, urlvalidator.OutboundPolicy{
		AllowPrivate:      false,
		AllowInsecureHTTP: false,
	})
	if err != nil {
		if errors.Is(err, urlvalidator.ErrOutboundDNSLookupFailed) {
			return "", errSubsiteUpstreamURLDNSFailed
		}
		// Format, scheme, query, fragment, and embedded credentials were already validated above;
		// remaining ValidateOutboundURL rejections (including ErrOutboundTargetNotAllowed) indicate
		// a blocked/non-public host or resolved IP address.
		return "", errSubsiteUpstreamURLNotPublic
	}
	u, parseErr := url.Parse(validated)
	if parseErr != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil || strings.ContainsAny(validated, "?#") {
		return "", errSubsiteUpstreamURLFormat
	}
	return validated, nil
}
