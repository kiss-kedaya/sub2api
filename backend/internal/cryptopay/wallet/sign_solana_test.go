//go:build unit

package wallet

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"
)

func testSolanaPubkey(seed byte) solana.PublicKey {
	var b [32]byte
	for i := range b {
		b[i] = seed + byte(i*7+3)
	}
	if b[0] == 0 {
		b[0] = 2
	}
	return solana.PublicKeyFromBytes(b[:])
}

func newTestSolanaWalletManager(t *testing.T) (*Manager, sqlmock.Sqlmock, solana.PublicKey, solana.PublicKey, string) {
	t.Helper()
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")

	depMnemonic, err := NewMnemonic()
	require.NoError(t, err)
	hotMnemonic, err := NewMnemonic()
	require.NoError(t, err)
	depDeriver, err := NewDeriver(depMnemonic)
	require.NoError(t, err)
	hotDeriver, err := NewDeriver(hotMnemonic)
	require.NoError(t, err)

	hotPriv, hotPub, err := hotDeriver.SolanaKey(0)
	require.NoError(t, err)
	clear(hotPriv)
	depPriv, depPub, err := depDeriver.SolanaKey(5)
	require.NoError(t, err)
	clear(depPriv)

	masterKey := strings.Repeat("ab", 32)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	m := New(db, masterKey)
	t.Cleanup(func() { m.Close() })
	vaultBlob, err := m.sealContents(depMnemonic, hotMnemonic)
	require.NoError(t, err)

	return m, mock, hotPub, depPub, vaultBlob
}

