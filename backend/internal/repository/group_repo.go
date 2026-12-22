package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/sliceutil"
	"github.com/lib/pq"
)

type sqlExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type groupRepository struct {
	client *dbent.Client
	sql    sqlExecutor
}

// lockLiveGroups makes account-group inserts participate in the same row-lock
// protocol as guarded group deletion. FOR SHARE conflicts with the deleter's
// FOR UPDATE lock, and READ COMMITTED rechecks deleted_at after any wait.
func lockLiveGroups(ctx context.Context, exec sqlExecutor, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	unique := make(map[int64]struct{}, len(groupIDs))
	for _, id := range groupIDs {
		unique[id] = struct{}{}
	}
	rows, err := exec.QueryContext(ctx, `/* account_group_live_group_lock */
		SELECT id FROM groups
		WHERE id = ANY($1) AND deleted_at IS NULL
		ORDER BY id
		FOR SHARE`, pq.Array(groupIDs))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	locked := 0
	for rows.Next() {
		locked++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if locked != len(unique) {
		return service.ErrGroupNotFound
	}
	return nil
}

func NewGroupRepository(client *dbent.Client, sqlDB *sql.DB) service.GroupRepository {
	return newGroupRepositoryWithSQL(client, sqlDB)
}

// NewAdminGroupRepository exposes the atomic group-duplication capability as
// an explicit dependency of the admin service.
func NewAdminGroupRepository(client *dbent.Client, sqlDB *sql.DB) service.AdminGroupRepository {
	return newGroupRepositoryWithSQL(client, sqlDB)
}

func newGroupRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor) *groupRepository {
	return &groupRepository{client: client, sql: sqlq}
}

func (r *groupRepository) Create(ctx context.Context, groupIn *service.Group) error {
	if err := createGroupRecord(ctx, clientFromContext(ctx, r.client), groupIn); err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group create failed: group=%d err=%v", groupIn.ID, err)
	}
	return nil
}

func createGroupRecord(ctx context.Context, client sqlExecutor, groupIn *service.Group) error {
	if err := validateGroupInput(groupIn); err != nil {
		return err
	}
	var videoModelPricesArg any
	if normVideo := service.NormalizeVideoModelPrices(groupIn.VideoModelPrices); normVideo != nil {
		s, err := marshalJSONString(normVideo, "groups.video_model_prices")
		if err != nil {
			return err
		}
		videoModelPricesArg = s
	}
	var modelPricingArg any
	if groupIn.ModelPricing != nil {
		s, err := marshalJSONString(groupIn.ModelPricing, "group model pricing")
		if err != nil {
			return err
		}
		modelPricingArg = s
	}
	var modelRoutingArg any
	if groupIn.ModelRouting != nil {
		s, err := marshalJSONString(groupIn.ModelRouting, "groups.model_routing")
		if err != nil {
			return err
		}
		modelRoutingArg = s
	}
	supportedModelScopesJSON, err := marshalJSONString(groupIn.SupportedModelScopes, "groups.supported_model_scopes")
	if err != nil {
		return err
	}
	messagesDispatchJSON, err := marshalJSONString(groupIn.MessagesDispatchModelConfig, "groups.messages_dispatch_model_config")
	if err != nil {
		return err
	}
	modelAllowlistJSON, err := marshalJSONString(service.DomainGroupModelAllowlist(groupIn.ModelAllowlist), "groups.model_allowlist")
	if err != nil {
		return err
	}
	codexManifestJSON, err := marshalJSONString(groupIn.CodexModelsManifestConfig, "groups.codex_models_manifest_config")
	if err != nil {
		return err
	}
	reasoningMappingsJSON, err := marshalJSONString(groupIn.ReasoningEffortMappings, "groups.reasoning_effort_mappings")
	if err != nil {
		return err
	}

	now := time.Now()
	pairs := []sqlColVal{
		{"created_at", now},
		{"updated_at", now},
		{"name", groupIn.Name},
		{"description", groupIn.Description},
		{"platform", groupIn.Platform},
		{"rate_multiplier", groupIn.RateMultiplier},
		{"sort_order", groupIn.SortOrder},
		{"is_exclusive", groupIn.IsExclusive},
		{"status", groupIn.Status},
		{"subscription_type", groupIn.SubscriptionType},
		{"daily_reset_mode", service.NormalizeDailyResetMode(groupIn.DailyResetMode)},
		{"daily_limit_usd", sqlNullFloat64Arg(groupIn.DailyLimitUSD)},
		{"weekly_limit_usd", sqlNullFloat64Arg(groupIn.WeeklyLimitUSD)},
		{"monthly_limit_usd", sqlNullFloat64Arg(groupIn.MonthlyLimitUSD)},
		{"allow_image_generation", groupIn.AllowImageGeneration},
		{"allow_batch_image_generation", groupIn.AllowBatchImageGeneration},
		{"image_rate_independent", groupIn.ImageRateIndependent},
		{"image_rate_multiplier", groupIn.ImageRateMultiplier},
		{"image_price_1k", sqlNullFloat64Arg(groupIn.ImagePrice1K)},
		{"image_price_2k", sqlNullFloat64Arg(groupIn.ImagePrice2K)},
		{"image_price_4k", sqlNullFloat64Arg(groupIn.ImagePrice4K)},
		{"batch_image_discount_multiplier", groupIn.BatchImageDiscountMultiplier},
		{"batch_image_hold_multiplier", groupIn.BatchImageHoldMultiplier},
		{"video_rate_independent", groupIn.VideoRateIndependent},
		{"video_rate_multiplier", groupIn.VideoRateMultiplier},
		{"video_price_480p", sqlNullFloat64Arg(groupIn.VideoPrice480P)},
		{"video_price_720p", sqlNullFloat64Arg(groupIn.VideoPrice720P)},
		{"video_price_1080p", sqlNullFloat64Arg(groupIn.VideoPrice1080P)},
		{"video_model_prices", videoModelPricesArg},
		{"web_search_price_per_call", sqlNullFloat64Arg(groupIn.WebSearchPricePerCall)},
		{"tool_rate_independent", groupIn.ToolRateIndependent},
		{"tool_rate_multiplier", groupIn.ToolRateMultiplier},
		{"search_price_per_1k", sqlNullFloat64Arg(groupIn.SearchPricePer1k)},
		{"fetch_price_per_1k", sqlNullFloat64Arg(groupIn.FetchPricePer1k)},
		{"ocr_price_per_1k_pages", sqlNullFloat64Arg(groupIn.OCRPricePer1kPages)},
		{"search_provider_base_url", sqlNullStringArg(groupIn.SearchProviderBaseURL)},
		{"search_provider_api_key", sqlNullStringArg(groupIn.SearchProviderAPIKey)},
		{"grok_moderation_refusal_price", sqlNullFloat64Arg(groupIn.GrokModerationRefusalPrice)},
		{"audio_realtime_price_per_min", sqlNullFloat64Arg(groupIn.AudioRealtimePricePerMin)},
		{"audio_tts_price_per_million_chars", sqlNullFloat64Arg(groupIn.AudioTTSPricePerMillionChars)},
		{"audio_stt_price_per_hour", sqlNullFloat64Arg(groupIn.AudioSTTPricePerHour)},
		{"long_context_pricing_enabled", groupIn.LongContextPricingEnabled},
		{"model_pricing", modelPricingArg},
		{"default_validity_days", groupIn.DefaultValidityDays},
		{"claude_code_only", groupIn.ClaudeCodeOnly},
		{"fallback_group_id", sqlNullInt64Arg(groupIn.FallbackGroupID)},
		{"fallback_group_id_on_invalid_request", sqlNullInt64Arg(groupIn.FallbackGroupIDOnInvalidRequest)},
		{"model_routing", modelRoutingArg},
		{"model_routing_enabled", groupIn.ModelRoutingEnabled},
		{"mcp_xml_inject", groupIn.MCPXMLInject},
		{"supported_model_scopes", supportedModelScopesJSON},
		{"allow_messages_dispatch", groupIn.AllowMessagesDispatch},
		{"cross_protocol_conversion_enabled", groupIn.CrossProtocolConversionEnabled},
		{"return_requested_model", groupIn.ReturnRequestedModel},
		{"save_response_msg_id", groupIn.SaveResponseMsgID},
		{"redact_upstream_errors", groupIn.RedactUpstreamErrors},
		{"auto_priority_by_rate_enabled", groupIn.AutoPriorityByRateEnabled},
		{"strict_messages_validation", groupIn.StrictMessagesValidation},
		{"ccs_preferred_model", groupIn.CCSPreferredModel},
		{"allow_live", groupIn.AllowLive},
		{"force_openai_fast", groupIn.ForceOpenAIFast},
		{"free_openai_fast", groupIn.FreeOpenAIFast},
		{"openai_fast_multiplier", sqlNullFloat64Arg(groupIn.OpenAIFastMultiplier)},
		{"openai_ultrafast_multiplier", sqlNullFloat64Arg(groupIn.OpenAIUltrafastMultiplier)},
		{"require_oauth_only", groupIn.RequireOAuthOnly},
		{"require_privacy_set", groupIn.RequirePrivacySet},
		{"default_mapped_model", groupIn.DefaultMappedModel},
		{"messages_dispatch_model_config", messagesDispatchJSON},
		{"model_allowlist", modelAllowlistJSON},
		{"codex_models_manifest_config", codexManifestJSON},
		{"rpm_limit", groupIn.RPMLimit},
		{"max_reasoning_effort", groupIn.MaxReasoningEffort},
		{"max_reasoning_effort_over_limit", groupIn.MaxReasoningEffortOverLimit},
		{"reasoning_effort_mappings", reasoningMappingsJSON},
		{"peak_rate_enabled", groupIn.PeakRateEnabled},
		{"peak_start", groupIn.PeakStart},
		{"peak_end", groupIn.PeakEnd},
		{"peak_rate_multiplier", groupIn.PeakRateMultiplier},
		{"profit_control_enabled", groupIn.ProfitControlEnabled},
		{"profit_min_margin", groupIn.ProfitMinMargin},
		{"profit_safety_buffer", groupIn.ProfitSafetyBuffer},
		{"subsite_only", groupIn.SubsiteOnly},
		{"subsite_id", sqlNullInt64Arg(groupIn.SubsiteID)},
		{"self_operated_funding_mode", sqlNullStringArg(groupIn.SelfOperatedFundingMode)},
		{"duplicate_operation_id", sqlNullNonEmptyStringArg(groupIn.DuplicateOperationID)},
	}

	query, args := buildInsertSQL("groups", pairs, "id, created_at, updated_at")
	if err := scanSingleRow(ctx, client, query, args, &groupIn.ID, &groupIn.CreatedAt, &groupIn.UpdatedAt); err != nil {
		return translatePersistenceError(err, nil, service.ErrGroupExists)
	}
	return nil
}

