package wallet

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

func expectSecurityVersionProbe(mock sqlmock.Sqlmock, version string) {
	mock.ExpectQuery(`SELECT COALESCE\(updated_at::text \|\| ':' \|\| xmin::text, ''\) FROM settings WHERE key = \$1`).
		WithArgs(settingSecurity).
		WillReturnRows(sqlmock.NewRows([]string{"ver"}).AddRow(version))
}

func expectPlainVaultRead(mock sqlmock.Sqlmock, raw string) {
	mock.ExpectQuery(`SELECT value FROM settings WHERE key=\$1`).
		WithArgs(settingVault).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(raw))
}

func expectPlainSecurityRead(t *testing.T, m *Manager, mock sqlmock.Sqlmock, state *securityState) {
	t.Helper()
	rows := sqlmock.NewRows([]string{"value"})
	if state != nil {
		raw, err := m.encodeSecurity(state)
		if err != nil {
			t.Fatal(err)
		}
		rows.AddRow(raw)
	}
	mock.ExpectQuery(`SELECT value FROM settings WHERE key=\$1`).
		WithArgs(settingSecurity).
		WillReturnRows(rows)
}

func TestSecurityObserverOnlyFailsClosedLocallyWithoutMutatingPG(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	initHash := crypto.Keccak256Hash([]byte("cp2-observer-test-v1"))
	validFwdAddr := strings.ToLower(forwarder.PredictDepositAddress(hub, forwarder.SaltFromIndex(7), initHash).Hex())
	validFwdValidator := func(index int64, address string) bool {
		if index < 0 || !common.IsHexAddress(address) {
			return false
		}
		return forwarder.PredictDepositAddress(hub, forwarder.SaltFromIndex(uint64(index)), initHash) == common.HexToAddress(address)
	}

	t.Run("observer hitting derivation mismatch fails closed locally with zero PG writes", func(t *testing.T) {
		m, mock, fixture := shardTestManager(t)
		m.EnableSecurityMonitoring()
		m.SetSecurityObserverOnly(true)
		// Missing forwarder pin -> validator rejects forwarder row.
		m.SetForwarderAddressValidator(func(int64, string) bool { return false })

		state := emptySecurityState()
		forgedPool := addressSnapshot{ID: 10, UserID: 0, Family: addresses.FamilyEVM, Index: 7, Address: validFwdAddr}

		mock.ExpectBegin()
		expectPlainVaultRead(mock, fixture.vaultRaw)
		expectPlainSecurityRead(t, m, mock, state)
		snapshotRead(mock, addressRowsWithKind([]struct {
			row         addressSnapshot
			addressKind string
		}{
			{row: forgedPool, addressKind: addresses.AddressKindCreate2Forwarder},
		}))
		mock.ExpectRollback()

		status, err := m.CheckSecurity(t.Context())
		if !errors.Is(err, ErrSecurityLocked) || !status.Locked || status.Reason != "deposit_pool_derivation_mismatch" {
			t.Fatalf("expected local ErrSecurityLocked on observer mismatch, got status=%+v err=%v", status, err)
		}
		if !m.SecurityLocked() {
			t.Fatal("observer must report locally SecurityLocked()=true")
		}
		// Direct LockSecurity / DeliverSecurityAlert on observer must also never touch PG.
		if lockErr := m.LockSecurity(t.Context(), "deposit_address_derivation_mismatch", "", ""); !errors.Is(lockErr, ErrSecurityLocked) {
			t.Fatalf("expected ErrSecurityLocked from observer LockSecurity, got %v", lockErr)
		}
		if alertErr := m.DeliverSecurityAlert(t.Context(), func(SecurityStatus) error {
			t.Fatal("observer must never deliver/write security alerts")
			return nil
		}); alertErr != nil {
			t.Fatalf("unexpected DeliverSecurityAlert error on observer: %v", alertErr)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("observer executed unexpected PG write/query: %v", err)
		}
	})

	t.Run("observer and worker both fail closed locally on unknown future address_kind without poisoning PG", func(t *testing.T) {
		for _, observerOnly := range []bool{true, false} {
			name := "worker"
			if observerOnly {
				name = "observer"
			}
			t.Run(name, func(t *testing.T) {
				m, mock, fixture := shardTestManager(t)
				m.EnableSecurityMonitoring()
				m.SetSecurityObserverOnly(observerOnly)

				state := emptySecurityState()
				futureRow := addressSnapshot{ID: 15, UserID: 0, Family: addresses.FamilyEVM, Index: 8, Address: validFwdAddr}

				mock.ExpectBegin()
				if observerOnly {
					expectPlainVaultRead(mock, fixture.vaultRaw)
					expectPlainSecurityRead(t, m, mock, state)
				} else {
					securityVaultRead(mock, fixture.vaultRaw)
					securityRead(t, m, mock, state, "FOR UPDATE")
				}
				snapshotRead(mock, addressRowsWithKind([]struct {
					row         addressSnapshot
					addressKind string
				}{
					{row: futureRow, addressKind: "create3_future_v9"},
				}))
				mock.ExpectRollback()

				status, err := m.CheckSecurity(t.Context())
				if !errors.Is(err, ErrIncompatibleSecuritySchema) || !status.Locked || status.Reason != "security_schema_incompatible" {
					t.Fatalf("%s: expected ErrIncompatibleSecuritySchema, got status=%+v err=%v", name, status, err)
				}
				if m.securityIncident != nil {
					t.Fatalf("%s: incompatible future address_kind must NOT set persistable m.securityIncident", name)
				}
				// ValidateAssignment with unknown future address_kind must also fail closed locally with zero PG queries.
				valErr := m.ValidateAssignment(t.Context(), addresses.Assignment{
					ID: 20, UserID: 1, Family: addresses.FamilyEVM, DerivationIndex: 8,
					Address: validFwdAddr, AddressKind: "create3_future_v9",
				})
				if !errors.Is(valErr, ErrIncompatibleSecuritySchema) {
					t.Fatalf("%s: ValidateAssignment expected ErrIncompatibleSecuritySchema, got %v", name, valErr)
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					t.Fatalf("%s: unexpected PG mutation on incompatible address_kind: %v", name, err)
				}
			})
		}
	})

	t.Run("observer and worker fail closed locally on HMAC-authenticated future snapshot version without poisoning PG", func(t *testing.T) {
		for _, observerOnly := range []bool{true, false} {
			m, mock, fixture := shardTestManager(t)
			m.EnableSecurityMonitoring()
			m.SetSecurityObserverOnly(observerOnly)

			futureState := emptySecurityState()
			futureState.Version = 2
			encodedFuture, err := m.encodeSecurity(futureState)
			if err != nil {
				t.Fatal(err)
			}

			mock.ExpectBegin()
			if observerOnly {
				expectPlainVaultRead(mock, fixture.vaultRaw)
				mock.ExpectQuery(`SELECT value FROM settings WHERE key=\$1`).WithArgs(settingSecurity).
					WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedFuture))
			} else {
				securityVaultRead(mock, fixture.vaultRaw)
				mock.ExpectQuery(`SELECT value FROM settings WHERE key.*FOR UPDATE`).WithArgs(settingSecurity).
					WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(encodedFuture))
			}
			mock.ExpectRollback()

			status, checkErr := m.CheckSecurity(t.Context())
			if !errors.Is(checkErr, ErrIncompatibleSecuritySchema) || !status.Locked {
				t.Fatalf("observer=%v: expected ErrIncompatibleSecuritySchema on future version=2, got status=%+v err=%v", observerOnly, status, checkErr)
			}
			if m.securityIncident != nil {
				t.Fatalf("observer=%v: future snapshot version must NOT set persistable m.securityIncident", observerOnly)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("observer=%v: unexpected PG write on future snapshot version: %v", observerOnly, err)
			}
		}
	})

	t.Run("observer ValidateAssignment accepts newly allocated valid Mode 3 and authenticated-pool HD rows without PG write and rejects forged rows locally", func(t *testing.T) {
		m, mock, fixture := shardTestManager(t)
		m.EnableSecurityMonitoring()
		m.SetSecurityObserverOnly(true)
		m.SetForwarderAddressValidator(validFwdValidator)

		authPoolHD := addressSnapshot{ID: 40, UserID: 0, Family: addresses.FamilyEVM, Index: 3, Address: "0x1234567890abcdef1234567890abcdef12345678"}
		oldAssignHD := addressSnapshot{ID: 41, UserID: 55, Family: addresses.FamilyEVM, Index: 3, Address: authPoolHD.Address}
		state := emptySecurityState()
		state.Pool[poolSnapshotKey(authPoolHD.Index, authPoolHD.Family)] = authPoolHD
		state.Assignments[snapshotKey(oldAssignHD.UserID, oldAssignHD.Family)] = oldAssignHD

		// User 55 rotated to a brand-new Mode 3 create2_forwarder row (ID=99) not yet signed into state.Assignments.
		rotatedFwd := addressSnapshot{ID: 99, UserID: 55, Family: addresses.FamilyEVM, Index: 7, Address: validFwdAddr}
		fwdPool := addressSnapshot{ID: 98, UserID: 0, Family: addresses.FamilyEVM, Index: 7, Address: validFwdAddr}

		// 1) ObserveSecurityLock inside ValidateAssignment
		mock.ExpectBegin()
		expectPlainVaultRead(mock, fixture.vaultRaw)
		expectPlainSecurityRead(t, m, mock, state)
		snapshotRead(mock, addressRowsWithKind([]struct {
			row         addressSnapshot
			addressKind string
		}{
			{row: authPoolHD, addressKind: addresses.AddressKindHDEOA},
			{row: oldAssignHD, addressKind: addresses.AddressKindHDEOA},
			{row: fwdPool, addressKind: addresses.AddressKindCreate2Forwarder},
			{row: rotatedFwd, addressKind: addresses.AddressKindCreate2Forwarder},
		}))
		expectMetadataRead(mock, securityMetadata{vaultVersion: "v3", securityVersion: "s1", poolCount: 2, poolMaxID: 98, assignmentsCount: 2, assignmentsMaxID: 99})
		mock.ExpectRollback()

		// 2) ValidateAssignment read-only tx checking rotatedFwd against state
		mock.ExpectBegin()
		expectPlainSecurityRead(t, m, mock, state)
		mock.ExpectRollback()

		err := m.ValidateAssignment(t.Context(), addresses.Assignment{
			ID: 99, UserID: 55, Family: addresses.FamilyEVM, DerivationIndex: 7,
			Address: validFwdAddr, AddressKind: addresses.AddressKindCreate2Forwarder,
		})
		if err != nil {
			t.Fatalf("observer ValidateAssignment must accept valid newly rotated Mode 3 address before worker sync, got %v", err)
		}

		// 3) Forged Mode 3 row on observer hits fast-path metadata check then fails ValidateAssignment locally with ZERO PG writes.
		expectMetadataRead(mock, securityMetadata{vaultVersion: "v3", securityVersion: "s1", poolCount: 2, poolMaxID: 98, assignmentsCount: 2, assignmentsMaxID: 99})
		mock.ExpectBegin()
		expectPlainSecurityRead(t, m, mock, state)
		mock.ExpectRollback()

		forgedErr := m.ValidateAssignment(t.Context(), addresses.Assignment{
			ID: 100, UserID: 56, Family: addresses.FamilyEVM, DerivationIndex: 7,
			Address: "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef", AddressKind: addresses.AddressKindCreate2Forwarder,
		})
		if !errors.Is(forgedErr, ErrSecurityLocked) {
			t.Fatalf("observer ValidateAssignment must fail closed locally on forged Mode 3 row, got %v", forgedErr)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("observer ValidateAssignment expectations failed: %v", err)
		}
	})

	t.Run("observer concurrency race check", func(t *testing.T) {
		m := New(nil, testMasterKey)
		m.EnableSecurityMonitoring()
		m.SetSecurityObserverOnly(true)
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					m.SetSecurityObserverOnly(true)
					_, _ = m.ObserveSecurityLock(t.Context())
					_ = m.LockSecurity(t.Context(), "deposit_address_derivation_mismatch", "", "")
					_ = m.SecurityLocked()
					_, _ = m.Status(t.Context())
				}
			}()
		}
		wg.Wait()
	})
}

