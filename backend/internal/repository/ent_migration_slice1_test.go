//go:build unit

package repository

import (
	"context"
	"database/sql"
	"fmt"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
	"strings"
	"testing"
	"time"
)

func newEntSlice1SQLiteClient(t *testing.T, ddl string) (*dbent.Client, *sql.DB) {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	dsn := fmt.Sprintf("file:%s_%d?mode=memory&cache=shared&_fk=1", name, time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	_, err = db.Exec(ddl)
	require.NoError(t, err)
	return client, db
}

func TestCompositeModelRouteRepository_SQL(t *testing.T) {
	client, _ := newEntSlice1SQLiteClient(t, `
		CREATE TABLE composite_model_routes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id INTEGER NOT NULL,
			public_model TEXT NOT NULL,
			match_type TEXT NOT NULL DEFAULT 'exact',
			target_platform TEXT NOT NULL,
			upstream_model TEXT NOT NULL DEFAULT '',
			endpoint TEXT NOT NULL DEFAULT 'any',
			priority INTEGER NOT NULL DEFAULT 100,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			notes TEXT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);
		CREATE UNIQUE INDEX idx_cmr_active ON composite_model_routes (group_id, endpoint, match_type, public_model) WHERE deleted_at IS NULL;
	`)

	ctx := context.Background()
	repo := NewCompositeModelRouteRepository(client)

	r1 := &service.CompositeModelRoute{
		GroupID: 10, PublicModel: "gpt-5", MatchType: "exact", TargetPlatform: "openai",
		UpstreamModel: "gpt-5-up", Endpoint: "responses", Priority: 20, Enabled: true, Notes: "primary",
	}
	require.NoError(t, repo.Create(ctx, r1))
	require.NotZero(t, r1.ID)

	// Duplicate active route maps to ErrCompositeRouteExists.
	dup := *r1
	dup.ID = 0
	require.ErrorIs(t, repo.Create(ctx, &dup), service.ErrCompositeRouteExists)

	r2 := &service.CompositeModelRoute{
		GroupID: 10, PublicModel: "claude-", MatchType: "prefix", TargetPlatform: "anthropic",
		UpstreamModel: "", Endpoint: "messages", Priority: 10, Enabled: false, Notes: "disabled",
	}
	require.NoError(t, repo.Create(ctx, r2))

	enabledOnly, err := repo.ListByGroup(ctx, 10, false)
	require.NoError(t, err)
	require.Len(t, enabledOnly, 1)
	require.Equal(t, r1.ID, enabledOnly[0].ID)

	allRoutes, err := repo.ListByGroup(ctx, 10, true)
	require.NoError(t, err)
	require.Len(t, allRoutes, 2)
	require.Equal(t, r2.ID, allRoutes[0].ID) // lower priority sorts first

	r1.Notes = "updated-note"
	r1.Priority = 5
	require.NoError(t, repo.Update(ctx, r1))

	allRoutes, err = repo.ListByGroup(ctx, 10, true)
	require.NoError(t, err)
	require.Equal(t, r1.ID, allRoutes[0].ID)
	require.Equal(t, "updated-note", allRoutes[0].Notes)

	require.NoError(t, repo.Delete(ctx, r1.ID))
	require.ErrorIs(t, repo.Delete(ctx, r1.ID), service.ErrCompositeRouteNotFound)
	require.ErrorIs(t, repo.Update(ctx, r1), service.ErrCompositeRouteNotFound)

	require.NoError(t, repo.DeleteByGroup(ctx, 10))
	remaining, err := repo.ListByGroup(ctx, 10, true)
	require.NoError(t, err)
	require.Empty(t, remaining)
}

func TestTLSFingerprintProfileRepository_SQL(t *testing.T) {
	client, _ := newEntSlice1SQLiteClient(t, `
		CREATE TABLE tls_fingerprint_profiles (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			description TEXT NULL,
			enable_grease BOOLEAN NOT NULL DEFAULT FALSE,
			cipher_suites TEXT NULL,
			curves TEXT NULL,
			point_formats TEXT NULL,
			signature_algorithms TEXT NULL,
			alpn_protocols TEXT NULL,
			supported_versions TEXT NULL,
			key_share_groups TEXT NULL,
			psk_modes TEXT NULL,
			extensions TEXT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);
	`)

	ctx := context.Background()
	repo := NewTLSFingerprintProfileRepository(client)

	missing, err := repo.GetByID(ctx, 999)
	require.NoError(t, err)
	require.Nil(t, missing)

	desc := "node profile"
	created, err := repo.Create(ctx, &model.TLSFingerprintProfile{
		Name:              "z-profile",
		Description:       &desc,
		EnableGREASE:      true,
		CipherSuites:      []uint16{0x1301, 0x1302},
		ALPNProtocols:     []string{"h2", "http/1.1"},
		SupportedVersions: []uint16{0x0304},
	})
	require.NoError(t, err)
	require.NotZero(t, created.ID)
	require.Equal(t, []uint16{0x1301, 0x1302}, created.CipherSuites)
	require.Equal(t, []string{"h2", "http/1.1"}, created.ALPNProtocols)
	require.NotNil(t, created.Curves)
	require.Empty(t, created.Curves)

	_, err = repo.Create(ctx, &model.TLSFingerprintProfile{Name: "a-profile"})
	require.NoError(t, err)

	list, err := repo.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, "a-profile", list[0].Name)
	require.Equal(t, "z-profile", list[1].Name)

	created.Description = nil
	created.CipherSuites = nil
	created.EnableGREASE = false
	updated, err := repo.Update(ctx, created)
	require.NoError(t, err)
	require.Nil(t, updated.Description)
	require.Empty(t, updated.CipherSuites)
	require.False(t, updated.EnableGREASE)

	require.NoError(t, repo.Delete(ctx, created.ID))
	require.Error(t, repo.Delete(ctx, created.ID))
}

