package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ErrSQLNotSingular is returned when a lookup expected at most one row
// but matched multiple rows (matching Ent's Only() fail-closed invariant).
var ErrSQLNotSingular = errors.New("sql query returned more than one row")

// sqlColVal pairs a column name with its bound parameter value so wide INSERT
// and UPDATE statements cannot suffer from positional placeholder drift.
type sqlColVal struct {
	col string
	val any
}

func buildInsertSQL(table string, pairs []sqlColVal, returning string) (string, []any) {
	cols := make([]string, len(pairs))
	args := make([]any, len(pairs))
	for i, p := range pairs {
		cols[i] = p.col
		args[i] = p.val
	}
	query := "INSERT INTO " + table + " (" + strings.Join(cols, ", ") + ") VALUES (" + sqlPlaceholders(1, len(pairs)) + ")"
	if returning != "" {
		query += " RETURNING " + returning
	}
	return query, args
}

func buildUpdateSetSQL(pairs []sqlColVal) (string, []any) {
	sets := make([]string, len(pairs))
	args := make([]any, len(pairs))
	for i, p := range pairs {
		sets[i] = p.col + " = $" + strconv.Itoa(i+1)
		args[i] = p.val
	}
	return strings.Join(sets, ", "), args
}

// sqlCondBuilder builds parameterized WHERE clauses ($1..$N) without placeholder drift.
type sqlCondBuilder struct {
	conds []string
	args  []any
}

func (b *sqlCondBuilder) arg(v any) string {
	b.args = append(b.args, v)
	return "$" + strconv.Itoa(len(b.args))
}

func (b *sqlCondBuilder) add(cond string) {
	if cond != "" {
		b.conds = append(b.conds, cond)
	}
}

func (b *sqlCondBuilder) eq(col string, v any) {
	b.conds = append(b.conds, col+" = "+b.arg(v))
}

func (b *sqlCondBuilder) neq(col string, v any) {
	b.conds = append(b.conds, col+" <> "+b.arg(v))
}

func (b *sqlCondBuilder) inInt64(col string, ids []int64) {
	if len(ids) == 0 {
		b.conds = append(b.conds, "1 = 0")
		return
	}
	start := len(b.args) + 1
	for _, id := range ids {
		b.args = append(b.args, id)
	}
	b.conds = append(b.conds, col+" IN ("+sqlPlaceholders(start, len(ids))+")")
}

func (b *sqlCondBuilder) inString(col string, vals []string) {
	if len(vals) == 0 {
		b.conds = append(b.conds, "1 = 0")
		return
	}
	start := len(b.args) + 1
	for _, v := range vals {
		b.args = append(b.args, v)
	}
	b.conds = append(b.conds, col+" IN ("+sqlPlaceholders(start, len(vals))+")")
}