func expectVaultSignAuditTx(t *testing.T, mock sqlmock.Sqlmock, blob string, dest string, token string, amount string) {
	t.Helper()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR SHARE`).
		WithArgs(settingVault).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(blob))
	mock.ExpectExec(`INSERT INTO crypto_signer_audit`).
		WithArgs("sign_solana", "sweep", uint32(5), solanaAuditChainID, dest, token, amount, "ok", "",
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
}

func TestSetSolanaDestinationValidation(t *testing.T) {
	m := New(nil)
	dest := testSolanaPubkey(10).String()

	require.NoError(t, m.SetSolanaDestination(dest))
	require.Equal(t, dest, m.solanaDestination)

	// Invalid inputs clear existing destination (fail closed).
	require.Error(t, m.SetSolanaDestination("0x1111111111111111111111111111111111111111"))
	require.Empty(t, m.solanaDestination)

	// Zero SystemProgram address rejected.
	require.Error(t, m.SetSolanaDestination(solana.SystemProgramID.String()))
	require.Empty(t, m.solanaDestination)

	// Empty clears cleanly without error.
	require.NoError(t, m.SetSolanaDestination(dest))
	require.NoError(t, m.SetSolanaDestination("  "))
	require.Empty(t, m.solanaDestination)
}

func TestSignSolanaSweepNativeSOLAndSPLDestinationLock(t *testing.T) {
	m, mock, hotPub, depPub, blob := newTestSolanaWalletManager(t)
	destPub := testSolanaPubkey(22)
	wrongDest := testSolanaPubkey(23)
	recentBH := solana.HashFromBytes(testSolanaPubkey(33).Bytes()).String()
	usdtMint := "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB"

	require.NoError(t, m.SetSolanaDestination(destPub.String()))

	t.Run("native SOL sweep signs with hot feePayer and deposit child with valid ed25519 signatures", func(t *testing.T) {
		expectVaultSignAuditTx(t, mock, blob, destPub.String(), "native", "500000000")

		res, err := m.SignSolanaSweep(context.Background(), SolanaSignRequest{
			Index:           5,
			Token:           "native",
			Decimals:        9,
			To:              destPub.String(),
			Amount:          500_000_000,
			RecentBlockhash: recentBH,
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Equal(t, hotPub.String(), res.FeePayer)
		require.Equal(t, depPub.String(), res.From)
		require.NotEmpty(t, res.Signature)

		raw, err := base64.StdEncoding.DecodeString(res.SignedTxBase64)
		require.NoError(t, err)
		tx, err := solana.TransactionFromBytes(raw)
		require.NoError(t, err)
		require.Equal(t, hotPub, tx.Message.AccountKeys[0], "feePayer must be hot wallet")
		require.Len(t, tx.Signatures, 2)
		require.Equal(t, res.Signature, tx.Signatures[0].String())

		msgBytes, err := tx.Message.MarshalBinary()
		require.NoError(t, err)
		require.True(t, ed25519.Verify(ed25519.PublicKey(hotPub.Bytes()), msgBytes, tx.Signatures[0][:]), "hot feePayer signature must verify")
		require.True(t, ed25519.Verify(ed25519.PublicKey(depPub.Bytes()), msgBytes, tx.Signatures[1][:]), "deposit child signature must verify")
	})

	t.Run("SPL USDT sweep with CreateDestATA and CloseSourceATA builds 3 verified instructions", func(t *testing.T) {
		expectVaultSignAuditTx(t, mock, blob, destPub.String(), usdtMint, "12500000")

		res, err := m.SignSolanaSweep(context.Background(), SolanaSignRequest{
			Index:           5,
			Token:           usdtMint,
			Decimals:        6,
			To:              destPub.String(),
			Amount:          12_500_000,
			RecentBlockhash: recentBH,
			CreateDestATA:   true,
			CloseSourceATA:  true,
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		raw, err := base64.StdEncoding.DecodeString(res.SignedTxBase64)
		require.NoError(t, err)
		tx, err := solana.TransactionFromBytes(raw)
		require.NoError(t, err)
		require.Len(t, tx.Message.Instructions, 3, "CreateIdempotent + TransferChecked + CloseAccount")
		require.Equal(t, hotPub, tx.Message.AccountKeys[0])

		msgBytes, err := tx.Message.MarshalBinary()
		require.NoError(t, err)
		require.True(t, ed25519.Verify(ed25519.PublicKey(hotPub.Bytes()), msgBytes, tx.Signatures[0][:]))
		require.True(t, ed25519.Verify(ed25519.PublicKey(depPub.Bytes()), msgBytes, tx.Signatures[1][:]))
	})

	t.Run("strict destination lock rejects mismatched or case-mutated destination", func(t *testing.T) {
		for _, badDest := range []string{wrongDest.String(), strings.ToLower(destPub.String()), ""} {
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR SHARE`).
				WithArgs(settingVault).
				WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(blob))
			mock.ExpectRollback()
			mock.ExpectExec(`INSERT INTO crypto_signer_audit`).WillReturnResult(sqlmock.NewResult(1, 1))

			_, signErr := m.SignSolanaSweep(context.Background(), SolanaSignRequest{
				Index:           5,
				Token:           usdtMint,
				Decimals:        6,
				To:              badDest,
				Amount:          1_000_000,
				RecentBlockhash: recentBH,
			})
			require.Error(t, signErr, "must deny destination %q", badDest)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("post-build instruction verifier rejects tampered CloseAccount rent sink", func(t *testing.T) {
		mintPub := solana.MustPublicKeyFromBase58(usdtMint)
		srcATA, _, err := solana.FindAssociatedTokenAddress(depPub, mintPub)
		require.NoError(t, err)
		destATA, _, err := solana.FindAssociatedTokenAddress(destPub, mintPub)
		require.NoError(t, err)
		attacker := testSolanaPubkey(99)

		tx, err := solana.NewTransaction(
			[]solana.Instruction{
				buildSolanaTransferCheckedIx(srcATA, mintPub, destATA, depPub, 1_000_000, 6),
				buildSolanaCloseAccountIx(srcATA, attacker, depPub),
			},
			solana.MustHashFromBase58(recentBH),
			solana.TransactionPayer(hotPub),
		)
		require.NoError(t, err)
		err = verifySolanaSweepTransaction(tx, hotPub, depPub, destPub, mintPub, srcATA, destATA, 1_000_000, 6, false)
		require.Error(t, err)
		require.Contains(t, err.Error(), "CloseAccount")
	})
}