func TestAnnouncementAndReadRepositories_SQL(t *testing.T) {
	client, _ := newEntSlice1SQLiteClient(t, `
		CREATE TABLE announcements (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			content TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'draft',
			notify_mode TEXT NOT NULL DEFAULT 'silent',
			targeting TEXT NOT NULL DEFAULT '{}',
			starts_at DATETIME NULL,
			ends_at DATETIME NULL,
			created_by INTEGER NULL,
			updated_by INTEGER NULL,
			subsite_id INTEGER NULL,
			show_on_subsites BOOLEAN NOT NULL DEFAULT FALSE,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);
		CREATE TABLE announcement_reads (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			announcement_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			read_at DATETIME NOT NULL,
			created_at DATETIME NOT NULL,
			UNIQUE(announcement_id, user_id)
		);
	`)

	ctx := context.Background()
	annRepo := NewAnnouncementRepository(client)
	readRepo := NewAnnouncementReadRepository(client)

	now := time.Now().UTC().Truncate(time.Second)
	subsiteID := int64(42)
	mainAnn := &service.Announcement{
		Title:          "Main Maintenance",
		Content:        "Scheduled upgrade",
		Status:         service.AnnouncementStatusActive,
		NotifyMode:     service.AnnouncementNotifyModePopup,
		ShowOnSubsites: true,
		Targeting: domain.AnnouncementTargeting{
			AnyOf: []domain.AnnouncementConditionGroup{
				{AllOf: []domain.AnnouncementCondition{{Type: domain.AnnouncementConditionTypeBalance, Operator: domain.AnnouncementOperatorGTE, Value: 10}}},
			},
		},
	}
	require.NoError(t, annRepo.Create(ctx, mainAnn))
	require.NotZero(t, mainAnn.ID)

	subAnn := &service.Announcement{
		Title:      "Subsite Promo",
		Content:    "Local discount",
		Status:     service.AnnouncementStatusActive,
		NotifyMode: service.AnnouncementNotifyModeSilent,
		SubsiteID:  &subsiteID,
	}
	require.NoError(t, annRepo.Create(ctx, subAnn))

	loaded, err := annRepo.GetByID(ctx, mainAnn.ID)
	require.NoError(t, err)
	require.Equal(t, "Main Maintenance", loaded.Title)
	require.Len(t, loaded.Targeting.AnyOf, 1)

	_, err = annRepo.GetByID(ctx, 99999)
	require.ErrorIs(t, err, service.ErrAnnouncementNotFound)

	// Search + scope filters (MainOnly vs SubsitesOnly)
	items, page, err := annRepo.List(ctx, pagination.PaginationParams{Page: 1, PageSize: 10, SortBy: "title", SortOrder: "asc"}, service.AnnouncementListFilters{Search: "promo"})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, items, 1)
	require.Equal(t, subAnn.ID, items[0].ID)

	mainOnlyItems, mainOnlyPage, err := annRepo.List(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, service.AnnouncementListFilters{MainOnly: true})
	require.NoError(t, err)
	require.Equal(t, int64(1), mainOnlyPage.Total)
	require.Len(t, mainOnlyItems, 1)
	require.Equal(t, mainAnn.ID, mainOnlyItems[0].ID)

	subOnlyItems, subOnlyPage, err := annRepo.List(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, service.AnnouncementListFilters{SubsitesOnly: true})
	require.NoError(t, err)
	require.Equal(t, int64(1), subOnlyPage.Total)
	require.Len(t, subOnlyItems, 1)
	require.Equal(t, subAnn.ID, subOnlyItems[0].ID)

	// Active scopes: main-site announcements are strictly isolated from subsites even if ShowOnSubsites=true
	activeMain, err := annRepo.ListActive(ctx, now)
	require.NoError(t, err)
	require.Len(t, activeMain, 1)
	require.Equal(t, mainAnn.ID, activeMain[0].ID)

	activeSubWithMain, err := annRepo.ListActiveForScope(ctx, now, service.AnnouncementActiveScope{SubsiteID: subsiteID, ShowMainAnnouncements: true})
	require.NoError(t, err)
	require.Len(t, activeSubWithMain, 1)
	require.Equal(t, subAnn.ID, activeSubWithMain[0].ID)

	activeSubOnly, err := annRepo.ListActiveForScope(ctx, now, service.AnnouncementActiveScope{SubsiteID: subsiteID, ShowMainAnnouncements: false})
	require.NoError(t, err)
	require.Len(t, activeSubOnly, 1)
	require.Equal(t, subAnn.ID, activeSubOnly[0].ID)

	// Reads (idempotent ON CONFLICT DO NOTHING)
	require.NoError(t, readRepo.MarkRead(ctx, mainAnn.ID, 100, now))
	require.NoError(t, readRepo.MarkRead(ctx, mainAnn.ID, 100, now.Add(time.Minute)))
	cnt, err := readRepo.CountByAnnouncementID(ctx, mainAnn.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), cnt)

	byUser, err := readRepo.GetReadMapByUser(ctx, 100, []int64{mainAnn.ID, subAnn.ID})
	require.NoError(t, err)
	require.Contains(t, byUser, mainAnn.ID)
	require.NotContains(t, byUser, subAnn.ID)

	byUsers, err := readRepo.GetReadMapByUsers(ctx, mainAnn.ID, []int64{100, 101})
	require.NoError(t, err)
	require.Contains(t, byUsers, int64(100))
	require.NotContains(t, byUsers, int64(101))

	// Batch mark-read (idempotent ON CONFLICT DO NOTHING, ignores duplicates and invalid IDs)
	batchReadRepo, ok := readRepo.(*announcementReadRepository)
	require.True(t, ok)
	extraMainIDs := make([]int64, 0, 25)
	for i := 0; i < 25; i++ {
		extra := &service.Announcement{
			Title:      fmt.Sprintf("Main Bulk %d", i),
			Content:    "Bulk content",
			Status:     service.AnnouncementStatusActive,
			NotifyMode: service.AnnouncementNotifyModeSilent,
		}
		require.NoError(t, annRepo.Create(ctx, extra))
		extraMainIDs = append(extraMainIDs, extra.ID)
	}
	batchInput := append([]int64{0, -1, mainAnn.ID, extraMainIDs[0]}, extraMainIDs...)
	require.NoError(t, batchReadRepo.MarkReadBatch(ctx, 100, batchInput, now))
	require.NoError(t, batchReadRepo.MarkReadBatch(ctx, 100, batchInput, now.Add(time.Minute)))
	bulkReadMap, err := readRepo.GetReadMapByUser(ctx, 100, append([]int64{mainAnn.ID, subAnn.ID}, extraMainIDs...))
	require.NoError(t, err)
	require.Len(t, bulkReadMap, 26)
	require.NotContains(t, bulkReadMap, subAnn.ID, "MarkReadBatch must only mark the provided IDs")
	otherUserReadMap, err := readRepo.GetReadMapByUser(ctx, 101, extraMainIDs)
	require.NoError(t, err)
	require.Empty(t, otherUserReadMap, "MarkReadBatch must not touch other users")

	// Subsite batch update & delete must only affect owned announcements
	concreteAnnRepo, ok := annRepo.(*announcementRepository)
	require.True(t, ok)
	updatedIDs, err := concreteAnnRepo.BatchUpdateStatusForSubsite(ctx, subsiteID, 7, []int64{mainAnn.ID, subAnn.ID}, service.AnnouncementStatusArchived)
	require.NoError(t, err)
	require.Equal(t, []int64{subAnn.ID}, updatedIDs)

	deletedIDs, err := concreteAnnRepo.BatchDeleteForSubsite(ctx, subsiteID, []int64{mainAnn.ID, subAnn.ID})
	require.NoError(t, err)
	require.Equal(t, []int64{subAnn.ID}, deletedIDs)
}

