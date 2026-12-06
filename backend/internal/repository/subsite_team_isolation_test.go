//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func TestMigration374_APIKeysTeamID_ValidModeAndLockTimeout(t *testing.T) {
	raw, err := migrations.FS.ReadFile("374_api_keys_team_id.sql")
	require.NoError(t, err)
	content := string(raw)

	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	require.NotEmpty(t, lines)
	require.Equal(t, "SET LOCAL lock_timeout = '5s';", strings.TrimSpace(lines[0]))

	nonTx, err := validateMigrationExecutionMode("374_api_keys_team_id.sql", content)
	require.NoError(t, err)
	require.False(t, nonTx)

	require.Contains(t, content, "ALTER TABLE api_keys")
	require.Contains(t, content, "ADD COLUMN IF NOT EXISTS team_id BIGINT NULL REFERENCES teams(id) ON DELETE SET NULL")
	require.Contains(t, content, "OLD.team_id IS DISTINCT FROM NEW.team_id")
	require.Contains(t, content, "enqueue_team_auth_cache_invalidation")
	require.Contains(t, content, "OLD.daily_limit_usd IS NOT DISTINCT FROM NEW.daily_limit_usd")
	require.Contains(t, content, "OLD.monthly_limit_usd IS NOT DISTINCT FROM NEW.monthly_limit_usd")
	require.Contains(t, content, "enqueue_team_member_auth_cache_invalidation")
	require.Contains(t, content, "COALESCE(NULLIF(k.key_hash, ''), encode(sha256(convert_to(k.key, 'UTF8')), 'hex'))")
}

