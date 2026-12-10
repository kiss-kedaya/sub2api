//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_LookupSubsiteRedeemCodeByPlaintext_HashAndLegacyFallback(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	lookupRepo, ok := repo.(service.SubsiteRedeemCodeLookupRepository)
	require.True(t, ok, "subsiteRepository must implement SubsiteRedeemCodeLookupRepository")

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	usedAt := now.Add(-2 * time.Hour)
	expiresAt := now.Add(24 * time.Hour)
	cols := []string{
		"id", "code_prefix", "type", "value", "status",
		"used_by", "used_by_username", "used_by_email", "used_at", "notes",
		"source_ref", "subsite_id", "created_at", "expires_at",
	}

	// 1. Hash hit on indexed code_hash column (scoped to subsite_id = 11).
	plainUsed := "SUB-USED-HASH-1234"
	hashUsed := service.HashRedeemCode(plainUsed)
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE rc.subsite_id = $1`) + `.*` + regexp.QuoteMeta(`AND rc.code_hash = $2 LIMIT 1`)).
		WithArgs(int64(11), hashUsed).
		WillReturnRows(sqlmock.NewRows(cols).AddRow(
			int64(501), "SUB-USED", service.RedeemTypeBalance, 25.5, service.StatusUsed,
			int64(9001), "alice_sub", "alice@example.test", usedAt, "vip recharge",
			"", int64(11), now.Add(-24*time.Hour), expiresAt,
		))

	got, err := lookupRepo.LookupSubsiteRedeemCodeByPlaintext(ctx, 11, hashUsed, plainUsed)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, int64(501), got.ID)
	require.Equal(t, "SUB-USED", got.CodePrefix)
	require.Equal(t, service.RedeemTypeBalance, got.Type)
	require.Equal(t, 25.5, got.Value)
	require.Equal(t, service.StatusUsed, got.Status)
	require.NotNil(t, got.UsedBy)
	require.Equal(t, int64(9001), *got.UsedBy)
	require.Equal(t, "alice_sub", got.UsedByUsername)
	require.Equal(t, "alice@example.test", got.UsedByEmail)
	require.NotNil(t, got.UsedAt)
	require.Equal(t, int64(11), got.SubsiteID)

	// 2. Hash miss falls back to legacy plaintext code column (still scoped to subsite_id = 11).
	plainLegacy := "LEGACY-PLAIN-9999"
	hashLegacy := service.HashRedeemCode(plainLegacy)
	mock.ExpectQuery(regexp.QuoteMeta(`AND rc.code_hash = $2 LIMIT 1`)).
		WithArgs(int64(11), hashLegacy).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`AND rc.code = $2 LIMIT 1`)).
		WithArgs(int64(11), plainLegacy).
		WillReturnRows(sqlmock.NewRows(cols).AddRow(
			int64(502), "LEGACY-P", service.RedeemTypeSubsiteBonus, 10.0, service.StatusUnused,
			nil, "", "", nil, "legacy promo",
			"", int64(11), now.Add(-48*time.Hour), nil,
		))

	gotLegacy, err := lookupRepo.LookupSubsiteRedeemCodeByPlaintext(ctx, 11, hashLegacy, plainLegacy)
	require.NoError(t, err)
	require.NotNil(t, gotLegacy)
	require.Equal(t, int64(502), gotLegacy.ID)
	require.Equal(t, service.RedeemTypeSubsiteBonus, gotLegacy.Type)
	require.Nil(t, gotLegacy.UsedBy)
	require.Equal(t, "", gotLegacy.UsedByUsername)
	require.Equal(t, "", gotLegacy.UsedByEmail)
	require.Nil(t, gotLegacy.UsedAt)

	// 3. Not found on both hash and legacy plaintext -> ErrRedeemCodeNotFound.
	plainMissing := "NO-SUCH-CODE"
	hashMissing := service.HashRedeemCode(plainMissing)
	mock.ExpectQuery(regexp.QuoteMeta(`AND rc.code_hash = $2 LIMIT 1`)).
		WithArgs(int64(11), hashMissing).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`AND rc.code = $2 LIMIT 1`)).
		WithArgs(int64(11), plainMissing).
		WillReturnError(sql.ErrNoRows)

	_, err = lookupRepo.LookupSubsiteRedeemCodeByPlaintext(ctx, 11, hashMissing, plainMissing)
	require.ErrorIs(t, err, service.ErrRedeemCodeNotFound)

	// 4. Invalid subsiteID or blank code short-circuits without DB queries.
	_, err = lookupRepo.LookupSubsiteRedeemCodeByPlaintext(ctx, 0, hashMissing, plainMissing)
	require.ErrorIs(t, err, service.ErrRedeemCodeNotFound)
	_, err = lookupRepo.LookupSubsiteRedeemCodeByPlaintext(ctx, 11, "", "   ")
	require.ErrorIs(t, err, service.ErrRedeemCodeNotFound)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ListSubsiteRedeemCodesSearchIncludesCodeHash(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()
	search := "FULL-CODE-SEARCH-8888"
	expectedHash := service.HashRedeemCode(search)
	cols := []string{"id", "code_prefix", "type", "value", "status", "used_by", "used_by_email", "used_at", "notes", "source_ref", "subsite_id", "created_at", "expires_at"}

	mock.ExpectQuery(regexp.QuoteMeta(`rc.code_hash = $2 OR rc.code = $3`)).
		WithArgs(int64(7), expectedHash, search, search+"%", "%"+search+"%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(regexp.QuoteMeta(`rc.code_hash = $2 OR rc.code = $3`)).
		WithArgs(int64(7), expectedHash, search, search+"%", "%"+search+"%", 20, 0).
		WillReturnRows(sqlmock.NewRows(cols))

	_, _, err = repo.ListSubsiteRedeemCodes(ctx, 7, service.SubsiteRedeemCodeFilter{
		Search:           search,
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
