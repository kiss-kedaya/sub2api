package service

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
)

// GroupModelsListConfig is the kedaya-era name for the group model allowlist.
type GroupModelsListConfig = GroupModelAllowlist

func (g *Group) CustomModelsListEnabled() bool {
	return g != nil && g.ModelAllowlist.Enabled && len(g.ModelAllowlist.Models) > 0
}

// modelsListAllows reports whether a client-requested model hits this group list.
// Matching uses the same candidate forms as the official group allowlist:
// Gemini models/ prefix, Claude -thinking tolerance, and OpenAI reasoning suffixes.
func ModelsListAllows(a GroupModelsListConfig, model string) bool {
	if !a.Enabled {
		return true
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return true
	}
	candidates := groupModelListCandidates(model)
	for _, entry := range a.Models {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		entry = strings.ToLower(entry)
		if strings.HasSuffix(entry, "*") {
			prefix := strings.TrimSuffix(entry, "*")
			for _, candidate := range candidates {
				if strings.HasPrefix(candidate, prefix) {
					return true
				}
			}
			continue
		}
		for _, candidate := range candidates {
			if candidate == entry {
				return true
			}
		}
	}
	return false
}

func groupModelListCandidates(model string) []string {
	candidates := make([]string, 0, 4)
	add := func(value string) {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			return
		}
		for _, existing := range candidates {
			if existing == value {
				return
			}
		}
		candidates = append(candidates, value)
	}

	add(model)
	add(strings.TrimPrefix(model, "models/"))
	add(claude.NormalizeModelID(strings.TrimSuffix(model, "-thinking")))
	add(NormalizeOpenAICompatRequestedModel(model))
	return candidates
}
