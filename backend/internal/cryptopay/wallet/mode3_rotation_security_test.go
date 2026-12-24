package wallet

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	fwdSalt := strings.ToLower(forwarder.SaltFromIndex(7001).Hex())
	fwdHubHex := strings.ToLower(hub.Hex())
	fwdHashHex := strings.ToLower(initHash.Hex())
	fwdAddr := strings.ToLower(forwarder.PredictDepositAddress(hub, forwarder.SaltFromIndex(7001), initHash).Hex())
	fwdPoolRow := addressSnapshot{ID: 500, UserID: 0, Family: addresses.FamilyEVM, Index: 7001, Address: fwdAddr}
	fwdAssignRow := addressSnapshot{ID: 200, UserID: 100, Family: addresses.FamilyEVM, Index: 7001, Address: fwdAddr}

	// 1) CheckSecurity in seedless (locked v3) mode MUST accept the rotated row
	//    while preserving the legacy key for row 11 and adding "<uid>:evm:200".
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, state, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithMeta([]testAddressMetaRow{
		{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: fwdSalt, hub: fwdHubHex, initHash: fwdHashHex},
		// Deliberately return rotated row first to verify ID ASC sorting is deterministic.
		{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: fwdSalt, hub: fwdHubHex, initHash: fwdHashHex},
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
	snapshotRead(mock, addressRowsWithMeta([]testAddressMetaRow{
		{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: fwdSalt, hub: fwdHubHex, initHash: fwdHashHex},
		{row: legacyRow, addressKind: addresses.AddressKindHDEOA},
		{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: fwdSalt, hub: fwdHubHex, initHash: fwdHashHex},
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
	snapshotRead(mock, addressRowsWithMeta([]testAddressMetaRow{
		{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: fwdSalt, hub: fwdHubHex, initHash: fwdHashHex},
		{row: tamperedLegacy, addressKind: addresses.AddressKindHDEOA},
		{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: fwdSalt, hub: fwdHubHex, initHash: fwdHashHex},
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
	v1SaltHex := strings.ToLower(forwarder.SaltFromIndex(7001).Hex())
	v1HubHex := strings.ToLower(hubV1.Hex())
	v1HashHex := strings.ToLower(hashV1.Hex())
	v2SaltHex := strings.ToLower(forwarder.SaltFromIndex(9001).Hex())
	v2HubHex := strings.ToLower(hubV2.Hex())
	v2HashHex := strings.ToLower(hashV2.Hex())
	v2Addr := strings.ToLower(forwarder.PredictDepositAddress(hubV2, forwarder.SaltFromIndex(9001), hashV2).Hex())
	v2PoolRow := addressSnapshot{ID: 600, UserID: 0, Family: addresses.FamilyEVM, Index: 9001, Address: v2Addr}
	v2AssignRow := addressSnapshot{ID: 300, UserID: 100, Family: addresses.FamilyEVM, Index: 9001, Address: v2Addr}

	triGenRows := []testAddressMetaRow{
		{row: v1PoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: v1SaltHex, hub: v1HubHex, initHash: v1HashHex},
		{row: v2PoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: v2SaltHex, hub: v2HubHex, initHash: v2HashHex},
		// Deliberately out-of-order IDs to verify deterministic ID ASC sorting.
		{row: v2AssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: v2SaltHex, hub: v2HubHex, initHash: v2HashHex},
		{row: v1AssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: v1SaltHex, hub: v1HubHex, initHash: v1HashHex},
		{row: mode1Row, addressKind: addresses.AddressKindHDEOA},
	}

	// 1. CheckSecurity (seedless locked v3 mode) accepts all 3 rows with zero false lock.
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, state, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithMeta(triGenRows))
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
	snapshotRead(mock, addressRowsWithMeta(triGenRows))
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
	forgedRows := append(append([]testAddressMetaRow(nil), triGenRows...),
		testAddressMetaRow{row: forgedV2Pool, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(forwarder.SaltFromIndex(9002).Hex()), hub: v2HubHex, initHash: v2HashHex},
		testAddressMetaRow{row: forgedV2Assign, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(forwarder.SaltFromIndex(9002).Hex()), hub: v2HubHex, initHash: v2HashHex},
	)
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, decoded, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithMeta(forgedRows))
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
	tamperedRows := []testAddressMetaRow{
		{row: v1PoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: v1SaltHex, hub: v1HubHex, initHash: v1HashHex},
		{row: v2PoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: v2SaltHex, hub: v2HubHex, initHash: v2HashHex},
		{row: mode1Row, addressKind: addresses.AddressKindHDEOA},
		{row: tamperedV1, addressKind: addresses.AddressKindCreate2Forwarder, salt: v1SaltHex, hub: v1HubHex, initHash: v1HashHex},
		{row: v2AssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: v2SaltHex, hub: v2HubHex, initHash: v2HashHex},
	}
	mock.ExpectBegin()
	securityVaultRead(mock, fixture.vaultRaw)
	securityRead(t, m, mock, decoded, "FOR UPDATE")
	snapshotRead(mock, addressRowsWithMeta(tamperedRows))
	mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO crypto_signer_audit").WithArgs("security_lock", "", 0, 0, "", "", "", "locked", "deposit_address_changed",
		nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	status, err = m.CheckSecurity(t.Context())
	if !errors.Is(err, ErrSecurityLocked) || !status.Locked || status.Reason != "deposit_address_changed" {
		t.Fatalf("tampering retired Mode 3 v1 row after v2 rotation must lock vault: status=%+v err=%v", status, err)
	}
}

// TestM2V2539RollingCompatAndForwarderMetadataTamperLocks verifies:
//  1. An exact v2.5.39-shaped persisted crypto.wallet.security.v1 JSON payload
//     (version=1, ONLY {id,user_id,family,index,address} fields) passes cleanly
//     with ZERO lock and ZERO rewrite in seedless locked-vault mode!
//  2. Flipping address_kind (create2_forwarder -> hd_eoa) OR tampering any of
//     forwarder_hub / forwarder_salt / forwarder_init_code_hash on an existing
//     row trips the security lock IMMEDIATELY (even while locked/seedless!).
func TestM2V2539RollingCompatAndForwarderMetadataTamperLocks(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	rogueHub := common.HexToAddress("0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	initHash := crypto.Keccak256Hash([]byte("kedaya-m2-v2539-compat"))
	rogueInitHash := crypto.Keccak256Hash([]byte("kedaya-m2-rogue-hash"))
	salt7001 := forwarder.SaltFromIndex(7001)
	wrongSalt := forwarder.SaltFromIndex(7002)
	fwdAddr := strings.ToLower(forwarder.PredictDepositAddress(hub, salt7001, initHash).Hex())
	hdAddr := "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	validator := func(index int64, address string) bool {
		if index < 0 || !common.IsHexAddress(address) {
			return false
		}
		predicted := forwarder.PredictDepositAddress(hub, forwarder.SaltFromIndex(uint64(index)), initHash)
		return strings.EqualFold(predicted.Hex(), address)
	}

	// Build a literal v2.5.39-shaped HMAC-authenticated JSON snapshot (version=1,
	// no address_kind or forwarder_* fields in JSON!).
	buildV2539Envelope := func(t *testing.T, m *Manager) string {
		t.Helper()
		payloadObj := map[string]any{
			"version": 1,
			"assignments": map[string]any{
				"100:evm":     map[string]any{"id": 11, "user_id": 100, "family": "evm", "index": 1, "address": hdAddr},
				"100:evm:200": map[string]any{"id": 200, "user_id": 100, "family": "evm", "index": 7001, "address": fwdAddr},
			},
			"pool": map[string]any{
				"evm:1":    map[string]any{"id": 1, "family": "evm", "index": 1, "address": hdAddr},
				"evm:7001": map[string]any{"id": 500, "family": "evm", "index": 7001, "address": fwdAddr},
			},
			"locked":  false,
			"alerted": false,
		}
		payload, err := json.Marshal(payloadObj)
		if err != nil {
			t.Fatal(err)
		}
		mac := hmac.New(sha256.New, m.securityKey)
		_, _ = mac.Write(payload)
		env, err := json.Marshal(authenticatedSecurityState{
			Payload: payload,
			MAC:     hex.EncodeToString(mac.Sum(nil)),
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(env)
	}

	hdPoolRow := addressSnapshot{ID: 1, UserID: 0, Family: addresses.FamilyEVM, Index: 1, Address: hdAddr}
	hdAssignRow := addressSnapshot{ID: 11, UserID: 100, Family: addresses.FamilyEVM, Index: 1, Address: hdAddr}
	fwdPoolRow := addressSnapshot{ID: 500, UserID: 0, Family: addresses.FamilyEVM, Index: 7001, Address: fwdAddr}
	fwdAssignRow := addressSnapshot{ID: 200, UserID: 100, Family: addresses.FamilyEVM, Index: 7001, Address: fwdAddr}

	validRows := []testAddressMetaRow{
		{row: hdPoolRow, addressKind: addresses.AddressKindHDEOA},
		{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(initHash.Hex())},
		{row: hdAssignRow, addressKind: addresses.AddressKindHDEOA},
		{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(initHash.Hex())},
	}

	// (a) Rolling upgrade with exact v2.5.39 snapshot passes cleanly with ZERO lock and ZERO snapshot rewrite!
	t.Run("exact v2.5.39 persisted snapshot passes seedless CheckSecurity with zero lock", func(t *testing.T) {
		m, mock, fixture := shardTestManager(t)
		m.EnableSecurityMonitoring()
		m.SetForwarderAddressValidator(validator)

		v2539Raw := buildV2539Envelope(t, m)
		mock.ExpectBegin()
		securityVaultRead(mock, fixture.vaultRaw)
		mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v2539Raw))
		snapshotRead(mock, addressRowsWithMeta(validRows))
		// Note: NO INSERT INTO settings expected because snapshot is unchanged!
		expectMetadataRead(mock, securityMetadata{vaultVersion: "v3", securityVersion: "s2539", poolCount: 2, poolMaxID: 500, assignmentsCount: 2, assignmentsMaxID: 200})
		mock.ExpectCommit()

		status, err := m.CheckSecurity(t.Context())
		if err != nil || status.Locked || status.DepositsPaused || !status.Initialized {
			t.Fatalf("v2.5.39 snapshot must pass rolling upgrade with zero lock: status=%+v err=%v", status, err)
		}
	})

	// (b) Every forwarder metadata tamper on an ALREADY-PERSISTED v2.5.39 row trips security lock even in seedless mode!
	tamperCases := []struct {
		name           string
		rows           []testAddressMetaRow
		expectedReason string
	}{
		{
			name: "flip Mode 3 row address_kind to hd_eoa",
			rows: []testAddressMetaRow{
				{row: hdPoolRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdPoolRow, addressKind: addresses.AddressKindHDEOA},
				{row: hdAssignRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdAssignRow, addressKind: addresses.AddressKindHDEOA},
			},
			expectedReason: "deposit_address_derivation_mismatch",
		},
		{
			name: "flip Mode 3 pool-only row address_kind to hd_eoa",
			rows: []testAddressMetaRow{
				{row: hdPoolRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdPoolRow, addressKind: addresses.AddressKindHDEOA},
				{row: hdAssignRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(initHash.Hex())},
			},
			expectedReason: "deposit_pool_derivation_mismatch",
		},
		{
			name: "tamper forwarder_hub in DB",
			rows: []testAddressMetaRow{
				{row: hdPoolRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: strings.ToLower(rogueHub.Hex()), initHash: strings.ToLower(initHash.Hex())},
				{row: hdAssignRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: strings.ToLower(rogueHub.Hex()), initHash: strings.ToLower(initHash.Hex())},
			},
			expectedReason: "deposit_pool_derivation_mismatch",
		},
		{
			name: "tamper forwarder_salt in DB",
			rows: []testAddressMetaRow{
				{row: hdPoolRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(wrongSalt.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(initHash.Hex())},
				{row: hdAssignRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(wrongSalt.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(initHash.Hex())},
			},
			expectedReason: "deposit_pool_derivation_mismatch",
		},
		{
			name: "tamper forwarder_init_code_hash in DB",
			rows: []testAddressMetaRow{
				{row: hdPoolRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(rogueInitHash.Hex())},
				{row: hdAssignRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(rogueInitHash.Hex())},
			},
			expectedReason: "deposit_pool_derivation_mismatch",
		},
		{
			name: "clear forwarder_hub on create2_forwarder row",
			rows: []testAddressMetaRow{
				{row: hdPoolRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: "", initHash: strings.ToLower(initHash.Hex())},
				{row: hdAssignRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: "", initHash: strings.ToLower(initHash.Hex())},
			},
			expectedReason: "deposit_pool_derivation_mismatch",
		},
		{
			name: "attach rogue forwarder_hub to hd_eoa row",
			rows: []testAddressMetaRow{
				{row: hdPoolRow, addressKind: addresses.AddressKindHDEOA, hub: strings.ToLower(hub.Hex())},
				{row: fwdPoolRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(initHash.Hex())},
				{row: hdAssignRow, addressKind: addresses.AddressKindHDEOA},
				{row: fwdAssignRow, addressKind: addresses.AddressKindCreate2Forwarder, salt: strings.ToLower(salt7001.Hex()), hub: strings.ToLower(hub.Hex()), initHash: strings.ToLower(initHash.Hex())},
			},
			expectedReason: "deposit_pool_derivation_mismatch",
		},
	}

	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			m, mock, fixture := shardTestManager(t)
			m.EnableSecurityMonitoring()
			m.SetForwarderAddressValidator(validator)

			v2539Raw := buildV2539Envelope(t, m)
			mock.ExpectBegin()
			securityVaultRead(mock, fixture.vaultRaw)
			mock.ExpectQuery("SELECT value FROM settings WHERE key.*FOR UPDATE").WithArgs(settingSecurity).
				WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v2539Raw))
			snapshotRead(mock, addressRowsWithMeta(tc.rows))
			mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectExec("INSERT INTO crypto_signer_audit").WithArgs("security_lock", "", 0, 0, "", "", "", "locked", tc.expectedReason,
				nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()

			status, err := m.CheckSecurity(t.Context())
			if !errors.Is(err, ErrSecurityLocked) || !status.Locked || status.Reason != tc.expectedReason {
				t.Fatalf("%s: expected ErrSecurityLocked (%s), got status=%+v err=%v", tc.name, tc.expectedReason, status, err)
			}
		})
	}
}
