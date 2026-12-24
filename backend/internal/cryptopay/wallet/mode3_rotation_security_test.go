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
