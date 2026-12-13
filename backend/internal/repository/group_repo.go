package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	"github.com/Wei-Shaw/sub2api/ent/group"
	dbusersub "github.com/Wei-Shaw/sub2api/ent/usersubscription"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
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
	if err := createGroupRecord(ctx, r.client, groupIn); err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group create failed: group=%d err=%v", groupIn.ID, err)
	}
	return nil
}

func createGroupRecord(ctx context.Context, client *dbent.Client, groupIn *service.Group) error {
	if groupIn == nil {
		return errors.New("group is nil")
	}
	modelPricing, err := json.Marshal(groupIn.ModelPricing)
	if err != nil {
		return fmt.Errorf("marshal group model pricing: %w", err)
	}
	builder := client.Group.Create().
		SetName(groupIn.Name).
		SetDescription(groupIn.Description).
		SetPlatform(groupIn.Platform).
		SetRateMultiplier(groupIn.RateMultiplier).
		SetSortOrder(groupIn.SortOrder).
		SetIsExclusive(groupIn.IsExclusive).
		SetStatus(groupIn.Status).
		SetSubscriptionType(groupIn.SubscriptionType).
		SetDailyResetMode(service.NormalizeDailyResetMode(groupIn.DailyResetMode)).
		SetNillableDailyLimitUsd(groupIn.DailyLimitUSD).
		SetNillableWeeklyLimitUsd(groupIn.WeeklyLimitUSD).
		SetNillableMonthlyLimitUsd(groupIn.MonthlyLimitUSD).
		SetAllowImageGeneration(groupIn.AllowImageGeneration).
		SetAllowBatchImageGeneration(groupIn.AllowBatchImageGeneration).
		SetImageRateIndependent(groupIn.ImageRateIndependent).
		SetImageRateMultiplier(groupIn.ImageRateMultiplier).
		SetNillableImagePrice1k(groupIn.ImagePrice1K).
		SetNillableImagePrice2k(groupIn.ImagePrice2K).
		SetNillableImagePrice4k(groupIn.ImagePrice4K).
		SetBatchImageDiscountMultiplier(groupIn.BatchImageDiscountMultiplier).
		SetBatchImageHoldMultiplier(groupIn.BatchImageHoldMultiplier).
		SetVideoRateIndependent(groupIn.VideoRateIndependent).
		SetVideoRateMultiplier(groupIn.VideoRateMultiplier).
		SetNillableVideoPrice480p(groupIn.VideoPrice480P).
		SetNillableVideoPrice720p(groupIn.VideoPrice720P).
		SetNillableVideoPrice1080p(groupIn.VideoPrice1080P).
		SetVideoModelPrices(service.NormalizeVideoModelPrices(groupIn.VideoModelPrices)).
		SetNillableWebSearchPricePerCall(groupIn.WebSearchPricePerCall).
		SetToolRateIndependent(groupIn.ToolRateIndependent).
		SetToolRateMultiplier(groupIn.ToolRateMultiplier).
		SetNillableSearchPricePer1k(groupIn.SearchPricePer1k).
		SetNillableFetchPricePer1k(groupIn.FetchPricePer1k).
		SetNillableOcrPricePer1kPages(groupIn.OCRPricePer1kPages).
		SetNillableSearchProviderBaseURL(groupIn.SearchProviderBaseURL).
		SetNillableSearchProviderAPIKey(groupIn.SearchProviderAPIKey).
		SetNillableGrokModerationRefusalPrice(groupIn.GrokModerationRefusalPrice).
		SetNillableAudioRealtimePricePerMin(groupIn.AudioRealtimePricePerMin).
		SetNillableAudioTtsPricePerMillionChars(groupIn.AudioTTSPricePerMillionChars).
		SetNillableAudioSttPricePerHour(groupIn.AudioSTTPricePerHour).
		SetLongContextPricingEnabled(groupIn.LongContextPricingEnabled).
		SetModelPricing(modelPricing).
		SetDefaultValidityDays(groupIn.DefaultValidityDays).
		SetClaudeCodeOnly(groupIn.ClaudeCodeOnly).
		SetNillableFallbackGroupID(groupIn.FallbackGroupID).
		SetNillableFallbackGroupIDOnInvalidRequest(groupIn.FallbackGroupIDOnInvalidRequest).
		SetModelRoutingEnabled(groupIn.ModelRoutingEnabled).
		SetMcpXMLInject(groupIn.MCPXMLInject).
		SetAllowMessagesDispatch(groupIn.AllowMessagesDispatch).
		SetCrossProtocolConversionEnabled(groupIn.CrossProtocolConversionEnabled).
		SetReturnRequestedModel(groupIn.ReturnRequestedModel).
		SetSaveResponseMsgID(groupIn.SaveResponseMsgID).
		SetRedactUpstreamErrors(groupIn.RedactUpstreamErrors).
		SetAllowLive(groupIn.AllowLive).
		SetForceOpenaiFast(groupIn.ForceOpenAIFast).
		SetFreeOpenaiFast(groupIn.FreeOpenAIFast).
		SetNillableOpenaiFastMultiplier(groupIn.OpenAIFastMultiplier).
		SetNillableOpenaiUltrafastMultiplier(groupIn.OpenAIUltrafastMultiplier).
		SetRequireOauthOnly(groupIn.RequireOAuthOnly).
		SetRequirePrivacySet(groupIn.RequirePrivacySet).
		SetDefaultMappedModel(groupIn.DefaultMappedModel).
		SetMessagesDispatchModelConfig(groupIn.MessagesDispatchModelConfig).
		SetModelAllowlist(service.DomainGroupModelAllowlist(groupIn.ModelAllowlist)).
		SetCodexModelsManifestConfig(groupIn.CodexModelsManifestConfig).
		SetRpmLimit(groupIn.RPMLimit).
		SetMaxReasoningEffort(groupIn.MaxReasoningEffort).
		SetMaxReasoningEffortOverLimit(groupIn.MaxReasoningEffortOverLimit).
		SetReasoningEffortMappings(groupIn.ReasoningEffortMappings).
		SetPeakRateEnabled(groupIn.PeakRateEnabled).
		SetPeakStart(groupIn.PeakStart).
		SetPeakEnd(groupIn.PeakEnd).
		SetPeakRateMultiplier(groupIn.PeakRateMultiplier).
		SetProfitControlEnabled(groupIn.ProfitControlEnabled).
		SetProfitMinMargin(groupIn.ProfitMinMargin).
		SetProfitSafetyBuffer(groupIn.ProfitSafetyBuffer).
		SetSubsiteOnly(groupIn.SubsiteOnly).
		SetNillableSubsiteID(groupIn.SubsiteID).
		SetNillableSelfOperatedFundingMode(groupIn.SelfOperatedFundingMode)
	if groupIn.DuplicateOperationID != "" {
		builder = builder.SetDuplicateOperationID(groupIn.DuplicateOperationID)
	}

	// 设置模型路由配置
	if groupIn.ModelRouting != nil {
		builder = builder.SetModelRouting(groupIn.ModelRouting)
	}

	// 设置支持的模型系列（始终设置，空数组表示不限制）
	builder = builder.SetSupportedModelScopes(groupIn.SupportedModelScopes)

	created, err := builder.Save(ctx)
	if err != nil {
		return translatePersistenceError(err, nil, service.ErrGroupExists)
	}
	groupIn.ID = created.ID
	groupIn.CreatedAt = created.CreatedAt
	groupIn.UpdatedAt = created.UpdatedAt
	return nil
}