func TestMigration375_APIKeysTeamIDIndex_NonTransactionalRegistered(t *testing.T) {
	raw, err := migrations.FS.ReadFile(apiKeysTeamIDIndexMigration)
	require.NoError(t, err)
	content := string(raw)

	nonTx, err := validateMigrationExecutionMode(apiKeysTeamIDIndexMigration, content)
	require.NoError(t, err)
	require.True(t, nonTx)
	require.Contains(t, content, "CREATE INDEX CONCURRENTLY IF NOT EXISTS "+apiKeysTeamIDIndex)
	require.Contains(t, content, "WHERE team_id IS NOT NULL AND deleted_at IS NULL")

	// Verify prepareNonTransactionalMigration checks idx_api_keys_team_id and drops if invalid.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(context.Background())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	mock.ExpectQuery(regexp.QuoteMeta(`FROM pg_class idx`)).
		WithArgs(apiKeysTeamIDIndex).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(regexp.QuoteMeta(`DROP INDEX CONCURRENTLY IF EXISTS idx_api_keys_team_id`)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, prepareNonTransactionalMigration(context.Background(), conn, apiKeysTeamIDIndexMigration))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_CreateSubsite_BlocksOwnedSubsiteTeamAndDetachesMember(t *testing.T) {
	t.Run("blocks promotion when user owns an active subsite-scoped team", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.MatchExpectationsInOrder(true)
		repo := NewSubsiteRepository(db)
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT t\.id\s+FROM teams t.*ORDER BY t\.id ASC\s+FOR UPDATE`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(88)))
		mock.ExpectQuery(`(?s)SELECT tm\.id\s+FROM team_members tm.*FOR UPDATE`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(11)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsites`)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(301), now, now))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(301)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE owner_user_id = $1 AND subsite_id IS NOT NULL AND deleted_at IS NULL LIMIT 1 FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(88)))
		mock.ExpectRollback()

		err = repo.CreateSubsite(context.Background(), &service.Subsite{
			OwnerUserID: 11,
			SiteName:    "Blocked Subsite",
			Status:      service.SubsiteStatusActive,
		})
		require.ErrorIs(t, err, service.ErrSubsiteOwnerInSubsiteTeam)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("detaches non-owner subsite team memberships and disables their team keys", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.MatchExpectationsInOrder(true)
		repo := NewSubsiteRepository(db)
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT t\.id\s+FROM teams t.*ORDER BY t\.id ASC\s+FOR UPDATE`).
			WithArgs(int64(12)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`(?s)SELECT tm\.id\s+FROM team_members tm.*FOR UPDATE`).
			WithArgs(int64(12)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(12)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(12)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
			WithArgs(int64(12)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsites`)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(302), now, now))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(302)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE owner_user_id = $1 AND subsite_id IS NOT NULL AND deleted_at IS NULL LIMIT 1 FOR UPDATE`)).
			WithArgs(int64(12)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members tm`)).
			WithArgs(int64(12)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys k`)).
			WithArgs(int64(12)).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations ti`)).
			WithArgs(int64(12)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)UPDATE users u\s+SET subsite_id = NULL, updated_at = NOW\(\).*RETURNING prev\.subsite_id`).
			WithArgs(int64(12)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(9)))
		mock.ExpectExec(`(?s)pg_advisory_xact_lock_shared\(hashtext\('usage_subsite_hourly_membership'\)\).*pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership:' \|\| o\.sid::text\)\)`).
			WithArgs("{9}").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SAVEPOINT usage_subsite_hourly_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`(?s)DELETE FROM usage_subsite_hourly\s+WHERE subsite_id = ANY\(\$1::bigint\[\]\)\s+AND bucket_start > TIMESTAMPTZ 'epoch'`).
			WithArgs("{9}").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_subsite_hourly \(subsite_id, bucket_start, computed_at\).*TIMESTAMPTZ 'epoch', clock_timestamp\(\)`).
			WithArgs("{9}").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`RELEASE SAVEPOINT usage_subsite_hourly_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		sub := &service.Subsite{
			OwnerUserID: 12,
			SiteName:    "Allowed Subsite",
			Status:      service.SubsiteStatusActive,
		}
		err = repo.CreateSubsite(context.Background(), sub)
		require.NoError(t, err)
		require.Equal(t, service.SubsiteRebateModeHybrid, sub.RebateMode)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_ClearUserSubsiteID_BlocksOwnedSubsiteTeamAndDetachesMember(t *testing.T) {
	t.Run("blocks clear when user owns an active subsite-scoped team", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.MatchExpectationsInOrder(true)
		repo := NewSubsiteRepository(db).(*subsiteRepository)

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT t\.id\s+FROM teams t.*ORDER BY t\.id ASC\s+FOR UPDATE`).
			WithArgs(int64(21)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
		mock.ExpectQuery(`(?s)SELECT tm\.id\s+FROM team_members tm.*FOR UPDATE`).
			WithArgs(int64(21)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(21)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE owner_user_id = $1 AND subsite_id IS NOT NULL AND deleted_at IS NULL LIMIT 1 FOR UPDATE`)).
			WithArgs(int64(21)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
		mock.ExpectRollback()

		err = repo.ClearUserSubsiteID(context.Background(), 21)
		require.ErrorIs(t, err, service.ErrSubsiteOwnerInSubsiteTeam)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("detaches subsite memberships, disables keys, and clears users.subsite_id", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.MatchExpectationsInOrder(true)
		repo := NewSubsiteRepository(db).(*subsiteRepository)

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT t\.id\s+FROM teams t.*ORDER BY t\.id ASC\s+FOR UPDATE`).
			WithArgs(int64(22)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`(?s)SELECT tm\.id\s+FROM team_members tm.*FOR UPDATE`).
			WithArgs(int64(22)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(22)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE owner_user_id = $1 AND subsite_id IS NOT NULL AND deleted_at IS NULL LIMIT 1 FOR UPDATE`)).
			WithArgs(int64(22)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members tm`)).
			WithArgs(int64(22)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys k`)).
			WithArgs(int64(22)).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations ti`)).
			WithArgs(int64(22)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)UPDATE users u\s+SET subsite_id = NULL, updated_at = NOW\(\).*RETURNING prev\.subsite_id`).
			WithArgs(int64(22)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
		mock.ExpectExec(`(?s)pg_advisory_xact_lock_shared\(hashtext\('usage_subsite_hourly_membership'\)\).*pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership:' \|\| o\.sid::text\)\)`).
			WithArgs("{7}").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SAVEPOINT usage_subsite_hourly_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`(?s)DELETE FROM usage_subsite_hourly\s+WHERE subsite_id = ANY\(\$1::bigint\[\]\)\s+AND bucket_start > TIMESTAMPTZ 'epoch'`).
			WithArgs("{7}").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_subsite_hourly \(subsite_id, bucket_start, computed_at\).*TIMESTAMPTZ 'epoch', clock_timestamp\(\)`).
			WithArgs("{7}").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`RELEASE SAVEPOINT usage_subsite_hourly_invalidate`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		err = repo.ClearUserSubsiteID(context.Background(), 22)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAPIKeyRepo_AttachTeamAuthContextAndDisableTeamKeys(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &apiKeyRepository{sql: db}
	teamID := int64(55)
	userID := int64(19)
	subID := int64(9)
	now := time.Now().UTC()

	// 1. Personal key (TeamID == nil) issues zero extra DB queries.
	personalKey := &service.APIKey{ID: 1, UserID: userID}
	require.NoError(t, repo.attachTeamAuthContext(context.Background(), personalKey))
	require.Nil(t, personalKey.Team)
	require.Nil(t, personalKey.TeamMember)

	// 2. Team key executes single indexed lookup loading team + member.
	mock.ExpectQuery(regexp.QuoteMeta(`FROM teams t`)).
		WithArgs(teamID, userID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "status", "owner_user_id", "subsite_id", "balance",
			"daily_limit_usd", "daily_usage_usd", "daily_window_start",
			"monthly_limit_usd", "monthly_usage_usd", "monthly_window_start",
			"member_id", "member_role", "member_status", "member_quota_limit", "member_quota_used",
		}).AddRow(
			teamID, "Acme", service.TeamStatusActive, int64(10), subID, 42.5,
			100.0, 12.0, now,
			500.0, 25.0, now,
			int64(301), service.TeamRoleAdmin, service.TeamMemberStatusActive, 50.0, 5.0,
		))

	teamKey := &service.APIKey{ID: 2, UserID: userID, TeamID: &teamID}
	require.NoError(t, repo.attachTeamAuthContext(context.Background(), teamKey))
	require.NotNil(t, teamKey.Team)
	require.Equal(t, teamID, teamKey.Team.ID)
	require.NotNil(t, teamKey.Team.SubsiteID)
	require.Equal(t, subID, *teamKey.Team.SubsiteID)
	require.Equal(t, 42.5, teamKey.Team.Balance)
	require.NotNil(t, teamKey.TeamMember)
	require.Equal(t, int64(301), teamKey.TeamMember.ID)
	require.Equal(t, service.TeamRoleAdmin, teamKey.TeamMember.Role)
	require.Equal(t, service.TeamMemberStatusActive, teamKey.TeamMember.Status)
	require.Equal(t, 50.0, teamKey.TeamMember.QuotaLimit)

	// 3. DisableTeamKeysByTeamID & DisableTeamKeysByTeamAndUserID.
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys`)).
		WithArgs(service.StatusAPIKeyDisabled, teamID).
		WillReturnResult(sqlmock.NewResult(0, 4))
	require.NoError(t, repo.DisableTeamKeysByTeamID(context.Background(), teamID))

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys`)).
		WithArgs(service.StatusAPIKeyDisabled, teamID, userID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.DisableTeamKeysByTeamAndUserID(context.Background(), teamID, userID))

	require.NoError(t, mock.ExpectationsWereMet())
}
