package wallet

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

func expectMetadataRead(mock sqlmock.Sqlmock, meta securityMetadata) {
	rows := sqlmock.NewRows([]string{
		"vault_ver", "sec_ver", "pool_cnt", "pool_max_id", "assign_cnt", "assign_max_id",
	}).AddRow(
		meta.vaultVersion, meta.securityVersion,
		meta.poolCount, meta.poolMaxID,
		meta.assignmentsCount, meta.assignmentsMaxID,
	)
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT updated_at::text \|\| ':' \|\| xmin::text FROM settings WHERE key = \$1\)`).
		WithArgs(settingVault, settingSecurity).
		WillReturnRows(rows)
}

func expectDigestRead(mock sqlmock.Sqlmock, d securityFullDigest) {
	rows := sqlmock.NewRows([]string{
		"vault_sha", "sec_sha", "pool_sha", "assign_sha",
	}).AddRow(
		d.vaultSHA256, d.securitySHA256,
		d.addresses.poolSHA256, d.addresses.assignmentsSHA256,
	)
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT encode\(sha256`).WithArgs(settingVault, settingSecurity).WillReturnRows(rows)
}

func TestCheckSecurityFastPathSkipsForUpdateAndFullScanWhenUnchanged(t *testing.T) {
	m, mock, raw := guardedManager(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	m.clock = func() time.Time { return now }

	state := emptySecurityState()
	existing := securityAddress(t, m, 100, 1)
	state.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
	encodedState, err := m.encodeSecurity(state)
	if err != nil {
		t.Fatal(err)
	}

	cleanMeta := securityMetadata{
		vaultVersion:     "2026-12-04 12:00:00+00:101",
		securityVersion:  "2026-12-04 12:00:00+00:102",
		poolCount:        0,
		poolMaxID:        0,
		assignmentsCount: 1,
		assignmentsMaxID: existing.ID,
	}

	// 1. Cold call runs full FOR UPDATE verification and populates fast cache.
	mock.ExpectBegin()
	securityVaultRead(mock, raw)
	mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedState))
	snapshotRead(mock, addressRows(existing))
	expectMetadataRead(mock, cleanMeta)
	mock.ExpectCommit()

	status, err := m.CheckSecurity(t.Context())
	if err != nil || status.Locked || !status.Initialized {
		t.Fatalf("cold CheckSecurity failed: status=%+v err=%v", status, err)
	}

	// 2. Warm call within 60s with unchanged metadata runs ONLY the lightweight metadata probe
	//    (no BeginTx, no FOR UPDATE, no securityDigestQuery, no snapshot scan).
	now = now.Add(30 * time.Second)
	expectMetadataRead(mock, cleanMeta)

	status2, err := m.CheckSecurity(t.Context())
	if err != nil || status2.Locked || !status2.Initialized {
		t.Fatalf("warm CheckSecurity metadata fast path failed: status=%+v err=%v", status2, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestCheckSecurityFastPathFallsBackToFullCheckOnDigestChange(t *testing.T) {
	t.Run("changed security metadata triggers digest and full check to observe remote lock", func(t *testing.T) {
		m, mock, raw := guardedManager(t)
		now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
		m.clock = func() time.Time { return now }

		state := emptySecurityState()
		existing := securityAddress(t, m, 100, 1)
		state.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
		encodedClean, err := m.encodeSecurity(state)
		if err != nil {
			t.Fatal(err)
		}
		cleanMeta := securityMetadata{
			vaultVersion:     "2026-12-04 12:00:00+00:101",
			securityVersion:  "2026-12-04 12:00:00+00:102",
			assignmentsCount: 1,
			assignmentsMaxID: existing.ID,
		}

		// Warm cache with clean state.
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(existing))
		expectMetadataRead(mock, cleanMeta)
		mock.ExpectCommit()
		if _, err := m.CheckSecurity(t.Context()); err != nil {
			t.Fatal(err)
		}

		// Sibling node locks security -> settings updated_at:xmin changes -> digest runs -> mismatch -> full FOR UPDATE check.
		lockedState := emptySecurityState()
		lockedState.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
		lockedState.Locked = true
		lockedState.Reason = "unauthorized_token_outflow"
		encodedLocked, err := m.encodeSecurity(lockedState)
		if err != nil {
			t.Fatal(err)
		}

		lockedMeta := cleanMeta
		lockedMeta.securityVersion = "2026-12-04 12:00:05+00:205"
		expectMetadataRead(mock, lockedMeta)
		changedDigest := securityFullDigest{
			vaultSHA256:    sha256Hex(raw),
			securitySHA256: sha256Hex(encodedLocked),
			addresses:      computeAddressDigest(state.Assignments, state.Pool),
		}
		expectDigestRead(mock, changedDigest)
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedLocked))
		mock.ExpectRollback()

		status, err := m.CheckSecurity(t.Context())
		if !errors.Is(err, ErrSecurityLocked) || !status.Locked {
			t.Fatalf("expected ErrSecurityLocked after remote lock, got status=%+v err=%v", status, err)
		}
		if m.securityFastCache.Load() != nil {
			t.Fatal("fast cache must be cleared when locked")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("in-place single-row address tampering is caught on periodic digest expiry and triggers lock", func(t *testing.T) {
		m, mock, raw := guardedManager(t)
		now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
		m.clock = func() time.Time { return now }

		state := emptySecurityState()
		existing := securityAddress(t, m, 100, 1)
		state.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
		encodedClean, err := m.encodeSecurity(state)
		if err != nil {
			t.Fatal(err)
		}
		cleanMeta := securityMetadata{
			vaultVersion:     "2026-12-04 12:00:00+00:101",
			securityVersion:  "2026-12-04 12:00:00+00:102",
			assignmentsCount: 1,
			assignmentsMaxID: existing.ID,
		}

		// Warm cache.
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(existing))
		expectMetadataRead(mock, cleanMeta)
		mock.ExpectCommit()
		if _, err := m.CheckSecurity(t.Context()); err != nil {
			t.Fatal(err)
		}

		// Tamper address IN PLACE on the exact same row (same id, user_id, derivation_index, count, metadata).
		tamperedRow := existing
		tamperedRow.Address = "0x000000000000000000000000000000000000dead"
		tamperedMap := map[string]addressSnapshot{
			snapshotKey(tamperedRow.UserID, tamperedRow.Family): tamperedRow,
		}
		cleanDigest := computeAddressDigest(state.Assignments, state.Pool)
		tamperedAddrDigest := computeAddressDigest(tamperedMap, state.Pool)
		if cleanDigest == tamperedAddrDigest {
			t.Fatal("in-place address tampering must produce a different canonical digest")
		}

		now = now.Add(securityDigestVerifyInterval + time.Second)
		expectMetadataRead(mock, cleanMeta)
		expectDigestRead(mock, securityFullDigest{
			vaultSHA256:    sha256Hex(raw),
			securitySHA256: sha256Hex(encodedClean),
			addresses:      tamperedAddrDigest,
		})
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(tamperedRow))
		mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec("INSERT INTO crypto_signer_audit").WithArgs("security_lock", "", 0, 0, "", "", "", "locked", "deposit_address_changed",
			nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		status, err := m.CheckSecurity(t.Context())
		if !errors.Is(err, ErrSecurityLocked) || !status.Locked {
			t.Fatalf("expected ErrSecurityLocked on in-place address tamper, got status=%+v err=%v", status, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("swapping two user assignments is caught on periodic digest expiry and triggers lock", func(t *testing.T) {
		m, mock, raw := guardedManager(t)
		now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
		m.clock = func() time.Time { return now }

		state := emptySecurityState()
		rowA := securityAddress(t, m, 100, 1)
		rowB := securityAddress(t, m, 200, 2)
		state.Assignments[snapshotKey(rowA.UserID, rowA.Family)] = rowA
		state.Assignments[snapshotKey(rowB.UserID, rowB.Family)] = rowB
		encodedClean, err := m.encodeSecurity(state)
		if err != nil {
			t.Fatal(err)
		}
		cleanMeta := securityMetadata{
			vaultVersion:     "2026-12-04 12:00:00+00:101",
			securityVersion:  "2026-12-04 12:00:00+00:102",
			assignmentsCount: 2,
			assignmentsMaxID: rowB.ID,
		}

		// Warm cache.
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(rowA, rowB))
		expectMetadataRead(mock, cleanMeta)
		mock.ExpectCommit()
		if _, err := m.CheckSecurity(t.Context()); err != nil {
			t.Fatal(err)
		}

		// Swap user_id between rowA and rowB (identical row count, MAX(id), metadata).
		swappedA := rowA
		swappedB := rowB
		swappedA.UserID, swappedB.UserID = rowB.UserID, rowA.UserID
		swappedMap := map[string]addressSnapshot{
			snapshotKey(swappedA.UserID, swappedA.Family): swappedA,
			snapshotKey(swappedB.UserID, swappedB.Family): swappedB,
		}
		cleanDigest := computeAddressDigest(state.Assignments, state.Pool)
		swappedDigest := computeAddressDigest(swappedMap, state.Pool)
		if cleanDigest == swappedDigest {
			t.Fatal("swapping two assignments must produce a different canonical digest")
		}

		now = now.Add(securityDigestVerifyInterval + time.Second)
		expectMetadataRead(mock, cleanMeta)
		expectDigestRead(mock, securityFullDigest{
			vaultSHA256:    sha256Hex(raw),
			securitySHA256: sha256Hex(encodedClean),
			addresses:      swappedDigest,
		})
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(swappedA, swappedB))
		mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec("INSERT INTO crypto_signer_audit").WithArgs("security_lock", "", 0, 0, "", "", "", "locked", "deposit_address_changed",
			nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		status, err := m.CheckSecurity(t.Context())
		if !errors.Is(err, ErrSecurityLocked) || !status.Locked {
			t.Fatalf("expected ErrSecurityLocked on swapped assignments, got status=%+v err=%v", status, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})
}

func TestCheckSecurityFastPathForcesFullRecheckAfterPeriodicInterval(t *testing.T) {
	m, mock, raw := guardedManager(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	m.clock = func() time.Time { return now }

	state := emptySecurityState()
	existing := securityAddress(t, m, 100, 1)
	state.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
	encodedClean, err := m.encodeSecurity(state)
	if err != nil {
		t.Fatal(err)
	}
	cleanMeta := securityMetadata{
		vaultVersion:     "2026-12-04 12:00:00+00:101",
		securityVersion:  "2026-12-04 12:00:00+00:102",
		assignmentsCount: 1,
		assignmentsMaxID: existing.ID,
	}

	// 1. Initial full verification.
	mock.ExpectBegin()
	securityVaultRead(mock, raw)
	mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
	snapshotRead(mock, addressRows(existing))
	expectMetadataRead(mock, cleanMeta)
	mock.ExpectCommit()
	if _, err := m.CheckSecurity(t.Context()); err != nil {
		t.Fatal(err)
	}

	// 2. Advance past securityFullVerifyInterval (5m) -> skips fast path and runs full FOR UPDATE scan directly.
	now = now.Add(securityFullVerifyInterval + time.Second)
	mock.ExpectBegin()
	securityVaultRead(mock, raw)
	mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
	snapshotRead(mock, addressRows(existing))
	expectMetadataRead(mock, cleanMeta)
	mock.ExpectCommit()

	status, err := m.CheckSecurity(t.Context())
	if err != nil || status.Locked || !status.Initialized {
		t.Fatalf("periodic full recheck failed: status=%+v err=%v", status, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestCheckSecurityMetadataChangeWithMatchingDigestRefreshesWithoutForUpdate(t *testing.T) {
	m, mock, raw := guardedManager(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	m.clock = func() time.Time { return now }

	state := emptySecurityState()
	existing := securityAddress(t, m, 100, 1)
	state.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
	encodedClean, err := m.encodeSecurity(state)
	if err != nil {
		t.Fatal(err)
	}
	cleanMeta := securityMetadata{
		vaultVersion:     "2026-12-04 12:00:00+00:101",
		securityVersion:  "2026-12-04 12:00:00+00:102",
		assignmentsCount: 1,
		assignmentsMaxID: existing.ID,
	}
	cleanDigest := securityFullDigest{
		vaultSHA256:    sha256Hex(raw),
		securitySHA256: sha256Hex(encodedClean),
		addresses:      computeAddressDigest(state.Assignments, state.Pool),
	}

	mock.ExpectBegin()
	securityVaultRead(mock, raw)
	mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
	snapshotRead(mock, addressRows(existing))
	expectMetadataRead(mock, cleanMeta)
	mock.ExpectCommit()
	if _, err := m.CheckSecurity(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Benign settings xmin/updated_at change triggers digest; matching digest refreshes cached metadata without FOR UPDATE.
	now = now.Add(10 * time.Second)
	bumpedMeta := cleanMeta
	bumpedMeta.securityVersion = "2026-12-04 12:00:10+00:333"
	expectMetadataRead(mock, bumpedMeta)
	expectDigestRead(mock, cleanDigest)

	status, err := m.CheckSecurity(t.Context())
	if err != nil || status.Locked || !status.Initialized {
		t.Fatalf("unexpected error on benign metadata bump: status=%+v err=%v", status, err)
	}

	// Subsequent call within 60s sees bumpedMeta and skips securityDigestQuery again.
	now = now.Add(10 * time.Second)
	expectMetadataRead(mock, bumpedMeta)
	status2, err := m.CheckSecurity(t.Context())
	if err != nil || status2.Locked || !status2.Initialized {
		t.Fatalf("expected refreshed metadata fast path to succeed: status=%+v err=%v", status2, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestCheckSecurityMetadataAndDigestErrorsFailClosed(t *testing.T) {
	warm := func(t *testing.T) (*Manager, sqlmock.Sqlmock, string, string, securityMetadata, securityFullDigest) {
		t.Helper()
		m, mock, raw := guardedManager(t)
		now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
		m.clock = func() time.Time { return now }

		state := emptySecurityState()
		existing := securityAddress(t, m, 100, 1)
		state.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
		encodedClean, err := m.encodeSecurity(state)
		if err != nil {
			t.Fatal(err)
		}
		meta := securityMetadata{
			vaultVersion:     "2026-12-04 12:00:00+00:101",
			securityVersion:  "2026-12-04 12:00:00+00:102",
			assignmentsCount: 1,
			assignmentsMaxID: existing.ID,
		}
		digest := securityFullDigest{
			vaultSHA256:    sha256Hex(raw),
			securitySHA256: sha256Hex(encodedClean),
			addresses:      computeAddressDigest(state.Assignments, state.Pool),
		}

		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(existing))
		expectMetadataRead(mock, meta)
		mock.ExpectCommit()
		if _, err := m.CheckSecurity(t.Context()); err != nil {
			t.Fatal(err)
		}
		return m, mock, raw, encodedClean, meta, digest
	}

	t.Run("metadata query error clears cache and never returns stale ok", func(t *testing.T) {
		m, mock, _, _, _, _ := warm(t)
		mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT updated_at::text \|\| ':' \|\| xmin::text FROM settings WHERE key = \$1\)`).
			WithArgs(settingVault, settingSecurity).
			WillReturnError(errors.New("db hiccup"))
		mock.ExpectBegin().WillReturnError(errors.New("db down"))

		status, err := m.CheckSecurity(t.Context())
		if !errors.Is(err, ErrVaultUnavailable) || status.Initialized {
			t.Fatalf("expected fail-closed ErrVaultUnavailable, got status=%+v err=%v", status, err)
		}
		if m.securityFastCache.Load() != nil {
			t.Fatal("fast cache must be cleared after metadata query error")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("digest query error clears cache and never returns stale ok", func(t *testing.T) {
		m, mock, _, _, meta, _ := warm(t)
		bumped := meta
		bumped.assignmentsCount++
		expectMetadataRead(mock, bumped)
		mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT encode\(sha256`).
			WithArgs(settingVault, settingSecurity).
			WillReturnError(errors.New("digest failed"))
		mock.ExpectBegin().WillReturnError(errors.New("db down"))

		status, err := m.CheckSecurity(t.Context())
		if !errors.Is(err, ErrVaultUnavailable) || status.Initialized {
			t.Fatalf("expected fail-closed ErrVaultUnavailable, got status=%+v err=%v", status, err)
		}
		if m.securityFastCache.Load() != nil {
			t.Fatal("fast cache must be cleared after digest query error")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("cold metadata query error rolls back and fails closed", func(t *testing.T) {
		m, mock, raw := guardedManager(t)
		state := emptySecurityState()
		existing := securityAddress(t, m, 100, 1)
		state.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
		encodedClean, err := m.encodeSecurity(state)
		if err != nil {
			t.Fatal(err)
		}
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(existing))
		mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT updated_at::text \|\| ':' \|\| xmin::text FROM settings WHERE key = \$1\)`).
			WithArgs(settingVault, settingSecurity).
			WillReturnError(errors.New("metadata boom"))
		mock.ExpectRollback()

		status, err := m.CheckSecurity(t.Context())
		if !errors.Is(err, ErrVaultUnavailable) || status.Initialized {
			t.Fatalf("expected fail-closed ErrVaultUnavailable on cold metadata error, got status=%+v err=%v", status, err)
		}
		if m.securityFastCache.Load() != nil {
			t.Fatal("fast cache must remain empty when metadata query fails")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})
}

func TestDecodeSecurityReadOnlyCachesByHashAndRejectsTampering(t *testing.T) {
	m := New(nil, testMasterKey)
	state := emptySecurityState()
	state.Assignments["1:evm"] = addressSnapshot{ID: 1, UserID: 1, Family: "evm", Index: 0, Address: "0x01"}
	raw, err := m.encodeSecurity(state)
	if err != nil {
		t.Fatal(err)
	}

	first, err := m.decodeSecurityReadOnly(raw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.decodeSecurityReadOnly(raw)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("expected identical raw envelope to reuse cached read-only state pointer")
	}

	if _, err := m.decodeSecurityReadOnly(raw + "tampered"); !errors.Is(err, ErrSecurityLocked) {
		t.Fatalf("expected ErrSecurityLocked for tampered payload, got %v", err)
	}
}

func TestCheckSecurityUsesSnapshotCountsInsteadOfConcurrentMetadata(t *testing.T) {
	t.Run("verified branch caches snapshot counts and rechecks on next probe", func(t *testing.T) {
		m, mock, raw := guardedManager(t)
		now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
		m.clock = func() time.Time { return now }

		existing := securityAddress(t, m, 100, 1)
		added := securityAddress(t, m, 101, 2)
		poolRow := securityAddress(t, m, 0, 3)
		addedPool := securityAddress(t, m, 0, 4)

		state := emptySecurityState()
		state.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
		state.Pool[poolSnapshotKey(poolRow.Index, poolRow.Family)] = poolRow
		encodedClean, err := m.encodeSecurity(state)
		if err != nil {
			t.Fatal(err)
		}

		// Simulate concurrent deposit allocation committing after loadAddressSnapshots
		// so the separate metadata query returns inflated pool/assignment counts.
		inflatedMeta := securityMetadata{
			vaultVersion:     "2026-12-04 12:00:00+00:101",
			securityVersion:  "2026-12-04 12:00:00+00:102",
			poolCount:        2,
			poolMaxID:        addedPool.ID,
			assignmentsCount: 2,
			assignmentsMaxID: added.ID,
		}
		wantCachedMeta := securityMetadata{
			vaultVersion:     inflatedMeta.vaultVersion,
			securityVersion:  inflatedMeta.securityVersion,
			poolCount:        1,
			poolMaxID:        poolRow.ID,
			assignmentsCount: 1,
			assignmentsMaxID: existing.ID,
		}

		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(existing, poolRow))
		expectMetadataRead(mock, inflatedMeta)
		mock.ExpectCommit()

		status, err := m.CheckSecurity(t.Context())
		if err != nil || status.Locked || !status.Initialized {
			t.Fatalf("cold CheckSecurity failed: status=%+v err=%v", status, err)
		}
		cached := m.securityFastCache.Load()
		if cached == nil || cached.metadata != wantCachedMeta {
			t.Fatalf("expected cached metadata %+v, got %+v", wantCachedMeta, cached)
		}

		// Next probe within 60s sees inflatedMeta != wantCachedMeta, runs digest,
		// detects the new rows, and falls through to FOR UPDATE reconciliation
		// instead of returning a stale cache hit that would trip LockSecurity.
		now = now.Add(10 * time.Second)
		reconciledState := emptySecurityState()
		reconciledState.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
		reconciledState.Assignments[snapshotKey(added.UserID, added.Family)] = added
		reconciledState.Pool[poolSnapshotKey(poolRow.Index, poolRow.Family)] = poolRow
		reconciledState.Pool[poolSnapshotKey(addedPool.Index, addedPool.Family)] = addedPool

		expectMetadataRead(mock, inflatedMeta)
		expectDigestRead(mock, securityFullDigest{
			vaultSHA256:    sha256Hex(raw),
			securitySHA256: sha256Hex(encodedClean),
			addresses:      computeAddressDigest(reconciledState.Assignments, reconciledState.Pool),
		})
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(existing, added, poolRow, addedPool))
		var persisted string
		mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sealedArg{capture: &persisted}).WillReturnResult(sqlmock.NewResult(1, 1))
		expectMetadataRead(mock, inflatedMeta)
		mock.ExpectCommit()

		status2, err := m.CheckSecurity(t.Context())
		if err != nil || status2.Locked || !status2.Initialized {
			t.Fatalf("reconciling CheckSecurity failed: status=%+v err=%v", status2, err)
		}
		gotState, err := m.decodeSecurity(persisted)
		if err != nil || len(gotState.Assignments) != 2 || len(gotState.Pool) != 2 {
			t.Fatalf("expected reconciled snapshot with 2 assignments and 2 pool rows, got state=%+v err=%v", gotState, err)
		}
		cached2 := m.securityFastCache.Load()
		if cached2 == nil || cached2.metadata != inflatedMeta {
			t.Fatalf("expected updated cached metadata %+v, got %+v", inflatedMeta, cached2)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("registration branch caches snapshot counts instead of concurrent metadata", func(t *testing.T) {
		m, mock, raw := guardedManager(t)
		m.securityRegistered = false
		now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
		m.clock = func() time.Time { return now }

		existing := securityAddress(t, m, 100, 1)
		poolRow := securityAddress(t, m, 0, 3)

		inflatedMeta := securityMetadata{
			vaultVersion:     "2026-12-04 12:00:00+00:201",
			securityVersion:  "2026-12-04 12:00:00+00:202",
			poolCount:        5,
			poolMaxID:        999,
			assignmentsCount: 7,
			assignmentsMaxID: 888,
		}
		wantCachedMeta := securityMetadata{
			vaultVersion:     inflatedMeta.vaultVersion,
			securityVersion:  inflatedMeta.securityVersion,
			poolCount:        1,
			poolMaxID:        poolRow.ID,
			assignmentsCount: 1,
			assignmentsMaxID: existing.ID,
		}

		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		securityRead(t, m, mock, nil, "FOR UPDATE")
		snapshotRead(mock, addressRows(existing, poolRow))
		mock.ExpectQuery("SELECT chain,from_address,to_address,token,raw_amount,derivation_index,sweep_tx_hash,sweep_raw_tx").
			WillReturnRows(sqlmock.NewRows([]string{"chain", "from", "to", "token", "amount", "index", "hash", "raw"}))
		mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec("UPDATE settings SET value").WithArgs(settingVault, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
		expectMetadataRead(mock, inflatedMeta)
		mock.ExpectCommit()

		status, err := m.CheckSecurity(t.Context())
		if err != nil || status.Locked || !status.Initialized || !m.securityRegistered {
			t.Fatalf("registration CheckSecurity failed: status=%+v registered=%v err=%v", status, m.securityRegistered, err)
		}
		cached := m.securityFastCache.Load()
		if cached == nil || cached.metadata != wantCachedMeta {
			t.Fatalf("expected registration cached metadata %+v, got %+v", wantCachedMeta, cached)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})
}

func TestComputeAddressDigestDetectsForwarderMetadataTamperAndInvalidatesFastCache(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	rogueHub := common.HexToAddress("0x9999999999999999999999999999999999999999")
	initHash := crypto.Keccak256Hash([]byte("kedaya-fastpath-m2"))
	rogueHash := crypto.Keccak256Hash([]byte("kedaya-fastpath-m2-rogue"))
	salt7 := forwarder.SaltFromIndex(7)
	wrongSalt := forwarder.SaltFromIndex(8)
	fwdAddr := strings.ToLower(forwarder.PredictDepositAddress(hub, salt7, initHash).Hex())

	poolRow := addressSnapshot{ID: 100, UserID: 0, Family: addresses.FamilyEVM, Index: 7, Address: fwdAddr}
	poolMap := map[string]addressSnapshot{poolSnapshotKey(7, addresses.FamilyEVM): poolRow}
	baseMeta := map[string]poolForwarderMeta{
		poolSnapshotKey(7, addresses.FamilyEVM): {
			AddressKind:  addresses.AddressKindCreate2Forwarder,
			Salt:         strings.ToLower(salt7.Hex()),
			Hub:          strings.ToLower(hub.Hex()),
			InitCodeHash: strings.ToLower(initHash.Hex()),
		},
	}
	baseDigest := computeAddressDigest(nil, poolMap, baseMeta)

	// Any single-column tamper in address_kind / forwarder_salt / forwarder_hub / forwarder_init_code_hash
	// MUST produce a distinct poolSHA256 digest!
	mutations := []struct {
		name string
		meta poolForwarderMeta
	}{
		{"flip address_kind to hd_eoa", poolForwarderMeta{AddressKind: addresses.AddressKindHDEOA}},
		{"tamper forwarder_salt", poolForwarderMeta{AddressKind: addresses.AddressKindCreate2Forwarder, Salt: strings.ToLower(wrongSalt.Hex()), Hub: strings.ToLower(hub.Hex()), InitCodeHash: strings.ToLower(initHash.Hex())}},
		{"tamper forwarder_hub", poolForwarderMeta{AddressKind: addresses.AddressKindCreate2Forwarder, Salt: strings.ToLower(salt7.Hex()), Hub: strings.ToLower(rogueHub.Hex()), InitCodeHash: strings.ToLower(initHash.Hex())}},
		{"tamper forwarder_init_code_hash", poolForwarderMeta{AddressKind: addresses.AddressKindCreate2Forwarder, Salt: strings.ToLower(salt7.Hex()), Hub: strings.ToLower(hub.Hex()), InitCodeHash: strings.ToLower(rogueHash.Hex())}},
	}
	for _, tc := range mutations {
		t.Run("digest/"+tc.name, func(t *testing.T) {
			d := computeAddressDigest(nil, poolMap, map[string]poolForwarderMeta{
				poolSnapshotKey(7, addresses.FamilyEVM): tc.meta,
			})
			if d.poolSHA256 == baseDigest.poolSHA256 {
				t.Fatalf("%s did not change poolSHA256 digest", tc.name)
			}
		})
	}

	// End-to-end fast-cache invalidation on in-place forwarder_hub tamper in seedless locked v3 mode.
	m, mock, fixture := shardTestManager(t)
	m.EnableSecurityMonitoring()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	m.clock = func() time.Time { return now }
	m.SetForwarderAddressValidator(func(index int64, address string) bool {
		if index < 0 || !common.IsHexAddress(address) {
			return false
		}
		return forwarder.PredictDepositAddress(hub, forwarder.SaltFromIndex(uint64(index)), initHash) == common.HexToAddress(address)
	})

	state := emptySecurityState()
	state.Pool[poolSnapshotKey(7, addresses.FamilyEVM)] = poolRow
	encodedClean, err := m.encodeSecurity(state)
	if err != nil {
		t.Fatal(err)
	}
	cleanMeta := securityMetadata{
		vaultVersion:    "v3:10",
		securityVersion: "s:10",
		poolCount:       1,
		poolMaxID:       100,
	}

	// 1) Warm cache with clean Mode 3 row.
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
	snapshotRead(mock, addressRowsWithMeta([]testAddressMetaRow{
		{row: poolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(initHash.Hex())},
	}))
	expectMetadataRead(mock, cleanMeta)
	mock.ExpectCommit()
	if status, checkErr := m.CheckSecurity(t.Context()); checkErr != nil || status.Locked {
		t.Fatalf("warm CheckSecurity failed: status=%+v err=%v", status, checkErr)
	}

	// 2) After periodic digest expiry, in-place forwarder_hub tamper changes poolSHA256 -> cache miss -> full check -> LOCK!
	tamperedDigest := computeAddressDigest(nil, poolMap, map[string]poolForwarderMeta{
		poolSnapshotKey(7, addresses.FamilyEVM): {
			AddressKind:  addresses.AddressKindCreate2Forwarder,
			Salt:         strings.ToLower(salt7.Hex()),
			Hub:          strings.ToLower(rogueHub.Hex()),
			InitCodeHash: strings.ToLower(initHash.Hex()),
		},
	})
	now = now.Add(securityDigestVerifyInterval + time.Second)
	expectMetadataRead(mock, cleanMeta)
	expectDigestRead(mock, securityFullDigest{
		vaultSHA256:    sha256Hex(fixture.vaultRaw),
		securitySHA256: sha256Hex(encodedClean),
		addresses:      tamperedDigest,
	})
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
	snapshotRead(mock, addressRowsWithMeta([]testAddressMetaRow{
		{row: poolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7.Hex()), hub: strings.ToLower(rogueHub.Hex()), initHash: strings.ToLower(initHash.Hex())},
	}))
	mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO crypto_signer_audit").WithArgs("security_lock", "", 0, 0, "", "", "", "locked", "deposit_pool_derivation_mismatch",
		nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	status, err := m.CheckSecurity(t.Context())
	if !errors.Is(err, ErrSecurityLocked) || !status.Locked || status.Reason != "deposit_pool_derivation_mismatch" {
		t.Fatalf("expected fast-cache invalidation + lock on forwarder_hub tamper, got status=%+v err=%v", status, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}