func (r *groupRepository) FindByDuplicateOperationID(ctx context.Context, operationID string) (*service.Group, error) {
	operationID = strings.TrimSpace(operationID)
	if operationID == "" {
		return nil, nil
	}
	row, err := r.client.Group.Query().
		Where(group.DuplicateOperationIDEQ(operationID)).
		Order(dbent.Asc(group.FieldID)).
		First(ctx)
	if dbent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find group duplicate operation: %w", err)
	}
	return groupEntityToService(row), nil
}

// CreateFromSource atomically persists a copied group, clones the source
// account bindings with their exact priorities, and writes its scheduler event.
func (r *groupRepository) CreateFromSource(ctx context.Context, groupIn *service.Group, sourceGroupID int64) error {
	if groupIn == nil {
		return errors.New("group is nil")
	}
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}

	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		// Reuse a caller-owned transaction when this repository is already transactional.
		txClient = r.client
	}

	if err := createGroupRecord(ctx, txClient, groupIn); err != nil {
		return err
	}
	result, err := txClient.ExecContext(
		ctx,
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
	if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
		return err
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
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
	m, err := r.client.Group.Query().
		Where(group.IDEQ(id)).
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	return groupEntityToService(m), nil
}

func (r *groupRepository) Update(ctx context.Context, groupIn *service.Group) error {
	modelPricing, err := json.Marshal(groupIn.ModelPricing)
	if err != nil {
		return fmt.Errorf("marshal group model pricing: %w", err)
	}
	builder := r.client.Group.UpdateOneID(groupIn.ID).
		SetName(groupIn.Name).
		SetDescription(groupIn.Description).
		SetPlatform(groupIn.Platform).
		SetRateMultiplier(groupIn.RateMultiplier).
		SetSortOrder(groupIn.SortOrder).
		SetIsExclusive(groupIn.IsExclusive).
		SetStatus(groupIn.Status).
		SetSubscriptionType(groupIn.SubscriptionType).
		SetDailyResetMode(service.NormalizeDailyResetMode(groupIn.DailyResetMode)).
		SetNillableDailyLimitUsd(groupIn.DailyLimitUSD).
		SetNillableWeeklyLimitUsd(groupIn.WeeklyLimitUSD).
		SetNillableMonthlyLimitUsd(groupIn.MonthlyLimitUSD).
		SetAllowImageGeneration(groupIn.AllowImageGeneration).
		SetAllowBatchImageGeneration(groupIn.AllowBatchImageGeneration).
		SetImageRateIndependent(groupIn.ImageRateIndependent).
		SetImageRateMultiplier(groupIn.ImageRateMultiplier).
		SetNillableImagePrice1k(groupIn.ImagePrice1K).
		SetNillableImagePrice2k(groupIn.ImagePrice2K).
		SetNillableImagePrice4k(groupIn.ImagePrice4K).
		SetBatchImageDiscountMultiplier(groupIn.BatchImageDiscountMultiplier).
		SetBatchImageHoldMultiplier(groupIn.BatchImageHoldMultiplier).
		SetVideoRateIndependent(groupIn.VideoRateIndependent).
		SetVideoRateMultiplier(groupIn.VideoRateMultiplier).
		SetNillableVideoPrice480p(groupIn.VideoPrice480P).
		SetNillableVideoPrice720p(groupIn.VideoPrice720P).
		SetNillableVideoPrice1080p(groupIn.VideoPrice1080P).
		SetVideoModelPrices(service.NormalizeVideoModelPrices(groupIn.VideoModelPrices)).
		SetToolRateIndependent(groupIn.ToolRateIndependent).
		SetToolRateMultiplier(groupIn.ToolRateMultiplier).
		SetLongContextPricingEnabled(groupIn.LongContextPricingEnabled).
		SetModelPricing(modelPricing).
		SetDefaultValidityDays(groupIn.DefaultValidityDays).
		SetClaudeCodeOnly(groupIn.ClaudeCodeOnly).
		SetModelRoutingEnabled(groupIn.ModelRoutingEnabled).
		SetMcpXMLInject(groupIn.MCPXMLInject).
		SetAllowMessagesDispatch(groupIn.AllowMessagesDispatch).
		SetCrossProtocolConversionEnabled(groupIn.CrossProtocolConversionEnabled).
		SetReturnRequestedModel(groupIn.ReturnRequestedModel).
		SetSaveResponseMsgID(groupIn.SaveResponseMsgID).
		SetRedactUpstreamErrors(groupIn.RedactUpstreamErrors).
		SetAllowLive(groupIn.AllowLive).
		SetForceOpenaiFast(groupIn.ForceOpenAIFast).
		SetFreeOpenaiFast(groupIn.FreeOpenAIFast).
		SetRequireOauthOnly(groupIn.RequireOAuthOnly).
		SetRequirePrivacySet(groupIn.RequirePrivacySet).
		SetDefaultMappedModel(groupIn.DefaultMappedModel).
		SetMessagesDispatchModelConfig(groupIn.MessagesDispatchModelConfig).
		SetModelAllowlist(service.DomainGroupModelAllowlist(groupIn.ModelAllowlist)).
		SetCodexModelsManifestConfig(groupIn.CodexModelsManifestConfig).
		SetRpmLimit(groupIn.RPMLimit).
		SetMaxReasoningEffort(groupIn.MaxReasoningEffort).
		SetMaxReasoningEffortOverLimit(groupIn.MaxReasoningEffortOverLimit).
		SetReasoningEffortMappings(groupIn.ReasoningEffortMappings).
		SetPeakRateEnabled(groupIn.PeakRateEnabled).
		SetPeakStart(groupIn.PeakStart).
		SetPeakEnd(groupIn.PeakEnd).
		SetPeakRateMultiplier(groupIn.PeakRateMultiplier).
		SetProfitControlEnabled(groupIn.ProfitControlEnabled).
		SetProfitMinMargin(groupIn.ProfitMinMargin).
		SetProfitSafetyBuffer(groupIn.ProfitSafetyBuffer).
		SetSubsiteOnly(groupIn.SubsiteOnly).
		SetNillableSubsiteID(groupIn.SubsiteID).
		SetNillableSelfOperatedFundingMode(groupIn.SelfOperatedFundingMode)

	// 显式处理可空字段：nil 需要 clear，非 nil 需要 set。
	if groupIn.OpenAIFastMultiplier != nil {
		builder = builder.SetOpenaiFastMultiplier(*groupIn.OpenAIFastMultiplier)
	} else {
		builder = builder.ClearOpenaiFastMultiplier()
	}
	if groupIn.OpenAIUltrafastMultiplier != nil {
		builder = builder.SetOpenaiUltrafastMultiplier(*groupIn.OpenAIUltrafastMultiplier)
	} else {
		builder = builder.ClearOpenaiUltrafastMultiplier()
	}
	if groupIn.DailyLimitUSD != nil {
		builder = builder.SetDailyLimitUsd(*groupIn.DailyLimitUSD)
	} else {
		builder = builder.ClearDailyLimitUsd()
	}
	if groupIn.WeeklyLimitUSD != nil {
		builder = builder.SetWeeklyLimitUsd(*groupIn.WeeklyLimitUSD)
	} else {
		builder = builder.ClearWeeklyLimitUsd()
	}
	if groupIn.MonthlyLimitUSD != nil {
		builder = builder.SetMonthlyLimitUsd(*groupIn.MonthlyLimitUSD)
	} else {
		builder = builder.ClearMonthlyLimitUsd()
	}
	if groupIn.ImagePrice1K != nil {
		builder = builder.SetImagePrice1k(*groupIn.ImagePrice1K)
	} else {
		builder = builder.ClearImagePrice1k()
	}
	if groupIn.ImagePrice2K != nil {
		builder = builder.SetImagePrice2k(*groupIn.ImagePrice2K)
	} else {
		builder = builder.ClearImagePrice2k()
	}
	if groupIn.ImagePrice4K != nil {
		builder = builder.SetImagePrice4k(*groupIn.ImagePrice4K)
	} else {
		builder = builder.ClearImagePrice4k()
	}
	if groupIn.VideoPrice480P != nil {
		builder = builder.SetVideoPrice480p(*groupIn.VideoPrice480P)
	} else {
		builder = builder.ClearVideoPrice480p()
	}
	if groupIn.VideoPrice720P != nil {
		builder = builder.SetVideoPrice720p(*groupIn.VideoPrice720P)
	} else {
		builder = builder.ClearVideoPrice720p()
	}
	if groupIn.VideoPrice1080P != nil {
		builder = builder.SetVideoPrice1080p(*groupIn.VideoPrice1080P)
	} else {
		builder = builder.ClearVideoPrice1080p()
	}
	if groupIn.WebSearchPricePerCall != nil {
		builder = builder.SetWebSearchPricePerCall(*groupIn.WebSearchPricePerCall)
	} else {
		builder = builder.ClearWebSearchPricePerCall()
	}
	if groupIn.SearchPricePer1k != nil {
		builder = builder.SetSearchPricePer1k(*groupIn.SearchPricePer1k)
	} else {
		builder = builder.ClearSearchPricePer1k()
	}
	if groupIn.FetchPricePer1k != nil {
		builder = builder.SetFetchPricePer1k(*groupIn.FetchPricePer1k)
	} else {
		builder = builder.ClearFetchPricePer1k()
	}
	if groupIn.OCRPricePer1kPages != nil {
		builder = builder.SetOcrPricePer1kPages(*groupIn.OCRPricePer1kPages)
	} else {
		builder = builder.ClearOcrPricePer1kPages()
	}
	if groupIn.GrokModerationRefusalPrice != nil {
		builder = builder.SetGrokModerationRefusalPrice(*groupIn.GrokModerationRefusalPrice)
	} else {
		builder = builder.ClearGrokModerationRefusalPrice()
	}
	// nil 表示「本次不修改」（与其它字段的 nil 语义一致）；只有传了空字符串
	// 才是显式清除。若把 nil 当成清除，编辑分组的其它字段会顺手把搜索 key 抹掉。
	if groupIn.SearchProviderBaseURL != nil {
		if *groupIn.SearchProviderBaseURL == "" {
			builder = builder.ClearSearchProviderBaseURL()
		} else {
			builder = builder.SetSearchProviderBaseURL(*groupIn.SearchProviderBaseURL)
		}
	}
	if groupIn.SearchProviderAPIKey != nil {
		if *groupIn.SearchProviderAPIKey == "" {
			builder = builder.ClearSearchProviderAPIKey()
		} else {
			builder = builder.SetSearchProviderAPIKey(*groupIn.SearchProviderAPIKey)
		}
	}
	if groupIn.AudioRealtimePricePerMin != nil {
		builder = builder.SetAudioRealtimePricePerMin(*groupIn.AudioRealtimePricePerMin)
	} else {
		builder = builder.ClearAudioRealtimePricePerMin()
	}
	if groupIn.AudioTTSPricePerMillionChars != nil {
		builder = builder.SetAudioTtsPricePerMillionChars(*groupIn.AudioTTSPricePerMillionChars)
	} else {
		builder = builder.ClearAudioTtsPricePerMillionChars()
	}
	if groupIn.AudioSTTPricePerHour != nil {
		builder = builder.SetAudioSttPricePerHour(*groupIn.AudioSTTPricePerHour)
	} else {
		builder = builder.ClearAudioSttPricePerHour()
	}

	// 处理 FallbackGroupID：nil 时清除，否则设置
	if groupIn.FallbackGroupID != nil {
		builder = builder.SetFallbackGroupID(*groupIn.FallbackGroupID)
	} else {
		builder = builder.ClearFallbackGroupID()
	}
	// 处理 FallbackGroupIDOnInvalidRequest：nil 时清除，否则设置
	if groupIn.FallbackGroupIDOnInvalidRequest != nil {
		builder = builder.SetFallbackGroupIDOnInvalidRequest(*groupIn.FallbackGroupIDOnInvalidRequest)
	} else {
		builder = builder.ClearFallbackGroupIDOnInvalidRequest()
	}

	// 处理 ModelRouting：nil 时清除，否则设置
	if groupIn.ModelRouting != nil {
		builder = builder.SetModelRouting(groupIn.ModelRouting)
	} else {
		builder = builder.ClearModelRouting()
	}

	// 处理 SupportedModelScopes（始终设置，空数组表示不限制）
	builder = builder.SetSupportedModelScopes(groupIn.SupportedModelScopes)
	if groupIn.SubsiteID != nil {
		builder = builder.SetSubsiteID(*groupIn.SubsiteID)
	} else {
		builder = builder.ClearSubsiteID()
	}
	if groupIn.SelfOperatedFundingMode != nil {
		builder = builder.SetSelfOperatedFundingMode(*groupIn.SelfOperatedFundingMode)
	} else {
		builder = builder.ClearSelfOperatedFundingMode()
	}

	updated, err := builder.Save(ctx)
	if err != nil {
		return translatePersistenceError(err, service.ErrGroupNotFound, service.ErrGroupExists)
	}
	groupIn.UpdatedAt = updated.UpdatedAt
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group update failed: group=%d err=%v", groupIn.ID, err)
	}
	return nil
}

