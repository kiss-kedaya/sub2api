package domain

const (
	ReasoningEffortMatchExact  = "exact"
	ReasoningEffortMatchPrefix = "prefix"
	ReasoningEffortMatchSuffix = "suffix"

	// ReasoningEffortSourceUnknown matches any unrecognized incoming reasoning
	// effort value that did not hit an explicit source mapping rule.
	ReasoningEffortSourceUnknown = "*"
	// ReasoningEffortTargetRemove removes the reasoning effort field (and its
	// parent object when it becomes empty) from the forwarded request payload.
	ReasoningEffortTargetRemove = "remove"
)

// ReasoningEffortMapping rewrites one explicit reasoning effort value before
// the group ceiling is applied. From may be a recognized effort level, a custom
// source string (e.g. "ultra", "disabled", "off"), or "*"
// (ReasoningEffortSourceUnknown) as a fallback for unrecognized values. To may
// be a platform-supported effort level, "deny" to reject the request, or
// "remove" (ReasoningEffortTargetRemove) to omit the field from forwarding.
//
// Model and MatchType optionally scope the rewrite to a request model:
// exact matches the full model id, prefix/suffix match a model-id affix.
// Empty MatchType and empty Model mean the mapping applies to every model.
type ReasoningEffortMapping struct {
	From      string `json:"from"`
	To        string `json:"to"`
	MatchType string `json:"match_type,omitempty"`
	Model     string `json:"model,omitempty"`
}
