package wallet

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/gagliardetto/solana-go"
)

const solanaAuditChainID int64 = 501

// SignSolanaSweep signs an offline multi-signer Solana sweep transaction:
//   - Fee payer is ALWAYS Vault Hot Wallet index 0 (m.hot.SolanaKey(0)), so
//     deposit addresses never require gas top-ups and native SOL sweeps cleanly
//     to 0 lamports with zero rent-exempt trap.
//   - Transfer authority is ALWAYS the derived deposit child (m.deposit.SolanaKey(req.Index)).
//   - Destination is STRICTLY enforced inside the signer against m.solanaDestination
//     (exact case-sensitive Base58 match) AND audited post-build across every
//     compiled instruction before signing.
//   - Every derived private key buffer is zeroed immediately before return.
func (m *Manager) SignSolanaSweep(ctx context.Context, req SolanaSignRequest) (*SolanaSignResult, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	const op = "sign_solana"
	deny := func(err error) (*SolanaSignResult, error) { return nil, m.denied(ctx, op, err) }
	if err := ctx.Err(); err != nil {
		return deny(err)
	}
	if !m.enabled {
		return deny(ErrSigningDisabled)
	}
	isNative, canonicalToken, mintPub, recentBlockhash, err := validateSolanaSignRequest(req)
	if err != nil {
		return deny(err)
	}

	storeTx, err := m.currentVaultTx(ctx)
	if err != nil {
		return deny(err)
	}
	defer func() { _ = storeTx.Rollback() }()
	deny = func(err error) (*SolanaSignResult, error) {
		_ = storeTx.Rollback()
		return nil, m.denied(ctx, op, err)
	}
	if err := m.checkSecurityInTx(ctx, storeTx); err != nil {
		return deny(err)
	}
	if m.securityEnabled {
		var enabled bool
		if err := storeTx.QueryRowContext(ctx,
			`SELECT COALESCE((value::jsonb->>'enabled')::boolean,false) FROM settings WHERE key=$1 FOR SHARE`,
			"crypto.config").Scan(&enabled); err != nil || !enabled {
			return deny(ErrSigningDisabled)
		}
		if !m.validSigningGrant(ctx) {
			return deny(ErrSigningAuthorizationRequired)
		}
	}

	// Strict destination lock enforcement inside signer (exact Base58 match).
	if m.solanaDestination == "" || strings.TrimSpace(req.To) != m.solanaDestination {
		return deny(errors.New("solana sweep destination is not configured or does not match"))
	}
	destPub, err := solana.PublicKeyFromBase58(m.solanaDestination)
	if err != nil || destPub.IsZero() || destPub.String() != m.solanaDestination {
		return deny(errors.New("solana sweep destination is invalid"))
	}

	// Derive both keys and guarantee immediate zeroing on every exit path.
	hotPriv, hotPub, err := m.hot.SolanaKey(0)
	if err != nil {
		return deny(errors.New("solana hot fee-payer key derivation failed"))
	}
	defer clear(hotPriv)

	depPriv, depPub, err := m.deposit.SolanaKey(req.Index)
	if err != nil {
		return deny(errors.New("solana deposit signing key derivation failed"))
	}
	defer clear(depPriv)

	if depPub == destPub {
		return deny(errors.New("solana sweep source and destination must differ"))
	}

	var instructions []solana.Instruction
	var srcATA, destATA solana.PublicKey
	if isNative {
		instructions = append(instructions, buildSolanaSystemTransferIx(depPub, destPub, req.Amount))
	} else {
		srcATA, _, err = solana.FindAssociatedTokenAddress(depPub, mintPub)
		if err != nil {
			return deny(errors.New("derive source ATA failed"))
		}
		destATA, _, err = solana.FindAssociatedTokenAddress(destPub, mintPub)
		if err != nil {
			return deny(errors.New("derive destination ATA failed"))
		}
		if req.CreateDestATA {
			instructions = append(instructions, buildSolanaCreateATAIdempotentIx(hotPub, destATA, destPub, mintPub))
		}
		instructions = append(instructions, buildSolanaTransferCheckedIx(srcATA, mintPub, destATA, depPub, req.Amount, req.Decimals))
		if req.CloseSourceATA {
			// Rent reclaimed from closing the empty source ATA goes ONLY to hotPub (fee payer).
			instructions = append(instructions, buildSolanaCloseAccountIx(srcATA, hotPub, depPub))
		}
	}

	tx, err := solana.NewTransaction(
		instructions,
		recentBlockhash,
		solana.TransactionPayer(hotPub),
	)
	if err != nil {
		return deny(errors.New("build solana sweep transaction failed"))
	}

	// Defense-in-depth post-build audit: verify EVERY compiled instruction in the
	// transaction targets ONLY our pinned destination / ATA / fee-payer rent sink.
	if err := verifySolanaSweepTransaction(tx, hotPub, depPub, destPub, mintPub, srcATA, destATA, req.Amount, req.Decimals, isNative); err != nil {
		return deny(err)
	}

	hotSignKey := solana.PrivateKey(append([]byte(nil), hotPriv...))
	defer clear(hotSignKey)
	depSignKey := solana.PrivateKey(append([]byte(nil), depPriv...))
	defer clear(depSignKey)

	sigs, err := tx.Sign(func(key solana.PublicKey) *solana.PrivateKey {
		switch key {
		case hotPub:
			return &hotSignKey
		case depPub:
			return &depSignKey
		default:
			return nil
		}
	})
	if err != nil || len(sigs) == 0 || sigs[0].IsZero() {
		return deny(errors.New("solana wallet signing failed"))
	}
	rawBytes, err := tx.MarshalBinary()
	if err != nil {
		return deny(errors.New("solana transaction encoding failed"))
	}

	sigStr := sigs[0].String()
	authorization := ""
	if m.securityEnabled {
		authorization = m.solanaAuthorizationReason(sigStr)
	}
	if err := writeAudit(ctx, storeTx, auditEntry{
		op:      op,
		kind:    "sweep",
		index:   req.Index,
		chainID: solanaAuditChainID,
		to:      destPub.String(),
		token:   canonicalToken,
		amount:  strconv.FormatUint(req.Amount, 10),
		result:  "ok",
		reason:  authorization,
	}); err != nil {
		return nil, err
	}
	if err := storeTx.Commit(); err != nil {
		return nil, ErrAuditUnavailable
	}
	return &SolanaSignResult{
		SignedTxBase64: base64.StdEncoding.EncodeToString(rawBytes),
		Signature:      sigStr,
		FeePayer:       hotPub.String(),
		From:           depPub.String(),
	}, nil
}