func (b *sqlCondBuilder) whereSQL() string {
	if len(b.conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(b.conds, " AND ")
}

func (b *sqlCondBuilder) clone() *sqlCondBuilder {
	out := &sqlCondBuilder{
		conds: make([]string, len(b.conds)),
		args:  make([]any, len(b.args)),
	}
	copy(out.conds, b.conds)
	copy(out.args, b.args)
	return out
}

func softDeleteClause(ctx context.Context, colPrefix string) string {
	if mixins.IsSkipSoftDelete(ctx) {
		return ""
	}
	if colPrefix == "" {
		return "deleted_at IS NULL"
	}
	return colPrefix + "deleted_at IS NULL"
}

func sqlLikeContainsPattern(raw string) string {
	return "%" + escapeLikePattern(raw) + "%"
}

func sqlContainsFoldExpr(col, placeholder string) string {
	return "LOWER(" + col + ") LIKE LOWER(" + placeholder + `) ESCAPE '\'`
}

func sqlNullStringArg(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func sqlNullNonEmptyStringArg(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func sqlNullIntArg(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func sqlNullInt64Arg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func sqlNullFloat64Arg(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func sqlNullTimeArg(v *time.Time) any {
	if v == nil {
		return nil
	}
	return *v
}

func sqlNullStringPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func sqlNullIntPtr(ni sql.NullInt64) *int {
	if !ni.Valid {
		return nil
	}
	v := int(ni.Int64)
	return &v
}

func sqlNullInt64Ptr(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	v := ni.Int64
	return &v
}

func sqlNullFloat64Ptr(nf sql.NullFloat64) *float64 {
	if !nf.Valid {
		return nil
	}
	v := nf.Float64
	return &v
}

func sqlNullTimePtr(nt sql.NullTime) *time.Time {
	if !nt.Valid {
		return nil
	}
	v := nt.Time
	return &v
}

func marshalJSONString(v any, label string) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal %s: %w", label, err)
	}
	return string(raw), nil
}

func sqlQueryExists(ctx context.Context, q sqlQueryer, query string, args ...any) (bool, error) {
	var marker int
	err := scanSingleRow(ctx, q, query, args, &marker)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func sqlQueryCount(ctx context.Context, q sqlQueryer, query string, args ...any) (int64, error) {
	var count int64
	if err := scanSingleRow(ctx, q, query, args, &count); err != nil {
		return 0, err
	}
	return count, nil
}

func sqlQueryInt64s(ctx context.Context, q sqlQueryer, query string, args ...any) (ids []int64, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	ids = make([]int64, 0)
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func sqlQueryStrings(ctx context.Context, q sqlQueryer, query string, args ...any) (out []string, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	out = make([]string, 0)
	for rows.Next() {
		var v sql.NullString
		if scanErr := rows.Scan(&v); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, v.String)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// =============================================================================
// Group SQL Layer
// =============================================================================

const groupSQLColumns = `
	id, created_at, updated_at,
	name, description, rate_multiplier,
	peak_rate_enabled, peak_start, peak_end, peak_rate_multiplier,
	is_exclusive, status, duplicate_operation_id,
	platform, subscription_type, daily_reset_mode,
	daily_limit_usd, weekly_limit_usd, monthly_limit_usd, default_validity_days,
	allow_image_generation, allow_batch_image_generation,
	image_rate_independent, image_rate_multiplier,
	image_price_1k, image_price_2k, image_price_4k,
	batch_image_discount_multiplier, batch_image_hold_multiplier,
	video_rate_independent, video_rate_multiplier,
	video_price_480p, video_price_720p, video_price_1080p, video_model_prices,
	web_search_price_per_call,
	tool_rate_independent, tool_rate_multiplier,
	search_price_per_1k, fetch_price_per_1k, ocr_price_per_1k_pages,
	search_provider_base_url, search_provider_api_key,
	grok_moderation_refusal_price,
	audio_realtime_price_per_min, audio_tts_price_per_million_chars, audio_stt_price_per_hour,
	long_context_pricing_enabled, model_pricing,
	claude_code_only, fallback_group_id, fallback_group_id_on_invalid_request,
	model_routing, model_routing_enabled, mcp_xml_inject, supported_model_scopes,
	sort_order, allow_messages_dispatch, cross_protocol_conversion_enabled,
	return_requested_model, save_response_msg_id, redact_upstream_errors, auto_priority_by_rate_enabled, strict_messages_validation, ccs_preferred_model,
	allow_live, force_openai_fast, free_openai_fast,
	openai_fast_multiplier, openai_ultrafast_multiplier,
	require_oauth_only, require_privacy_set, default_mapped_model,
	messages_dispatch_model_config, model_allowlist, codex_models_manifest_config,
	rpm_limit, max_reasoning_effort, max_reasoning_effort_over_limit, reasoning_effort_mappings,
	profit_control_enabled, profit_min_margin, profit_safety_buffer,
	subsite_distributable, subsite_only, subsite_min_rate_multiplier,
	subsite_id, self_operated_funding_mode`

func validateGroupInput(g *service.Group) error {
	if g == nil {
		return errors.New("group is nil")
	}
	if err := service.ValidateGroupName(g.Name); err != nil {
		return err
	}
	for _, item := range []struct {
		name string
		val  *float64
	}{
		{"search_price_per_1k", g.SearchPricePer1k},
		{"fetch_price_per_1k", g.FetchPricePer1k},
		{"ocr_price_per_1k_pages", g.OCRPricePer1kPages},
		{"grok_moderation_refusal_price", g.GrokModerationRefusalPrice},
		{"audio_realtime_price_per_min", g.AudioRealtimePricePerMin},
		{"audio_tts_price_per_million_chars", g.AudioTTSPricePerMillionChars},
		{"audio_stt_price_per_hour", g.AudioSTTPricePerHour},
	} {
		if item.val != nil && *item.val < 0 {
			return fmt.Errorf("group %s must be >= 0", item.name)
		}
	}
	return nil
}

// groupAuthLeftJoinColumns selects the exact same column order as groupSQLColumns
// from alias g, coalescing non-nullable Go scan targets so LEFT JOIN NULL rows scan cleanly.
const groupAuthLeftJoinColumns = `
	COALESCE(g.id, 0), COALESCE(g.created_at, TIMESTAMPTZ 'epoch'), COALESCE(g.updated_at, TIMESTAMPTZ 'epoch'),
	COALESCE(g.name, ''), g.description, COALESCE(g.rate_multiplier, 0),
	COALESCE(g.peak_rate_enabled, false), COALESCE(g.peak_start, ''), COALESCE(g.peak_end, ''), COALESCE(g.peak_rate_multiplier, 0),
	COALESCE(g.is_exclusive, false), COALESCE(g.status, ''), g.duplicate_operation_id,
	COALESCE(g.platform, ''), COALESCE(g.subscription_type, ''), COALESCE(g.daily_reset_mode, ''),
	g.daily_limit_usd, g.weekly_limit_usd, g.monthly_limit_usd, COALESCE(g.default_validity_days, 0),
	COALESCE(g.allow_image_generation, false), COALESCE(g.allow_batch_image_generation, false),
	COALESCE(g.image_rate_independent, false), COALESCE(g.image_rate_multiplier, 0),
	g.image_price_1k, g.image_price_2k, g.image_price_4k,
	COALESCE(g.batch_image_discount_multiplier, 0), COALESCE(g.batch_image_hold_multiplier, 0),
	COALESCE(g.video_rate_independent, false), COALESCE(g.video_rate_multiplier, 0),
	g.video_price_480p, g.video_price_720p, g.video_price_1080p, g.video_model_prices,
	g.web_search_price_per_call,
	COALESCE(g.tool_rate_independent, false), COALESCE(g.tool_rate_multiplier, 0),
	g.search_price_per_1k, g.fetch_price_per_1k, g.ocr_price_per_1k_pages,
	g.search_provider_base_url, g.search_provider_api_key,
	g.grok_moderation_refusal_price,
	g.audio_realtime_price_per_min, g.audio_tts_price_per_million_chars, g.audio_stt_price_per_hour,
	COALESCE(g.long_context_pricing_enabled, false), g.model_pricing,
	COALESCE(g.claude_code_only, false), g.fallback_group_id, g.fallback_group_id_on_invalid_request,
	g.model_routing, COALESCE(g.model_routing_enabled, false), COALESCE(g.mcp_xml_inject, false), g.supported_model_scopes,
	COALESCE(g.sort_order, 0), COALESCE(g.allow_messages_dispatch, false), COALESCE(g.cross_protocol_conversion_enabled, false),
	COALESCE(g.return_requested_model, false), COALESCE(g.save_response_msg_id, false), COALESCE(g.redact_upstream_errors, false), COALESCE(g.auto_priority_by_rate_enabled, false), COALESCE(g.strict_messages_validation, false), COALESCE(g.ccs_preferred_model, ''),
	COALESCE(g.allow_live, false), COALESCE(g.force_openai_fast, false), COALESCE(g.free_openai_fast, false),
	g.openai_fast_multiplier, g.openai_ultrafast_multiplier,
	COALESCE(g.require_oauth_only, false), COALESCE(g.require_privacy_set, false), COALESCE(g.default_mapped_model, ''),
	g.messages_dispatch_model_config, g.model_allowlist, g.codex_models_manifest_config,
	COALESCE(g.rpm_limit, 0), COALESCE(g.max_reasoning_effort, ''), COALESCE(g.max_reasoning_effort_over_limit, ''), g.reasoning_effort_mappings,
	COALESCE(g.profit_control_enabled, false), COALESCE(g.profit_min_margin, 0), COALESCE(g.profit_safety_buffer, 0),
	COALESCE(g.subsite_distributable, false), COALESCE(g.subsite_only, false), g.subsite_min_rate_multiplier,
	g.subsite_id, g.self_operated_funding_mode`

type groupRowScanner struct {
	g                              service.Group
	description                    sql.NullString
	duplicateOpID                  sql.NullString
	dailyLimitUSD                  sql.NullFloat64
	weeklyLimitUSD                 sql.NullFloat64
	monthlyLimitUSD                sql.NullFloat64
	imagePrice1K                   sql.NullFloat64
	imagePrice2K                   sql.NullFloat64
	imagePrice4K                   sql.NullFloat64
	videoPrice480P                 sql.NullFloat64
	videoPrice720P                 sql.NullFloat64
	videoPrice1080P                sql.NullFloat64
	videoModelPricesRaw            []byte
	webSearchPricePerCall          sql.NullFloat64
	searchPricePer1k               sql.NullFloat64
	fetchPricePer1k                sql.NullFloat64
	ocrPricePer1kPages             sql.NullFloat64
	searchProviderBaseURL          sql.NullString
	searchProviderAPIKey           sql.NullString
	grokModerationRefusalPrice     sql.NullFloat64
	audioRealtimePricePerMin       sql.NullFloat64
	audioTTSPricePerMillionChars   sql.NullFloat64
	audioSTTPricePerHour           sql.NullFloat64
	modelPricingRaw                []byte
	fallbackGroupID                sql.NullInt64
	fallbackGroupIDOnInvalidReq    sql.NullInt64
	modelRoutingRaw                []byte
	supportedModelScopesRaw        []byte
	openaiFastMultiplier           sql.NullFloat64
	openaiUltrafastMultiplier      sql.NullFloat64
	messagesDispatchModelConfigRaw []byte
	modelAllowlistRaw              []byte
	codexModelsManifestConfigRaw   []byte
	reasoningEffortMappingsRaw     []byte
	subsiteMinRateMultiplier       sql.NullFloat64
	subsiteID                      sql.NullInt64
	selfOperatedFundingMode        sql.NullString
}

func (s *groupRowScanner) dests() []any {
	return []any{
		&s.g.ID, &s.g.CreatedAt, &s.g.UpdatedAt,
		&s.g.Name, &s.description, &s.g.RateMultiplier,
		&s.g.PeakRateEnabled, &s.g.PeakStart, &s.g.PeakEnd, &s.g.PeakRateMultiplier,
		&s.g.IsExclusive, &s.g.Status, &s.duplicateOpID,
		&s.g.Platform, &s.g.SubscriptionType, &s.g.DailyResetMode,
		&s.dailyLimitUSD, &s.weeklyLimitUSD, &s.monthlyLimitUSD, &s.g.DefaultValidityDays,
		&s.g.AllowImageGeneration, &s.g.AllowBatchImageGeneration,
		&s.g.ImageRateIndependent, &s.g.ImageRateMultiplier,
		&s.imagePrice1K, &s.imagePrice2K, &s.imagePrice4K,
		&s.g.BatchImageDiscountMultiplier, &s.g.BatchImageHoldMultiplier,
		&s.g.VideoRateIndependent, &s.g.VideoRateMultiplier,
		&s.videoPrice480P, &s.videoPrice720P, &s.videoPrice1080P, &s.videoModelPricesRaw,
		&s.webSearchPricePerCall,
		&s.g.ToolRateIndependent, &s.g.ToolRateMultiplier,
		&s.searchPricePer1k, &s.fetchPricePer1k, &s.ocrPricePer1kPages,
		&s.searchProviderBaseURL, &s.searchProviderAPIKey,
		&s.grokModerationRefusalPrice,
		&s.audioRealtimePricePerMin, &s.audioTTSPricePerMillionChars, &s.audioSTTPricePerHour,
		&s.g.LongContextPricingEnabled, &s.modelPricingRaw,
		&s.g.ClaudeCodeOnly, &s.fallbackGroupID, &s.fallbackGroupIDOnInvalidReq,
		&s.modelRoutingRaw, &s.g.ModelRoutingEnabled, &s.g.MCPXMLInject, &s.supportedModelScopesRaw,
		&s.g.SortOrder, &s.g.AllowMessagesDispatch, &s.g.CrossProtocolConversionEnabled,
		&s.g.ReturnRequestedModel, &s.g.SaveResponseMsgID, &s.g.RedactUpstreamErrors, &s.g.AutoPriorityByRateEnabled, &s.g.StrictMessagesValidation, &s.g.CCSPreferredModel,
		&s.g.AllowLive, &s.g.ForceOpenAIFast, &s.g.FreeOpenAIFast,
		&s.openaiFastMultiplier, &s.openaiUltrafastMultiplier,
		&s.g.RequireOAuthOnly, &s.g.RequirePrivacySet, &s.g.DefaultMappedModel,
		&s.messagesDispatchModelConfigRaw, &s.modelAllowlistRaw, &s.codexModelsManifestConfigRaw,
		&s.g.RPMLimit, &s.g.MaxReasoningEffort, &s.g.MaxReasoningEffortOverLimit, &s.reasoningEffortMappingsRaw,
		&s.g.ProfitControlEnabled, &s.g.ProfitMinMargin, &s.g.ProfitSafetyBuffer,
		&s.g.SubsiteDistributable, &s.g.SubsiteOnly, &s.subsiteMinRateMultiplier,
		&s.subsiteID, &s.selfOperatedFundingMode,
	}
}

func (s *groupRowScanner) build() (*service.Group, error) {
	g := &s.g
	g.Hydrated = true
	g.Description = s.description.String
	g.DuplicateOperationID = s.duplicateOpID.String
	g.DailyResetMode = service.NormalizeDailyResetMode(g.DailyResetMode)
	g.DailyLimitUSD = sqlNullFloat64Ptr(s.dailyLimitUSD)
	g.WeeklyLimitUSD = sqlNullFloat64Ptr(s.weeklyLimitUSD)
	g.MonthlyLimitUSD = sqlNullFloat64Ptr(s.monthlyLimitUSD)
	g.ImagePrice1K = sqlNullFloat64Ptr(s.imagePrice1K)
	g.ImagePrice2K = sqlNullFloat64Ptr(s.imagePrice2K)
	g.ImagePrice4K = sqlNullFloat64Ptr(s.imagePrice4K)
	g.VideoPrice480P = sqlNullFloat64Ptr(s.videoPrice480P)
	g.VideoPrice720P = sqlNullFloat64Ptr(s.videoPrice720P)
	g.VideoPrice1080P = sqlNullFloat64Ptr(s.videoPrice1080P)
	if len(s.videoModelPricesRaw) > 0 && string(s.videoModelPricesRaw) != "null" {
		var rawPrices map[string]map[string]float64
		if err := json.Unmarshal(s.videoModelPricesRaw, &rawPrices); err != nil {
			return nil, fmt.Errorf("unmarshal groups.video_model_prices (id=%d): %w", g.ID, err)
		}
		g.VideoModelPrices = service.NormalizeVideoModelPrices(rawPrices)
	}
	g.WebSearchPricePerCall = sqlNullFloat64Ptr(s.webSearchPricePerCall)
	g.SearchPricePer1k = sqlNullFloat64Ptr(s.searchPricePer1k)
	g.FetchPricePer1k = sqlNullFloat64Ptr(s.fetchPricePer1k)
	g.OCRPricePer1kPages = sqlNullFloat64Ptr(s.ocrPricePer1kPages)
	g.SearchProviderBaseURL = sqlNullStringPtr(s.searchProviderBaseURL)
	g.SearchProviderAPIKey = sqlNullStringPtr(s.searchProviderAPIKey)
	g.GrokModerationRefusalPrice = sqlNullFloat64Ptr(s.grokModerationRefusalPrice)
	g.AudioRealtimePricePerMin = sqlNullFloat64Ptr(s.audioRealtimePricePerMin)
	g.AudioTTSPricePerMillionChars = sqlNullFloat64Ptr(s.audioTTSPricePerMillionChars)
	g.AudioSTTPricePerHour = sqlNullFloat64Ptr(s.audioSTTPricePerHour)
	if len(s.modelPricingRaw) > 0 && string(s.modelPricingRaw) != "null" {
		var modelPricing []service.ChannelModelPricing
		if err := json.Unmarshal(s.modelPricingRaw, &modelPricing); err != nil {
			slog.Warn("group model_pricing unmarshal failed; falling back to channel/builtin pricing",
				"group_id", g.ID, "error", err)
			modelPricing = nil
		}
		g.ModelPricing = modelPricing
	}
	g.FallbackGroupID = sqlNullInt64Ptr(s.fallbackGroupID)
	g.FallbackGroupIDOnInvalidRequest = sqlNullInt64Ptr(s.fallbackGroupIDOnInvalidReq)
	if len(s.modelRoutingRaw) > 0 && string(s.modelRoutingRaw) != "null" {
		var routing map[string][]int64
		if err := json.Unmarshal(s.modelRoutingRaw, &routing); err != nil {
			return nil, fmt.Errorf("unmarshal groups.model_routing (id=%d): %w", g.ID, err)
		}
		g.ModelRouting = routing
	}
	if len(s.supportedModelScopesRaw) > 0 && string(s.supportedModelScopesRaw) != "null" {
		var scopes []string
		if err := json.Unmarshal(s.supportedModelScopesRaw, &scopes); err != nil {
			return nil, fmt.Errorf("unmarshal groups.supported_model_scopes (id=%d): %w", g.ID, err)
		}
		g.SupportedModelScopes = scopes
	}
	g.OpenAIFastMultiplier = sqlNullFloat64Ptr(s.openaiFastMultiplier)
	g.OpenAIUltrafastMultiplier = sqlNullFloat64Ptr(s.openaiUltrafastMultiplier)
	if len(s.messagesDispatchModelConfigRaw) > 0 && string(s.messagesDispatchModelConfigRaw) != "null" {
		if err := json.Unmarshal(s.messagesDispatchModelConfigRaw, &g.MessagesDispatchModelConfig); err != nil {
			return nil, fmt.Errorf("unmarshal groups.messages_dispatch_model_config (id=%d): %w", g.ID, err)
		}
	}
	if len(s.modelAllowlistRaw) > 0 && string(s.modelAllowlistRaw) != "null" {
		var domAllowlist domain.GroupModelAllowlist
		if err := json.Unmarshal(s.modelAllowlistRaw, &domAllowlist); err != nil {
			return nil, fmt.Errorf("unmarshal groups.model_allowlist (id=%d): %w", g.ID, err)
		}
		g.ModelAllowlist = service.GroupModelAllowlistFromDomain(domAllowlist)
	}
	if len(s.codexModelsManifestConfigRaw) > 0 && string(s.codexModelsManifestConfigRaw) != "null" {
		if err := json.Unmarshal(s.codexModelsManifestConfigRaw, &g.CodexModelsManifestConfig); err != nil {
			return nil, fmt.Errorf("unmarshal groups.codex_models_manifest_config (id=%d): %w", g.ID, err)
		}
	}
	if len(s.reasoningEffortMappingsRaw) > 0 && string(s.reasoningEffortMappingsRaw) != "null" {
		if err := json.Unmarshal(s.reasoningEffortMappingsRaw, &g.ReasoningEffortMappings); err != nil {
			return nil, fmt.Errorf("unmarshal groups.reasoning_effort_mappings (id=%d): %w", g.ID, err)
		}
	}
	g.SubsiteMinRateMultiplier = sqlNullFloat64Ptr(s.subsiteMinRateMultiplier)
	g.SubsiteID = sqlNullInt64Ptr(s.subsiteID)
	g.SelfOperatedFundingMode = sqlNullStringPtr(s.selfOperatedFundingMode)

	return g, nil
}

func scanGroupRow(rows *sql.Rows) (*service.Group, error) {
	var s groupRowScanner
	if err := rows.Scan(s.dests()...); err != nil {
		return nil, err
	}
	return s.build()
}

func queryGroupsList(ctx context.Context, q sqlQueryer, query string, args ...any) (out []*service.Group, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	out = make([]*service.Group, 0)
	for rows.Next() {
		item, scanErr := scanGroupRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queryGroupOnly(ctx context.Context, q sqlQueryer, query string, args ...any) (out *service.Group, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	out, err = scanGroupRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrSQLNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queryGroupFirst(ctx context.Context, q sqlQueryer, query string, args ...any) (out *service.Group, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	out, err = scanGroupRow(rows)
	if err != nil {
		return nil, err
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queryGroupsByIDs(ctx context.Context, q sqlQueryer, ids []int64) (map[int64]*service.Group, error) {
	out := make(map[int64]*service.Group)
	uniqueIDs := uniquePositiveInt64s(ids)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	sd := softDeleteClause(ctx, "")
	for start := 0; start < len(uniqueIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		wb := &sqlCondBuilder{}
		wb.inInt64("id", chunk)
		wb.add(sd)
		list, err := queryGroupsList(ctx, q, `SELECT `+groupSQLColumns+` FROM groups`+wb.whereSQL(), wb.args...)
		if err != nil {
			return nil, err
		}
		for _, g := range list {
			out[g.ID] = g
		}
	}
	return out, nil
}

func queryGroupsByIDsCompact(ctx context.Context, q sqlQueryer, ids []int64) (out map[int64]*service.Group, err error) {
	out = make(map[int64]*service.Group)
	uniqueIDs := uniquePositiveInt64s(ids)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	sd := softDeleteClause(ctx, "")
	for start := 0; start < len(uniqueIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		wb := &sqlCondBuilder{}
		wb.inInt64("id", chunk)
		wb.add(sd)
		rows, qErr := q.QueryContext(ctx, `SELECT id, name FROM groups`+wb.whereSQL(), wb.args...)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var id int64
			var name string
			if scanErr := rows.Scan(&id, &name); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			out[id] = &service.Group{
				ID:             id,
				Name:           name,
				Hydrated:       true,
				DailyResetMode: service.DailyResetModeCalendar,
			}
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return nil, rowsErr
		}
		if closeErr := rows.Close(); closeErr != nil {
			return nil, closeErr
		}
	}
	return out, nil
}

func softDeleteGroups(ctx context.Context, exec sqlExecutor, whereClause string, args ...any) (int64, error) {
	if mixins.IsSkipSoftDelete(ctx) {
		res, err := exec.ExecContext(ctx, `DELETE FROM groups WHERE `+whereClause, args...)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	now := time.Now()
	nowPlaceholder := "$" + strconv.Itoa(len(args)+1)
	fullArgs := append(append([]any{}, args...), now)
	res, err := exec.ExecContext(
		ctx,
		`UPDATE groups SET deleted_at = `+nowPlaceholder+`, updated_at = `+nowPlaceholder+` WHERE deleted_at IS NULL AND (`+whereClause+`)`,
		fullArgs...,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// =============================================================================
// APIKey SQL Layer
// =============================================================================

const apiKeySQLColumns = `
	id, created_at, updated_at,
	user_id, key, key_hash, key_prefix, name, group_id, team_id, status,
	last_used_at, key_rotated_at,
	ip_whitelist, ip_blacklist, auto_block_datacenter_ips,
	quota, quota_used, expires_at,
	rate_limit_5h, rate_limit_1d, rate_limit_7d,
	usage_5h, usage_1d, usage_7d,
	window_5h_start, window_1d_start, window_7d_start,
	concurrency_limit, anthropic_cache_ttl_mode, deepseek_tool_injection_enabled,
	disabled_by_scope, disabled_by_subsite_id, disable_reason, disabled_at`

func validateAPIKeyInput(k *service.APIKey) error {
	if k == nil {
		return errors.New("api key is nil")
	}
	if k.Name == "" {
		return errors.New("api key name cannot be empty")
	}
	if len(k.Name) > 100 {
		return errors.New("api key name exceeds max length 100")
	}
	if k.ConcurrencyLimit < 0 {
		return errors.New("api key concurrency_limit cannot be negative")
	}
	return nil
}

const apiKeySQLColumnsAliased = `
	ak.id, ak.created_at, ak.updated_at,
	ak.user_id, ak.key, ak.key_hash, ak.key_prefix, ak.name, ak.group_id, ak.team_id, ak.status,
	ak.last_used_at, ak.key_rotated_at,
	ak.ip_whitelist, ak.ip_blacklist, ak.auto_block_datacenter_ips,
	ak.quota, ak.quota_used, ak.expires_at,
	ak.rate_limit_5h, ak.rate_limit_1d, ak.rate_limit_7d,
	ak.usage_5h, ak.usage_1d, ak.usage_7d,
	ak.window_5h_start, ak.window_1d_start, ak.window_7d_start,
	ak.concurrency_limit, ak.anthropic_cache_ttl_mode, ak.deepseek_tool_injection_enabled,
	ak.disabled_by_scope, ak.disabled_by_subsite_id, ak.disable_reason, ak.disabled_at`

type apiKeyRowScanner struct {
	k                   service.APIKey
	keyPlain            sql.NullString
	keyHash             sql.NullString
	keyPrefix           sql.NullString
	groupID             sql.NullInt64
	teamID              sql.NullInt64
	lastUsedAt          sql.NullTime
	keyRotatedAt        sql.NullTime
	ipWhitelistRaw      []byte
	ipBlacklistRaw      []byte
	expiresAt           sql.NullTime
	window5hStart       sql.NullTime
	window1dStart       sql.NullTime
	window7dStart       sql.NullTime
	deepseekToolEnabled bool
	disabledByScope     sql.NullString
	disabledBySubsiteID sql.NullInt64
	disableReason       sql.NullString
	disabledAt          sql.NullTime
}

func (s *apiKeyRowScanner) dests() []any {
	return []any{
		&s.k.ID, &s.k.CreatedAt, &s.k.UpdatedAt,
		&s.k.UserID, &s.keyPlain, &s.keyHash, &s.keyPrefix, &s.k.Name, &s.groupID, &s.teamID, &s.k.Status,
		&s.lastUsedAt, &s.keyRotatedAt,
		&s.ipWhitelistRaw, &s.ipBlacklistRaw, &s.k.AutoBlockDatacenterIPs,
		&s.k.Quota, &s.k.QuotaUsed, &s.expiresAt,
		&s.k.RateLimit5h, &s.k.RateLimit1d, &s.k.RateLimit7d,
		&s.k.Usage5h, &s.k.Usage1d, &s.k.Usage7d,
		&s.window5hStart, &s.window1dStart, &s.window7dStart,
		&s.k.ConcurrencyLimit, &s.k.AnthropicCacheTTLMode, &s.deepseekToolEnabled,
		&s.disabledByScope, &s.disabledBySubsiteID, &s.disableReason, &s.disabledAt,
	}
}

func (s *apiKeyRowScanner) build() (*service.APIKey, error) {
	k := &s.k
	k.Key = s.keyPlain.String
	k.KeyHash = s.keyHash.String
	k.KeyPrefix = s.keyPrefix.String
	k.GroupID = sqlNullInt64Ptr(s.groupID)
	k.TeamID = sqlNullInt64Ptr(s.teamID)
	k.LastUsedAt = sqlNullTimePtr(s.lastUsedAt)
	k.KeyRotatedAt = sqlNullTimePtr(s.keyRotatedAt)
	if len(s.ipWhitelistRaw) > 0 && string(s.ipWhitelistRaw) != "null" {
		if err := json.Unmarshal(s.ipWhitelistRaw, &k.IPWhitelist); err != nil {
			return nil, fmt.Errorf("unmarshal api_keys.ip_whitelist (id=%d): %w", k.ID, err)
		}
	}
	if len(s.ipBlacklistRaw) > 0 && string(s.ipBlacklistRaw) != "null" {
		if err := json.Unmarshal(s.ipBlacklistRaw, &k.IPBlacklist); err != nil {
			return nil, fmt.Errorf("unmarshal api_keys.ip_blacklist (id=%d): %w", k.ID, err)
		}
	}
	k.ExpiresAt = sqlNullTimePtr(s.expiresAt)
	k.Window5hStart = sqlNullTimePtr(s.window5hStart)
	k.Window1dStart = sqlNullTimePtr(s.window1dStart)
	k.Window7dStart = sqlNullTimePtr(s.window7dStart)
	k.AnthropicCacheTTLMode = service.NormalizeAnthropicCacheTTLMode(k.AnthropicCacheTTLMode)
	deepseekVal := s.deepseekToolEnabled
	k.DeepSeekToolInjectionEnabled = &deepseekVal
	k.DisabledByScope = strings.TrimSpace(s.disabledByScope.String)
	k.DisabledBySubsiteID = sqlNullInt64Ptr(s.disabledBySubsiteID)
	k.DisableReason = s.disableReason.String
	k.DisabledAt = sqlNullTimePtr(s.disabledAt)
	return k, nil
}

func scanAPIKeyRow(rows *sql.Rows) (*service.APIKey, error) {
	var s apiKeyRowScanner
	if err := rows.Scan(s.dests()...); err != nil {
		return nil, err
	}
	return s.build()
}

func queryAPIKeysList(ctx context.Context, q sqlQueryer, query string, args ...any) (out []*service.APIKey, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	out = make([]*service.APIKey, 0)
	for rows.Next() {
		item, scanErr := scanAPIKeyRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queryAPIKeyOnly(ctx context.Context, q sqlQueryer, query string, args ...any) (out *service.APIKey, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	out, err = scanAPIKeyRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrSQLNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queryAPIKeysByIDs(ctx context.Context, q sqlQueryer, ids []int64) (map[int64]*service.APIKey, error) {
	out := make(map[int64]*service.APIKey)
	uniqueIDs := uniquePositiveInt64s(ids)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	sd := softDeleteClause(ctx, "")
	for start := 0; start < len(uniqueIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		wb := &sqlCondBuilder{}
		wb.inInt64("id", chunk)
		wb.add(sd)
		list, err := queryAPIKeysList(ctx, q, `SELECT `+apiKeySQLColumns+` FROM api_keys`+wb.whereSQL(), wb.args...)
		if err != nil {
			return nil, err
		}
		for _, k := range list {
			out[k.ID] = k
		}
	}
	return out, nil
}

func queryAPIKeysByIDsCompact(ctx context.Context, q sqlQueryer, ids []int64) (out map[int64]*service.APIKey, err error) {
	out = make(map[int64]*service.APIKey)
	uniqueIDs := uniquePositiveInt64s(ids)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	sd := softDeleteClause(ctx, "")
	for start := 0; start < len(uniqueIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		wb := &sqlCondBuilder{}
		wb.inInt64("id", chunk)
		wb.add(sd)
		rows, qErr := q.QueryContext(ctx, `SELECT id, name FROM api_keys`+wb.whereSQL(), wb.args...)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var id int64
			var name string
			if scanErr := rows.Scan(&id, &name); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			disabled := false
			out[id] = &service.APIKey{
				ID:                           id,
				Name:                         name,
				AnthropicCacheTTLMode:        service.NormalizeAnthropicCacheTTLMode(""),
				DeepSeekToolInjectionEnabled: &disabled,
			}
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return nil, rowsErr
		}
		if closeErr := rows.Close(); closeErr != nil {
			return nil, closeErr
		}
	}
	return out, nil
}

// =============================================================================
// Account SQL Layer
// =============================================================================

const accountSQLColumns = `
	id, created_at, updated_at,
	name, notes, platform, type,
	credentials, credentials_cipher, extra,
	proxy_id, proxy_fallback_origin_id,
	concurrency, load_factor, priority, rate_multiplier,
	status, error_message, last_used_at, expires_at,
	auto_pause_on_expired, schedulable,
	rate_limited_at, rate_limit_reset_at, overload_until,
	temp_unschedulable_until, temp_unschedulable_reason,
	session_window_start, session_window_end, session_window_status,
	quota_dimension, subsite_id, parent_account_id`

func validateAccountInput(a *service.Account) error {
	if a == nil {
		return service.ErrAccountNilInput
	}
	if a.Name == "" {
		return errors.New("account name cannot be empty")
	}
	if len(a.Name) > 100 {
		return errors.New("account name exceeds max length 100")
	}
	if a.Platform == "" {
		return errors.New("account platform cannot be empty")
	}
	if len(a.Platform) > 50 {
		return errors.New("account platform exceeds max length 50")
	}
	if a.Type == "" {
		return errors.New("account type cannot be empty")
	}
	if len(a.Type) > 20 {
		return errors.New("account type exceeds max length 20")
	}
	qd := a.QuotaDimensionOrDefault()
	if qd != service.QuotaDimensionGlobal && qd != service.QuotaDimensionSpark {
		return fmt.Errorf("invalid account quota_dimension %q", qd)
	}
	return nil
}

func scanAccountRow(rows *sql.Rows) (*service.Account, error) {
	var (
		a                       service.Account
		notes                   sql.NullString
		credentialsRaw          []byte
		credentialsCipher       sql.NullString
		extraRaw                []byte
		proxyID                 sql.NullInt64
		proxyFallbackOriginID   sql.NullInt64
		loadFactor              sql.NullInt64
		rateMultiplier          float64
		errorMessage            sql.NullString
		lastUsedAt              sql.NullTime
		expiresAt               sql.NullTime
		rateLimitedAt           sql.NullTime
		rateLimitResetAt        sql.NullTime
		overloadUntil           sql.NullTime
		tempUnschedulableUntil  sql.NullTime
		tempUnschedulableReason sql.NullString
		sessionWindowStart      sql.NullTime
		sessionWindowEnd        sql.NullTime
		sessionWindowStatus     sql.NullString
		subsiteID               sql.NullInt64
		parentAccountID         sql.NullInt64
	)
	if err := rows.Scan(
		&a.ID, &a.CreatedAt, &a.UpdatedAt,
		&a.Name, &notes, &a.Platform, &a.Type,
		&credentialsRaw, &credentialsCipher, &extraRaw,
		&proxyID, &proxyFallbackOriginID,
		&a.Concurrency, &loadFactor, &a.Priority, &rateMultiplier,
		&a.Status, &errorMessage, &lastUsedAt, &expiresAt,
		&a.AutoPauseOnExpired, &a.Schedulable,
		&rateLimitedAt, &rateLimitResetAt, &overloadUntil,
		&tempUnschedulableUntil, &tempUnschedulableReason,
		&sessionWindowStart, &sessionWindowEnd, &sessionWindowStatus,
		&a.QuotaDimension, &subsiteID, &parentAccountID,
	); err != nil {
		return nil, err
	}

	credentials, err := accountCredentialsFromRawBytes(a.ID, credentialsRaw, sqlNullStringPtr(credentialsCipher))
	if err != nil {
		return nil, err
	}
	var extra map[string]any
	if len(extraRaw) > 0 && string(extraRaw) != "null" {
		if err := json.Unmarshal(extraRaw, &extra); err != nil {
			return nil, fmt.Errorf("unmarshal accounts.extra (id=%d): %w", a.ID, err)
		}
	}

	rm := rateMultiplier
	a.Notes = sqlNullStringPtr(notes)
	a.Credentials = credentials
	a.Extra = extra
	a.ProxyID = sqlNullInt64Ptr(proxyID)
	a.ProxyFallbackOriginID = sqlNullInt64Ptr(proxyFallbackOriginID)
	a.LoadFactor = sqlNullIntPtr(loadFactor)
	a.RateMultiplier = &rm
	a.ErrorMessage = errorMessage.String
	a.LastUsedAt = sqlNullTimePtr(lastUsedAt)
	a.ExpiresAt = sqlNullTimePtr(expiresAt)
	a.RateLimitedAt = sqlNullTimePtr(rateLimitedAt)
	a.RateLimitResetAt = sqlNullTimePtr(rateLimitResetAt)
	a.OverloadUntil = sqlNullTimePtr(overloadUntil)
	a.TempUnschedulableUntil = sqlNullTimePtr(tempUnschedulableUntil)
	a.TempUnschedulableReason = tempUnschedulableReason.String
	a.SessionWindowStart = sqlNullTimePtr(sessionWindowStart)
	a.SessionWindowEnd = sqlNullTimePtr(sessionWindowEnd)
	a.SessionWindowStatus = sessionWindowStatus.String
	a.SubsiteID = sqlNullInt64Ptr(subsiteID)
	a.ParentAccountID = sqlNullInt64Ptr(parentAccountID)

	return &a, nil
}

func queryAccountsList(ctx context.Context, q sqlQueryer, query string, args ...any) (out []*service.Account, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	out = make([]*service.Account, 0)
	for rows.Next() {
		item, scanErr := scanAccountRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queryAccountOnly(ctx context.Context, q sqlQueryer, query string, args ...any) (out *service.Account, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	out, err = scanAccountRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrSQLNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queryAccountsByIDs(ctx context.Context, q sqlQueryer, ids []int64) (map[int64]*service.Account, error) {
	out := make(map[int64]*service.Account)
	uniqueIDs := uniquePositiveInt64s(ids)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	sd := softDeleteClause(ctx, "")
	for start := 0; start < len(uniqueIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		wb := &sqlCondBuilder{}
		wb.inInt64("id", chunk)
		wb.add(sd)
		list, err := queryAccountsList(ctx, q, `SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(), wb.args...)
		if err != nil {
			return nil, err
		}
		for _, a := range list {
			out[a.ID] = a
		}
	}
	return out, nil
}

func queryAccountsByIDsCompact(ctx context.Context, q sqlQueryer, ids []int64, isPostgres bool) (out map[int64]*service.Account, err error) {
	out = make(map[int64]*service.Account)
	uniqueIDs := uniquePositiveInt64s(ids)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	sd := softDeleteClause(ctx, "")
	rawURLExpr := `COALESCE(
		NULLIF(TRIM(CAST(json_extract(credentials, '$.base_url') AS TEXT)), ''),
		NULLIF(TRIM(CAST(json_extract(credentials, '$.api_base_urls.chat_completions') AS TEXT)), ''),
		NULLIF(TRIM(CAST(json_extract(credentials, '$.api_base_urls.responses') AS TEXT)), ''),
		NULLIF(TRIM(CAST(json_extract(extra, '$.upstream_billing_site') AS TEXT)), '')
	)`
	if isPostgres {
		rawURLExpr = `COALESCE(
			NULLIF(BTRIM(credentials ->> 'base_url'), ''),
			NULLIF(BTRIM(credentials -> 'api_base_urls' ->> 'chat_completions'), ''),
			NULLIF(BTRIM(credentials -> 'api_base_urls' ->> 'responses'), ''),
			NULLIF(BTRIM(extra ->> 'upstream_billing_site'), '')
		)`
	}
	for start := 0; start < len(uniqueIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		wb := &sqlCondBuilder{}
		wb.inInt64("id", chunk)
		wb.add(sd)
		rows, qErr := q.QueryContext(ctx, `SELECT id, name, subsite_id, `+rawURLExpr+` FROM accounts`+wb.whereSQL(), wb.args...)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var (
				id        int64
				name      string
				subsiteID sql.NullInt64
				rawURL    sql.NullString
			)
			if scanErr := rows.Scan(&id, &name, &subsiteID, &rawURL); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			zero := 0.0
			acc := &service.Account{
				ID:             id,
				Name:           name,
				UpstreamHost:   service.NormalizeAccountUpstreamHostDisplay(rawURL.String),
				Credentials:    map[string]any{},
				RateMultiplier: &zero,
			}
			if subsiteID.Valid {
				sid := subsiteID.Int64
				acc.SubsiteID = &sid
			}
			out[id] = acc
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return nil, rowsErr
		}
		if closeErr := rows.Close(); closeErr != nil {
			return nil, closeErr
		}
	}
	return out, nil
}

func softDeleteAccounts(ctx context.Context, exec sqlExecutor, whereClause string, args ...any) (int64, error) {
	if mixins.IsSkipSoftDelete(ctx) {
		res, err := exec.ExecContext(ctx, `DELETE FROM accounts WHERE `+whereClause, args...)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	now := time.Now()
	nowPlaceholder := "$" + strconv.Itoa(len(args)+1)
	fullArgs := append(append([]any{}, args...), now)
	res, err := exec.ExecContext(
		ctx,
		`UPDATE accounts SET deleted_at = `+nowPlaceholder+`, updated_at = `+nowPlaceholder+` WHERE deleted_at IS NULL AND (`+whereClause+`)`,
		fullArgs...,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
