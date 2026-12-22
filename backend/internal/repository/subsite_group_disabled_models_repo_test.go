package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_GroupDisabledModels_AtomicUpsertAndScan(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("UpsertGroupConfig sets disabled_models when DisabledModelsSet=true", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := NewSubsiteRepository(db)
		cfg := &service.SubsiteGroupConfig{
			SubsiteID:         10,
			GroupID:           20,
			Enabled:           true,
			DisplayName:       "Alpha",
			RateMultiplier:    1.5,
			DisabledModels:    []string{"gpt-4o", "claude-opus-4-6"},
			DisabledModelsSet: true,
			SortOrder:         1,
		}

		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_group_configs (subsite_id, group_id, enabled, display_name, description, hide_description, rate_multiplier, allow_image_generation, image_rate_multiplier, disabled_models, ccs_preferred_model, sort_order)`)).
			WithArgs(
				int64(10), int64(20), true, "Alpha", "", false, 1.5, nil, nil,
				[]byte(`["gpt-4o","claude-opus-4-6"]`), "", 1,
				false, false, true, false,
			).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "created_at", "updated_at", "allow_image_generation", "image_rate_multiplier", "disabled_models", "ccs_preferred_model",
			}).AddRow(int64(99), now, now, nil, nil, []byte(`["gpt-4o","claude-opus-4-6"]`), ""))

		require.NoError(t, repo.UpsertGroupConfig(ctx, cfg))
		require.Equal(t, int64(99), cfg.ID)
		require.Equal(t, []string{"gpt-4o", "claude-opus-4-6"}, cfg.DisabledModels)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UpsertGroupConfig preserves existing disabled_models when DisabledModelsSet=false", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := NewSubsiteRepository(db)
		cfg := &service.SubsiteGroupConfig{
			SubsiteID:         10,
			GroupID:           20,
			Enabled:           true,
			DisplayName:       "Alpha Renamed",
			RateMultiplier:    1.6,
			DisabledModels:    nil,
			DisabledModelsSet: false,
			SortOrder:         1,
		}

		mock.ExpectQuery(regexp.QuoteMeta(`disabled_models = CASE WHEN $15::boolean THEN EXCLUDED.disabled_models ELSE subsite_group_configs.disabled_models END`)).
			WithArgs(
				int64(10), int64(20), true, "Alpha Renamed", "", false, 1.6, nil, nil,
				[]byte(`[]`), "", 1,
				false, false, false, false,
			).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "created_at", "updated_at", "allow_image_generation", "image_rate_multiplier", "disabled_models", "ccs_preferred_model",
			}).AddRow(int64(99), now, now, nil, nil, []byte(`["gpt-4o"]`), "claude-sonnet-5-5"))

		require.NoError(t, repo.UpsertGroupConfig(ctx, cfg))
		require.Equal(t, []string{"gpt-4o"}, cfg.DisabledModels)
		require.Equal(t, "claude-sonnet-5-5", cfg.CCSPreferredModel)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("BatchUpsertGroupConfigs honors DisabledModelsSet per row", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)
		c1 := &service.SubsiteGroupConfig{
			SubsiteID:         10,
			GroupID:           20,
			Enabled:           true,
			DisplayName:       "G1",
			RateMultiplier:    1.2,
			DisabledModels:    []string{"gpt-4o"},
			DisabledModelsSet: true,
		}
		c2 := &service.SubsiteGroupConfig{
			SubsiteID:         10,
			GroupID:           21,
			Enabled:           true,
			DisplayName:       "G2",
			RateMultiplier:    1.3,
			DisabledModels:    nil,
			DisabledModelsSet: false,
		}

		mock.ExpectBegin()
		prep := mock.ExpectPrepare(regexp.QuoteMeta(`disabled_models = CASE WHEN $15::boolean THEN EXCLUDED.disabled_models ELSE subsite_group_configs.disabled_models END`))
		prep.ExpectQuery().
			WithArgs(int64(10), int64(20), true, "G1", "", false, 1.2, nil, nil, []byte(`["gpt-4o"]`), "", 0, false, false, true, false).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at", "allow_image_generation", "image_rate_multiplier", "disabled_models", "ccs_preferred_model"}).
				AddRow(int64(1), now, now, nil, nil, []byte(`["gpt-4o"]`), ""))
		prep.ExpectQuery().
			WithArgs(int64(10), int64(21), true, "G2", "", false, 1.3, nil, nil, []byte(`[]`), "", 0, false, false, false, false).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at", "allow_image_generation", "image_rate_multiplier", "disabled_models", "ccs_preferred_model"}).
				AddRow(int64(2), now, now, nil, nil, []byte(`["gemini-2.5-pro"]`), "gemini-4-neon"))
		mock.ExpectCommit()

		require.NoError(t, repo.BatchUpsertGroupConfigs(ctx, []*service.SubsiteGroupConfig{c1, c2}))
		require.Equal(t, []string{"gpt-4o"}, c1.DisabledModels)
		require.Equal(t, []string{"gemini-2.5-pro"}, c2.DisabledModels)
		require.Equal(t, "gemini-4-neon", c2.CCSPreferredModel)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UpsertGroupDisplay and ListGroupConfigsBySubsiteID preserve and scan disabled_models", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)
		name := "Inline Renamed"
		cols := []string{
			"id", "subsite_id", "group_id", "enabled", "display_name", "description", "hide_description",
			"rate_multiplier", "allow_image_generation", "image_rate_multiplier", "disabled_models",
			"ccs_preferred_model", "sort_order", "created_at", "updated_at",
		}
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_group_configs (subsite_id, group_id, enabled, display_name, description, hide_description, ccs_preferred_model, rate_multiplier, sort_order)`)).
			WithArgs(int64(10), int64(20), "Inline Renamed", "", false, "", 1.0, true, false, false, false).
			WillReturnRows(sqlmock.NewRows(cols).AddRow(
				int64(99), int64(10), int64(20), true, "Inline Renamed", "", false,
				1.5, nil, nil, []byte(`["claude-opus-4-6"]`),
				"claude-sonnet-5-5", 1, now, now,
			))

		updated, err := repo.UpsertGroupDisplay(ctx, 10, 20, service.SubsiteGroupDisplayPatch{DisplayName: &name}, 1.0)
		require.NoError(t, err)
		require.Equal(t, []string{"claude-opus-4-6"}, updated.DisabledModels)
		require.Equal(t, "claude-sonnet-5-5", updated.CCSPreferredModel)

		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, subsite_id, group_id, enabled, display_name, description, hide_description, rate_multiplier::double precision, allow_image_generation, image_rate_multiplier::double precision, disabled_models, ccs_preferred_model, sort_order, created_at, updated_at`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows(cols).
				AddRow(int64(99), int64(10), int64(20), true, "Inline Renamed", "", false, 1.5, nil, nil, []byte(`["claude-opus-4-6"]`), "claude-sonnet-5-5", 1, now, now).
				AddRow(int64(100), int64(10), int64(21), true, "Clean", "", false, 1.2, nil, nil, []byte(`[]`), "", 2, now, now))

		list, err := repo.ListGroupConfigsBySubsiteID(ctx, 10)
		require.NoError(t, err)
		require.Len(t, list, 2)
		require.Equal(t, []string{"claude-opus-4-6"}, list[0].DisabledModels)
		require.Equal(t, "claude-sonnet-5-5", list[0].CCSPreferredModel)
		require.Nil(t, list[1].DisabledModels)
		require.Equal(t, "", list[1].CCSPreferredModel)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