func buildSolanaSystemTransferIx(from, to solana.PublicKey, lamports uint64) solana.Instruction {
	data := make([]byte, 12)
	binary.LittleEndian.PutUint32(data[0:4], 2) // SystemInstruction::Transfer
	binary.LittleEndian.PutUint64(data[4:12], lamports)
	return solana.NewInstruction(
		solana.SystemProgramID,
		solana.AccountMetaSlice{
			solana.Meta(from).WRITE().SIGNER(),
			solana.Meta(to).WRITE(),
		},
		data,
	)
}

func buildSolanaCreateATAIdempotentIx(payer, ata, walletOwner, mint solana.PublicKey) solana.Instruction {
	return solana.NewInstruction(
		solana.SPLAssociatedTokenAccountProgramID,
		solana.AccountMetaSlice{
			solana.Meta(payer).WRITE().SIGNER(),
			solana.Meta(ata).WRITE(),
			solana.Meta(walletOwner),
			solana.Meta(mint),
			solana.Meta(solana.SystemProgramID),
			solana.Meta(solana.TokenProgramID),
		},
		[]byte{1}, // AssociatedTokenAccountInstruction::CreateIdempotent
	)
}

func buildSolanaTransferCheckedIx(sourceATA, mint, destATA, owner solana.PublicKey, amount uint64, decimals uint8) solana.Instruction {
	data := make([]byte, 10)
	data[0] = 12 // TokenInstruction::TransferChecked
	binary.LittleEndian.PutUint64(data[1:9], amount)
	data[9] = decimals
	return solana.NewInstruction(
		solana.TokenProgramID,
		solana.AccountMetaSlice{
			solana.Meta(sourceATA).WRITE(),
			solana.Meta(mint),
			solana.Meta(destATA).WRITE(),
			solana.Meta(owner).SIGNER(),
		},
		data,
	)
}

