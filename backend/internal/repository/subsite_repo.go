package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

type subsiteRepository struct {
	db    *sql.DB
	clock func() time.Time
}

func (r *subsiteRepository) now() time.Time {
	if r != nil && r.clock != nil {
		return r.clock()
	}
	return time.Now()
}

// NewSubsiteRepository creates the pure database/sql repository for all subsite M1–M4 tables and scoped helpers.
func NewSubsiteRepository(db *sql.DB) service.SubsiteRepository {
	return &subsiteRepository{db: db}
}

var _ service.SubsiteGroupAutoSyncRepository = (*subsiteRepository)(nil)
var _ service.SubsiteGroupRateHistoryReader = (*subsiteRepository)(nil)
var _ service.SubsiteUserNoteWriter = (*subsiteRepository)(nil)
var _ service.SubsiteUserNoteReader = (*subsiteRepository)(nil)
var _ service.SubsiteTimezoneOverviewRepository = (*subsiteRepository)(nil)
var _ service.SubsiteUserEmailResolver = (*subsiteRepository)(nil)
var _ service.SubsiteCommissionSubsiteThawer = (*subsiteRepository)(nil)

func isPGUniqueViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}

func subsiteTrunc8(d decimal.Decimal) decimal.Decimal {
	return d.Truncate(8)
}

func subsiteParseDecimal(raw string) decimal.Decimal {
	d, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil {
		return decimal.Zero
	}
	return d
}

// --- Subsite CRUD ---

func (r *subsiteRepository) CreateSubsite(ctx context.Context, subsite *service.Subsite) error {
	if r == nil || r.db == nil {
		return errors.New("subsite repository unavailable")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin create subsite tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if subsite.Status == "" {
		subsite.Status = service.SubsiteStatusPending
	}
	if subsite.RebateMode == "" {
		subsite.RebateMode = service.SubsiteDefaultRebateMode
	}
	inviteRebateEnabled := subsite.IsInviteRebateEnabled()
	subsite.InviteRebateEnabled = &inviteRebateEnabled
	if subsite.MaxMarkupRatio <= 0 {
		subsite.MaxMarkupRatio = service.SubsiteDefaultMaxMarkupRatio
	}
	if subsite.CommissionFreezeDays < 0 {
		subsite.CommissionFreezeDays = service.SubsiteDefaultCommissionFreezeDay
	}

	if err := lockUserSubsiteTeamsForDetachTx(ctx, tx, subsite.OwnerUserID); err != nil {
		return err
	}

	var lockedUID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		subsite.OwnerUserID,
	).Scan(&lockedUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrUserNotFound
		}
		return fmt.Errorf("lock subsite owner user: %w", err)
	}

	var pendingAppID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`,
		subsite.OwnerUserID,
	).Scan(&pendingAppID); err == nil {
		return service.ErrSubsiteApplicationPending
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check pending subsite application: %w", err)
	}

	mainSiteAffPolicy := subsite.EffectiveMainSiteAffPolicy()
	subsite.MainSiteAffPolicy = mainSiteAffPolicy

	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsites (
			owner_user_id, status, site_name, site_subtitle, logo_url, contact_url, footer_text,
			model_plaza_description, show_main_announcements, show_self_operated_monitor, show_rate_change_hints, usage_ranking_public_enabled, auto_approve_domains,
			rebate_mode, main_site_aff_policy, invite_rebate_enabled, invite_rebate_rate_percent,
			max_markup_ratio, commission_freeze_days, daily_transfer_limit, admin_note,
			approved_at, approved_by
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23)
		RETURNING id, created_at, updated_at`,
		subsite.OwnerUserID, subsite.Status, subsite.SiteName, subsite.SiteSubtitle,
		subsite.LogoURL, subsite.ContactURL, subsite.FooterText, subsite.ModelPlazaDescription,
		subsite.ShowMainAnnouncements, subsite.ShowSelfOperatedMonitor, subsite.ShouldShowRateChangeHints(), subsite.UsageRankingPublicEnabled, subsite.AutoApproveDomains,
		subsite.RebateMode, mainSiteAffPolicy, inviteRebateEnabled, subsite.InviteRebateRatePercent,
		subsite.MaxMarkupRatio, subsite.CommissionFreezeDays,
		subsite.DailyTransferLimit, subsite.AdminNote, subsite.ApprovedAt, subsite.ApprovedBy,
	).Scan(&subsite.ID, &subsite.CreatedAt, &subsite.UpdatedAt)
	if err != nil {
		if isPGUniqueViolation(err) {
			return service.ErrSubsiteAlreadyExists
		}
		return fmt.Errorf("insert subsite: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsite.ID,
	); err != nil {
		return fmt.Errorf("init subsite wallet: %w", err)
	}

	// H-3: Detach the new subsite owner from any prior subsite membership atomically,
	// and block promotion if they own an active subsite-scoped team.
	if err := detachUserFromSubsiteTeamsTx(ctx, tx, subsite.OwnerUserID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, inheritUserPayoutAccountToSubsiteSQL, subsite.ID, subsite.OwnerUserID); err != nil {
		return fmt.Errorf("inherit user payout account to subsite: %w", err)
	}
	if oldSubsiteID, cleared, err := clearUserSubsiteIDInTx(ctx, tx, subsite.OwnerUserID); err != nil {
		return fmt.Errorf("clear owner prior subsite_id: %w", err)
	} else if cleared {
		if err := invalidateSubsiteUsageRollupsForSubsitesTx(ctx, tx, []int64{oldSubsiteID}); err != nil {
			return fmt.Errorf("invalidate subsite usage rollups on create: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit create subsite: %w", err)
	}
	return nil
}

// clearUserSubsiteIDInTx clears users.subsite_id for userID and returns the
// prior non-NULL subsite_id so rollup invalidation only touches the affected
// subsite rather than wiping unrelated subsites' historical rollups.
func clearUserSubsiteIDInTx(ctx context.Context, tx *sql.Tx, userID int64) (int64, bool, error) {
	if tx == nil || userID <= 0 {
		return 0, false, nil
	}
	var oldSubsiteID int64
	err := tx.QueryRowContext(ctx,
		`UPDATE users u
		    SET subsite_id = NULL, updated_at = NOW()
		   FROM (SELECT id, subsite_id FROM users WHERE id = $1 AND subsite_id IS NOT NULL) prev
		  WHERE u.id = prev.id
		 RETURNING prev.subsite_id`,
		userID,
	).Scan(&oldSubsiteID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, err
	}
	return oldSubsiteID, oldSubsiteID > 0, nil
}

// invalidateSubsiteUsageRollupsForSubsitesTx atomically records a per-subsite
// membership invalidation marker (bucket_start = TIMESTAMPTZ 'epoch', tx_xid =
// pg_current_xact_id()) in usage_subsite_hourly_invalidations inside the
// caller's membership-change transaction (CWE-863 defense).
//
// Ordering relies strictly on PostgreSQL MVCC transaction visibility
// (pg_visible_in_snapshot) rather than wall-clock timestamps, so membership
// changes always force raw fallback for hours covered before the change even
// after a backward database clock step. Unrelated subsites keep using their
// historical rollups, and membership transactions never block on long-running
// reporting rebuilds.
type subsiteSQLExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func invalidateSubsiteUsageRollupsForSubsitesTx(ctx context.Context, tx subsiteSQLExecutor, subsiteIDs []int64) error {
	if tx == nil || len(subsiteIDs) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(subsiteIDs))
	sids := make([]int64, 0, len(subsiteIDs))
	for _, sid := range subsiteIDs {
		if sid <= 0 {
			continue
		}
		if _, ok := seen[sid]; ok {
			continue
		}
		seen[sid] = struct{}{}
		sids = append(sids, sid)
	}
	if len(sids) == 0 {
		return nil
	}
	sort.Slice(sids, func(i, j int) bool { return sids[i] < sids[j] })

	if _, err := tx.ExecContext(ctx, "SAVEPOINT usage_subsite_hourly_invalidate"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO usage_subsite_hourly_invalidations (subsite_id, bucket_start, tx_xid, updated_at)
		SELECT sid, TIMESTAMPTZ 'epoch', pg_current_xact_id(), NOW()
		FROM unnest($1::bigint[]) WITH ORDINALITY AS t(sid, ord)
		ORDER BY ord ASC
		ON CONFLICT (subsite_id, bucket_start)
		DO UPDATE SET
			tx_xid = EXCLUDED.tx_xid,
			updated_at = EXCLUDED.updated_at
	`, pq.Array(sids)); err != nil {
		if isMissingRelationOrColumnError(err) {
			if _, rbErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT usage_subsite_hourly_invalidate"); rbErr != nil {
				return rbErr
			}
			_, err = tx.ExecContext(ctx, "RELEASE SAVEPOINT usage_subsite_hourly_invalidate")
			return err
		}
		return err
	}
	_, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT usage_subsite_hourly_invalidate")
	return err
}

func isConsumptionLedgerSourceType(sourceType string) bool {
	switch strings.TrimSpace(sourceType) {
	case service.SubsiteLedgerSourceUsage,
		service.SubsiteLedgerSourceMedia,
		service.SubsiteLedgerSourceBatchImage,
		service.SubsiteLedgerSourceVideo,
		service.SubsiteLedgerSourceWS,
		service.SubsiteLedgerSourceTool:
		return true
	default:
		return false
	}
}

// recordSubsiteUsageRollupHourInvalidationTx records the committing
// transaction's xid8 for the consumption credit's local hour bucket(s) in
// usage_subsite_hourly_invalidations without acquiring any reporting advisory
// locks or touching coverage/rollup tables.
//
// Because the row-level ON CONFLICT DO UPDATE serializes writers of the same
// (subsite_id, bucket_start) in commit order and records pg_current_xact_id(),
// ANY subsite rollup snapshot captured before this transaction commits will
// evaluate pg_visible_in_snapshot(tx_xid, subsite_snapshot) = false — closing
// both the open-to-closed hour boundary race and late-credit staleness without
// letting reporting rebuilds block or veto financial commission credits.
func recordSubsiteUsageRollupHourInvalidationTx(ctx context.Context, tx *sql.Tx, subsiteID int64, occurredAt time.Time) error {
	if tx == nil || subsiteID <= 0 || occurredAt.IsZero() {
		return nil
	}
	tsUTC := occurredAt.UTC()
	hourFloor := floorLocalHour(tsUTC)
	tzName := timezone.Name()

	if _, err := tx.ExecContext(ctx, "SAVEPOINT usage_subsite_hourly_hour_invalidate"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO usage_subsite_hourly_invalidations (subsite_id, bucket_start, tx_xid, updated_at)
		SELECT $1, b, pg_current_xact_id(), NOW()
		FROM (
			SELECT DISTINCT b
			FROM (
				VALUES
					(date_trunc('hour', $2::timestamptz AT TIME ZONE $3) AT TIME ZONE $3),
					($4::timestamptz)
			) AS v(b)
			ORDER BY b ASC
		) buckets
		ON CONFLICT (subsite_id, bucket_start)
		DO UPDATE SET
			tx_xid = EXCLUDED.tx_xid,
			updated_at = EXCLUDED.updated_at
	`, subsiteID, tsUTC, tzName, hourFloor); err != nil {
		if isMissingRelationOrColumnError(err) {
			if _, rbErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT usage_subsite_hourly_hour_invalidate"); rbErr != nil {
				return rbErr
			}
			_, err = tx.ExecContext(ctx, "RELEASE SAVEPOINT usage_subsite_hourly_hour_invalidate")
			return err
		}
		return err
	}
	_, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT usage_subsite_hourly_hour_invalidate")
	return err
}

func (r *subsiteRepository) ClearUserSubsiteID(ctx context.Context, userID int64) error {
	if r == nil || r.db == nil || userID <= 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin clear user subsite_id tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockUserSubsiteTeamsForDetachTx(ctx, tx, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		userID,
	); err != nil {
		return fmt.Errorf("lock user for clear subsite_id: %w", err)
	}
	if err := detachUserFromSubsiteTeamsTx(ctx, tx, userID); err != nil {
		return err
	}
	if oldSubsiteID, cleared, err := clearUserSubsiteIDInTx(ctx, tx, userID); err != nil {
		return fmt.Errorf("clear user subsite_id: %w", err)
	} else if cleared {
		if err := invalidateSubsiteUsageRollupsForSubsitesTx(ctx, tx, []int64{oldSubsiteID}); err != nil {
			return fmt.Errorf("invalidate subsite usage rollups on clear: %w", err)
		}
	}
	return tx.Commit()
}

// lockUserSubsiteTeamsForDetachTx locks the user's subsite teams and team_members
// rows in global canonical order (teams by id ASC -> team_members by team_id, id ASC)
// BEFORE locking users, preventing AB-BA deadlocks with DepositToTeamAtomic,
// WithdrawFromTeamAtomic, TransferOwnershipAtomic, and AcceptInvitationAtomic.
func lockUserSubsiteTeamsForDetachTx(ctx context.Context, tx *sql.Tx, userID int64) error {
	if tx == nil || userID <= 0 {
		return nil
	}
	teamRows, err := tx.QueryContext(ctx,
		`SELECT t.id
		   FROM teams t
		  WHERE t.subsite_id IS NOT NULL
		    AND t.deleted_at IS NULL
		    AND (
		        t.owner_user_id = $1
		        OR EXISTS (
		            SELECT 1
		              FROM team_members tm
		             WHERE tm.team_id = t.id
		               AND tm.user_id = $1
		               AND tm.deleted_at IS NULL
		        )
		        OR EXISTS (
		            SELECT 1
		              FROM team_invitations ti
		             WHERE ti.team_id = t.id
		               AND ti.status = 'pending'
		               AND (
		                   ti.invitee_user_id = $1
		                   OR (
		                       ti.invitee_user_id IS NULL
		                       AND ti.invitee_email <> ''
		                       AND EXISTS (
		                           SELECT 1
		                             FROM users u
		                            WHERE u.id = $1
		                              AND u.email <> ''
		                              AND LOWER(u.email) = LOWER(ti.invitee_email)
		                       )
		                   )
		               )
		        )
		    )
		  ORDER BY t.id ASC
		  FOR UPDATE OF t`,
		userID,
	)
	if err != nil {
		return fmt.Errorf("lock user subsite teams: %w", err)
	}
	for teamRows.Next() {
		var ignored int64
		if scanErr := teamRows.Scan(&ignored); scanErr != nil {
			_ = teamRows.Close()
			return fmt.Errorf("scan locked user subsite team: %w", scanErr)
		}
	}
	if err := teamRows.Err(); err != nil {
		_ = teamRows.Close()
		return fmt.Errorf("iterate locked user subsite teams: %w", err)
	}
	if err := teamRows.Close(); err != nil {
		return fmt.Errorf("close locked user subsite teams: %w", err)
	}

	memberRows, err := tx.QueryContext(ctx,
		`SELECT tm.id
		   FROM team_members tm
		   JOIN teams t ON t.id = tm.team_id
		  WHERE tm.user_id = $1
		    AND tm.deleted_at IS NULL
		    AND t.subsite_id IS NOT NULL
		    AND t.deleted_at IS NULL
		  ORDER BY tm.team_id ASC, tm.id ASC
		  FOR UPDATE OF tm`,
		userID,
	)
	if err != nil {
		return fmt.Errorf("lock user subsite team memberships: %w", err)
	}
	for memberRows.Next() {
		var ignored int64
		if scanErr := memberRows.Scan(&ignored); scanErr != nil {
			_ = memberRows.Close()
			return fmt.Errorf("scan locked user subsite team membership: %w", scanErr)
		}
	}
	if err := memberRows.Err(); err != nil {
		_ = memberRows.Close()
		return fmt.Errorf("iterate locked user subsite team memberships: %w", err)
	}
	if err := memberRows.Close(); err != nil {
		return fmt.Errorf("close locked user subsite team memberships: %w", err)
	}
	return nil
}

func detachUserFromSubsiteTeamsTx(ctx context.Context, tx *sql.Tx, userID int64) error {
	if tx == nil || userID <= 0 {
		return nil
	}
	var ownedTeamID int64
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM teams WHERE owner_user_id = $1 AND subsite_id IS NOT NULL AND deleted_at IS NULL LIMIT 1 FOR UPDATE`,
		userID,
	).Scan(&ownedTeamID)
	if err == nil {
		return service.ErrSubsiteOwnerInSubsiteTeam
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check owned subsite teams: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE team_members tm
		    SET status = 'removed', deleted_at = NOW(), updated_at = NOW()
		   FROM teams t
		  WHERE tm.team_id = t.id
		    AND tm.user_id = $1
		    AND tm.role <> 'owner'
		    AND tm.status <> 'removed'
		    AND tm.deleted_at IS NULL
		    AND t.subsite_id IS NOT NULL
		    AND t.deleted_at IS NULL`,
		userID,
	); err != nil {
		return fmt.Errorf("remove user from subsite teams: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE api_keys k
		    SET status = 'disabled', updated_at = NOW()
		   FROM teams t
		  WHERE k.team_id = t.id
		    AND k.user_id = $1
		    AND k.deleted_at IS NULL
		    AND k.status <> 'disabled'
		    AND t.subsite_id IS NOT NULL
		    AND t.deleted_at IS NULL`,
		userID,
	); err != nil {
		return fmt.Errorf("disable user subsite team keys: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE team_invitations ti
		    SET status = 'revoked', updated_at = NOW()
		   FROM teams t
		  WHERE ti.team_id = t.id
		    AND ti.status = 'pending'
		    AND t.subsite_id IS NOT NULL
		    AND t.deleted_at IS NULL
		    AND (
		        ti.invitee_user_id = $1
		        OR (
		            ti.invitee_user_id IS NULL
		            AND ti.invitee_email <> ''
		            AND EXISTS (
		                SELECT 1
		                  FROM users u
		                 WHERE u.id = $1
		                   AND u.email <> ''
		                   AND LOWER(u.email) = LOWER(ti.invitee_email)
		            )
		        )
		    )`,
		userID,
	); err != nil {
		return fmt.Errorf("revoke user subsite team invitations: %w", err)
	}
	return nil
}

func scanSubsiteRow(scanner interface{ Scan(...any) error }) (*service.Subsite, error) {
	var s service.Subsite
	var approvedAt, suspendedAt, closedAt sql.NullTime
	var approvedBy sql.NullInt64
	var inviteRebateEnabled bool
	var showRateChangeHints bool
	var inviteRebateRate sql.NullFloat64
	var groupAutoSyncRuleRaw []byte
	var apiKeyPlatformOrderRaw []byte
	var channelStatusGroupOrderRaw []byte
	err := scanner.Scan(
		&s.ID, &s.OwnerUserID, &s.OwnerEmail, &s.OwnerUsername, &s.Status,
		&s.SiteName, &s.SiteSubtitle, &s.LogoURL, &s.ContactURL, &s.FooterText,
		&s.ModelPlazaDescription, &s.ShowMainAnnouncements, &s.ShowSelfOperatedMonitor, &showRateChangeHints, &s.UsageRankingPublicEnabled,
		&apiKeyPlatformOrderRaw, &channelStatusGroupOrderRaw, &s.DefaultSmartRoutingEnabled,
		&s.AutoApproveDomains, &s.AllowOnlineBalanceClawback,
		&s.RebateMode, &s.MainSiteAffPolicy, &inviteRebateEnabled, &inviteRebateRate, &s.MaxMarkupRatio, &s.CommissionFreezeDays, &s.DailyTransferLimit,
		&groupAutoSyncRuleRaw,
		&s.AdminNote, &approvedAt, &approvedBy, &suspendedAt, &closedAt,
		&s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteNotFound
		}
		return nil, err
	}
	var parsedRule service.SubsiteGroupAutoSyncRule
	if len(groupAutoSyncRuleRaw) > 0 {
		_ = json.Unmarshal(groupAutoSyncRuleRaw, &parsedRule)
	}
	s.GroupAutoSyncRule = service.NormalizeSubsiteGroupAutoSyncRule(parsedRule)
	s.APIKeyPlatformOrder, s.ChannelStatusGroupOrder = unmarshalSubsiteDisplayPreferenceSlices(apiKeyPlatformOrderRaw, channelStatusGroupOrderRaw)
	s.MainSiteAffPolicy = s.EffectiveMainSiteAffPolicy()
	s.ShowRateChangeHints = &showRateChangeHints
	s.InviteRebateEnabled = &inviteRebateEnabled
	if inviteRebateRate.Valid {
		v := inviteRebateRate.Float64
		s.InviteRebateRatePercent = &v
	}
	if approvedAt.Valid {
		t := approvedAt.Time
		s.ApprovedAt = &t
	}
	if approvedBy.Valid {
		v := approvedBy.Int64
		s.ApprovedBy = &v
	}
	if suspendedAt.Valid {
		t := suspendedAt.Time
		s.SuspendedAt = &t
	}
	if closedAt.Valid {
		t := closedAt.Time
		s.ClosedAt = &t
	}
	return &s, nil
}

const subsiteSelectCols = `
	SELECT s.id, s.owner_user_id, COALESCE(u.email, ''), COALESCE(u.username, ''), s.status,
	       s.site_name, s.site_subtitle, s.logo_url, s.contact_url, s.footer_text,
	       s.model_plaza_description, s.show_main_announcements, s.show_self_operated_monitor, s.show_rate_change_hints, s.usage_ranking_public_enabled,
	       COALESCE(s.api_key_platform_order, '[]'::jsonb), COALESCE(s.channel_status_group_order, '[]'::jsonb), s.default_smart_routing_enabled,
	       s.auto_approve_domains, s.allow_online_balance_clawback,
	       s.rebate_mode, COALESCE(s.main_site_aff_policy, 'keep_main_site'), s.invite_rebate_enabled, s.invite_rebate_rate_percent::double precision,
	       s.max_markup_ratio::double precision, s.commission_freeze_days,
	       s.daily_transfer_limit::double precision, COALESCE(s.group_auto_sync_rule, '{}'::jsonb),
	       s.admin_note,
	       s.approved_at, s.approved_by, s.suspended_at, s.closed_at,
	       s.created_at, s.updated_at
	  FROM subsites s
	  LEFT JOIN users u ON u.id = s.owner_user_id`

func (r *subsiteRepository) GetSubsiteByID(ctx context.Context, id int64) (*service.Subsite, error) {
	if r == nil || r.db == nil || id <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	return scanSubsiteRow(r.db.QueryRowContext(ctx, subsiteSelectCols+` WHERE s.id = $1`, id))
}

func (r *subsiteRepository) GetSubsiteByOwnerUserID(ctx context.Context, ownerUserID int64) (*service.Subsite, error) {
	if r == nil || r.db == nil || ownerUserID <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	return scanSubsiteRow(r.db.QueryRowContext(ctx, subsiteSelectCols+` WHERE s.owner_user_id = $1`, ownerUserID))
}

func (r *subsiteRepository) UpdateSubsiteBranding(ctx context.Context, id int64, input service.SubsiteBrandUpdateInput) (*service.Subsite, error) {
	if r == nil || r.db == nil || id <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	sets := []string{"updated_at = NOW()"}
	args := []any{}
	add := func(col string, val any) {
		args = append(args, val)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if input.SiteName != nil {
		add("site_name", *input.SiteName)
	}
	if input.SiteSubtitle != nil {
		add("site_subtitle", *input.SiteSubtitle)
	}
	if input.LogoURL != nil {
		add("logo_url", *input.LogoURL)
	}
	if input.ContactURL != nil {
		add("contact_url", *input.ContactURL)
	}
	if input.FooterText != nil {
		add("footer_text", *input.FooterText)
	}
	if input.ModelPlazaDescription != nil {
		add("model_plaza_description", *input.ModelPlazaDescription)
	}
	if input.ShowMainAnnouncements != nil {
		add("show_main_announcements", *input.ShowMainAnnouncements)
	}
	if input.ShowSelfOperatedMonitor != nil {
		add("show_self_operated_monitor", *input.ShowSelfOperatedMonitor)
	}
	if input.ShowRateChangeHints != nil {
		add("show_rate_change_hints", *input.ShowRateChangeHints)
	}
	if input.UsageRankingPublicEnabled != nil {
		add("usage_ranking_public_enabled", *input.UsageRankingPublicEnabled)
	}
	args = append(args, id)
	res, err := r.db.ExecContext(ctx,
		fmt.Sprintf(`UPDATE subsites SET %s WHERE id = $%d`, strings.Join(sets, ", "), len(args)),
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("update subsite branding: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, service.ErrSubsiteNotFound
	}
	return r.GetSubsiteByID(ctx, id)
}

func (r *subsiteRepository) UpdateSubsiteGroupAutoSyncRule(ctx context.Context, subsiteID int64, rule service.SubsiteGroupAutoSyncRule) (*service.Subsite, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	normalized := service.NormalizeSubsiteGroupAutoSyncRule(rule)
	rawJSON, err := json.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("marshal group_auto_sync_rule: %w", err)
	}
	sub, err := scanSubsiteRow(r.db.QueryRowContext(ctx,
		`UPDATE subsites s
		    SET group_auto_sync_rule = $1::jsonb, updated_at = NOW()
		  WHERE s.id = $2
		  RETURNING s.id, s.owner_user_id,
		            COALESCE((SELECT u.email FROM users u WHERE u.id = s.owner_user_id), ''),
		            COALESCE((SELECT u.username FROM users u WHERE u.id = s.owner_user_id), ''),
		            s.status,
		            s.site_name, s.site_subtitle, s.logo_url, s.contact_url, s.footer_text,
		            s.model_plaza_description, s.show_main_announcements, s.show_self_operated_monitor, s.show_rate_change_hints, s.usage_ranking_public_enabled,
		            COALESCE(s.api_key_platform_order, '[]'::jsonb), COALESCE(s.channel_status_group_order, '[]'::jsonb), s.default_smart_routing_enabled,
		            s.auto_approve_domains, s.allow_online_balance_clawback,
		            s.rebate_mode, COALESCE(s.main_site_aff_policy, 'keep_main_site'), s.invite_rebate_enabled, s.invite_rebate_rate_percent::double precision,
		            s.max_markup_ratio::double precision, s.commission_freeze_days,
		            s.daily_transfer_limit::double precision, COALESCE(s.group_auto_sync_rule, '{}'::jsonb),
		            s.admin_note,
		            s.approved_at, s.approved_by, s.suspended_at, s.closed_at,
		            s.created_at, s.updated_at`,
		string(rawJSON), subsiteID,
	))
	if err != nil {
		if errors.Is(err, service.ErrSubsiteNotFound) {
			return nil, service.ErrSubsiteNotFound
		}
		return nil, fmt.Errorf("update subsite group_auto_sync_rule: %w", err)
	}
	return sub, nil
}

func (r *subsiteRepository) ListActiveAutoSyncSubsites(ctx context.Context) ([]service.Subsite, error) {
	if r == nil || r.db == nil {
		return []service.Subsite{}, nil
	}
	rows, err := r.db.QueryContext(ctx,
		subsiteSelectCols+` WHERE s.status = $1 AND s.group_auto_sync_rule @> '{"enabled": true}'::jsonb ORDER BY s.id ASC`,
		service.SubsiteStatusActive,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.Subsite, 0)
	for rows.Next() {
		item, scanErr := scanSubsiteRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) UpdateSubsiteStatus(ctx context.Context, id int64, status string, actorID *int64, adminNote *string) (*service.Subsite, error) {
	if r == nil || r.db == nil || id <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	sets := []string{"status = $1", "updated_at = NOW()"}
	args := []any{status}
	switch status {
	case service.SubsiteStatusActive:
		sets = append(sets, "approved_at = COALESCE(approved_at, NOW())", "suspended_at = NULL")
		if actorID != nil && *actorID > 0 {
			args = append(args, *actorID)
			sets = append(sets, fmt.Sprintf("approved_by = COALESCE(approved_by, $%d)", len(args)))
		}
	case service.SubsiteStatusSuspended:
		sets = append(sets, "suspended_at = NOW()")
	case service.SubsiteStatusClosed:
		sets = append(sets, "closed_at = NOW()")
	}
	if adminNote != nil {
		args = append(args, *adminNote)
		sets = append(sets, fmt.Sprintf("admin_note = $%d", len(args)))
	}
	args = append(args, id)
	updateQuery := fmt.Sprintf(`UPDATE subsites SET %s WHERE id = $%d`, strings.Join(sets, ", "), len(args))

	if status == service.SubsiteStatusActive {
		tx, err := r.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, fmt.Errorf("begin activate subsite tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		var ownerUserID int64
		if err := tx.QueryRowContext(ctx, `SELECT owner_user_id FROM subsites WHERE id = $1 FOR UPDATE`, id).Scan(&ownerUserID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrSubsiteNotFound
			}
			return nil, fmt.Errorf("lock subsite for activation: %w", err)
		}
		if err := lockUserSubsiteTeamsForDetachTx(ctx, tx, ownerUserID); err != nil {
			return nil, err
		}
		if err := detachUserFromSubsiteTeamsTx(ctx, tx, ownerUserID); err != nil {
			return nil, err
		}
		if oldSubsiteID, cleared, err := clearUserSubsiteIDInTx(ctx, tx, ownerUserID); err != nil {
			return nil, fmt.Errorf("clear owner prior subsite_id on activate: %w", err)
		} else if cleared {
			if err := invalidateSubsiteUsageRollupsForSubsitesTx(ctx, tx, []int64{oldSubsiteID}); err != nil {
				return nil, fmt.Errorf("invalidate subsite usage rollups on activate: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, updateQuery, args...); err != nil {
			return nil, fmt.Errorf("update subsite status: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit activate subsite: %w", err)
		}
		return r.GetSubsiteByID(ctx, id)
	}

	res, err := r.db.ExecContext(ctx, updateQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("update subsite status: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, service.ErrSubsiteNotFound
	}
	return r.GetSubsiteByID(ctx, id)
}

func (r *subsiteRepository) UpdateSubsiteAdminConfig(ctx context.Context, id int64, input service.SubsiteAdminConfigUpdateInput) (*service.Subsite, error) {
	if r == nil || r.db == nil || id <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	sets := []string{"updated_at = NOW()"}
	args := []any{}
	add := func(col string, val any) {
		args = append(args, val)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if input.SiteName != nil {
		add("site_name", *input.SiteName)
	}
	if input.RebateMode != nil {
		add("rebate_mode", *input.RebateMode)
	}
	if input.MainSiteAffPolicy != nil {
		add("main_site_aff_policy", *input.MainSiteAffPolicy)
	}
	if input.InviteRebateEnabled != nil {
		add("invite_rebate_enabled", *input.InviteRebateEnabled)
	}
	if input.ClearInviteRatePercent {
		sets = append(sets, "invite_rebate_rate_percent = NULL")
	} else if input.InviteRebateRatePercent != nil {
		add("invite_rebate_rate_percent", *input.InviteRebateRatePercent)
	}
	if input.MaxMarkupRatio != nil {
		add("max_markup_ratio", *input.MaxMarkupRatio)
	}
	if input.CommissionFreezeDays != nil {
		add("commission_freeze_days", *input.CommissionFreezeDays)
	}
	if input.DailyTransferLimit != nil {
		add("daily_transfer_limit", *input.DailyTransferLimit)
	}
	if input.AdminNote != nil {
		add("admin_note", *input.AdminNote)
	}
	if input.AutoApproveDomains != nil {
		add("auto_approve_domains", *input.AutoApproveDomains)
	}
	if input.AllowOnlineBalanceClawback != nil {
		add("allow_online_balance_clawback", *input.AllowOnlineBalanceClawback)
	}
	args = append(args, id)
	res, err := r.db.ExecContext(ctx,
		fmt.Sprintf(`UPDATE subsites SET %s WHERE id = $%d`, strings.Join(sets, ", "), len(args)),
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("update subsite admin config: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, service.ErrSubsiteNotFound
	}
	return r.GetSubsiteByID(ctx, id)
}

func (r *subsiteRepository) ListSubsites(ctx context.Context, filter service.SubsiteListFilter) ([]service.Subsite, *pagination.PaginationResult, error) {
	if r == nil || r.db == nil {
		return []service.Subsite{}, paginationResultFromTotal(0, filter.PaginationParams), nil
	}
	where := []string{"TRUE"}
	args := []any{}
	if st := strings.TrimSpace(filter.Status); st != "" {
		args = append(args, st)
		where = append(where, fmt.Sprintf("s.status = $%d", len(args)))
	}
	orderBy := "s.id DESC"
	if search := strings.TrimSpace(filter.Search); search != "" {
		pattern := "%" + escapeSQLLike(search) + "%"
		args = append(args, pattern)
		p := len(args)
		if parsedID, ok := parsePositiveSearchID(search); ok {
			args = append(args, parsedID)
			idPos := len(args)
			where = append(where, fmt.Sprintf(`(s.id = $%d OR s.owner_user_id = $%d OR s.site_name ILIKE $%d ESCAPE '\' OR COALESCE(u.email, '') ILIKE $%d ESCAPE '\' OR COALESCE(u.username, '') ILIKE $%d ESCAPE '\' OR EXISTS (SELECT 1 FROM subsite_domains d WHERE d.subsite_id = s.id AND d.domain ILIKE $%d ESCAPE '\'))`, idPos, idPos, p, p, p, p))
			orderBy = fmt.Sprintf(`(s.id = $%d) DESC, (s.owner_user_id = $%d) DESC, s.id DESC`, idPos, idPos)
		} else {
			where = append(where, fmt.Sprintf(`(s.site_name ILIKE $%d ESCAPE '\' OR COALESCE(u.email, '') ILIKE $%d ESCAPE '\' OR COALESCE(u.username, '') ILIKE $%d ESCAPE '\' OR EXISTS (SELECT 1 FROM subsite_domains d WHERE d.subsite_id = s.id AND d.domain ILIKE $%d ESCAPE '\'))`, p, p, p, p))
		}
	}
	if filter.AwaitingDomainsOnly {
		where = append(where, `EXISTS (SELECT 1 FROM subsite_domains d WHERE d.subsite_id = s.id AND d.status = 'dns_verified')`)
	}
	whereSQL := strings.Join(where, " AND ")

	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subsites s LEFT JOIN users u ON u.id = s.owner_user_id WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, nil, fmt.Errorf("count subsites: %w", err)
	}

	args = append(args, filter.Limit(), filter.Offset())
	rows, err := r.db.QueryContext(ctx,
		fmt.Sprintf(`%s WHERE %s ORDER BY %s LIMIT $%d OFFSET $%d`, subsiteSelectCols, whereSQL, orderBy, len(args)-1, len(args)),
		args...,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("list subsites: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.Subsite, 0)
	for rows.Next() {
		item, scanErr := scanSubsiteRow(rows)
		if scanErr != nil {
			return nil, nil, scanErr
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return out, paginationResultFromTotal(total, filter.PaginationParams), nil
}

// --- Domain CRUD & Tenant Lookup ---

func scanSubsiteDomainRow(scanner interface{ Scan(...any) error }) (*service.SubsiteDomain, error) {
	var d service.SubsiteDomain
	var dnsVerifiedAt, certCheckedAt sql.NullTime
	err := scanner.Scan(
		&d.ID, &d.SubsiteID, &d.Domain, &d.DomainType, &d.WildcardBaseDomain, &d.WildcardPrefix,
		&d.VerifyToken,
		&dnsVerifiedAt, &d.CertStatus, &d.CertLastError, &certCheckedAt,
		&d.IsPrimary, &d.Status, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteDomainNotFound
		}
		return nil, err
	}
	if strings.TrimSpace(d.DomainType) == "" {
		d.DomainType = service.SubsiteDomainTypeCustom
	}
	if dnsVerifiedAt.Valid {
		t := dnsVerifiedAt.Time
		d.DNSVerifiedAt = &t
	}
	if certCheckedAt.Valid {
		t := certCheckedAt.Time
		d.CertCheckedAt = &t
	}
	return &d, nil
}

const subsiteDomainSelectCols = `
	SELECT id, subsite_id, domain, domain_type, wildcard_base_domain, wildcard_prefix,
	       verify_token, dns_verified_at,
	       cert_status, cert_last_error, cert_checked_at,
	       is_primary, status, created_at, updated_at
	  FROM subsite_domains`

func (r *subsiteRepository) CreateDomain(ctx context.Context, d *service.SubsiteDomain) error {
	if r == nil || r.db == nil {
		return errors.New("subsite repository unavailable")
	}
	domainType := d.EffectiveDomainType()
	err := r.db.QueryRowContext(ctx,
		`INSERT INTO subsite_domains (subsite_id, domain, domain_type, wildcard_base_domain, wildcard_prefix, verify_token, dns_verified_at, cert_status, is_primary, status)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 RETURNING id, created_at, updated_at`,
		d.SubsiteID, d.Domain, domainType, d.WildcardBaseDomain, d.WildcardPrefix, d.VerifyToken, d.DNSVerifiedAt, d.CertStatus, d.IsPrimary, d.Status,
	).Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		if isPGUniqueViolation(err) {
			return service.ErrSubsiteDomainExists
		}
		return fmt.Errorf("insert subsite domain: %w", err)
	}
	d.DomainType = domainType
	return nil
}

// CreateWildcardDomainAtomic enforces per-subsite wildcard quota, global domain uniqueness,
// and atomic primary-domain switching under a parent subsite FOR UPDATE row lock.
func (r *subsiteRepository) CreateWildcardDomainAtomic(
	ctx context.Context,
	d *service.SubsiteDomain,
	maxPerSubsite int,
	setPrimaryIfEmpty bool,
) error {
	if r == nil || r.db == nil {
		return errors.New("subsite repository unavailable")
	}
	if maxPerSubsite <= 0 {
		maxPerSubsite = service.SubsiteDefaultWildcardMaxPerSubsite
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, subsiteWildcardBaseDomainAdvisoryLockSQL); err != nil {
		return fmt.Errorf("lock wildcard base domains: %w", err)
	}
	_, allowedSet, err := loadAllowedWildcardBaseDomainsTx(ctx, tx)
	if err != nil {
		return err
	}
	if !isWildcardSubsiteDomainAllowed(d.Domain, service.SubsiteDomainTypeWildcard, d.WildcardBaseDomain, allowedSet) {
		return service.ErrSubsiteWildcardBaseDomainNotAllowed
	}
	reservedPrefixes, err := loadWildcardReservedPrefixesTx(ctx, tx)
	if err != nil {
		return err
	}
	if service.IsPlatformReservedWildcardPrefix(reservedPrefixes, d.WildcardBaseDomain, d.WildcardPrefix) {
		return service.ErrSubsiteWildcardPrefixPlatformReserved
	}

	var lockedSubsiteID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM subsites WHERE id = $1 FOR UPDATE`, d.SubsiteID).Scan(&lockedSubsiteID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrSubsiteNotFound
		}
		return err
	}

	var existingWildcardCount int
	if err := tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM subsite_domains WHERE subsite_id = $1 AND domain_type = $2`,
		d.SubsiteID, service.SubsiteDomainTypeWildcard,
	).Scan(&existingWildcardCount); err != nil {
		return fmt.Errorf("count wildcard domains: %w", err)
	}
	if existingWildcardCount >= maxPerSubsite {
		return service.ErrSubsiteWildcardQuotaExceeded
	}

	wantPrimary := d.IsPrimary
	if !wantPrimary && setPrimaryIfEmpty {
		var existingPrimaryCount int
		if err := tx.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM subsite_domains WHERE subsite_id = $1 AND is_primary = TRUE AND status = $2`,
			d.SubsiteID, service.SubsiteDomainStatusActive,
		).Scan(&existingPrimaryCount); err != nil {
			return fmt.Errorf("check primary active domain: %w", err)
		}
		wantPrimary = existingPrimaryCount == 0
	}
	if wantPrimary {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE subsite_domains SET is_primary = FALSE, updated_at = NOW() WHERE subsite_id = $1 AND is_primary = TRUE`,
			d.SubsiteID,
		); err != nil {
			return err
		}
	}

	d.DomainType = service.SubsiteDomainTypeWildcard
	d.IsPrimary = wantPrimary
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO subsite_domains (subsite_id, domain, domain_type, wildcard_base_domain, wildcard_prefix, verify_token, dns_verified_at, cert_status, is_primary, status)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 RETURNING id, created_at, updated_at`,
		d.SubsiteID, d.Domain, d.DomainType, d.WildcardBaseDomain, d.WildcardPrefix, d.VerifyToken, d.DNSVerifiedAt, d.CertStatus, d.IsPrimary, d.Status,
	).Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt); err != nil {
		if isPGUniqueViolation(err) {
			return service.ErrSubsiteDomainExists
		}
		return fmt.Errorf("insert wildcard subsite domain: %w", err)
	}

	return tx.Commit()
}

func (r *subsiteRepository) GetDomainByID(ctx context.Context, id int64) (*service.SubsiteDomain, error) {
	if r == nil || r.db == nil || id <= 0 {
		return nil, service.ErrSubsiteDomainNotFound
	}
	return scanSubsiteDomainRow(r.db.QueryRowContext(ctx, subsiteDomainSelectCols+` WHERE id = $1`, id))
}

func (r *subsiteRepository) GetDomainByName(ctx context.Context, normalizedDomain string) (*service.SubsiteDomain, error) {
	if r == nil || r.db == nil || normalizedDomain == "" {
		return nil, service.ErrSubsiteDomainNotFound
	}
	return scanSubsiteDomainRow(r.db.QueryRowContext(ctx, subsiteDomainSelectCols+` WHERE domain = $1`, normalizedDomain))
}

func (r *subsiteRepository) ListDomainsBySubsiteID(ctx context.Context, subsiteID int64) ([]service.SubsiteDomain, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return []service.SubsiteDomain{}, nil
	}
	rows, err := r.db.QueryContext(ctx, subsiteDomainSelectCols+` WHERE subsite_id = $1 ORDER BY is_primary DESC, id ASC`, subsiteID)
	if err != nil {
		return nil, fmt.Errorf("list subsite domains: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteDomain, 0)
	for rows.Next() {
		item, scanErr := scanSubsiteDomainRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

// subsiteWildcardBaseDomainAdvisoryLockSQL serializes wildcard base-domain
// revocation deactivation and wildcard child-domain claims so deactivation
// always evaluates against the authoritative committed settings row and
// concurrent claims cannot commit under a just-revoked base domain.
const subsiteWildcardBaseDomainAdvisoryLockSQL = `SELECT pg_advisory_xact_lock(hashtext('subsite_wildcard_base_domains'))`

func loadAllowedWildcardBaseDomainsTx(ctx context.Context, q subsiteSQLQuerier) ([]string, map[string]struct{}, error) {
	allowedSet := make(map[string]struct{})
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, service.SettingKeySubsiteWildcardBaseDomains).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, allowedSet, nil
		}
		return nil, nil, fmt.Errorf("load allowed wildcard base domains: %w", err)
	}
	parsed := service.ParseSubsiteWildcardBaseDomains(raw)
	normalized := make([]string, 0, len(parsed))
	for _, base := range parsed {
		if _, dup := allowedSet[base]; dup {
			continue
		}
		allowedSet[base] = struct{}{}
		normalized = append(normalized, base)
	}
	return normalized, allowedSet, nil
}

func loadWildcardReservedPrefixesTx(ctx context.Context, q subsiteSQLQuerier) (map[string][]string, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, service.SettingKeySubsiteWildcardReservedPrefixes).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return map[string][]string{}, nil
		}
		return nil, fmt.Errorf("load wildcard reserved prefixes: %w", err)
	}
	return service.ParseSubsiteWildcardReservedPrefixes(raw), nil
}

// ListWildcardDomainsByBaseAndPrefixes returns existing wildcard domains whose
// (base_domain, prefix) matches any admin-configured reserved entry (case-insensitive exact match).
func (r *subsiteRepository) ListWildcardDomainsByBaseAndPrefixes(
	ctx context.Context,
	reserved map[string][]string,
) ([]service.SubsiteWildcardReservedConflict, error) {
	if r == nil || r.db == nil || len(reserved) == 0 {
		return []service.SubsiteWildcardReservedConflict{}, nil
	}
	bases := make([]string, 0, len(reserved))
	prefixes := make([]string, 0)
	for rawBase, rawList := range reserved {
		base := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawBase), "."))
		if base == "" {
			continue
		}
		for _, rawPrefix := range rawList {
			prefix := strings.ToLower(strings.TrimSpace(rawPrefix))
			if prefix == "" {
				continue
			}
			bases = append(bases, base)
			prefixes = append(prefixes, prefix)
		}
	}
	if len(bases) == 0 {
		return []service.SubsiteWildcardReservedConflict{}, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT d.id, d.subsite_id, COALESCE(s.site_name, ''), COALESCE(s.status, ''),
		       d.domain, COALESCE(d.wildcard_base_domain, ''), COALESCE(d.wildcard_prefix, ''),
		       d.status, d.is_primary
		FROM subsite_domains d
		JOIN subsites s ON s.id = d.subsite_id
		JOIN UNNEST($1::text[], $2::text[]) AS r(base_domain, prefix)
		  ON LOWER(BTRIM(COALESCE(d.wildcard_base_domain, ''))) = r.base_domain
		 AND LOWER(BTRIM(COALESCE(d.wildcard_prefix, ''))) = r.prefix
		WHERE d.domain_type = $3
		ORDER BY d.wildcard_base_domain ASC, d.wildcard_prefix ASC, d.id ASC
	`, pq.Array(bases), pq.Array(prefixes), service.SubsiteDomainTypeWildcard)
	if err != nil {
		return nil, fmt.Errorf("list wildcard reserved conflicts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteWildcardReservedConflict, 0)
	for rows.Next() {
		var item service.SubsiteWildcardReservedConflict
		if scanErr := rows.Scan(
			&item.DomainID,
			&item.SubsiteID,
			&item.SiteName,
			&item.SubsiteStatus,
			&item.Domain,
			&item.BaseDomain,
			&item.Prefix,
			&item.Status,
			&item.IsPrimary,
		); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) loadAllowedWildcardBaseDomains(ctx context.Context) (map[string]struct{}, error) {
	if r == nil || r.db == nil {
		return make(map[string]struct{}), service.ErrServiceUnavailable
	}
	_, allowed, err := loadAllowedWildcardBaseDomainsTx(ctx, r.db)
	return allowed, err
}

func isWildcardSubsiteDomainAllowed(domain, domainType, wildcardBase string, allowed map[string]struct{}) bool {
	if !strings.EqualFold(strings.TrimSpace(domainType), service.SubsiteDomainTypeWildcard) {
		return true
	}
	base, err := service.NormalizeSubsiteDomain(wildcardBase)
	if err != nil || base == "" {
		return false
	}
	if _, ok := allowed[base]; !ok {
		return false
	}
	normDomain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	return strings.HasSuffix(normDomain, "."+base)
}

// DeactivateWildcardDomainsNotInBasesAtomic atomically disables all active/pending
// child wildcard domains whose base domain is not present in the authoritative
// committed settings allowlist and clears their is_primary flag so revoked
// wildcard bases immediately stop serving without a stale concurrent save
// revoking domains added by a newer settings commit.
func (r *subsiteRepository) DeactivateWildcardDomainsNotInBasesAtomic(ctx context.Context, _ []string) (int64, error) {
	if r == nil || r.db == nil {
		return 0, service.ErrServiceUnavailable
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, subsiteWildcardBaseDomainAdvisoryLockSQL); err != nil {
		return 0, fmt.Errorf("lock wildcard base domains: %w", err)
	}
	normalized, _, err := loadAllowedWildcardBaseDomainsTx(ctx, tx)
	if err != nil {
		return 0, err
	}

	var res sql.Result
	if len(normalized) == 0 {
		res, err = tx.ExecContext(ctx,
			`UPDATE subsite_domains
			    SET status = 'disabled', is_primary = FALSE, updated_at = NOW()
			  WHERE domain_type = $1
			    AND status NOT IN ('disabled', 'revoked')`,
			service.SubsiteDomainTypeWildcard,
		)
	} else {
		res, err = tx.ExecContext(ctx,
			`UPDATE subsite_domains
			    SET status = 'disabled', is_primary = FALSE, updated_at = NOW()
			  WHERE domain_type = $1
			    AND status NOT IN ('disabled', 'revoked')
			    AND NOT (LOWER(BTRIM(COALESCE(wildcard_base_domain, ''))) = ANY($2))`,
			service.SubsiteDomainTypeWildcard, pq.Array(normalized),
		)
	}
	if err != nil {
		return 0, fmt.Errorf("deactivate revoked wildcard domains: %w", err)
	}
	affected, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return affected, nil
}

func (r *subsiteRepository) ListActiveDomains(ctx context.Context) ([]string, error) {
	if r == nil || r.db == nil {
		return []string{}, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT d.domain, COALESCE(d.domain_type, 'custom'), COALESCE(d.wildcard_base_domain, '')
		   FROM subsite_domains d
		   JOIN subsites s ON s.id = d.subsite_id
		  WHERE d.status = 'active' AND s.status = 'active'
		  ORDER BY d.id ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list active subsite domains: %w", err)
	}
	defer func() { _ = rows.Close() }()

	type activeDomainRow struct {
		domain       string
		domainType   string
		wildcardBase string
	}
	candidates := make([]activeDomainRow, 0)
	hasWildcard := false
	for rows.Next() {
		var row activeDomainRow
		if err := rows.Scan(&row.domain, &row.domainType, &row.wildcardBase); err != nil {
			return nil, err
		}
		if strings.EqualFold(strings.TrimSpace(row.domainType), service.SubsiteDomainTypeWildcard) {
			hasWildcard = true
		}
		candidates = append(candidates, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var allowedWildcard map[string]struct{}
	if hasWildcard {
		allowedWildcard, err = r.loadAllowedWildcardBaseDomains(ctx)
		if err != nil {
			return nil, err
		}
	}

	out := make([]string, 0, len(candidates))
	for _, row := range candidates {
		if !isWildcardSubsiteDomainAllowed(row.domain, row.domainType, row.wildcardBase, allowedWildcard) {
			continue
		}
		out = append(out, row.domain)
	}
	return out, nil
}

func (r *subsiteRepository) GetPrimaryActiveDomain(ctx context.Context, subsiteID int64) (string, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return "", service.ErrSubsiteDomainNotFound
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT domain, COALESCE(domain_type, 'custom'), COALESCE(wildcard_base_domain, '')
		   FROM subsite_domains
		  WHERE subsite_id = $1 AND status = 'active'
		  ORDER BY is_primary DESC, id ASC`,
		subsiteID,
	)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()

	type primaryDomainRow struct {
		domain       string
		domainType   string
		wildcardBase string
	}
	candidates := make([]primaryDomainRow, 0)
	hasWildcard := false
	for rows.Next() {
		var row primaryDomainRow
		if scanErr := rows.Scan(&row.domain, &row.domainType, &row.wildcardBase); scanErr != nil {
			return "", scanErr
		}
		if strings.EqualFold(strings.TrimSpace(row.domainType), service.SubsiteDomainTypeWildcard) {
			hasWildcard = true
		}
		candidates = append(candidates, row)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(candidates) == 0 {
		return "", service.ErrSubsiteDomainNotFound
	}

	var allowedWildcard map[string]struct{}
	if hasWildcard {
		allowedWildcard, err = r.loadAllowedWildcardBaseDomains(ctx)
		if err != nil {
			return "", err
		}
	}

	for _, row := range candidates {
		if isWildcardSubsiteDomainAllowed(row.domain, row.domainType, row.wildcardBase, allowedWildcard) {
			return row.domain, nil
		}
	}
	return "", service.ErrSubsiteDomainNotFound
}

func (r *subsiteRepository) GetTenantByDomain(ctx context.Context, normalizedDomain string) (*service.SubsiteTenant, error) {
	if r == nil || r.db == nil || normalizedDomain == "" {
		return nil, service.ErrSubsiteDomainNotFound
	}
	var t service.SubsiteTenant
	var showMain bool
	var showSelfOpMonitor bool
	var showRateChangeHints bool
	var usageRankingPublic bool
	var apiKeyPlatformOrderRaw []byte
	var channelStatusGroupOrderRaw []byte
	var inviteRate sql.NullFloat64
	err := r.db.QueryRowContext(ctx,
		`SELECT s.id, s.owner_user_id, s.status, d.domain, d.status,
		        COALESCE(d.domain_type, 'custom'), COALESCE(d.wildcard_base_domain, ''),
		        s.site_name, s.site_subtitle, s.logo_url, s.contact_url, s.footer_text,
		        s.model_plaza_description, s.show_main_announcements, s.show_self_operated_monitor, s.show_rate_change_hints, s.usage_ranking_public_enabled,
		        COALESCE(s.api_key_platform_order, '[]'::jsonb), COALESCE(s.channel_status_group_order, '[]'::jsonb), s.default_smart_routing_enabled,
		        s.rebate_mode, s.invite_rebate_enabled, s.invite_rebate_rate_percent::double precision,
		        s.max_markup_ratio::double precision, s.commission_freeze_days,
		        s.daily_transfer_limit::double precision
		   FROM subsite_domains d
		   JOIN subsites s ON s.id = d.subsite_id
		  WHERE d.domain = $1`,
		normalizedDomain,
	).Scan(
		&t.ID, &t.OwnerUserID, &t.Status, &t.Domain, &t.DomainStatus,
		&t.DomainType, &t.WildcardBaseDomain,
		&t.SiteName, &t.SiteSubtitle, &t.LogoURL, &t.ContactURL, &t.FooterText,
		&t.ModelPlazaDescription, &showMain, &showSelfOpMonitor, &showRateChangeHints, &usageRankingPublic,
		&apiKeyPlatformOrderRaw, &channelStatusGroupOrderRaw, &t.DefaultSmartRoutingEnabled,
		&t.RebateMode, &t.InviteRebateEnabled, &inviteRate,
		&t.MaxMarkupRatio, &t.CommissionFreezeDays, &t.DailyTransferLimit,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteDomainNotFound
		}
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(t.DomainType), service.SubsiteDomainTypeWildcard) {
		allowedWildcard, wcErr := r.loadAllowedWildcardBaseDomains(ctx)
		if wcErr != nil {
			return nil, wcErr
		}
		if !isWildcardSubsiteDomainAllowed(t.Domain, t.DomainType, t.WildcardBaseDomain, allowedWildcard) {
			return nil, service.ErrSubsiteDomainNotFound
		}
	}
	t.ShowMainAnnouncements = &showMain
	t.ShowSelfOperatedMonitor = &showSelfOpMonitor
	t.ShowRateChangeHints = &showRateChangeHints
	t.UsageRankingPublicEnabled = &usageRankingPublic
	t.APIKeyPlatformOrder, t.ChannelStatusGroupOrder = unmarshalSubsiteDisplayPreferenceSlices(apiKeyPlatformOrderRaw, channelStatusGroupOrderRaw)
	if inviteRate.Valid {
		v := inviteRate.Float64
		t.InviteRebateRatePercent = &v
	}
	return &t, nil
}

func (r *subsiteRepository) UpdateDomainDNSVerified(ctx context.Context, domainID int64, verifiedAt time.Time, status string) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE subsite_domains
		    SET dns_verified_at = $1, status = $2, updated_at = NOW()
		  WHERE id = $3 AND status NOT IN ('disabled', 'revoked')`,
		verifiedAt, status, domainID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrSubsiteDomainNotVerified
	}
	return nil
}

func (r *subsiteRepository) UpdateDomainCertStatus(ctx context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time, status string) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE subsite_domains
		    SET cert_status = $1, cert_last_error = $2, cert_checked_at = $3, status = $4, updated_at = NOW()
		  WHERE id = $5`,
		certStatus, lastError, checkedAt, status, domainID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrSubsiteDomainNotFound
	}
	return nil
}

// ActivateDomainIfNotDisabled atomically activates a verified domain only when it has not been
// disabled or revoked by an administrator, preventing TOCTOU reactivation races (CWE-367).
func (r *subsiteRepository) ActivateDomainIfNotDisabled(ctx context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE subsite_domains
		    SET cert_status = $1, cert_last_error = $2, cert_checked_at = $3, status = 'active', updated_at = NOW()
		  WHERE id = $4 AND status NOT IN ('disabled', 'revoked')`,
		certStatus, lastError, checkedAt, domainID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var currentStatus string
		scanErr := r.db.QueryRowContext(ctx, `SELECT status FROM subsite_domains WHERE id = $1`, domainID).Scan(&currentStatus)
		if errors.Is(scanErr, sql.ErrNoRows) {
			return service.ErrSubsiteDomainNotFound
		}
		if scanErr != nil {
			return scanErr
		}
		return service.ErrSubsiteDomainNotVerified
	}
	return nil
}

func (r *subsiteRepository) UpdateDomainCertStatusIfActive(ctx context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE subsite_domains
		    SET cert_status = $1, cert_last_error = $2, cert_checked_at = $3, updated_at = NOW()
		  WHERE id = $4 AND status = 'active'`,
		certStatus, lastError, checkedAt, domainID,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (r *subsiteRepository) CountDomainsByStatus(ctx context.Context, status string) (int64, error) {
	if r == nil || r.db == nil {
		return 0, nil
	}
	var count int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subsite_domains WHERE status = $1`, strings.TrimSpace(status)).Scan(&count); err != nil {
		return 0, fmt.Errorf("count domains by status: %w", err)
	}
	return count, nil
}

func (r *subsiteRepository) UpdateDomainStatus(ctx context.Context, domainID int64, status string) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE subsite_domains SET status = $1, is_primary = CASE WHEN $1 IN ('disabled', 'revoked') THEN FALSE ELSE is_primary END, updated_at = NOW() WHERE id = $2`,
		status, domainID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrSubsiteDomainNotFound
	}
	return nil
}

func (r *subsiteRepository) SetPrimaryDomain(ctx context.Context, subsiteID, domainID int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Serialize concurrent primary-domain flips on the parent subsite row so
	// uq_subsite_domains_primary cannot suffer a transient unique violation.
	var lockedSubsiteID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM subsites WHERE id = $1 FOR UPDATE`, subsiteID).Scan(&lockedSubsiteID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrSubsiteNotFound
		}
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_domains SET is_primary = FALSE, updated_at = NOW() WHERE subsite_id = $1 AND is_primary = TRUE`,
		subsiteID,
	); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE subsite_domains SET is_primary = TRUE, updated_at = NOW() WHERE id = $1 AND subsite_id = $2`,
		domainID, subsiteID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrSubsiteDomainNotFound
	}
	return tx.Commit()
}

func (r *subsiteRepository) DeleteDomain(ctx context.Context, subsiteID, domainID int64) error {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM subsite_domains WHERE id = $1 AND subsite_id = $2`,
		domainID, subsiteID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrSubsiteDomainNotFound
	}
	return nil
}

// DeleteOwnerDomainAtomic atomically deletes a subsite domain only if its current status is
// neither disabled nor revoked, closing the TOCTOU window between status check and delete.
func (r *subsiteRepository) DeleteOwnerDomainAtomic(ctx context.Context, subsiteID, domainID int64) error {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM subsite_domains
		  WHERE id = $1 AND subsite_id = $2 AND status NOT IN ($3, $4)`,
		domainID, subsiteID, service.SubsiteDomainStatusDisabled, service.SubsiteDomainStatusRevoked,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var status string
	err = r.db.QueryRowContext(ctx,
		`SELECT status FROM subsite_domains WHERE id = $1 AND subsite_id = $2`,
		domainID, subsiteID,
	).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrSubsiteDomainNotFound
	}
	if err != nil {
		return err
	}
	if status == service.SubsiteDomainStatusDisabled || status == service.SubsiteDomainStatusRevoked {
		return service.ErrSubsiteDomainDisabledCannotDelete
	}
	return service.ErrSubsiteDomainNotFound
}

// --- L1 / L2 Pricing Configs (M3) ---

func marshalSubsiteDisabledModels(models []string) []byte {
	if len(models) == 0 {
		return []byte("[]")
	}
	raw, err := json.Marshal(models)
	if err != nil {
		return []byte("[]")
	}
	return raw
}

func unmarshalSubsiteDisabledModels(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var parsed []string
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed) == 0 {
		return nil
	}
	return parsed
}

func scanSubsiteGroupConfigRow(scanner interface{ Scan(...any) error }) (service.SubsiteGroupConfig, error) {
	var c service.SubsiteGroupConfig
	var allowImg sql.NullBool
	var imgRate sql.NullFloat64
	var disabledModelsRaw []byte
	if err := scanner.Scan(
		&c.ID, &c.SubsiteID, &c.GroupID, &c.Enabled,
		&c.DisplayName, &c.Description, &c.HideDescription,
		&c.RateMultiplier, &allowImg, &imgRate, &disabledModelsRaw, &c.CCSPreferredModel, &c.SortOrder,
		&c.CreatedAt, &c.UpdatedAt,
	); err != nil {
		return c, err
	}
	if allowImg.Valid {
		v := allowImg.Bool
		c.AllowImageGeneration = &v
	}
	if imgRate.Valid && imgRate.Float64 > 0 {
		v := imgRate.Float64
		c.ImageRateMultiplier = &v
	}
	c.DisabledModels = unmarshalSubsiteDisabledModels(disabledModelsRaw)
	return c, nil
}

func (r *subsiteRepository) UpsertGroupConfig(ctx context.Context, cfg *service.SubsiteGroupConfig) error {
	var (
		allowImage        sql.NullBool
		imageRate         sql.NullFloat64
		disabledModelsRaw []byte
	)
	if err := r.db.QueryRowContext(ctx,
		`INSERT INTO subsite_group_configs (subsite_id, group_id, enabled, display_name, description, hide_description, rate_multiplier, allow_image_generation, image_rate_multiplier, disabled_models, ccs_preferred_model, sort_order)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11, $12)
		 ON CONFLICT (subsite_id, group_id) DO UPDATE SET
		     enabled = EXCLUDED.enabled,
		     display_name = EXCLUDED.display_name,
		     description = EXCLUDED.description,
		     hide_description = EXCLUDED.hide_description,
		     rate_multiplier = EXCLUDED.rate_multiplier,
		     allow_image_generation = CASE WHEN $13::boolean THEN EXCLUDED.allow_image_generation ELSE subsite_group_configs.allow_image_generation END,
		     image_rate_multiplier = CASE WHEN $14::boolean THEN EXCLUDED.image_rate_multiplier ELSE subsite_group_configs.image_rate_multiplier END,
		     disabled_models = CASE WHEN $15::boolean THEN EXCLUDED.disabled_models ELSE subsite_group_configs.disabled_models END,
		     ccs_preferred_model = CASE WHEN $16::boolean THEN EXCLUDED.ccs_preferred_model ELSE subsite_group_configs.ccs_preferred_model END,
		     sort_order = EXCLUDED.sort_order,
		     updated_at = NOW()
		 RETURNING id, created_at, updated_at, allow_image_generation, image_rate_multiplier, disabled_models, ccs_preferred_model`,
		cfg.SubsiteID, cfg.GroupID, cfg.Enabled, cfg.DisplayName, cfg.Description, cfg.HideDescription, cfg.RateMultiplier, cfg.AllowImageGeneration, cfg.ImageRateMultiplier, marshalSubsiteDisabledModels(cfg.DisabledModels), cfg.CCSPreferredModel, cfg.SortOrder,
		cfg.AllowImageGenerationSet, cfg.ImageRateMultiplierSet, cfg.DisabledModelsSet, cfg.CCSPreferredModelSet,
	).Scan(&cfg.ID, &cfg.CreatedAt, &cfg.UpdatedAt, &allowImage, &imageRate, &disabledModelsRaw, &cfg.CCSPreferredModel); err != nil {
		return err
	}
	if allowImage.Valid {
		v := allowImage.Bool
		cfg.AllowImageGeneration = &v
	} else {
		cfg.AllowImageGeneration = nil
	}
	if imageRate.Valid {
		v := imageRate.Float64
		cfg.ImageRateMultiplier = &v
	} else {
		cfg.ImageRateMultiplier = nil
	}
	cfg.DisabledModels = unmarshalSubsiteDisabledModels(disabledModelsRaw)
	return nil
}

// UpsertGroupDisplay atomically updates only the specified display metadata fields
// (display_name, description, hide_description, ccs_preferred_model) on an existing
// subsite_group_configs row without touching enabled, rate_multiplier, allow_image_generation,
// image_rate_multiplier, disabled_models, sort_order, or unspecified display columns
// (or inserts a hidden floor-rate default row when absent).
func (r *subsiteRepository) UpsertGroupDisplay(ctx context.Context, subsiteID, groupID int64, patch service.SubsiteGroupDisplayPatch, defaultRateMultiplier float64) (*service.SubsiteGroupConfig, error) {
	setDisplayName := patch.DisplayName != nil
	displayName := ""
	if setDisplayName {
		displayName = *patch.DisplayName
	}
	setDescription := patch.Description != nil
	description := ""
	if setDescription {
		description = *patch.Description
	}
	setHideDescription := patch.HideDescription != nil
	hideDescription := false
	if setHideDescription {
		hideDescription = *patch.HideDescription
	}
	setCCSPreferredModel := patch.CCSPreferredModel != nil
	ccsPreferredModel := ""
	if setCCSPreferredModel {
		ccsPreferredModel = *patch.CCSPreferredModel
	}
	c, err := scanSubsiteGroupConfigRow(r.db.QueryRowContext(ctx,
		`INSERT INTO subsite_group_configs (subsite_id, group_id, enabled, display_name, description, hide_description, ccs_preferred_model, rate_multiplier, sort_order)
		 VALUES ($1, $2, FALSE, $3, $4, $5, $6, $7, 0)
		 ON CONFLICT (subsite_id, group_id) DO UPDATE SET
		     display_name = CASE WHEN $8 THEN EXCLUDED.display_name ELSE subsite_group_configs.display_name END,
		     description = CASE WHEN $9 THEN EXCLUDED.description ELSE subsite_group_configs.description END,
		     hide_description = CASE WHEN $10 THEN EXCLUDED.hide_description ELSE subsite_group_configs.hide_description END,
		     ccs_preferred_model = CASE WHEN $11 THEN EXCLUDED.ccs_preferred_model ELSE subsite_group_configs.ccs_preferred_model END,
		     updated_at = NOW()
		 RETURNING id, subsite_id, group_id, enabled, display_name, description, hide_description, rate_multiplier::double precision, allow_image_generation, image_rate_multiplier::double precision, disabled_models, ccs_preferred_model, sort_order, created_at, updated_at`,
		subsiteID, groupID, displayName, description, hideDescription, ccsPreferredModel, defaultRateMultiplier, setDisplayName, setDescription, setHideDescription, setCCSPreferredModel,
	))
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *subsiteRepository) BatchUpsertGroupConfigs(ctx context.Context, cfgs []*service.SubsiteGroupConfig) error {
	if len(cfgs) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO subsite_group_configs (subsite_id, group_id, enabled, display_name, description, hide_description, rate_multiplier, allow_image_generation, image_rate_multiplier, disabled_models, ccs_preferred_model, sort_order)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11, $12)
		 ON CONFLICT (subsite_id, group_id) DO UPDATE SET
		     enabled = EXCLUDED.enabled,
		     display_name = EXCLUDED.display_name,
		     description = EXCLUDED.description,
		     hide_description = EXCLUDED.hide_description,
		     rate_multiplier = EXCLUDED.rate_multiplier,
		     allow_image_generation = CASE WHEN $13::boolean THEN EXCLUDED.allow_image_generation ELSE subsite_group_configs.allow_image_generation END,
		     image_rate_multiplier = CASE WHEN $14::boolean THEN EXCLUDED.image_rate_multiplier ELSE subsite_group_configs.image_rate_multiplier END,
		     disabled_models = CASE WHEN $15::boolean THEN EXCLUDED.disabled_models ELSE subsite_group_configs.disabled_models END,
		     ccs_preferred_model = CASE WHEN $16::boolean THEN EXCLUDED.ccs_preferred_model ELSE subsite_group_configs.ccs_preferred_model END,
		     sort_order = EXCLUDED.sort_order,
		     updated_at = NOW()
		 RETURNING id, created_at, updated_at, allow_image_generation, image_rate_multiplier, disabled_models, ccs_preferred_model`,
	)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, cfg := range cfgs {
		var (
			allowImage        sql.NullBool
			imageRate         sql.NullFloat64
			disabledModelsRaw []byte
		)
		if err := stmt.QueryRowContext(ctx,
			cfg.SubsiteID, cfg.GroupID, cfg.Enabled, cfg.DisplayName, cfg.Description, cfg.HideDescription, cfg.RateMultiplier, cfg.AllowImageGeneration, cfg.ImageRateMultiplier, marshalSubsiteDisabledModels(cfg.DisabledModels), cfg.CCSPreferredModel, cfg.SortOrder,
			cfg.AllowImageGenerationSet, cfg.ImageRateMultiplierSet, cfg.DisabledModelsSet, cfg.CCSPreferredModelSet,
		).Scan(&cfg.ID, &cfg.CreatedAt, &cfg.UpdatedAt, &allowImage, &imageRate, &disabledModelsRaw, &cfg.CCSPreferredModel); err != nil {
			return err
		}
		if allowImage.Valid {
			v := allowImage.Bool
			cfg.AllowImageGeneration = &v
		} else {
			cfg.AllowImageGeneration = nil
		}
		if imageRate.Valid {
			v := imageRate.Float64
			cfg.ImageRateMultiplier = &v
		} else {
			cfg.ImageRateMultiplier = nil
		}
		cfg.DisabledModels = unmarshalSubsiteDisabledModels(disabledModelsRaw)
	}
	return tx.Commit()
}

// BatchUpsertGroupSortOrders atomically updates sort_order on existing subsite_group_configs rows
// (without touching enabled, pricing, display, image, or disabled_models fields) and inserts
// hidden floor-rate defaults for authorized unconfigured groups.
func (r *subsiteRepository) BatchUpsertGroupSortOrders(ctx context.Context, subsiteID int64, items []service.SubsiteGroupSortOrderUpsertItem) error {
	if r == nil || r.db == nil || subsiteID <= 0 || len(items) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO subsite_group_configs (subsite_id, group_id, enabled, display_name, description, hide_description, rate_multiplier, sort_order)
		 VALUES ($1, $2, FALSE, '', '', FALSE, $3, $4)
		 ON CONFLICT (subsite_id, group_id) DO UPDATE SET
		     sort_order = EXCLUDED.sort_order,
		     updated_at = NOW()`,
	)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, item := range items {
		if _, err := stmt.ExecContext(ctx, subsiteID, item.GroupID, item.DefaultRateMultiplier, item.SortOrder); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *subsiteRepository) InsertGroupConfigsIfAbsent(ctx context.Context, cfgs []*service.SubsiteGroupConfig) (int, error) {
	if r == nil || r.db == nil || len(cfgs) == 0 {
		return 0, nil
	}
	type pair struct {
		subsiteID int64
		groupID   int64
	}
	seen := make(map[pair]struct{}, len(cfgs))
	deduped := make([]*service.SubsiteGroupConfig, 0, len(cfgs))
	for _, cfg := range cfgs {
		if cfg == nil || cfg.SubsiteID <= 0 || cfg.GroupID <= 0 {
			continue
		}
		k := pair{subsiteID: cfg.SubsiteID, groupID: cfg.GroupID}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		deduped = append(deduped, cfg)
	}
	if len(deduped) == 0 {
		return 0, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	const batchSize = 200
	totalInserted := 0
	for start := 0; start < len(deduped); start += batchSize {
		end := start + batchSize
		if end > len(deduped) {
			end = len(deduped)
		}
		chunk := deduped[start:end]

		var sb strings.Builder
		_, _ = sb.WriteString(`INSERT INTO subsite_group_configs (subsite_id, group_id, enabled, display_name, description, rate_multiplier, sort_order) SELECT v.subsite_id, v.group_id, v.enabled, v.display_name, v.description, v.rate_multiplier, v.sort_order FROM (VALUES `)
		args := make([]any, 0, len(chunk)*7)
		for i, cfg := range chunk {
			if i > 0 {
				_, _ = sb.WriteString(", ")
			}
			base := i*7 + 1
			_, _ = fmt.Fprintf(&sb, "($%d::bigint, $%d::bigint, $%d::boolean, $%d::text, $%d::text, $%d::double precision, $%d::integer)",
				base, base+1, base+2, base+3, base+4, base+5, base+6)
			args = append(args,
				cfg.SubsiteID,
				cfg.GroupID,
				cfg.Enabled,
				cfg.DisplayName,
				cfg.Description,
				cfg.RateMultiplier,
				cfg.SortOrder,
			)
		}
		_, _ = sb.WriteString(`) AS v(subsite_id, group_id, enabled, display_name, description, rate_multiplier, sort_order) JOIN subsites s ON s.id = v.subsite_id AND s.status = 'active' AND s.group_auto_sync_rule @> '{"enabled": true}'::jsonb JOIN groups g ON g.id = v.group_id AND g.deleted_at IS NULL AND g.status = 'active' AND g.subsite_distributable = TRUE AND COALESCE(g.subscription_type, '') <> 'subscription' AND g.subsite_id IS NULL WHERE (NOT g.is_exclusive OR EXISTS (SELECT 1 FROM user_allowed_groups uag WHERE uag.user_id = s.owner_user_id AND uag.group_id = g.id)) ON CONFLICT (subsite_id, group_id) DO NOTHING`)

		res, execErr := tx.ExecContext(ctx, sb.String(), args...)
		if execErr != nil {
			return 0, execErr
		}
		if affected, affErr := res.RowsAffected(); affErr == nil && affected > 0 {
			totalInserted += int(affected)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return totalInserted, nil
}

func (r *subsiteRepository) GetGroupConfig(ctx context.Context, subsiteID, groupID int64) (*service.SubsiteGroupConfig, error) {
	c, err := scanSubsiteGroupConfigRow(r.db.QueryRowContext(ctx,
		`SELECT id, subsite_id, group_id, enabled, display_name, description, hide_description, rate_multiplier::double precision, allow_image_generation, image_rate_multiplier::double precision, disabled_models, ccs_preferred_model, sort_order, created_at, updated_at
		   FROM subsite_group_configs
		  WHERE subsite_id = $1 AND group_id = $2`,
		subsiteID, groupID,
	))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

func (r *subsiteRepository) listGroupConfigs(ctx context.Context, subsiteID int64, enabledOnly bool) ([]service.SubsiteGroupConfig, error) {
	query := `SELECT id, subsite_id, group_id, enabled, display_name, description, hide_description, rate_multiplier::double precision, allow_image_generation, image_rate_multiplier::double precision, disabled_models, ccs_preferred_model, sort_order, created_at, updated_at
	            FROM subsite_group_configs WHERE subsite_id = $1`
	if enabledOnly {
		query += ` AND enabled = TRUE`
	}
	query += ` ORDER BY sort_order ASC, group_id ASC`

	rows, err := r.db.QueryContext(ctx, query, subsiteID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteGroupConfig, 0)
	for rows.Next() {
		c, err := scanSubsiteGroupConfigRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) ListGroupConfigsBySubsiteID(ctx context.Context, subsiteID int64) ([]service.SubsiteGroupConfig, error) {
	return r.listGroupConfigs(ctx, subsiteID, false)
}

func (r *subsiteRepository) ListEnabledGroupConfigsBySubsiteID(ctx context.Context, subsiteID int64) ([]service.SubsiteGroupConfig, error) {
	return r.listGroupConfigs(ctx, subsiteID, true)
}

func (r *subsiteRepository) DeleteGroupConfig(ctx context.Context, subsiteID, groupID int64) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM subsite_group_configs WHERE subsite_id = $1 AND group_id = $2`,
		subsiteID, groupID,
	)
	return err
}

// ListSubsiteGroupToggleHistory returns recorded publish/hide transitions for one
// subsite, newest first. It reads strictly from subsite_group_toggle_history filtered
// by subsite_id and joins group/display metadata for labels.
func (r *subsiteRepository) ListSubsiteGroupToggleHistory(
	ctx context.Context,
	subsiteID int64,
	filter service.SubsiteGroupToggleHistoryFilter,
) ([]service.SubsiteGroupToggleHistoryEntry, *pagination.PaginationResult, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return []service.SubsiteGroupToggleHistoryEntry{}, &pagination.PaginationResult{}, nil
	}
	if filter.Page < 1 {
		filter.Page = 1
	} else if filter.Page > service.SubsiteGroupToggleHistoryMaxPage {
		filter.Page = service.SubsiteGroupToggleHistoryMaxPage
	}
	if filter.PageSize < 1 {
		filter.PageSize = pagination.DefaultPagination().PageSize
	} else if filter.PageSize > service.SubsiteGroupToggleHistoryMaxPageSize {
		filter.PageSize = service.SubsiteGroupToggleHistoryMaxPageSize
	}
	where := []string{"h.subsite_id = $1"}
	args := []any{subsiteID}
	switch strings.ToLower(strings.TrimSpace(filter.Action)) {
	case service.SubsiteGroupToggleActionListed:
		where = append(where, "h.new_enabled = TRUE")
	case service.SubsiteGroupToggleActionUnlisted:
		where = append(where, "h.new_enabled = FALSE")
	}
	search := strings.TrimSpace(filter.Search)
	if runes := []rune(search); len(runes) > service.SubsiteGroupToggleHistoryMaxSearchRunes {
		search = string(runes[:service.SubsiteGroupToggleHistoryMaxSearchRunes])
	}
	if search != "" {
		pattern := "%" + escapeSQLLike(search) + "%"
		args = append(args, pattern, search)
		patternArg := len(args) - 1
		searchArg := len(args)
		where = append(where, fmt.Sprintf(
			`(h.group_id::text = $%d OR COALESCE(g.name, '') ILIKE $%d ESCAPE '\' OR COALESCE(c.display_name, '') ILIKE $%d ESCAPE '\')`,
			searchArg, patternArg, patternArg,
		))
	}
	whereSQL := strings.Join(where, " AND ")
	fromJoin := `FROM subsite_group_toggle_history h
		LEFT JOIN groups g ON g.id = h.group_id
		LEFT JOIN subsite_group_configs c ON c.subsite_id = h.subsite_id AND c.group_id = h.group_id`

	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) `+fromJoin+` WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, nil, err
	}
	args = append(args, filter.Limit(), filter.Offset())
	rows, err := r.db.QueryContext(ctx, fmt.Sprintf(
		`SELECT h.id, h.subsite_id, h.group_id, COALESCE(g.name, ''), COALESCE(c.display_name, ''),
		        h.old_enabled, h.new_enabled, h.changed_at
		   %s WHERE %s ORDER BY h.changed_at DESC, h.id DESC LIMIT $%d OFFSET $%d`,
		fromJoin, whereSQL, len(args)-1, len(args),
	), args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteGroupToggleHistoryEntry, 0)
	for rows.Next() {
		var entry service.SubsiteGroupToggleHistoryEntry
		if err := rows.Scan(
			&entry.ID, &entry.SubsiteID, &entry.GroupID, &entry.GroupName, &entry.DisplayName,
			&entry.OldEnabled, &entry.NewEnabled, &entry.ChangedAt,
		); err != nil {
			return nil, nil, err
		}
		out = append(out, entry)
	}
	return out, paginationResultFromTotal(total, filter.PaginationParams), rows.Err()
}

// ListSubsiteGroupRateChangesSince returns recorded retail rate changes for one
// subsite's distributed groups with changed_at >= since, ordered by group, time
// and id. Reads strictly from subsite_group_rate_history filtered by subsite_id.
func (r *subsiteRepository) ListSubsiteGroupRateChangesSince(ctx context.Context, subsiteID int64, groupIDs []int64, since time.Time) ([]service.GroupRateChange, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || len(groupIDs) == 0 {
		return []service.GroupRateChange{}, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, group_id, old_rate::double precision, new_rate::double precision, changed_at
		FROM subsite_group_rate_history
		WHERE subsite_id = $1 AND group_id = ANY($2) AND changed_at >= $3
		ORDER BY group_id, changed_at, id
		LIMIT $4`, subsiteID, pq.Array(groupIDs), since.UTC(), groupRateHistoryRowCap)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.GroupRateChange, 0, len(groupIDs))
	for rows.Next() {
		var row service.GroupRateChange
		if err := rows.Scan(&row.ID, &row.GroupID, &row.OldRate, &row.NewRate, &row.ChangedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *subsiteRepository) UpsertUserGroupRate(ctx context.Context, rate *service.SubsiteUserGroupRate) error {
	return r.db.QueryRowContext(ctx,
		`INSERT INTO subsite_user_group_rates (subsite_id, user_id, group_id, rate_multiplier)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (subsite_id, user_id, group_id) DO UPDATE SET
		     rate_multiplier = EXCLUDED.rate_multiplier,
		     updated_at = NOW()
		 RETURNING id, created_at, updated_at`,
		rate.SubsiteID, rate.UserID, rate.GroupID, rate.RateMultiplier,
	).Scan(&rate.ID, &rate.CreatedAt, &rate.UpdatedAt)
}

func (r *subsiteRepository) GetUserGroupRate(ctx context.Context, subsiteID, userID, groupID int64) (*service.SubsiteUserGroupRate, error) {
	var rate service.SubsiteUserGroupRate
	err := r.db.QueryRowContext(ctx,
		`SELECT id, subsite_id, user_id, group_id, rate_multiplier::double precision, created_at, updated_at
		   FROM subsite_user_group_rates
		  WHERE subsite_id = $1 AND user_id = $2 AND group_id = $3`,
		subsiteID, userID, groupID,
	).Scan(&rate.ID, &rate.SubsiteID, &rate.UserID, &rate.GroupID, &rate.RateMultiplier, &rate.CreatedAt, &rate.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &rate, nil
}

func (r *subsiteRepository) ListUserGroupRatesBySubsiteID(ctx context.Context, subsiteID int64) ([]service.SubsiteUserGroupRate, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, subsite_id, user_id, group_id, rate_multiplier::double precision, created_at, updated_at
		   FROM subsite_user_group_rates WHERE subsite_id = $1 ORDER BY user_id ASC, group_id ASC`,
		subsiteID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUserGroupRate, 0)
	for rows.Next() {
		var rate service.SubsiteUserGroupRate
		if err := rows.Scan(&rate.ID, &rate.SubsiteID, &rate.UserID, &rate.GroupID, &rate.RateMultiplier, &rate.CreatedAt, &rate.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rate)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) ListUserGroupRatesBySubsiteAndUser(ctx context.Context, subsiteID, userID int64) ([]service.SubsiteUserGroupRate, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, subsite_id, user_id, group_id, rate_multiplier::double precision, created_at, updated_at
		   FROM subsite_user_group_rates WHERE subsite_id = $1 AND user_id = $2 ORDER BY group_id ASC`,
		subsiteID, userID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUserGroupRate, 0)
	for rows.Next() {
		var rate service.SubsiteUserGroupRate
		if err := rows.Scan(&rate.ID, &rate.SubsiteID, &rate.UserID, &rate.GroupID, &rate.RateMultiplier, &rate.CreatedAt, &rate.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rate)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) DeleteUserGroupRate(ctx context.Context, subsiteID, userID, groupID int64) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM subsite_user_group_rates WHERE subsite_id = $1 AND user_id = $2 AND group_id = $3`,
		subsiteID, userID, groupID,
	)
	return err
}

// --- Wallet & Commission Ledger (M3) ---

func (r *subsiteRepository) EnsureWallet(ctx context.Context, subsiteID int64) (*service.SubsiteWallet, error) {
	if _, err := r.db.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return nil, err
	}
	return r.GetWalletBySubsiteID(ctx, subsiteID)
}

func (r *subsiteRepository) GetWalletBySubsiteID(ctx context.Context, subsiteID int64) (*service.SubsiteWallet, error) {
	var w service.SubsiteWallet
	err := r.db.QueryRowContext(ctx,
		`SELECT w.subsite_id,
		        w.frozen_commission::double precision,
		        w.available_commission::double precision,
		        w.pending_withdrawal::double precision,
		        w.total_earned::double precision,
		        w.total_withdrawn::double precision,
		        COALESCE((
		            SELECT SUM(r.amount)
		              FROM subsite_withdrawal_requests r
		             WHERE r.subsite_id = $1
		               AND r.source_type = 'subsite'
		               AND r.status = 'paid'
		        ), 0)::double precision,
		        GREATEST(COALESCE((
		            SELECT SUM(
		                CASE
		                    WHEN l.source_type = 'invite_rebate_excess' THEN ABS(l.spread_amount)
		                    WHEN l.source_type = 'invite_rebate_reversal' THEN -ABS(l.spread_amount)
		                    ELSE 0
		                END
		            )
		              FROM subsite_commission_ledger l
		             WHERE l.subsite_id = $1
		               AND l.status = 'settled'
		               AND l.source_type IN ('invite_rebate_excess', 'invite_rebate_reversal')
		        ), 0), 0)::double precision,
		        w.debt_balance::double precision,
		        w.updated_at
		   FROM subsite_wallets w
		  WHERE w.subsite_id = $1`,
		subsiteID,
	).Scan(
		&w.SubsiteID,
		&w.FrozenCommission,
		&w.AvailableCommission,
		&w.PendingWithdrawal,
		&w.TotalEarned,
		&w.TotalWithdrawn,
		&w.PaidWithdrawn,
		&w.ClawbackDeducted,
		&w.DebtBalance,
		&w.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &service.SubsiteWallet{SubsiteID: subsiteID}, nil
		}
		return nil, err
	}
	return &w, nil
}

func (r *subsiteRepository) CreditFrozenCommissionAtomic(ctx context.Context, input service.SubsiteCommissionCreditInput) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("subsite repository unavailable")
	}
	if strings.TrimSpace(input.SourceRefID) == "" {
		return false, errors.New("source_ref_id is required")
	}
	billed := subsiteTrunc8(input.BilledAmount)
	platformCost := subsiteTrunc8(input.PlatformCost)
	spread := subsiteTrunc8(input.SpreadAmount)
	if spread.IsNegative() {
		spread = decimal.Zero
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	// Enforce subsite closure / active-status policy atomically inside the
	// credit transaction so neither initial credits nor delayed async retries
	// can write ledger/wallet/invalidation rows for a closed or inactive subsite.
	var subsiteStatus string
	if err := tx.QueryRowContext(ctx,
		`SELECT status FROM subsites WHERE id = $1 FOR SHARE`,
		input.SubsiteID,
	).Scan(&subsiteStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("load subsite status for commission credit: %w", err)
	}
	isConsumption := isConsumptionLedgerSourceType(input.SourceType)
	if subsiteStatus == service.SubsiteStatusClosed ||
		(isConsumption && subsiteStatus != service.SubsiteStatusActive) {
		return false, nil
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		input.SubsiteID,
	); err != nil {
		return false, err
	}

	now := r.now().UTC()
	occurredAt := input.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = now
	}
	status := service.SubsiteLedgerStatusFrozen
	var thawAt, thawedAt *time.Time
	if input.FreezeDays <= 0 {
		status = service.SubsiteLedgerStatusThawed
		thawAt = &now
		thawedAt = &now
	} else {
		t := now.Add(time.Duration(input.FreezeDays) * 24 * time.Hour)
		thawAt = &t
	}

	fundingScope := strings.TrimSpace(input.FundingScope)
	if fundingScope != service.SubsiteCommissionFundingScopeTeam {
		fundingScope = service.SubsiteCommissionFundingScopePersonal
	}

	var ledgerID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, group_id, order_id, funding_scope,
			billed_amount, platform_cost, spread_amount, status, thaw_at, thawed_at, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (source_type, source_ref_id) DO NOTHING
		RETURNING id`,
		input.SubsiteID, input.SourceType, input.SourceRefID, input.UserID, input.GroupID, input.OrderID, fundingScope,
		billed.StringFixed(8), platformCost.StringFixed(8), spread.StringFixed(8),
		status, thawAt, thawedAt, input.Note,
	).Scan(&ledgerID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("insert commission ledger: %w", err)
	}

	if spread.IsPositive() {
		var frozenRaw, availRaw, earnedRaw, debtRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT frozen_commission::text, available_commission::text, total_earned::text, debt_balance::text
			   FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
			input.SubsiteID,
		).Scan(&frozenRaw, &availRaw, &earnedRaw, &debtRaw); err != nil {
			return false, err
		}
		if isConsumption {
			reversed, revErr := hasPriorSubsiteRefundReversalTx(
				ctx, tx, input.SubsiteID, input.UserID, input.OrderID, fundingScope, input.SourceRefID, input.Note, occurredAt,
			)
			if revErr != nil {
				return false, fmt.Errorf("check prior refund reversal: %w", revErr)
			}
			if reversed {
				return false, nil
			}
		}
		frozen := subsiteParseDecimal(frozenRaw)
		avail := subsiteParseDecimal(availRaw)
		earned := subsiteParseDecimal(earnedRaw).Add(spread)
		debt := subsiteParseDecimal(debtRaw)

		if status == service.SubsiteLedgerStatusThawed {
			offset := decimal.Min(debt, spread)
			debt = debt.Sub(offset)
			avail = avail.Add(spread.Sub(offset))
		} else {
			frozen = frozen.Add(spread)
		}

		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_wallets
			    SET frozen_commission = $1, available_commission = $2, total_earned = $3, debt_balance = $4, updated_at = NOW()
			  WHERE subsite_id = $5`,
			subsiteTrunc8(frozen).StringFixed(8),
			subsiteTrunc8(avail).StringFixed(8),
			subsiteTrunc8(earned).StringFixed(8),
			subsiteTrunc8(debt).StringFixed(8),
			input.SubsiteID,
		); err != nil {
			return false, err
		}
	} else if isConsumption {
		reversed, revErr := hasPriorSubsiteRefundReversalTx(
			ctx, tx, input.SubsiteID, input.UserID, input.OrderID, fundingScope, input.SourceRefID, input.Note, occurredAt,
		)
		if revErr != nil {
			return false, fmt.Errorf("check prior refund reversal: %w", revErr)
		}
		if reversed {
			return false, nil
		}
	}

	if isConsumption {
		if err := recordSubsiteUsageRollupHourInvalidationTx(ctx, tx, input.SubsiteID, occurredAt); err != nil {
			return false, fmt.Errorf("record subsite usage rollup hour invalidation on commission credit: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func extractSubsiteTeamIDFromNote(note string) int64 {
	trimmed := strings.TrimSpace(note)
	if !strings.HasPrefix(trimmed, "team:") {
		return 0
	}
	rest := strings.TrimPrefix(trimmed, "team:")
	if idx := strings.IndexByte(rest, ';'); idx >= 0 {
		rest = rest[:idx]
	}
	id, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// hasPriorSubsiteRefundReversalTx reports whether a completed refund or
// commission reversal already supersedes a delayed consumption spread credit
// (direct ref/order reversal, user refund_reversal created at/after occurredAt,
// refunded personal order covering occurredAt even when prior spread was zero,
// or refunded team-funder order/reversal for team-scoped credits).
func hasPriorSubsiteRefundReversalTx(
	ctx context.Context,
	tx *sql.Tx,
	subsiteID int64,
	userID *int64,
	orderID *int64,
	fundingScope string,
	sourceRefID string,
	note string,
	occurredAt time.Time,
) (bool, error) {
	var userIDArg any
	if userID != nil && *userID > 0 {
		userIDArg = *userID
	}
	var orderIDArg any
	if orderID != nil && *orderID > 0 {
		orderIDArg = *orderID
	}
	var teamIDArg any
	if fundingScope == service.SubsiteCommissionFundingScopeTeam {
		if teamID := extractSubsiteTeamIDFromNote(note); teamID > 0 {
			teamIDArg = teamID
		}
	}
	var exists bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			  FROM subsite_commission_ledger
			 WHERE source_type = $1
			   AND source_ref_id = $2
		) OR (
			$11::bigint IS NOT NULL
			AND EXISTS (
				SELECT 1
				  FROM subsite_commission_ledger
				 WHERE subsite_id = $4
				   AND order_id = $11
				   AND status = $5
				   AND source_type = $1
			)
		) OR (
			$3::bigint IS NOT NULL
			AND EXISTS (
				SELECT 1
				  FROM subsite_commission_ledger
				 WHERE subsite_id = $4
				   AND user_id = $3
				   AND status = $5
				   AND source_type = $1
				   AND funding_scope = $6
				   AND created_at >= $7
			)
		) OR (
			$3::bigint IS NOT NULL
			AND $6 = $8
			AND EXISTS (
				SELECT 1
				  FROM payment_orders po
				 WHERE po.user_id = $3
				   AND po.status IN ($9, $10)
				   AND COALESCE(po.refund_at, po.updated_at) >= $7
				   AND po.created_at <= $7
			)
		) OR (
			$12::bigint IS NOT NULL
			AND EXISTS (
				SELECT 1
				  FROM team_wallet_ledger twl
				 WHERE twl.team_id = $12
				   AND twl.action = 'deposit'
				   AND twl.created_at <= $7
				   AND (
					EXISTS (
						SELECT 1
						  FROM subsite_commission_ledger rl
						 WHERE rl.subsite_id = $4
						   AND rl.user_id = twl.actor_user_id
						   AND rl.status = $5
						   AND rl.source_type = $1
						   AND rl.funding_scope = $6
						   AND rl.created_at >= $7
					)
					OR EXISTS (
						SELECT 1
						  FROM payment_orders po
						 WHERE po.user_id = twl.actor_user_id
						   AND po.status IN ($9, $10)
						   AND COALESCE(po.refund_at, po.updated_at) >= $7
						   AND po.created_at <= $7
					)
				   )
			)
		)
	`,
		service.SubsiteLedgerSourceRefundReversal,
		sourceRefID,
		userIDArg,
		subsiteID,
		service.SubsiteLedgerStatusReversed,
		fundingScope,
		occurredAt.UTC(),
		service.SubsiteCommissionFundingScopePersonal,
		service.OrderStatusRefunded,
		service.OrderStatusPartiallyRefunded,
		orderIDArg,
		teamIDArg,
	).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

func (r *subsiteRepository) ThawDueCommissionsAtomic(ctx context.Context, now time.Time, batchLimit int) (*service.SubsiteThawResult, error) {
	if batchLimit <= 0 {
		batchLimit = 200
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx,
		`SELECT id, subsite_id, spread_amount::text, reversed_amount::text
		   FROM subsite_commission_ledger
		  WHERE status = 'frozen' AND thaw_at IS NOT NULL AND thaw_at <= $1
		  ORDER BY thaw_at ASC, id ASC
		  LIMIT $2
		  FOR UPDATE SKIP LOCKED`,
		now.UTC(), batchLimit,
	)
	if err != nil {
		return nil, err
	}
	type dueRow struct {
		id        int64
		subsiteID int64
		thawAmt   decimal.Decimal
	}
	var due []dueRow
	for rows.Next() {
		var id, subsiteID int64
		var spreadRaw, revRaw string
		if err := rows.Scan(&id, &subsiteID, &spreadRaw, &revRaw); err != nil {
			_ = rows.Close()
			return nil, err
		}
		rem := subsiteParseDecimal(spreadRaw).Sub(subsiteParseDecimal(revRaw))
		if rem.IsNegative() {
			rem = decimal.Zero
		}
		due = append(due, dueRow{id: id, subsiteID: subsiteID, thawAmt: subsiteTrunc8(rem)})
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	res := &service.SubsiteThawResult{}
	if len(due) == 0 {
		return res, tx.Commit()
	}

	bySubsite := make(map[int64]decimal.Decimal)
	ids := make([]int64, 0, len(due))
	for _, item := range due {
		ids = append(ids, item.id)
		bySubsite[item.subsiteID] = bySubsite[item.subsiteID].Add(item.thawAmt)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_commission_ledger
		    SET status = 'thawed', thawed_at = $1
		  WHERE id = ANY($2)`,
		now.UTC(), pq.Array(ids),
	); err != nil {
		return nil, err
	}

	subsiteIDs := make([]int64, 0, len(bySubsite))
	for sid := range bySubsite {
		subsiteIDs = append(subsiteIDs, sid)
	}
	sort.Slice(subsiteIDs, func(i, j int) bool { return subsiteIDs[i] < subsiteIDs[j] })

	for _, sid := range subsiteIDs {
		amt := subsiteTrunc8(bySubsite[sid])
		var frozenRaw, availRaw, debtRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT frozen_commission::text, available_commission::text, debt_balance::text
			   FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
			sid,
		).Scan(&frozenRaw, &availRaw, &debtRaw); err != nil {
			return nil, err
		}
		frozen := subsiteParseDecimal(frozenRaw).Sub(amt)
		if frozen.IsNegative() {
			frozen = decimal.Zero
		}
		debt := subsiteParseDecimal(debtRaw)
		offset := decimal.Min(debt, amt)
		debt = debt.Sub(offset)
		avail := subsiteParseDecimal(availRaw).Add(amt.Sub(offset))
		// M-1: Also auto-offset any pre-existing available_commission against remaining debt_balance.
		if debt.IsPositive() && avail.IsPositive() {
			extraOffset := decimal.Min(debt, avail)
			debt = debt.Sub(extraOffset)
			avail = avail.Sub(extraOffset)
			offset = offset.Add(extraOffset)
		}

		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_wallets
			    SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW()
			  WHERE subsite_id = $4`,
			subsiteTrunc8(frozen).StringFixed(8),
			subsiteTrunc8(avail).StringFixed(8),
			subsiteTrunc8(debt).StringFixed(8),
			sid,
		); err != nil {
			return nil, err
		}
		res.ThawedAmount = res.ThawedAmount.Add(amt)
		res.DebtOffset = res.DebtOffset.Add(offset)
	}
	res.ThawedCount = len(due)

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return res, nil
}

// ThawDueCommissionsForSubsiteAtomic thaws matured frozen commission entries
// (both usage spread and unified affiliate rebates) for a single subsite on demand.
// Preserves global lock order: L3 subsite_commission_ledger(SKIP LOCKED) -> L4 subsite_wallets(FOR UPDATE).
func (r *subsiteRepository) ThawDueCommissionsForSubsiteAtomic(ctx context.Context, subsiteID int64, now time.Time, batchLimit int) (*service.SubsiteThawResult, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return &service.SubsiteThawResult{}, nil
	}
	if batchLimit <= 0 {
		batchLimit = 200
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx,
		`SELECT id, spread_amount::text, reversed_amount::text
		   FROM subsite_commission_ledger
		  WHERE subsite_id = $1 AND status = 'frozen' AND thaw_at IS NOT NULL AND thaw_at <= $2
		  ORDER BY thaw_at ASC, id ASC
		  LIMIT $3
		  FOR UPDATE SKIP LOCKED`,
		subsiteID, now.UTC(), batchLimit,
	)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0)
	totalAmt := decimal.Zero
	for rows.Next() {
		var id int64
		var spreadRaw, revRaw string
		if err := rows.Scan(&id, &spreadRaw, &revRaw); err != nil {
			_ = rows.Close()
			return nil, err
		}
		rem := subsiteParseDecimal(spreadRaw).Sub(subsiteParseDecimal(revRaw))
		if rem.IsNegative() {
			rem = decimal.Zero
		}
		ids = append(ids, id)
		totalAmt = totalAmt.Add(subsiteTrunc8(rem))
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	res := &service.SubsiteThawResult{}
	if len(ids) == 0 {
		return res, tx.Commit()
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_commission_ledger
		    SET status = 'thawed', thawed_at = $1
		  WHERE id = ANY($2)`,
		now.UTC(), pq.Array(ids),
	); err != nil {
		return nil, err
	}

	amt := subsiteTrunc8(totalAmt)
	var frozenRaw, availRaw, debtRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT frozen_commission::text, available_commission::text, debt_balance::text
		   FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
		subsiteID,
	).Scan(&frozenRaw, &availRaw, &debtRaw); err != nil {
		return nil, err
	}
	frozen := subsiteParseDecimal(frozenRaw).Sub(amt)
	if frozen.IsNegative() {
		frozen = decimal.Zero
	}
	debt := subsiteParseDecimal(debtRaw)
	offset := decimal.Min(debt, amt)
	debt = debt.Sub(offset)
	avail := subsiteParseDecimal(availRaw).Add(amt.Sub(offset))
	if debt.IsPositive() && avail.IsPositive() {
		extraOffset := decimal.Min(debt, avail)
		debt = debt.Sub(extraOffset)
		avail = avail.Sub(extraOffset)
		offset = offset.Add(extraOffset)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_wallets
		    SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW()
		  WHERE subsite_id = $4`,
		subsiteTrunc8(frozen).StringFixed(8),
		subsiteTrunc8(avail).StringFixed(8),
		subsiteTrunc8(debt).StringFixed(8),
		subsiteID,
	); err != nil {
		return nil, err
	}

	res.ThawedCount = len(ids)
	res.ThawedAmount = amt
	res.DebtOffset = offset
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return res, nil
}

func (r *subsiteRepository) ReverseCommissionForUserOrderAtomic(
	ctx context.Context,
	subsiteID, userID, orderID int64,
	maxReverse decimal.Decimal,
	since time.Time,
	refID, note string,
) (decimal.Decimal, error) {
	if strings.TrimSpace(refID) == "" {
		return decimal.Zero, errors.New("reversal ref_id is required")
	}
	maxReverse = subsiteTrunc8(maxReverse)
	if maxReverse.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return decimal.Zero, err
	}
	defer func() { _ = tx.Rollback() }()

	var orderIDArg any
	if orderID > 0 {
		orderIDArg = orderID
	}

	var reversalID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, order_id,
			spread_amount, reversed_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (source_type, source_ref_id) DO NOTHING
		RETURNING id`,
		subsiteID, service.SubsiteLedgerSourceRefundReversal, refID, userID, orderIDArg,
		maxReverse.Neg().StringFixed(8), maxReverse.StringFixed(8), service.SubsiteLedgerStatusReversed, note,
	).Scan(&reversalID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return decimal.Zero, nil
		}
		return decimal.Zero, err
	}

	// Lock frozen commission ledger rows in ascending ID order BEFORE locking subsite_wallets,
	// matching ThawDueCommissionsAtomic lock acquisition order (prevents AB-BA deadlocks).
	remaining := maxReverse
	var rows *sql.Rows
	if !since.IsZero() {
		rows, err = tx.QueryContext(ctx,
			`SELECT id, spread_amount::text, reversed_amount::text
			   FROM subsite_commission_ledger
			  WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'frozen' AND spread_amount > reversed_amount AND created_at >= $3
			  ORDER BY id ASC
			  FOR UPDATE`,
			subsiteID, userID, since.UTC(),
		)
	} else {
		rows, err = tx.QueryContext(ctx,
			`SELECT id, spread_amount::text, reversed_amount::text
			   FROM subsite_commission_ledger
			  WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'frozen' AND spread_amount > reversed_amount
			  ORDER BY id ASC
			  FOR UPDATE`,
			subsiteID, userID,
		)
	}
	if err != nil {
		return decimal.Zero, err
	}
	type frozenRow struct {
		id       int64
		spread   decimal.Decimal
		reversed decimal.Decimal
	}
	var toUpdate []frozenRow
	for rows.Next() {
		var id int64
		var sRaw, rRaw string
		if err := rows.Scan(&id, &sRaw, &rRaw); err != nil {
			_ = rows.Close()
			return decimal.Zero, err
		}
		toUpdate = append(toUpdate, frozenRow{
			id:       id,
			spread:   subsiteParseDecimal(sRaw),
			reversed: subsiteParseDecimal(rRaw),
		})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return decimal.Zero, err
	}
	_ = rows.Close()

	reversedFromFrozen := decimal.Zero
	for _, row := range toUpdate {
		if remaining.LessThanOrEqual(decimal.Zero) {
			break
		}
		availInRow := row.spread.Sub(row.reversed)
		if availInRow.LessThanOrEqual(decimal.Zero) {
			continue
		}
		take := decimal.Min(availInRow, remaining)
		newRev := subsiteTrunc8(row.reversed.Add(take))
		newStatus := service.SubsiteLedgerStatusFrozen
		if newRev.GreaterThanOrEqual(row.spread) {
			newStatus = service.SubsiteLedgerStatusReversed
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_commission_ledger SET reversed_amount = $1, status = $2 WHERE id = $3`,
			newRev.StringFixed(8), newStatus, row.id,
		); err != nil {
			return decimal.Zero, err
		}
		reversedFromFrozen = reversedFromFrozen.Add(take)
		remaining = remaining.Sub(take)
	}

	reversedFromThawed := decimal.Zero
	if remaining.IsPositive() {
		// Record reversed_amount on already-thawed rows in ascending ID order so
		// SumUserEarnedSpreadSince tracks exact remaining unreversed spread and
		// repeated/concurrent refunds after thaw never double-stack debt_balance.
		var thawedRows *sql.Rows
		var tErr error
		if !since.IsZero() {
			thawedRows, tErr = tx.QueryContext(ctx,
				`SELECT id, spread_amount::text, reversed_amount::text
				   FROM subsite_commission_ledger
				  WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'thawed' AND spread_amount > reversed_amount AND created_at >= $3
				  ORDER BY id ASC
				  FOR UPDATE`,
				subsiteID, userID, since.UTC(),
			)
		} else {
			thawedRows, tErr = tx.QueryContext(ctx,
				`SELECT id, spread_amount::text, reversed_amount::text
				   FROM subsite_commission_ledger
				  WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'thawed' AND spread_amount > reversed_amount
				  ORDER BY id ASC
				  FOR UPDATE`,
				subsiteID, userID,
			)
		}
		if tErr != nil {
			return decimal.Zero, tErr
		}
		var thawedToUpdate []frozenRow
		for thawedRows.Next() {
			var id int64
			var sRaw, rRaw string
			if scanErr := thawedRows.Scan(&id, &sRaw, &rRaw); scanErr != nil {
				_ = thawedRows.Close()
				return decimal.Zero, scanErr
			}
			thawedToUpdate = append(thawedToUpdate, frozenRow{
				id:       id,
				spread:   subsiteParseDecimal(sRaw),
				reversed: subsiteParseDecimal(rRaw),
			})
		}
		if rErr := thawedRows.Err(); rErr != nil {
			_ = thawedRows.Close()
			return decimal.Zero, rErr
		}
		_ = thawedRows.Close()

		for _, row := range thawedToUpdate {
			if remaining.LessThanOrEqual(decimal.Zero) {
				break
			}
			availInRow := row.spread.Sub(row.reversed)
			if availInRow.LessThanOrEqual(decimal.Zero) {
				continue
			}
			take := decimal.Min(availInRow, remaining)
			newRev := subsiteTrunc8(row.reversed.Add(take))
			if _, uErr := tx.ExecContext(ctx,
				`UPDATE subsite_commission_ledger SET reversed_amount = $1 WHERE id = $2`,
				newRev.StringFixed(8), row.id,
			); uErr != nil {
				return decimal.Zero, uErr
			}
			reversedFromThawed = reversedFromThawed.Add(take)
			remaining = remaining.Sub(take)
		}
	}

	// Under the transaction lock, bound the total reversal strictly to the actual
	// remaining unreversed spread on the locked frozen + thawed ledger rows so
	// concurrent refunds across different orders can never double-charge debt_balance.
	reversedFromFrozen = subsiteTrunc8(reversedFromFrozen)
	reversedFromThawed = subsiteTrunc8(reversedFromThawed)
	totalReversed := subsiteTrunc8(reversedFromFrozen.Add(reversedFromThawed))
	if !totalReversed.Equal(maxReverse) {
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_commission_ledger SET spread_amount = $1, reversed_amount = $2 WHERE id = $3`,
			totalReversed.Neg().StringFixed(8), totalReversed.StringFixed(8), reversalID,
		); err != nil {
			return decimal.Zero, err
		}
	}
	if totalReversed.LessThanOrEqual(decimal.Zero) {
		if err := tx.Commit(); err != nil {
			return decimal.Zero, err
		}
		return decimal.Zero, nil
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return decimal.Zero, err
	}

	var frozenRaw, availRaw, debtRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
		subsiteID,
	).Scan(&frozenRaw, &availRaw, &debtRaw); err != nil {
		return decimal.Zero, err
	}

	// Only deduct the amount actually reversed from this user's frozen ledger entries;
	// deducting unrelated users' frozen_commission would desync wallet vs ledger and
	// allow subsequent ThawDueCommissionsAtomic runs to over-credit available_commission.
	// M-1: Offset reversed thawed commission against available_commission first before
	// adding any remaining shortfall to debt_balance, preventing owners from getting trapped
	// with simultaneous positive available_commission and debt_balance.
	frozen := subsiteParseDecimal(frozenRaw)
	deductFrozen := decimal.Min(frozen, reversedFromFrozen)
	frozen = frozen.Sub(deductFrozen)

	avail := subsiteParseDecimal(availRaw)
	availOffset := decimal.Min(avail, reversedFromThawed)
	avail = avail.Sub(availOffset)
	debt := subsiteParseDecimal(debtRaw).Add(reversedFromThawed.Sub(availOffset))
	if avail.GreaterThan(decimal.Zero) && debt.GreaterThan(decimal.Zero) {
		settle := decimal.Min(avail, debt)
		avail = avail.Sub(settle)
		debt = debt.Sub(settle)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`,
		subsiteTrunc8(frozen).StringFixed(8), subsiteTrunc8(avail).StringFixed(8), subsiteTrunc8(debt).StringFixed(8), subsiteID,
	); err != nil {
		return decimal.Zero, err
	}

	if err := tx.Commit(); err != nil {
		return decimal.Zero, err
	}
	return totalReversed, nil
}

// HasRefundCommissionReversal reports whether a commission reversal ledger row
// for refID (personal or team-injected) has already been persisted so refund
// replays can retry post-reversal owner rebate reconciliation even when the
// idempotent reversal step itself returns 0.
func (r *subsiteRepository) HasRefundCommissionReversal(ctx context.Context, subsiteID int64, refID string) (bool, error) {
	trimmed := strings.TrimSpace(refID)
	if subsiteID <= 0 || trimmed == "" {
		return false, nil
	}
	var exists bool
	err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS (
			SELECT 1
			FROM subsite_commission_ledger
			WHERE subsite_id = $1
			  AND source_type = $2
			  AND source_ref_id IN ($3, $4)
		)`,
		subsiteID, service.SubsiteLedgerSourceRefundReversal, trimmed, trimmed+":team",
	).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

// ReverseCommissionForUserOrderByCumulativeRatioAtomic computes the reversal target
// under the same FOR UPDATE ledger lock that debits the rows, using the order's
// cumulative refunded ratio plus previously reversed spread for this order so
// overlapping concurrent refunds reverse the exact same cumulative share as
// sequential refunds.
func (r *subsiteRepository) ReverseCommissionForUserOrderByCumulativeRatioAtomic(
	ctx context.Context,
	subsiteID, userID, orderID int64,
	cumulativeRatio decimal.Decimal,
	refundCap decimal.Decimal,
	since time.Time,
	refID, note string,
) (decimal.Decimal, error) {
	if strings.TrimSpace(refID) == "" {
		return decimal.Zero, errors.New("reversal ref_id is required")
	}
	cumulativeRatio = subsiteTrunc8(cumulativeRatio)
	refundCap = subsiteTrunc8(refundCap)
	if cumulativeRatio.LessThanOrEqual(decimal.Zero) || refundCap.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}
	if cumulativeRatio.GreaterThan(decimal.NewFromInt(1)) {
		cumulativeRatio = decimal.NewFromInt(1)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return decimal.Zero, err
	}
	defer func() { _ = tx.Rollback() }()

	// Fast idempotency check before locking ledger rows.
	var exists int
	err = tx.QueryRowContext(ctx,
		`SELECT 1 FROM subsite_commission_ledger WHERE source_type = $1 AND source_ref_id = $2`,
		service.SubsiteLedgerSourceRefundReversal, refID,
	).Scan(&exists)
	if err == nil {
		return decimal.Zero, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return decimal.Zero, err
	}

	// Lock all eligible spread rows in ascending ID order BEFORE reading prior
	// reversals or locking subsite_wallets (matches ThawDueCommissionsAtomic lock order).
	var rows *sql.Rows
	if !since.IsZero() {
		rows, err = tx.QueryContext(ctx,
			`SELECT id, status, spread_amount::text, reversed_amount::text
			   FROM subsite_commission_ledger
			  WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND spread_amount > 0 AND status IN ('frozen', 'thawed') AND spread_amount > reversed_amount AND created_at >= $3
			  ORDER BY id ASC
			  FOR UPDATE`,
			subsiteID, userID, since.UTC(),
		)
	} else {
		rows, err = tx.QueryContext(ctx,
			`SELECT id, status, spread_amount::text, reversed_amount::text
			   FROM subsite_commission_ledger
			  WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND spread_amount > 0 AND status IN ('frozen', 'thawed') AND spread_amount > reversed_amount
			  ORDER BY id ASC
			  FOR UPDATE`,
			subsiteID, userID,
		)
	}
	if err != nil {
		return decimal.Zero, err
	}
	type lockedSpreadRow struct {
		id       int64
		status   string
		spread   decimal.Decimal
		reversed decimal.Decimal
	}
	var frozenList, thawedList []lockedSpreadRow
	unreversedSpread := decimal.Zero
	for rows.Next() {
		var row lockedSpreadRow
		var sRaw, rRaw string
		if err := rows.Scan(&row.id, &row.status, &sRaw, &rRaw); err != nil {
			_ = rows.Close()
			return decimal.Zero, err
		}
		row.spread = subsiteParseDecimal(sRaw)
		row.reversed = subsiteParseDecimal(rRaw)
		avail := row.spread.Sub(row.reversed)
		if avail.LessThanOrEqual(decimal.Zero) {
			continue
		}
		unreversedSpread = unreversedSpread.Add(avail)
		if row.status == service.SubsiteLedgerStatusFrozen {
			frozenList = append(frozenList, row)
		} else {
			thawedList = append(thawedList, row)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return decimal.Zero, err
	}
	_ = rows.Close()

	if unreversedSpread.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}

	alreadyReversedForOrder := decimal.Zero
	if orderID > 0 {
		var priorRevRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(reversed_amount), 0)::text
			   FROM subsite_commission_ledger
			  WHERE subsite_id = $1 AND user_id = $2 AND order_id = $3 AND source_type = $4 AND funding_scope = 'personal'`,
			subsiteID, userID, orderID, service.SubsiteLedgerSourceRefundReversal,
		).Scan(&priorRevRaw); err != nil {
			return decimal.Zero, err
		}
		alreadyReversedForOrder = subsiteTrunc8(subsiteParseDecimal(priorRevRaw))
	}

	originalBase := unreversedSpread.Add(alreadyReversedForOrder)
	targetCumulative := subsiteTrunc8(originalBase.Mul(cumulativeRatio))
	delta := subsiteTrunc8(targetCumulative.Sub(alreadyReversedForOrder))
	delta = decimal.Min(delta, refundCap)
	delta = decimal.Min(delta, unreversedSpread)
	delta = subsiteTrunc8(delta)
	if delta.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}

	var orderIDArg any
	if orderID > 0 {
		orderIDArg = orderID
	}
	var reversalID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, order_id,
			spread_amount, reversed_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (source_type, source_ref_id) DO NOTHING
		RETURNING id`,
		subsiteID, service.SubsiteLedgerSourceRefundReversal, refID, userID, orderIDArg,
		delta.Neg().StringFixed(8), delta.StringFixed(8), service.SubsiteLedgerStatusReversed, note,
	).Scan(&reversalID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return decimal.Zero, nil
		}
		return decimal.Zero, err
	}

	remaining := delta
	reversedFromFrozen := decimal.Zero
	for _, row := range frozenList {
		if remaining.LessThanOrEqual(decimal.Zero) {
			break
		}
		avail := row.spread.Sub(row.reversed)
		take := decimal.Min(avail, remaining)
		newRev := subsiteTrunc8(row.reversed.Add(take))
		newStatus := service.SubsiteLedgerStatusFrozen
		if newRev.GreaterThanOrEqual(row.spread) {
			newStatus = service.SubsiteLedgerStatusReversed
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_commission_ledger SET reversed_amount = $1, status = $2 WHERE id = $3`,
			newRev.StringFixed(8), newStatus, row.id,
		); err != nil {
			return decimal.Zero, err
		}
		reversedFromFrozen = reversedFromFrozen.Add(take)
		remaining = remaining.Sub(take)
	}

	reversedFromThawed := decimal.Zero
	for _, row := range thawedList {
		if remaining.LessThanOrEqual(decimal.Zero) {
			break
		}
		avail := row.spread.Sub(row.reversed)
		take := decimal.Min(avail, remaining)
		newRev := subsiteTrunc8(row.reversed.Add(take))
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_commission_ledger SET reversed_amount = $1 WHERE id = $2`,
			newRev.StringFixed(8), row.id,
		); err != nil {
			return decimal.Zero, err
		}
		reversedFromThawed = reversedFromThawed.Add(take)
		remaining = remaining.Sub(take)
	}

	totalReversed := subsiteTrunc8(reversedFromFrozen.Add(reversedFromThawed))
	if totalReversed.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return decimal.Zero, err
	}

	var frozenRaw, availRaw, debtRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
		subsiteID,
	).Scan(&frozenRaw, &availRaw, &debtRaw); err != nil {
		return decimal.Zero, err
	}

	frozen := subsiteParseDecimal(frozenRaw)
	deductFrozen := decimal.Min(frozen, reversedFromFrozen)
	frozen = frozen.Sub(deductFrozen)

	avail := subsiteParseDecimal(availRaw)
	availOffset := decimal.Min(avail, reversedFromThawed)
	avail = avail.Sub(availOffset)
	debt := subsiteParseDecimal(debtRaw).Add(reversedFromThawed.Sub(availOffset))
	if avail.GreaterThan(decimal.Zero) && debt.GreaterThan(decimal.Zero) {
		settle := decimal.Min(avail, debt)
		avail = avail.Sub(settle)
		debt = debt.Sub(settle)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`,
		subsiteTrunc8(frozen).StringFixed(8), subsiteTrunc8(avail).StringFixed(8), subsiteTrunc8(debt).StringFixed(8), subsiteID,
	); err != nil {
		return decimal.Zero, err
	}

	if err := tx.Commit(); err != nil {
		return decimal.Zero, err
	}
	return totalReversed, nil
}

type teamInjectionCutoff struct {
	teamID     int64
	earliestAt time.Time
}

func queryUserTeamInjectionsInSubsite(
	ctx context.Context,
	q interface {
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	},
	subsiteID, userID int64,
	since time.Time,
) ([]teamInjectionCutoff, decimal.Decimal, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if !since.IsZero() {
		rows, err = q.QueryContext(ctx,
			`SELECT l.team_id,
			        COALESCE(SUM(l.amount), 0)::text AS net_injected,
			        MIN(CASE WHEN l.action = 'deposit' THEN l.created_at END) AS earliest_deposit
			   FROM team_wallet_ledger l
			   INNER JOIN teams t ON t.id = l.team_id
			  WHERE l.actor_user_id = $1
			    AND l.action IN ('deposit', 'withdraw')
			    AND t.subsite_id = $2
			    AND l.created_at >= $3
			  GROUP BY l.team_id
			 HAVING COALESCE(SUM(l.amount), 0) > 0
			  ORDER BY l.team_id ASC`,
			userID, subsiteID, since.UTC(),
		)
	} else {
		rows, err = q.QueryContext(ctx,
			`SELECT l.team_id,
			        COALESCE(SUM(l.amount), 0)::text AS net_injected,
			        MIN(CASE WHEN l.action = 'deposit' THEN l.created_at END) AS earliest_deposit
			   FROM team_wallet_ledger l
			   INNER JOIN teams t ON t.id = l.team_id
			  WHERE l.actor_user_id = $1
			    AND l.action IN ('deposit', 'withdraw')
			    AND t.subsite_id = $2
			  GROUP BY l.team_id
			 HAVING COALESCE(SUM(l.amount), 0) > 0
			  ORDER BY l.team_id ASC`,
			userID, subsiteID,
		)
	}
	if err != nil {
		return nil, decimal.Zero, err
	}
	defer func() { _ = rows.Close() }()

	var (
		cutoffs  []teamInjectionCutoff
		totalNet = decimal.Zero
	)
	for rows.Next() {
		var (
			teamID      int64
			netRaw      string
			earliestCol sql.NullTime
		)
		if scanErr := rows.Scan(&teamID, &netRaw, &earliestCol); scanErr != nil {
			return nil, decimal.Zero, scanErr
		}
		netDec := subsiteTrunc8(subsiteParseDecimal(netRaw))
		if teamID <= 0 || !netDec.IsPositive() {
			continue
		}
		cutoff := time.Time{}
		if earliestCol.Valid {
			cutoff = earliestCol.Time.UTC()
		}
		if !since.IsZero() && (cutoff.IsZero() || cutoff.Before(since.UTC())) {
			cutoff = since.UTC()
		}
		cutoffs = append(cutoffs, teamInjectionCutoff{
			teamID:     teamID,
			earliestAt: cutoff,
		})
		totalNet = totalNet.Add(netDec)
	}
	if rErr := rows.Err(); rErr != nil {
		return nil, decimal.Zero, rErr
	}
	return cutoffs, subsiteTrunc8(totalNet), nil
}

// ReverseTeamInjectedCommissionForUserOrderAtomic traces personal funds injected
// by userID into teams belonging to subsiteID via team_wallet_ledger and reverses
// matching funding_scope = 'team' spread commissions on personal refund/revocation,
// strictly bounded by per-team deposit cutoffs, combined personal+team refund cap,
// and total net injected principal across all orders.
func (r *subsiteRepository) ReverseTeamInjectedCommissionForUserOrderAtomic(
	ctx context.Context,
	subsiteID, userID, orderID int64,
	ratio decimal.Decimal,
	refundCap decimal.Decimal,
	since time.Time,
	refID, note string,
	cumulative bool,
) (decimal.Decimal, error) {
	if strings.TrimSpace(refID) == "" {
		return decimal.Zero, errors.New("reversal ref_id is required")
	}
	if r == nil || r.db == nil || subsiteID <= 0 || userID <= 0 {
		return decimal.Zero, nil
	}
	ratio = subsiteTrunc8(ratio)
	refundCap = subsiteTrunc8(refundCap)
	if ratio.LessThanOrEqual(decimal.Zero) || refundCap.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}
	if ratio.GreaterThan(decimal.NewFromInt(1)) {
		ratio = decimal.NewFromInt(1)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return decimal.Zero, err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	err = tx.QueryRowContext(ctx,
		`SELECT 1 FROM subsite_commission_ledger WHERE source_type = $1 AND source_ref_id = $2`,
		service.SubsiteLedgerSourceRefundReversal, refID,
	).Scan(&exists)
	if err == nil {
		return decimal.Zero, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return decimal.Zero, err
	}

	// Subtract any already-persisted personal reversal for the same refund event so
	// replays and partial-failure retries cannot exceed refundCap across personal+team.
	effectiveRefundCap := refundCap
	if baseRefID := strings.TrimSuffix(refID, ":team"); baseRefID != "" && baseRefID != refID {
		var persistedPersonalRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(reversed_amount), 0)::text
			   FROM subsite_commission_ledger
			  WHERE source_type = $1 AND source_ref_id = $2`,
			service.SubsiteLedgerSourceRefundReversal, baseRefID,
		).Scan(&persistedPersonalRaw); err != nil {
			return decimal.Zero, err
		}
		persistedPersonal := subsiteTrunc8(subsiteParseDecimal(persistedPersonalRaw))
		effectiveRefundCap = subsiteTrunc8(refundCap.Sub(persistedPersonal))
		if effectiveRefundCap.LessThanOrEqual(decimal.Zero) {
			return decimal.Zero, nil
		}
	}

	cutoffs, totalNetInjected, err := queryUserTeamInjectionsInSubsite(ctx, tx, subsiteID, userID, since)
	if err != nil {
		return decimal.Zero, err
	}
	if len(cutoffs) == 0 || !totalNetInjected.IsPositive() {
		return decimal.Zero, nil
	}

	teamIDs := make([]int64, len(cutoffs))
	teamCutoffs := make([]time.Time, len(cutoffs))
	for i, c := range cutoffs {
		teamIDs[i] = c.teamID
		teamCutoffs[i] = c.earliestAt.UTC()
	}

	// Lock matching team-funded ledger rows in ascending ID order BEFORE locking
	// subsite_wallets (matches ThawDueCommissionsAtomic lock order).
	// Per-team cutoffs prevent a deposit into team A from pulling in older usage
	// from team B; matching the structured note tag `team:<id>` removes dependence
	// on usage_logs visibility while keeping usage_logs fallback for legacy rows.
	rows, err := tx.QueryContext(ctx,
		`SELECT l.id, l.status, l.spread_amount::text, l.reversed_amount::text
		   FROM subsite_commission_ledger l
		  WHERE l.subsite_id = $1
		    AND l.funding_scope = 'team'
		    AND l.spread_amount > 0
		    AND l.status IN ('frozen', 'thawed')
		    AND l.spread_amount > l.reversed_amount
		    AND EXISTS (
		        SELECT 1
		          FROM unnest($2::bigint[], $3::timestamptz[]) AS ti(team_id, cutoff)
		         WHERE l.created_at >= ti.cutoff
		           AND (
		               l.note = ('team:' || ti.team_id::text)
		               OR l.note LIKE ('team:' || ti.team_id::text || ';%')
		               OR EXISTS (
		                   SELECT 1 FROM usage_logs ul
		                    WHERE ul.team_id = ti.team_id
		                      AND ul.created_at >= ti.cutoff
		                      AND ul.request_id = l.source_ref_id
		               )
		           )
		    )
		  ORDER BY l.id ASC
		  FOR UPDATE`,
		subsiteID, pq.Array(teamIDs), pq.Array(teamCutoffs),
	)
	if err != nil {
		return decimal.Zero, err
	}
	type lockedTeamSpreadRow struct {
		id       int64
		status   string
		spread   decimal.Decimal
		reversed decimal.Decimal
	}
	var frozenList, thawedList []lockedTeamSpreadRow
	unreversedSpread := decimal.Zero
	for rows.Next() {
		var row lockedTeamSpreadRow
		var sRaw, rRaw string
		if scanErr := rows.Scan(&row.id, &row.status, &sRaw, &rRaw); scanErr != nil {
			_ = rows.Close()
			return decimal.Zero, scanErr
		}
		row.spread = subsiteParseDecimal(sRaw)
		row.reversed = subsiteParseDecimal(rRaw)
		avail := row.spread.Sub(row.reversed)
		if avail.LessThanOrEqual(decimal.Zero) {
			continue
		}
		unreversedSpread = unreversedSpread.Add(avail)
		if row.status == service.SubsiteLedgerStatusFrozen {
			frozenList = append(frozenList, row)
		} else {
			thawedList = append(thawedList, row)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return decimal.Zero, rErr
	}
	_ = rows.Close()

	if unreversedSpread.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}

	// Match the exact `since` deposit scope used by queryUserTeamInjectionsInSubsite
	// so prior reversals from older orders/deposits before `since` cannot zero out
	// principal injected for a later order, while overlapping earlier orders sharing
	// the same deposit window still share one combined net-injected principal cap.
	var priorTotalRaw, priorOrderRaw string
	if !since.IsZero() {
		err = tx.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(CASE WHEN created_at >= $5 THEN reversed_amount ELSE 0 END), 0)::text,
			        COALESCE(SUM(CASE WHEN $4 > 0 AND order_id = $4 THEN reversed_amount ELSE 0 END), 0)::text
			   FROM subsite_commission_ledger
			  WHERE subsite_id = $1 AND user_id = $2 AND source_type = $3 AND funding_scope = 'team'`,
			subsiteID, userID, service.SubsiteLedgerSourceRefundReversal, orderID, since.UTC(),
		).Scan(&priorTotalRaw, &priorOrderRaw)
	} else {
		err = tx.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(reversed_amount), 0)::text,
			        COALESCE(SUM(CASE WHEN $4 > 0 AND order_id = $4 THEN reversed_amount ELSE 0 END), 0)::text
			   FROM subsite_commission_ledger
			  WHERE subsite_id = $1 AND user_id = $2 AND source_type = $3 AND funding_scope = 'team'`,
			subsiteID, userID, service.SubsiteLedgerSourceRefundReversal, orderID,
		).Scan(&priorTotalRaw, &priorOrderRaw)
	}
	if err != nil {
		return decimal.Zero, err
	}
	alreadyReversedTotal := subsiteTrunc8(subsiteParseDecimal(priorTotalRaw))
	alreadyReversedForOrder := subsiteTrunc8(subsiteParseDecimal(priorOrderRaw))
	remainingPrincipal := subsiteTrunc8(totalNetInjected.Sub(alreadyReversedTotal))
	if remainingPrincipal.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}

	var delta decimal.Decimal
	if cumulative {
		originalBase := unreversedSpread.Add(alreadyReversedForOrder)
		targetCumulative := subsiteTrunc8(originalBase.Mul(ratio))
		delta = subsiteTrunc8(targetCumulative.Sub(alreadyReversedForOrder))
		injectionCap := subsiteTrunc8(totalNetInjected.Mul(ratio)).Sub(alreadyReversedForOrder)
		delta = decimal.Min(delta, injectionCap)
	} else {
		proportional := subsiteTrunc8(unreversedSpread.Mul(ratio))
		injectionCap := subsiteTrunc8(totalNetInjected.Mul(ratio))
		delta = decimal.Min(proportional, injectionCap)
	}
	delta = decimal.Min(delta, remainingPrincipal)
	delta = decimal.Min(delta, effectiveRefundCap)
	delta = decimal.Min(delta, unreversedSpread)
	delta = subsiteTrunc8(delta)
	if delta.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}

	var orderIDArg any
	if orderID > 0 {
		orderIDArg = orderID
	}
	var reversalID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, order_id,
			funding_scope, spread_amount, reversed_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (source_type, source_ref_id) DO NOTHING
		RETURNING id`,
		subsiteID, service.SubsiteLedgerSourceRefundReversal, refID, userID, orderIDArg,
		service.SubsiteCommissionFundingScopeTeam, delta.Neg().StringFixed(8), delta.StringFixed(8),
		service.SubsiteLedgerStatusReversed, note,
	).Scan(&reversalID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return decimal.Zero, nil
		}
		return decimal.Zero, err
	}

	remaining := delta
	reversedFromFrozen := decimal.Zero
	for _, row := range frozenList {
		if remaining.LessThanOrEqual(decimal.Zero) {
			break
		}
		avail := row.spread.Sub(row.reversed)
		take := decimal.Min(avail, remaining)
		newRev := subsiteTrunc8(row.reversed.Add(take))
		newStatus := service.SubsiteLedgerStatusFrozen
		if newRev.GreaterThanOrEqual(row.spread) {
			newStatus = service.SubsiteLedgerStatusReversed
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_commission_ledger SET reversed_amount = $1, status = $2 WHERE id = $3`,
			newRev.StringFixed(8), newStatus, row.id,
		); err != nil {
			return decimal.Zero, err
		}
		reversedFromFrozen = reversedFromFrozen.Add(take)
		remaining = remaining.Sub(take)
	}

	reversedFromThawed := decimal.Zero
	for _, row := range thawedList {
		if remaining.LessThanOrEqual(decimal.Zero) {
			break
		}
		avail := row.spread.Sub(row.reversed)
		take := decimal.Min(avail, remaining)
		newRev := subsiteTrunc8(row.reversed.Add(take))
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_commission_ledger SET reversed_amount = $1 WHERE id = $2`,
			newRev.StringFixed(8), row.id,
		); err != nil {
			return decimal.Zero, err
		}
		reversedFromThawed = reversedFromThawed.Add(take)
		remaining = remaining.Sub(take)
	}

	totalReversed := subsiteTrunc8(reversedFromFrozen.Add(reversedFromThawed))
	if totalReversed.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return decimal.Zero, err
	}

	var frozenRaw, availRaw, debtRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
		subsiteID,
	).Scan(&frozenRaw, &availRaw, &debtRaw); err != nil {
		return decimal.Zero, err
	}

	frozen := subsiteParseDecimal(frozenRaw)
	deductFrozen := decimal.Min(frozen, reversedFromFrozen)
	frozen = frozen.Sub(deductFrozen)

	avail := subsiteParseDecimal(availRaw)
	availOffset := decimal.Min(avail, reversedFromThawed)
	avail = avail.Sub(availOffset)
	debt := subsiteParseDecimal(debtRaw).Add(reversedFromThawed.Sub(availOffset))
	if avail.GreaterThan(decimal.Zero) && debt.GreaterThan(decimal.Zero) {
		settle := decimal.Min(avail, debt)
		avail = avail.Sub(settle)
		debt = debt.Sub(settle)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`,
		subsiteTrunc8(frozen).StringFixed(8), subsiteTrunc8(avail).StringFixed(8), subsiteTrunc8(debt).StringFixed(8), subsiteID,
	); err != nil {
		return decimal.Zero, err
	}

	if err := tx.Commit(); err != nil {
		return decimal.Zero, err
	}
	return totalReversed, nil
}

func (r *subsiteRepository) TransferCommissionToOwnerBalanceAtomic(ctx context.Context, subsiteID, ownerUserID int64, amount decimal.Decimal, refID string) error {
	amount = subsiteTrunc8(amount)
	if amount.LessThanOrEqual(decimal.Zero) {
		return service.ErrSubsiteInsufficientBalance
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var availRaw, withdrawnRaw, debtRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT available_commission::text, total_withdrawn::text, debt_balance::text
		   FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
		subsiteID,
	).Scan(&availRaw, &withdrawnRaw, &debtRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrSubsiteInsufficientBalance
		}
		return err
	}
	avail := subsiteParseDecimal(availRaw)
	debt := subsiteParseDecimal(debtRaw)
	if debt.IsPositive() || avail.LessThan(amount) {
		return service.ErrSubsiteInsufficientBalance
	}

	var ledgerID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, spread_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (source_type, source_ref_id) DO NOTHING
		RETURNING id`,
		subsiteID, service.SubsiteLedgerSourceTransferToBalance, refID, ownerUserID,
		amount.Neg().StringFixed(8), service.SubsiteLedgerStatusSettled, "transfer commission to owner balance",
	).Scan(&ledgerID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}

	newAvail := subsiteTrunc8(avail.Sub(amount))
	newWithdrawn := subsiteTrunc8(subsiteParseDecimal(withdrawnRaw).Add(amount))
	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_wallets SET available_commission = $1, total_withdrawn = $2, updated_at = NOW() WHERE subsite_id = $3`,
		newAvail.StringFixed(8), newWithdrawn.StringFixed(8), subsiteID,
	); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE users SET balance = balance + $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL`,
		amount.StringFixed(8), ownerUserID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrUserNotFound
	}
	return tx.Commit()
}

func checkDailyTransferLimitTx(ctx context.Context, tx *sql.Tx, subsiteID int64, limit decimal.Decimal, addAmount decimal.Decimal) error {
	if limit.LessThanOrEqual(decimal.Zero) {
		return nil
	}
	dayStart := time.Now().UTC().Truncate(24 * time.Hour)
	var usedRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text
		   FROM subsite_commission_ledger
		  WHERE subsite_id = $1
		    AND source_type IN ('sub_user_transfer', 'redeem_code_issue')
		    AND created_at >= $2`,
		subsiteID, dayStart,
	).Scan(&usedRaw); err != nil {
		return err
	}
	if subsiteParseDecimal(usedRaw).Add(addAmount).GreaterThan(limit) {
		return service.ErrSubsiteDailyTransferLimit
	}
	return nil
}

func debitSubsiteOwnerTx(ctx context.Context, tx *sql.Tx, subsiteID, ownerUserID int64, amount decimal.Decimal, fundingSource string) error {
	switch strings.TrimSpace(fundingSource) {
	case "commission":
		var availRaw, withdrawnRaw, debtRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT available_commission::text, total_withdrawn::text, debt_balance::text
			   FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
			subsiteID,
		).Scan(&availRaw, &withdrawnRaw, &debtRaw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return service.ErrSubsiteInsufficientBalance
			}
			return err
		}
		avail := subsiteParseDecimal(availRaw)
		debt := subsiteParseDecimal(debtRaw)
		if debt.IsPositive() || avail.LessThan(amount) {
			return service.ErrSubsiteInsufficientBalance
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE subsite_wallets SET available_commission = $1, total_withdrawn = $2, updated_at = NOW() WHERE subsite_id = $3`,
			subsiteTrunc8(avail.Sub(amount)).StringFixed(8),
			subsiteTrunc8(subsiteParseDecimal(withdrawnRaw).Add(amount)).StringFixed(8),
			subsiteID,
		)
		return err
	case "", "balance":
		// Default funding source: users.balance already reflects frozen_balance holds.
		var balRaw, frozenRaw string
		var balanceDisabled bool
		if err := tx.QueryRowContext(ctx,
			`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
			ownerUserID,
		).Scan(&balRaw, &frozenRaw, &balanceDisabled); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return service.ErrUserNotFound
			}
			return err
		}
		_ = frozenRaw
		if balanceDisabled {
			return service.ErrBalanceDisabled
		}
		if err := ensureNoUnsettledPersonalAsyncOrProvisionalTx(ctx, tx, ownerUserID); err != nil {
			return err
		}
		unsettledPersonal, err := sumUnsettledPersonalSettlementsQuery(ctx, tx, ownerUserID)
		if err != nil {
			return err
		}
		spendable := subsiteTrunc8(subsiteParseDecimal(balRaw).Sub(unsettledPersonal))
		if spendable.IsNegative() {
			spendable = decimal.Zero
		}
		if spendable.LessThan(amount) {
			return service.ErrSubsiteInsufficientBalance
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL AND balance_disabled = FALSE AND balance >= $1`,
			amount.StringFixed(8), ownerUserID,
		)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return service.ErrSubsiteInsufficientBalance
		}
		return nil
	default:
		return fmt.Errorf("invalid subsite funding source: %q", fundingSource)
	}
}

func (r *subsiteRepository) TransferFromOwnerToSubUserAtomic(ctx context.Context, input service.SubsiteOwnerTransferInput) error {
	amount := subsiteTrunc8(input.Amount)
	if amount.LessThanOrEqual(decimal.Zero) || input.OwnerUserID == input.TargetUserID {
		return service.ErrSubsiteInsufficientBalance
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock wallet first to serialize daily limit check & prevent concurrent overshoot.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		input.SubsiteID,
	); err != nil {
		return err
	}
	var lockedID int64
	if err := tx.QueryRowContext(ctx, `SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`, input.SubsiteID).Scan(&lockedID); err != nil {
		return err
	}

	if err := checkDailyTransferLimitTx(ctx, tx, input.SubsiteID, input.DailyTransferLimit, amount); err != nil {
		return err
	}

	// Acquire row locks on both users in ascending ID order when debiting owner's
	// balance to eliminate AB-BA deadlocks with concurrent balance mutations.
	funding := strings.TrimSpace(input.FundingSource)
	if funding == "" || funding == "balance" {
		firstID, secondID := input.OwnerUserID, input.TargetUserID
		if firstID > secondID {
			firstID, secondID = secondID, firstID
		}
		lockRows, lErr := tx.QueryContext(ctx,
			`SELECT id FROM users WHERE id IN ($1, $2) AND deleted_at IS NULL ORDER BY id ASC FOR UPDATE`,
			firstID, secondID,
		)
		if lErr != nil {
			return lErr
		}
		for lockRows.Next() {
			var lockedUserID int64
			if sErr := lockRows.Scan(&lockedUserID); sErr != nil {
				_ = lockRows.Close()
				return sErr
			}
		}
		if rErr := lockRows.Err(); rErr != nil {
			_ = lockRows.Close()
			return rErr
		}
		_ = lockRows.Close()
	}

	// Strict tenant boundary check: target user MUST belong to this subsite.
	var memberID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM users WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL FOR UPDATE`,
		input.TargetUserID, input.SubsiteID,
	).Scan(&memberID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrSubsiteUserNotMember
		}
		return err
	}

	fundingScope := service.SubsiteCommissionFundingScopeBalance
	if funding == "commission" {
		fundingScope = service.SubsiteCommissionFundingScopeCommission
	}

	var ledgerID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, funding_scope, spread_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (source_type, source_ref_id) DO NOTHING
		RETURNING id`,
		input.SubsiteID, service.SubsiteLedgerSourceSubUserTransfer, input.RefID, input.TargetUserID,
		fundingScope, amount.Neg().StringFixed(8), service.SubsiteLedgerStatusSettled, input.Note,
	).Scan(&ledgerID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}

	if err := debitSubsiteOwnerTx(ctx, tx, input.SubsiteID, input.OwnerUserID, amount, input.FundingSource); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET balance = balance + $1, updated_at = NOW() WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL`,
		amount.StringFixed(8), input.TargetUserID, input.SubsiteID,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *subsiteRepository) IssueSubsiteRedeemCodesAtomic(ctx context.Context, input service.SubsiteIssueRedeemCodesInput) error {
	if len(input.Codes) == 0 {
		return nil
	}
	if strings.TrimSpace(input.RefID) == "" {
		return errors.New("redeem code issue ref_id is required")
	}
	unitVal := subsiteTrunc8(input.UnitValue)
	totalCost := subsiteTrunc8(unitVal.Mul(decimal.NewFromInt(int64(len(input.Codes)))))
	if unitVal.LessThanOrEqual(decimal.Zero) || totalCost.LessThanOrEqual(decimal.Zero) {
		return service.ErrSubsiteInsufficientBalance
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		input.SubsiteID,
	); err != nil {
		return err
	}
	var lockedID int64
	if err := tx.QueryRowContext(ctx, `SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`, input.SubsiteID).Scan(&lockedID); err != nil {
		return err
	}

	if err := checkDailyTransferLimitTx(ctx, tx, input.SubsiteID, input.DailyTransferLimit, totalCost); err != nil {
		return err
	}

	var ledgerID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, spread_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (source_type, source_ref_id) DO NOTHING
		RETURNING id`,
		input.SubsiteID, service.SubsiteLedgerSourceRedeemCodeIssue, input.RefID, input.OwnerUserID,
		totalCost.Neg().StringFixed(8), service.SubsiteLedgerStatusSettled, input.Note,
	).Scan(&ledgerID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}

	if err := debitSubsiteOwnerTx(ctx, tx, input.SubsiteID, input.OwnerUserID, totalCost, input.FundingSource); err != nil {
		return err
	}

	now := time.Now().UTC()
	fundingTag := strings.TrimSpace(input.FundingSource)
	if fundingTag == "" {
		fundingTag = "balance"
	}
	sourceRef := fmt.Sprintf("subsite:%d:fund:%s:%s", input.SubsiteID, fundingTag, strings.TrimSpace(input.RefID))
	for i := range input.Codes {
		c := &input.Codes[i]
		c.EnsureCodeHash()
		if c.CodeHash == "" {
			return fmt.Errorf("redeem code %d missing code_hash", i)
		}
		validityDays := c.ValidityDays
		if validityDays <= 0 {
			validityDays = 30
		}
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO redeem_codes (
				code, code_hash, code_prefix, type, value, status, notes, source_ref, expires_at, validity_days, subsite_id
			) VALUES (NULL, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			RETURNING id, created_at`,
			c.CodeHash, c.CodePrefix, service.RedeemTypeBalance, unitVal.StringFixed(8),
			service.StatusUnused, c.Notes, sourceRef, c.ExpiresAt, validityDays, input.SubsiteID,
		).Scan(&c.ID, &c.CreatedAt); err != nil {
			return fmt.Errorf("insert subsite redeem code: %w", err)
		}
		// Maintain migration 328 dual-write invariant: redeem_code_hashes MUST stay in sync with redeem_codes.
		if _, err := tx.ExecContext(ctx, upsertRedeemCodeHashSQL, c.ID, c.CodeHash, c.CodePrefix, now); err != nil {
			return fmt.Errorf("upsert subsite redeem code hash ledger: %w", err)
		}
		sid := input.SubsiteID
		c.SubsiteID = &sid
	}

	return tx.Commit()
}

func parseSubsiteRedeemCodeFundingSource(subsiteID int64, sourceRef string) (string, error) {
	funding, ok := service.ParseSubsiteRedeemCodeFundingSource(subsiteID, sourceRef)
	if !ok {
		return "", infraerrors.BadRequest("INVALID_REDEEM_FUNDING_SOURCE", "redeem code has unrecognized funding source")
	}
	return funding, nil
}

func (r *subsiteRepository) RevokeUnusedSubsiteRedeemCodeAtomic(ctx context.Context, subsiteID, ownerUserID, codeID int64, refundTarget string, refID string) (decimal.Decimal, error) {
	refunded, _, err := r.revokeUnusedSubsiteRedeemCodeAtomic(ctx, subsiteID, ownerUserID, codeID, refundTarget, refID)
	return refunded, err
}

func (r *subsiteRepository) RevokeUnusedSubsiteRedeemCodeWithTargetAtomic(ctx context.Context, subsiteID, ownerUserID, codeID int64, refID string) (decimal.Decimal, string, error) {
	return r.revokeUnusedSubsiteRedeemCodeAtomic(ctx, subsiteID, ownerUserID, codeID, "", refID)
}

func (r *subsiteRepository) revokeUnusedSubsiteRedeemCodeAtomic(ctx context.Context, subsiteID, ownerUserID, codeID int64, expectedTarget string, refID string) (decimal.Decimal, string, error) {
	reqTarget := strings.TrimSpace(expectedTarget)
	if reqTarget != "" && reqTarget != "balance" && reqTarget != "commission" {
		return decimal.Zero, "", fmt.Errorf("invalid subsite refund target: %q", expectedTarget)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return decimal.Zero, "", err
	}
	defer func() { _ = tx.Rollback() }()

	var valueRaw, sourceRef string
	if err := tx.QueryRowContext(ctx,
		`SELECT value::text, COALESCE(source_ref, '') FROM redeem_codes
		  WHERE id = $1 AND subsite_id = $2 AND type = 'balance' AND status = 'unused'
		  FOR UPDATE`,
		codeID, subsiteID,
	).Scan(&valueRaw, &sourceRef); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return decimal.Zero, "", service.ErrRedeemCodeNotFound
		}
		return decimal.Zero, "", err
	}
	target, err := parseSubsiteRedeemCodeFundingSource(subsiteID, sourceRef)
	if err != nil {
		return decimal.Zero, "", err
	}
	if reqTarget != "" && reqTarget != target {
		return decimal.Zero, "", fmt.Errorf("subsite refund target mismatch: requested %q, code funded by %q", reqTarget, target)
	}
	refundAmt := subsiteTrunc8(subsiteParseDecimal(valueRaw))

	res, err := tx.ExecContext(ctx,
		`DELETE FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance' AND status = 'unused'`,
		codeID, subsiteID,
	)
	if err != nil {
		return decimal.Zero, "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return decimal.Zero, "", service.ErrRedeemCodeNotFound
	}

	switch target {
	case "commission":
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
			subsiteID,
		); err != nil {
			return decimal.Zero, "", err
		}
		var availRaw, withdrawnRaw, debtRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT available_commission::text, total_withdrawn::text, debt_balance::text
			   FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
			subsiteID,
		).Scan(&availRaw, &withdrawnRaw, &debtRaw); err != nil {
			return decimal.Zero, "", err
		}
		// M-1: Offset outstanding debt_balance first before crediting available_commission,
		// and clear any remaining positive debt against remaining positive available_commission
		// so net funds stay spendable without waiting for a thaw run.
		debt := subsiteParseDecimal(debtRaw)
		debtOffset := decimal.Min(debt, refundAmt)
		newDebt := subsiteTrunc8(debt.Sub(debtOffset))
		newAvail := subsiteTrunc8(subsiteParseDecimal(availRaw).Add(refundAmt.Sub(debtOffset)))
		if newAvail.GreaterThan(decimal.Zero) && newDebt.GreaterThan(decimal.Zero) {
			settle := decimal.Min(newAvail, newDebt)
			newAvail = subsiteTrunc8(newAvail.Sub(settle))
			newDebt = subsiteTrunc8(newDebt.Sub(settle))
		}
		newWithdrawn := subsiteTrunc8(decimal.Max(decimal.Zero, subsiteParseDecimal(withdrawnRaw).Sub(refundAmt)))
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_wallets
			    SET available_commission = $1,
			        total_withdrawn = $2,
			        debt_balance = $3,
			        updated_at = NOW()
			  WHERE subsite_id = $4`,
			newAvail.StringFixed(8), newWithdrawn.StringFixed(8), newDebt.StringFixed(8), subsiteID,
		); err != nil {
			return decimal.Zero, "", err
		}
	case "balance":
		balRes, err := tx.ExecContext(ctx,
			`UPDATE users SET balance = balance + $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL`,
			refundAmt.StringFixed(8), ownerUserID,
		)
		if err != nil {
			return decimal.Zero, "", err
		}
		if n, _ := balRes.RowsAffected(); n == 0 {
			return decimal.Zero, "", service.ErrUserNotFound
		}
	default:
		return decimal.Zero, "", infraerrors.BadRequest("INVALID_REDEEM_FUNDING_SOURCE", "redeem code has unrecognized funding source")
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, spread_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
		subsiteID, service.SubsiteLedgerSourceRedeemCodeRevoke, refID, ownerUserID,
		refundAmt.StringFixed(8), service.SubsiteLedgerStatusSettled, fmt.Sprintf("revoke unused code #%d", codeID),
	); err != nil {
		return decimal.Zero, "", err
	}

	if err := tx.Commit(); err != nil {
		return decimal.Zero, "", err
	}
	return refundAmt, target, nil
}

// IssueSubsiteBonusRedeemCodesAtomic persists zero-cost subsite_bonus redeem codes without
// debiting owner balance, subsite commission, or daily transfer limits.
func (r *subsiteRepository) IssueSubsiteBonusRedeemCodesAtomic(ctx context.Context, input service.SubsiteIssueBonusRedeemCodesInput) error {
	if len(input.Codes) == 0 {
		return nil
	}
	unitVal := subsiteTrunc8(input.UnitValue)
	if unitVal.LessThanOrEqual(decimal.Zero) {
		return infraerrors.BadRequest("INVALID_REDEEM_VALUE", "value must be positive")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	sourceRef := fmt.Sprintf("subsite:%d:bonus:%s", input.SubsiteID, strings.TrimSpace(input.RefID))
	for i := range input.Codes {
		c := &input.Codes[i]
		c.EnsureCodeHash()
		if c.CodeHash == "" {
			return fmt.Errorf("bonus redeem code %d missing code_hash", i)
		}
		validityDays := c.ValidityDays
		if validityDays <= 0 {
			validityDays = 30
		}
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO redeem_codes (
				code, code_hash, code_prefix, type, value, status, notes, source_ref, expires_at, validity_days, subsite_id
			) VALUES (NULL, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			RETURNING id, created_at`,
			c.CodeHash, c.CodePrefix, service.RedeemTypeSubsiteBonus, unitVal.StringFixed(8),
			service.StatusUnused, c.Notes, sourceRef, c.ExpiresAt, validityDays, input.SubsiteID,
		).Scan(&c.ID, &c.CreatedAt); err != nil {
			return fmt.Errorf("insert subsite bonus redeem code: %w", err)
		}
		if _, err := tx.ExecContext(ctx, upsertRedeemCodeHashSQL, c.ID, c.CodeHash, c.CodePrefix, now); err != nil {
			return fmt.Errorf("upsert subsite bonus redeem code hash ledger: %w", err)
		}
		sid := input.SubsiteID
		c.SubsiteID = &sid
		c.Type = service.RedeemTypeSubsiteBonus
		c.Status = service.StatusUnused
	}

	return tx.Commit()
}

// RevokeUnusedSubsiteBonusRedeemCodeAtomic atomically revokes an unused subsite_bonus
// redeem code owned by subsiteID with zero owner refund.
func (r *subsiteRepository) RevokeUnusedSubsiteBonusRedeemCodeAtomic(ctx context.Context, subsiteID, codeID int64) (*service.SubsiteRedeemCodeSummary, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var status string
	if err := tx.QueryRowContext(ctx,
		`SELECT status FROM redeem_codes
		  WHERE id = $1 AND subsite_id = $2 AND type = $3
		  FOR UPDATE`,
		codeID, subsiteID, service.RedeemTypeSubsiteBonus,
	).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrRedeemCodeNotFound
		}
		return nil, err
	}
	if status != service.StatusUnused {
		return nil, service.ErrRedeemCodeUsed
	}

	var out service.SubsiteRedeemCodeSummary
	var usedBy sql.NullInt64
	var usedAt, expiresAt sql.NullTime
	if err := tx.QueryRowContext(ctx,
		`UPDATE redeem_codes
		    SET status = $1
		  WHERE id = $2 AND subsite_id = $3 AND type = $4 AND status = $5
		  RETURNING id, COALESCE(code_prefix, ''), type, value::double precision, status,
		            used_by, used_at, COALESCE(notes, ''), COALESCE(source_ref, ''), subsite_id, created_at, expires_at`,
		service.StatusRevoked, codeID, subsiteID, service.RedeemTypeSubsiteBonus, service.StatusUnused,
	).Scan(
		&out.ID, &out.CodePrefix, &out.Type, &out.Value, &out.Status,
		&usedBy, &usedAt, &out.Notes, &out.SourceRef, &out.SubsiteID, &out.CreatedAt, &expiresAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrRedeemCodeUsed
		}
		return nil, err
	}
	if usedBy.Valid {
		v := usedBy.Int64
		out.UsedBy = &v
	}
	if usedAt.Valid {
		t := usedAt.Time
		out.UsedAt = &t
	}
	if expiresAt.Valid {
		t := expiresAt.Time
		out.ExpiresAt = &t
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *subsiteRepository) listCommissionLedgerInternal(ctx context.Context, subsiteID *int64, filter service.SubsiteLedgerFilter) ([]service.SubsiteCommissionLedgerEntry, *pagination.PaginationResult, error) {
	where := []string{"TRUE"}
	args := []any{}
	if subsiteID != nil {
		args = append(args, *subsiteID)
		where = append(where, fmt.Sprintf("l.subsite_id = $%d", len(args)))
	} else if filter.SubsiteID != nil && *filter.SubsiteID > 0 {
		args = append(args, *filter.SubsiteID)
		where = append(where, fmt.Sprintf("l.subsite_id = $%d", len(args)))
	}
	if st := strings.TrimSpace(filter.SourceType); st != "" {
		args = append(args, st)
		where = append(where, fmt.Sprintf("l.source_type = $%d", len(args)))
	}
	if st := strings.TrimSpace(filter.Status); st != "" {
		args = append(args, st)
		where = append(where, fmt.Sprintf("l.status = $%d", len(args)))
	}
	if filter.UserID != nil && *filter.UserID > 0 {
		args = append(args, *filter.UserID)
		where = append(where, fmt.Sprintf("l.user_id = $%d", len(args)))
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		pattern := "%" + escapeSQLLike(search) + "%"
		args = append(args, pattern)
		p := len(args)
		if subsiteID != nil {
			// Owner view: never match raw email of main-site invitees or cross-subsite users
			// so search cannot act as a character-by-character email oracle.
			where = append(where, fmt.Sprintf(`(l.source_ref_id ILIKE $%d ESCAPE '\' OR (l.source_type <> 'main_site_invite_rebate' AND (u.id = s.owner_user_id OR u.subsite_id = l.subsite_id) AND COALESCE(u.email, '') ILIKE $%d ESCAPE '\') OR COALESCE(s.site_name, '') ILIKE $%d ESCAPE '\' OR COALESCE(l.note, '') ILIKE $%d ESCAPE '\')`, p, p, p, p))
		} else {
			where = append(where, fmt.Sprintf(`(l.source_ref_id ILIKE $%d ESCAPE '\' OR COALESCE(u.email, '') ILIKE $%d ESCAPE '\' OR COALESCE(s.site_name, '') ILIKE $%d ESCAPE '\' OR COALESCE(l.note, '') ILIKE $%d ESCAPE '\')`, p, p, p, p))
		}
	}
	if filter.StartAt != nil {
		args = append(args, *filter.StartAt)
		where = append(where, fmt.Sprintf("l.created_at >= $%d", len(args)))
	}
	if filter.EndAt != nil {
		args = append(args, *filter.EndAt)
		where = append(where, fmt.Sprintf("l.created_at < $%d", len(args)))
	}
	whereSQL := strings.Join(where, " AND ")

	fromJoin := `FROM subsite_commission_ledger l
		LEFT JOIN subsites s ON s.id = l.subsite_id
		LEFT JOIN users u ON u.id = l.user_id
		LEFT JOIN groups g ON g.id = l.group_id`

	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) `+fromJoin+` WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, nil, err
	}
	args = append(args, filter.Limit(), filter.Offset())
	rows, err := r.db.QueryContext(ctx,
		fmt.Sprintf(`SELECT l.id, l.subsite_id, COALESCE(s.site_name, ''), l.source_type, l.source_ref_id,
		                    l.user_id, COALESCE(u.email, ''), u.subsite_id, s.owner_user_id, l.group_id, COALESCE(g.name, ''), l.order_id,
		                    l.billed_amount::double precision, l.platform_cost::double precision,
		                    l.spread_amount::double precision, l.status, l.thaw_at, l.thawed_at,
		                    l.reversed_amount::double precision, l.note, l.created_at
		               %s
		              WHERE %s
		              ORDER BY l.created_at DESC, l.id DESC
		              LIMIT $%d OFFSET $%d`, fromJoin, whereSQL, len(args)-1, len(args)),
		args...,
	)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteCommissionLedgerEntry, 0)
	for rows.Next() {
		var e service.SubsiteCommissionLedgerEntry
		var userID, userSubsiteID, ownerUserID, groupID, orderID sql.NullInt64
		var thawAt, thawedAt sql.NullTime
		if err := rows.Scan(
			&e.ID, &e.SubsiteID, &e.SubsiteName, &e.SourceType, &e.SourceRefID,
			&userID, &e.UserEmail, &userSubsiteID, &ownerUserID, &groupID, &e.GroupName, &orderID,
			&e.BilledAmount, &e.PlatformCost, &e.SpreadAmount,
			&e.Status, &thawAt, &thawedAt, &e.ReversedAmount, &e.Note, &e.CreatedAt,
		); err != nil {
			return nil, nil, err
		}
		if subsiteID != nil && strings.TrimSpace(e.UserEmail) != "" {
			isMainSiteRebate := e.SourceType == service.SubsiteLedgerSourceMainSiteInviteRebate
			isOwnerSelf := userID.Valid && ownerUserID.Valid && userID.Int64 == ownerUserID.Int64
			isSameSubsiteMember := userSubsiteID.Valid && userSubsiteID.Int64 == e.SubsiteID
			if isMainSiteRebate || (!isOwnerSelf && !isSameSubsiteMember) {
				e.UserEmail = service.MaskEmail(e.UserEmail)
			}
		}
		if userID.Valid {
			v := userID.Int64
			e.UserID = &v
		}
		if groupID.Valid {
			v := groupID.Int64
			e.GroupID = &v
		}
		if orderID.Valid {
			v := orderID.Int64
			e.OrderID = &v
		}
		if thawAt.Valid {
			t := thawAt.Time
			e.ThawAt = &t
		}
		if thawedAt.Valid {
			t := thawedAt.Time
			e.ThawedAt = &t
		}
		out = append(out, e)
	}
	return out, paginationResultFromTotal(total, filter.PaginationParams), rows.Err()
}

func (r *subsiteRepository) ListCommissionLedger(ctx context.Context, subsiteID int64, filter service.SubsiteLedgerFilter) ([]service.SubsiteCommissionLedgerEntry, *pagination.PaginationResult, error) {
	return r.listCommissionLedgerInternal(ctx, &subsiteID, filter)
}

func (r *subsiteRepository) ListAllCommissionLedger(ctx context.Context, filter service.SubsiteLedgerFilter) ([]service.SubsiteCommissionLedgerEntry, *pagination.PaginationResult, error) {
	return r.listCommissionLedgerInternal(ctx, nil, filter)
}

// --- Usage Aggregates & Dashboard (never scans usage_logs) ---

func (r *subsiteRepository) UpsertUsageHourlyDelta(ctx context.Context, delta service.SubsiteUsageDeltaInput) error {
	bucket := delta.BucketTime.UTC().Truncate(time.Hour)
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO subsite_usage_hourly (subsite_id, bucket_time, requests, tokens, billed_amount, platform_cost, spread_amount, recharge_amount, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
		 ON CONFLICT (subsite_id, bucket_time) DO UPDATE SET
		     requests = subsite_usage_hourly.requests + EXCLUDED.requests,
		     tokens = subsite_usage_hourly.tokens + EXCLUDED.tokens,
		     billed_amount = subsite_usage_hourly.billed_amount + EXCLUDED.billed_amount,
		     platform_cost = subsite_usage_hourly.platform_cost + EXCLUDED.platform_cost,
		     spread_amount = subsite_usage_hourly.spread_amount + EXCLUDED.spread_amount,
		     recharge_amount = subsite_usage_hourly.recharge_amount + EXCLUDED.recharge_amount,
		     updated_at = NOW()`,
		delta.SubsiteID, bucket, delta.Requests, delta.Tokens,
		subsiteTrunc8(delta.BilledAmount).StringFixed(8),
		subsiteTrunc8(delta.PlatformCost).StringFixed(8),
		subsiteTrunc8(delta.SpreadAmount).StringFixed(8),
		subsiteTrunc8(delta.RechargeAmount).StringFixed(8),
	)
	return err
}

func (r *subsiteRepository) UpsertUsageDailyDelta(ctx context.Context, delta service.SubsiteUsageDeltaInput) error {
	bucketDate := delta.BucketTime.UTC().Format("2006-01-02")
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO subsite_usage_daily (subsite_id, bucket_date, requests, tokens, billed_amount, platform_cost, spread_amount, recharge_amount, updated_at)
		 VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, NOW())
		 ON CONFLICT (subsite_id, bucket_date) DO UPDATE SET
		     requests = subsite_usage_daily.requests + EXCLUDED.requests,
		     tokens = subsite_usage_daily.tokens + EXCLUDED.tokens,
		     billed_amount = subsite_usage_daily.billed_amount + EXCLUDED.billed_amount,
		     platform_cost = subsite_usage_daily.platform_cost + EXCLUDED.platform_cost,
		     spread_amount = subsite_usage_daily.spread_amount + EXCLUDED.spread_amount,
		     recharge_amount = subsite_usage_daily.recharge_amount + EXCLUDED.recharge_amount,
		     updated_at = NOW()`,
		delta.SubsiteID, bucketDate, delta.Requests, delta.Tokens,
		subsiteTrunc8(delta.BilledAmount).StringFixed(8),
		subsiteTrunc8(delta.PlatformCost).StringFixed(8),
		subsiteTrunc8(delta.SpreadAmount).StringFixed(8),
		subsiteTrunc8(delta.RechargeAmount).StringFixed(8),
	)
	return err
}

func (r *subsiteRepository) IncrementDailyNewUsers(ctx context.Context, subsiteID int64, day time.Time, delta int64) error {
	if r == nil || subsiteID <= 0 || delta == 0 {
		return nil
	}
	var exec subsiteSQLExecutor
	if entTx := dbent.TxFromContext(ctx); entTx != nil {
		exec = entTx
	} else {
		if r.db == nil {
			return nil
		}
		exec = r.db
	}
	bucketDate := day.UTC().Format("2006-01-02")
	_, err := exec.ExecContext(ctx,
		`INSERT INTO subsite_usage_daily (subsite_id, bucket_date, new_users, updated_at)
		 VALUES ($1, $2::date, $3, NOW())
		 ON CONFLICT (subsite_id, bucket_date) DO UPDATE SET
		     new_users = subsite_usage_daily.new_users + EXCLUDED.new_users,
		     updated_at = NOW()`,
		subsiteID, bucketDate, delta,
	)
	return err
}

func (r *subsiteRepository) QueryUsageHourly(ctx context.Context, subsiteID int64, start, end time.Time) ([]service.SubsiteUsageHourly, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT subsite_id, bucket_time, requests, tokens,
		        billed_amount::double precision, platform_cost::double precision,
		        spread_amount::double precision, recharge_amount::double precision, updated_at
		   FROM subsite_usage_hourly
		  WHERE subsite_id = $1 AND bucket_time >= $2 AND bucket_time < $3
		  ORDER BY bucket_time ASC`,
		subsiteID, start.UTC(), end.UTC(),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUsageHourly, 0)
	for rows.Next() {
		var h service.SubsiteUsageHourly
		if err := rows.Scan(&h.SubsiteID, &h.BucketTime, &h.Requests, &h.Tokens, &h.BilledAmount, &h.PlatformCost, &h.SpreadAmount, &h.RechargeAmount, &h.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) QueryUsageDaily(ctx context.Context, subsiteID int64, startDate, endDate time.Time) ([]service.SubsiteUsageDaily, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT subsite_id, bucket_date, requests, tokens,
		        billed_amount::double precision, platform_cost::double precision,
		        spread_amount::double precision, recharge_amount::double precision, new_users, updated_at
		   FROM subsite_usage_daily
		  WHERE subsite_id = $1 AND bucket_date >= $2::date AND bucket_date <= $3::date
		  ORDER BY bucket_date ASC`,
		subsiteID, startDate.UTC().Format("2006-01-02"), endDate.UTC().Format("2006-01-02"),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUsageDaily, 0)
	for rows.Next() {
		var d service.SubsiteUsageDaily
		if err := rows.Scan(&d.SubsiteID, &d.BucketDate, &d.Requests, &d.Tokens, &d.BilledAmount, &d.PlatformCost, &d.SpreadAmount, &d.RechargeAmount, &d.NewUsers, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) QueryUsageDailyByTimezone(
	ctx context.Context,
	subsiteID int64,
	startLocalDay, endLocalDay time.Time,
	tzName string,
	loc *time.Location,
) ([]service.SubsiteUsageDaily, error) {
	resolvedTZ, resolvedLoc := service.ResolveSubsiteOverviewTimezone(tzName)
	if loc != nil && resolvedTZ == tzName {
		resolvedLoc = loc
	}
	startDay := time.Date(startLocalDay.Year(), startLocalDay.Month(), startLocalDay.Day(), 0, 0, 0, 0, resolvedLoc)
	endDay := time.Date(endLocalDay.Year(), endLocalDay.Month(), endLocalDay.Day(), 0, 0, 0, 0, resolvedLoc)
	rangeStartUTC := startDay.UTC()
	rangeEndUTC := endDay.AddDate(0, 0, 1).UTC()
	startDateStr := startDay.Format("2006-01-02")
	endDateStr := endDay.Format("2006-01-02")

	rows, err := r.db.QueryContext(ctx,
		`WITH hourly_bounds AS (
		     SELECT MIN(bucket_time) AS min_bucket_time
		       FROM subsite_usage_hourly
		      WHERE subsite_id = $1
		 ),
		 cutoff AS (
		     SELECT CASE
		                WHEN min_bucket_time IS NULL THEN NULL::date
		                ELSE LEAST((min_bucket_time AT TIME ZONE 'UTC')::date, (min_bucket_time AT TIME ZONE $6)::date)
		            END AS cutoff_date
		       FROM hourly_bounds
		 ),
		 hourly_daily AS (
		     SELECT (bucket_time AT TIME ZONE $6)::date AS bucket_date,
		            COALESCE(SUM(requests), 0)::bigint AS requests,
		            COALESCE(SUM(tokens), 0)::bigint AS tokens,
		            COALESCE(SUM(billed_amount), 0)::double precision AS billed_amount,
		            COALESCE(SUM(platform_cost), 0)::double precision AS platform_cost,
		            COALESCE(SUM(spread_amount), 0)::double precision AS spread_amount,
		            COALESCE(SUM(recharge_amount), 0)::double precision AS recharge_amount,
		            MAX(updated_at) AS updated_at
		       FROM subsite_usage_hourly
		      WHERE subsite_id = $1
		        AND bucket_time >= $2
		        AND bucket_time < $3
		      GROUP BY 1
		 ),
		 daily_window AS (
		     SELECT bucket_date,
		            requests,
		            tokens,
		            billed_amount::double precision AS billed_amount,
		            platform_cost::double precision AS platform_cost,
		            spread_amount::double precision AS spread_amount,
		            recharge_amount::double precision AS recharge_amount,
		            new_users,
		            updated_at
		       FROM subsite_usage_daily
		      WHERE subsite_id = $1
		        AND bucket_date >= $4::date
		        AND bucket_date <= $5::date
		 )
		 SELECT $1::bigint AS subsite_id,
		        COALESCE(h.bucket_date, d.bucket_date) AS bucket_date,
		        CASE
		            WHEN h.bucket_date IS NOT NULL THEN h.requests
		            WHEN c.cutoff_date IS NULL OR d.bucket_date < c.cutoff_date THEN COALESCE(d.requests, 0)
		            ELSE 0
		        END AS requests,
		        CASE
		            WHEN h.bucket_date IS NOT NULL THEN h.tokens
		            WHEN c.cutoff_date IS NULL OR d.bucket_date < c.cutoff_date THEN COALESCE(d.tokens, 0)
		            ELSE 0
		        END AS tokens,
		        CASE
		            WHEN h.bucket_date IS NOT NULL THEN h.billed_amount
		            WHEN c.cutoff_date IS NULL OR d.bucket_date < c.cutoff_date THEN COALESCE(d.billed_amount, 0)
		            ELSE 0
		        END::double precision AS billed_amount,
		        CASE
		            WHEN h.bucket_date IS NOT NULL THEN h.platform_cost
		            WHEN c.cutoff_date IS NULL OR d.bucket_date < c.cutoff_date THEN COALESCE(d.platform_cost, 0)
		            ELSE 0
		        END::double precision AS platform_cost,
		        CASE
		            WHEN h.bucket_date IS NOT NULL THEN h.spread_amount
		            WHEN c.cutoff_date IS NULL OR d.bucket_date < c.cutoff_date THEN COALESCE(d.spread_amount, 0)
		            ELSE 0
		        END::double precision AS spread_amount,
		        CASE
		            WHEN h.bucket_date IS NOT NULL THEN h.recharge_amount
		            WHEN c.cutoff_date IS NULL OR d.bucket_date < c.cutoff_date THEN COALESCE(d.recharge_amount, 0)
		            ELSE 0
		        END::double precision AS recharge_amount,
		        COALESCE(d.new_users, 0)::bigint AS new_users,
		        COALESCE(h.updated_at, d.updated_at) AS updated_at
		   FROM hourly_daily h
		   FULL OUTER JOIN daily_window d ON d.bucket_date = h.bucket_date
		  CROSS JOIN cutoff c
		  WHERE h.bucket_date IS NOT NULL
		     OR c.cutoff_date IS NULL
		     OR d.bucket_date < c.cutoff_date
		     OR COALESCE(d.new_users, 0) > 0
		  ORDER BY bucket_date ASC`,
		subsiteID, rangeStartUTC, rangeEndUTC, startDateStr, endDateStr, resolvedTZ,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUsageDaily, 0)
	for rows.Next() {
		var d service.SubsiteUsageDaily
		if err := rows.Scan(&d.SubsiteID, &d.BucketDate, &d.Requests, &d.Tokens, &d.BilledAmount, &d.PlatformCost, &d.SpreadAmount, &d.RechargeAmount, &d.NewUsers, &d.UpdatedAt); err != nil {
			return nil, err
		}
		d.BucketDate = time.Date(d.BucketDate.Year(), d.BucketDate.Month(), d.BucketDate.Day(), 0, 0, 0, 0, time.UTC)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) GetDashboardSummary(ctx context.Context, subsiteID int64, now time.Time) (*service.SubsiteDashboardSummary, error) {
	return r.GetDashboardSummaryByTimezone(ctx, subsiteID, now, service.DefaultSubsiteOverviewTimezone, nil)
}

func (r *subsiteRepository) GetDashboardSummaryByTimezone(
	ctx context.Context,
	subsiteID int64,
	now time.Time,
	tzName string,
	loc *time.Location,
) (*service.SubsiteDashboardSummary, error) {
	resolvedTZ, resolvedLoc := service.ResolveSubsiteOverviewTimezone(tzName)
	if loc != nil && resolvedTZ == tzName {
		resolvedLoc = loc
	}
	nowLocal := now.In(resolvedLoc)
	localTodayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, resolvedLoc)
	localTomorrowStart := localTodayStart.AddDate(0, 0, 1)
	localD7Start := localTodayStart.AddDate(0, 0, -6)
	localD30Start := localTodayStart.AddDate(0, 0, -29)

	todayStartUTC := localTodayStart.UTC()
	tomorrowStartUTC := localTomorrowStart.UTC()
	d7StartUTC := localD7Start.UTC()
	d30StartUTC := localD30Start.UTC()

	todayDateStr := localTodayStart.Format("2006-01-02")
	d7DateStr := localD7Start.Format("2006-01-02")
	d30DateStr := localD30Start.Format("2006-01-02")

	summary := &service.SubsiteDashboardSummary{SubsiteID: subsiteID}
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*),
		        COUNT(*) FILTER (WHERE status = 'active'),
		        COUNT(*) FILTER (WHERE created_at >= $2 AND created_at < $3)
		   FROM users WHERE subsite_id = $1 AND deleted_at IS NULL`,
		subsiteID, todayStartUTC, tomorrowStartUTC,
	).Scan(&summary.TotalUsers, &summary.ActiveUsers, &summary.TodayNewUsers); err != nil {
		return nil, err
	}

	if err := r.db.QueryRowContext(ctx,
		`WITH hourly_bounds AS (
		     SELECT MIN(bucket_time) AS min_bucket_time
		       FROM subsite_usage_hourly
		      WHERE subsite_id = $1
		 ),
		 cutoff AS (
		     SELECT CASE
		                WHEN min_bucket_time IS NULL THEN NULL::date
		                ELSE LEAST((min_bucket_time AT TIME ZONE 'UTC')::date, (min_bucket_time AT TIME ZONE $9)::date)
		            END AS cutoff_date
		       FROM hourly_bounds
		 ),
		 hourly_agg AS (
		     SELECT COALESCE(SUM(requests) FILTER (WHERE bucket_time >= $2 AND bucket_time < $3), 0)::bigint AS today_req,
		            COALESCE(SUM(tokens) FILTER (WHERE bucket_time >= $2 AND bucket_time < $3), 0)::bigint AS today_tok,
		            COALESCE(SUM(billed_amount) FILTER (WHERE bucket_time >= $2 AND bucket_time < $3), 0)::double precision AS today_bill,
		            COALESCE(SUM(spread_amount) FILTER (WHERE bucket_time >= $2 AND bucket_time < $3), 0)::double precision AS today_spread,
		            COALESCE(SUM(recharge_amount) FILTER (WHERE bucket_time >= $2 AND bucket_time < $3), 0)::double precision AS today_rech,
		            COALESCE(SUM(requests) FILTER (WHERE bucket_time >= $4 AND bucket_time < $3), 0)::bigint AS d7_req,
		            COALESCE(SUM(billed_amount) FILTER (WHERE bucket_time >= $4 AND bucket_time < $3), 0)::double precision AS d7_bill,
		            COALESCE(SUM(spread_amount) FILTER (WHERE bucket_time >= $4 AND bucket_time < $3), 0)::double precision AS d7_spread,
		            COALESCE(SUM(recharge_amount) FILTER (WHERE bucket_time >= $4 AND bucket_time < $3), 0)::double precision AS d7_rech,
		            COALESCE(SUM(requests), 0)::bigint AS d30_req,
		            COALESCE(SUM(billed_amount), 0)::double precision AS d30_bill,
		            COALESCE(SUM(spread_amount), 0)::double precision AS d30_spread,
		            COALESCE(SUM(recharge_amount), 0)::double precision AS d30_rech
		       FROM subsite_usage_hourly
		      WHERE subsite_id = $1
		        AND bucket_time >= $5
		        AND bucket_time < $3
		 ),
		 daily_fallback AS (
		     SELECT COALESCE(SUM(d.requests) FILTER (WHERE d.bucket_date = $6::date), 0)::bigint AS today_req,
		            COALESCE(SUM(d.tokens) FILTER (WHERE d.bucket_date = $6::date), 0)::bigint AS today_tok,
		            COALESCE(SUM(d.billed_amount) FILTER (WHERE d.bucket_date = $6::date), 0)::double precision AS today_bill,
		            COALESCE(SUM(d.spread_amount) FILTER (WHERE d.bucket_date = $6::date), 0)::double precision AS today_spread,
		            COALESCE(SUM(d.recharge_amount) FILTER (WHERE d.bucket_date = $6::date), 0)::double precision AS today_rech,
		            COALESCE(SUM(d.requests) FILTER (WHERE d.bucket_date >= $7::date), 0)::bigint AS d7_req,
		            COALESCE(SUM(d.billed_amount) FILTER (WHERE d.bucket_date >= $7::date), 0)::double precision AS d7_bill,
		            COALESCE(SUM(d.spread_amount) FILTER (WHERE d.bucket_date >= $7::date), 0)::double precision AS d7_spread,
		            COALESCE(SUM(d.recharge_amount) FILTER (WHERE d.bucket_date >= $7::date), 0)::double precision AS d7_rech,
		            COALESCE(SUM(d.requests), 0)::bigint AS d30_req,
		            COALESCE(SUM(d.billed_amount), 0)::double precision AS d30_bill,
		            COALESCE(SUM(d.spread_amount), 0)::double precision AS d30_spread,
		            COALESCE(SUM(d.recharge_amount), 0)::double precision AS d30_rech
		       FROM subsite_usage_daily d
		      CROSS JOIN cutoff c
		      WHERE d.subsite_id = $1
		        AND d.bucket_date >= $8::date
		        AND d.bucket_date <= $6::date
		        AND (c.cutoff_date IS NULL OR d.bucket_date < c.cutoff_date)
		 )
		 SELECT h.today_req + f.today_req,
		        h.today_tok + f.today_tok,
		        (h.today_bill + f.today_bill)::double precision,
		        (h.today_spread + f.today_spread)::double precision,
		        (h.today_rech + f.today_rech)::double precision,
		        h.d7_req + f.d7_req,
		        (h.d7_bill + f.d7_bill)::double precision,
		        (h.d7_spread + f.d7_spread)::double precision,
		        (h.d7_rech + f.d7_rech)::double precision,
		        h.d30_req + f.d30_req,
		        (h.d30_bill + f.d30_bill)::double precision,
		        (h.d30_spread + f.d30_spread)::double precision,
		        (h.d30_rech + f.d30_rech)::double precision
		   FROM hourly_agg h
		  CROSS JOIN daily_fallback f`,
		subsiteID, todayStartUTC, tomorrowStartUTC, d7StartUTC, d30StartUTC, todayDateStr, d7DateStr, d30DateStr, resolvedTZ,
	).Scan(
		&summary.TodayRequests, &summary.TodayTokens, &summary.TodayBilled, &summary.TodaySpread, &summary.TodayRecharge,
		&summary.Last7DaysRequests, &summary.Last7DaysBilled, &summary.Last7DaysSpread, &summary.Last7DaysRecharge,
		&summary.Last30DaysRequests, &summary.Last30DaysBilled, &summary.Last30DaysSpread, &summary.Last30DaysRecharge,
	); err != nil {
		return nil, err
	}

	wallet, err := r.GetWalletBySubsiteID(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	summary.FrozenCommission = wallet.FrozenCommission
	summary.AvailableCommission = wallet.AvailableCommission
	summary.PendingWithdrawal = wallet.PendingWithdrawal
	summary.TotalEarned = wallet.TotalEarned
	summary.TotalWithdrawn = wallet.TotalWithdrawn
	summary.PaidWithdrawn = wallet.PaidWithdrawn
	summary.ClawbackDeducted = wallet.ClawbackDeducted
	summary.DebtBalance = wallet.DebtBalance
	return summary, nil
}

// --- Audit Logs (M4) ---

func (r *subsiteRepository) CreateAuditLog(ctx context.Context, entry *service.SubsiteAuditLog) error {
	detailBytes := []byte("{}")
	if len(entry.DetailJSON) > 0 {
		if b, err := json.Marshal(entry.DetailJSON); err == nil {
			detailBytes = b
		}
	}
	return r.db.QueryRowContext(ctx,
		`INSERT INTO subsite_audit_logs (subsite_id, actor_user_id, action, target_type, target_id, detail_json, ip)
		 VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7)
		 RETURNING id, created_at`,
		entry.SubsiteID, entry.ActorUserID, entry.Action, entry.TargetType, entry.TargetID, string(detailBytes), entry.IP,
	).Scan(&entry.ID, &entry.CreatedAt)
}

func (r *subsiteRepository) listAuditLogsInternal(ctx context.Context, subsiteID *int64, filter service.SubsiteAuditFilter) ([]service.SubsiteAuditLog, *pagination.PaginationResult, error) {
	where := []string{"TRUE"}
	args := []any{}
	if subsiteID != nil {
		args = append(args, *subsiteID)
		where = append(where, fmt.Sprintf("a.subsite_id = $%d", len(args)))
	} else if filter.SubsiteID != nil && *filter.SubsiteID > 0 {
		args = append(args, *filter.SubsiteID)
		where = append(where, fmt.Sprintf("a.subsite_id = $%d", len(args)))
	}
	if act := strings.TrimSpace(filter.Action); act != "" {
		args = append(args, act)
		where = append(where, fmt.Sprintf("a.action = $%d", len(args)))
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		pattern := "%" + escapeSQLLike(search) + "%"
		args = append(args, pattern)
		p := len(args)
		where = append(where, fmt.Sprintf(`(a.action ILIKE $%d ESCAPE '\' OR a.target_id ILIKE $%d ESCAPE '\' OR COALESCE(u.email, '') ILIKE $%d ESCAPE '\' OR COALESCE(s.site_name, '') ILIKE $%d ESCAPE '\')`, p, p, p, p))
	}
	if filter.StartAt != nil {
		args = append(args, *filter.StartAt)
		where = append(where, fmt.Sprintf("a.created_at >= $%d", len(args)))
	}
	if filter.EndAt != nil {
		args = append(args, *filter.EndAt)
		where = append(where, fmt.Sprintf("a.created_at < $%d", len(args)))
	}
	whereSQL := strings.Join(where, " AND ")

	fromJoin := `FROM subsite_audit_logs a
		LEFT JOIN subsites s ON s.id = a.subsite_id
		LEFT JOIN users u ON u.id = a.actor_user_id`

	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) `+fromJoin+` WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, nil, err
	}
	args = append(args, filter.Limit(), filter.Offset())
	rows, err := r.db.QueryContext(ctx,
		fmt.Sprintf(`SELECT a.id, a.subsite_id, COALESCE(s.site_name, ''), a.actor_user_id, COALESCE(u.email, ''),
		                    a.action, a.target_type, a.target_id, a.detail_json, a.ip, a.created_at
		               %s WHERE %s ORDER BY a.created_at DESC, a.id DESC LIMIT $%d OFFSET $%d`,
			fromJoin, whereSQL, len(args)-1, len(args)),
		args...,
	)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteAuditLog, 0)
	for rows.Next() {
		var l service.SubsiteAuditLog
		var rawDetail []byte
		if err := rows.Scan(&l.ID, &l.SubsiteID, &l.SubsiteName, &l.ActorUserID, &l.ActorEmail, &l.Action, &l.TargetType, &l.TargetID, &rawDetail, &l.IP, &l.CreatedAt); err != nil {
			return nil, nil, err
		}
		if len(rawDetail) > 0 {
			_ = json.Unmarshal(rawDetail, &l.DetailJSON)
		}
		out = append(out, l)
	}
	return out, paginationResultFromTotal(total, filter.PaginationParams), rows.Err()
}

func (r *subsiteRepository) ListAuditLogs(ctx context.Context, subsiteID int64, filter service.SubsiteAuditFilter) ([]service.SubsiteAuditLog, *pagination.PaginationResult, error) {
	return r.listAuditLogsInternal(ctx, &subsiteID, filter)
}

func (r *subsiteRepository) ListAllAuditLogs(ctx context.Context, filter service.SubsiteAuditFilter) ([]service.SubsiteAuditLog, *pagination.PaginationResult, error) {
	return r.listAuditLogsInternal(ctx, nil, filter)
}

// --- Cross-table Scoped Helpers (M1–M4) ---

func (r *subsiteRepository) BindUserSubsiteIfEmpty(ctx context.Context, userID, subsiteID int64) (bool, error) {
	if r == nil || userID <= 0 || subsiteID <= 0 {
		return false, nil
	}
	if entTx := dbent.TxFromContext(ctx); entTx != nil {
		return bindUserSubsiteIfEmptyExec(ctx, entTx, userID, subsiteID)
	}
	if r.db == nil {
		return false, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin bind user subsite tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	bound, err := bindUserSubsiteIfEmptyExec(ctx, tx, userID, subsiteID)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit bind user subsite tx: %w", err)
	}
	return bound, nil
}

func bindUserSubsiteIfEmptyExec(ctx context.Context, tx subsiteSQLExecutor, userID, subsiteID int64) (bool, error) {
	res, err := tx.ExecContext(ctx,
		`UPDATE users SET subsite_id = $2, subsite_bound_at = COALESCE(subsite_bound_at, NOW()), updated_at = NOW()
		  WHERE id = $1 AND subsite_id IS NULL AND deleted_at IS NULL`,
		userID, subsiteID,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if err := invalidateSubsiteUsageRollupsForSubsitesTx(ctx, tx, []int64{subsiteID}); err != nil {
			return false, fmt.Errorf("invalidate subsite usage rollups on bind: %w", err)
		}
	}
	return n > 0, nil
}

func (r *subsiteRepository) GetUserSubsiteID(ctx context.Context, userID int64) (*int64, error) {
	if r == nil || userID <= 0 {
		return nil, nil
	}
	var sid sql.NullInt64
	if entTx := dbent.TxFromContext(ctx); entTx != nil {
		rows, err := entTx.QueryContext(ctx, `SELECT subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL`, userID)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return nil, err
			}
			return nil, nil
		}
		if err := rows.Scan(&sid); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	} else {
		if r.db == nil {
			return nil, nil
		}
		err := r.db.QueryRowContext(ctx, `SELECT subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&sid)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil
			}
			return nil, err
		}
	}
	if !sid.Valid {
		return nil, nil
	}
	v := sid.Int64
	return &v, nil
}

func (r *subsiteRepository) loadAllowedGroupsSQL(ctx context.Context, userIDs []int64) (map[int64][]int64, error) {
	out := make(map[int64][]int64, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT user_id, group_id FROM user_allowed_groups WHERE user_id = ANY($1) ORDER BY user_id ASC, group_id ASC`,
		pq.Array(userIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid, gid int64
		if err := rows.Scan(&uid, &gid); err != nil {
			return nil, err
		}
		out[uid] = append(out[uid], gid)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) ListSubsiteUsers(ctx context.Context, subsiteID int64, filter service.SubsiteUserFilter) ([]service.SubsiteUserSummary, *pagination.PaginationResult, error) {
	where := []string{"u.subsite_id = $1", "u.deleted_at IS NULL"}
	args := []any{subsiteID}
	if st := strings.TrimSpace(filter.Status); st != "" {
		args = append(args, st)
		where = append(where, fmt.Sprintf("u.status = $%d", len(args)))
	}
	if filter.ExcludeDisabled {
		args = append(args, service.StatusDisabled)
		where = append(where, fmt.Sprintf("u.status <> $%d", len(args)))
	}
	if filter.ExcludeUnrecharged {
		where = append(where, `(GREATEST(COALESCE(u.total_recharged, 0) - COALESCE(refund_agg.refunded_amount, 0), 0) > 0 OR COALESCE(transfer_agg.owner_transfer_in, 0) > 0 OR COALESCE(redeem_agg.owner_redeem_in, 0) > 0)`)
	}
	if filter.BalanceDisabled != nil {
		args = append(args, *filter.BalanceDisabled)
		where = append(where, fmt.Sprintf("u.balance_disabled = $%d", len(args)))
	}
	countJoinSQL, selectJoinSQL, baseOrderBy := subsiteUserListJoinsAndOrder(filter.SortBy, filter.SortOrder, filter.ExcludeUnrecharged)
	orderBy := baseOrderBy
	if search := strings.TrimSpace(filter.Search); search != "" {
		pattern := "%" + escapeSQLLike(search) + "%"
		args = append(args, pattern)
		p := len(args)
		if parsedID, ok := parsePositiveSearchID(search); ok {
			args = append(args, parsedID)
			idPos := len(args)
			where = append(where, fmt.Sprintf(`(u.id = $%d OR u.email ILIKE $%d ESCAPE '\' OR u.username ILIKE $%d ESCAPE '\')`, idPos, p, p))
			orderBy = fmt.Sprintf(`(u.id = $%d) DESC, %s`, idPos, baseOrderBy)
		} else {
			where = append(where, fmt.Sprintf(`(u.email ILIKE $%d ESCAPE '\' OR u.username ILIKE $%d ESCAPE '\')`, p, p))
		}
	}
	whereSQL := strings.Join(where, " AND ")

	var total int64
	if err := r.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM users u%s WHERE %s`, countJoinSQL, whereSQL), args...).Scan(&total); err != nil {
		return nil, nil, err
	}
	args = append(args, filter.Limit(), filter.Offset())
	rows, err := r.db.QueryContext(ctx,
		fmt.Sprintf(`SELECT u.id, u.email, COALESCE(u.username, ''), u.status, u.balance_disabled,
		                    u.balance::double precision, u.total_recharged::double precision,
		                    u.restrict_public_groups, u.subsite_id, u.last_login_at, u.last_active_at, u.created_at,
		                    COALESCE(n.note, '')
		               FROM users u
		               LEFT JOIN subsite_user_notes n ON n.subsite_id = $1 AND n.user_id = u.id%s
		              WHERE %s
		              ORDER BY %s
		              LIMIT $%d OFFSET $%d`, selectJoinSQL, whereSQL, orderBy, len(args)-1, len(args)),
		args...,
	)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUserSummary, 0)
	ids := make([]int64, 0)
	for rows.Next() {
		var u service.SubsiteUserSummary
		var lastLogin, lastActive sql.NullTime
		if err := rows.Scan(&u.ID, &u.Email, &u.Username, &u.Status, &u.BalanceDisabled, &u.Balance, &u.TotalRecharged, &u.RestrictPublicGroups, &u.SubsiteID, &lastLogin, &lastActive, &u.CreatedAt, &u.Note); err != nil {
			return nil, nil, err
		}
		if lastLogin.Valid {
			t := lastLogin.Time
			u.LastLoginAt = &t
		}
		if lastActive.Valid {
			t := lastActive.Time
			u.LastActiveAt = &t
		}
		u.AllowedGroups = []int64{}
		out = append(out, u)
		ids = append(ids, u.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	groupMap, err := r.loadAllowedGroupsSQL(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	r.enrichSubsiteUserSummaries(ctx, subsiteID, out, ids, groupMap)
	return out, paginationResultFromTotal(total, filter.PaginationParams), nil
}

func (r *subsiteRepository) enrichSubsiteUserSummaries(ctx context.Context, subsiteID int64, users []service.SubsiteUserSummary, ids []int64, groupMap map[int64][]int64) {
	if len(users) == 0 {
		return
	}
	// 1. Pre-aggregated usage stats from usage_dashboard_hourly_users (NEVER scan usage_logs).
	type userAgg struct {
		spent    float64
		requests int64
		lastAt   *time.Time
	}
	usageMap := make(map[int64]userAgg, len(ids))
	if rows, err := r.db.QueryContext(ctx,
		`SELECT user_id,
		        COALESCE(SUM(actual_cost), 0)::double precision,
		        COALESCE(SUM(total_requests), 0),
		        MAX(bucket_start)
		   FROM usage_dashboard_hourly_users
		  WHERE user_id = ANY($1)
		  GROUP BY user_id`,
		pq.Array(ids),
	); err == nil {
		for rows.Next() {
			var uid, reqs int64
			var spent float64
			var maxBucket sql.NullTime
			if rows.Scan(&uid, &spent, &reqs, &maxBucket) == nil {
				agg := userAgg{spent: spent, requests: reqs}
				if maxBucket.Valid {
					t := maxBucket.Time
					agg.lastAt = &t
				}
				usageMap[uid] = agg
			}
		}
		_ = rows.Close()
	}

	// 2. Active/non-deleted API keys count & exact latest API call timestamp per user.
	keyCountMap := make(map[int64]int64, len(ids))
	keyLastUsedMap := make(map[int64]*time.Time, len(ids))
	if rows, err := r.db.QueryContext(ctx,
		`SELECT user_id, COUNT(*), MAX(last_used_at) FROM api_keys WHERE user_id = ANY($1) AND deleted_at IS NULL GROUP BY user_id`,
		pq.Array(ids),
	); err == nil {
		for rows.Next() {
			var uid, cnt int64
			var lastUsed sql.NullTime
			if rows.Scan(&uid, &cnt, &lastUsed) == nil {
				keyCountMap[uid] = cnt
				if lastUsed.Valid {
					t := lastUsed.Time
					keyLastUsedMap[uid] = &t
				}
			}
		}
		_ = rows.Close()
	}

	// 3. Per-user subsite group rate overrides.
	rateMap := make(map[int64]map[int64]float64, len(ids))
	if rows, err := r.db.QueryContext(ctx,
		`SELECT user_id, group_id, rate_multiplier::double precision
		   FROM subsite_user_group_rates
		  WHERE subsite_id = $1 AND user_id = ANY($2)`,
		subsiteID, pq.Array(ids),
	); err == nil {
		for rows.Next() {
			var uid, gid int64
			var rate float64
			if rows.Scan(&uid, &gid, &rate) == nil {
				if rateMap[uid] == nil {
					rateMap[uid] = make(map[int64]float64)
				}
				rateMap[uid][gid] = rate
			}
		}
		_ = rows.Close()
	}

	// 4. Bonus wallet balances + Channel B owner net-funded / max clawback caps.
	bonusMap := r.queryDecimalMapByUserID(ctx,
		`SELECT user_id, COALESCE(balance, 0)::text
		   FROM subsite_bonus_wallets
		  WHERE subsite_id = $1 AND user_id = ANY($2)`,
		subsiteID, pq.Array(ids),
	)
	transferMap := r.queryDecimalMapByUserID(ctx,
		`SELECT user_id, COALESCE(SUM(-spread_amount), 0)::text
		   FROM subsite_commission_ledger
		  WHERE subsite_id = $1
		    AND user_id = ANY($2)
		    AND source_type = 'sub_user_transfer'
		    AND status = 'settled'
		    AND spread_amount < 0
		  GROUP BY user_id`,
		subsiteID, pq.Array(ids),
	)
	redeemMap := r.queryDecimalMapByUserID(ctx,
		`SELECT used_by, COALESCE(SUM(value), 0)::text
		   FROM redeem_codes
		  WHERE subsite_id = $1
		    AND used_by = ANY($2)
		    AND status = 'used'
		    AND type = 'balance'
		    AND value > 0
		  GROUP BY used_by`,
		subsiteID, pq.Array(ids),
	)
	// Historical debt repaid by owner-issued balance redeem codes (redeem_service ->
	// payDownUserDebt -> user_debt_clawbacks). Those absorbed amounts never entered
	// users.total_recharged, so we exclude them when subtracting owner_redeem_in from
	// users.total_recharged to recover self-recharged funding without under-reporting.
	redeemDebtMap := r.queryDecimalMapByUserID(ctx,
		`SELECT c.user_id, COALESCE(SUM(c.amount), 0)::text
		   FROM user_debt_clawbacks AS c
		   JOIN LATERAL (
		       SELECT rc.subsite_id, rc.type
		         FROM redeem_codes AS rc
		        WHERE rc.used_by = c.user_id
		          AND rc.used_at >= c.created_at - INTERVAL '60 seconds'
		          AND rc.used_at <= c.created_at + INTERVAL '60 seconds'
		          AND rc.status = 'used'
		          AND rc.type IN ('balance', 'payment_balance')
		          AND rc.value = c.credit_amount
		          AND (
		              CASE
		                  WHEN COALESCE(rc.code_prefix, '') <> '' THEN
		                      CASE
		                          WHEN LENGTH(BTRIM(rc.code_prefix)) >= 4 THEN LEFT(BTRIM(rc.code_prefix), 4) || '****'
		                          ELSE '****'
		                      END
		                  WHEN LENGTH(BTRIM(COALESCE(rc.code, ''))) >= 8 THEN LEFT(BTRIM(rc.code), 4) || '****'
		                  ELSE '****'
		              END
		          ) = c.source_id
		        ORDER BY ABS(EXTRACT(EPOCH FROM (c.created_at - rc.used_at))) ASC, rc.id ASC
		        LIMIT 1
		   ) AS matched ON TRUE
		  WHERE c.user_id = ANY($2)
		    AND c.source = 'redeem_code'
		    AND matched.subsite_id = $1
		    AND matched.type = 'balance'
		  GROUP BY c.user_id`,
		subsiteID, pq.Array(ids),
	)
	clawbackMap := r.queryDecimalMapByUserID(ctx,
		`SELECT c.user_id,
		        COALESCE(SUM(GREATEST(
		            c.debt_offset + c.owner_refunded - COALESCE((
		                SELECT SUM(o.amount)
		                  FROM subsite_online_order_clawbacks o
		                 WHERE o.clawback_id = c.id
		            ), 0),
		            0
		        )), 0)::text
		   FROM subsite_offline_clawbacks c
		  WHERE c.subsite_id = $1
		    AND c.user_id = ANY($2)
		    AND c.channel = 'balance'
		  GROUP BY c.user_id`,
		subsiteID, pq.Array(ids),
	)
	unsettledMap := r.queryDecimalMapByUserID(ctx,
		`SELECT s.user_id,
		        COALESCE(SUM(
		            CASE
		                WHEN s.status IN (0, 1) AND s.expires_at > NOW() THEN s.hold_usd
		                WHEN s.status = 2 AND COALESCE(s.request_fingerprint, '') NOT LIKE 'pg-direct-hold:%' THEN s.amount_usd
		                WHEN s.status = 3 THEN s.amount_usd
		                ELSE 0
		            END
		        ), 0)::text
		   FROM billing_balance_settlements AS s
		  WHERE s.user_id = ANY($1)
		    AND s.team_id IS NULL
		    AND s.status IN (0, 1, 2, 3)
		    AND s.user_id > 0
		  GROUP BY s.user_id`,
		pq.Array(ids),
	)
	refundedMap, _ := service.QuerySettledBalanceRefundTotalsByUserIDs(ctx, r.db, ids)
	grossRechargedByID := make(map[int64]float64, len(users))

	for i := range users {
		uid := users[i].ID
		if gids, ok := groupMap[uid]; ok {
			users[i].AllowedGroups = gids
		}
		var usageLastAt *time.Time
		if agg, ok := usageMap[uid]; ok {
			users[i].TotalSpent = agg.spent
			users[i].TotalRequests = agg.requests
			usageLastAt = agg.lastAt
		}
		users[i].LastActiveAt = maxTimePtr(
			users[i].LastActiveAt,
			users[i].LastLoginAt,
			usageLastAt,
			keyLastUsedMap[uid],
		)
		users[i].APIKeysCount = keyCountMap[uid]
		if rm, ok := rateMap[uid]; ok {
			users[i].GroupRates = rm
		} else {
			users[i].GroupRates = map[int64]float64{}
		}

		bonusDec := subsiteTrunc8(bonusMap[uid])
		if bonusDec.IsNegative() {
			bonusDec = decimal.Zero
		}
		users[i].BonusBalance, _ = bonusDec.Float64()

		grossTotalRecharged := users[i].TotalRecharged
		grossRechargedByID[uid] = grossTotalRecharged
		refundedDec := refundedMap[uid]
		netTotalRecharged, refundedF := service.NetRechargedAmount(grossTotalRecharged, refundedDec)
		users[i].TotalRecharged = netTotalRecharged
		users[i].RefundedAmount = refundedF

		breakdown, netFunded := computeSubsiteUserFundingBreakdown(
			grossTotalRecharged,
			transferMap[uid],
			redeemMap[uid],
			redeemDebtMap[uid],
			clawbackMap[uid],
			refundedDec,
		)
		users[i].OwnerNetFunded = breakdown.OwnerNetFunded
		users[i].FundingBreakdown = breakdown

		withdrawable := subsiteTrunc8(decimal.NewFromFloat(users[i].Balance).Sub(unsettledMap[uid]))
		if withdrawable.IsNegative() {
			withdrawable = decimal.Zero
		}
		maxRefundable := withdrawable
		if netFunded.LessThan(maxRefundable) {
			maxRefundable = netFunded
		}
		users[i].MaxRefundableClawback, _ = maxRefundable.Float64()
		users[i].MaxBalanceClawback, _ = withdrawable.Float64()
	}

	r.enrichSubsiteUsersSoftDeleteEligibility(ctx, subsiteID, users, grossRechargedByID, unsettledMap)
}

func subsiteUserListJoinsAndOrder(sortBy, sortOrder string, excludeUnrecharged bool) (countJoinSQL, selectJoinSQL, orderBy string) {
	dir := "DESC"
	if strings.EqualFold(strings.TrimSpace(sortOrder), pagination.SortOrderAsc) {
		dir = "ASC"
	}

	const refundJoinSQL = `
		               LEFT JOIN (
		                   SELECT po.user_id,
		                          COALESCE(SUM(
		                              CASE
		                                  WHEN po.status = 'REFUNDED' THEN
		                                      CASE WHEN COALESCE(po.refund_amount, 0) > 0 THEN LEAST(GREATEST(po.amount, 0), po.refund_amount) ELSE GREATEST(po.amount, 0) END
		                                  WHEN po.status = 'PARTIALLY_REFUNDED' THEN
		                                      LEAST(GREATEST(po.amount, 0), GREATEST(COALESCE(po.refund_amount, 0), 0))
		                                  ELSE 0
		                              END
		                          ), 0) AS refunded_amount
		                     FROM payment_orders po
		                    WHERE po.order_type = 'balance'
		                      AND po.status IN ('REFUNDED', 'PARTIALLY_REFUNDED')
		                      AND po.user_id IN (SELECT id FROM users WHERE subsite_id = $1 AND deleted_at IS NULL)
		                    GROUP BY po.user_id
		               ) refund_agg ON refund_agg.user_id = u.id`

	const totalFundedJoinSQL = refundJoinSQL + `
		               LEFT JOIN (
		                   SELECT user_id, COALESCE(SUM(-spread_amount), 0) AS owner_transfer_in
		                     FROM subsite_commission_ledger
		                    WHERE subsite_id = $1
		                      AND source_type = 'sub_user_transfer'
		                      AND status = 'settled'
		                      AND spread_amount < 0
		                    GROUP BY user_id
		               ) transfer_agg ON transfer_agg.user_id = u.id
		               LEFT JOIN (
		                   SELECT used_by AS user_id, COALESCE(SUM(value), 0) AS owner_redeem_in
		                     FROM redeem_codes
		                    WHERE subsite_id = $1
		                      AND status = 'used'
		                      AND type = 'balance'
		                      AND value > 0
		                    GROUP BY used_by
		               ) redeem_agg ON redeem_agg.user_id = u.id`

	const totalSpentJoinSQL = `
		               LEFT JOIN (
		                   SELECT udhu.user_id, COALESCE(SUM(udhu.actual_cost), 0) AS total_spent
		                     FROM usage_dashboard_hourly_users udhu
		                    WHERE udhu.user_id IN (SELECT id FROM users WHERE subsite_id = $1 AND deleted_at IS NULL)
		                    GROUP BY udhu.user_id
		               ) spend_agg ON spend_agg.user_id = u.id`

	const lastActiveKeyJoinSQL = `
		               LEFT JOIN (
		                   SELECT ak.user_id, MAX(ak.last_used_at) AS last_key_used_at
		                     FROM api_keys ak
		                    WHERE ak.user_id IN (SELECT id FROM users WHERE subsite_id = $1 AND deleted_at IS NULL)
		                      AND ak.deleted_at IS NULL
		                    GROUP BY ak.user_id
		               ) active_key_agg ON active_key_agg.user_id = u.id`

	if excludeUnrecharged {
		countJoinSQL = totalFundedJoinSQL
	}

	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "id":
		return countJoinSQL, countJoinSQL, "u.id " + dir
	case "email", "user":
		return countJoinSQL, countJoinSQL, fmt.Sprintf("u.email %s, u.id %s", dir, dir)
	case "username":
		return countJoinSQL, countJoinSQL, fmt.Sprintf("COALESCE(u.username, '') %s, u.id %s", dir, dir)
	case "status":
		return countJoinSQL, countJoinSQL, fmt.Sprintf("u.status %s, u.id %s", dir, dir)
	case "balance":
		return countJoinSQL, countJoinSQL, fmt.Sprintf("u.balance %s, u.id %s", dir, dir)
	case "created_at":
		return countJoinSQL, countJoinSQL, fmt.Sprintf("u.created_at %s, u.id %s", dir, dir)
	case "last_login_at":
		return countJoinSQL, countJoinSQL, fmt.Sprintf("u.last_login_at %s NULLS LAST, u.id %s", dir, dir)
	case "last_active_at":
		expr := "GREATEST(u.last_active_at, u.last_login_at, active_key_agg.last_key_used_at)"
		if excludeUnrecharged {
			return countJoinSQL, totalFundedJoinSQL + lastActiveKeyJoinSQL, fmt.Sprintf("%s %s NULLS LAST, u.id %s", expr, dir, dir)
		}
		return "", lastActiveKeyJoinSQL, fmt.Sprintf("%s %s NULLS LAST, u.id %s", expr, dir, dir)
	case "total_recharged":
		expr := "GREATEST(COALESCE(u.total_recharged, 0) - COALESCE(refund_agg.refunded_amount, 0), 0)"
		if excludeUnrecharged {
			return countJoinSQL, totalFundedJoinSQL, fmt.Sprintf("%s %s, u.id %s", expr, dir, dir)
		}
		return "", refundJoinSQL, fmt.Sprintf("%s %s, u.id %s", expr, dir, dir)
	case "total_funded", "funding_breakdown":
		expr := "(GREATEST(GREATEST(COALESCE(u.total_recharged, 0) - COALESCE(refund_agg.refunded_amount, 0), 0) - COALESCE(redeem_agg.owner_redeem_in, 0), 0) + COALESCE(transfer_agg.owner_transfer_in, 0) + COALESCE(redeem_agg.owner_redeem_in, 0))"
		return countJoinSQL, totalFundedJoinSQL, fmt.Sprintf("%s %s, u.id %s", expr, dir, dir)
	case "total_spent", "usage":
		expr := "COALESCE(spend_agg.total_spent, 0)"
		if excludeUnrecharged {
			return countJoinSQL, totalFundedJoinSQL + totalSpentJoinSQL, fmt.Sprintf("%s %s, u.id %s", expr, dir, dir)
		}
		return "", totalSpentJoinSQL, fmt.Sprintf("%s %s, u.id %s", expr, dir, dir)
	default:
		return countJoinSQL, countJoinSQL, "u.id " + dir
	}
}

func computeSubsiteUserFundingBreakdown(
	totalRecharged float64,
	transferIn, redeemIn, redeemDebtRepaid, clawbackOut decimal.Decimal,
	refundedOpt ...decimal.Decimal,
) (service.SubsiteUserFundingBreakdown, decimal.Decimal) {
	transferDec := subsiteTrunc8(transferIn)
	if transferDec.IsNegative() {
		transferDec = decimal.Zero
	}
	redeemDec := subsiteTrunc8(redeemIn)
	if redeemDec.IsNegative() {
		redeemDec = decimal.Zero
	}
	redeemDebtDec := subsiteTrunc8(redeemDebtRepaid)
	if redeemDebtDec.IsNegative() {
		redeemDebtDec = decimal.Zero
	}
	if redeemDebtDec.GreaterThan(redeemDec) {
		redeemDebtDec = redeemDec
	}
	clawbackDec := subsiteTrunc8(clawbackOut)
	if clawbackDec.IsNegative() {
		clawbackDec = decimal.Zero
	}
	var refundedDec decimal.Decimal
	if len(refundedOpt) > 0 {
		refundedDec = subsiteTrunc8(refundedOpt[0])
		if refundedDec.IsNegative() {
			refundedDec = decimal.Zero
		}
	}

	netFunded := subsiteTrunc8(transferDec.Add(redeemDec).Sub(clawbackDec))
	if netFunded.IsNegative() {
		netFunded = decimal.Zero
	}

	var totalRechargedDec decimal.Decimal
	if !math.IsNaN(totalRecharged) && !math.IsInf(totalRecharged, 0) && totalRecharged > 0 {
		totalRechargedDec = subsiteTrunc8(decimal.NewFromFloat(totalRecharged))
	}
	netTotalRechargedDec := subsiteTrunc8(totalRechargedDec.Sub(refundedDec))
	if netTotalRechargedDec.IsNegative() {
		netTotalRechargedDec = decimal.Zero
	}
	// users.total_recharged receives only the balance-credited remainder (value - debt_repaid)
	// of redeemed subsite balance codes via redeem_service -> payDownUserDebt -> UpdateBalance.
	// Subtract settled balance-order refunds and ownerRedeemCredited so owner redeem codes are
	// never double-counted, refunded payments are deducted, and debt-repaid portions never
	// under-report user_recharged or total_funded on mixed users.
	ownerRedeemCreditedDec := subsiteTrunc8(redeemDec.Sub(redeemDebtDec))
	userRechargedDec := subsiteTrunc8(netTotalRechargedDec.Sub(ownerRedeemCreditedDec))
	if userRechargedDec.IsNegative() {
		userRechargedDec = decimal.Zero
	}
	totalFundedDec := subsiteTrunc8(userRechargedDec.Add(transferDec).Add(redeemDec))

	ownerTransferInF, _ := transferDec.Float64()
	ownerRedeemInF, _ := redeemDec.Float64()
	ownerClawbackOutF, _ := clawbackDec.Float64()
	ownerNetFundedF, _ := netFunded.Float64()
	userRechargedF, _ := userRechargedDec.Float64()
	refundedF, _ := refundedDec.Float64()
	totalFundedF, _ := totalFundedDec.Float64()

	return service.SubsiteUserFundingBreakdown{
		OwnerTransferIn:  ownerTransferInF,
		OwnerRedeemIn:    ownerRedeemInF,
		OwnerClawbackOut: ownerClawbackOutF,
		OwnerNetFunded:   ownerNetFundedF,
		UserRecharged:    userRechargedF,
		RefundedAmount:   refundedF,
		TotalFunded:      totalFundedF,
	}, netFunded
}

func maxTimePtr(candidates ...*time.Time) *time.Time {
	var best *time.Time
	for _, ts := range candidates {
		if ts == nil || ts.IsZero() {
			continue
		}
		if best == nil || ts.After(*best) {
			t := *ts
			best = &t
		}
	}
	return best
}

func (r *subsiteRepository) GetSubsiteUserByID(ctx context.Context, subsiteID, userID int64) (*service.SubsiteUserSummary, error) {
	var u service.SubsiteUserSummary
	var lastLogin, lastActive sql.NullTime
	err := r.db.QueryRowContext(ctx,
		`SELECT u.id, u.email, COALESCE(u.username, ''), u.status, u.balance_disabled,
		        u.balance::double precision, u.total_recharged::double precision,
		        u.restrict_public_groups, u.subsite_id, u.last_login_at, u.last_active_at, u.created_at,
		        COALESCE(n.note, '')
		   FROM users u
		   LEFT JOIN subsite_user_notes n ON n.subsite_id = $2 AND n.user_id = u.id
		  WHERE u.id = $1 AND u.subsite_id = $2 AND u.deleted_at IS NULL`,
		userID, subsiteID,
	).Scan(&u.ID, &u.Email, &u.Username, &u.Status, &u.BalanceDisabled, &u.Balance, &u.TotalRecharged, &u.RestrictPublicGroups, &u.SubsiteID, &lastLogin, &lastActive, &u.CreatedAt, &u.Note)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteUserNotMember
		}
		return nil, err
	}
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLoginAt = &t
	}
	if lastActive.Valid {
		t := lastActive.Time
		u.LastActiveAt = &t
	}
	u.AllowedGroups = []int64{}
	groupMap, err := r.loadAllowedGroupsSQL(ctx, []int64{u.ID})
	if err != nil {
		return nil, err
	}
	slice := []service.SubsiteUserSummary{u}
	r.enrichSubsiteUserSummaries(ctx, subsiteID, slice, []int64{u.ID}, groupMap)
	return &slice[0], nil
}

func (r *subsiteRepository) GetSubsiteUserByEmail(ctx context.Context, subsiteID int64, email string) (*service.SubsiteUserSummary, error) {
	normalized := strings.TrimSpace(email)
	if normalized == "" {
		return nil, service.ErrSubsiteUserNotMember
	}
	var userID int64
	err := r.db.QueryRowContext(ctx,
		`SELECT id
		   FROM users
		  WHERE subsite_id = $1
		    AND LOWER(email) = LOWER($2)
		    AND deleted_at IS NULL
		  LIMIT 1`,
		subsiteID, normalized,
	).Scan(&userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteUserNotMember
		}
		return nil, err
	}
	return r.GetSubsiteUserByID(ctx, subsiteID, userID)
}

func (r *subsiteRepository) UpdateSubsiteUserNote(ctx context.Context, subsiteID, userID int64, note string, updatedBy int64) error {
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO subsite_user_notes (subsite_id, user_id, note, updated_by)
		 SELECT $1::bigint, u.id, $3::text, NULLIF($4::bigint, 0)
		   FROM users u
		  WHERE u.id = $2
		    AND u.subsite_id = $1
		    AND u.deleted_at IS NULL
		    AND u.role <> 'admin'
		 ON CONFLICT (subsite_id, user_id) DO UPDATE
		 SET note = EXCLUDED.note,
		     updated_by = EXCLUDED.updated_by,
		     updated_at = NOW()`,
		subsiteID, userID, note, updatedBy,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrSubsiteUserNotMember
	}
	return nil
}

func (r *subsiteRepository) ListSubsiteUserNotes(ctx context.Context, subsiteID int64, userIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT user_id, note
		   FROM subsite_user_notes
		  WHERE subsite_id = $1
		    AND user_id = ANY($2)
		    AND note <> ''`,
		subsiteID, pq.Array(userIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid int64
		var note string
		if err := rows.Scan(&uid, &note); err != nil {
			return nil, err
		}
		out[uid] = note
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *subsiteRepository) UpdateSubsiteUserStatus(ctx context.Context, subsiteID, userID int64, status string) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE users SET status = $1, updated_at = NOW()
		  WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL AND role <> 'admin'`,
		status, userID, subsiteID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrSubsiteUserNotMember
	}
	return nil
}

func (r *subsiteRepository) GetUserAllowedGroupIDs(ctx context.Context, userID int64) ([]int64, error) {
	if r == nil || r.db == nil || userID <= 0 {
		return []int64{}, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT group_id FROM user_allowed_groups WHERE user_id = $1 ORDER BY group_id ASC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]int64, 0)
	for rows.Next() {
		var gid int64
		if err := rows.Scan(&gid); err != nil {
			return nil, err
		}
		out = append(out, gid)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) ListUsersAllowedGroupIDs(ctx context.Context, userIDs []int64) (map[int64][]int64, error) {
	out := make(map[int64][]int64)
	if r == nil || r.db == nil || len(userIDs) == 0 {
		return out, nil
	}
	seen := make(map[int64]struct{}, len(userIDs))
	cleaned := make([]int64, 0, len(userIDs))
	for _, uid := range userIDs {
		if uid <= 0 {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		seen[uid] = struct{}{}
		cleaned = append(cleaned, uid)
	}
	if len(cleaned) == 0 {
		return out, nil
	}

	rows, err := r.db.QueryContext(ctx,
		`SELECT user_id, group_id FROM user_allowed_groups WHERE user_id = ANY($1::bigint[]) ORDER BY user_id ASC, group_id ASC`,
		pq.Array(cleaned),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var uid, gid int64
		if err := rows.Scan(&uid, &gid); err != nil {
			return nil, err
		}
		out[uid] = append(out[uid], gid)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) GetUserGroupRateMultipliers(ctx context.Context, userID int64) (map[int64]float64, error) {
	out := make(map[int64]float64)
	if r == nil || r.db == nil || userID <= 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT group_id, rate_multiplier::double precision FROM user_group_rate_multipliers WHERE user_id = $1 AND rate_multiplier > 0`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var gid int64
		var rate float64
		if err := rows.Scan(&gid, &rate); err != nil {
			return nil, err
		}
		if gid > 0 && rate > 0 {
			out[gid] = rate
		}
	}
	return out, rows.Err()
}

func (r *subsiteRepository) ListUsersGroupRateMultipliers(ctx context.Context, userIDs []int64) (map[int64]map[int64]float64, error) {
	out := make(map[int64]map[int64]float64)
	if r == nil || r.db == nil || len(userIDs) == 0 {
		return out, nil
	}
	seen := make(map[int64]struct{}, len(userIDs))
	cleaned := make([]int64, 0, len(userIDs))
	for _, uid := range userIDs {
		if uid <= 0 {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		seen[uid] = struct{}{}
		cleaned = append(cleaned, uid)
	}
	if len(cleaned) == 0 {
		return out, nil
	}

	rows, err := r.db.QueryContext(ctx,
		`SELECT user_id, group_id, rate_multiplier::double precision FROM user_group_rate_multipliers WHERE user_id = ANY($1::bigint[]) AND rate_multiplier > 0`,
		pq.Array(cleaned),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var uid, gid int64
		var rate float64
		if err := rows.Scan(&uid, &gid, &rate); err != nil {
			return nil, err
		}
		if uid <= 0 || gid <= 0 || rate <= 0 {
			continue
		}
		if out[uid] == nil {
			out[uid] = make(map[int64]float64)
		}
		out[uid][gid] = rate
	}
	return out, rows.Err()
}

func (r *subsiteRepository) SetSubsiteUserAllowedGroups(ctx context.Context, subsiteID, userID int64, groupIDs []int64, restrictPublicGroups bool) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`UPDATE users SET restrict_public_groups = $1, updated_at = NOW()
		  WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL AND role <> 'admin'`,
		restrictPublicGroups, userID, subsiteID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrSubsiteUserNotMember
	}
	// N-3: Only replace distributable and this subsite's self-operated groups; preserve
	// non-distributable platform exclusive groups so owner edits cannot wipe platform-assigned
	// exclusive grants, while ensuring distributable exclusive grants are never retained when
	// an owner resets restrict_public_groups.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM user_allowed_groups
		  WHERE user_id = $1
		    AND group_id NOT IN (
		        SELECT g.id FROM groups g
		         WHERE g.deleted_at IS NULL
		           AND g.subsite_id IS NULL
		           AND g.is_exclusive = TRUE
		           AND g.subsite_distributable = FALSE
		    )`,
		userID,
	); err != nil {
		return err
	}
	seen := make(map[int64]struct{}, len(groupIDs))
	for _, gid := range groupIDs {
		if gid <= 0 {
			continue
		}
		if _, dup := seen[gid]; dup {
			continue
		}
		seen[gid] = struct{}{}
		// Lock the matching group row with FOR SHARE so this insert serializes with
		// distribution/exclusive revocation's FOR UPDATE lock and cannot outlive a concurrent revoke.
		if _, err := tx.ExecContext(ctx,
			`WITH locked_group AS (
				SELECT g.id
				  FROM groups g
				 WHERE g.id = $2
				   AND g.deleted_at IS NULL
				   AND g.status = 'active'
				   AND COALESCE(g.subscription_type, '') <> 'subscription'
				   AND (
				       g.subsite_id = $3
				       OR (
				           g.subsite_id IS NULL
				           AND g.subsite_distributable = TRUE
				           AND (
				               g.is_exclusive = FALSE
				               OR EXISTS (
				                   SELECT 1 FROM subsites s
				                   JOIN user_allowed_groups owner_uag
				                     ON owner_uag.user_id = s.owner_user_id AND owner_uag.group_id = g.id
				                  WHERE s.id = $3
				               )
				           )
				       )
				   )
				 FOR SHARE OF g
			)
			INSERT INTO user_allowed_groups (user_id, group_id)
			SELECT $1, id FROM locked_group
			ON CONFLICT DO NOTHING`,
			userID, gid, subsiteID,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *subsiteRepository) ListActiveSelfOperatedGroupIDsBySubsite(ctx context.Context, subsiteID int64) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id
		   FROM groups
		  WHERE deleted_at IS NULL
		    AND subsite_id = $1
		    AND status = 'active'
		    AND COALESCE(subscription_type, '') <> 'subscription'
		  ORDER BY sort_order ASC, id ASC`,
		subsiteID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *subsiteRepository) ListDistributableGroups(ctx context.Context) ([]service.SubsiteDistributableGroup, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, name, COALESCE(description, ''), platform, status, COALESCE(subscription_type, ''),
		        rate_multiplier::double precision, subsite_distributable, is_exclusive,
		        subsite_min_rate_multiplier::double precision,
		        allow_image_generation, allow_batch_image_generation,
		        image_rate_independent, image_rate_multiplier::double precision,
		        image_price_1k::double precision, image_price_2k::double precision, image_price_4k::double precision
		   FROM groups
		  WHERE deleted_at IS NULL AND subsite_id IS NULL AND status = 'active' AND subsite_distributable = TRUE
		    AND COALESCE(subscription_type, '') <> 'subscription'
		  ORDER BY sort_order ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteDistributableGroup, 0)
	for rows.Next() {
		var g service.SubsiteDistributableGroup
		var minRate, price1K, price2K, price4K sql.NullFloat64
		if err := rows.Scan(
			&g.ID, &g.Name, &g.Description, &g.Platform, &g.Status, &g.SubscriptionType,
			&g.RateMultiplier, &g.SubsiteDistributable, &g.IsExclusive, &minRate,
			&g.AllowImageGeneration, &g.AllowBatchImageGeneration,
			&g.ImageRateIndependent, &g.ImageRateMultiplier,
			&price1K, &price2K, &price4K,
		); err != nil {
			return nil, err
		}
		if minRate.Valid && minRate.Float64 > 0 {
			v := minRate.Float64
			g.SubsiteMinRateMultiplier = &v
		}
		if price1K.Valid {
			v := price1K.Float64
			g.ImagePrice1K = &v
		}
		if price2K.Valid {
			v := price2K.Float64
			g.ImagePrice2K = &v
		}
		if price4K.Valid {
			v := price4K.Float64
			g.ImagePrice4K = &v
		}
		g.ImageConfigKnown = true
		g.FloorRateMultiplier = service.ComputeSubsiteFloorRate(g.RateMultiplier, g.SubsiteMinRateMultiplier)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) ListAllGroupsForSubsiteAdmin(ctx context.Context) ([]service.SubsiteDistributableGroup, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT g.id, g.name, COALESCE(g.description, ''), g.platform, g.status, COALESCE(g.subscription_type, ''),
		        g.rate_multiplier::double precision, g.subsite_distributable, g.is_exclusive,
		        g.subsite_min_rate_multiplier::double precision,
		        g.allow_image_generation, g.allow_batch_image_generation,
		        g.image_rate_independent, g.image_rate_multiplier::double precision,
		        g.image_price_1k::double precision, g.image_price_2k::double precision, g.image_price_4k::double precision,
		        (SELECT COUNT(*)
		           FROM subsite_group_configs sgc
		           JOIN subsites s ON s.id = sgc.subsite_id
		          WHERE sgc.group_id = g.id
		            AND sgc.enabled = TRUE
		            AND s.status = 'active'
		            AND (
		                g.is_exclusive = FALSE
		                OR EXISTS (
		                    SELECT 1 FROM user_allowed_groups owner_uag
		                     WHERE owner_uag.user_id = s.owner_user_id
		                       AND owner_uag.group_id = g.id
		                )
		            )) AS active_subsites_count
		   FROM groups g
		  WHERE g.deleted_at IS NULL
		    AND g.subsite_id IS NULL
		    AND (COALESCE(g.subscription_type, '') <> 'subscription' OR g.subsite_distributable = TRUE)
		  ORDER BY g.sort_order ASC, g.id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteDistributableGroup, 0)
	for rows.Next() {
		var g service.SubsiteDistributableGroup
		var minRate, price1K, price2K, price4K sql.NullFloat64
		if err := rows.Scan(
			&g.ID, &g.Name, &g.Description, &g.Platform, &g.Status, &g.SubscriptionType,
			&g.RateMultiplier, &g.SubsiteDistributable, &g.IsExclusive, &minRate,
			&g.AllowImageGeneration, &g.AllowBatchImageGeneration,
			&g.ImageRateIndependent, &g.ImageRateMultiplier,
			&price1K, &price2K, &price4K,
			&g.ActiveSubsitesCount,
		); err != nil {
			return nil, err
		}
		if minRate.Valid && minRate.Float64 > 0 {
			v := minRate.Float64
			g.SubsiteMinRateMultiplier = &v
		}
		if price1K.Valid {
			v := price1K.Float64
			g.ImagePrice1K = &v
		}
		if price2K.Valid {
			v := price2K.Float64
			g.ImagePrice2K = &v
		}
		if price4K.Valid {
			v := price4K.Float64
			g.ImagePrice4K = &v
		}
		g.ImageConfigKnown = true
		g.FloorRateMultiplier = service.ComputeSubsiteFloorRate(g.RateMultiplier, g.SubsiteMinRateMultiplier)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) RevokeUnauthorizedExclusiveGroupsForSubsite(ctx context.Context, subsiteID int64, groupIDs []int64) ([]int64, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil, nil
	}
	cleaned := make([]int64, 0, len(groupIDs))
	seen := make(map[int64]struct{}, len(groupIDs))
	for _, gid := range groupIDs {
		if gid <= 0 {
			continue
		}
		if _, dup := seen[gid]; dup {
			continue
		}
		seen[gid] = struct{}{}
		cleaned = append(cleaned, gid)
	}
	if len(groupIDs) > 0 && len(cleaned) == 0 {
		return nil, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock matching distributable exclusive groups in ascending ID order so concurrent
	// SetSubsiteUserAllowedGroups (FOR SHARE OF g) serializes cleanly. Non-distributable
	// exclusive groups (subsite_distributable = FALSE) are platform-managed and preserved.
	var lockRows *sql.Rows
	if len(cleaned) > 0 {
		lockRows, err = tx.QueryContext(ctx,
			`SELECT g.id
			   FROM groups g
			  WHERE g.id = ANY($1)
			    AND g.deleted_at IS NULL
			    AND g.is_exclusive = TRUE
			    AND g.subsite_distributable = TRUE
			    AND NOT EXISTS (
			        SELECT 1 FROM subsites s
			        JOIN user_allowed_groups owner_uag
			          ON owner_uag.user_id = s.owner_user_id AND owner_uag.group_id = g.id
			       WHERE s.id = $2
			    )
			  ORDER BY g.id ASC
			  FOR UPDATE OF g`,
			pq.Array(cleaned), subsiteID,
		)
	} else {
		// Reconcile every distributable exclusive group the owner does not hold in
		// persisted user_allowed_groups (eliminating pre-write snapshot races).
		lockRows, err = tx.QueryContext(ctx,
			`SELECT g.id
			   FROM groups g
			  WHERE g.deleted_at IS NULL
			    AND g.is_exclusive = TRUE
			    AND g.subsite_distributable = TRUE
			    AND NOT EXISTS (
			        SELECT 1 FROM subsites s
			        JOIN user_allowed_groups owner_uag
			          ON owner_uag.user_id = s.owner_user_id AND owner_uag.group_id = g.id
			       WHERE s.id = $1
			    )
			  ORDER BY g.id ASC
			  FOR UPDATE OF g`,
			subsiteID,
		)
	}
	if err != nil {
		return nil, err
	}
	unauthorizedIDs := make([]int64, 0, len(cleaned))
	for lockRows.Next() {
		var gid int64
		if scanErr := lockRows.Scan(&gid); scanErr != nil {
			_ = lockRows.Close()
			return nil, scanErr
		}
		unauthorizedIDs = append(unauthorizedIDs, gid)
	}
	if rErr := lockRows.Err(); rErr != nil {
		_ = lockRows.Close()
		return nil, rErr
	}
	_ = lockRows.Close()

	if len(unauthorizedIDs) == 0 {
		return nil, tx.Commit()
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_group_configs
		    SET enabled = FALSE, updated_at = NOW()
		  WHERE subsite_id = $1 AND group_id = ANY($2) AND enabled = TRUE`,
		subsiteID, pq.Array(unauthorizedIDs),
	); err != nil {
		return nil, err
	}

	// Revoke distributable exclusive grants across all non-admin subsite members
	// regardless of restrict_public_groups so an owner cannot bypass cleanup by
	// flipping restrict_public_groups = FALSE.
	rows, err := tx.QueryContext(ctx,
		`DELETE FROM user_allowed_groups uag
		  USING users u
		  WHERE uag.user_id = u.id
		    AND u.subsite_id = $1
		    AND u.role <> 'admin'
		    AND uag.group_id = ANY($2)
		 RETURNING uag.user_id`,
		subsiteID, pq.Array(unauthorizedIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	revoked := make([]int64, 0)
	revokedSeen := make(map[int64]struct{})
	for rows.Next() {
		var uid int64
		if scanErr := rows.Scan(&uid); scanErr != nil {
			return nil, scanErr
		}
		if _, dup := revokedSeen[uid]; !dup {
			revokedSeen[uid] = struct{}{}
			revoked = append(revoked, uid)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return revoked, nil
}

func (r *subsiteRepository) RevokeUnauthorizedExclusiveGroupOnSubsites(ctx context.Context, groupID int64) ([]int64, error) {
	if r == nil || r.db == nil || groupID <= 0 {
		return nil, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var isExclusive, subsiteDistributable bool
	if err := tx.QueryRowContext(ctx,
		`SELECT is_exclusive, subsite_distributable FROM groups WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		groupID,
	).Scan(&isExclusive, &subsiteDistributable); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, tx.Commit()
		}
		return nil, err
	}
	if !isExclusive || !subsiteDistributable {
		return nil, tx.Commit()
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_group_configs sgc
		    SET enabled = FALSE, updated_at = NOW()
		   FROM subsites s
		  WHERE sgc.subsite_id = s.id
		    AND sgc.group_id = $1
		    AND sgc.enabled = TRUE
		    AND NOT EXISTS (
		        SELECT 1 FROM user_allowed_groups owner_uag
		         WHERE owner_uag.user_id = s.owner_user_id
		           AND owner_uag.group_id = $1
		    )`,
		groupID,
	); err != nil {
		return nil, err
	}

	rows, err := tx.QueryContext(ctx,
		`DELETE FROM user_allowed_groups uag
		  USING users u, subsites s
		  WHERE uag.user_id = u.id
		    AND u.subsite_id = s.id
		    AND u.role <> 'admin'
		    AND uag.group_id = $1
		    AND NOT EXISTS (
		        SELECT 1 FROM user_allowed_groups owner_uag
		         WHERE owner_uag.user_id = s.owner_user_id
		           AND owner_uag.group_id = $1
		    )
		 RETURNING uag.user_id`,
		groupID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	revoked := make([]int64, 0)
	revokedSeen := make(map[int64]struct{})
	for rows.Next() {
		var uid int64
		if scanErr := rows.Scan(&uid); scanErr != nil {
			return nil, scanErr
		}
		if _, dup := revokedSeen[uid]; !dup {
			revokedSeen[uid] = struct{}{}
			revoked = append(revoked, uid)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return revoked, nil
}

func updateGroupSubsiteDistributionTx(
	ctx context.Context,
	tx *sql.Tx,
	groupID int64,
	distributable bool,
	minRateMultiplier *float64,
) ([]int64, error) {
	var wasDistributable bool
	var subscriptionType string
	err := tx.QueryRowContext(ctx,
		`SELECT subsite_distributable, COALESCE(subscription_type, '')
		   FROM groups
		  WHERE id = $1 AND deleted_at IS NULL
		  FOR UPDATE`,
		groupID,
	).Scan(&wasDistributable, &subscriptionType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrGroupNotFound
	}
	if err != nil {
		return nil, err
	}
	if distributable && strings.EqualFold(strings.TrimSpace(subscriptionType), service.SubscriptionTypeSubscription) {
		return nil, service.ErrGroupNotFound
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE groups
		    SET subsite_distributable = $1, subsite_min_rate_multiplier = $2, updated_at = NOW()
		  WHERE id = $3 AND deleted_at IS NULL AND (NOT $1 OR COALESCE(subscription_type, '') <> 'subscription')`,
		distributable, minRateMultiplier, groupID,
	)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, service.ErrGroupNotFound
	}
	if !wasDistributable || distributable {
		return nil, nil
	}
	// Revoke owner-managed allowlist grants (subsite users with restrict_public_groups=true)
	// when disabling distribution on a previously distributable group so owner-created grants
	// on distributable exclusive groups cannot survive revocation. Direct platform-admin grants
	// on never-distributable exclusive groups or unrestricted subsite users are preserved.
	rows, err := tx.QueryContext(ctx,
		`DELETE FROM user_allowed_groups uag
		  USING users u
		  WHERE uag.user_id = u.id
		    AND uag.group_id = $1
		    AND u.subsite_id IS NOT NULL
		    AND u.restrict_public_groups = TRUE
		 RETURNING uag.user_id`,
		groupID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var revoked []int64
	for rows.Next() {
		var uid int64
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		revoked = append(revoked, uid)
	}
	return revoked, rows.Err()
}

func (r *subsiteRepository) UpdateGroupSubsiteDistribution(ctx context.Context, groupID int64, distributable bool, minRateMultiplier *float64) error {
	_, err := r.UpdateGroupSubsiteDistributionWithRevoke(ctx, groupID, distributable, minRateMultiplier)
	return err
}

func (r *subsiteRepository) UpdateGroupSubsiteDistributionWithRevoke(ctx context.Context, groupID int64, distributable bool, minRateMultiplier *float64) ([]int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	revoked, err := updateGroupSubsiteDistributionTx(ctx, tx, groupID, distributable, minRateMultiplier)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return revoked, nil
}

func (r *subsiteRepository) BatchUpdateGroupSubsiteDistribution(ctx context.Context, items []service.SubsiteDistributableGroupBatchUpdateItem) error {
	_, err := r.BatchUpdateGroupSubsiteDistributionWithRevoke(ctx, items)
	return err
}

func (r *subsiteRepository) BatchUpdateGroupSubsiteDistributionWithRevoke(ctx context.Context, items []service.SubsiteDistributableGroupBatchUpdateItem) ([]int64, error) {
	if len(items) == 0 {
		return nil, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	seen := make(map[int64]struct{})
	var allRevoked []int64
	for _, item := range items {
		revoked, err := updateGroupSubsiteDistributionTx(ctx, tx, item.GroupID, item.SubsiteDistributable, item.SubsiteMinRateMultiplier)
		if err != nil {
			return nil, err
		}
		for _, uid := range revoked {
			if _, ok := seen[uid]; !ok {
				seen[uid] = struct{}{}
				allRevoked = append(allRevoked, uid)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return allRevoked, nil
}

func (r *subsiteRepository) ListSubsiteAnnouncements(ctx context.Context, subsiteID int64, params pagination.PaginationParams) ([]service.Announcement, *pagination.PaginationResult, error) {
	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM announcements WHERE subsite_id = $1`, subsiteID).Scan(&total); err != nil {
		return nil, nil, err
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, title, content, status, notify_mode, targeting, starts_at, ends_at,
		        created_by, updated_by, subsite_id, show_on_subsites, created_at, updated_at
		   FROM announcements
		  WHERE subsite_id = $1
		  ORDER BY id DESC
		  LIMIT $2 OFFSET $3`,
		subsiteID, params.Limit(), params.Offset(),
	)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.Announcement, 0)
	for rows.Next() {
		var a service.Announcement
		var targetingRaw []byte
		var startsAt, endsAt sql.NullTime
		var createdBy, updatedBy, sid sql.NullInt64
		if err := rows.Scan(&a.ID, &a.Title, &a.Content, &a.Status, &a.NotifyMode, &targetingRaw, &startsAt, &endsAt, &createdBy, &updatedBy, &sid, &a.ShowOnSubsites, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, nil, err
		}
		if len(targetingRaw) > 0 {
			var t domain.AnnouncementTargeting
			if json.Unmarshal(targetingRaw, &t) == nil {
				a.Targeting = t
			}
		}
		if startsAt.Valid {
			t := startsAt.Time
			a.StartsAt = &t
		}
		if endsAt.Valid {
			t := endsAt.Time
			a.EndsAt = &t
		}
		if createdBy.Valid {
			v := createdBy.Int64
			a.CreatedBy = &v
		}
		if updatedBy.Valid {
			v := updatedBy.Int64
			a.UpdatedBy = &v
		}
		if sid.Valid {
			v := sid.Int64
			a.SubsiteID = &v
		}
		out = append(out, a)
	}
	return out, paginationResultFromTotal(total, params), rows.Err()
}

func (r *subsiteRepository) ListSubsitePaymentOrders(ctx context.Context, subsiteID int64, filter service.SubsiteOrderFilter) ([]service.SubsitePaymentOrderSummary, *pagination.PaginationResult, error) {
	where := []string{
		"po.subsite_id = $1",
		"u.subsite_id = $1",
		"u.role <> 'admin'",
		"po.user_id <> (SELECT owner_user_id FROM subsites WHERE id = $1)",
	}
	args := []any{subsiteID}
	if st := strings.ToUpper(strings.TrimSpace(filter.Status)); st != "" {
		args = append(args, st)
		where = append(where, fmt.Sprintf("po.status = $%d", len(args)))
	}
	if pt := strings.TrimSpace(filter.PaymentType); pt != "" {
		args = append(args, pt)
		where = append(where, fmt.Sprintf("po.payment_type = $%d", len(args)))
	}
	if ot := strings.TrimSpace(filter.OrderType); ot != "" {
		args = append(args, ot)
		where = append(where, fmt.Sprintf("po.order_type = $%d", len(args)))
	}
	if filter.UserID != nil && *filter.UserID > 0 {
		args = append(args, *filter.UserID)
		where = append(where, fmt.Sprintf("po.user_id = $%d", len(args)))
	}
	if filter.StartTime != nil {
		args = append(args, filter.StartTime.UTC())
		where = append(where, fmt.Sprintf("po.created_at >= $%d", len(args)))
	}
	if filter.EndTime != nil {
		args = append(args, filter.EndTime.UTC())
		where = append(where, fmt.Sprintf("po.created_at < $%d", len(args)))
	}
	if search := truncateSubsiteTicketPreview(strings.TrimSpace(filter.Search), 128); search != "" {
		pattern := "%" + escapeSQLLike(search) + "%"
		args = append(args, pattern)
		p := len(args)
		where = append(where, fmt.Sprintf(`(po.out_trade_no ILIKE $%d ESCAPE '\' OR po.user_email ILIKE $%d ESCAPE '\' OR COALESCE(po.user_name, '') ILIKE $%d ESCAPE '\')`, p, p, p))
	}
	whereSQL := strings.Join(where, " AND ")

	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM payment_orders po JOIN users u ON u.id = po.user_id WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, nil, err
	}
	dataWhereSQL := whereSQL
	dataArgs := append([]any(nil), args...)
	offset := filter.Offset()
	if filter.BeforeCreatedAt != nil && filter.BeforeID != nil && *filter.BeforeID > 0 {
		dataArgs = append(dataArgs, filter.BeforeCreatedAt.UTC(), *filter.BeforeID)
		dataWhereSQL += fmt.Sprintf(" AND (po.created_at, po.id) < ($%d, $%d)", len(dataArgs)-1, len(dataArgs))
		offset = 0
	}
	dataArgs = append(dataArgs, filter.Limit(), offset)
	rows, err := r.db.QueryContext(ctx,
		fmt.Sprintf(`SELECT po.id, po.subsite_id, po.user_id, po.user_email, COALESCE(po.user_name, ''),
		                    po.out_trade_no, po.order_type, po.payment_type,
		                    COALESCE(NULLIF(po.provider_snapshot->>'currency', ''), ''),
		                    po.amount::double precision, po.pay_amount::double precision, po.fee_rate::double precision,
		                    po.status, po.refund_amount::double precision, po.refund_reason, po.refund_at,
		                    po.force_refund, po.refund_requested_at, po.refund_request_reason, po.refund_requested_by,
		                    po.plan_id, po.subscription_group_id, po.subscription_days,
		                    po.expires_at, po.paid_at, po.completed_at, po.failed_at, po.failed_reason, po.created_at
		               FROM payment_orders po
		               JOIN users u ON u.id = po.user_id
		              WHERE %s
		              ORDER BY po.created_at DESC, po.id DESC
		              LIMIT $%d OFFSET $%d`, dataWhereSQL, len(dataArgs)-1, len(dataArgs)),
		dataArgs...,
	)
	if err != nil {
		return nil, nil, err
	}

	out := make([]service.SubsitePaymentOrderSummary, 0)
	orderIDs := make([]int64, 0)
	for rows.Next() {
		o, scanErr := scanSubsitePaymentOrderSummary(rows, false)
		if scanErr != nil {
			_ = rows.Close()
			return nil, nil, scanErr
		}
		out = append(out, o)
		orderIDs = append(orderIDs, o.ID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, err
	}
	_ = rows.Close()

	if len(orderIDs) > 0 {
		revRows, revErr := r.db.QueryContext(ctx,
			`SELECT order_id, COALESCE(SUM(reversed_amount), 0)::double precision
			   FROM subsite_commission_ledger
			  WHERE subsite_id = $1
			    AND source_type = $2
			    AND order_id = ANY($3)
			  GROUP BY order_id`,
			subsiteID, service.SubsiteLedgerSourceRefundReversal, pq.Array(orderIDs),
		)
		if revErr != nil {
			return nil, nil, revErr
		}
		revMap := make(map[int64]float64, len(orderIDs))
		for revRows.Next() {
			var oid int64
			var rev float64
			if scanErr := revRows.Scan(&oid, &rev); scanErr != nil {
				_ = revRows.Close()
				return nil, nil, scanErr
			}
			revMap[oid] = rev
		}
		if err := revRows.Err(); err != nil {
			_ = revRows.Close()
			return nil, nil, err
		}
		_ = revRows.Close()
		for i := range out {
			out[i].SubsiteCommissionReversed = revMap[out[i].ID]
		}
		if err := r.hydrateSubsiteOrderRefundMeta(ctx, out, orderIDs); err != nil {
			return nil, nil, err
		}
	}

	return out, paginationResultFromTotal(total, filter.PaginationParams), nil
}

func (r *subsiteRepository) GetSubsitePaymentOrderByID(ctx context.Context, subsiteID, ownerUserID, orderID int64) (*service.SubsitePaymentOrderSummary, error) {
	if subsiteID <= 0 || ownerUserID <= 0 || orderID <= 0 {
		return nil, service.ErrSubsiteOrderNotFound
	}
	row := r.db.QueryRowContext(ctx,
		`SELECT po.id, po.subsite_id, po.user_id, po.user_email, COALESCE(po.user_name, ''),
		        po.out_trade_no, po.order_type, po.payment_type,
		        COALESCE(NULLIF(po.provider_snapshot->>'currency', ''), ''),
		        po.amount::double precision, po.pay_amount::double precision, po.fee_rate::double precision,
		        po.status, po.refund_amount::double precision, po.refund_reason, po.refund_at,
		        po.force_refund, po.refund_requested_at, po.refund_request_reason, po.refund_requested_by,
		        po.plan_id, po.subscription_group_id, po.subscription_days,
		        po.expires_at, po.paid_at, po.completed_at, po.failed_at, po.failed_reason, po.created_at,
		        u.balance::double precision, u.role
		   FROM payment_orders po
		   JOIN users u ON u.id = po.user_id
		  WHERE po.id = $1
		    AND po.subsite_id = $2
		    AND u.subsite_id = $2
		    AND u.role <> 'admin'
		    AND po.user_id <> $3`,
		orderID, subsiteID, ownerUserID,
	)
	o, err := scanSubsitePaymentOrderSummary(row, true)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteOrderNotFound
		}
		return nil, err
	}
	var reversed float64
	if revErr := r.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(reversed_amount), 0)::double precision
		   FROM subsite_commission_ledger
		  WHERE subsite_id = $1
		    AND source_type = $2
		    AND order_id = $3`,
		subsiteID, service.SubsiteLedgerSourceRefundReversal, orderID,
	).Scan(&reversed); revErr != nil {
		return nil, revErr
	}
	o.SubsiteCommissionReversed = reversed
	slice := []service.SubsitePaymentOrderSummary{o}
	if err := r.hydrateSubsiteOrderRefundMeta(ctx, slice, []int64{o.ID}); err != nil {
		return nil, err
	}
	return &slice[0], nil
}

func (r *subsiteRepository) hydrateSubsiteOrderRefundMeta(ctx context.Context, orders []service.SubsitePaymentOrderSummary, orderIDs []int64) error {
	if r == nil || r.db == nil || len(orders) == 0 || len(orderIDs) == 0 {
		return nil
	}
	orderIDStrs := make([]string, 0, len(orderIDs))
	for _, id := range orderIDs {
		if id > 0 {
			orderIDStrs = append(orderIDStrs, strconv.FormatInt(id, 10))
		}
	}
	if len(orderIDStrs) == 0 {
		return nil
	}

	rows, err := r.db.QueryContext(ctx,
		`SELECT id, order_id, action, detail, created_at
		   FROM payment_audit_logs
		  WHERE order_id = ANY($1)
		    AND (
		      action = 'REFUND_REQUESTED' OR action LIKE 'REFUND_REQUESTED\_%' ESCAPE '\'
		      OR action = 'REFUND_REJECTED' OR action LIKE 'REFUND_REJECTED\_%' ESCAPE '\'
		      OR action = 'REFUND_SUCCESS' OR action LIKE 'REFUND_SUCCESS\_%' ESCAPE '\'
		    )
		  ORDER BY id DESC`,
		pq.Array(orderIDStrs),
	)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	sumSettled := make(map[int64]float64, len(orderIDs))
	maxCumulative := make(map[int64]float64, len(orderIDs))
	latestDecision := make(map[int64]string, len(orderIDs))
	activeReqAuditIDMap := make(map[int64]int64, len(orderIDs))
	rejectedAtMap := make(map[int64]time.Time, len(orderIDs))
	rejectReasonMap := make(map[int64]string, len(orderIDs))

	for rows.Next() {
		var (
			auditID                int64
			oidStr, action, detail string
			createdAt              time.Time
		)
		if scanErr := rows.Scan(&auditID, &oidStr, &action, &detail, &createdAt); scanErr != nil {
			return scanErr
		}
		oid, parseErr := strconv.ParseInt(strings.TrimSpace(oidStr), 10, 64)
		if parseErr != nil || oid <= 0 {
			continue
		}
		switch {
		case action == "REFUND_SUCCESS" || strings.HasPrefix(action, "REFUND_SUCCESS_"):
			var d struct {
				RefundAmount           float64 `json:"refundAmount"`
				CumulativeRefundAmount float64 `json:"cumulativeRefundAmount"`
			}
			if json.Unmarshal([]byte(detail), &d) == nil {
				if d.RefundAmount > 0 {
					sumSettled[oid] += d.RefundAmount
				}
				if d.CumulativeRefundAmount > maxCumulative[oid] {
					maxCumulative[oid] = d.CumulativeRefundAmount
				}
			}
			if _, ok := latestDecision[oid]; !ok {
				latestDecision[oid] = "approved"
			}
		case action == "REFUND_REQUESTED" || strings.HasPrefix(action, "REFUND_REQUESTED_"):
			if _, ok := latestDecision[oid]; !ok {
				latestDecision[oid] = "pending"
				activeReqAuditIDMap[oid] = auditID
			}
		case action == "REFUND_REJECTED" || strings.HasPrefix(action, "REFUND_REJECTED_"):
			if _, ok := latestDecision[oid]; !ok {
				latestDecision[oid] = "rejected"
				rejectedAtMap[oid] = createdAt
				var d struct {
					Reason string `json:"reason"`
				}
				if json.Unmarshal([]byte(detail), &d) == nil {
					if clean := service.SanitizeSubsitePlainText(d.Reason, 500); clean != "" {
						rejectReasonMap[oid] = clean
					}
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for i := range orders {
		oid := orders[i].ID
		settled := math.Max(sumSettled[oid], maxCumulative[oid])
		if settled == 0 && (orders[i].Status == service.OrderStatusPartiallyRefunded || orders[i].Status == service.OrderStatusRefunded) && orders[i].RefundAmount > 0 {
			settled = orders[i].RefundAmount
		}
		orders[i].SettledRefundAmount = settled

		decision := latestDecision[oid]
		if orders[i].Status == service.OrderStatusRefundRequested {
			decision = "pending"
			orders[i].ActiveRequestAuditID = activeReqAuditIDMap[oid]
		} else {
			orders[i].ActiveRequestAuditID = 0
			if decision == "" && (orders[i].Status == service.OrderStatusPartiallyRefunded || orders[i].Status == service.OrderStatusRefunded) {
				decision = "approved"
			}
		}
		orders[i].RefundDecision = decision
		if decision == "rejected" {
			if ts, ok := rejectedAtMap[oid]; ok {
				t := ts
				orders[i].RefundRejectedAt = &t
			}
			if rs, ok := rejectReasonMap[oid]; ok && rs != "" {
				rCopy := rs
				orders[i].RefundRejectReason = &rCopy
			}
		} else {
			orders[i].RefundRejectedAt = nil
			orders[i].RefundRejectReason = nil
		}
	}
	return nil
}

type subsiteSQLRowScanner interface {
	Scan(dest ...any) error
}

func scanSubsitePaymentOrderSummary(scanner subsiteSQLRowScanner, withUserBalance bool) (service.SubsitePaymentOrderSummary, error) {
	var (
		o                   service.SubsitePaymentOrderSummary
		subsiteID           sql.NullInt64
		refundReason        sql.NullString
		refundAt            sql.NullTime
		refundRequestedAt   sql.NullTime
		refundRequestReason sql.NullString
		refundRequestedBy   sql.NullString
		planID              sql.NullInt64
		subscriptionGroupID sql.NullInt64
		subscriptionDays    sql.NullInt64
		paidAt              sql.NullTime
		completedAt         sql.NullTime
		failedAt            sql.NullTime
		failedReason        sql.NullString
		userBalance         sql.NullFloat64
		userRole            sql.NullString
	)
	dest := []any{
		&o.ID, &subsiteID, &o.UserID, &o.UserEmail, &o.UserName,
		&o.OutTradeNo, &o.OrderType, &o.PaymentType, &o.Currency,
		&o.Amount, &o.PayAmount, &o.FeeRate,
		&o.Status, &o.RefundAmount, &refundReason, &refundAt,
		&o.ForceRefund, &refundRequestedAt, &refundRequestReason, &refundRequestedBy,
		&planID, &subscriptionGroupID, &subscriptionDays,
		&o.ExpiresAt, &paidAt, &completedAt, &failedAt, &failedReason, &o.CreatedAt,
	}
	if withUserBalance {
		dest = append(dest, &userBalance, &userRole)
	}
	if err := scanner.Scan(dest...); err != nil {
		return service.SubsitePaymentOrderSummary{}, err
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		o.SubsiteID = &v
	}
	if o.Currency == "" {
		o.Currency = defaultOrderCurrencyFromPaymentType(o.PaymentType)
	}
	if refundReason.Valid {
		v := refundReason.String
		o.RefundReason = &v
	}
	if refundAt.Valid {
		t := refundAt.Time
		o.RefundAt = &t
	}
	if refundRequestedAt.Valid {
		t := refundRequestedAt.Time
		o.RefundRequestedAt = &t
	}
	if refundRequestReason.Valid {
		v := refundRequestReason.String
		o.RefundRequestReason = &v
	}
	if refundRequestedBy.Valid {
		v := refundRequestedBy.String
		o.RefundRequestedBy = &v
	}
	if planID.Valid {
		v := planID.Int64
		o.PlanID = &v
	}
	if subscriptionGroupID.Valid {
		v := subscriptionGroupID.Int64
		o.SubscriptionGroupID = &v
	}
	if subscriptionDays.Valid {
		v := int(subscriptionDays.Int64)
		o.SubscriptionDays = &v
	}
	if paidAt.Valid {
		t := paidAt.Time
		o.PaidAt = &t
	}
	if completedAt.Valid {
		t := completedAt.Time
		o.CompletedAt = &t
	}
	if failedAt.Valid {
		t := failedAt.Time
		o.FailedAt = &t
	}
	if failedReason.Valid {
		v := failedReason.String
		o.FailedReason = &v
	}
	if withUserBalance {
		if userBalance.Valid {
			v := userBalance.Float64
			o.UserBalance = &v
		}
		o.UserRole = strings.TrimSpace(userRole.String)
	}
	return o, nil
}

func (r *subsiteRepository) GetSubsiteUserUnsettledPersonalSettlements(ctx context.Context, subsiteID, userID int64) (float64, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || userID <= 0 {
		return 0, nil
	}
	var unsettled float64
	if err := r.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(
			CASE
				WHEN s.status IN (0, 1) AND s.expires_at > NOW() THEN s.hold_usd
				WHEN s.status = 2 AND COALESCE(s.request_fingerprint, '') NOT LIKE 'pg-direct-hold:%' THEN s.amount_usd
				WHEN s.status = 3 THEN s.amount_usd
				ELSE 0
			END
		), 0)::double precision
		FROM billing_balance_settlements AS s
		JOIN users AS u ON u.id = s.user_id
		WHERE s.user_id = $1
		  AND u.subsite_id = $2
		  AND s.team_id IS NULL
		  AND s.status IN (0, 1, 2, 3)
		  AND s.user_id > 0
	`, userID, subsiteID).Scan(&unsettled); err != nil {
		return 0, err
	}
	return unsettled, nil
}

func defaultOrderCurrencyFromPaymentType(paymentType string) string {
	pt := strings.ToLower(strings.TrimSpace(paymentType))
	switch {
	case strings.Contains(pt, "crypto"), strings.Contains(pt, "usdt"):
		return "USDT"
	case strings.Contains(pt, "stripe"):
		return "USD"
	default:
		return "CNY"
	}
}

func (r *subsiteRepository) ListSubsiteTickets(ctx context.Context, subsiteID int64, filter service.TicketFilter) ([]service.Ticket, int64, error) {
	where := []string{
		"t.subsite_id = $1",
		"(u.subsite_id = $1 OR t.user_id = (SELECT owner_user_id FROM subsites WHERE id = $1))",
	}
	args := []any{subsiteID}
	if st := strings.TrimSpace(filter.Status); st != "" {
		if st == "active" {
			where = append(where, "t.status <> 'closed'")
		} else {
			args = append(args, st)
			where = append(where, fmt.Sprintf("t.status = $%d", len(args)))
		}
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		if id, err := strconv.ParseInt(strings.TrimPrefix(search, "#"), 10, 64); err == nil && id > 0 {
			args = append(args, id)
			where = append(where, fmt.Sprintf("t.id = $%d", len(args)))
		} else {
			pattern := "%" + escapeSQLLike(search) + "%"
			args = append(args, pattern)
			p := len(args)
			where = append(where, fmt.Sprintf(`(t.subject ILIKE $%d ESCAPE '\' OR COALESCE(u.email, '') ILIKE $%d ESCAPE '\')`, p, p))
		}
	}
	whereSQL := strings.Join(where, " AND ")

	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM support_tickets t JOIN users u ON u.id = t.user_id WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, filter.Limit(), filter.Offset())
	rows, err := r.db.QueryContext(ctx,
		fmt.Sprintf(`SELECT t.id, t.user_id, t.subsite_id, t.subject, t.contact, t.category, t.priority, t.status,
		                    t.assignee_id, COALESCE(u.username, ''), COALESCE(u.email, ''),
		                    t.created_at, t.updated_at, t.last_message_at, t.last_message_preview, t.last_message_id
		               FROM support_tickets t
		               JOIN users u ON u.id = t.user_id
		              WHERE %s
		              ORDER BY t.last_message_at DESC, t.id DESC
		              LIMIT $%d OFFSET $%d`, whereSQL, len(args)-1, len(args)),
		args...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.Ticket, 0)
	for rows.Next() {
		var tk service.Ticket
		var sid, assigneeID sql.NullInt64
		if err := rows.Scan(
			&tk.ID, &tk.UserID, &sid, &tk.Subject, &tk.Contact, &tk.Category, &tk.Priority, &tk.Status,
			&assigneeID, &tk.UserName, &tk.UserEmail, &tk.CreatedAt, &tk.UpdatedAt, &tk.LastMessageAt,
			&tk.LastMessagePreview, &tk.LastMessageID,
		); err != nil {
			return nil, 0, err
		}
		if sid.Valid {
			v := sid.Int64
			tk.SubsiteID = &v
		}
		if assigneeID.Valid {
			v := assigneeID.Int64
			tk.AssigneeID = &v
		}
		out = append(out, tk)
	}
	return out, total, rows.Err()
}

func (r *subsiteRepository) ListSubsiteRedeemCodes(ctx context.Context, subsiteID int64, filter service.SubsiteRedeemCodeFilter) ([]service.SubsiteRedeemCodeSummary, *pagination.PaginationResult, error) {
	where := []string{"rc.subsite_id = $1", "rc.type <> 'crypto_revoke'"}
	args := []any{subsiteID}
	if ct := strings.TrimSpace(filter.CodeType); ct != "" {
		args = append(args, ct)
		where = append(where, fmt.Sprintf("rc.type = $%d", len(args)))
	}
	if ex := strings.TrimSpace(filter.ExcludeCodeType); ex != "" {
		args = append(args, ex)
		where = append(where, fmt.Sprintf("rc.type <> $%d", len(args)))
	}
	switch st := strings.TrimSpace(filter.Status); st {
	case "expired":
		where = append(where, "rc.status = 'unused' AND rc.expires_at IS NOT NULL AND rc.expires_at < NOW()")
	case "unused":
		where = append(where, "rc.status = 'unused' AND (rc.expires_at IS NULL OR rc.expires_at >= NOW())")
	case "":
		// no status filter
	default:
		args = append(args, st)
		where = append(where, fmt.Sprintf("rc.status = $%d", len(args)))
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		normalized := service.NormalizeRedeemCode(search)
		codeHash := service.HashRedeemCode(normalized)
		prefixPattern := escapeSQLLike(search) + "%"
		notesPattern := "%" + escapeSQLLike(search) + "%"
		args = append(args, codeHash, normalized, prefixPattern, notesPattern)
		where = append(where, fmt.Sprintf(`(rc.code_hash = $%d OR rc.code = $%d OR COALESCE(rc.code_prefix, '') ILIKE $%d ESCAPE '\' OR COALESCE(rc.notes, '') ILIKE $%d ESCAPE '\' OR COALESCE(u.email, '') ILIKE $%d ESCAPE '\')`, len(args)-3, len(args)-2, len(args)-1, len(args), len(args)))
	}
	whereSQL := strings.Join(where, " AND ")

	fromJoin := `FROM redeem_codes rc LEFT JOIN users u ON u.id = rc.used_by`
	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) `+fromJoin+` WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, nil, err
	}
	args = append(args, filter.Limit(), filter.Offset())
	rows, err := r.db.QueryContext(ctx,
		fmt.Sprintf(`SELECT rc.id, COALESCE(rc.code_prefix, ''), rc.type, rc.value::double precision, rc.status,
		                    rc.used_by, COALESCE(u.email, ''), rc.used_at, COALESCE(rc.notes, ''),
		                    COALESCE(rc.source_ref, ''), rc.subsite_id, rc.created_at, rc.expires_at
		               %s
		              WHERE %s
		              ORDER BY rc.id DESC
		              LIMIT $%d OFFSET $%d`, fromJoin, whereSQL, len(args)-1, len(args)),
		args...,
	)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteRedeemCodeSummary, 0)
	for rows.Next() {
		var c service.SubsiteRedeemCodeSummary
		var usedBy sql.NullInt64
		var usedAt, expiresAt sql.NullTime
		if err := rows.Scan(&c.ID, &c.CodePrefix, &c.Type, &c.Value, &c.Status, &usedBy, &c.UsedByEmail, &usedAt, &c.Notes, &c.SourceRef, &c.SubsiteID, &c.CreatedAt, &expiresAt); err != nil {
			return nil, nil, err
		}
		if usedBy.Valid {
			v := usedBy.Int64
			c.UsedBy = &v
		}
		if usedAt.Valid {
			t := usedAt.Time
			c.UsedAt = &t
		}
		if expiresAt.Valid {
			t := expiresAt.Time
			c.ExpiresAt = &t
		}
		out = append(out, c)
	}
	return out, paginationResultFromTotal(total, filter.PaginationParams), rows.Err()
}

const subsiteRedeemLookupBaseSQL = `SELECT rc.id, COALESCE(rc.code_prefix, ''), rc.type, rc.value::double precision, rc.status,
	       rc.used_by, COALESCE(u.username, ''), COALESCE(u.email, ''), rc.used_at, COALESCE(rc.notes, ''),
	       COALESCE(rc.source_ref, ''), rc.subsite_id, rc.created_at, rc.expires_at
	  FROM redeem_codes rc
	  LEFT JOIN users u ON u.id = rc.used_by
	 WHERE rc.subsite_id = $1
	   AND rc.type NOT IN ('crypto_revoke', 'invoice_fee', 'invoice_fee_refund', 'payment_balance', 'admin_balance', 'admin_concurrency')`

func (r *subsiteRepository) scanSubsiteRedeemCodeLookupRow(row *sql.Row) (*service.SubsiteRedeemCodeSummary, error) {
	var c service.SubsiteRedeemCodeSummary
	var usedBy sql.NullInt64
	var usedAt, expiresAt sql.NullTime
	if err := row.Scan(
		&c.ID, &c.CodePrefix, &c.Type, &c.Value, &c.Status,
		&usedBy, &c.UsedByUsername, &c.UsedByEmail, &usedAt, &c.Notes,
		&c.SourceRef, &c.SubsiteID, &c.CreatedAt, &expiresAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrRedeemCodeNotFound
		}
		return nil, err
	}
	if usedBy.Valid {
		v := usedBy.Int64
		c.UsedBy = &v
	}
	if usedAt.Valid {
		t := usedAt.Time
		c.UsedAt = &t
	}
	if expiresAt.Valid {
		t := expiresAt.Time
		c.ExpiresAt = &t
	}
	return &c, nil
}

// LookupSubsiteRedeemCodeByPlaintext resolves a redeem code scoped strictly to subsiteID.
// Mirrors RedeemCodeRepository.GetByCode: hash-first on the indexed code_hash column,
// falling back to the legacy plaintext code column only for pre-backfill rows.
func (r *subsiteRepository) LookupSubsiteRedeemCodeByPlaintext(ctx context.Context, subsiteID int64, codeHash, plaintext string) (*service.SubsiteRedeemCodeSummary, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil, service.ErrRedeemCodeNotFound
	}
	codeHash = strings.TrimSpace(codeHash)
	plaintext = service.NormalizeRedeemCode(plaintext)
	if codeHash == "" && plaintext == "" {
		return nil, service.ErrRedeemCodeNotFound
	}
	if codeHash != "" {
		item, err := r.scanSubsiteRedeemCodeLookupRow(r.db.QueryRowContext(
			ctx,
			subsiteRedeemLookupBaseSQL+` AND rc.code_hash = $2 LIMIT 1`,
			subsiteID, codeHash,
		))
		if err == nil {
			return item, nil
		}
		if !errors.Is(err, service.ErrRedeemCodeNotFound) {
			return nil, err
		}
	}
	if plaintext != "" {
		return r.scanSubsiteRedeemCodeLookupRow(r.db.QueryRowContext(
			ctx,
			subsiteRedeemLookupBaseSQL+` AND rc.code = $2 LIMIT 1`,
			subsiteID, plaintext,
		))
	}
	return nil, service.ErrRedeemCodeNotFound
}

func (r *subsiteRepository) SetPaymentOrderSubsiteID(ctx context.Context, orderID, subsiteID int64) error {
	if r == nil || r.db == nil || orderID <= 0 || subsiteID <= 0 {
		return nil
	}
	_, err := r.db.ExecContext(ctx,
		`UPDATE payment_orders SET subsite_id = $2, updated_at = NOW() WHERE id = $1 AND subsite_id IS NULL`,
		orderID, subsiteID,
	)
	return err
}

func escapeSQLLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// --- Wave 2 (M3/M4) Repository Extensions ---

func (r *subsiteRepository) SumUserEarnedSpreadSince(ctx context.Context, subsiteID, userID int64, since time.Time) (decimal.Decimal, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || userID <= 0 {
		return decimal.Zero, nil
	}
	var raw string
	err := r.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(GREATEST(0, spread_amount - reversed_amount)), 0)::text
		   FROM subsite_commission_ledger
		  WHERE subsite_id = $1
		    AND user_id = $2
		    AND funding_scope = 'personal'
		    AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
		    AND spread_amount > 0
		    AND status IN ('frozen', 'thawed')
		    AND created_at >= $3`,
		subsiteID, userID, since.UTC(),
	).Scan(&raw)
	if err != nil {
		return decimal.Zero, err
	}
	return subsiteTrunc8(subsiteParseDecimal(raw)), nil
}

func (r *subsiteRepository) GetSubsiteRedeemCodeFundingSource(ctx context.Context, subsiteID, codeID int64) (string, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || codeID <= 0 {
		return "", service.ErrRedeemCodeNotFound
	}
	var sourceRef string
	err := r.db.QueryRowContext(ctx,
		`SELECT COALESCE(source_ref, '') FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance'`,
		codeID, subsiteID,
	).Scan(&sourceRef)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", service.ErrRedeemCodeNotFound
		}
		return "", err
	}
	return parseSubsiteRedeemCodeFundingSource(subsiteID, sourceRef)
}

func (r *subsiteRepository) CountOpenSubsiteTickets(ctx context.Context, subsiteID int64) (int64, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return 0, nil
	}
	var cnt int64
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*)
		   FROM support_tickets t
		   JOIN users u ON u.id = t.user_id
		  WHERE t.subsite_id = $1
		    AND (u.subsite_id = $1 OR t.user_id = (SELECT owner_user_id FROM subsites WHERE id = $1))
		    AND t.status NOT IN ('resolved', 'closed')`,
		subsiteID,
	).Scan(&cnt)
	return cnt, err
}

func (r *subsiteRepository) GetSubsiteTicketDetail(ctx context.Context, subsiteID, ownerUserID, ticketID int64) (*service.SubsiteTicketDetail, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || ticketID <= 0 {
		return nil, service.ErrTicketNotFound
	}
	var tk service.Ticket
	var sid, assigneeID sql.NullInt64
	err := r.db.QueryRowContext(ctx,
		`SELECT t.id, t.user_id, t.subsite_id, t.subject, t.contact, t.category, t.priority, t.status,
		        t.assignee_id, COALESCE(u.username, ''), COALESCE(u.email, ''),
		        t.created_at, t.updated_at, t.last_message_at, t.last_message_preview, t.last_message_id
		   FROM support_tickets t
		   JOIN users u ON u.id = t.user_id
		  WHERE t.id = $1
		    AND t.subsite_id = $2
		    AND (u.subsite_id = $2 OR t.user_id = $3)`,
		ticketID, subsiteID, ownerUserID,
	).Scan(
		&tk.ID, &tk.UserID, &sid, &tk.Subject, &tk.Contact, &tk.Category, &tk.Priority, &tk.Status,
		&assigneeID, &tk.UserName, &tk.UserEmail, &tk.CreatedAt, &tk.UpdatedAt, &tk.LastMessageAt,
		&tk.LastMessagePreview, &tk.LastMessageID,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrTicketNotFound
		}
		return nil, err
	}
	if sid.Valid {
		v := sid.Int64
		tk.SubsiteID = &v
	}
	if assigneeID.Valid {
		v := assigneeID.Int64
		tk.AssigneeID = &v
	}

	rows, err := r.db.QueryContext(ctx,
		`SELECT m.id, COALESCE(m.author_id, 0), m.author_role, COALESCE(NULLIF(u.username, ''), u.email, ''), m.content, COALESCE(m.event_data, '{}'::jsonb), m.created_at
		   FROM support_ticket_messages m
		   LEFT JOIN users u ON u.id = m.author_id
		  WHERE m.ticket_id = $1 AND m.kind = 'reply'
		  ORDER BY m.id ASC`,
		ticketID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	msgs := make([]service.SubsiteTicketMessageItem, 0)
	attachmentMsgIDs := make([]int64, 0)
	msgIndexByID := make(map[int64]int)
	for rows.Next() {
		var item service.SubsiteTicketMessageItem
		var eventDataRaw []byte
		if err := rows.Scan(&item.ID, &item.SenderID, &item.SenderRole, &item.SenderName, &item.Content, &eventDataRaw, &item.CreatedAt); err != nil {
			return nil, err
		}
		if ownerUserID > 0 && item.SenderID == ownerUserID {
			item.SenderRole = "subsite_owner"
		}
		if len(eventDataRaw) > 0 {
			var eventData map[string]any
			if json.Unmarshal(eventDataRaw, &eventData) == nil && len(eventData) > 0 {
				if imageOnly, ok := eventData["image_only"].(bool); ok && imageOnly {
					item.ImageOnly = true
				}
				if hasAttachments, ok := eventData["has_attachments"].(bool); ok && hasAttachments {
					msgIndexByID[item.ID] = len(msgs)
					attachmentMsgIDs = append(attachmentMsgIDs, item.ID)
				}
			}
		}
		msgs = append(msgs, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(attachmentMsgIDs) > 0 {
		attRows, err := r.db.QueryContext(ctx,
			`SELECT id, ticket_id, message_id, file_name, content_type, size_bytes, width, height, created_at
			   FROM support_ticket_attachments
			  WHERE ticket_id = $1 AND message_id = ANY($2)
			  ORDER BY id ASC`,
			ticketID, pq.Array(attachmentMsgIDs),
		)
		if err != nil {
			return nil, err
		}
		defer func() { _ = attRows.Close() }()
		for attRows.Next() {
			var att service.TicketAttachment
			var attTicketID, attMessageID int64
			if err := attRows.Scan(&att.ID, &attTicketID, &attMessageID, &att.FileName, &att.ContentType, &att.SizeBytes, &att.Width, &att.Height, &att.CreatedAt); err != nil {
				return nil, err
			}
			att.TicketID = &attTicketID
			att.MessageID = &attMessageID
			if idx, ok := msgIndexByID[attMessageID]; ok {
				msgs[idx].Attachments = append(msgs[idx].Attachments, att)
			}
		}
		if err := attRows.Err(); err != nil {
			return nil, err
		}
	}
	return &service.SubsiteTicketDetail{Ticket: tk, Messages: msgs}, nil
}

func truncateSubsiteTicketPreview(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func formatSubsiteTicketPreview(content string, hasAttachments, imageOnly bool) string {
	previewText := content
	if hasAttachments && !imageOnly {
		previewText = service.TicketImageOnlyContent + " " + previewText
	}
	return truncateSubsiteTicketPreview(previewText, 120)
}

func marshalSubsiteTicketAttachmentEventData(hasAttachments, imageOnly bool) (string, error) {
	if !hasAttachments {
		return "{}", nil
	}
	data := map[string]any{"has_attachments": true}
	if imageOnly {
		data["image_only"] = true
	}
	b, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func bindSubsiteTicketMessageAttachments(ctx context.Context, tx *sql.Tx, ticketID, messageID, uploaderID int64, attachmentIDs []int64) ([]service.TicketAttachment, error) {
	if len(attachmentIDs) == 0 {
		return nil, nil
	}
	if uploaderID <= 0 || ticketID <= 0 || messageID <= 0 {
		return nil, service.ErrTicketAttachmentInvalid
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE support_ticket_attachments
		    SET ticket_id = $1, message_id = $2
		  WHERE id = ANY($3)
		    AND uploader_id = $4
		    AND message_id IS NULL
		    AND ticket_id IS NULL`,
		ticketID, messageID, pq.Array(attachmentIDs), uploaderID,
	)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != int64(len(attachmentIDs)) {
		return nil, service.ErrTicketAttachmentInvalid
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id, ticket_id, message_id, file_name, content_type, size_bytes, width, height, created_at
		   FROM support_ticket_attachments
		  WHERE ticket_id = $1 AND message_id = $2
		  ORDER BY id ASC`,
		ticketID, messageID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]service.TicketAttachment, 0, len(attachmentIDs))
	for rows.Next() {
		var att service.TicketAttachment
		var tid, mid int64
		if err := rows.Scan(&att.ID, &tid, &mid, &att.FileName, &att.ContentType, &att.SizeBytes, &att.Width, &att.Height, &att.CreatedAt); err != nil {
			return nil, err
		}
		att.TicketID = &tid
		att.MessageID = &mid
		out = append(out, att)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *subsiteRepository) UploadSubsiteTicketAttachment(ctx context.Context, subsiteID, ownerUserID int64, record service.TicketAttachmentRecord) (*service.TicketAttachment, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || ownerUserID <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	// Run expired-orphan cleanup outside the upload transaction so a pending-cap
	// rollback cannot undo cleanup progress.
	if _, err := r.db.ExecContext(ctx, `DELETE FROM support_ticket_attachments
		WHERE id IN (
			SELECT id FROM support_ticket_attachments
			WHERE message_id IS NULL AND created_at < clock_timestamp() - INTERVAL '24 hours'
			ORDER BY created_at ASC
			LIMIT 50
			FOR UPDATE SKIP LOCKED
		)`); err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := ticketTakeRate(ctx, tx, service.TicketActor{UserID: ownerUserID, Admin: true}, "write"); err != nil {
		return nil, err
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM support_ticket_attachments
		WHERE uploader_id = $1 AND message_id IS NULL AND created_at >= clock_timestamp() - INTERVAL '24 hours'`, ownerUserID).Scan(&pending); err != nil {
		return nil, err
	}
	if pending >= service.TicketMaxPendingAttachmentsPerUser {
		return nil, service.ErrTicketRateLimit
	}
	var id int64
	var createdAt time.Time
	if err := tx.QueryRowContext(ctx, `INSERT INTO support_ticket_attachments
		(uploader_id, file_name, content_type, size_bytes, width, height, sha256, data)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, created_at`,
		ownerUserID, record.FileName, record.ContentType, record.SizeBytes, record.Width, record.Height, record.SHA256, record.Data,
	).Scan(&id, &createdAt); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &service.TicketAttachment{
		ID:          id,
		FileName:    record.FileName,
		ContentType: record.ContentType,
		SizeBytes:   record.SizeBytes,
		Width:       record.Width,
		Height:      record.Height,
		CreatedAt:   createdAt,
	}, nil
}

func (r *subsiteRepository) GetSubsiteTicketAttachment(ctx context.Context, subsiteID, ownerUserID, ticketID, attachmentID int64) (*service.TicketAttachmentContent, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || ticketID <= 0 || attachmentID <= 0 {
		return nil, service.ErrTicketAttachmentNotFound
	}
	var out service.TicketAttachmentContent
	var tid, mid int64
	err := r.db.QueryRowContext(ctx,
		`SELECT a.id, a.ticket_id, a.message_id, a.file_name, a.content_type, a.size_bytes, a.width, a.height, a.created_at, a.data
		   FROM support_ticket_attachments a
		   JOIN support_tickets t ON t.id = a.ticket_id
		   JOIN users u ON u.id = t.user_id
		  WHERE a.id = $1
		    AND a.ticket_id = $2
		    AND a.message_id IS NOT NULL
		    AND t.subsite_id = $3
		    AND (u.subsite_id = $3 OR t.user_id = $4)`,
		attachmentID, ticketID, subsiteID, ownerUserID,
	).Scan(&out.ID, &tid, &mid, &out.FileName, &out.ContentType, &out.SizeBytes, &out.Width, &out.Height, &out.CreatedAt, &out.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrTicketAttachmentNotFound
	}
	if err != nil {
		return nil, err
	}
	out.TicketID = &tid
	out.MessageID = &mid
	return &out, nil
}

func (r *subsiteRepository) DeletePendingSubsiteTicketAttachment(ctx context.Context, subsiteID, ownerUserID, attachmentID int64) error {
	if r == nil || r.db == nil || subsiteID <= 0 || ownerUserID <= 0 || attachmentID <= 0 {
		return nil
	}
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM support_ticket_attachments
		  WHERE id = $1 AND uploader_id = $2 AND message_id IS NULL AND ticket_id IS NULL`,
		attachmentID, ownerUserID,
	)
	return err
}

func (r *subsiteRepository) CreateSubsiteOwnerTicket(ctx context.Context, subsiteID, ownerUserID int64, subject, content, priority string) (*service.SubsiteTicketDetail, error) {
	return r.CreateSubsiteOwnerTicketWithAttachments(ctx, subsiteID, ownerUserID, subject, content, priority, nil, false)
}

func (r *subsiteRepository) CreateSubsiteOwnerTicketWithAttachments(ctx context.Context, subsiteID, ownerUserID int64, subject, content, priority string, attachmentIDs []int64, imageOnly bool) (*service.SubsiteTicketDetail, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || ownerUserID <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	switch strings.ToLower(strings.TrimSpace(priority)) {
	case "high", "urgent":
		priority = strings.ToLower(strings.TrimSpace(priority))
	default:
		priority = "normal"
	}
	hasAttachments := len(attachmentIDs) > 0
	preview := formatSubsiteTicketPreview(content, hasAttachments, imageOnly)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO support_ticket_user_locks (user_id) VALUES ($1) ON CONFLICT DO NOTHING`,
		ownerUserID,
	); err != nil {
		return nil, err
	}
	var lockedOwnerID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT user_id FROM support_ticket_user_locks WHERE user_id = $1 FOR UPDATE`,
		ownerUserID,
	).Scan(&lockedOwnerID); err != nil {
		return nil, err
	}

	dailyLimit := service.DefaultTicketDailyLimit
	if v, ok := service.TicketDailyLimitFromContext(ctx); ok {
		dailyLimit = v
	}
	if dailyLimit > 0 {
		var todayCount int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM support_tickets WHERE user_id = $1 AND creation_day = (clock_timestamp() AT TIME ZONE 'Asia/Shanghai')::date`,
			ownerUserID,
		).Scan(&todayCount); err != nil {
			return nil, err
		}
		if todayCount >= dailyLimit {
			return nil, service.TicketDailyLimitError(dailyLimit, todayCount)
		}
	}

	var rateCount int
	if err := tx.QueryRowContext(ctx, `INSERT INTO support_ticket_rate_limits (user_id, action) VALUES ($1, 'create')
		ON CONFLICT (user_id, action) DO UPDATE SET
		count = CASE WHEN support_ticket_rate_limits.window_start <= clock_timestamp() - INTERVAL '1 minute' THEN 1 ELSE support_ticket_rate_limits.count + 1 END,
		window_start = CASE WHEN support_ticket_rate_limits.window_start <= clock_timestamp() - INTERVAL '1 minute' THEN clock_timestamp() ELSE support_ticket_rate_limits.window_start END
		WHERE support_ticket_rate_limits.window_start <= clock_timestamp() - INTERVAL '1 minute' OR support_ticket_rate_limits.count < 3
		RETURNING count`, ownerUserID).Scan(&rateCount); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrTicketRateLimit
		}
		return nil, err
	}

	var ticketID int64
	clientUUID := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		uint32(time.Now().Unix()), uint16(subsiteID&0xffff), uint16(ownerUserID&0xffff), uint16(time.Now().Nanosecond()&0xffff), uint64(time.Now().UnixNano())&0xffffffffffff)
	err = tx.QueryRowContext(ctx,
		`INSERT INTO support_tickets (user_id, subsite_id, subject, contact, category, priority, status, client_id, request_hash, last_message_preview)
		 VALUES ($1, $2, $3, '', 'other', $4, 'open', $5::uuid, '', $6)
		 RETURNING id`,
		ownerUserID, subsiteID, subject, priority, clientUUID, preview,
	).Scan(&ticketID)
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" && pqErr.Constraint == "support_tickets_user_day_unique" {
			return nil, service.TicketDailyLimitError(dailyLimit, dailyLimit)
		}
		return nil, err
	}

	var msgID int64
	if hasAttachments {
		eventDataJSON, mErr := marshalSubsiteTicketAttachmentEventData(true, imageOnly)
		if mErr != nil {
			return nil, mErr
		}
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO support_ticket_messages (ticket_id, author_id, author_role, content, kind, event_type, event_data, request_hash)
			 VALUES ($1, $2, 'user', $3, 'reply', '', $4::jsonb, '')
			 RETURNING id`,
			ticketID, ownerUserID, content, eventDataJSON,
		).Scan(&msgID); err != nil {
			return nil, err
		}
		if _, err := bindSubsiteTicketMessageAttachments(ctx, tx, ticketID, msgID, ownerUserID, attachmentIDs); err != nil {
			return nil, err
		}
	} else {
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO support_ticket_messages (ticket_id, author_id, author_role, content, kind, event_type, event_data, request_hash)
			 VALUES ($1, $2, 'user', $3, 'reply', '', '{}'::jsonb, '')
			 RETURNING id`,
			ticketID, ownerUserID, content,
		).Scan(&msgID); err != nil {
			return nil, err
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE support_tickets SET last_message_id = $1, last_message_preview = $2, last_message_at = NOW(), updated_at = NOW() WHERE id = $3`,
		msgID, preview, ticketID,
	); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return r.GetSubsiteTicketDetail(ctx, subsiteID, ownerUserID, ticketID)
}

func (r *subsiteRepository) ReplySubsiteTicket(ctx context.Context, subsiteID, ownerUserID, ticketID int64, content string) (*service.SubsiteTicketMessageItem, error) {
	return r.ReplySubsiteTicketWithAttachments(ctx, subsiteID, ownerUserID, ticketID, content, nil, false)
}

func (r *subsiteRepository) ReplySubsiteTicketWithAttachments(ctx context.Context, subsiteID, ownerUserID, ticketID int64, content string, attachmentIDs []int64, imageOnly bool) (*service.SubsiteTicketMessageItem, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || ownerUserID <= 0 || ticketID <= 0 {
		return nil, service.ErrTicketNotFound
	}
	hasAttachments := len(attachmentIDs) > 0
	preview := formatSubsiteTicketPreview(content, hasAttachments, imageOnly)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var ticketUserID int64
	var status string
	if err := tx.QueryRowContext(ctx,
		`SELECT t.user_id, t.status
		   FROM support_tickets t
		   JOIN users u ON u.id = t.user_id
		  WHERE t.id = $1 AND t.subsite_id = $2
		    AND (u.subsite_id = $2 OR t.user_id = $3)
		  FOR UPDATE OF t`,
		ticketID, subsiteID, ownerUserID,
	).Scan(&ticketUserID, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrTicketNotFound
		}
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(status), "closed") {
		return nil, service.ErrSubsiteTicketClosed
	}

	authorRole := "admin"
	nextStatus := "waiting_user"
	if ticketUserID == ownerUserID {
		authorRole = "user"
		nextStatus = "open"
	}

	var item service.SubsiteTicketMessageItem
	var boundAttachments []service.TicketAttachment
	if hasAttachments {
		eventDataJSON, mErr := marshalSubsiteTicketAttachmentEventData(true, imageOnly)
		if mErr != nil {
			return nil, mErr
		}
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO support_ticket_messages (ticket_id, author_id, author_role, content, kind, event_type, event_data, request_hash)
			 VALUES ($1, $2, $3, $4, 'reply', '', $5::jsonb, '')
			 RETURNING id, created_at`,
			ticketID, ownerUserID, authorRole, content, eventDataJSON,
		).Scan(&item.ID, &item.CreatedAt); err != nil {
			return nil, err
		}
		boundAttachments, err = bindSubsiteTicketMessageAttachments(ctx, tx, ticketID, item.ID, ownerUserID, attachmentIDs)
		if err != nil {
			return nil, err
		}
	} else {
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO support_ticket_messages (ticket_id, author_id, author_role, content, kind, event_type, event_data, request_hash)
			 VALUES ($1, $2, $3, $4, 'reply', '', '{}'::jsonb, '')
			 RETURNING id, created_at`,
			ticketID, ownerUserID, authorRole, content,
		).Scan(&item.ID, &item.CreatedAt); err != nil {
			return nil, err
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE support_tickets
		    SET last_message_id = $1,
		        last_message_preview = $2,
		        last_message_at = NOW(),
		        status = CASE WHEN status = 'closed' THEN status ELSE $3 END,
		        updated_at = NOW()
		  WHERE id = $4`,
		item.ID, preview, nextStatus, ticketID,
	); err != nil {
		return nil, err
	}

	var senderName string
	_ = tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(username, ''), email, '') FROM users WHERE id = $1`, ownerUserID).Scan(&senderName)
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	item.SenderID = ownerUserID
	item.SenderRole = "subsite_owner"
	item.SenderName = senderName
	item.Content = content
	item.ImageOnly = imageOnly
	item.Attachments = boundAttachments
	return &item, nil
}

func (r *subsiteRepository) UpdateSubsiteTicketStatus(ctx context.Context, subsiteID, ownerUserID, ticketID int64, status string) (*service.Ticket, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || ticketID <= 0 {
		return nil, service.ErrTicketNotFound
	}
	normalized := strings.ToLower(strings.TrimSpace(status))
	switch normalized {
	case "pending":
		normalized = "waiting_user"
	case "open", "in_progress", "waiting_user", "resolved", "closed":
	default:
		return nil, fmt.Errorf("invalid ticket status: %q", status)
	}
	res, err := r.db.ExecContext(ctx,
		`UPDATE support_tickets t
		    SET status = $1, updated_at = NOW()
		   FROM users u
		  WHERE t.id = $2
		    AND t.subsite_id = $3
		    AND u.id = t.user_id
		    AND (u.subsite_id = $3 OR t.user_id = $4)`,
		normalized, ticketID, subsiteID, ownerUserID,
	)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, service.ErrTicketNotFound
	}
	detail, err := r.GetSubsiteTicketDetail(ctx, subsiteID, ownerUserID, ticketID)
	if err != nil {
		return nil, err
	}
	return &detail.Ticket, nil
}

func (r *subsiteRepository) DisableAllDomainsForSubsite(ctx context.Context, subsiteID int64) error {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil
	}
	_, err := r.db.ExecContext(ctx,
		`UPDATE subsite_domains SET status = 'disabled', is_primary = FALSE, updated_at = NOW()
		  WHERE subsite_id = $1 AND status NOT IN ('disabled', 'revoked')`,
		subsiteID,
	)
	return err
}

func (r *subsiteRepository) DisableAllUsersForSubsite(ctx context.Context, subsiteID int64) ([]int64, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`UPDATE users SET status = 'disabled', updated_at = NOW()
		  WHERE subsite_id = $1 AND deleted_at IS NULL AND role <> 'admin' AND status <> 'disabled'
		  RETURNING id`,
		subsiteID,
	)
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
	return ids, rows.Err()
}

func (r *subsiteRepository) CloseSubsiteAtomic(ctx context.Context, subsiteID, adminUserID int64, adminNote string, disableUsers bool) (*service.Subsite, []int64, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil, nil, service.ErrSubsiteNotFound
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin close subsite tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	sub, err := scanSubsiteRow(tx.QueryRowContext(ctx,
		`UPDATE subsites s
		    SET status = $1, closed_at = NOW(), admin_note = $2, updated_at = NOW()
		  WHERE s.id = $3
		  RETURNING s.id, s.owner_user_id,
		            COALESCE((SELECT u.email FROM users u WHERE u.id = s.owner_user_id), ''),
		            COALESCE((SELECT u.username FROM users u WHERE u.id = s.owner_user_id), ''),
		            s.status,
		            s.site_name, s.site_subtitle, s.logo_url, s.contact_url, s.footer_text,
		            s.model_plaza_description, s.show_main_announcements, s.show_self_operated_monitor, s.show_rate_change_hints, s.usage_ranking_public_enabled,
		            COALESCE(s.api_key_platform_order, '[]'::jsonb), COALESCE(s.channel_status_group_order, '[]'::jsonb), s.default_smart_routing_enabled,
		            s.auto_approve_domains, s.allow_online_balance_clawback,
		            s.rebate_mode, COALESCE(s.main_site_aff_policy, 'keep_main_site'), s.invite_rebate_enabled, s.invite_rebate_rate_percent::double precision,
		            s.max_markup_ratio::double precision, s.commission_freeze_days,
		            s.daily_transfer_limit::double precision, COALESCE(s.group_auto_sync_rule, '{}'::jsonb),
		            s.admin_note,
		            s.approved_at, s.approved_by, s.suspended_at, s.closed_at,
		            s.created_at, s.updated_at`,
		service.SubsiteStatusClosed, adminNote, subsiteID,
	))
	if err != nil {
		if errors.Is(err, service.ErrSubsiteNotFound) {
			return nil, nil, service.ErrSubsiteNotFound
		}
		return nil, nil, fmt.Errorf("close subsite: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_domains
		    SET status = 'disabled', is_primary = FALSE, updated_at = NOW()
		  WHERE subsite_id = $1 AND status NOT IN ('disabled', 'revoked')`,
		subsiteID,
	); err != nil {
		return nil, nil, fmt.Errorf("disable subsite domains: %w", err)
	}

	var disabledIDs []int64
	if disableUsers {
		rows, uErr := tx.QueryContext(ctx,
			`UPDATE users SET status = 'disabled', updated_at = NOW()
			  WHERE subsite_id = $1 AND deleted_at IS NULL AND role <> 'admin' AND status <> 'disabled'
			  RETURNING id`,
			subsiteID,
		)
		if uErr != nil {
			return nil, nil, fmt.Errorf("disable subsite users: %w", uErr)
		}
		for rows.Next() {
			var uid int64
			if scanErr := rows.Scan(&uid); scanErr != nil {
				_ = rows.Close()
				return nil, nil, scanErr
			}
			disabledIDs = append(disabledIDs, uid)
		}
		if rErr := rows.Err(); rErr != nil {
			_ = rows.Close()
			return nil, nil, rErr
		}
		_ = rows.Close()
	}

	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit close subsite: %w", err)
	}
	return sub, disabledIDs, nil
}

func (r *subsiteRepository) CountUsersBySubsiteIDs(ctx context.Context, subsiteIDs []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(subsiteIDs))
	if r == nil || r.db == nil || len(subsiteIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT subsite_id, COUNT(*) FROM users WHERE subsite_id = ANY($1) AND deleted_at IS NULL GROUP BY subsite_id`,
		pq.Array(subsiteIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sid, cnt int64
		if err := rows.Scan(&sid, &cnt); err != nil {
			return nil, err
		}
		out[sid] = cnt
	}
	return out, rows.Err()
}

func (r *subsiteRepository) ListDomainsBySubsiteIDs(ctx context.Context, subsiteIDs []int64) (map[int64][]service.SubsiteDomain, error) {
	out := make(map[int64][]service.SubsiteDomain, len(subsiteIDs))
	if r == nil || r.db == nil || len(subsiteIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx,
		subsiteDomainSelectCols+` WHERE subsite_id = ANY($1) ORDER BY is_primary DESC, id ASC`,
		pq.Array(subsiteIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		item, scanErr := scanSubsiteDomainRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out[item.SubsiteID] = append(out[item.SubsiteID], *item)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) GetWalletsBySubsiteIDs(ctx context.Context, subsiteIDs []int64) (map[int64]service.SubsiteWallet, error) {
	out := make(map[int64]service.SubsiteWallet, len(subsiteIDs))
	if r == nil || r.db == nil || len(subsiteIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT w.subsite_id,
		        w.frozen_commission::double precision,
		        w.available_commission::double precision,
		        w.pending_withdrawal::double precision,
		        w.total_earned::double precision,
		        w.total_withdrawn::double precision,
		        COALESCE(p.paid_withdrawn, 0)::double precision,
		        GREATEST(COALESCE(c.clawback_deducted, 0), 0)::double precision,
		        w.debt_balance::double precision,
		        w.updated_at
		   FROM subsite_wallets w
		   LEFT JOIN (
		       SELECT subsite_id, SUM(amount) AS paid_withdrawn
		         FROM subsite_withdrawal_requests
		        WHERE subsite_id = ANY($1)
		          AND source_type = 'subsite'
		          AND status = 'paid'
		        GROUP BY subsite_id
		   ) p ON p.subsite_id = w.subsite_id
		   LEFT JOIN (
		       SELECT subsite_id,
		              SUM(
		                  CASE
		                      WHEN source_type = 'invite_rebate_excess' THEN ABS(spread_amount)
		                      WHEN source_type = 'invite_rebate_reversal' THEN -ABS(spread_amount)
		                      ELSE 0
		                  END
		              ) AS clawback_deducted
		         FROM subsite_commission_ledger
		        WHERE subsite_id = ANY($1)
		          AND status = 'settled'
		          AND source_type IN ('invite_rebate_excess', 'invite_rebate_reversal')
		        GROUP BY subsite_id
		   ) c ON c.subsite_id = w.subsite_id
		  WHERE w.subsite_id = ANY($1)`,
		pq.Array(subsiteIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var w service.SubsiteWallet
		if err := rows.Scan(
			&w.SubsiteID,
			&w.FrozenCommission,
			&w.AvailableCommission,
			&w.PendingWithdrawal,
			&w.TotalEarned,
			&w.TotalWithdrawn,
			&w.PaidWithdrawn,
			&w.ClawbackDeducted,
			&w.DebtBalance,
			&w.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out[w.SubsiteID] = w
	}
	return out, rows.Err()
}

// --- Self-Service Subsite Applications (R3 / PR2) ---

const subsiteApplicationSelectCols = `
	SELECT a.id, a.user_id, COALESCE(u.email, ''), COALESCE(u.username, ''),
	       a.site_name, a.apply_reason, a.status, a.qualification_type,
	       a.threshold_snapshot::double precision, a.total_recharged_snapshot::double precision,
	       a.fee_amount::double precision, a.fee_paid_at, COALESCE(a.fee_ref_id, ''),
	       a.fee_refunded_at, COALESCE(a.refund_ref_id, ''),
	       a.subsite_id, a.reviewed_by, a.reviewed_at, a.review_note,
	       a.created_at, a.updated_at
	  FROM subsite_applications a
	  LEFT JOIN users u ON u.id = a.user_id`

func scanSubsiteApplicationRow(scanner interface{ Scan(...any) error }) (*service.SubsiteApplication, error) {
	var app service.SubsiteApplication
	var feePaidAt, feeRefundedAt, reviewedAt sql.NullTime
	var subsiteID, reviewedBy sql.NullInt64
	err := scanner.Scan(
		&app.ID, &app.UserID, &app.UserEmail, &app.UserUsername,
		&app.SiteName, &app.ApplyReason, &app.Status, &app.QualificationType,
		&app.ThresholdSnapshot, &app.TotalRechargedSnapshot,
		&app.FeeAmount, &feePaidAt, &app.FeeRefID,
		&feeRefundedAt, &app.RefundRefID,
		&subsiteID, &reviewedBy, &reviewedAt, &app.ReviewNote,
		&app.CreatedAt, &app.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteApplicationNotFound
		}
		return nil, err
	}
	if feePaidAt.Valid {
		t := feePaidAt.Time
		app.FeePaidAt = &t
	}
	if feeRefundedAt.Valid {
		t := feeRefundedAt.Time
		app.FeeRefundedAt = &t
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		app.SubsiteID = &v
	}
	if reviewedBy.Valid {
		v := reviewedBy.Int64
		app.ReviewedBy = &v
	}
	if reviewedAt.Valid {
		t := reviewedAt.Time
		app.ReviewedAt = &t
	}
	return &app, nil
}

func (r *subsiteRepository) CreateSubsiteApplicationAtomic(ctx context.Context, input service.SubmitSubsiteApplicationAtomicInput) (*service.SubsiteApplication, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create subsite application tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// L1: Lock any existing owned subsites in deterministic ascending id order
	// BEFORE locking L6 users so canonical DAG order (L1 subsites -> L6 users)
	// is preserved and AB-BA deadlocks with withdrawal/merge transactions cannot occur.
	var existingSubsiteID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`,
		input.UserID,
	).Scan(&existingSubsiteID); err == nil {
		return nil, service.ErrSubsiteAlreadyExists
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check existing owned subsite: %w", err)
	}

	var (
		uid               int64
		userStatus        string
		userSubsiteID     sql.NullInt64
		balRaw            string
		frozenRaw         string
		totalRechargedRaw string
		balanceDisabled   bool
	)
	err = tx.QueryRowContext(ctx,
		`SELECT id, status, subsite_id, balance::text, frozen_balance::text, total_recharged::text, balance_disabled
		   FROM users
		  WHERE id = $1 AND deleted_at IS NULL
		  FOR UPDATE`,
		input.UserID,
	).Scan(&uid, &userStatus, &userSubsiteID, &balRaw, &frozenRaw, &totalRechargedRaw, &balanceDisabled)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrUserNotFound
		}
		return nil, fmt.Errorf("lock applicant user: %w", err)
	}
	if userStatus != service.StatusActive {
		return nil, service.ErrUserNotActive
	}
	if userSubsiteID.Valid && userSubsiteID.Int64 > 0 {
		return nil, service.ErrSubsiteDownstreamUserForbidden
	}

	var pendingAppID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`,
		input.UserID,
	).Scan(&pendingAppID); err == nil {
		return nil, service.ErrSubsiteApplicationPending
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check existing pending subsite application: %w", err)
	}

	totalRecharged := subsiteTrunc8(subsiteParseDecimal(totalRechargedRaw))
	minThreshold := subsiteTrunc8(input.MinTotalRecharged)
	if minThreshold.IsNegative() {
		minThreshold = decimal.Zero
	}
	balanceFee := subsiteTrunc8(input.BalanceFee)
	if balanceFee.IsNegative() {
		balanceFee = decimal.Zero
	}

	var (
		qualType  string
		feeDec    decimal.Decimal
		feePaidAt *time.Time
		feeRefID  *string
	)
	if totalRecharged.GreaterThanOrEqual(minThreshold) {
		qualType = service.SubsiteQualificationCumulativeRecharge
		feeDec = decimal.Zero
	} else {
		qualType = service.SubsiteQualificationBalanceFee
		feeDec = balanceFee
	}
	if input.MaxFeeAmount != nil && feeDec.GreaterThan(subsiteTrunc8(*input.MaxFeeAmount)) {
		return nil, service.ErrSubsiteApplyTermsChanged
	}
	if qualType == service.SubsiteQualificationBalanceFee && feeDec.IsPositive() {
		if balanceDisabled {
			return nil, service.ErrBalanceDisabled
		}
		_ = frozenRaw
		if err := ensureNoUnsettledPersonalAsyncOrProvisionalTx(ctx, tx, input.UserID); err != nil {
			return nil, err
		}
		unsettledPersonal, uErr := sumUnsettledPersonalSettlementsQuery(ctx, tx, input.UserID)
		if uErr != nil {
			return nil, fmt.Errorf("sum unsettled personal settlements: %w", uErr)
		}
		spendable := subsiteTrunc8(subsiteParseDecimal(balRaw).Sub(unsettledPersonal))
		if spendable.IsNegative() {
			spendable = decimal.Zero
		}
		if spendable.LessThan(feeDec) {
			return nil, service.ErrSubsiteInsufficientBalance
		}
		res, updErr := tx.ExecContext(ctx,
			`UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL AND balance_disabled = FALSE AND balance >= $1`,
			feeDec.StringFixed(8), input.UserID,
		)
		if updErr != nil {
			return nil, fmt.Errorf("debit subsite application fee: %w", updErr)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil, service.ErrSubsiteInsufficientBalance
		}
		now := time.Now().UTC()
		ref := strings.TrimSpace(input.FeeRefID)
		feePaidAt = &now
		if ref != "" {
			feeRefID = &ref
		}
	}

	var insertedID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsite_applications (
			user_id, site_name, apply_reason, status, qualification_type,
			threshold_snapshot, total_recharged_snapshot, fee_amount, fee_paid_at, fee_ref_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id`,
		input.UserID, input.SiteName, input.ApplyReason, service.SubsiteApplicationStatusPending, qualType,
		minThreshold.StringFixed(8), totalRecharged.StringFixed(8), feeDec.StringFixed(8), feePaidAt, feeRefID,
	).Scan(&insertedID)
	if err != nil {
		if isPGUniqueViolation(err) {
			return nil, service.ErrSubsiteApplicationPending
		}
		return nil, fmt.Errorf("insert subsite application: %w", err)
	}

	app, err := scanSubsiteApplicationRow(tx.QueryRowContext(ctx, subsiteApplicationSelectCols+` WHERE a.id = $1`, insertedID))
	if err != nil {
		return nil, fmt.Errorf("load inserted subsite application: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create subsite application: %w", err)
	}
	return app, nil
}

func (r *subsiteRepository) GetLatestApplicationByUserID(ctx context.Context, userID int64) (*service.SubsiteApplication, error) {
	if r == nil || r.db == nil || userID <= 0 {
		return nil, service.ErrSubsiteApplicationNotFound
	}
	return scanSubsiteApplicationRow(r.db.QueryRowContext(ctx,
		subsiteApplicationSelectCols+` WHERE a.user_id = $1 ORDER BY a.id DESC LIMIT 1`,
		userID,
	))
}

func (r *subsiteRepository) GetApplicationByID(ctx context.Context, appID int64) (*service.SubsiteApplication, error) {
	if r == nil || r.db == nil || appID <= 0 {
		return nil, service.ErrSubsiteApplicationNotFound
	}
	return scanSubsiteApplicationRow(r.db.QueryRowContext(ctx,
		subsiteApplicationSelectCols+` WHERE a.id = $1`,
		appID,
	))
}

func (r *subsiteRepository) ListApplications(ctx context.Context, filter service.SubsiteApplicationFilter) ([]service.SubsiteApplication, *pagination.PaginationResult, error) {
	if r == nil || r.db == nil {
		return []service.SubsiteApplication{}, paginationResultFromTotal(0, filter.PaginationParams), nil
	}
	where := []string{"TRUE"}
	args := []any{}
	if st := strings.TrimSpace(filter.Status); st != "" && st != "all" {
		args = append(args, st)
		where = append(where, fmt.Sprintf("a.status = $%d", len(args)))
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		pattern := "%" + escapeSQLLike(search) + "%"
		args = append(args, pattern)
		p := len(args)
		cond := fmt.Sprintf(`(a.site_name ILIKE $%d ESCAPE '\' OR a.apply_reason ILIKE $%d ESCAPE '\' OR COALESCE(u.email, '') ILIKE $%d ESCAPE '\' OR COALESCE(u.username, '') ILIKE $%d ESCAPE '\'`, p, p, p, p)
		numStr := strings.TrimPrefix(search, "#")
		if parsedID, err := strconv.ParseInt(numStr, 10, 64); err == nil && parsedID > 0 {
			args = append(args, parsedID)
			idP := len(args)
			cond += fmt.Sprintf(` OR a.user_id = $%d OR a.id = $%d`, idP, idP)
		}
		cond += `)`
		where = append(where, cond)
	}
	whereSQL := strings.Join(where, " AND ")
	fromJoin := `FROM subsite_applications a LEFT JOIN users u ON u.id = a.user_id`

	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) `+fromJoin+` WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, nil, fmt.Errorf("count subsite applications: %w", err)
	}

	args = append(args, filter.Limit(), filter.Offset())
	rows, err := r.db.QueryContext(ctx,
		fmt.Sprintf(`%s WHERE %s ORDER BY a.created_at DESC, a.id DESC LIMIT $%d OFFSET $%d`,
			subsiteApplicationSelectCols, whereSQL, len(args)-1, len(args)),
		args...,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("list subsite applications: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteApplication, 0)
	for rows.Next() {
		item, scanErr := scanSubsiteApplicationRow(rows)
		if scanErr != nil {
			return nil, nil, scanErr
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return out, paginationResultFromTotal(total, filter.PaginationParams), nil
}

func (r *subsiteRepository) ApproveApplicationAtomic(ctx context.Context, appID, adminUserID int64, note string, opts *service.AdminCreateSubsiteInput) (*service.SubsiteApplication, *service.Subsite, error) {
	if r == nil || r.db == nil {
		return nil, nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin approve subsite application tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var applicantID int64
	err = tx.QueryRowContext(ctx,
		`SELECT user_id
		   FROM subsite_applications
		  WHERE id = $1`,
		appID,
	).Scan(&applicantID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, service.ErrSubsiteApplicationNotFound
		}
		return nil, nil, fmt.Errorf("lookup subsite application applicant: %w", err)
	}

	// Lock order: L1 subsites -> teams -> team_members -> L6 users -> subsite_applications
	// (matching UpdateSubsiteStatus and preventing AB-BA deadlocks with withdrawal/merge
	// transactions that lock L1 subsites -> L6 users).
	var existingSubsiteID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`,
		applicantID,
	).Scan(&existingSubsiteID); err == nil {
		return nil, nil, service.ErrSubsiteAlreadyExists
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, fmt.Errorf("check existing subsite on approve: %w", err)
	}

	// Lock applicant's subsite teams & team_members BEFORE users to match
	// DepositToTeamAtomic / team_repo lock order (teams -> team_members -> users)
	// and prevent AB-BA deadlocks while keeping detachUserFromSubsiteTeamsTx inside
	// the approval transaction.
	if err := lockUserSubsiteTeamsForDetachTx(ctx, tx, applicantID); err != nil {
		return nil, nil, err
	}

	var (
		lockedUID  int64
		userStatus string
	)
	if err := tx.QueryRowContext(ctx,
		`SELECT id, status FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		applicantID,
	).Scan(&lockedUID, &userStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, service.ErrUserNotFound
		}
		return nil, nil, fmt.Errorf("lock applicant user on approve: %w", err)
	}
	if userStatus != service.StatusActive {
		return nil, nil, service.ErrUserNotActive
	}

	var (
		lockedAppUserID int64
		siteName        string
		appStatus       string
	)
	err = tx.QueryRowContext(ctx,
		`SELECT user_id, site_name, status
		   FROM subsite_applications
		  WHERE id = $1
		  FOR UPDATE`,
		appID,
	).Scan(&lockedAppUserID, &siteName, &appStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, service.ErrSubsiteApplicationNotFound
		}
		return nil, nil, fmt.Errorf("lock subsite application: %w", err)
	}
	if appStatus != service.SubsiteApplicationStatusPending {
		return nil, nil, service.ErrSubsiteApplicationNotPending
	}

	rebateMode := service.SubsiteDefaultRebateMode
	maxMarkup := service.SubsiteDefaultMaxMarkupRatio
	freezeDays := service.SubsiteDefaultCommissionFreezeDay
	dailyLimit := service.SubsiteDefaultDailyTransferLimit
	autoApprove := true
	if opts != nil {
		if strings.TrimSpace(opts.SiteName) != "" {
			siteName = strings.TrimSpace(opts.SiteName)
		}
		if strings.TrimSpace(opts.RebateMode) != "" {
			rebateMode = strings.TrimSpace(opts.RebateMode)
		}
		if opts.MaxMarkupRatio > 0 {
			maxMarkup = opts.MaxMarkupRatio
		}
		if opts.CommissionFreezeDays != nil && *opts.CommissionFreezeDays >= 0 {
			freezeDays = *opts.CommissionFreezeDays
		}
		if opts.DailyTransferLimit != nil && *opts.DailyTransferLimit >= 0 {
			dailyLimit = *opts.DailyTransferLimit
		}
		if opts.AutoApproveDomains != nil {
			autoApprove = *opts.AutoApproveDomains
		}
	}

	now := time.Now().UTC()
	var approvedByPtr *int64
	if adminUserID > 0 {
		approver := adminUserID
		approvedByPtr = &approver
	}
	showRateHintsDefault := true
	sub := &service.Subsite{
		OwnerUserID:             applicantID,
		Status:                  service.SubsiteStatusActive,
		SiteName:                siteName,
		ShowMainAnnouncements:   true,
		ShowSelfOperatedMonitor: true,
		ShowRateChangeHints:     &showRateHintsDefault,
		AutoApproveDomains:      autoApprove,
		RebateMode:              rebateMode,
		MaxMarkupRatio:          maxMarkup,
		CommissionFreezeDays:    freezeDays,
		DailyTransferLimit:      dailyLimit,
		ApprovedAt:              &now,
		ApprovedBy:              approvedByPtr,
	}
	err = tx.QueryRowContext(ctx,
		`INSERT INTO subsites (
			owner_user_id, status, site_name, site_subtitle, logo_url, contact_url, footer_text,
			show_main_announcements, show_self_operated_monitor, show_rate_change_hints, auto_approve_domains,
			rebate_mode, invite_rebate_enabled, invite_rebate_rate_percent,
			max_markup_ratio, commission_freeze_days, daily_transfer_limit, admin_note,
			approved_at, approved_by
		) VALUES ($1, $2, $3, '', '', '', '', $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, '', $14, $15)
		RETURNING id, created_at, updated_at`,
		sub.OwnerUserID, sub.Status, sub.SiteName,
		sub.ShowMainAnnouncements, sub.ShowSelfOperatedMonitor, sub.ShouldShowRateChangeHints(), sub.AutoApproveDomains,
		sub.RebateMode, sub.IsInviteRebateEnabled(), sub.InviteRebateRatePercent,
		sub.MaxMarkupRatio, sub.CommissionFreezeDays,
		sub.DailyTransferLimit, sub.ApprovedAt, sub.ApprovedBy,
	).Scan(&sub.ID, &sub.CreatedAt, &sub.UpdatedAt)
	if err != nil {
		if isPGUniqueViolation(err) {
			return nil, nil, service.ErrSubsiteAlreadyExists
		}
		return nil, nil, fmt.Errorf("insert subsite on approve: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		sub.ID,
	); err != nil {
		return nil, nil, fmt.Errorf("init subsite wallet on approve: %w", err)
	}

	if _, err := tx.ExecContext(ctx, inheritUserPayoutAccountToSubsiteSQL, sub.ID, sub.OwnerUserID); err != nil {
		return nil, nil, fmt.Errorf("inherit user payout account on approve: %w", err)
	}

	if err := detachUserFromSubsiteTeamsTx(ctx, tx, applicantID); err != nil {
		return nil, nil, err
	}

	if oldSubsiteID, cleared, err := clearUserSubsiteIDInTx(ctx, tx, applicantID); err != nil {
		return nil, nil, fmt.Errorf("clear owner prior subsite_id on approve: %w", err)
	} else if cleared {
		if err := invalidateSubsiteUsageRollupsForSubsitesTx(ctx, tx, []int64{oldSubsiteID}); err != nil {
			return nil, nil, fmt.Errorf("invalidate subsite usage rollups on approve: %w", err)
		}
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE subsite_applications
		    SET status = $2,
		        subsite_id = $3,
		        reviewed_by = $4,
		        reviewed_at = NOW(),
		        review_note = $5,
		        updated_at = NOW()
		  WHERE id = $1 AND status = 'pending'`,
		appID, service.SubsiteApplicationStatusApproved, sub.ID, approvedByPtr, note,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("update approved subsite application: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, nil, service.ErrSubsiteApplicationNotPending
	}

	app, err := scanSubsiteApplicationRow(tx.QueryRowContext(ctx, subsiteApplicationSelectCols+` WHERE a.id = $1`, appID))
	if err != nil {
		return nil, nil, fmt.Errorf("load approved subsite application: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit approve subsite application: %w", err)
	}
	return app, sub, nil
}

func (r *subsiteRepository) RejectOrCloseApplicationAtomic(ctx context.Context, appID, adminUserID int64, targetStatus, reviewNote, refundRefID string) (*service.SubsiteApplication, decimal.Decimal, error) {
	if r == nil || r.db == nil {
		return nil, decimal.Zero, service.ErrServiceUnavailable
	}
	if targetStatus != service.SubsiteApplicationStatusRejected && targetStatus != service.SubsiteApplicationStatusClosed {
		return nil, decimal.Zero, fmt.Errorf("invalid subsite application target status: %q", targetStatus)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, decimal.Zero, fmt.Errorf("begin reject/close subsite application tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var applicantID int64
	err = tx.QueryRowContext(ctx,
		`SELECT user_id
		   FROM subsite_applications
		  WHERE id = $1`,
		appID,
	).Scan(&applicantID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, decimal.Zero, service.ErrSubsiteApplicationNotFound
		}
		return nil, decimal.Zero, fmt.Errorf("lookup subsite application applicant on reject/close: %w", err)
	}

	var (
		lockedUID  int64
		userExists bool
	)
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		applicantID,
	).Scan(&lockedUID)
	if err == nil {
		userExists = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, decimal.Zero, fmt.Errorf("lock applicant user on reject/close: %w", err)
	}

	var (
		lockedAppUserID int64
		appStatus       string
		feeRaw          string
		feeRefundedAt   sql.NullTime
	)
	err = tx.QueryRowContext(ctx,
		`SELECT user_id, status, fee_amount::text, fee_refunded_at
		   FROM subsite_applications
		  WHERE id = $1
		  FOR UPDATE`,
		appID,
	).Scan(&lockedAppUserID, &appStatus, &feeRaw, &feeRefundedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, decimal.Zero, service.ErrSubsiteApplicationNotFound
		}
		return nil, decimal.Zero, fmt.Errorf("lock subsite application on reject/close: %w", err)
	}
	if appStatus != service.SubsiteApplicationStatusPending {
		return nil, decimal.Zero, service.ErrSubsiteApplicationNotPending
	}

	feeDec := subsiteTrunc8(subsiteParseDecimal(feeRaw))
	refundedDec := decimal.Zero

	if feeDec.IsPositive() && !feeRefundedAt.Valid {
		if !userExists {
			return nil, decimal.Zero, service.ErrUserNotFound
		}

		var refVal *string
		if trimmedRef := strings.TrimSpace(refundRefID); trimmedRef != "" {
			refVal = &trimmedRef
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE subsite_applications
			    SET status = $2,
			        fee_refunded_at = NOW(),
			        refund_ref_id = $3,
			        reviewed_by = $4,
			        reviewed_at = NOW(),
			        review_note = $5,
			        updated_at = NOW()
			  WHERE id = $1
			    AND status = 'pending'
			    AND fee_refunded_at IS NULL`,
			appID, targetStatus, refVal, adminUserID, reviewNote,
		)
		if err != nil {
			return nil, decimal.Zero, fmt.Errorf("update subsite application refund state: %w", err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil, decimal.Zero, service.ErrSubsiteApplicationNotPending
		}

		creditRes, err := tx.ExecContext(ctx,
			`UPDATE users
			    SET balance = balance + $1,
			        updated_at = NOW()
			  WHERE id = $2 AND deleted_at IS NULL`,
			feeDec.StringFixed(8), applicantID,
		)
		if err != nil {
			return nil, decimal.Zero, fmt.Errorf("credit refunded application fee: %w", err)
		}
		if n, _ := creditRes.RowsAffected(); n != 1 {
			return nil, decimal.Zero, service.ErrUserNotFound
		}
		refundedDec = feeDec
	} else {
		res, err := tx.ExecContext(ctx,
			`UPDATE subsite_applications
			    SET status = $2,
			        reviewed_by = $3,
			        reviewed_at = NOW(),
			        review_note = $4,
			        updated_at = NOW()
			  WHERE id = $1 AND status = 'pending'`,
			appID, targetStatus, adminUserID, reviewNote,
		)
		if err != nil {
			return nil, decimal.Zero, fmt.Errorf("update subsite application status: %w", err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil, decimal.Zero, service.ErrSubsiteApplicationNotPending
		}
	}

	app, err := scanSubsiteApplicationRow(tx.QueryRowContext(ctx, subsiteApplicationSelectCols+` WHERE a.id = $1`, appID))
	if err != nil {
		return nil, decimal.Zero, fmt.Errorf("load rejected/closed subsite application: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, decimal.Zero, fmt.Errorf("commit reject/close subsite application: %w", err)
	}
	return app, refundedDec, nil
}

func (r *subsiteRepository) UpdateSubsiteInviteRebateConfig(ctx context.Context, subsiteID int64, input service.SubsiteInviteRebateConfigUpdateInput) (*service.Subsite, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	if input.InviteRebateRatePercent != nil && *input.InviteRebateRatePercent < 0 {
		return nil, service.ErrSubsiteInviteRateInvalid
	}
	sets := []string{"updated_at = NOW()"}
	args := []any{}
	add := func(col string, val any) {
		args = append(args, val)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if input.InviteRebateEnabled != nil {
		add("invite_rebate_enabled", *input.InviteRebateEnabled)
	}
	if input.ClearInviteRatePercent {
		sets = append(sets, "invite_rebate_rate_percent = NULL")
	} else if input.InviteRebateRatePercent != nil {
		add("invite_rebate_rate_percent", *input.InviteRebateRatePercent)
	}
	if len(sets) == 1 {
		return r.GetSubsiteByID(ctx, subsiteID)
	}
	args = append(args, subsiteID)
	res, err := r.db.ExecContext(ctx,
		fmt.Sprintf(`UPDATE subsites SET %s WHERE id = $%d`, strings.Join(sets, ", "), len(args)),
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("update subsite invite rebate config: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, service.ErrSubsiteNotFound
	}
	return r.GetSubsiteByID(ctx, subsiteID)
}

func (r *subsiteRepository) UpsertSubsiteUserInviteRate(ctx context.Context, rate *service.SubsiteUserInviteRate) (*service.SubsiteUserInviteRate, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if rate == nil || rate.SubsiteID <= 0 || rate.UserID <= 0 || rate.RatePercent < 0 {
		return nil, service.ErrSubsiteInviteRateInvalid
	}
	var (
		out       service.SubsiteUserInviteRate
		updatedBy sql.NullInt64
	)
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO subsite_user_invite_rates (subsite_id, user_id, rate_percent, updated_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, NOW(), NOW())
		ON CONFLICT (subsite_id, user_id)
		DO UPDATE SET rate_percent = EXCLUDED.rate_percent,
		              updated_by = EXCLUDED.updated_by,
		              updated_at = NOW()
		RETURNING subsite_id, user_id, rate_percent::double precision, updated_by, created_at, updated_at
	`, rate.SubsiteID, rate.UserID, rate.RatePercent, rate.UpdatedBy).Scan(
		&out.SubsiteID, &out.UserID, &out.RatePercent, &updatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("upsert subsite user invite rate: %w", err)
	}
	if updatedBy.Valid {
		v := updatedBy.Int64
		out.UpdatedBy = &v
	}
	return &out, nil
}

func (r *subsiteRepository) GetSubsiteUserInviteRate(ctx context.Context, subsiteID, userID int64) (*service.SubsiteUserInviteRate, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || userID <= 0 {
		return nil, nil
	}
	var (
		out       service.SubsiteUserInviteRate
		updatedBy sql.NullInt64
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT subsite_id, user_id, rate_percent::double precision, updated_by, created_at, updated_at
		  FROM subsite_user_invite_rates
		 WHERE subsite_id = $1 AND user_id = $2
	`, subsiteID, userID).Scan(
		&out.SubsiteID, &out.UserID, &out.RatePercent, &updatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get subsite user invite rate: %w", err)
	}
	if updatedBy.Valid {
		v := updatedBy.Int64
		out.UpdatedBy = &v
	}
	return &out, nil
}

func (r *subsiteRepository) ListSubsiteUserInviteRates(ctx context.Context, subsiteID int64, params pagination.PaginationParams) ([]service.SubsiteUserInviteRate, *pagination.PaginationResult, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return []service.SubsiteUserInviteRate{}, paginationResultFromTotal(0, params), nil
	}
	var total int64
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM subsite_user_invite_rates WHERE subsite_id = $1`,
		subsiteID,
	).Scan(&total); err != nil {
		return nil, nil, fmt.Errorf("count subsite user invite rates: %w", err)
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT subsite_id, user_id, rate_percent::double precision, updated_by, created_at, updated_at
		  FROM subsite_user_invite_rates
		 WHERE subsite_id = $1
		 ORDER BY updated_at DESC, user_id ASC
		 LIMIT $2 OFFSET $3
	`, subsiteID, params.Limit(), params.Offset())
	if err != nil {
		return nil, nil, fmt.Errorf("list subsite user invite rates: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUserInviteRate, 0)
	for rows.Next() {
		var (
			item      service.SubsiteUserInviteRate
			updatedBy sql.NullInt64
		)
		if err := rows.Scan(
			&item.SubsiteID, &item.UserID, &item.RatePercent, &updatedBy, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, nil, fmt.Errorf("scan subsite user invite rate: %w", err)
		}
		if updatedBy.Valid {
			v := updatedBy.Int64
			item.UpdatedBy = &v
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return out, paginationResultFromTotal(total, params), nil
}

func (r *subsiteRepository) DeleteSubsiteUserInviteRate(ctx context.Context, subsiteID, userID int64) error {
	if r == nil || r.db == nil || subsiteID <= 0 || userID <= 0 {
		return nil
	}
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM subsite_user_invite_rates WHERE subsite_id = $1 AND user_id = $2`,
		subsiteID, userID,
	)
	if err != nil {
		return fmt.Errorf("delete subsite user invite rate: %w", err)
	}
	return nil
}

// --- M1 R1 Usage Filter Helpers & Ownership Checks ---

func (r *subsiteRepository) SearchSubsiteUsageUsers(ctx context.Context, subsiteID int64, keyword string, limit int) ([]service.SubsiteUsageUserOption, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return []service.SubsiteUsageUserOption{}, nil
	}
	if limit <= 0 || limit > 30 {
		limit = 30
	}
	where := []string{"subsite_id = $1"}
	args := []any{subsiteID}
	orderBy := "id DESC"
	if kw := strings.TrimSpace(keyword); kw != "" {
		pattern := "%" + escapeSQLLike(kw) + "%"
		args = append(args, pattern)
		p := len(args)
		if parsedID, ok := parsePositiveSearchID(kw); ok {
			args = append(args, parsedID)
			idPos := len(args)
			where = append(where, fmt.Sprintf(`(id = $%d OR email ILIKE $%d ESCAPE '\' OR COALESCE(username, '') ILIKE $%d ESCAPE '\')`, idPos, p, p))
			orderBy = fmt.Sprintf(`(id = $%d) DESC, id DESC`, idPos)
		} else {
			where = append(where, fmt.Sprintf(`(email ILIKE $%d ESCAPE '\' OR COALESCE(username, '') ILIKE $%d ESCAPE '\')`, p, p))
		}
	}
	args = append(args, limit)
	query := fmt.Sprintf(`SELECT id, email, COALESCE(username, ''), deleted_at
		FROM users
		WHERE %s
		ORDER BY %s
		LIMIT $%d`, strings.Join(where, " AND "), orderBy, len(args))
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUsageUserOption, 0)
	for rows.Next() {
		var item service.SubsiteUsageUserOption
		var deletedAt sql.NullTime
		if err := rows.Scan(&item.ID, &item.Email, &item.Username, &deletedAt); err != nil {
			return nil, err
		}
		if deletedAt.Valid {
			t := deletedAt.Time
			item.DeletedAt = &t
			item.Deleted = true
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) SearchSubsiteAPIKeys(ctx context.Context, subsiteID, userID, apiKeyID int64, keyword string, limit int) ([]service.SubsiteUsageAPIKeyOption, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return []service.SubsiteUsageAPIKeyOption{}, nil
	}
	if limit <= 0 || limit > 30 {
		limit = 30
	}
	where := []string{"u.subsite_id = $1"}
	args := []any{subsiteID}
	if userID > 0 {
		args = append(args, userID)
		where = append(where, fmt.Sprintf("k.user_id = $%d", len(args)))
	}
	if apiKeyID > 0 {
		args = append(args, apiKeyID)
		where = append(where, fmt.Sprintf("k.id = $%d", len(args)))
	}
	if kw := strings.TrimSpace(keyword); kw != "" {
		pattern := "%" + escapeSQLLike(kw) + "%"
		args = append(args, pattern)
		p := len(args)
		where = append(where, fmt.Sprintf(`(k.name ILIKE $%d ESCAPE '\' OR COALESCE(k.key_prefix, '') ILIKE $%d ESCAPE '\')`, p, p))
	}
	args = append(args, limit)
	query := fmt.Sprintf(`SELECT k.id, k.user_id, k.name, COALESCE(k.key_prefix, ''), k.status, k.deleted_at
		FROM api_keys k
		JOIN users u ON u.id = k.user_id
		WHERE %s
		ORDER BY k.id DESC
		LIMIT $%d`, strings.Join(where, " AND "), len(args))
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUsageAPIKeyOption, 0)
	for rows.Next() {
		var item service.SubsiteUsageAPIKeyOption
		var deletedAt sql.NullTime
		if err := rows.Scan(&item.ID, &item.UserID, &item.Name, &item.KeyPrefix, &item.Status, &deletedAt); err != nil {
			return nil, err
		}
		if deletedAt.Valid {
			t := deletedAt.Time
			item.DeletedAt = &t
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *subsiteRepository) VerifySubsiteUserBelongs(ctx context.Context, subsiteID, userID int64) (bool, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || userID <= 0 {
		return false, nil
	}
	var belongs bool
	if err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND subsite_id = $2)`,
		userID, subsiteID,
	).Scan(&belongs); err != nil {
		return false, err
	}
	return belongs, nil
}

func (r *subsiteRepository) VerifySubsiteAPIKeyBelongs(ctx context.Context, subsiteID, apiKeyID int64) (bool, error) {
	if r == nil || r.db == nil || subsiteID <= 0 || apiKeyID <= 0 {
		return false, nil
	}
	var belongs bool
	if err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM api_keys k JOIN users u ON u.id = k.user_id WHERE k.id = $1 AND u.subsite_id = $2)`,
		apiKeyID, subsiteID,
	).Scan(&belongs); err != nil {
		return false, err
	}
	return belongs, nil
}

func (r *subsiteRepository) BatchUpdateSubsiteTicketStatus(ctx context.Context, subsiteID, ownerUserID int64, ids []int64, status string) (*service.SubsiteBatchUpdateResult, error) {
	res := &service.SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]service.SubsiteBatchItemResult, 0, len(ids)),
	}
	if r == nil || r.db == nil || subsiteID <= 0 || len(ids) == 0 {
		return res, nil
	}
	normalized := strings.ToLower(strings.TrimSpace(status))
	switch normalized {
	case "pending":
		normalized = "waiting_user"
	case "open", "in_progress", "waiting_user", "resolved", "closed":
	default:
		return nil, fmt.Errorf("invalid ticket status: %q", status)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx,
		`UPDATE support_tickets t
		    SET status = $1, updated_at = NOW()
		   FROM users u
		  WHERE t.id = ANY($2)
		    AND t.subsite_id = $3
		    AND u.id = t.user_id
		    AND (u.subsite_id = $3 OR t.user_id = $4)
		RETURNING t.id`,
		normalized, pq.Array(ids), subsiteID, ownerUserID,
	)
	if err != nil {
		return nil, err
	}
	updatedSet := make(map[int64]bool, len(ids))
	for rows.Next() {
		var tid int64
		if scanErr := rows.Scan(&tid); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		updatedSet[tid] = true
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	for _, id := range ids {
		if updatedSet[id] {
			res.SuccessCount++
			res.SuccessIDs = append(res.SuccessIDs, id)
			res.Results = append(res.Results, service.SubsiteBatchItemResult{ID: id, Success: true})
		} else {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, id)
			res.Results = append(res.Results, service.SubsiteBatchItemResult{ID: id, Success: false, Error: "ticket not found"})
		}
	}
	return res, nil
}

// ListSubsiteBonusBalances batch-reads subsite bonus wallet balances for the given user IDs.
// Empty userIDs returns an empty map immediately with zero database queries.
func (r *subsiteRepository) ListSubsiteBonusBalances(ctx context.Context, subsiteID int64, userIDs []int64) (map[int64]float64, error) {
	out := make(map[int64]float64)
	if r == nil || r.db == nil || subsiteID <= 0 || len(userIDs) == 0 {
		return out, nil
	}
	uniqueIDs := uniquePositiveInt64s(userIDs)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT user_id, COALESCE(balance, 0)::text
		   FROM subsite_bonus_wallets
		  WHERE subsite_id = $1 AND user_id = ANY($2)`,
		subsiteID, pq.Array(uniqueIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid int64
		var balStr string
		if scanErr := rows.Scan(&uid, &balStr); scanErr != nil {
			return nil, scanErr
		}
		dec, parseErr := decimal.NewFromString(strings.TrimSpace(balStr))
		if parseErr != nil || dec.IsNegative() {
			continue
		}
		if f, _ := subsiteTrunc8(dec).Float64(); f > 0 {
			out[uid] = f
		}
	}
	return out, rows.Err()
}
