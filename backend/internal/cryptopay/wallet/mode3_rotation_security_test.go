package wallet

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

func TestCheckSecurityAndValidateAssignmentAcceptMode1ToMode3RotationInSeedlessMode(t *testing.T) {
	m, mock, fixture := shardTestManager(t)
	m.EnableSecurityMonitoring()

	hub := common.HexToAddress("0x5B5EeCC35819521A34958c7E44f36430e86FF774")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-v2-rotation"))
	m.SetForwarderAddressValidator(func(index int64, address string) bool {
		if index < 0 {
			return false
		}
		predicted := forwarder.PredictDepositAddress(hub, forwarder.SaltFromIndex(uint64(index)), initHash)
		return strings.EqualFold(predicted.Hex(), address)
	})

	// Existing production HMAC snapshot has user 100's historical Mode 1 hd_eoa row
	// keyed under the legacy "<userID>:<family>" key.
	legacyRow := addressSnapshot{
		ID:      11,
		UserID:  100,
		Family:  addresses.FamilyEVM,
		Index:   1,
		Address: "0x1111111111111111111111111111111111111111",
	}
	state := emptySecurityState()
	state.Assignments[snapshotKey(legacyRow.UserID, legacyRow.Family)] = legacyRow

	// User 100 seamlessly rotates to Mode 3 create2_forwarder (row ID 200, index 7001).
	fwdAddr := strings.ToLower(forwarder.PredictDepositAddress(hub, forwarder.SaltFromIndex(7001), initHash).Hex())
	fwdPoolRow := addressSnapshot{ID: 500, UserID: 0, Family: addresses.FamilyEVM, Index: 7001, Address: fwdAddr}
	fwdAssignRow := addressSnapshot{ID: 200, UserID: 100, Family: addresses.FamilyEVM, Index: 7001, Address: fwdAddr}

	// 1) CheckSecurity in seedless (locked v3) mode MUST accept the rotated row
	//    while preserving the legacy key for row 11 and adding "<uid>:evm:200".
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, state, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithKind([]struct {
		row         addressSnapshot
		addressKind string
	}{
		{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder},
		// Deliberately return rotated row first to verify ID ASC sorting is deterministic.
		{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder},
		{row: legacyRow, addressKind: addresses.AddressKindHDEOA},
	}))
	var persisted string
	mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sealedArg{capture: &persisted}).WillReturnResult(sqlmock.NewResult(1, 1))
	expectMetadataRead(mock, securityMetadata{vaultVersion: "v3", securityVersion: "s1", poolCount: 1, poolMaxID: 500, assignmentsCount: 2, assignmentsMaxID: 200})
	mock.ExpectCommit()

	status, err := m.CheckSecurity(t.Context())
	if err != nil || status.Locked || status.DepositsPaused {
		t.Fatalf("legitimate Mode 1 -> Mode 3 rotation failed CheckSecurity in seedless mode: status=%+v err=%v", status, err)
	}
	decoded, err := m.decodeSecurity(persisted)
	if err != nil {
		t.Fatalf("decode persisted snapshot: %v", err)
	}
	if decoded.Assignments[snapshotKey(100, addresses.FamilyEVM)] != legacyRow {
		t.Fatalf("legacy row key changed: %+v", decoded.Assignments)
	}
	if decoded.Assignments[rotatedSnapshotKey(100, addresses.FamilyEVM, 200)] != fwdAssignRow {
		t.Fatalf("rotated forwarder row not stored under rotatedSnapshotKey: %+v", decoded.Assignments)
	}

	// 2) ValidateAssignment succeeds for the new Mode 3 row (ID=200) in seedless mode.
	m.invalidateSecurityCacheLocked()
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, decoded, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithKind([]struct {
		row         addressSnapshot
		addressKind string
	}{
		{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder},
		{row: legacyRow, addressKind: addresses.AddressKindHDEOA},
		{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder},
	}))
	expectMetadataRead(mock, securityMetadata{vaultVersion: "v3", securityVersion: "s1", poolCount: 1, poolMaxID: 500, assignmentsCount: 2, assignmentsMaxID: 200})
	mock.ExpectCommit()

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT value FROM settings WHERE key = .* FOR SHARE").WithArgs(settingVault).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(fixture.vaultRaw))
	mock.ExpectRollback()
	mock.ExpectBegin()
	securityRead(t, m, mock, decoded, "FOR SHARE")
	mock.ExpectRollback()

	if err := m.ValidateAssignment(t.Context(), addresses.Assignment{
		ID:              200,
		UserID:          100,
		Family:          addresses.FamilyEVM,
		DerivationIndex: 7001,
		Address:         fwdAddr,
		Status:          addresses.AddressStatusActive,
		AddressKind:     addresses.AddressKindCreate2Forwarder,
	}); err != nil {
		t.Fatalf("ValidateAssignment rejected legitimate rotated Mode 3 row: %v", err)
	}

	// 3) Tampering with the historical legacy Mode 1 row STILL locks immediately!
	m.invalidateSecurityCacheLocked()
	tamperedLegacy := legacyRow
	tamperedLegacy.Address = "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, decoded, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithKind([]struct {
		row         addressSnapshot
		addressKind string
	}{
		{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder},
		{row: tamperedLegacy, addressKind: addresses.AddressKindHDEOA},
		{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder},
	}))
	mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO crypto_signer_audit").WithArgs("security_lock", "", 0, 0, "", "", "", "locked", "deposit_address_changed",
		nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	status, err = m.CheckSecurity(t.Context())
	if !errors.Is(err, ErrSecurityLocked) || !status.Locked || status.Reason != "deposit_address_changed" {
		t.Fatalf("tampering legacy Mode 1 row after rotation must lock vault: status=%+v err=%v", status, err)
	}
}