func isEntPostgresClient(client *dbent.Client) bool {
	return client != nil && client.Driver() != nil && client.Driver().Dialect() == dialect.Postgres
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
	if _, err := txClient.AccountGroup.Delete().Where(dbaccountgroup.GroupIDEQ(groupID)).Exec(ctx); err != nil {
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
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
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
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	txClient := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	}
	isPostgres := isEntPostgresClient(r.client)
	var ownerSubsiteID *int64
	if isPostgres {
		locked, lockedSubID, lockErr := lockLiveGroupForUpdate(ctx, txClient, true, id, nil)
		if lockErr != nil {
			return lockErr
		}
		if !locked {
			return nil
		}
		ownerSubsiteID = lockedSubID
	} else {
		row, qErr := txClient.Group.Query().
			Where(group.IDEQ(id)).
			Select(group.FieldID, group.FieldSubsiteID).
			Only(ctx)
		if qErr != nil {
			if dbent.IsNotFound(qErr) {
				return nil
			}
			return qErr
		}
		ownerSubsiteID = row.SubsiteID
	}
	if err := cleanupBindingsForDeletedGroup(ctx, txClient, isPostgres, id, ownerSubsiteID); err != nil {
		return err
	}
	if _, err := txClient.Group.Delete().Where(group.IDEQ(id)).Exec(ctx); err != nil {
		return translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	invalidateModelAvailabilityCachesAfterCommit(ctx)
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
		logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue group delete failed: group=%d err=%v", id, err)
	}
	return nil
}

