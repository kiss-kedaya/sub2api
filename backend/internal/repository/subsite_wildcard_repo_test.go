//go:build unit

package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepository_CreateWildcardDomainAtomic_QuotaAndPrimarySwitch(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &subsiteRepository{db: db}
	ctx := context.Background()
	now := time.Now().UTC()

	// 1. Quota exceeded -> rolls back without inserting.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(subsiteWildcardBaseDomainAdvisoryLockSQL)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
		WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`["sites.neutral.net"]`))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
		WithArgs(service.SettingKeySubsiteWildcardReservedPrefixes).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{}`))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE id = $1 FOR UPDATE`)).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM subsite_domains WHERE subsite_id = $1 AND domain_type = $2`)).
		WithArgs(int64(10), service.SubsiteDomainTypeWildcard).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectRollback()

	err = repo.CreateWildcardDomainAtomic(ctx, &service.SubsiteDomain{
		SubsiteID:          10,
		Domain:             "alpha.sites.neutral.net",
		DomainType:         service.SubsiteDomainTypeWildcard,
		WildcardBaseDomain: "sites.neutral.net",
		WildcardPrefix:     "alpha",
		VerifyToken:        "wc-1",
		DNSVerifiedAt:      &now,
		CertStatus:         service.SubsiteCertStatusPendingCert,
		Status:             service.SubsiteDomainStatusActive,
	}, 1, true)
	require.ErrorIs(t, err, service.ErrSubsiteWildcardQuotaExceeded)

	// 2. Under quota + no primary -> clears existing primary & inserts active wildcard primary.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(subsiteWildcardBaseDomainAdvisoryLockSQL)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
		WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`["sites.neutral.net"]`))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
		WithArgs(service.SettingKeySubsiteWildcardReservedPrefixes).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"sites.neutral.net":["shop"]}`))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE id = $1 FOR UPDATE`)).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM subsite_domains WHERE subsite_id = $1 AND domain_type = $2`)).
		WithArgs(int64(10), service.SubsiteDomainTypeWildcard).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM subsite_domains WHERE subsite_id = $1 AND is_primary = TRUE AND status = $2`)).
		WithArgs(int64(10), service.SubsiteDomainStatusActive).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_domains SET is_primary = FALSE, updated_at = NOW() WHERE subsite_id = $1 AND is_primary = TRUE`)).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_domains (subsite_id, domain, domain_type, wildcard_base_domain, wildcard_prefix, verify_token, dns_verified_at, cert_status, is_primary, status) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id, created_at, updated_at`)).
		WithArgs(int64(10), "alpha.sites.neutral.net", service.SubsiteDomainTypeWildcard, "sites.neutral.net", "alpha", "wc-1", &now, service.SubsiteCertStatusPendingCert, true, service.SubsiteDomainStatusActive).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(55), now, now))
	mock.ExpectCommit()

	dom := &service.SubsiteDomain{
		SubsiteID:          10,
		Domain:             "alpha.sites.neutral.net",
		DomainType:         service.SubsiteDomainTypeWildcard,
		WildcardBaseDomain: "sites.neutral.net",
		WildcardPrefix:     "alpha",
		VerifyToken:        "wc-1",
		DNSVerifiedAt:      &now,
		CertStatus:         service.SubsiteCertStatusPendingCert,
		Status:             service.SubsiteDomainStatusActive,
	}
	require.NoError(t, repo.CreateWildcardDomainAtomic(ctx, dom, 1, true))
	require.Equal(t, int64(55), dom.ID)
	require.True(t, dom.IsPrimary)

	// 3. Concurrently revoked wildcard base domain -> rejected under advisory lock without inserting.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(subsiteWildcardBaseDomainAdvisoryLockSQL)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
		WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`["other.neutral.net"]`))
	mock.ExpectRollback()

	revokedErr := repo.CreateWildcardDomainAtomic(ctx, &service.SubsiteDomain{
		SubsiteID:          10,
		Domain:             "late.sites.neutral.net",
		DomainType:         service.SubsiteDomainTypeWildcard,
		WildcardBaseDomain: "sites.neutral.net",
		WildcardPrefix:     "late",
		VerifyToken:        "wc-2",
		DNSVerifiedAt:      &now,
		CertStatus:         service.SubsiteCertStatusPendingCert,
		Status:             service.SubsiteDomainStatusActive,
	}, 2, true)
	require.ErrorIs(t, revokedErr, service.ErrSubsiteWildcardBaseDomainNotAllowed)

	// 4. Platform-reserved prefix -> rejected under advisory lock (case-insensitive exact match).
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(subsiteWildcardBaseDomainAdvisoryLockSQL)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
		WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`["sites.neutral.net"]`))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
		WithArgs(service.SettingKeySubsiteWildcardReservedPrefixes).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"sites.neutral.net":["shop"]}`))
	mock.ExpectRollback()

	reservedErr := repo.CreateWildcardDomainAtomic(ctx, &service.SubsiteDomain{
		SubsiteID:          10,
		Domain:             "shop.sites.neutral.net",
		DomainType:         service.SubsiteDomainTypeWildcard,
		WildcardBaseDomain: "sites.neutral.net",
		WildcardPrefix:     "SHOP",
		VerifyToken:        "wc-3",
		DNSVerifiedAt:      &now,
		CertStatus:         service.SubsiteCertStatusPendingCert,
		Status:             service.SubsiteDomainStatusActive,
	}, 2, true)
	require.ErrorIs(t, reservedErr, service.ErrSubsiteWildcardPrefixPlatformReserved)
	require.NoError(t, mock.ExpectationsWereMet())
}