func (r *groupRepository) FindByDuplicateOperationID(ctx context.Context, operationID string) (*service.Group, error) {
	operationID = strings.TrimSpace(operationID)
	if operationID == "" {
		return nil, nil
	}
	wb := &sqlCondBuilder{}
	wb.eq("duplicate_operation_id", operationID)
	wb.add(softDeleteClause(ctx, ""))
	row, err := queryGroupFirst(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+groupSQLColumns+` FROM groups`+wb.whereSQL()+` ORDER BY id ASC LIMIT 1`,
		wb.args...,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find group duplicate operation: %w", err)
	}
	return row, nil
}

// beginTxScope reuses an active transaction from ctx (TxFromContext) or a
// tx-bound r.client (ErrTxStarted); otherwise it opens a new transaction owned
// by the caller. When ownedTx != nil, the caller must defer ownedTx.Rollback()
// and commit ownedTx on success.
func (r *groupRepository) beginTxScope(ctx context.Context) (context.Context, *dbent.Client, *dbent.Tx, error) {
	if existingTx := dbent.TxFromContext(ctx); existingTx != nil {
		return ctx, existingTx.Client(), nil, nil
	}
	tx, err := r.client.Tx(ctx)
	switch {
	case errors.Is(err, dbent.ErrTxStarted):
		return ctx, r.client, nil, nil
	case err != nil:
		return ctx, nil, nil, err
	default:
		return dbent.NewTxContext(ctx, tx), tx.Client(), tx, nil
	}
}

// CreateFromSource atomically persists a copied group, clones the source
// account bindings with their exact priorities, and writes its scheduler event.
func (r *groupRepository) CreateFromSource(ctx context.Context, groupIn *service.Group, sourceGroupID int64) error {
	if groupIn == nil {
		return errors.New("group is nil")
	}
	txCtx, txClient, ownedTx, err := r.beginTxScope(ctx)
	if err != nil {
		return err
	}
	if ownedTx != nil {
		defer func() { _ = ownedTx.Rollback() }()
	}

	if err := createGroupRecord(txCtx, txClient, groupIn); err != nil {
		return err
	}
	result, err := txClient.ExecContext(
		txCtx,
		`INSERT INTO account_groups (account_id, group_id, priority, created_at)
		 SELECT ag.account_id, $2, ag.priority, NOW()
		 FROM account_groups ag
		 JOIN accounts a ON a.id = ag.account_id
		 WHERE ag.group_id = $1
		   AND a.deleted_at IS NULL
		   AND (NOT $3 OR a.type <> $4)
		 ON CONFLICT (account_id, group_id) DO NOTHING`,
		sourceGroupID,
		groupIn.ID,
		groupIn.RequireOAuthOnly,
		service.AccountTypeAPIKey,
	)
	if err != nil {
		return err
	}
	if count, countErr := result.RowsAffected(); countErr == nil {
		groupIn.AccountCount = count
	}
	if err := enqueueSchedulerOutbox(txCtx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
		return err
	}

	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return err
		}
	}
	invalidateModelAvailabilityCachesAfterCommit(ctx)
	return nil
}

func (r *groupRepository) GetByID(ctx context.Context, id int64) (*service.Group, error) {
	out, err := r.GetByIDLite(ctx, id)
	if err != nil {
		return nil, err
	}
	counts, err := r.loadAccountCounts(ctx, []int64{out.ID})
	if err == nil {
		c := counts[out.ID]
		out.AccountCount = c.Total
		out.ActiveAccountCount = c.Active
		out.RateLimitedAccountCount = c.RateLimited
	}
	return out, nil
}

func (r *groupRepository) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	// AccountCount is intentionally not loaded here; use GetByID when needed.
	wb := &sqlCondBuilder{}
	wb.eq("id", id)
	wb.add(softDeleteClause(ctx, ""))
	out, err := queryGroupOnly(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+groupSQLColumns+` FROM groups`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	return out, nil
}

func (r *groupRepository) Update(ctx context.Context, groupIn *service.Group) error {
	if err := validateGroupInput(groupIn); err != nil {
		return err
	}
	var videoModelPricesArg any
	if normVideo := service.NormalizeVideoModelPrices(groupIn.VideoModelPrices); normVideo != nil {
		s, err := marshalJSONString(normVideo, "groups.video_model_prices")
		if err != nil {
			return err
		}
		videoModelPricesArg = s
	}
	var modelPricingArg any
	if groupIn.ModelPricing != nil {
		s, err := marshalJSONString(groupIn.ModelPricing, "group model pricing")
		if err != nil {
			return err
		}
		modelPricingArg = s
	}
	var modelRoutingArg any
	if groupIn.ModelRouting != nil {
		s, err := marshalJSONString(groupIn.ModelRouting, "groups.model_routing")
		if err != nil {
			return err
		}
		modelRoutingArg = s
	}
	supportedModelScopesJSON, err := marshalJSONString(groupIn.SupportedModelScopes, "groups.supported_model_scopes")
	if err != nil {
		return err
	}
	messagesDispatchJSON, err := marshalJSONString(groupIn.MessagesDispatchModelConfig, "groups.messages_dispatch_model_config")
	if err != nil {
		return err
	}
	modelAllowlistJSON, err := marshalJSONString(service.DomainGroupModelAllowlist(groupIn.ModelAllowlist), "groups.model_allowlist")
	if err != nil {
		return err
	}
	codexManifestJSON, err := marshalJSONString(groupIn.CodexModelsManifestConfig, "groups.codex_models_manifest_config")
	if err != nil {
		return err
	}
	reasoningMappingsJSON, err := marshalJSONString(groupIn.ReasoningEffortMappings, "groups.reasoning_effort_mappings")
	if err != nil {
		return err
	}

	now := time.Now()
	pairs := []sqlColVal{
		{"updated_at", now},
		{"name", groupIn.Name},
		{"description", groupIn.Description},
		{"platform", groupIn.Platform},
		{"rate_multiplier", groupIn.RateMultiplier},
		{"sort_order", groupIn.SortOrder},
		{"is_exclusive", groupIn.IsExclusive},
		{"status", groupIn.Status},
		{"subscription_type", groupIn.SubscriptionType},
		{"daily_reset_mode", service.NormalizeDailyResetMode(groupIn.DailyResetMode)},
		{"daily_limit_usd", sqlNullFloat64Arg(groupIn.DailyLimitUSD)},
		{"weekly_limit_usd", sqlNullFloat64Arg(groupIn.WeeklyLimitUSD)},
		{"monthly_limit_usd", sqlNullFloat64Arg(groupIn.MonthlyLimitUSD)},
		{"allow_image_generation", groupIn.AllowImageGeneration},
		{"allow_batch_image_generation", groupIn.AllowBatchImageGeneration},
		{"image_rate_independent", groupIn.ImageRateIndependent},
		{"image_rate_multiplier", groupIn.ImageRateMultiplier},
		{"image_price_1k", sqlNullFloat64Arg(groupIn.ImagePrice1K)},
		{"image_price_2k", sqlNullFloat64Arg(groupIn.ImagePrice2K)},
		{"image_price_4k", sqlNullFloat64Arg(groupIn.ImagePrice4K)},
		{"batch_image_discount_multiplier", groupIn.BatchImageDiscountMultiplier},
		{"batch_image_hold_multiplier", groupIn.BatchImageHoldMultiplier},
		{"video_rate_independent", groupIn.VideoRateIndependent},
		{"video_rate_multiplier", groupIn.VideoRateMultiplier},
		{"video_price_480p", sqlNullFloat64Arg(groupIn.VideoPrice480P)},
		{"video_price_720p", sqlNullFloat64Arg(groupIn.VideoPrice720P)},
		{"video_price_1080p", sqlNullFloat64Arg(groupIn.VideoPrice1080P)},
		{"video_model_prices", videoModelPricesArg},
		{"web_search_price_per_call", sqlNullFloat64Arg(groupIn.WebSearchPricePerCall)},
		{"tool_rate_independent", groupIn.ToolRateIndependent},
		{"tool_rate_multiplier", groupIn.ToolRateMultiplier},
		{"search_price_per_1k", sqlNullFloat64Arg(groupIn.SearchPricePer1k)},
		{"fetch_price_per_1k", sqlNullFloat64Arg(groupIn.FetchPricePer1k)},
		{"ocr_price_per_1k_pages", sqlNullFloat64Arg(groupIn.OCRPricePer1kPages)},
		{"grok_moderation_refusal_price", sqlNullFloat64Arg(groupIn.GrokModerationRefusalPrice)},
		{"audio_realtime_price_per_min", sqlNullFloat64Arg(groupIn.AudioRealtimePricePerMin)},
		{"audio_tts_price_per_million_chars", sqlNullFloat64Arg(groupIn.AudioTTSPricePerMillionChars)},
		{"audio_stt_price_per_hour", sqlNullFloat64Arg(groupIn.AudioSTTPricePerHour)},
		{"long_context_pricing_enabled", groupIn.LongContextPricingEnabled},
		{"model_pricing", modelPricingArg},
		{"default_validity_days", groupIn.DefaultValidityDays},
		{"claude_code_only", groupIn.ClaudeCodeOnly},
		{"fallback_group_id", sqlNullInt64Arg(groupIn.FallbackGroupID)},
		{"fallback_group_id_on_invalid_request", sqlNullInt64Arg(groupIn.FallbackGroupIDOnInvalidRequest)},
		{"model_routing", modelRoutingArg},
		{"model_routing_enabled", groupIn.ModelRoutingEnabled},
		{"mcp_xml_inject", groupIn.MCPXMLInject},
		{"supported_model_scopes", supportedModelScopesJSON},
		{"allow_messages_dispatch", groupIn.AllowMessagesDispatch},
		{"cross_protocol_conversion_enabled", groupIn.CrossProtocolConversionEnabled},
		{"return_requested_model", groupIn.ReturnRequestedModel},
		{"save_response_msg_id", groupIn.SaveResponseMsgID},
		{"redact_upstream_errors", groupIn.RedactUpstreamErrors},
		{"auto_priority_by_rate_enabled", groupIn.AutoPriorityByRateEnabled},
		{"strict_messages_validation", groupIn.StrictMessagesValidation},
		{"ccs_preferred_model", groupIn.CCSPreferredModel},
		{"allow_live", groupIn.AllowLive},
		{"force_openai_fast", groupIn.ForceOpenAIFast},
		{"free_openai_fast", groupIn.FreeOpenAIFast},
		{"openai_fast_multiplier", sqlNullFloat64Arg(groupIn.OpenAIFastMultiplier)},
		{"openai_ultrafast_multiplier", sqlNullFloat64Arg(groupIn.OpenAIUltrafastMultiplier)},
		{"require_oauth_only", groupIn.RequireOAuthOnly},
		{"require_privacy_set", groupIn.RequirePrivacySet},
		{"default_mapped_model", groupIn.DefaultMappedModel},
		{"messages_dispatch_model_config", messagesDispatchJSON},
		{"model_allowlist", modelAllowlistJSON},
		{"codex_models_manifest_config", codexManifestJSON},
		{"rpm_limit", groupIn.RPMLimit},
		{"max_reasoning_effort", groupIn.MaxReasoningEffort},
		{"max_reasoning_effort_over_limit", groupIn.MaxReasoningEffortOverLimit},
		{"reasoning_effort_mappings", reasoningMappingsJSON},
		{"peak_rate_enabled", groupIn.PeakRateEnabled},
		{"peak_start", groupIn.PeakStart},
		{"peak_end", groupIn.PeakEnd},
		{"peak_rate_multiplier", groupIn.PeakRateMultiplier},
		{"profit_control_enabled", groupIn.ProfitControlEnabled},
		{"profit_min_margin", groupIn.ProfitMinMargin},
		{"profit_safety_buffer", groupIn.ProfitSafetyBuffer},
		{"subsite_only", groupIn.SubsiteOnly},
		{"subsite_id", sqlNullInt64Arg(groupIn.SubsiteID)},
		{"self_operated_funding_mode", sqlNullStringArg(groupIn.SelfOperatedFundingMode)},
	}
	// nil 表示「本次不修改」（与其它字段的 nil 语义一致）；只有传了空字符串
	// 才是显式清除。若把 nil 当成清除，编辑分组的其它字段会顺手把搜索 key 抹掉。
	if groupIn.SearchProviderBaseURL != nil {
		if *groupIn.SearchProviderBaseURL == "" {
			pairs = append(pairs, sqlColVal{"search_provider_base_url", nil})
		} else {
			pairs = append(pairs, sqlColVal{"search_provider_base_url", *groupIn.SearchProviderBaseURL})
		}
	}
	if groupIn.SearchProviderAPIKey != nil {
		if *groupIn.SearchProviderAPIKey == "" {
			pairs = append(pairs, sqlColVal{"search_provider_api_key", nil})
		} else {
			pairs = append(pairs, sqlColVal{"search_provider_api_key", *groupIn.SearchProviderAPIKey})
		}
	}

	setSQL, args := buildUpdateSetSQL(pairs)
	args = append(args, groupIn.ID)
	whereSQL := "id = $" + strconv.Itoa(len(args))
	if sd := softDeleteClause(ctx, ""); sd != "" {
		whereSQL += " AND " + sd
	}
	query := `UPDATE groups SET ` + setSQL + ` WHERE ` + whereSQL + ` RETURNING updated_at`
	if err := scanSingleRow(ctx, clientFromContext(ctx, r.client), query, args, &groupIn.UpdatedAt); err != nil {
		return translatePersistenceError(err, service.ErrGroupNotFound, service.ErrGroupExists)
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group update failed: group=%d err=%v", groupIn.ID, err)
	}
	return nil
}