func TestUserAttributeRepositories_SQL(t *testing.T) {
	client, _ := newEntSlice1SQLiteClient(t, `
		CREATE TABLE user_attribute_definitions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			key TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT DEFAULT '',
			type TEXT NOT NULL,
			options TEXT DEFAULT '[]',
			required BOOLEAN NOT NULL DEFAULT FALSE,
			validation TEXT DEFAULT '{}',
			placeholder TEXT DEFAULT '',
			display_order INTEGER NOT NULL DEFAULT 0,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);
		CREATE UNIQUE INDEX idx_uad_key_active ON user_attribute_definitions(key) WHERE deleted_at IS NULL;
		CREATE TABLE user_attribute_values (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			attribute_id INTEGER NOT NULL,
			value TEXT DEFAULT '',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(user_id, attribute_id)
		);
	`)

	ctx := context.Background()
	defRepo := NewUserAttributeDefinitionRepository(client)
	valRepo := NewUserAttributeValueRepository(client)

	minLen := 2
	def := &service.UserAttributeDefinition{
		Key:        "company",
		Name:       "Company",
		Type:       service.AttributeTypeSelect,
		Options:    []service.UserAttributeOption{{Value: "acme", Label: "Acme"}},
		Required:   true,
		Validation: service.UserAttributeValidation{MinLength: &minLen},
		Enabled:    true,
	}
	require.NoError(t, defRepo.Create(ctx, def))
	require.NotZero(t, def.ID)

	exists, err := defRepo.ExistsByKey(ctx, "company")
	require.NoError(t, err)
	require.True(t, exists)

	loaded, err := defRepo.GetByKey(ctx, "company")
	require.NoError(t, err)
	require.Equal(t, def.ID, loaded.ID)
	require.Len(t, loaded.Options, 1)
	require.NotNil(t, loaded.Validation.MinLength)
	require.Equal(t, 2, *loaded.Validation.MinLength)

	require.NoError(t, defRepo.UpdateDisplayOrders(ctx, map[int64]int{def.ID: 5}))
	defs, err := defRepo.List(ctx, true)
	require.NoError(t, err)
	require.Len(t, defs, 1)
	require.Equal(t, 5, defs[0].DisplayOrder)

	require.NoError(t, valRepo.UpsertBatch(ctx, 1, []service.UpdateUserAttributeInput{{AttributeID: def.ID, Value: "acme"}}))
	require.NoError(t, valRepo.UpsertBatch(ctx, 1, []service.UpdateUserAttributeInput{{AttributeID: def.ID, Value: "beta"}}))
	vals, err := valRepo.GetByUserIDs(ctx, []int64{1, 2})
	require.NoError(t, err)
	require.Len(t, vals, 1)
	require.Equal(t, "beta", vals[0].Value)

	require.NoError(t, defRepo.Delete(ctx, def.ID))
	exists, err = defRepo.ExistsByKey(ctx, "company")
	require.NoError(t, err)
	require.False(t, exists)
	_, err = defRepo.GetByID(ctx, def.ID)
	require.ErrorIs(t, err, service.ErrAttributeDefinitionNotFound)
}

