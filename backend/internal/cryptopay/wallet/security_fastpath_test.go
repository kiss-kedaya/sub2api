package wallet

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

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

	// 1. Cold call runs full FOR UPDATE verification and populates fast cache.
	mock.ExpectBegin()
	securityVaultRead(mock, raw)
	mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedState))
	snapshotRead(mock, addressRows(existing))
	mock.ExpectCommit()

	status, err := m.CheckSecurity(t.Context())
	if err != nil || status.Locked || !status.Initialized {
		t.Fatalf("cold CheckSecurity failed: status=%+v err=%v", status, err)
	}

	// 2. Warm call within 5m runs ONLY the single read-only canonical digest query (no BeginTx, no FOR UPDATE, no snapshot scan).
	now = now.Add(30 * time.Second)
	wantDigest := securityFullDigest{
		vaultSHA256:    sha256Hex(raw),
		securitySHA256: sha256Hex(encodedState),
		addresses:      computeAddressDigest(state.Assignments, state.Pool),
	}
	expectDigestRead(mock, wantDigest)

	status2, err := m.CheckSecurity(t.Context())
	if err != nil || status2.Locked || !status2.Initialized {
		t.Fatalf("warm CheckSecurity fast path failed: status=%+v err=%v", status2, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestCheckSecurityFastPathFallsBackToFullCheckOnDigestChange(t *testing.T) {
	t.Run("changed security ciphertext triggers full check and observes remote lock", func(t *testing.T) {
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

		// Warm cache with clean state.
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(existing))
		mock.ExpectCommit()
		if _, err := m.CheckSecurity(t.Context()); err != nil {
			t.Fatal(err)
		}

		// Sibling node locks security -> securitySHA256 changes -> fast path must fall through to full FOR UPDATE check.
		lockedState := emptySecurityState()
		lockedState.Assignments[snapshotKey(existing.UserID, existing.Family)] = existing
		lockedState.Locked = true
		lockedState.Reason = "unauthorized_token_outflow"
		encodedLocked, err := m.encodeSecurity(lockedState)
		if err != nil {
			t.Fatal(err)
		}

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

	t.Run("in-place single-row address tampering invalidates fast path and triggers lock", func(t *testing.T) {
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

		// Warm cache.
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(existing))
		mock.ExpectCommit()
		if _, err := m.CheckSecurity(t.Context()); err != nil {
			t.Fatal(err)
		}

		// Tamper address IN PLACE on the exact same row (same id, user_id, derivation_index, count).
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

	t.Run("swapping two user assignments invalidates fast path and triggers lock", func(t *testing.T) {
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

		// Warm cache.
		mock.ExpectBegin()
		securityVaultRead(mock, raw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
		snapshotRead(mock, addressRows(rowA, rowB))
		mock.ExpectCommit()
		if _, err := m.CheckSecurity(t.Context()); err != nil {
			t.Fatal(err)
		}

		// Swap user_id between rowA and rowB (identical row count, MAX(id), SUM(id), SUM(user_id), SUM(index)!).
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

	// 1. Initial full verification.
	mock.ExpectBegin()
	securityVaultRead(mock, raw)
	mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedClean))
	snapshotRead(mock, addressRows(existing))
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
	mock.ExpectCommit()

	status, err := m.CheckSecurity(t.Context())
	if err != nil || status.Locked || !status.Initialized {
		t.Fatalf("periodic full recheck failed: status=%+v err=%v", status, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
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