func TestVerifySolanaSweepRawAndPureSolanaSigningGrant(t *testing.T) {
	m, mock, hotPub, depPub, blob := newTestSolanaWalletManager(t)
	destA := testSolanaPubkey(31)
	destB := testSolanaPubkey(32)
	recentBH := testSolanaPubkey(41).String()

	// Pure-Solana configuration: m.destination == "", m.solanaDestination == destA.
	require.NoError(t, m.SetSolanaDestination(destA.String()))
	require.Equal(t, destA.String(), m.SolanaDestination())

	// AuthorizeSweep must succeed when only Solana destination is configured.
	grantCtx, revoke, err := m.AuthorizeSweep(context.Background())
	require.NoError(t, err)
	defer revoke()

	// Grant is valid while destination matches.
	m.mu.Lock()
	require.True(t, m.validSigningGrant(grantCtx))
	m.mu.Unlock()

	// Sign a real native SOL sweep and verify raw bytes cryptographically.
	expectVaultSignAuditTx(t, mock, blob, destA.String(), "native", "250000000")
	res, err := m.SignSolanaSweep(grantCtx, SolanaSignRequest{
		Index:           5,
		Token:           "native",
		Decimals:        9,
		To:              destA.String(),
		Amount:          250_000_000,
		RecentBlockhash: recentBH,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	// Exact match verifies cleanly.
	require.NoError(t, VerifySolanaSweepRaw(res.SignedTxBase64, res.Signature, hotPub.String(), depPub.String(), destA.String(), "native", 250_000_000, 9))
	// Wrong destination, wrong amount, wrong signature, or corrupted bytes fail closed.
	require.Error(t, VerifySolanaSweepRaw(res.SignedTxBase64, res.Signature, hotPub.String(), depPub.String(), destB.String(), "native", 250_000_000, 9))
	require.Error(t, VerifySolanaSweepRaw(res.SignedTxBase64, res.Signature, hotPub.String(), depPub.String(), destA.String(), "native", 250_000_001, 9))
	require.Error(t, VerifySolanaSweepRaw(res.SignedTxBase64, "WrongSig", hotPub.String(), depPub.String(), destA.String(), "native", 250_000_000, 9))
	rawBytes, err := base64.StdEncoding.DecodeString(res.SignedTxBase64)
	require.NoError(t, err)
	rawBytes[len(rawBytes)-1] ^= 0xff
	require.Error(t, VerifySolanaSweepRaw(base64.StdEncoding.EncodeToString(rawBytes), res.Signature, hotPub.String(), depPub.String(), destA.String(), "native", 250_000_000, 9))

	// Changing Solana destination revokes active signing grant and invalidates MAC binding.
	require.NoError(t, m.SetSolanaDestination(destB.String()))
	m.mu.Lock()
	require.False(t, m.validSigningGrant(grantCtx))
	m.mu.Unlock()
}

func TestVerifySolanaSweepTransaction_CreateATAIdempotentAccounts(t *testing.T) {
	hotPub := testSolanaPubkey(51)
	depPub := testSolanaPubkey(52)
	destPub := testSolanaPubkey(53)
	mintPub := testSolanaPubkey(54)
	bogusProg := testSolanaPubkey(55)
	srcATA, _, err := solana.FindAssociatedTokenAddress(depPub, mintPub)
	require.NoError(t, err)
	destATA, _, err := solana.FindAssociatedTokenAddress(destPub, mintPub)
	require.NoError(t, err)
	bh := solana.Hash(testSolanaPubkey(56))

	buildTx := func(ataAccounts solana.AccountMetaSlice) *solana.Transaction {
		ixs := []solana.Instruction{
			solana.NewInstruction(solana.SPLAssociatedTokenAccountProgramID, ataAccounts, []byte{1}),
			buildSolanaTransferCheckedIx(srcATA, mintPub, destATA, depPub, 1000, 6),
		}
		tx, buildErr := solana.NewTransaction(ixs, bh, solana.TransactionPayer(hotPub))
		require.NoError(t, buildErr)
		return tx
	}

	validAccounts := solana.AccountMetaSlice{
		solana.Meta(hotPub).WRITE().SIGNER(),
		solana.Meta(destATA).WRITE(),
		solana.Meta(destPub),
		solana.Meta(mintPub),
		solana.Meta(solana.SystemProgramID),
		solana.Meta(solana.TokenProgramID),
	}
	require.NoError(t, verifySolanaSweepTransaction(buildTx(validAccounts), hotPub, depPub, destPub, mintPub, srcATA, destATA, 1000, 6, false))

	// Fewer than 6 accounts must fail.
	require.Error(t, verifySolanaSweepTransaction(buildTx(validAccounts[:4]), hotPub, depPub, destPub, mintPub, srcATA, destATA, 1000, 6, false))

	// More than 6 accounts must fail.
	extra := append(append(solana.AccountMetaSlice{}, validAccounts...), solana.Meta(bogusProg))
	require.Error(t, verifySolanaSweepTransaction(buildTx(extra), hotPub, depPub, destPub, mintPub, srcATA, destATA, 1000, 6, false))

	// Wrong SystemProgramID at index 4 must fail.
	wrongSys := append(solana.AccountMetaSlice{}, validAccounts...)
	wrongSys[4] = solana.Meta(bogusProg)
	require.Error(t, verifySolanaSweepTransaction(buildTx(wrongSys), hotPub, depPub, destPub, mintPub, srcATA, destATA, 1000, 6, false))

	// Wrong TokenProgramID at index 5 must fail.
	wrongTok := append(solana.AccountMetaSlice{}, validAccounts...)
	wrongTok[5] = solana.Meta(bogusProg)
	require.Error(t, verifySolanaSweepTransaction(buildTx(wrongTok), hotPub, depPub, destPub, mintPub, srcATA, destATA, 1000, 6, false))
}