func isEntPostgresClient(client *dbent.Client) bool {
	return client != nil && client.Dialect() == dbent.DialectPostgres
}

func postgresTableExists(ctx context.Context, exec sqlExecutor, tableName string) (bool, error) {
	if exec == nil || tableName == "" {
		return false, nil
	}
	var exists bool
	if err := scanSingleRow(ctx, exec, "SELECT to_regclass($1::text) IS NOT NULL", []any{tableName}, &exists); err != nil {
		return false, err
	}
	return exists, nil
}

func cleanupChannelBindingsForDeletedGroup(ctx context.Context, exec sqlExecutor, isPostgres bool, groupID int64, ownerSubsiteID *int64) error {
	if exec == nil || groupID <= 0 {
		return nil
	}
	if isPostgres {
		hasChannels, err := postgresTableExists(ctx, exec, "channels")
		if err != nil {
			return err
		}
		if !hasChannels {
			return nil
		}
		hasChannelGroups, err := postgresTableExists(ctx, exec, "channel_groups")
		if err != nil {
			return err
		}
		if hasChannelGroups {
			if ownerSubsiteID != nil {
				if _, err := exec.ExecContext(
					ctx,
					`DELETE FROM channel_groups cg
					 USING channels c
					 WHERE cg.channel_id = c.id
					   AND cg.group_id = $1
					   AND c.subsite_id = $2`,
					groupID, *ownerSubsiteID,
				); err != nil {
					return err
				}
			} else {
				if _, err := exec.ExecContext(
					ctx,
					`DELETE FROM channel_groups cg
					 USING channels c
					 WHERE cg.channel_id = c.id
					   AND cg.group_id = $1
					   AND c.subsite_id IS NULL`,
					groupID,
				); err != nil {
					return err
				}
			}
		}
		hasStatsRules, err := postgresTableExists(ctx, exec, "channel_account_stats_pricing_rules")
		if err != nil {
			return err
		}
		if hasStatsRules {
			if ownerSubsiteID != nil {
				if _, err := exec.ExecContext(
					ctx,
					`UPDATE channel_account_stats_pricing_rules r
					 SET group_ids = array_remove(r.group_ids, $1), updated_at = NOW()
					 FROM channels c
					 WHERE r.channel_id = c.id
					   AND c.subsite_id = $2
					   AND $1 = ANY(r.group_ids)`,
					groupID, *ownerSubsiteID,
				); err != nil {
					return err
				}
			} else {
				if _, err := exec.ExecContext(
					ctx,
					`UPDATE channel_account_stats_pricing_rules r
					 SET group_ids = array_remove(r.group_ids, $1), updated_at = NOW()
					 FROM channels c
					 WHERE r.channel_id = c.id
					   AND c.subsite_id IS NULL
					   AND $1 = ANY(r.group_ids)`,
					groupID,
				); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if ownerSubsiteID != nil {
		if _, err := exec.ExecContext(
			ctx,
			`DELETE FROM channel_groups
			 WHERE group_id = $1
			   AND channel_id IN (SELECT id FROM channels WHERE subsite_id = $2)`,
			groupID, *ownerSubsiteID,
		); err != nil && !isMissingRelationError(err) {
			return err
		}
	} else {
		if _, err := exec.ExecContext(
			ctx,
			`DELETE FROM channel_groups
			 WHERE group_id = $1
			   AND channel_id IN (SELECT id FROM channels WHERE subsite_id IS NULL)`,
			groupID,
		); err != nil && !isMissingRelationError(err) {
			return err
		}
	}
	return nil
}

func cleanupBindingsForDeletedGroup(ctx context.Context, txClient *dbent.Client, isPostgres bool, groupID int64, ownerSubsiteID *int64) error {
	if txClient == nil || groupID <= 0 {
		return nil
	}
	for _, table := range []string{"api_key_group_routes", "user_allowed_groups"} {
		if isPostgres {
			exists, err := postgresTableExists(ctx, txClient, table)
			if err != nil {
				return err
			}
			if !exists {
				continue
			}
			if _, err := txClient.ExecContext(ctx, "DELETE FROM "+table+" WHERE group_id = $1", groupID); err != nil {
				return err
			}
		} else {
			if _, err := txClient.ExecContext(ctx, "DELETE FROM "+table+" WHERE group_id = $1", groupID); err != nil && !isMissingRelationError(err) {
				return err
			}
		}
	}
	if err := deleteAccountGroupsByGroupID(ctx, txClient, groupID); err != nil {
		return err
	}
	return cleanupChannelBindingsForDeletedGroup(ctx, txClient, isPostgres, groupID, ownerSubsiteID)
}

func lockLiveGroupForUpdate(ctx context.Context, exec sqlExecutor, isPostgres bool, groupID int64, subsiteID *int64) (bool, *int64, error) {
	if !isPostgres || exec == nil {
		return true, subsiteID, nil
	}
	var (
		rows *sql.Rows
		err  error
	)
	if subsiteID != nil {
		rows, err = exec.QueryContext(ctx, "SELECT id, subsite_id FROM groups WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL FOR UPDATE", groupID, *subsiteID)
	} else {
		rows, err = exec.QueryContext(ctx, "SELECT id, subsite_id FROM groups WHERE id = $1 AND deleted_at IS NULL FOR UPDATE", groupID)
	}
	if err != nil {
		return false, nil, err
	}
	var (
		lockedID    int64
		lockedSubID sql.NullInt64
		found       bool
	)
	if rows.Next() {
		found = true
		if scanErr := rows.Scan(&lockedID, &lockedSubID); scanErr != nil {
			_ = rows.Close()
			return false, nil, scanErr
		}
	}
	if closeErr := rows.Close(); closeErr != nil {
		return false, nil, closeErr
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return false, nil, rowsErr
	}
	if !found {
		return false, nil, nil
	}
	var ownerSubsiteID *int64
	if lockedSubID.Valid {
		v := lockedSubID.Int64
		ownerSubsiteID = &v
	}
	return true, ownerSubsiteID, nil
}

func sortedUniquePositiveIDs(ids []int64) []int64 {
	return sliceutil.SortedUniquePositiveInt64s(ids)
}

func lockLiveOwnedGroupsBatchForUpdate(ctx context.Context, exec sqlExecutor, subsiteID int64, ids []int64) (map[int64]bool, error) {
	sortedIDs := sortedUniquePositiveIDs(ids)
	locked := make(map[int64]bool, len(sortedIDs))
	if len(sortedIDs) == 0 || exec == nil || subsiteID <= 0 {
		return locked, nil
	}
	rows, err := exec.QueryContext(
		ctx,
		`SELECT id
		 FROM groups
		 WHERE id = ANY($1) AND subsite_id = $2 AND deleted_at IS NULL
		 ORDER BY id
		 FOR UPDATE`,
		pq.Array(sortedIDs), subsiteID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		locked[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return locked, nil
}

func (r *groupRepository) GetOwnershipIncludingDeleted(ctx context.Context, id int64) (*int64, bool, bool, error) {
	if id <= 0 || r.client == nil {
		return nil, false, false, nil
	}
	rows, err := r.client.QueryContext(ctx, "SELECT subsite_id, deleted_at IS NOT NULL FROM groups WHERE id = $1", id)
	if err != nil {
		return nil, false, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, false, false, err
		}
		return nil, false, false, nil
	}
	var (
		subsiteID sql.NullInt64
		deleted   bool
	)
	if err := rows.Scan(&subsiteID, &deleted); err != nil {
		return nil, false, false, err
	}
	if err := rows.Err(); err != nil {
		return nil, false, false, err
	}
	var ownerSubsiteID *int64
	if subsiteID.Valid {
		v := subsiteID.Int64
		ownerSubsiteID = &v
	}
	return ownerSubsiteID, deleted, true, nil
}

func (r *groupRepository) Delete(ctx context.Context, id int64) error {
	txCtx, txClient, ownedTx, err := r.beginTxScope(ctx)
	if err != nil {
		return err
	}
	if ownedTx != nil {
		defer func() { _ = ownedTx.Rollback() }()
	}
	isPostgres := isEntPostgresClient(r.client)
	var ownerSubsiteID *int64
	if isPostgres {
		locked, lockedSubID, lockErr := lockLiveGroupForUpdate(txCtx, txClient, true, id, nil)
		if lockErr != nil {
			return lockErr
		}
		if !locked {
			return nil
		}
		ownerSubsiteID = lockedSubID
	} else {
		var (
			rowID      int64
			rowSubsite sql.NullInt64
		)
		wb := &sqlCondBuilder{}
		wb.eq("id", id)
		wb.add(softDeleteClause(txCtx, ""))
		qErr := scanSingleRow(txCtx, txClient, `SELECT id, subsite_id FROM groups`+wb.whereSQL(), wb.args, &rowID, &rowSubsite)
		if qErr != nil {
			if errors.Is(qErr, sql.ErrNoRows) {
				return nil
			}
			return qErr
		}
		ownerSubsiteID = sqlNullInt64Ptr(rowSubsite)
	}
	if err := cleanupBindingsForDeletedGroup(txCtx, txClient, isPostgres, id, ownerSubsiteID); err != nil {
		return err
	}
	if _, err := softDeleteGroups(txCtx, txClient, "id = $1", id); err != nil {
		return translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return err
		}
	}
	invalidateModelAvailabilityCachesAfterCommit(ctx)
	inCallerTx := ownedTx == nil && dbent.TxFromContext(ctx) != nil
	outboxExec := r.sql
	if inCallerTx && r.sql != nil {
		outboxExec = txClient
	}
	if err := enqueueSchedulerOutbox(ctx, outboxExec, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
		if inCallerTx {
			return err
		}
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group delete failed: group=%d err=%v", id, err)
	}
	return nil
}

func (r *groupRepository) DeleteForSubsite(ctx context.Context, id, subsiteID int64) error {
	if id <= 0 || subsiteID <= 0 {
		return service.ErrGroupNotFound
	}
	txCtx, txClient, ownedTx, err := r.beginTxScope(ctx)
	if err != nil {
		return err
	}
	if ownedTx != nil {
		defer func() { _ = ownedTx.Rollback() }()
	}
	isPostgres := isEntPostgresClient(r.client)
	if isPostgres {
		locked, _, lockErr := lockLiveGroupForUpdate(txCtx, txClient, true, id, &subsiteID)
		if lockErr != nil {
			return lockErr
		}
		if !locked {
			return service.ErrGroupNotFound
		}
	} else {
		wb := &sqlCondBuilder{}
		wb.eq("id", id)
		wb.eq("subsite_id", subsiteID)
		wb.add(softDeleteClause(txCtx, ""))
		owned, qErr := sqlQueryExists(txCtx, txClient, `SELECT 1 FROM groups`+wb.whereSQL()+` LIMIT 1`, wb.args...)
		if qErr != nil {
			return qErr
		}
		if !owned {
			return service.ErrGroupNotFound
		}
	}
	if err := cleanupBindingsForDeletedGroup(txCtx, txClient, isPostgres, id, &subsiteID); err != nil {
		return err
	}
	if _, err := softDeleteGroups(txCtx, txClient, "id = $1 AND subsite_id = $2", id, subsiteID); err != nil {
		return translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	if r.sql != nil {
		if err := enqueueSchedulerOutbox(txCtx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
			return err
		}
	}
	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return err
		}
	}
	invalidateModelAvailabilityCachesAfterCommit(ctx)
	return nil
}

func (r *groupRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.Group, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, "", "", "", nil)
}

func (r *groupRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, platform, status, search string, isExclusive *bool) ([]service.Group, *pagination.PaginationResult, error) {
	return r.ListWithGroupFilters(ctx, params, service.GroupListFilters{
		Platform:    platform,
		Status:      status,
		Search:      search,
		IsExclusive: isExclusive,
	})
}

func (r *groupRepository) ListBindableWithFilters(ctx context.Context, params pagination.PaginationParams, platform, status, search string, isExclusive *bool) ([]service.Group, *pagination.PaginationResult, error) {
	return r.ListWithGroupFilters(ctx, params, service.GroupListFilters{
		Platform:     platform,
		Status:       status,
		Search:       search,
		IsExclusive:  isExclusive,
		BindableOnly: true,
	})
}

func (r *groupRepository) ListWithGroupFilters(ctx context.Context, params pagination.PaginationParams, filters service.GroupListFilters) ([]service.Group, *pagination.PaginationResult, error) {
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	if filters.BindableOnly {
		wb.neq("platform", service.PlatformComposite)
	}
	return r.listWithFiltersQuery(ctx, wb, params, filters)
}

func (r *groupRepository) listWithFiltersQuery(ctx context.Context, wb *sqlCondBuilder, params pagination.PaginationParams, filters service.GroupListFilters) ([]service.Group, *pagination.PaginationResult, error) {
	if filters.Platform != "" {
		wb.eq("platform", filters.Platform)
	}
	if filters.Status != "" {
		wb.eq("status", filters.Status)
	}
	if filters.Search != "" {
		pat := sqlLikeContainsPattern(filters.Search)
		pName := wb.arg(pat)
		pDesc := wb.arg(pat)
		wb.add("(" + sqlContainsFoldExpr("name", pName) + " OR " + sqlContainsFoldExpr("COALESCE(description, '')", pDesc) + ")")
	}
	if filters.IsExclusive != nil {
		wb.eq("is_exclusive", *filters.IsExclusive)
	}
	if filters.RedactUpstreamErrors != nil {
		wb.eq("redact_upstream_errors", *filters.RedactUpstreamErrors)
	}
	if filters.SubsiteID != nil {
		wb.eq("subsite_id", *filters.SubsiteID)
	} else if filters.MainSiteOnly {
		wb.add("subsite_id IS NULL")
	} else if filters.SelfOperatedOnly {
		wb.add("subsite_id IS NOT NULL")
	}

	client := clientFromContext(ctx, r.client)
	total, err := sqlQueryCount(ctx, client, `SELECT COUNT(*) FROM groups`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, nil, err
	}

	if strings.EqualFold(strings.TrimSpace(params.SortBy), "account_count") {
		return r.listWithAccountCountSort(ctx, wb, params, total)
	}

	listArgs := append([]any{}, wb.args...)
	listArgs = append(listArgs, params.Limit(), params.Offset())
	query := `SELECT ` + groupSQLColumns + ` FROM groups` + wb.whereSQL() +
		` ORDER BY ` + groupListOrderSQL(params) +
		` LIMIT $` + strconv.Itoa(len(listArgs)-1) + ` OFFSET $` + strconv.Itoa(len(listArgs))
	groups, err := queryGroupsList(ctx, client, query, listArgs...)
	if err != nil {
		return nil, nil, err
	}

	groupIDs := make([]int64, 0, len(groups))
	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		outGroups = append(outGroups, *groups[i])
		groupIDs = append(groupIDs, groups[i].ID)
	}

	counts, err := r.loadAccountCounts(ctx, groupIDs)
	if err == nil {
		for i := range outGroups {
			c := counts[outGroups[i].ID]
			outGroups[i].AccountCount = c.Total
			outGroups[i].ActiveAccountCount = c.Active
			outGroups[i].RateLimitedAccountCount = c.RateLimited
		}
	}

	return outGroups, paginationResultFromTotal(total, params), nil
}