func buildSolanaCloseAccountIx(account, rentDest, owner solana.PublicKey) solana.Instruction {
	return solana.NewInstruction(
		solana.TokenProgramID,
		solana.AccountMetaSlice{
			solana.Meta(account).WRITE(),
			solana.Meta(rentDest).WRITE(),
			solana.Meta(owner).SIGNER(),
		},
		[]byte{9}, // TokenInstruction::CloseAccount
	)
}

func validateSolanaSignRequest(req SolanaSignRequest) (isNative bool, canonicalToken string, mintPub solana.PublicKey, recentBlockhash solana.Hash, err error) {
	if req.Index >= 1<<31 {
		return false, "", solana.PublicKey{}, solana.Hash{}, errors.New("invalid solana derivation index")
	}
	if req.Amount == 0 {
		return false, "", solana.PublicKey{}, solana.Hash{}, errors.New("solana sweep amount must be positive")
	}
	bhRaw := strings.TrimSpace(req.RecentBlockhash)
	recentBlockhash, err = solana.HashFromBase58(bhRaw)
	if err != nil || recentBlockhash.IsZero() || recentBlockhash.String() != bhRaw {
		return false, "", solana.PublicKey{}, solana.Hash{}, errors.New("invalid solana recent blockhash")
	}
	tok := strings.TrimSpace(req.Token)
	if tok == "" || strings.EqualFold(tok, "native") {
		if req.Decimals != 9 {
			return false, "", solana.PublicKey{}, solana.Hash{}, errors.New("native SOL sweep requires 9 decimals")
		}
		if req.CreateDestATA || req.CloseSourceATA {
			return false, "", solana.PublicKey{}, solana.Hash{}, errors.New("native SOL sweep cannot include ATA instructions")
		}
		return true, "native", solana.PublicKey{}, recentBlockhash, nil
	}
	mintPub, err = solana.PublicKeyFromBase58(tok)
	if err != nil || mintPub.IsZero() || mintPub.String() != tok {
		return false, "", solana.PublicKey{}, solana.Hash{}, errors.New("invalid solana SPL mint address")
	}
	if req.Decimals > 18 {
		return false, "", solana.PublicKey{}, solana.Hash{}, errors.New("invalid solana SPL decimals")
	}
	return false, mintPub.String(), mintPub, recentBlockhash, nil
}