func TestCheckSecurityAndValidateAssignmentTriGenerationMode1V1V2(t *testing.T) {
	m, mock, fixture := shardTestManager(t)
	m.EnableSecurityMonitoring()

	hubV1 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	hashV1 := crypto.Keccak256Hash([]byte("kedaya-trigen-v1"))
	hubV2 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	hashV2 := crypto.Keccak256Hash([]byte("kedaya-trigen-v2"))

	// Validator accepts BOTH active v2 hub AND retired v1 hub (matching Service.validateForwarderAddress).
	m.SetForwarderAddressValidator(func(index int64, address string) bool {
		if index < 0 {
			return false
		}
		salt := forwarder.SaltFromIndex(uint64(index))
		pV2 := forwarder.PredictDepositAddress(hubV2, salt, hashV2)
		pV1 := forwarder.PredictDepositAddress(hubV1, salt, hashV1)
		return strings.EqualFold(pV2.Hex(), address) || strings.EqualFold(pV1.Hex(), address)
	})

	// Existing snapshot has Mode 1 (id=11) + Mode 3 v1 (id=200).
	mode1Row := addressSnapshot{
		ID: 11, UserID: 100, Family: addresses.FamilyEVM, Index: 1,
		Address: "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	v1Addr := strings.ToLower(forwarder.PredictDepositAddress(hubV1, forwarder.SaltFromIndex(7001), hashV1).Hex())
	v1PoolRow := addressSnapshot{ID: 500, UserID: 0, Family: addresses.FamilyEVM, Index: 7001, Address: v1Addr}
	v1AssignRow := addressSnapshot{ID: 200, UserID: 100, Family: addresses.FamilyEVM, Index: 7001, Address: v1Addr}

	state := emptySecurityState()
	state.Pool[poolSnapshotKey(v1PoolRow.Index, v1PoolRow.Family)] = v1PoolRow
	state.Assignments[snapshotKey(mode1Row.UserID, mode1Row.Family)] = mode1Row
	state.Assignments[rotatedSnapshotKey(v1AssignRow.UserID, v1AssignRow.Family, v1AssignRow.ID)] = v1AssignRow

	// User 100 rotates Mode 3 v1 -> Mode 3 v2 (id=300, index=9001).
	v2Addr := strings.ToLower(forwarder.PredictDepositAddress(hubV2, forwarder.SaltFromIndex(9001), hashV2).Hex())
	v2PoolRow := addressSnapshot{ID: 600, UserID: 0, Family: addresses.FamilyEVM, Index: 9001, Address: v2Addr}
	v2AssignRow := addressSnapshot{ID: 300, UserID: 100, Family: addresses.FamilyEVM, Index: 9001, Address: v2Addr}

	triGenRows := []struct {
		row         addressSnapshot
		addressKind string
	}{
		{row: v1PoolRow, addressKind: addresses.AddressKindCreate2Forwarder},
		{row: v2PoolRow, addressKind: addresses.AddressKindCreate2Forwarder},
		// Deliberately out-of-order IDs to verify deterministic ID ASC sorting.
		{row: v2AssignRow, addressKind: addresses.AddressKindCreate2Forwarder},
		{row: v1AssignRow, addressKind: addresses.AddressKindCreate2Forwarder},
		{row: mode1Row, addressKind: addresses.AddressKindHDEOA},
	}

	// 1. CheckSecurity (seedless locked v3 mode) accepts all 3 rows with zero false lock.
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, state, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithKind(triGenRows))
	var persisted string
	mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sealedArg{capture: &persisted}).WillReturnResult(sqlmock.NewResult(1, 1))
	expectMetadataRead(mock, securityMetadata{vaultVersion: "v3", securityVersion: "s1", poolCount: 2, poolMaxID: 600, assignmentsCount: 3, assignmentsMaxID: 300})
	mock.ExpectCommit()

	status, err := m.CheckSecurity(t.Context())
	if err != nil || status.Locked || status.DepositsPaused {
		t.Fatalf("tri-generation Mode 1 + v1 + v2 failed CheckSecurity: status=%+v err=%v", status, err)
	}
	decoded, err := m.decodeSecurity(persisted)
	if err != nil {
		t.Fatalf("decode persisted snapshot: %v", err)
	}
	if decoded.Assignments[snapshotKey(100, addresses.FamilyEVM)] != mode1Row {
		t.Fatalf("Mode 1 key mismatch: %+v", decoded.Assignments)
	}
	if decoded.Assignments[rotatedSnapshotKey(100, addresses.FamilyEVM, 200)] != v1AssignRow {
		t.Fatalf("Mode 3 v1 key mismatch: %+v", decoded.Assignments)
	}
	if decoded.Assignments[rotatedSnapshotKey(100, addresses.FamilyEVM, 300)] != v2AssignRow {
		t.Fatalf("Mode 3 v2 key mismatch: %+v", decoded.Assignments)
	}

	// 2. ValidateAssignment accepts the new Mode 3 v2 row (ID=300) cleanly.
	m.invalidateSecurityCacheLocked()
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, decoded, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithKind(triGenRows))
	expectMetadataRead(mock, securityMetadata{vaultVersion: "v3", securityVersion: "s1", poolCount: 2, poolMaxID: 600, assignmentsCount: 3, assignmentsMaxID: 300})
	mock.ExpectCommit()

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT value FROM settings WHERE key = .* FOR SHARE").WithArgs(settingVault).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(fixture.vaultRaw))
	mock.ExpectRollback()
	mock.ExpectBegin()
	securityRead(t, m, mock, decoded, "FOR SHARE")
	mock.ExpectRollback()

	if err := m.ValidateAssignment(t.Context(), addresses.Assignment{
		ID: 300, UserID: 100, Family: addresses.FamilyEVM, DerivationIndex: 9001,
		Address: v2Addr, Status: addresses.AddressStatusActive, AddressKind: addresses.AddressKindCreate2Forwarder,
	}); err != nil {
		t.Fatalf("ValidateAssignment rejected legitimate Mode 3 v2 row: %v", err)
	}

	// 3. Red-team: forged v2 address in DB (does not match CREATE2 formula for active v2 or retired v1)
	//    MUST fail closed and trigger wallet security lock!
	m.invalidateSecurityCacheLocked()
	forgedV2Pool := addressSnapshot{ID: 601, UserID: 0, Family: addresses.FamilyEVM, Index: 9002, Address: "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"}
	forgedV2Assign := addressSnapshot{ID: 301, UserID: 101, Family: addresses.FamilyEVM, Index: 9002, Address: "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"}
	forgedRows := append(append([]struct {
		row         addressSnapshot
		addressKind string
	}(nil), triGenRows...),
		struct {
			row         addressSnapshot
			addressKind string
		}{row: forgedV2Pool, addressKind: addresses.AddressKindCreate2Forwarder},
		struct {
			row         addressSnapshot
			addressKind string
		}{row: forgedV2Assign, addressKind: addresses.AddressKindCreate2Forwarder},
	)
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, decoded, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithKind(forgedRows))
	mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO crypto_signer_audit").WithArgs("security_lock", "", 0, 0, "", "", "", "locked", "deposit_address_derivation_mismatch",
		nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	status, err = m.CheckSecurity(t.Context())
	if !errors.Is(err, ErrSecurityLocked) || !status.Locked || status.Reason != "deposit_address_derivation_mismatch" {
		t.Fatalf("forged v2 address in DB must lock vault with deposit_address_derivation_mismatch: status=%+v err=%v", status, err)
	}

	// 4. Red-team: tampering with retired Mode 3 v1 row (ID=200) after v2 rotation MUST lock immediately!
	m.invalidateSecurityCacheLocked()
	tamperedV1 := v1AssignRow
	tamperedV1.Address = "0x9999999999999999999999999999999999999999"
	tamperedRows := []struct {
		row         addressSnapshot
		addressKind string
	}{
		{row: v1PoolRow, addressKind: addresses.AddressKindCreate2Forwarder},
		{row: v2PoolRow, addressKind: addresses.AddressKindCreate2Forwarder},
		{row: mode1Row, addressKind: addresses.AddressKindHDEOA},
		{row: tamperedV1, addressKind: addresses.AddressKindCreate2Forwarder},
		{row: v2AssignRow, addressKind: addresses.AddressKindCreate2Forwarder},
	}
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, decoded, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithKind(tamperedRows))
	mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO crypto_signer_audit").WithArgs("security_lock", "", 0, 0, "", "", "", "locked", "deposit_address_changed",
		nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	status, err = m.CheckSecurity(t.Context())
	if !errors.Is(err, ErrSecurityLocked) || !status.Locked || status.Reason != "deposit_address_changed" {
		t.Fatalf("tampering retired Mode 3 v1 row after v2 rotation must lock vault: status=%+v err=%v", status, err)
	}
}