func (r *groupRepository) listWithAccountCountSort(ctx context.Context, wb *sqlCondBuilder, params pagination.PaginationParams, total int64) ([]service.Group, *pagination.PaginationResult, error) {
	client := clientFromContext(ctx, r.client)
	// 第一步：只查 ID + sort_order（轻量，不做分页 — 需要全量排序 account_count）。
	rows, err := client.QueryContext(ctx, `SELECT id, sort_order FROM groups`+wb.whereSQL()+` ORDER BY sort_order ASC, id ASC`, wb.args...)
	if err != nil {
		return nil, nil, err
	}

	type sortEntry struct {
		id           int64
		sortOrder    int
		accountCount int64
	}
	entries := make([]sortEntry, 0)
	groupIDs := make([]int64, 0)
	for rows.Next() {
		var entry sortEntry
		if scanErr := rows.Scan(&entry.id, &entry.sortOrder); scanErr != nil {
			_ = rows.Close()
			return nil, nil, scanErr
		}
		groupIDs = append(groupIDs, entry.id)
		entries = append(entries, entry)
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, nil, err
	}

	// 第二步：批量加载 account counts（一次 SQL）。
	counts, err := r.loadAccountCounts(ctx, groupIDs)
	if err != nil {
		return nil, nil, err
	}
	for i := range entries {
		c := counts[entries[i].id]
		if c.Total > 0 {
			entries[i].accountCount = c.Total
		}
	}

	// 第三步：Go 侧排序（数据量 = Group 总数，通常 < 200，安全）。
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)
	tieCmp := func(a, b sortEntry) bool {
		if a.sortOrder == b.sortOrder {
			return a.id < b.id
		}
		return a.sortOrder < b.sortOrder
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].accountCount == entries[j].accountCount {
			return tieCmp(entries[i], entries[j])
		}
		if sortOrder == pagination.SortOrderAsc {
			return entries[i].accountCount < entries[j].accountCount
		}
		return entries[i].accountCount > entries[j].accountCount
	})

	// 第四步：分页，只加载当前页需要的完整 Group。
	page := paginateSlice(entries, params)
	if len(page) == 0 {
		return nil, paginationResultFromTotal(total, params), nil
	}

	pageIDs := make([]int64, len(page))
	pageIdx := make(map[int64]int, len(page))
	for i, e := range page {
		pageIDs[i] = e.id
		pageIdx[e.id] = i
	}

	groupByID, err := queryGroupsByIDs(ctx, client, pageIDs)
	if err != nil {
		return nil, nil, err
	}

	outGroups := make([]service.Group, len(page))
	for id, g := range groupByID {
		c := counts[id]
		g.AccountCount = c.Total
		g.ActiveAccountCount = c.Active
		g.RateLimitedAccountCount = c.RateLimited
		if idx, ok := pageIdx[id]; ok {
			outGroups[idx] = *g
		}
	}

	return outGroups, paginationResultFromTotal(total, params), nil
}

