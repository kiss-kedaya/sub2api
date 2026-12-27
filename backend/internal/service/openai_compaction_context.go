package service

import (
	"context"
	"strings"
)

type openAIForwardModelContextKey struct{}

type openAIForwardModel struct {
	model                  string
	useCompactModelMapping bool
}

// WithOpenAIForwardModel records the model present in the forwarded request
// body after channel mapping and whether the legacy /responses/compact-only
// model mapping applies. Native remote compaction v2 keeps this false, so
// channel restriction checks follow the same model chain used by Forward.
func WithOpenAIForwardModel(ctx context.Context, forwardModel string, useCompactModelMapping bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIForwardModelContextKey{}, openAIForwardModel{
		model:                  forwardModel,
		useCompactModelMapping: useCompactModelMapping,
	})
}

func openAIForwardModelFromContext(ctx context.Context) (openAIForwardModel, bool) {
	if ctx == nil {
		return openAIForwardModel{}, false
	}
	forwardModel, ok := ctx.Value(openAIForwardModelContextKey{}).(openAIForwardModel)
	return forwardModel, ok
}

type openAICompactCooldownContextKey struct{}

type openAICompactCooldownContext struct {
	requireCompact       bool
	compactFallbackModel string
}

func withOpenAICompactCooldownContext(ctx context.Context, requireCompact bool, compactFallbackModel string) context.Context {
	compactFallbackModel = strings.TrimSpace(compactFallbackModel)
	if !requireCompact && compactFallbackModel == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAICompactCooldownContextKey{}, openAICompactCooldownContext{
		requireCompact:       requireCompact,
		compactFallbackModel: compactFallbackModel,
	})
}

func openAICompactCooldownFromContext(ctx context.Context) (openAICompactCooldownContext, bool) {
	if ctx == nil {
		return openAICompactCooldownContext{}, false
	}
	v, ok := ctx.Value(openAICompactCooldownContextKey{}).(openAICompactCooldownContext)
	return v, ok
}

type openAINativeCompactionRequiredContextKey struct{}

// WithOpenAINativeCompactionRequired marks a request as carrying native remote
// compaction v2 (streaming /v1/responses + compaction_trigger) so schedulers
// exclude accounts explicitly marked openai_compact_supported=false or
// openai_compact_mode=force_off and prefer confirmed compact-capable accounts,
// without turning on legacy /responses/compact compact_model_mapping semantics.
func WithOpenAINativeCompactionRequired(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAINativeCompactionRequiredContextKey{}, true)
}

func openAINativeCompactionRequired(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(openAINativeCompactionRequiredContextKey{}).(bool)
	return v
}

func requiresOpenAICompactCapability(ctx context.Context, platform string, requireCompact bool) bool {
	if requireCompact {
		return true
	}
	return NormalizeOpenAICompatiblePlatform(platform) == PlatformOpenAI && openAINativeCompactionRequired(ctx)
}

func accountRequiresOpenAICompactCapability(ctx context.Context, account *Account) bool {
	return account != nil && account.IsOpenAI() && openAINativeCompactionRequired(ctx)
}