// verifySolanaSweepTransaction inspects every compiled instruction in tx to
// prove that no funds or rent can ever be directed outside destPub / destATA / hotPub.
func verifySolanaSweepTransaction(
	tx *solana.Transaction,
	hotPub, depPub, destPub, mintPub, srcATA, destATA solana.PublicKey,
	amount uint64,
	decimals uint8,
	isNative bool,
) error {
	if tx == nil || len(tx.Message.AccountKeys) == 0 {
		return errors.New("empty solana transaction")
	}
	if tx.Message.AccountKeys[0] != hotPub {
		return errors.New("solana fee payer must be hot wallet")
	}
	if len(tx.Message.Instructions) == 0 {
		return errors.New("solana sweep transaction has no instructions")
	}
	acctAt := func(idx uint16) (solana.PublicKey, bool) {
		if int(idx) >= len(tx.Message.AccountKeys) {
			return solana.PublicKey{}, false
		}
		return tx.Message.AccountKeys[idx], true
	}

	transferCount := 0
	for _, ix := range tx.Message.Instructions {
		progID, ok := acctAt(ix.ProgramIDIndex)
		if !ok {
			return errors.New("invalid program id index")
		}
		switch progID {
		case solana.SystemProgramID:
			if !isNative {
				return errors.New("unexpected system instruction in SPL sweep")
			}
			// SystemProgram::Transfer = 4-byte LE opcode (2) + 8-byte LE lamports.
			if len(ix.Data) != 12 || binary.LittleEndian.Uint32(ix.Data[:4]) != 2 {
				return errors.New("unexpected system instruction opcode")
			}
			if binary.LittleEndian.Uint64(ix.Data[4:12]) != amount {
				return errors.New("system transfer amount mismatch")
			}
			if len(ix.Accounts) != 2 {
				return errors.New("unexpected system transfer account count")
			}
			fromKey, ok1 := acctAt(ix.Accounts[0])
			toKey, ok2 := acctAt(ix.Accounts[1])
			if !ok1 || !ok2 || fromKey != depPub || toKey != destPub {
				return errors.New("system transfer accounts violate destination lock")
			}
			transferCount++

		case solana.SPLAssociatedTokenAccountProgramID:
			if isNative {
				return errors.New("unexpected ATA instruction in native SOL sweep")
			}
			// CreateIdempotent opcode is single byte 0x01; accounts: [payer, ata, wallet, mint, system, token].
			if len(ix.Data) != 1 || ix.Data[0] != 1 {
				return errors.New("unexpected ATA instruction opcode")
			}
			if len(ix.Accounts) != 6 {
				return errors.New("unexpected ATA instruction account count")
			}
			payerKey, ok0 := acctAt(ix.Accounts[0])
			ataKey, ok1 := acctAt(ix.Accounts[1])
			ownerKey, ok2 := acctAt(ix.Accounts[2])
			mintKey, ok3 := acctAt(ix.Accounts[3])
			sysProgKey, ok4 := acctAt(ix.Accounts[4])
			tokProgKey, ok5 := acctAt(ix.Accounts[5])
			if !ok0 || !ok1 || !ok2 || !ok3 || !ok4 || !ok5 ||
				payerKey != hotPub || ataKey != destATA || ownerKey != destPub || mintKey != mintPub ||
				sysProgKey != solana.SystemProgramID || tokProgKey != solana.TokenProgramID {
				return errors.New("ATA creation violates destination lock")
			}

		case solana.TokenProgramID:
			if isNative || len(ix.Data) == 0 {
				return errors.New("unexpected SPL token instruction")
			}
			switch ix.Data[0] {
			case 12: // TransferChecked: 1 byte opcode + 8 byte LE amount + 1 byte decimals.
				if len(ix.Data) != 10 {
					return errors.New("invalid TransferChecked data length")
				}
				if binary.LittleEndian.Uint64(ix.Data[1:9]) != amount || ix.Data[9] != decimals {
					return errors.New("TransferChecked amount or decimals mismatch")
				}
				if len(ix.Accounts) != 4 {
					return errors.New("unexpected TransferChecked account count")
				}
				srcKey, ok0 := acctAt(ix.Accounts[0])
				mintKey, ok1 := acctAt(ix.Accounts[1])
				dstKey, ok2 := acctAt(ix.Accounts[2])
				authKey, ok3 := acctAt(ix.Accounts[3])
				if !ok0 || !ok1 || !ok2 || !ok3 ||
					srcKey != srcATA || mintKey != mintPub || dstKey != destATA || authKey != depPub {
					return errors.New("TransferChecked violates destination lock")
				}
				transferCount++

			case 9: // CloseAccount: 1 byte opcode; accounts: [account, destination, owner].
				if len(ix.Data) != 1 || len(ix.Accounts) != 3 {
					return errors.New("invalid CloseAccount instruction")
				}
				acctKey, ok0 := acctAt(ix.Accounts[0])
				rentDest, ok1 := acctAt(ix.Accounts[1])
				authKey, ok2 := acctAt(ix.Accounts[2])
				if !ok0 || !ok1 || !ok2 || acctKey != srcATA || authKey != depPub ||
					(rentDest != hotPub && rentDest != destPub) {
					return errors.New("CloseAccount rent destination violates destination lock")
				}

			default:
				return fmt.Errorf("disallowed SPL token opcode %d", ix.Data[0])
			}

		default:
			return errors.New("disallowed program in solana sweep transaction")
		}
	}
	if transferCount != 1 {
		return errors.New("solana sweep transaction must contain exactly one transfer instruction")
	}
	return nil
}