func expectV3SealedStatusPrelude(mock sqlmock.Sqlmock, vaultRaw, shardRecord string) {
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVault).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultRaw))
	// shardStatusLocked reads vault + shards metadata.
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVault).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultRaw))
	if shardRecord != "" {
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingShards).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardRecord))
	} else {
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingShards).
			WillReturnError(sql.ErrNoRows)
	}
}

func TestV3SealedVaultStatusObservesPersistedSecurityLockAndCachesMetadata(t *testing.T) {
	t.Run("sealed v3 vault observes cross-node persisted lock even when in-memory status was unlocked", func(t *testing.T) {
		m, mock, fixture := shardTestManager(t)
		m.EnableSecurityMonitoring()
		m.SetForwarderEnabled(true)
		m.SetEnabled(true)

		// Pre-seed stale unlocked in-memory status (as if this node checked earlier before a sibling locked PG).
		m.mu.Lock()
		m.securityStatus = SecurityStatus{Enabled: true, Initialized: true, Locked: false}
		m.mu.Unlock()

		lockedState := emptySecurityState()
		lockedState.Locked = true
		lockedState.Reason = "unauthorized_token_outflow"
		lockedState.LockedAt = "2026-12-24T16:35:00Z"

		expectV3SealedStatusPrelude(mock, fixture.vaultRaw, fixture.record)
		expectPlainSecurityRead(t, m, mock, lockedState)

		st, err := m.Status(t.Context())
		if err != nil {
			t.Fatalf("Status failed: %v", err)
		}
		if !st.Locked || st.Ready {
			t.Fatalf("expected sealed v3 vault (Locked=true, Ready=false), got %+v", st)
		}
		if st.Security == nil || !st.Security.Locked || st.Security.Reason != "unauthorized_token_outflow" {
			t.Fatalf("sealed v3 Status must observe persisted PG security lock, got %+v", st.Security)
		}
		if st.Enabled {
			t.Fatal("st.Enabled must be false while security is locked")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("sealed v3 vault Status uses lightweight updated_at:xmin probe and detects cross-node lock on xmin change", func(t *testing.T) {
		m, mock, fixture := shardTestManager(t)
		m.EnableSecurityMonitoring()
		m.SetForwarderEnabled(true)
		m.SetEnabled(true)
		now := time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC)
		m.clock = func() time.Time { return now }

		unlockedState := emptySecurityState()
		mock.ExpectBegin()
		securityVaultRead(mock, fixture.vaultRaw)
		securityRead(t, m, mock, unlockedState, "FOR UPDATE")
		snapshotRead(mock, addressRows())
		expectMetadataRead(mock, securityMetadata{vaultVersion: "v3:10", securityVersion: "2026-12-24 17:00:00+00:101"})
		mock.ExpectCommit()

		if _, err := m.CheckSecurity(t.Context()); err != nil {
			t.Fatalf("initial CheckSecurity failed: %v", err)
		}

		// 1) Warm Status() call hits ONLY lightweight version probe (NO full SELECT value TOAST read!).
		expectV3SealedStatusPrelude(mock, fixture.vaultRaw, fixture.record)
		expectSecurityVersionProbe(mock, "2026-12-24 17:00:00+00:101")

		st1, err := m.Status(t.Context())
		if err != nil || !st1.Locked || st1.Ready || !st1.Enabled || st1.Security == nil || st1.Security.Locked || !st1.Security.Initialized {
			t.Fatalf("warm sealed v3 Status failed: st=%+v sec=%+v err=%v", st1, st1.Security, err)
		}
		if m.securityFastCache.Load() == nil {
			t.Fatal("sealed v3 Status must NOT wipe seedless securityFastCache on steady-state polls")
		}

		// 2) Sibling node locks PG -> xmin changes -> Status() probes, misses cache, reads locked row, updates cache.
		lockedState := emptySecurityState()
		lockedState.Locked = true
		lockedState.Reason = "deposit_address_changed"

		expectV3SealedStatusPrelude(mock, fixture.vaultRaw, fixture.record)
		expectSecurityVersionProbe(mock, "2026-12-24 17:00:05+00:202")
		expectPlainSecurityRead(t, m, mock, lockedState)

		st2, err := m.Status(t.Context())
		if err != nil || st2.Security == nil || !st2.Security.Locked || st2.Security.Reason != "deposit_address_changed" || st2.Enabled {
			t.Fatalf("Status did not observe new cross-node lock after xmin bump: st=%+v sec=%+v err=%v", st2, st2.Security, err)
		}

		// 3) Next Status() call with same locked xmin hits lightweight cache without re-reading TOAST!
		expectV3SealedStatusPrelude(mock, fixture.vaultRaw, fixture.record)
		expectSecurityVersionProbe(mock, "2026-12-24 17:00:05+00:202")

		st3, err := m.Status(t.Context())
		if err != nil || st3.Security == nil || !st3.Security.Locked || st3.Enabled {
			t.Fatalf("cached locked Status failed: st=%+v sec=%+v err=%v", st3, st3.Security, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("brand-new uninitialized v3 sealed vault handles sql.ErrNoRows gracefully while local incident keeps fail-closed precedence", func(t *testing.T) {
		m, mock, fixture := shardTestManager(t)
		m.EnableSecurityMonitoring()

		// Missing settingSecurity row on brand-new uninitialized v3 vault -> Initialized=false, Locked=false.
		expectV3SealedStatusPrelude(mock, fixture.vaultRaw, "")
		mock.ExpectQuery(`SELECT value FROM settings WHERE key=\$1`).WithArgs(settingSecurity).
			WillReturnError(sql.ErrNoRows)

		st, err := m.Status(t.Context())
		if err != nil {
			t.Fatalf("Status failed: %v", err)
		}
		if !st.Locked || st.Security == nil || st.Security.Locked || st.Security.Initialized || st.Enabled {
			t.Fatalf("brand-new uninitialized v3 vault must not falsely report locked=true, got st=%+v sec=%+v", st, st.Security)
		}

		// Local m.securityIncident != nil takes fail-closed precedence even without reading unlocked DB.
		m.mu.Lock()
		m.localIncident("local_outflow_detected", "bsc", "0xabc")
		m.mu.Unlock()

		expectV3SealedStatusPrelude(mock, fixture.vaultRaw, "")

		stLocked, err := m.Status(t.Context())
		if err != nil || stLocked.Security == nil || !stLocked.Security.Locked || stLocked.Security.Reason != "local_outflow_detected" {
			t.Fatalf("local incident must keep fail-closed precedence in Status(), got st=%+v sec=%+v err=%v", stLocked, stLocked.Security, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})
}

func TestSecuritySnapshotVersionCheckKeepsTamperedStateLocked(t *testing.T) {
	m := New(nil, testMasterKey)
	s := emptySecurityState()
	s.Version = 2
	raw, err := m.encodeSecurity(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.decodeSecurity(raw); !errors.Is(err, ErrIncompatibleSecuritySchema) {
		t.Fatalf("expected ErrIncompatibleSecuritySchema for HMAC-valid v2 snapshot, got %v", err)
	}
	// Tampering MAC on a v2 payload must still fail as ErrSecurityLocked (authentication failure), not schema incompatibility!
	var env authenticatedSecurityState
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatal(err)
	}
	env.MAC = strings.Repeat("00", 32)
	tampered, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.decodeSecurity(string(tampered)); !errors.Is(err, ErrSecurityLocked) {
		t.Fatalf("tampered v2 snapshot must fail as ErrSecurityLocked, got %v", err)
	}
}