func TestUserPlatformQuotaRepository_ReadsAndReset_SQL(t *testing.T) {
	client, db := newEntSlice1SQLiteClient(t, `
		CREATE TABLE user_platform_quotas (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			platform TEXT NOT NULL,
			daily_limit_usd REAL NULL,
			weekly_limit_usd REAL NULL,
			monthly_limit_usd REAL NULL,
			daily_usage_usd REAL NOT NULL DEFAULT 0,
			weekly_usage_usd REAL NOT NULL DEFAULT 0,
			monthly_usage_usd REAL NOT NULL DEFAULT 0,
			daily_window_start DATETIME NULL,
			weekly_window_start DATETIME NULL,
			monthly_window_start DATETIME NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);
	`)

	ctx := context.Background()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	_, err := db.Exec(`
		INSERT INTO user_platform_quotas (
			user_id, platform, daily_limit_usd, daily_usage_usd, daily_window_start, created_at, updated_at, deleted_at
		) VALUES
			(1, 'openai', 50.0, 12.5, ?, ?, ?, NULL),
			(1, 'anthropic', 20.0, 5.0, ?, ?, ?, ?),
			(2, 'gemini', 30.0, 3.0, ?, ?, ?, NULL)
	`, now, now, now, now, now, now, now, now, now, now)
	require.NoError(t, err)

	repo := NewUserPlatformQuotaRepository(client)

	got, err := repo.GetByUserPlatform(ctx, 1, "openai")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.InDelta(t, 50.0, *got.DailyLimitUSD, 1e-9)
	require.InDelta(t, 12.5, got.DailyUsageUSD, 1e-9)

	// Soft-deleted platform returns nil
	deleted, err := repo.GetByUserPlatform(ctx, 1, "anthropic")
	require.NoError(t, err)
	require.Nil(t, deleted)

	byUser, err := repo.ListByUser(ctx, 1)
	require.NoError(t, err)
	require.Len(t, byUser, 1)

	byUsers, err := repo.ListByUsers(ctx, []int64{1, 2})
	require.NoError(t, err)
	require.Len(t, byUsers[1], 1)
	require.Len(t, byUsers[2], 1)

	nextStart := now.Add(24 * time.Hour)
	require.NoError(t, repo.ResetExpiredWindow(ctx, 1, "openai", "daily", nextStart))
	got, err = repo.GetByUserPlatform(ctx, 1, "openai")
	require.NoError(t, err)
	require.InDelta(t, 0.0, got.DailyUsageUSD, 1e-9)
	require.True(t, got.DailyWindowStart.Equal(nextStart))

	require.ErrorIs(t, repo.ResetExpiredWindow(ctx, 1, "anthropic", "daily", nextStart), ErrUserPlatformQuotaNotFound)
	require.Error(t, repo.ResetExpiredWindow(ctx, 1, "openai", "yearly", nextStart))
}