// VerifySolanaSweepRaw deserializes a base64-encoded signed Solana sweep
// transaction and proves that:
//   - Its wire format decodes cleanly and its primary signature equals expectedSig.
//   - Every Ed25519 signature verifies cryptographically against the message signers.
//   - Every compiled instruction strictly obeys the sweep invariants (feePayer == hotAddr,
//     exact depositAddr source, exact destAddr / destATA recipient, exact token/mint/amount/decimals,
//     and CloseAccount rent refund targeting only hotAddr or destAddr).
func VerifySolanaSweepRaw(
	rawBase64, expectedSig, hotAddr, depositAddr, destAddr, token string,
	amount uint64,
	decimals uint8,
) error {
	rawBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rawBase64))
	if err != nil || len(rawBytes) == 0 {
		return errors.New("invalid base64 solana sweep transaction")
	}
	tx, err := solana.TransactionFromBytes(rawBytes)
	if err != nil {
		return fmt.Errorf("decode solana sweep transaction: %w", err)
	}
	wantSig := strings.TrimSpace(expectedSig)
	if wantSig == "" || len(tx.Signatures) == 0 || tx.Signatures[0].String() != wantSig {
		return errors.New("solana sweep signature mismatch")
	}
	if err := tx.VerifySignatures(); err != nil {
		return fmt.Errorf("solana sweep cryptographic signature verification failed: %w", err)
	}
	parsePub := func(label, raw string) (solana.PublicKey, error) {
		trimmed := strings.TrimSpace(raw)
		pub, parseErr := solana.PublicKeyFromBase58(trimmed)
		if parseErr != nil || pub.IsZero() || pub.String() != trimmed {
			return solana.PublicKey{}, fmt.Errorf("invalid %s solana address", label)
		}
		return pub, nil
	}
	hotPub, err := parsePub("hot", hotAddr)
	if err != nil {
		return err
	}
	depPub, err := parsePub("deposit", depositAddr)
	if err != nil {
		return err
	}
	destPub, err := parsePub("destination", destAddr)
	if err != nil {
		return err
	}
	if amount == 0 {
		return errors.New("solana sweep amount must be positive")
	}
	tok := strings.TrimSpace(token)
	isNative := tok == "" || strings.EqualFold(tok, "native")
	var mintPub, srcATA, destATA solana.PublicKey
	if isNative {
		if decimals != 9 {
			return errors.New("native SOL sweep requires 9 decimals")
		}
	} else {
		mintPub, err = parsePub("mint", tok)
		if err != nil {
			return err
		}
		srcATA, _, err = solana.FindAssociatedTokenAddress(depPub, mintPub)
		if err != nil {
			return fmt.Errorf("derive source ATA: %w", err)
		}
		destATA, _, err = solana.FindAssociatedTokenAddress(destPub, mintPub)
		if err != nil {
			return fmt.Errorf("derive destination ATA: %w", err)
		}
	}
	return verifySolanaSweepTransaction(tx, hotPub, depPub, destPub, mintPub, srcATA, destATA, amount, decimals, isNative)
}

func (m *Manager) solanaAuthorizationReason(txSig string) string {
	mac := hmac.New(sha256.New, m.securityKey)
	_, _ = mac.Write([]byte("sub2api/crypto-wallet/outgoing-authorization-solana/v1:" + strings.TrimSpace(txSig)))
	return "authorized_solana:" + strings.TrimSpace(txSig) + ":" + hex.EncodeToString(mac.Sum(nil))
}

// AuthorizedSolanaTransfer verifies whether a Solana outbound tx signature was
// signed by this wallet's SignSolanaSweep audit trail (exact case-sensitive Base58).
func (m *Manager) AuthorizedSolanaTransfer(ctx context.Context, txSig, from, to, tokenAddr, amount string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.securityEnabled {
		return false, ErrSecurityLocked
	}
	tx, err := m.currentVaultTx(ctx)
	seedless := errors.Is(err, ErrSignerShareRequired)
	if seedless {
		if m.db == nil {
			return false, ErrVaultUnavailable
		}
		tx, err = m.db.BeginTx(ctx, nil)
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	state, found, err := m.loadSecurityReadOnly(ctx, tx, "FOR SHARE")
	if err != nil {
		return false, err
	}
	if !found || state.Locked || m.securityIncident != nil {
		return false, ErrSecurityLocked
	}
	sig := strings.TrimSpace(txSig)
	if state.Acknowledged["solana:"+sig] {
		return true, nil
	}
	var index int64
	err = tx.QueryRowContext(ctx, `SELECT derivation_index FROM crypto_signer_audit
		WHERE op='sign_solana' AND result='ok' AND chain_id=$1 AND reason=$2
		AND to_address=$3 AND token=$4 AND amount=$5
		ORDER BY occurred_at DESC LIMIT 1`,
		solanaAuditChainID, m.solanaAuthorizationReason(sig), strings.TrimSpace(to), strings.TrimSpace(tokenAddr), strings.TrimSpace(amount)).Scan(&index)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, ErrAuditUnavailable
	}
	if index < 0 || index >= 1<<31 {
		return false, nil
	}
	if m.deposit == nil {
		return true, nil
	}
	priv, address, err := m.deposit.SolanaKey(uint32(index))
	clear(priv)
	return err == nil && address.String() == strings.TrimSpace(from), err
}