func (r *groupRepository) DeleteForSubsite(ctx context.Context, id, subsiteID int64) error {
	if id <= 0 || subsiteID <= 0 {
		return service.ErrGroupNotFound
	}
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	txClient := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	}
	isPostgres := isEntPostgresClient(r.client)
	if isPostgres {
		locked, _, lockErr := lockLiveGroupForUpdate(ctx, txClient, true, id, &subsiteID)
		if lockErr != nil {
			return lockErr
		}
		if !locked {
			return service.ErrGroupNotFound
		}
	} else {
		owned, qErr := txClient.Group.Query().
			Where(group.IDEQ(id), group.SubsiteIDEQ(subsiteID)).
			Exist(ctx)
		if qErr != nil {
			return qErr
		}
		if !owned {
			return service.ErrGroupNotFound
		}
	}
	if err := cleanupBindingsForDeletedGroup(ctx, txClient, isPostgres, id, &subsiteID); err != nil {
		return err
	}
	if _, err := txClient.Group.Delete().Where(group.IDEQ(id), group.SubsiteIDEQ(subsiteID)).Exec(ctx); err != nil {
		return translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	if r.sql != nil {
		if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
			return err
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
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
	q := r.client.Group.Query()
	if filters.BindableOnly {
		q = q.Where(group.PlatformNEQ(service.PlatformComposite))
	}
	return r.listWithFiltersQuery(ctx, q, params, filters)
}

func (r *groupRepository) listWithFiltersQuery(ctx context.Context, q *dbent.GroupQuery, params pagination.PaginationParams, filters service.GroupListFilters) ([]service.Group, *pagination.PaginationResult, error) {

	if filters.Platform != "" {
		q = q.Where(group.PlatformEQ(filters.Platform))
	}
	if filters.Status != "" {
		q = q.Where(group.StatusEQ(filters.Status))
	}
	if filters.Search != "" {
		q = q.Where(group.Or(
			group.NameContainsFold(filters.Search),
			group.DescriptionContainsFold(filters.Search),
		))
	}
	if filters.IsExclusive != nil {
		q = q.Where(group.IsExclusiveEQ(*filters.IsExclusive))
	}
	if filters.RedactUpstreamErrors != nil {
		q = q.Where(group.RedactUpstreamErrorsEQ(*filters.RedactUpstreamErrors))
	}
	if filters.SubsiteID != nil {
		q = q.Where(group.SubsiteIDEQ(*filters.SubsiteID))
	} else if filters.MainSiteOnly {
		q = q.Where(group.SubsiteIDIsNil())
	} else if filters.SelfOperatedOnly {
		q = q.Where(group.SubsiteIDNotNil())
	}

	total, err := q.Clone().Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	if strings.EqualFold(strings.TrimSpace(params.SortBy), "account_count") {
		return r.listWithAccountCountSort(ctx, q, params, total)
	}

	groupsQuery := q.
		Offset(params.Offset()).
		Limit(params.Limit())
	for _, order := range groupListOrder(params) {
		groupsQuery = groupsQuery.Order(order)
	}

	groups, err := groupsQuery.All(ctx)
	if err != nil {
		return nil, nil, err
	}

	groupIDs := make([]int64, 0, len(groups))
	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		g := groupEntityToService(groups[i])
		outGroups = append(outGroups, *g)
		groupIDs = append(groupIDs, g.ID)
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

	return outGroups, paginationResultFromTotal(int64(total), params), nil
}

func (r *groupRepository) listWithAccountCountSort(ctx context.Context, q *dbent.GroupQuery, params pagination.PaginationParams, total int) ([]service.Group, *pagination.PaginationResult, error) {
	// 第一步：只查 ID + sort_order（轻量，不做分页 — 需要全量排序 account_count）。
	rows, err := q.Clone().
		Select(group.FieldID, group.FieldSortOrder).
		Order(dbent.Asc(group.FieldSortOrder), dbent.Asc(group.FieldID)).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}

	type sortEntry struct {
		id           int64
		sortOrder    int
		accountCount int64
	}
	entries := make([]sortEntry, 0, len(rows))
	groupIDs := make([]int64, len(rows))
	for i, r := range rows {
		groupIDs[i] = r.ID
		entries = append(entries, sortEntry{id: r.ID, sortOrder: r.SortOrder})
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
		return nil, paginationResultFromTotal(int64(total), params), nil
	}

	pageIDs := make([]int64, len(page))
	pageIdx := make(map[int64]int, len(page))
	for i, e := range page {
		pageIDs[i] = e.id
		pageIdx[e.id] = i
	}

	groups, err := r.client.Group.Query().
		Where(group.IDIn(pageIDs...)).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}

	outGroups := make([]service.Group, len(page))
	for i := range groups {
		g := groupEntityToService(groups[i])
		c := counts[g.ID]
		g.AccountCount = c.Total
		g.ActiveAccountCount = c.Active
		g.RateLimitedAccountCount = c.RateLimited
		if idx, ok := pageIdx[g.ID]; ok {
			outGroups[idx] = *g
		}
	}

	return outGroups, paginationResultFromTotal(int64(total), params), nil
}