func TestPromoCodeRepository_SQL(t *testing.T) {
	client, _ := newEntSlice1SQLiteClient(t, `
		CREATE TABLE promo_codes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			bonus_amount REAL NOT NULL DEFAULT 0,
			max_uses INTEGER NOT NULL DEFAULT 0,
			used_count INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'active',
			expires_at DATETIME NULL,
			notes TEXT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);
		CREATE TABLE promo_code_usages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			promo_code_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			bonus_amount REAL NOT NULL DEFAULT 0,
			used_at DATETIME NOT NULL
		);
	`)

	ctx := context.Background()
	repo := NewPromoCodeRepository(client)

	u, err := service.CreateUserSQL(ctx, client, &service.User{Email: "promo-test@example.com", PasswordHash: "hash"})
	require.NoError(t, err)

	pc := &service.PromoCode{
		Code:        "SAVE50",
		BonusAmount: 12.5,
		MaxUses:     10,
		Status:      service.PromoCodeStatusActive,
		Notes:       "initial",
	}
	require.NoError(t, repo.Create(ctx, pc))
	require.NotZero(t, pc.ID)

	byCode, err := repo.GetByCode(ctx, "save50")
	require.NoError(t, err)
	require.Equal(t, pc.ID, byCode.ID)
	require.InDelta(t, 12.5, byCode.BonusAmount, 1e-9)

	// Increment used_count atomically, then Update with stale UsedCount=0 and verify used_count is preserved.
	require.NoError(t, repo.IncrementUsedCount(ctx, pc.ID))
	pc.UsedCount = 0
	pc.Notes = "edited"
	pc.BonusAmount = 15.0
	require.NoError(t, repo.Update(ctx, pc))

	reloaded, err := repo.GetByID(ctx, pc.ID)
	require.NoError(t, err)
	require.Equal(t, 1, reloaded.UsedCount)
	require.Equal(t, "edited", reloaded.Notes)
	require.InDelta(t, 15.0, reloaded.BonusAmount, 1e-9)

	usage := &service.PromoCodeUsage{
		PromoCodeID: pc.ID,
		UserID:      u.ID,
		BonusAmount: 15.0,
		UsedAt:      time.Now().UTC(),
	}
	require.NoError(t, repo.CreateUsage(ctx, usage))
	require.NotZero(t, usage.ID)

	gotUsage, err := repo.GetUsageByPromoCodeAndUser(ctx, pc.ID, u.ID)
	require.NoError(t, err)
	require.NotNil(t, gotUsage)
	require.Equal(t, usage.ID, gotUsage.ID)

	missingUsage, err := repo.GetUsageByPromoCodeAndUser(ctx, pc.ID, 99999)
	require.NoError(t, err)
	require.Nil(t, missingUsage)

	usages, page, err := repo.ListUsagesByPromoCode(ctx, pc.ID, pagination.PaginationParams{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, usages, 1)
	require.NotNil(t, usages[0].User)
	require.Equal(t, "promo-test@example.com", usages[0].User.Email)

	require.NoError(t, repo.Delete(ctx, pc.ID))
	_, err = repo.GetByID(ctx, pc.ID)
	require.ErrorIs(t, err, service.ErrPromoCodeNotFound)
	require.ErrorIs(t, repo.IncrementUsedCount(ctx, pc.ID), service.ErrPromoCodeNotFound)
}