func groupListOrderSQL(params pagination.PaginationParams) string {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderAsc)

	var col string
	tieCol := "id"
	defaultOrder := true
	switch sortBy {
	case "", "sort_order":
		col = "sort_order"
	case "name":
		col = "name"
		defaultOrder = false
	case "platform":
		col = "platform"
		defaultOrder = false
	case "billing_type", "subscription_type":
		col = "subscription_type"
		defaultOrder = false
	case "rate_multiplier":
		col = "rate_multiplier"
		defaultOrder = false
	case "is_exclusive":
		col = "is_exclusive"
		defaultOrder = false
	case "redact_upstream_errors":
		col = "redact_upstream_errors"
		defaultOrder = false
	case "status":
		col = "status"
		defaultOrder = false
	case "created_at":
		col = "created_at"
		defaultOrder = false
	case "id":
		col = "id"
		defaultOrder = false
		tieCol = ""
	default:
		col = "sort_order"
	}

	if sortOrder == pagination.SortOrderDesc && sortBy != "" {
		if tieCol == "" {
			return col + " DESC"
		}
		return col + " DESC, " + tieCol + " DESC"
	}
	if defaultOrder {
		return "sort_order ASC, id ASC"
	}
	if tieCol == "" {
		return col + " ASC"
	}
	return col + " ASC, " + tieCol + " ASC"
}

func (r *groupRepository) ListActive(ctx context.Context) ([]service.Group, error) {
	outGroups, err := r.ListActiveLite(ctx)
	if err != nil {
		return nil, err
	}

	groupIDs := make([]int64, len(outGroups))
	for i := range outGroups {
		groupIDs[i] = outGroups[i].ID
	}

	counts, err := r.loadAccountCounts(ctx, groupIDs)
	if err == nil {
		for i := range outGroups {
			c := counts[outGroups[i].ID]
			outGroups[i].AccountCount = c.Total
			outGroups[i].ActiveAccountCount = c.Active
			outGroups[i].RateLimitedAccountCount = c.RateLimited
		}
	}

	return outGroups, nil
}

// ListActiveLite returns active groups without running the account_groups JOIN
// aggregation. Callers that do not expose AccountCount / ActiveAccountCount
// avoid scanning account_groups and accounts on every request.
func (r *groupRepository) ListActiveLite(ctx context.Context) ([]service.Group, error) {
	wb := &sqlCondBuilder{}
	wb.eq("status", service.StatusActive)
	wb.add(softDeleteClause(ctx, ""))
	groups, err := queryGroupsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+groupSQLColumns+` FROM groups`+wb.whereSQL()+` ORDER BY sort_order ASC, id ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}

	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		outGroups = append(outGroups, *groups[i])
	}
	return outGroups, nil
}

func (r *groupRepository) ListActiveIDs(ctx context.Context) ([]int64, error) {
	q := sqlQueryer(r.sql)
	if q == nil {
		q = clientFromContext(ctx, r.client)
	}
	wb := &sqlCondBuilder{}
	wb.eq("status", service.StatusActive)
	wb.add(softDeleteClause(ctx, ""))
	return sqlQueryInt64s(
		ctx,
		q,
		`SELECT id FROM groups`+wb.whereSQL()+` ORDER BY sort_order ASC, id ASC`,
		wb.args...,
	)
}

func (r *groupRepository) ListActiveByPlatform(ctx context.Context, platform string) ([]service.Group, error) {
	wb := &sqlCondBuilder{}
	wb.eq("status", service.StatusActive)
	wb.eq("platform", platform)
	wb.add(softDeleteClause(ctx, ""))
	groups, err := queryGroupsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+groupSQLColumns+` FROM groups`+wb.whereSQL()+` ORDER BY sort_order ASC, id ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}

	groupIDs := make([]int64, 0, len(groups))
	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		outGroups = append(outGroups, *groups[i])
		groupIDs = append(groupIDs, groups[i].ID)
	}

	counts, err := r.loadAccountCounts(ctx, groupIDs)
	if err == nil {
		for i := range outGroups {
			c := counts[outGroups[i].ID]
			outGroups[i].AccountCount = c.Total
			outGroups[i].ActiveAccountCount = c.Active
			outGroups[i].RateLimitedAccountCount = c.RateLimited
		}
	}

	return outGroups, nil
}

func (r *groupRepository) ExistsByName(ctx context.Context, name string) (bool, error) {
	wb := &sqlCondBuilder{}
	wb.eq("name", name)
	wb.add(softDeleteClause(ctx, ""))
	return sqlQueryExists(ctx, clientFromContext(ctx, r.client), `SELECT 1 FROM groups`+wb.whereSQL()+` LIMIT 1`, wb.args...)
}

