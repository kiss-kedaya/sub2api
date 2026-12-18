package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type mergeAffiliateSubsiteWalletsOutput struct {
	ScannedOwners     int     `json:"scanned_owners"`
	MergedOwners      int     `json:"merged_owners"`
	TotalMergedAvail  float64 `json:"total_merged_avail"`
	TotalMergedFrozen float64 `json:"total_merged_frozen"`
	TotalMigratedRows int     `json:"total_migrated_rows"`
	TotalDebtOffset   float64 `json:"total_debt_offset"`
}

func runMergeAffiliateSubsiteWalletsCommand() {
	if service.CryptoAdminTestMode() {
		log.Fatal("read-only crypto test mode forbids affiliate subsite wallet merge writes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err := executeMergeAffiliateSubsiteWallets(
		ctx,
		os.Stdout,
		config.LoadForBootstrap,
		openAdmin2FAResetDatabase,
		func(ctx context.Context, db *sql.DB) (*service.AffiliateBatchWalletMergeResult, error) {
			drv := dbent.OpenDB(dbent.DialectPostgres, db)
			entClient := dbent.NewClient(dbent.Driver(drv))
			affRepo := repository.NewAffiliateRepository(entClient, db)
			merger, ok := affRepo.(service.AffiliateSubsiteWalletMerger)
			if !ok || merger == nil {
				return nil, errors.New("affiliate repository does not implement AffiliateSubsiteWalletMerger")
			}
			return merger.MergeAllActiveSubsiteOwnerAffiliateWallets(ctx)
		},
	); err != nil {
		log.Fatalf("Merge affiliate subsite wallets failed: %v", err)
	}
}

func executeMergeAffiliateSubsiteWallets(
	ctx context.Context,
	out io.Writer,
	loadConfig func() (*config.Config, error),
	openDatabase func(*config.Config) (*sql.DB, error),
	runMerge func(context.Context, *sql.DB) (*service.AffiliateBatchWalletMergeResult, error),
) error {
	if service.CryptoAdminTestMode() {
		return errors.New("read-only crypto test mode forbids affiliate subsite wallet merge writes")
	}
	cfg, err := loadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	db, err := openDatabase(cfg)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = db.Close() }()

	res, err := runMerge(ctx, db)
	if err != nil {
		return err
	}
	if res == nil {
		res = &service.AffiliateBatchWalletMergeResult{}
	}
	summary := mergeAffiliateSubsiteWalletsOutput{
		ScannedOwners:     res.ScannedOwners,
		MergedOwners:      res.MergedOwners,
		TotalMergedAvail:  res.TotalMergedAvail,
		TotalMergedFrozen: res.TotalMergedFrozen,
		TotalMigratedRows: res.TotalMigratedRows,
		TotalDebtOffset:   res.TotalDebtOffset,
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("marshal summary: %w", err)
	}
	log.Printf("merge-affiliate-subsite-wallets completed: %s", string(raw))
	if out != nil {
		if _, err := fmt.Fprintln(out, string(raw)); err != nil {
			return fmt.Errorf("write summary: %w", err)
		}
	}
	return nil
}
