//go:build unit

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func newEntSlice4ASQLiteClient(t *testing.T) (*dbent.Client, *sql.DB) {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	dsn := fmt.Sprintf("file:%s_%d?mode=memory&cache=shared&_fk=1", name, time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	require.NoError(t, service.EnsureCoreHubSQLiteTables(context.Background(), db))
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS api_key_hashes (
			api_key_id INTEGER PRIMARY KEY,
			key_hash TEXT NOT NULL UNIQUE,
			key_prefix TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL,
			updated_at TIMESTAMP NOT NULL
		);
		CREATE TABLE IF NOT EXISTS api_key_secrets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			api_key_id INTEGER NOT NULL UNIQUE,
			user_id INTEGER NOT NULL,
			version INTEGER NOT NULL DEFAULT 1,
			kdf TEXT NOT NULL,
			sealed TEXT NOT NULL,
			auth_factor TEXT,
			created_at TIMESTAMP NOT NULL,
			updated_at TIMESTAMP NOT NULL
		);
		CREATE TABLE IF NOT EXISTS proxies (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			protocol TEXT NOT NULL,
			host TEXT NOT NULL,
			port INTEGER NOT NULL,
			username TEXT NULL,
			password TEXT NULL,
			password_cipher TEXT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			expires_at DATETIME NULL,
			fallback_mode TEXT NOT NULL DEFAULT 'none',
			backup_proxy_id INTEGER NULL,
			expiry_warn_days INTEGER NOT NULL DEFAULT 7,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			deleted_at DATETIME NULL
		);
		CREATE TABLE IF NOT EXISTS user_subscriptions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			starts_at DATETIME NOT NULL,
			expires_at DATETIME NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			daily_window_start DATETIME NULL,
			weekly_window_start DATETIME NULL,
			monthly_window_start DATETIME NULL,
			daily_usage_usd REAL NOT NULL DEFAULT 0,
			weekly_usage_usd REAL NOT NULL DEFAULT 0,
			monthly_usage_usd REAL NOT NULL DEFAULT 0,
			assigned_by INTEGER NULL,
			assigned_at DATETIME NOT NULL,
			notes TEXT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			deleted_at DATETIME NULL
		);
		CREATE TABLE IF NOT EXISTS scheduled_test_plans (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id INTEGER NOT NULL
		);
	`)
	require.NoError(t, err)
	return client, db
}

func TestEntMigrationSlice4A_GroupSQL_CRUDTriStateAndSoftDelete(t *testing.T) {
	client, db := newEntSlice4ASQLiteClient(t)
	ctx := context.Background()
	repo := newGroupRepositoryWithSQL(client, nil)

	// Validation parity: negative nullable price & >100 runes rejected; 100 CJK runes accepted.
	negPrice := -0.01
	require.Error(t, repo.Create(ctx, &service.Group{
		Name:             "bad-price",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		SearchPricePer1k: &negPrice,
	}))
	require.Error(t, repo.Create(ctx, &service.Group{
		Name:             strings.Repeat("组", 101),
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
	}))

	searchURL := "https://search.example.invalid/v1"
	searchKey := "provider-token-1"
	searchPrice := 1.25
	fastMult := 1.8
	g := &service.Group{
		Name:                      strings.Repeat("组", 50),
		Description:               "slice4a group",
		Platform:                  service.PlatformOpenAI,
		Status:                    service.StatusActive,
		SubscriptionType:          service.SubscriptionTypeStandard,
		RateMultiplier:            1.2,
		SearchPricePer1k:          &searchPrice,
		SearchProviderBaseURL:     &searchURL,
		SearchProviderAPIKey:      &searchKey,
		OpenAIFastMultiplier:      &fastMult,
		SupportedModelScopes:      []string{"claude", "gemini_text"},
		ModelRoutingEnabled:       true,
		ModelRouting:              map[string][]int64{"gpt-*": {10, 20}},
		DuplicateOperationID:      "dup-op-slice4a-1",
		ReturnRequestedModel:      true,
		AllowMessagesDispatch:     true,
		DefaultMappedModel:        "gpt-5.4",
		MaxReasoningEffort:        "high",
		ProfitControlEnabled:      true,
		ProfitMinMargin:           0.15,
		ProfitSafetyBuffer:        0.05,
		DefaultValidityDays:       30,
		MCPXMLInject:              true,
		LongContextPricingEnabled: true,
	}
	require.NoError(t, repo.Create(ctx, g))
	require.Positive(t, g.ID)

	loaded, err := repo.GetByID(ctx, g.ID)
	require.NoError(t, err)
	require.Equal(t, g.Name, loaded.Name)
	require.Equal(t, []string{"claude", "gemini_text"}, loaded.SupportedModelScopes)
	require.Equal(t, map[string][]int64{"gpt-*": {10, 20}}, loaded.ModelRouting)
	require.NotNil(t, loaded.SearchProviderBaseURL)
	require.Equal(t, searchURL, *loaded.SearchProviderBaseURL)
	require.NotNil(t, loaded.SearchProviderAPIKey)
	require.Equal(t, searchKey, *loaded.SearchProviderAPIKey)

	// Duplicate operation lookup.
	byOp, err := repo.FindByDuplicateOperationID(ctx, "dup-op-slice4a-1")
	require.NoError(t, err)
	require.NotNil(t, byOp)
	require.Equal(t, g.ID, byOp.ID)

	// Tri-state search provider update: nil preserves; empty string clears to NULL.
	loaded.Description = "updated desc"
	loaded.SearchProviderBaseURL = nil
	loaded.SearchProviderAPIKey = nil
	require.NoError(t, repo.Update(ctx, loaded))

	afterNilUpdate, err := repo.GetByIDLite(ctx, g.ID)
	require.NoError(t, err)
	require.Equal(t, "updated desc", afterNilUpdate.Description)
	require.NotNil(t, afterNilUpdate.SearchProviderBaseURL)
	require.Equal(t, searchURL, *afterNilUpdate.SearchProviderBaseURL)
	require.NotNil(t, afterNilUpdate.SearchProviderAPIKey)
	require.Equal(t, searchKey, *afterNilUpdate.SearchProviderAPIKey)

	empty := ""
	afterNilUpdate.SearchProviderBaseURL = &empty
	afterNilUpdate.SearchProviderAPIKey = &empty
	require.NoError(t, repo.Update(ctx, afterNilUpdate))

	afterClear, err := repo.GetByIDLite(ctx, g.ID)
	require.NoError(t, err)
	require.Nil(t, afterClear.SearchProviderBaseURL)
	require.Nil(t, afterClear.SearchProviderAPIKey)

	// PaymentConfigService.GetGroupInfoMap reads active groups via raw SQL.
	payCfgSvc := service.NewPaymentConfigService(client, nil, nil)
	infoMap := payCfgSvc.GetGroupInfoMap(ctx, []*service.SubscriptionPlan{{GroupID: g.ID}, {GroupID: 999999}})
	require.Contains(t, infoMap, g.ID)
	require.Equal(t, g.Name, infoMap[g.ID].Name)
	require.Equal(t, service.PlatformOpenAI, infoMap[g.ID].Platform)
	require.NotContains(t, infoMap, int64(999999))

	// Active listing + ExistsByName + soft-delete parity + reuse name after soft-delete.
	exists, err := repo.ExistsByName(ctx, g.Name)
	require.NoError(t, err)
	require.True(t, exists)

	activeIDs, err := repo.ListActiveIDs(ctx)
	require.NoError(t, err)
	require.Equal(t, []int64{g.ID}, activeIDs)

	require.NoError(t, repo.Delete(ctx, g.ID))

	_, err = repo.GetByID(ctx, g.ID)
	require.ErrorIs(t, err, service.ErrGroupNotFound)
	exists, err = repo.ExistsByName(ctx, g.Name)
	require.NoError(t, err)
	require.False(t, exists)

	// SkipSoftDelete still sees the deleted row.
	rawDeleted, err := queryGroupOnly(mixins.SkipSoftDelete(ctx), client, `SELECT `+groupSQLColumns+` FROM groups WHERE id = $1`, g.ID)
	require.NoError(t, err)
	require.Equal(t, g.ID, rawDeleted.ID)

	// Recreating a group with the same name after soft-delete succeeds.
	recreated := &service.Group{
		Name:             g.Name,
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.0,
	}
	require.NoError(t, repo.Create(ctx, recreated))
	require.NotEqual(t, g.ID, recreated.ID)
	_ = db
}

func TestEntMigrationSlice4A_APIKeySQL_CRUDFiltersAndTxRollback(t *testing.T) {
	client, db := newEntSlice4ASQLiteClient(t)
	ctx := context.Background()
	groupRepo := newGroupRepositoryWithSQL(client, nil)
	keyRepo := newAPIKeyRepositoryWithSQL(client, db)

	u, err := client.User.Create().
		SetEmail("slice4a-apikey@example.com").
		SetPasswordHash("hash").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		Save(ctx)
	require.NoError(t, err)

	g := &service.Group{
		Name:             "slice4a-key-group",
		Platform:         service.PlatformAnthropic,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.0,
	}
	require.NoError(t, groupRepo.Create(ctx, g))

	disabledTool := false
	exp := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	rawToken := "tok-slice4a-primary-cred-0001"
	k := &service.APIKey{
		UserID:                       u.ID,
		GroupID:                      &g.ID,
		Key:                          rawToken,
		Name:                         "slice4a-key",
		Status:                       service.StatusActive,
		IPWhitelist:                  []string{"203.0.113.1/32"},
		IPBlacklist:                  []string{"198.51.100.0/24"},
		AutoBlockDatacenterIPs:       true,
		Quota:                        50.0,
		RateLimit5h:                  10.0,
		ExpiresAt:                    &exp,
		ConcurrencyLimit:             4,
		AnthropicCacheTTLMode:        service.AnthropicCacheTTLMode1h,
		DeepSeekToolInjectionEnabled: &disabledTool,
	}
	require.NoError(t, keyRepo.Create(ctx, k))
	require.Positive(t, k.ID)

	loaded, err := keyRepo.GetByID(ctx, k.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"203.0.113.1/32"}, loaded.IPWhitelist)
	require.Equal(t, []string{"198.51.100.0/24"}, loaded.IPBlacklist)
	require.True(t, loaded.AutoBlockDatacenterIPs)
	require.False(t, loaded.IsDeepSeekToolInjectionEnabled())
	require.Equal(t, service.AnthropicCacheTTLMode1h, loaded.AnthropicCacheTTLMode)
	require.NotNil(t, loaded.Group)
	require.Equal(t, g.ID, loaded.Group.ID)
	require.NotNil(t, loaded.User)
	require.Equal(t, u.ID, loaded.User.ID)

	authKey, err := keyRepo.GetByKeyForAuth(ctx, rawToken)
	require.NoError(t, err)
	require.Equal(t, k.ID, authKey.ID)
	require.NotNil(t, authKey.Group)
	require.False(t, authKey.IsDeepSeekToolInjectionEnabled())

	// Transaction rollback via txCtx must roll back api_keys and api_key_hashes together.
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)
	rolledToken := "tok-slice4a-rollback-cred-0002"
	rolledKey := &service.APIKey{
		UserID: u.ID,
		Key:    rolledToken,
		Name:   "rolled-back",
		Status: service.StatusActive,
	}
	require.NoError(t, keyRepo.Create(txCtx, rolledKey))
	require.NoError(t, tx.Rollback())

	exists, err := keyRepo.ExistsByKey(ctx, rolledToken)
	require.NoError(t, err)
	require.False(t, exists)

	// Soft-delete hides from default reads, visible via SkipSoftDelete.
	require.NoError(t, keyRepo.Delete(ctx, k.ID))
	_, err = keyRepo.GetByID(ctx, k.ID)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	_, err = keyRepo.GetByKeyForAuth(ctx, rawToken)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)

	deletedRow, err := queryAPIKeyOnly(mixins.SkipSoftDelete(ctx), client, `SELECT `+apiKeySQLColumns+` FROM api_keys WHERE id = $1`, k.ID)
	require.NoError(t, err)
	require.Equal(t, k.ID, deletedRow.ID)
}

func TestEntMigrationSlice4A_AccountSQL_CRUDSealedAndParentFK(t *testing.T) {
	client, db := newEntSlice4ASQLiteClient(t)
	ctx := context.Background()
	groupRepo := newGroupRepositoryWithSQL(client, nil)
	accountRepo := newAccountRepositoryWithSQL(client, db, nil)

	g := &service.Group{
		Name:             "slice4a-acc-group",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.0,
	}
	require.NoError(t, groupRepo.Create(ctx, g))

	// Sealed at-rest create + read + update round-trip.
	configureRepositoryAtRest(t)
	acc := &service.Account{
		Name:        "slice4a-sealed-acc",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    10,
		Credentials: map[string]any{"api_key": "tok-sealed-roundtrip-1", "base_url": "https://upstream.example.invalid/v1"},
		Extra:       map[string]any{"crs_account_id": "crs-slice4a-1", "custom_tag": "alpha"},
	}
	require.NoError(t, accountRepo.Create(ctx, acc))
	require.Positive(t, acc.ID)

	// Stored credentials column must be sealed and credentials_cipher populated.
	var storedCreds string
	var storedCipher sql.NullString
	require.NoError(t, scanSingleRow(ctx, client, `SELECT credentials, credentials_cipher FROM accounts WHERE id = $1`, []any{acc.ID}, &storedCreds, &storedCipher))
	require.Contains(t, storedCreds, `"_sealed":true`)
	require.NotContains(t, storedCreds, "tok-sealed-roundtrip-1")
	require.True(t, storedCipher.Valid && atrest.IsEncrypted(storedCipher.String))

	loaded, err := accountRepo.GetByID(ctx, acc.ID)
	require.NoError(t, err)
	require.Equal(t, "tok-sealed-roundtrip-1", loaded.Credentials["api_key"])
	require.Equal(t, "https://upstream.example.invalid/v1", loaded.Credentials["base_url"])

	// Account-group binding + GetGroups + ListByGroup + GetByCRSAccountID + FindByExtraField.
	require.NoError(t, insertAccountGroups(ctx, client, []service.AccountGroup{
		{AccountID: acc.ID, GroupID: g.ID, Priority: 1},
	}))
	groups, err := accountRepo.GetGroups(ctx, acc.ID)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, g.ID, groups[0].ID)

	byGroup, err := accountRepo.ListByGroup(ctx, g.ID)
	require.NoError(t, err)
	require.Len(t, byGroup, 1)
	require.Equal(t, acc.ID, byGroup[0].ID)

	byCRS, err := accountRepo.GetByCRSAccountID(ctx, "crs-slice4a-1")
	require.NoError(t, err)
	require.NotNil(t, byCRS)
	require.Equal(t, acc.ID, byCRS.ID)

	byExtra, err := accountRepo.FindByExtraField(ctx, "custom_tag", "alpha")
	require.NoError(t, err)
	require.Len(t, byExtra, 1)
	require.Equal(t, acc.ID, byExtra[0].ID)

	// Parent account FK with ON DELETE RESTRICT is enforced by CoreHubSQLiteSchemaDDL.
	parentID := acc.ID
	child := &service.Account{
		Name:            "slice4a-shadow",
		Platform:        service.PlatformOpenAI,
		Type:            service.AccountTypeAPIKey,
		Status:          service.StatusActive,
		Schedulable:     true,
		ParentAccountID: &parentID,
		QuotaDimension:  service.QuotaDimensionSpark,
		Credentials:     map[string]any{"api_key": "tok-child-1"},
	}
	require.NoError(t, accountRepo.Create(ctx, child))
	_, err = db.ExecContext(ctx, `DELETE FROM accounts WHERE id = $1`, acc.ID)
	require.Error(t, err, "parent_account_id ON DELETE RESTRICT must reject deleting referenced parent")

	// Soft-delete child and parent cleanly; verify default list excludes soft-deleted rows.
	require.NoError(t, accountRepo.Delete(ctx, child.ID))
	require.NoError(t, accountRepo.Delete(ctx, acc.ID))
	_, err = accountRepo.GetByID(ctx, acc.ID)
	require.ErrorIs(t, err, service.ErrAccountNotFound)

	listed, page, err := accountRepo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "", "", 0, "")
	require.NoError(t, err)
	require.Zero(t, page.Total)
	require.Empty(t, listed)

	// Simple-mode default group seeding works cleanly on SQLite.
	require.NoError(t, ensureSimpleModeDefaultGroups(ctx, client))
	activeAfterSeed, err := groupRepo.ListActiveLite(ctx)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(activeAfterSeed), 6)
}