func groupListOrder(params pagination.PaginationParams) []func(*entsql.Selector) {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderAsc)

	var field string
	tieField := group.FieldID
	defaultOrder := true
	switch sortBy {
	case "", "sort_order":
		field = group.FieldSortOrder
	case "name":
		field = group.FieldName
		defaultOrder = false
	case "platform":
		field = group.FieldPlatform
		defaultOrder = false
	case "billing_type", "subscription_type":
		field = group.FieldSubscriptionType
		defaultOrder = false
	case "rate_multiplier":
		field = group.FieldRateMultiplier
		defaultOrder = false
	case "is_exclusive":
		field = group.FieldIsExclusive
		defaultOrder = false
	case "redact_upstream_errors":
		field = group.FieldRedactUpstreamErrors
		defaultOrder = false
	case "status":
		field = group.FieldStatus
		defaultOrder = false
	case "created_at":
		field = group.FieldCreatedAt
		defaultOrder = false
	case "id":
		field = group.FieldID
		defaultOrder = false
		tieField = ""
	default:
		field = group.FieldSortOrder
	}

	if sortOrder == pagination.SortOrderDesc && sortBy != "" {
		if tieField == "" {
			return []func(*entsql.Selector){dbent.Desc(field)}
		}
		return []func(*entsql.Selector){dbent.Desc(field), dbent.Desc(tieField)}
	}
	if defaultOrder {
		return []func(*entsql.Selector){dbent.Asc(group.FieldSortOrder), dbent.Asc(group.FieldID)}
	}
	if tieField == "" {
		return []func(*entsql.Selector){dbent.Asc(field)}
	}
	return []func(*entsql.Selector){dbent.Asc(field), dbent.Asc(tieField)}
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
	groups, err := r.client.Group.Query().
		Where(group.StatusEQ(service.StatusActive)).
		Order(dbent.Asc(group.FieldSortOrder), dbent.Asc(group.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}

	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		outGroups = append(outGroups, *groupEntityToService(groups[i]))
	}
	return outGroups, nil
}

