package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestExecuteMergeAffiliateSubsiteWallets_PrintsJSONSummary(t *testing.T) {
	db, _, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var out bytes.Buffer
	err = executeMergeAffiliateSubsiteWallets(
		context.Background(),
		&out,
		func() (*config.Config, error) { return &config.Config{}, nil },
		func(*config.Config) (*sql.DB, error) { return db, nil },
		func(context.Context, *sql.DB) (*service.AffiliateBatchWalletMergeResult, error) {
			return &service.AffiliateBatchWalletMergeResult{
				ScannedOwners:     54,
				MergedOwners:      12,
				TotalMergedAvail:  345.67,
				TotalMergedFrozen: 89.12,
				TotalMigratedRows: 19,
				TotalDebtOffset:   15.5,
			}, nil
		},
	)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(out.Bytes()), &decoded))
	require.Equal(t, float64(54), decoded["scanned_owners"])
	require.Equal(t, float64(12), decoded["merged_owners"])
	require.InDelta(t, 345.67, decoded["total_merged_avail"], 1e-9)
	require.InDelta(t, 89.12, decoded["total_merged_frozen"], 1e-9)
	require.Equal(t, float64(19), decoded["total_migrated_rows"])
	require.InDelta(t, 15.5, decoded["total_debt_offset"], 1e-9)
}