// ExistsByIDs 批量检查分组是否存在（仅检查未软删除记录）。
// 返回结构：map[groupID]exists。
func (r *groupRepository) ExistsByIDs(ctx context.Context, ids []int64) (map[int64]bool, error) {
	result := make(map[int64]bool, len(ids))
	if len(ids) == 0 {
		return result, nil
	}

	uniqueIDs := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
		result[id] = false
	}
	if len(uniqueIDs) == 0 {
		return result, nil
	}

	rows, err := r.sql.QueryContext(ctx, `
		SELECT id
		FROM groups
		WHERE id = ANY($1) AND deleted_at IS NULL
	`, pq.Array(uniqueIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *groupRepository) GetAccountCount(ctx context.Context, groupID int64) (total int64, active int64, err error) {
	var rateLimited int64
	err = scanSingleRow(ctx, r.sql,
		fmt.Sprintf(`SELECT
			COUNT(*) FILTER (WHERE a.deleted_at IS NULL),
			COUNT(*) FILTER (WHERE %s),
			COUNT(*) FILTER (WHERE %s)
		FROM account_groups ag JOIN accounts a ON a.id = ag.account_id
		WHERE ag.group_id = $1`, groupAccountAvailableSQL, groupAccountTemporarilyLimitedSQL),
		[]any{groupID}, &total, &active, &rateLimited)
	return
}

func (r *groupRepository) DeleteAccountGroupsByGroupID(ctx context.Context, groupID int64) (int64, error) {
	res, err := r.sql.ExecContext(ctx, "DELETE FROM account_groups WHERE group_id = $1", groupID)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	if affected > 0 {
		invalidateModelAvailabilityCachesAfterCommit(ctx)
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupID, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group account clear failed: group=%d err=%v", groupID, err)
	}
	return affected, nil
}

func (r *groupRepository) DeleteCascade(ctx context.Context, id int64) ([]int64, error) {
	return r.deleteCascade(ctx, id, false)
}

func (r *groupRepository) DeleteCascadeIfEmpty(ctx context.Context, id int64) ([]int64, error) {
	return r.deleteCascade(ctx, id, true)
}

func (r *groupRepository) deleteCascade(ctx context.Context, id int64, requireEmpty bool) ([]int64, error) {
	// 使用 ent 事务统一包裹：避免手工基于 *sql.Tx 构造 ent client 带来的驱动断言问题，
	// 同时保证级联删除的原子性。
	txCtx, txClient, ownedTx, err := r.beginTxScope(ctx)
	if err != nil {
		return nil, err
	}
	if ownedTx != nil {
		defer func() { _ = ownedTx.Rollback() }()
	}
	exec := txClient

	// Lock the group row to avoid concurrent writes while we cascade.
	// 这里使用 exec.QueryContext 手动扫描，确保同一事务内加锁并能区分"未找到"与其他错误。
	rows, err := exec.QueryContext(txCtx, "SELECT id, subscription_type, subsite_id FROM groups WHERE id = $1 AND deleted_at IS NULL FOR UPDATE", id)
	if err != nil {
		return nil, err
	}
	var lockedID int64
	var subscriptionType string
	var lockedSubsiteID sql.NullInt64
	if rows.Next() {
		if err := rows.Scan(&lockedID, &subscriptionType, &lockedSubsiteID); err != nil {
			_ = rows.Close()
			return nil, err
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if lockedID == 0 {
		return nil, service.ErrGroupNotFound
	}
	var ownerSubsiteID *int64
	if lockedSubsiteID.Valid {
		v := lockedSubsiteID.Int64
		ownerSubsiteID = &v
	}
	if requireEmpty {
		var hasAccount bool
		if err := scanSingleRow(ctx, exec, `SELECT EXISTS (
			SELECT 1 FROM account_groups ag
			JOIN accounts a ON a.id = ag.account_id
			WHERE ag.group_id = $1 AND a.deleted_at IS NULL
		)`, []any{id}, &hasAccount); err != nil {
			return nil, err
		}
		if hasAccount {
			return nil, service.ErrGroupNotEmpty
		}
	}

	var affectedUserIDs []int64
	if subscriptionType == service.SubscriptionTypeSubscription {
		// 只查询未软删除的订阅，避免通知已取消订阅的用户
		rows, err := exec.QueryContext(ctx, "SELECT user_id FROM user_subscriptions WHERE group_id = $1 AND deleted_at IS NULL", id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var userID int64
			if scanErr := rows.Scan(&userID); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			affectedUserIDs = append(affectedUserIDs, userID)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		// 软删除订阅：设置 deleted_at 而非硬删除
		if _, err := exec.ExecContext(ctx, "UPDATE user_subscriptions SET deleted_at = NOW() WHERE group_id = $1 AND deleted_at IS NULL", id); err != nil {
			return nil, err
		}
	}

	if _, err := exec.ExecContext(ctx, "DELETE FROM api_key_group_routes WHERE group_id = $1", id); err != nil && !isMissingRelationError(err) {
		return nil, err
	}

	// 2. Remove the group id from user_allowed_groups join table.
	// Legacy users.allowed_groups 列已弃用，不再同步。
	if _, err := exec.ExecContext(ctx, "DELETE FROM user_allowed_groups WHERE group_id = $1", id); err != nil {
		return nil, err
	}

	// 3. Delete account_groups join rows and tenant-scoped channel bindings.
	if _, err := exec.ExecContext(ctx, "DELETE FROM account_groups WHERE group_id = $1", id); err != nil {
		return nil, err
	}
	if err := cleanupChannelBindingsForDeletedGroup(ctx, exec, isEntPostgresClient(r.client), id, ownerSubsiteID); err != nil {
		return nil, err
	}

	// 4. Soft-delete composite model routes owned by this group.
	if _, err := exec.ExecContext(ctx, "UPDATE composite_model_routes SET deleted_at = NOW() WHERE group_id = $1 AND deleted_at IS NULL", id); err != nil {
		return nil, err
	}

	// 5. Soft-delete group itself.
	if _, err := softDeleteGroups(txCtx, txClient, "id = $1", id); err != nil {
		return nil, err
	}

	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return nil, err
		}
	}
	invalidateModelAvailabilityCachesAfterCommit(ctx)
	inCallerTx := ownedTx == nil && dbent.TxFromContext(ctx) != nil
	outboxExec := r.sql
	if inCallerTx && r.sql != nil {
		outboxExec = txClient
	}
	if err := enqueueSchedulerOutbox(ctx, outboxExec, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
		if inCallerTx {
			return nil, err
		}
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group cascade delete failed: group=%d err=%v", id, err)
	}

	return affectedUserIDs, nil
}

type groupAccountCounts struct {
	Total       int64
	Active      int64
	RateLimited int64
}

const (
	// 分组页的"可用"账号数必须与账号仓储的 ListSchedulableByGroupID 过滤口径一致。
	groupAccountAvailableSQL = `a.deleted_at IS NULL
				AND a.status = 'active'
				AND a.schedulable = true
				AND (a.expires_at IS NULL OR a.expires_at > NOW() OR a.auto_pause_on_expired = FALSE)
				AND (a.rate_limit_reset_at IS NULL OR a.rate_limit_reset_at <= NOW())
				AND (a.overload_until IS NULL OR a.overload_until <= NOW())
				AND (a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until <= NOW())`

	// 这里沿用历史字段名 RateLimitedAccountCount，但统计的是会让账号暂时退出调度的时间窗口。
	groupAccountTemporarilyLimitedSQL = `a.deleted_at IS NULL
				AND a.status = 'active'
				AND a.schedulable = true
				AND (a.expires_at IS NULL OR a.expires_at > NOW() OR a.auto_pause_on_expired = FALSE)
				AND (
					a.rate_limit_reset_at > NOW() OR
					a.overload_until > NOW() OR
					a.temp_unschedulable_until > NOW()
				)`
)

func (r *groupRepository) loadAccountCounts(ctx context.Context, groupIDs []int64) (counts map[int64]groupAccountCounts, err error) {
	counts = make(map[int64]groupAccountCounts, len(groupIDs))
	if len(groupIDs) == 0 || r == nil || r.sql == nil {
		return counts, nil
	}

	rows, err := r.sql.QueryContext(
		ctx,
		fmt.Sprintf(`SELECT ag.group_id,
			COUNT(*) FILTER (WHERE a.deleted_at IS NULL) AS total,
			COUNT(*) FILTER (WHERE %s) AS active,
			COUNT(*) FILTER (WHERE %s) AS rate_limited
		FROM account_groups ag
		JOIN accounts a ON a.id = ag.account_id
		WHERE ag.group_id = ANY($1)
		GROUP BY ag.group_id`, groupAccountAvailableSQL, groupAccountTemporarilyLimitedSQL),
		pq.Array(groupIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			counts = nil
		}
	}()

	for rows.Next() {
		var groupID int64
		var c groupAccountCounts
		if err = rows.Scan(&groupID, &c.Total, &c.Active, &c.RateLimited); err != nil {
			return nil, err
		}
		counts[groupID] = c
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	return counts, nil
}

// GetAccountIDsByGroupIDs 获取多个分组的所有账号 ID（去重）
func (r *groupRepository) GetAccountIDsByGroupIDs(ctx context.Context, groupIDs []int64) ([]int64, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}

	rows, err := r.sql.QueryContext(
		ctx,
		"SELECT DISTINCT account_id FROM account_groups WHERE group_id = ANY($1) ORDER BY account_id",
		pq.Array(groupIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var accountIDs []int64
	for rows.Next() {
		var accountID int64
		if err := rows.Scan(&accountID); err != nil {
			return nil, err
		}
		accountIDs = append(accountIDs, accountID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return accountIDs, nil
}

// BindAccountsToGroup 将多个账号绑定到指定分组（批量插入，忽略已存在的绑定）
func (r *groupRepository) BindAccountsToGroup(ctx context.Context, groupID int64, accountIDs []int64) error {
	if len(accountIDs) == 0 {
		return nil
	}

	txCtx, entClient, ownedTx, err := r.beginTxScope(ctx)
	if err != nil {
		return err
	}
	if ownedTx != nil {
		defer func() { _ = ownedTx.Rollback() }()
	}
	exec := sqlExecutor(entClient)
	if err := lockLiveGroups(txCtx, exec, []int64{groupID}); err != nil {
		return err
	}
	var (
		grpID        int64
		grpSubsiteID sql.NullInt64
	)
	grpWB := &sqlCondBuilder{}
	grpWB.eq("id", groupID)
	grpWB.add(softDeleteClause(ctx, ""))
	if grpErr := scanSingleRow(ctx, entClient, `SELECT id, subsite_id FROM groups`+grpWB.whereSQL(), grpWB.args, &grpID, &grpSubsiteID); grpErr != nil {
		return translatePersistenceError(grpErr, service.ErrGroupNotFound, nil)
	}
	grpSubsitePtr := sqlNullInt64Ptr(grpSubsiteID)

	uniqueAccountIDs := make([]int64, 0, len(accountIDs))
	seenAccountIDs := make(map[int64]struct{}, len(accountIDs))
	for _, aid := range accountIDs {
		if aid <= 0 {
			return service.ErrAccountNotFound
		}
		if _, ok := seenAccountIDs[aid]; !ok {
			seenAccountIDs[aid] = struct{}{}
			uniqueAccountIDs = append(uniqueAccountIDs, aid)
		}
	}
	accWB := &sqlCondBuilder{}
	accWB.inInt64("id", uniqueAccountIDs)
	accWB.add(softDeleteClause(ctx, ""))
	accRows, accErr := entClient.QueryContext(ctx, `SELECT id, subsite_id FROM accounts`+accWB.whereSQL(), accWB.args...)
	if accErr != nil {
		return accErr
	}
	accCount := 0
	for accRows.Next() {
		var (
			aid        int64
			accSubsite sql.NullInt64
		)
		if scanErr := accRows.Scan(&aid, &accSubsite); scanErr != nil {
			_ = accRows.Close()
			return scanErr
		}
		accCount++
		if !subsiteIDPtrEqual(grpSubsitePtr, sqlNullInt64Ptr(accSubsite)) {
			_ = accRows.Close()
			return service.ErrSubsiteSelfOperatedIsolation
		}
	}
	if err := accRows.Err(); err != nil {
		_ = accRows.Close()
		return err
	}
	if err := accRows.Close(); err != nil {
		return err
	}
	if accCount != len(uniqueAccountIDs) {
		return service.ErrAccountNotFound
	}

	// 使用 INSERT ... ON CONFLICT DO NOTHING 忽略已存在的绑定
	result, err := exec.ExecContext(
		ctx,
		`INSERT INTO account_groups (account_id, group_id, priority, created_at)
		 SELECT unnest($1::bigint[]), $2, 50, NOW()
		 ON CONFLICT (account_id, group_id) DO NOTHING`,
		pq.Array(accountIDs),
		groupID,
	)
	if err != nil {
		return err
	}
	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return err
		}
	}
	if affected, affectedErr := result.RowsAffected(); affectedErr == nil && affected > 0 {
		invalidateModelAvailabilityCachesAfterCommit(ctx)
	}

	// 发送调度器事件
	inCallerTx := ownedTx == nil && dbent.TxFromContext(ctx) != nil
	outboxExec := r.sql
	if inCallerTx && r.sql != nil {
		outboxExec = entClient
	}
	if err := enqueueSchedulerOutbox(ctx, outboxExec, service.SchedulerOutboxEventGroupChanged, nil, &groupID, nil); err != nil {
		if inCallerTx {
			return err
		}
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue bind accounts to group failed: group=%d err=%v", groupID, err)
	}

	return nil
}

func subsiteIDPtrEqual(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// UpdateSortOrders 批量更新分组排序
func (r *groupRepository) UpdateSortOrders(ctx context.Context, updates []service.GroupSortOrderUpdate) error {
	if len(updates) == 0 {
		return nil
	}

	// 去重后保留最后一次排序值，避免重复 ID 造成 CASE 分支冲突。
	sortOrderByID := make(map[int64]int, len(updates))
	groupIDs := make([]int64, 0, len(updates))
	for _, u := range updates {
		if u.ID <= 0 {
			continue
		}
		if _, exists := sortOrderByID[u.ID]; !exists {
			groupIDs = append(groupIDs, u.ID)
		}
		sortOrderByID[u.ID] = u.SortOrder
	}
	if len(groupIDs) == 0 {
		return nil
	}

	// 与旧实现保持一致：任何不存在/已删除的分组都返回 not found，且不执行更新。
	var existingCount int
	if err := scanSingleRow(
		ctx,
		r.sql,
		`SELECT COUNT(*) FROM groups WHERE deleted_at IS NULL AND id = ANY($1)`,
		[]any{pq.Array(groupIDs)},
		&existingCount,
	); err != nil {
		return err
	}
	if existingCount != len(groupIDs) {
		return service.ErrGroupNotFound
	}

	args := make([]any, 0, len(groupIDs)*2+1)
	caseClauses := make([]string, 0, len(groupIDs))
	placeholder := 1
	for _, id := range groupIDs {
		caseClauses = append(caseClauses, fmt.Sprintf("WHEN $%d THEN $%d", placeholder, placeholder+1))
		args = append(args, id, sortOrderByID[id])
		placeholder += 2
	}
	args = append(args, pq.Array(groupIDs))

	query := fmt.Sprintf(`
		UPDATE groups
		SET sort_order = CASE id
			%s
			ELSE sort_order
		END
		WHERE deleted_at IS NULL AND id = ANY($%d)
	`, strings.Join(caseClauses, "\n\t\t\t"), placeholder)

	result, err := r.sql.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != int64(len(groupIDs)) {
		return service.ErrGroupNotFound
	}

	for _, id := range groupIDs {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
			logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group sort update failed: group=%d err=%v", id, err)
		}
	}
	return nil
}

// UpdateSortOrdersForSubsite atomically updates sort_order only on non-deleted
// self-operated groups strictly owned by subsiteID.
func (r *groupRepository) UpdateSortOrdersForSubsite(ctx context.Context, subsiteID int64, updates []service.GroupSortOrderUpdate) error {
	if subsiteID <= 0 {
		return service.ErrSubsiteSelfOperatedIsolation
	}
	if len(updates) == 0 {
		return nil
	}

	sortOrderByID := make(map[int64]int, len(updates))
	groupIDs := make([]int64, 0, len(updates))
	for _, u := range updates {
		if u.ID <= 0 {
			return service.ErrSubsiteSelfOperatedIsolation
		}
		if _, exists := sortOrderByID[u.ID]; !exists {
			groupIDs = append(groupIDs, u.ID)
		}
		sortOrderByID[u.ID] = u.SortOrder
	}
	if len(groupIDs) == 0 {
		return nil
	}

	txCtx, txClient, ownedTx, err := r.beginTxScope(ctx)
	if err != nil {
		return err
	}
	if ownedTx != nil {
		defer func() { _ = ownedTx.Rollback() }()
	}
	exec := txClient

	var ownedCount int
	if err := scanSingleRow(
		txCtx,
		exec,
		`SELECT COUNT(*) FROM groups WHERE deleted_at IS NULL AND subsite_id = $1 AND id = ANY($2)`,
		[]any{subsiteID, pq.Array(groupIDs)},
		&ownedCount,
	); err != nil {
		return err
	}
	if ownedCount != len(groupIDs) {
		return service.ErrSubsiteSelfOperatedIsolation
	}

	args := make([]any, 0, len(groupIDs)*2+2)
	caseClauses := make([]string, 0, len(groupIDs))
	placeholder := 1
	for _, id := range groupIDs {
		caseClauses = append(caseClauses, fmt.Sprintf("WHEN $%d THEN $%d", placeholder, placeholder+1))
		args = append(args, id, sortOrderByID[id])
		placeholder += 2
	}
	subsitePlaceholder := placeholder
	idsPlaceholder := placeholder + 1
	args = append(args, subsiteID, pq.Array(groupIDs))

	query := fmt.Sprintf(`
		UPDATE groups
		SET sort_order = CASE id
			%s
			ELSE sort_order
		END,
		updated_at = NOW()
		WHERE deleted_at IS NULL AND subsite_id = $%d AND id = ANY($%d)
	`, strings.Join(caseClauses, "\n\t\t\t"), subsitePlaceholder, idsPlaceholder)

	result, err := exec.ExecContext(txCtx, query, args...)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != int64(len(groupIDs)) {
		return service.ErrSubsiteSelfOperatedIsolation
	}

	for _, id := range groupIDs {
		gid := id
		if err := enqueueSchedulerOutbox(txCtx, exec, service.SchedulerOutboxEventGroupChanged, nil, &gid, nil); err != nil {
			logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue subsite group sort update failed: subsite=%d group=%d err=%v", subsiteID, gid, err)
		}
	}
	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (r *groupRepository) ListBySubsiteID(ctx context.Context, subsiteID int64, params pagination.PaginationParams, platform, status, search string) ([]service.Group, *pagination.PaginationResult, error) {
	if subsiteID <= 0 {
		return []service.Group{}, paginationResultFromTotal(0, params), nil
	}
	return r.ListWithGroupFilters(ctx, params, service.GroupListFilters{
		Platform:  platform,
		Status:    status,
		Search:    search,
		SubsiteID: &subsiteID,
	})
}

func (r *groupRepository) ListAllSelfOperated(ctx context.Context, subsiteID *int64, params pagination.PaginationParams, platform, status, search string) ([]service.Group, *pagination.PaginationResult, error) {
	filters := service.GroupListFilters{
		Platform:         platform,
		Status:           status,
		Search:           search,
		SelfOperatedOnly: true,
	}
	if subsiteID != nil && *subsiteID > 0 {
		filters.SubsiteID = subsiteID
	}
	return r.ListWithGroupFilters(ctx, params, filters)
}

func (r *groupRepository) GetByIDForSubsite(ctx context.Context, id, subsiteID int64) (*service.Group, error) {
	if id <= 0 || subsiteID <= 0 {
		return nil, service.ErrGroupNotFound
	}
	client := clientFromContext(ctx, r.client)
	wb := &sqlCondBuilder{}
	wb.eq("id", id)
	wb.eq("subsite_id", subsiteID)
	wb.add(softDeleteClause(ctx, ""))
	out, err := queryGroupOnly(ctx, client, `SELECT `+groupSQLColumns+` FROM groups`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	counts, err := r.loadAccountCounts(ctx, []int64{out.ID})
	if err != nil {
		return nil, err
	}
	c := counts[out.ID]
	out.AccountCount = c.Total
	out.ActiveAccountCount = c.Active
	out.RateLimitedAccountCount = c.RateLimited

	agRows, err := listAccountGroupsByGroupID(ctx, client, out.ID)
	if err != nil {
		return nil, err
	}
	if len(agRows) > 0 {
		accIDs := make([]int64, 0, len(agRows))
		for _, ag := range agRows {
			if ag.AccountID > 0 {
				accIDs = append(accIDs, ag.AccountID)
			}
		}
		if len(accIDs) > 0 {
			// Safe summary columns only (no credentials, extra, or proxy) and strict subsite_id check.
			accWB := &sqlCondBuilder{}
			accWB.inInt64("id", accIDs)
			accWB.eq("subsite_id", subsiteID)
			accWB.add(softDeleteClause(ctx, ""))
			accRows, err := client.QueryContext(
				ctx,
				`SELECT id, name, platform, type, status, schedulable, rate_multiplier FROM accounts`+accWB.whereSQL(),
				accWB.args...,
			)
			if err != nil {
				return nil, err
			}
			accByID := make(map[int64]*service.Account)
			sid := subsiteID
			for accRows.Next() {
				var (
					aid         int64
					name        string
					platform    string
					accType     string
					status      string
					schedulable bool
					rateMult    float64
				)
				if scanErr := accRows.Scan(&aid, &name, &platform, &accType, &status, &schedulable, &rateMult); scanErr != nil {
					_ = accRows.Close()
					return nil, scanErr
				}
				rm := rateMult
				accByID[aid] = &service.Account{
					ID:             aid,
					Name:           name,
					Platform:       platform,
					Type:           accType,
					Status:         status,
					Schedulable:    schedulable,
					RateMultiplier: &rm,
					SubsiteID:      &sid,
				}
			}
			if err := accRows.Err(); err != nil {
				_ = accRows.Close()
				return nil, err
			}
			if err := accRows.Close(); err != nil {
				return nil, err
			}
			bound := make([]service.AccountGroup, 0, len(accByID))
			for _, ag := range agRows {
				acc, ok := accByID[ag.AccountID]
				if !ok {
					continue
				}
				bound = append(bound, service.AccountGroup{
					AccountID: ag.AccountID,
					GroupID:   ag.GroupID,
					Priority:  ag.Priority,
					CreatedAt: ag.CreatedAt,
					Account:   acc,
				})
			}
			out.AccountGroups = bound
			if r.sql == nil && out.AccountCount == 0 {
				out.AccountCount = int64(len(bound))
				var activeCount int64
				for _, ag := range bound {
					if ag.Account != nil && ag.Account.Status == service.StatusActive && ag.Account.Schedulable {
						activeCount++
					}
				}
				out.ActiveAccountCount = activeCount
			}
		}
	}
	return out, nil
}

func (r *groupRepository) CreateFromSourceForSubsite(ctx context.Context, groupIn *service.Group, sourceGroupID, subsiteID int64) error {
	if groupIn == nil || sourceGroupID <= 0 || subsiteID <= 0 {
		return service.ErrGroupNotFound
	}
	txCtx, txClient, ownedTx, err := r.beginTxScope(ctx)
	if err != nil {
		return err
	}
	if ownedTx != nil {
		defer func() { _ = ownedTx.Rollback() }()
	}

	srcWB := &sqlCondBuilder{}
	srcWB.eq("id", sourceGroupID)
	srcWB.eq("subsite_id", subsiteID)
	srcWB.add(softDeleteClause(txCtx, ""))
	exists, err := sqlQueryExists(txCtx, txClient, `SELECT 1 FROM groups`+srcWB.whereSQL()+` LIMIT 1`, srcWB.args...)
	if err != nil {
		return err
	}
	if !exists {
		return service.ErrGroupNotFound
	}

	sid := subsiteID
	groupIn.SubsiteID = &sid
	if err := createGroupRecord(txCtx, txClient, groupIn); err != nil {
		return err
	}

	agRows, err := listAccountGroupsByGroupID(txCtx, txClient, sourceGroupID)
	if err != nil {
		return err
	}
	if len(agRows) > 0 {
		candidateIDs := make([]int64, 0, len(agRows))
		for _, ag := range agRows {
			if ag.AccountID > 0 {
				candidateIDs = append(candidateIDs, ag.AccountID)
			}
		}
		if len(candidateIDs) > 0 {
			accWB := &sqlCondBuilder{}
			accWB.inInt64("id", candidateIDs)
			accWB.eq("subsite_id", subsiteID)
			accWB.add(softDeleteClause(txCtx, ""))
			if groupIn.RequireOAuthOnly {
				accWB.add("type <> " + accWB.arg(service.AccountTypeAPIKey))
			}
			ownedIDs, err := sqlQueryInt64s(txCtx, txClient, `SELECT id FROM accounts`+accWB.whereSQL(), accWB.args...)
			if err != nil {
				return err
			}
			ownedSet := make(map[int64]struct{}, len(ownedIDs))
			for _, aid := range ownedIDs {
				ownedSet[aid] = struct{}{}
			}
			toInsert := make([]service.AccountGroup, 0, len(ownedSet))
			for _, ag := range agRows {
				if _, ok := ownedSet[ag.AccountID]; !ok {
					continue
				}
				toInsert = append(toInsert, service.AccountGroup{
					AccountID: ag.AccountID,
					GroupID:   groupIn.ID,
					Priority:  ag.Priority,
				})
			}
			if len(toInsert) > 0 {
				if err := insertAccountGroups(txCtx, txClient, toInsert); err != nil {
					return err
				}
				groupIn.AccountCount = int64(len(toInsert))
			}
		}
	}

	if r.sql != nil {
		if err := enqueueSchedulerOutbox(txCtx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
			return err
		}
	}

	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return err
		}
	}
	invalidateModelAvailabilityCachesAfterCommit(ctx)
	return nil
}

func (r *groupRepository) BatchUpdateForSubsite(ctx context.Context, subsiteID int64, ids []int64, action, fundingMode string) (*service.SubsiteBatchUpdateResult, error) {
	res := &service.SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]service.SubsiteBatchItemResult, 0, len(ids)),
	}
	if subsiteID <= 0 || len(ids) == 0 {
		return res, nil
	}

	txCtx, txClient, ownedTx, err := r.beginTxScope(ctx)
	if err != nil {
		return nil, err
	}
	if ownedTx != nil {
		defer func() { _ = ownedTx.Rollback() }()
	}

	isPostgres := isEntPostgresClient(r.client)
	var lockedOwned map[int64]bool
	if isPostgres {
		var lockErr error
		lockedOwned, lockErr = lockLiveOwnedGroupsBatchForUpdate(txCtx, txClient, subsiteID, ids)
		if lockErr != nil {
			return nil, lockErr
		}
	}

	now := time.Now()
	for _, id := range ids {
		var owned bool
		if isPostgres {
			owned = lockedOwned[id]
		} else {
			var qErr error
			wb := &sqlCondBuilder{}
			wb.eq("id", id)
			wb.eq("subsite_id", subsiteID)
			wb.add(softDeleteClause(ctx, ""))
			owned, qErr = sqlQueryExists(ctx, txClient, `SELECT 1 FROM groups`+wb.whereSQL()+` LIMIT 1`, wb.args...)
			if qErr != nil {
				return nil, qErr
			}
		}
		if !owned {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, id)
			res.Results = append(res.Results, service.SubsiteBatchItemResult{ID: id, Success: false, Error: "group not found"})
			continue
		}

		switch action {
		case "enable":
			if _, err := txClient.ExecContext(
				ctx,
				`UPDATE groups SET status = $1, updated_at = $2 WHERE id = $3 AND subsite_id = $4 AND deleted_at IS NULL`,
				service.StatusActive, now, id, subsiteID,
			); err != nil {
				return nil, err
			}
		case "disable":
			if _, err := txClient.ExecContext(
				ctx,
				`UPDATE groups SET status = $1, updated_at = $2 WHERE id = $3 AND subsite_id = $4 AND deleted_at IS NULL`,
				service.StatusDisabled, now, id, subsiteID,
			); err != nil {
				return nil, err
			}
		case "funding_mode":
			if _, err := txClient.ExecContext(
				ctx,
				`UPDATE groups SET self_operated_funding_mode = $1, updated_at = $2 WHERE id = $3 AND subsite_id = $4 AND deleted_at IS NULL`,
				fundingMode, now, id, subsiteID,
			); err != nil {
				return nil, err
			}
		case "delete":
			var subMarker int
			subErr := scanSingleRow(
				ctx,
				txClient,
				`SELECT 1 FROM user_subscriptions WHERE group_id = $1 AND deleted_at IS NULL LIMIT 1`,
				[]any{id},
				&subMarker,
			)
			hasSub := subErr == nil
			if subErr != nil && !errors.Is(subErr, sql.ErrNoRows) {
				return nil, subErr
			}
			if hasSub {
				res.FailedCount++
				res.FailedIDs = append(res.FailedIDs, id)
				res.Results = append(res.Results, service.SubsiteBatchItemResult{ID: id, Success: false, Error: "group has active subscriptions"})
				continue
			}
			if err := cleanupBindingsForDeletedGroup(ctx, txClient, isPostgres, id, &subsiteID); err != nil {
				return nil, err
			}
			if _, err := softDeleteGroups(ctx, txClient, "id = $1 AND subsite_id = $2", id, subsiteID); err != nil {
				return nil, err
			}
			if isPostgres {
				delete(lockedOwned, id)
			}
		default:
			return nil, fmt.Errorf("unsupported batch group action: %q", action)
		}

		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, id)
		res.Results = append(res.Results, service.SubsiteBatchItemResult{ID: id, Success: true})
	}

	if r.sql != nil {
		for _, gid := range res.SuccessIDs {
			g := gid
			if err := enqueueSchedulerOutbox(txCtx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &g, nil); err != nil {
				return nil, err
			}
		}
	}

	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return nil, err
		}
	}
	if len(res.SuccessIDs) > 0 {
		invalidateModelAvailabilityCachesAfterCommit(ctx)
	}
	return res, nil
}

func (r *groupRepository) ListSelfOperatedActiveBySubsite(ctx context.Context, subsiteID int64) ([]service.Group, error) {
	if subsiteID <= 0 {
		return []service.Group{}, nil
	}
	wb := &sqlCondBuilder{}
	wb.eq("subsite_id", subsiteID)
	wb.eq("status", service.StatusActive)
	wb.add(softDeleteClause(ctx, ""))
	groups, err := queryGroupsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+groupSQLColumns+` FROM groups`+wb.whereSQL()+` ORDER BY sort_order ASC, id ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	out := make([]service.Group, 0, len(groups))
	for i := range groups {
		out = append(out, *groups[i])
	}
	return out, nil
}
