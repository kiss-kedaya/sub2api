// Package modelpricing embeds the default LiteLLM-compatible model pricing snapshot.
package modelpricing

import _ "embed"

// DefaultCatalogJSON is the built-in fallback pricing catalog bundled into the
// binary so bare-metal deployments without an on-disk ./resources/model-pricing
// directory still enrich remote models.dev entries with 1h cache write rates,
// priority tiers, long-context ladders, image rates, and fallback-only models.
//
//go:embed model_prices_and_context_window.json
var DefaultCatalogJSON []byte