func (r *groupRepository) ListActiveIDs(ctx context.Context) ([]int64, error) {
	if r.sql != nil {
		rows, err := r.sql.QueryContext(ctx, `
			SELECT id
			FROM groups
			WHERE status = $1
			  AND deleted_at IS NULL
			ORDER BY sort_order ASC, id ASC
		`, service.StatusActive)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		ids := make([]int64, 0)
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return ids, nil
	}

	groups, err := r.client.Group.Query().
		Where(group.StatusEQ(service.StatusActive)).
		Select(group.FieldID).
		Order(dbent.Asc(group.FieldSortOrder), dbent.Asc(group.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(groups))
	for i := range groups {
		ids = append(ids, groups[i].ID)
	}
	return ids, nil
}

func (r *groupRepository) ListActiveByPlatform(ctx context.Context, platform string) ([]service.Group, error) {
	groups, err := r.client.Group.Query().
		Where(group.StatusEQ(service.StatusActive), group.PlatformEQ(platform)).
		Order(dbent.Asc(group.FieldSortOrder), dbent.Asc(group.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}

	groupIDs := make([]int64, 0, len(groups))
	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		g := groupEntityToService(groups[i])
		outGroups = append(outGroups, *g)
		groupIDs = append(groupIDs, g.ID)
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
	return r.client.Group.Query().Where(group.NameEQ(name)).Exist(ctx)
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
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return nil, err
	}
	exec := r.client
	txClient := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		exec = tx.Client()
		txClient = exec
	}
	// err 为 dbent.ErrTxStarted 时，复用当前 client 参与同一事务。

	// Lock the group row to avoid concurrent writes while we cascade.
	// 这里使用 exec.QueryContext 手动扫描，确保同一事务内加锁并能区分"未找到"与其他错误。
	rows, err := exec.QueryContext(ctx, "SELECT id, subscription_type, subsite_id FROM groups WHERE id = $1 AND deleted_at IS NULL FOR UPDATE", id)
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
	if _, err := txClient.Group.Delete().Where(group.IDEQ(id)).Exec(ctx); err != nil {
		return nil, err
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}
	invalidateModelAvailabilityCachesAfterCommit(ctx)
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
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

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	exec := sqlExecutor(r.client)
	if tx != nil {
		defer func() { _ = tx.Rollback() }()
		exec = tx.Client()
	}
	if err := lockLiveGroups(ctx, exec, []int64{groupID}); err != nil {
		return err
	}
	entClient := r.client
	if tx != nil {
		entClient = tx.Client()
	}
	grpRow, grpErr := entClient.Group.Query().
		Where(group.IDEQ(groupID)).
		Select(group.FieldID, group.FieldSubsiteID).
		Only(ctx)
	if grpErr != nil {
		return translatePersistenceError(grpErr, service.ErrGroupNotFound, nil)
	}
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
	accRows, accErr := entClient.Account.Query().
		Where(dbaccount.IDIn(uniqueAccountIDs...)).
		Select(dbaccount.FieldID, dbaccount.FieldSubsiteID).
		All(ctx)
	if accErr != nil {
		return accErr
	}
	if len(accRows) != len(uniqueAccountIDs) {
		return service.ErrAccountNotFound
	}
	for _, a := range accRows {
		if !subsiteIDPtrEqual(grpRow.SubsiteID, a.SubsiteID) {
			return service.ErrSubsiteSelfOperatedIsolation
		}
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
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if affected, affectedErr := result.RowsAffected(); affectedErr == nil && affected > 0 {
		invalidateModelAvailabilityCachesAfterCommit(ctx)
	}

	// 发送调度器事件
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventGroupChanged, nil, &groupID, nil); err != nil {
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

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	exec := r.sql
	if tx != nil {
		defer func() { _ = tx.Rollback() }()
		exec = tx.Client()
	}

	var ownedCount int
	if err := scanSingleRow(
		ctx,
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

	result, err := exec.ExecContext(ctx, query, args...)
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
		if err := enqueueSchedulerOutbox(ctx, exec, service.SchedulerOutboxEventGroupChanged, nil, &gid, nil); err != nil {
			logger.LegacyPrintf("repository.group", "[SchedulerOutbox] enqueue subsite group sort update failed: subsite=%d group=%d err=%v", subsiteID, gid, err)
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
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
	m, err := r.client.Group.Query().
		Where(group.IDEQ(id), group.SubsiteIDEQ(subsiteID)).
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	out := groupEntityToService(m)
	counts, err := r.loadAccountCounts(ctx, []int64{out.ID})
	if err != nil {
		return nil, err
	}
	c := counts[out.ID]
	out.AccountCount = c.Total
	out.ActiveAccountCount = c.Active
	out.RateLimitedAccountCount = c.RateLimited

	agRows, err := r.client.AccountGroup.Query().
		Where(dbaccountgroup.GroupIDEQ(out.ID)).
		Order(dbaccountgroup.ByPriority(), dbaccountgroup.ByAccountID()).
		All(ctx)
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
			accModels, err := r.client.Account.Query().
				Where(dbaccount.IDIn(accIDs...), dbaccount.SubsiteIDEQ(subsiteID)).
				Select(
					dbaccount.FieldID,
					dbaccount.FieldName,
					dbaccount.FieldPlatform,
					dbaccount.FieldType,
					dbaccount.FieldStatus,
					dbaccount.FieldSchedulable,
					dbaccount.FieldRateMultiplier,
				).
				All(ctx)
			if err != nil {
				return nil, err
			}
			accByID := make(map[int64]*service.Account, len(accModels))
			sid := subsiteID
			for _, am := range accModels {
				rateMult := am.RateMultiplier
				accByID[am.ID] = &service.Account{
					ID:             am.ID,
					Name:           am.Name,
					Platform:       am.Platform,
					Type:           am.Type,
					Status:         am.Status,
					Schedulable:    am.Schedulable,
					RateMultiplier: &rateMult,
					SubsiteID:      &sid,
				}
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
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		txClient = r.client
	}

	exists, err := txClient.Group.Query().
		Where(group.IDEQ(sourceGroupID), group.SubsiteIDEQ(subsiteID)).
		Exist(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return service.ErrGroupNotFound
	}

	sid := subsiteID
	groupIn.SubsiteID = &sid
	if err := createGroupRecord(ctx, txClient, groupIn); err != nil {
		return err
	}

	agRows, err := txClient.AccountGroup.Query().
		Where(dbaccountgroup.GroupIDEQ(sourceGroupID)).
		Order(dbaccountgroup.ByPriority(), dbaccountgroup.ByAccountID()).
		All(ctx)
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
			ownedAccs, err := txClient.Account.Query().
				Where(dbaccount.IDIn(candidateIDs...), dbaccount.SubsiteIDEQ(subsiteID)).
				Select(dbaccount.FieldID).
				All(ctx)
			if err != nil {
				return err
			}
			ownedSet := make(map[int64]struct{}, len(ownedAccs))
			for _, a := range ownedAccs {
				ownedSet[a.ID] = struct{}{}
			}
			builders := make([]*dbent.AccountGroupCreate, 0, len(ownedSet))
			for _, ag := range agRows {
				if _, ok := ownedSet[ag.AccountID]; !ok {
					continue
				}
				builders = append(builders, txClient.AccountGroup.Create().
					SetAccountID(ag.AccountID).
					SetGroupID(groupIn.ID).
					SetPriority(ag.Priority),
				)
			}
			if len(builders) > 0 {
				if _, err := txClient.AccountGroup.CreateBulk(builders...).Save(ctx); err != nil {
					return err
				}
				groupIn.AccountCount = int64(len(builders))
			}
		}
	}

	if r.sql != nil {
		if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &groupIn.ID, nil); err != nil {
			return err
		}
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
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

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return nil, err
	}
	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		txClient = r.client
	}

	isPostgres := isEntPostgresClient(r.client)
	var lockedOwned map[int64]bool
	if isPostgres {
		var lockErr error
		lockedOwned, lockErr = lockLiveOwnedGroupsBatchForUpdate(ctx, txClient, subsiteID, ids)
		if lockErr != nil {
			return nil, lockErr
		}
	}

	for _, id := range ids {
		var owned bool
		if isPostgres {
			owned = lockedOwned[id]
		} else {
			var qErr error
			owned, qErr = txClient.Group.Query().
				Where(group.IDEQ(id), group.SubsiteIDEQ(subsiteID)).
				Exist(ctx)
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
			if _, err := txClient.Group.Update().
				Where(group.IDEQ(id), group.SubsiteIDEQ(subsiteID)).
				SetStatus(service.StatusActive).
				Save(ctx); err != nil {
				return nil, err
			}
		case "disable":
			if _, err := txClient.Group.Update().
				Where(group.IDEQ(id), group.SubsiteIDEQ(subsiteID)).
				SetStatus(service.StatusDisabled).
				Save(ctx); err != nil {
				return nil, err
			}
		case "funding_mode":
			if _, err := txClient.Group.Update().
				Where(group.IDEQ(id), group.SubsiteIDEQ(subsiteID)).
				SetSelfOperatedFundingMode(fundingMode).
				Save(ctx); err != nil {
				return nil, err
			}
		case "delete":
			hasSub, err := txClient.UserSubscription.Query().
				Where(dbusersub.GroupIDEQ(id)).
				Exist(ctx)
			if err != nil {
				return nil, err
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
			if _, err := txClient.Group.Delete().Where(group.IDEQ(id), group.SubsiteIDEQ(subsiteID)).Exec(ctx); err != nil {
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
			if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &g, nil); err != nil {
				return nil, err
			}
		}
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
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
	groups, err := r.client.Group.Query().
		Where(group.SubsiteIDEQ(subsiteID), group.StatusEQ(service.StatusActive)).
		Order(dbent.Asc(group.FieldSortOrder), dbent.Asc(group.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]service.Group, 0, len(groups))
	for i := range groups {
		out = append(out, *groupEntityToService(groups[i]))
	}
	return out, nil
}
