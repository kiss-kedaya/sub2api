package wallet

import (
	"context"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

func legacyFixtureTransaction(req EVMSignRequest) (*types.Transaction, error) {
	amount, price, err := validateEVMRequest(req)
	if err != nil {
		return nil, err
	}
	to := common.HexToAddress(req.Token)
	data := append([]byte{}, erc20TransferSelector...)
	data = append(data, common.LeftPadBytes(common.HexToAddress(req.To).Bytes(), 32)...)
	data = append(data, common.LeftPadBytes(amount.Bytes(), 32)...)
	return types.NewTx(&types.DynamicFeeTx{ChainID: big.NewInt(req.ChainID), Nonce: req.Nonce, GasTipCap: price, GasFeeCap: price, Gas: req.GasLimit, To: &to, Value: new(big.Int), Data: data}), nil
}

func TestRecoveredInstanceCannotSignAgainstPersistentlyDisabledChannel(t *testing.T) {
	m, mock, raw := guardedManager(t)
	m.SetEnabled(true)
	mock.ExpectBegin()
	expectRead(mock, raw, " FOR SHARE")
	securityRead(t, m, mock, emptySecurityState(), "FOR SHARE")
	mock.ExpectQuery("SELECT COALESCE.*FROM settings.*FOR SHARE").WithArgs("crypto.config").WillReturnRows(sqlmock.NewRows([]string{"enabled"}).AddRow(false))
	mock.ExpectRollback()
	auditOK(mock, "sign_evm", "denied")
	if signed, err := m.SignEVM(t.Context(), sweepRequest()); signed != "" || !errors.Is(err, ErrSigningDisabled) {
		t.Fatal("stale runtime switch bypassed channel pause", err)
	}
}

func TestSignedSweepAuthorizationBindsTransactionAndTransferFields(t *testing.T) {
	m, mock, raw := guardedManager(t)
	req := sweepRequest()
	state := emptySecurityState()
	m.securityStatus = securityView(state)
	ctx, revoke, err := m.AuthorizeSweep(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer revoke()
	mock.ExpectBegin()
	expectRead(mock, raw, " FOR SHARE")
	securityRead(t, m, mock, state, "FOR SHARE")
	mock.ExpectQuery("SELECT COALESCE.*FROM settings.*FOR SHARE").WithArgs("crypto.config").WillReturnRows(sqlmock.NewRows([]string{"enabled"}).AddRow(true))
	var authorization string
	mock.ExpectExec("INSERT INTO crypto_signer_audit").WithArgs("sign_evm", req.Kind, req.Index, req.ChainID, req.To, req.Token, req.Amount, "ok", sealedArg{capture: &authorization},
		nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	rawTx, err := m.SignEVM(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	tx := decodeTransaction(t, rawTx)
	if authorization != m.signatureAuthorizationReason(req.ChainID, tx.Hash().Hex()) {
		t.Fatal("signed hash lacks durable authenticated authorization")
	}
	sender, err := types.Sender(types.LatestSignerForChainID(big.NewInt(req.ChainID)), tx)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, hash, amount, from string
		exists, want             bool
	}{
		{"manual sweep is authorized", tx.Hash().Hex(), req.Amount, sender.Hex(), true, true},
		{"same destination different tx", "0x" + strings.Repeat("ff", 32), req.Amount, sender.Hex(), false, false},
		{"different transfer amount", tx.Hash().Hex(), "999", sender.Hex(), false, false},
		{"different sender", tx.Hash().Hex(), req.Amount, testDestination, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			mock.ExpectBegin()
			expectRead(mock, raw, " FOR SHARE")
			securityRead(t, m, mock, state, "FOR SHARE")
			rows := sqlmock.NewRows([]string{"index", "kind"})
			if test.exists {
				rows.AddRow(req.Index, "sweep")
			}
			mock.ExpectQuery("SELECT derivation_index,kind FROM crypto_signer_audit").WithArgs(req.ChainID, m.signatureAuthorizationReason(req.ChainID, test.hash), req.To, req.Token, test.amount).WillReturnRows(rows)
			mock.ExpectRollback()
			ok, err := m.AuthorizedTokenTransfer(t.Context(), "bsc", req.ChainID, test.hash, test.from, req.To, req.Token, test.amount)
			if err != nil || ok != test.want {
				t.Fatal("incorrect transfer authorization", ok, err)
			}
		})
	}
	if m.signatureAuthorizationReason(1, tx.Hash().Hex()) == authorization {
		t.Fatal("authorization crossed chains")
	}
}

func TestSecurityInitializationRegistersVaultAndCapturesAuditedLegacyRawTransaction(t *testing.T) {
	m, mock := mockManager(t)
	m.EnableSecurityMonitoring()
	raw := managedVault(t)
	if err := m.refreshContents(raw); err != nil {
		t.Fatal(err)
	}
	req := sweepRequest()
	// Independent raw transaction fixture signed before the new guard existed.
	key, from, err := m.deposit.EVMKey(req.Index)
	if err != nil {
		t.Fatal(err)
	}
	to := strings.ToLower(req.Token)
	unsigned, err := legacyFixtureTransaction(req)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := types.SignTx(unsigned, types.LatestSignerForChainID(big.NewInt(req.ChainID)), key)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := signed.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	securityVaultRead(mock, raw)
	securityRead(t, m, mock, nil, "FOR UPDATE")
	snapshotRead(mock, addressRows())
	mock.ExpectQuery("SELECT chain,from_address,to_address,token,raw_amount,derivation_index,sweep_tx_hash,sweep_raw_tx").WillReturnRows(sqlmock.NewRows([]string{"chain", "from", "to", "token", "amount", "index", "hash", "raw"}).AddRow("bsc", from.Hex(), req.To, to, req.Amount, req.Index, signed.Hash().Hex(), "0x"+hex.EncodeToString(encoded)))
	mock.ExpectQuery("SELECT EXISTS.*FROM crypto_signer_audit").WithArgs(req.ChainID, req.Index, req.To, to, req.Amount).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	var persisted, newVault string
	mock.ExpectExec("INSERT INTO settings").WithArgs(settingSecurity, sealedArg{capture: &persisted}).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("UPDATE settings SET value").WithArgs(settingVault, sealedArg{capture: &newVault}).WillReturnResult(sqlmock.NewResult(1, 1))
	expectMetadataRead(mock, securityMetadata{vaultVersion: "v1", securityVersion: "s1"})
	mock.ExpectCommit()
	status, err := m.CheckSecurity(t.Context())
	if err != nil || !status.Initialized || status.Locked {
		t.Fatal("upgrade baseline failed", status, err)
	}
	contents, err := m.openContents(newVault)
	if err != nil || contents.SecurityVersion != 1 {
		t.Fatal("vault does not remember security registration", err)
	}
	state, err := m.decodeSecurity(persisted)
	if err != nil {
		t.Fatal(err)
	}
	proof, exists := state.Legacy["bsc:"+strings.ToLower(signed.Hash().Hex())]
	if !exists || !proof.matches(req.ChainID, from.Hex(), req.To, to, req.Amount) {
		t.Fatal("legacy raw transaction was not tied to its successful audit")
	}
}

func TestAuthorizedTokenTransferInvokesForwarderAuthorizerWithoutDeadlock(t *testing.T) {
	m, mock, raw := guardedManager(t)
	state := emptySecurityState()
	m.securityStatus = securityView(state)

	const (
		chainID int64 = 56
		txHash        = "0x1111111111111111111111111111111111111111111111111111111111111111"
		from          = "0x4444444444444444444444444444444444444444"
		to            = "0x2222222222222222222222222222222222222222"
		token         = "0x55d398326f99059ff775485246999027b3197955"
		amount        = "1000000"
	)

	expectAuditMiss := func() {
		mock.ExpectBegin()
		expectRead(mock, raw, " FOR SHARE")
		securityRead(t, m, mock, state, "FOR SHARE")
		mock.ExpectQuery("SELECT derivation_index,kind FROM crypto_signer_audit").
			WithArgs(chainID, m.signatureAuthorizationReason(chainID, txHash), to, token, amount).
			WillReturnRows(sqlmock.NewRows([]string{"index", "kind"}))
		mock.ExpectRollback()
	}

	// 1. Authorized Mode 3 forwarder sweep: callback may safely re-enter m.SecurityLocked() without deadlocking m.mu.
	called := false
	m.SetForwarderOutflowAuthorizer(func(_ context.Context, gotChain int64, gotFrom, gotTo, gotToken, gotHash string) (bool, bool, error) {
		called = true
		_ = m.SecurityLocked() // Would deadlock if m.mu were still held!
		if gotChain != chainID || gotFrom != from || gotTo != to || gotToken != token || gotHash != txHash {
			t.Fatalf("unexpected callback args: chain=%d from=%s to=%s token=%s hash=%s", gotChain, gotFrom, gotTo, gotToken, gotHash)
		}
		return true, true, nil
	})
	expectAuditMiss()
	ok, err := m.AuthorizedTokenTransfer(t.Context(), "bsc", chainID, txHash, from, to, token, amount)
	if err != nil || !ok || !called {
		t.Fatalf("expected forwarder authorizer to authorize transfer: ok=%v called=%v err=%v", ok, called, err)
	}

	// 2. Rejected transfer (e.g. Mode 1 hd_eoa or non-treasury destination) stays unauthorized.
	m.SetForwarderOutflowAuthorizer(func(context.Context, int64, string, string, string, string) (bool, bool, error) {
		return true, false, nil
	})
	expectAuditMiss()
	ok, err = m.AuthorizedTokenTransfer(t.Context(), "bsc", chainID, txHash, from, to, token, amount)
	if err != nil || ok {
		t.Fatalf("expected unauthorized transfer when authorizer returns false: ok=%v err=%v", ok, err)
	}

	// 3. Authorizer DB error propagates fail-closed.
	wantErr := errors.New("db unavailable")
	m.SetForwarderOutflowAuthorizer(func(context.Context, int64, string, string, string, string) (bool, bool, error) {
		return false, false, wantErr
	})
	expectAuditMiss()
	ok, err = m.AuthorizedTokenTransfer(t.Context(), "bsc", chainID, txHash, from, to, token, amount)
	if !errors.Is(err, wantErr) || ok {
		t.Fatalf("expected authorizer error to propagate fail-closed: ok=%v err=%v", ok, err)
	}
}

func TestAuthorizedTokenTransferEnforcesForwarderOutflowWhileVaultSealed(t *testing.T) {
	m, mock, fixture := shardTestManager(t)
	m.EnableSecurityMonitoring()
	state := emptySecurityState()
	m.securityStatus = securityView(state)

	const (
		chainID int64 = 56
		txHash        = "0x2222222222222222222222222222222222222222222222222222222222222222"
		from          = "0x4444444444444444444444444444444444444444"
		to            = "0x2222222222222222222222222222222222222222"
		token         = "0x55d398326f99059ff775485246999027b3197955"
		amount        = "1000000"
	)

	expectSeedlessRead := func() {
		// 1) currentVaultTx sees v3 sealed vault -> rolls back with ErrSignerShareRequired
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT value FROM settings WHERE key = .* FOR SHARE").WithArgs(settingVault).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(fixture.vaultRaw))
		mock.ExpectRollback()
		// 2) seedless read-only security state check
		mock.ExpectBegin()
		securityRead(t, m, mock, state, "FOR SHARE")
		mock.ExpectRollback()
	}

	// 1. Sealed vault + authorized forwarder sweep -> returns (true, nil).
	m.SetForwarderOutflowAuthorizer(func(context.Context, int64, string, string, string, string) (bool, bool, error) {
		return true, true, nil
	})
	expectSeedlessRead()
	ok, err := m.AuthorizedTokenTransfer(t.Context(), "bsc", chainID, txHash, from, to, token, amount)
	if err != nil || !ok {
		t.Fatalf("expected sealed forwarder sweep to be authorized: ok=%v err=%v", ok, err)
	}

	// 2. Sealed vault + UNAUTHORIZED forwarder outflow -> returns (false, nil) to trigger lockOnOutflow immediately!
	m.SetForwarderOutflowAuthorizer(func(context.Context, int64, string, string, string, string) (bool, bool, error) {
		return true, false, nil
	})
	expectSeedlessRead()
	ok, err = m.AuthorizedTokenTransfer(t.Context(), "bsc", chainID, txHash, from, to, token, amount)
	if err != nil || ok {
		t.Fatalf("expected sealed unauthorized forwarder outflow to return (false, nil), got ok=%v err=%v", ok, err)
	}

	// 3. Sealed vault + Mode 1 hd_eoa row -> preserves ErrSignerShareRequired steady state.
	m.SetForwarderOutflowAuthorizer(func(context.Context, int64, string, string, string, string) (bool, bool, error) {
		return false, false, nil
	})
	expectSeedlessRead()
	ok, err = m.AuthorizedTokenTransfer(t.Context(), "bsc", chainID, txHash, from, to, token, amount)
	if !errors.Is(err, ErrSignerShareRequired) || ok {
		t.Fatalf("expected Mode 1 hd_eoa row while sealed to return ErrSignerShareRequired, got ok=%v err=%v", ok, err)
	}
}
