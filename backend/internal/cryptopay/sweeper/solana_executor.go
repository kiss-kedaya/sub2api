package sweeper

import (
	"context"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	solanago "github.com/gagliardetto/solana-go"
)

const (
	chainSolana = "solana"

	// solanaBaseTxFeeLamports is the fixed 2-signature base transaction fee
	// (2 * 5,000 lamports = 10,000 lamports = 0.00001 SOL).
	solanaBaseTxFeeLamports uint64 = 10_000
	// solanaATARentExemptLamports is the rent-exempt minimum for a 165-byte SPL
	// Associated Token Account (~0.00203928 SOL, buffered conservatively).
	solanaATARentExemptLamports uint64 = 2_100_000
	// solanaAccountRentExemptLamports is the mainnet rent-exempt minimum for a
	// 0-byte System Program account (890,880 lamports = 0.00089088 SOL).
	// A SystemProgram::Transfer leaving 0 < rem < 890,880 fails InsufficientFundsForRent.
	solanaAccountRentExemptLamports uint64 = 890_880
)

func isSolanaChain(chain string) bool {
	return strings.EqualFold(strings.TrimSpace(chain), chainSolana)
}

func normalizeSweepAddress(chain, addr string) string {
	trimmed := strings.TrimSpace(addr)
	if isSolanaChain(chain) {
		return trimmed
	}
	return strings.ToLower(trimmed)
}

func normalizeSweepToken(chain, token string) string {
	trimmed := strings.TrimSpace(token)
	if isNativeToken(trimmed) {
		return NativeToken
	}
	if isSolanaChain(chain) {
		return trimmed
	}
	return strings.ToLower(trimmed)
}

func equalSweepAddress(chain, a, b string) bool {
	return normalizeSweepAddress(chain, a) == normalizeSweepAddress(chain, b)
}

func equalSweepToken(chain, a, b string) bool {
	return normalizeSweepToken(chain, a) == normalizeSweepToken(chain, b)
}

func tokenSpecKey(chain, token string) string {
	return strings.ToLower(strings.TrimSpace(chain)) + "|" + normalizeSweepToken(chain, token)
}

func validSolanaPubkey(addr string) bool {
	trimmed := strings.TrimSpace(addr)
	if len(trimmed) < 32 || len(trimmed) > 44 {
		return false
	}
	pub, err := solanago.PublicKeyFromBase58(trimmed)
	return err == nil && !pub.IsZero() && pub.String() == trimmed
}

func (e *Executor) destinationForChain(chain string) string {
	if isSolanaChain(chain) {
		return strings.TrimSpace(e.config.HotWalletSolana)
	}
	return strings.TrimSpace(e.config.HotWalletEVM)
}

// verifySolanaPool verifies the fastest healthy Solana endpoint via getSlot
// (finalized) without eagerly probing all idle backup endpoints. Any endpoint
// that fails before the first healthy endpoint is excluded; remaining untried
// backups are kept for automatic failover.
func verifySolanaPool(ctx context.Context, base *rpc.Pool) (*rpc.Pool, error) {
	if base == nil {
		return nil, fmt.Errorf("no RPC pool for solana")
	}
	snap := base.Snapshot()
	ordered, err := snap.OrderedEndpoints()
	if err != nil {
		ordered = snap.Endpoints()
	}
	rejected := make(map[string]bool)
	verifiedPrimary := ""
	for _, endpoint := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		client := solrpc.NewClient(snap.WithEndpoints(endpoint))
		if slot, err := client.GetSlot(ctx, solrpc.DefaultCommitment); err == nil && slot > 0 {
			verifiedPrimary = endpoint
			break
		}
		rejected[endpoint] = true
	}
	if verifiedPrimary == "" {
		return nil, fmt.Errorf("no Solana RPC endpoints verified via getSlot")
	}
	surviving := make([]string, 0, len(ordered))
	for _, endpoint := range snap.Endpoints() {
		if !rejected[endpoint] {
			surviving = append(surviving, endpoint)
		}
	}
	if len(surviving) == 0 {
		surviving = []string{verifiedPrimary}
	}
	return snap.WithEndpoints(strings.Join(surviving, ",")), nil
}

func checkSolanaSignatureState(ctx context.Context, client *solrpc.Client, sig string) (receiptState, error) {
	statuses, err := client.GetSignatureStatuses(ctx, []string{strings.TrimSpace(sig)}, true)
	if err != nil {
		return receiptWaiting, err
	}
	if len(statuses) == 0 || statuses[0] == nil {
		return receiptAbsent, nil
	}
	st := statuses[0]
	if st.Err != nil {
		return receiptReverted, nil
	}
	if strings.EqualFold(st.ConfirmationStatus, solrpc.DefaultCommitment) {
		return receiptConfirmed, nil
	}
	return receiptWaiting, nil
}

// resumeSolana executes the crash-safe durable Solana sweep state machine.
// Every signed transaction + signature + lastValidBlockHeight (stored in
// sweep_nonce) is persisted to PostgreSQL BEFORE sendTransaction is called.
// Retrying/expiring ONLY happens after getSignatureStatuses returns nil AND
// finalized getBlockHeight exceeds lastValidBlockHeight.
func (e *Executor) resumeSolana(ctx context.Context, pool *rpc.Pool, job *sweepJob) (SweepEntry, error) {
	solClient := solrpc.NewClient(pool)

	// 1. Already signed & persisted: observe, rebroadcast if still valid, or expire cleanly.
	if job.SweepRaw != "" {
		return e.settleSolanaSweep(ctx, solClient, job)
	}

	// 2. Check if superseded by a newer swept job for the exact same Solana address & token.
	if job.Revision > 0 && job.Status != "swept" && job.Status != "failed" {
		var superseded bool
		if err := e.queries().QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM sweep_records WHERE id>$1 AND chain=$2
			  AND from_address=$3 AND token=$4 AND status='swept')`,
			job.ID, job.Chain, job.Address, job.Token).Scan(&superseded); err == nil && superseded {
			job.Status = "failed"
			job.Error = "stale pending released: superseded by a swept job for the same address/token"
			if _, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET status='failed', error=$2, updated_at=NOW() WHERE id=$1`, job.ID, job.Error); err != nil {
				return pendingError(job, atStep(StepPersist, err))
			}
			out := job.outcome()
			out.Status = "failed"
			out.Error = job.Error
			return out, nil
		}
	}

	// 3. Validate job parameters & refresh unsigned amount from ledger.
	spec, _, err := e.validateEntry(job.PlanEntry)
	if err != nil {
		return e.jobError(ctx, job, atStep(StepValidate, err))
	}
	if err := e.refreshUnsignedAmount(ctx, job); err != nil {
		return e.jobError(ctx, job, atStep(StepBalanceRead, err))
	}
	if job.RawAmount == nil || job.RawAmount.Sign() <= 0 || !job.RawAmount.IsUint64() {
		return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("solana sweep amount overflows uint64")))
	}
	amount := job.RawAmount.Uint64()

	// 4. Verify destination & live on-chain balance (plus destination ATA existence).
	destAddr := strings.TrimSpace(job.Destination)
	if !validSolanaPubkey(destAddr) || destAddr == strings.TrimSpace(job.Address) {
		return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("sweep refused: invalid Solana receiving address")))
	}

	var createDestATA, closeSourceATA bool
	if spec.Native {
		liveLamports, balErr := solClient.GetBalance(ctx, job.Address, solrpc.DefaultCommitment)
		if balErr != nil {
			return e.jobError(ctx, job, atStep(StepBalanceRead, balErr))
		}
		if liveLamports < amount {
			return e.jobError(ctx, job, atStep(StepBalanceRead, fmt.Errorf("live SOL balance %d is below planned amount %d", liveLamports, amount)))
		}
		// Prevent the Solana rent-exempt trap: leaving 0 < rem < 890,880 lamports
		// causes InsufficientFundsForRent and burns hot-wallet fees on every retry.
		// When the remainder is strictly sub-rent dust (< 0.00089088 SOL), sweep the
		// full live balance down to 0 lamports and record the exact swept amount in DB.
		if rem := liveLamports - amount; rem > 0 && rem < solanaAccountRentExemptLamports {
			fullAmt := new(big.Int).SetUint64(liveLamports)
			if err := e.updateUnsignedSolanaAmount(ctx, job, fullAmt); err != nil {
				return e.jobError(ctx, job, atStep(StepPersist, err))
			}
			amount = liveLamports
		}
	} else {
		srcATA, ataErr := solrpc.DeriveATA(job.Address, spec.Contract)
		if ataErr != nil {
			return e.jobError(ctx, job, atStep(StepValidate, ataErr))
		}
		destATA, ataErr := solrpc.DeriveATA(destAddr, spec.Contract)
		if ataErr != nil {
			return e.jobError(ctx, job, atStep(StepValidate, ataErr))
		}
		infos, balErr := solClient.GetMultipleAccounts(ctx, []string{srcATA, destATA}, solrpc.MultipleAccountsOptions{
			Commitment: solrpc.DefaultCommitment,
			DataSlice:  &solrpc.DataSlice{Offset: solrpc.SPLTokenSweepSliceOffset, Length: solrpc.SPLTokenSweepSliceLength},
		})
		if balErr != nil {
			return e.jobError(ctx, job, atStep(StepBalanceRead, balErr))
		}
		srcBal, srcFrozen, ok := solrpc.DecodeSPLTokenAccountForSweep(infos[0])
		if !ok || srcBal < amount {
			return e.jobError(ctx, job, atStep(StepBalanceRead, fmt.Errorf("live SPL balance %d is below planned amount %d", srcBal, amount)))
		}
		if srcFrozen {
			// Frozen SPL token accounts (AccountState == 2 at offset 108) always
			// fail TransferChecked on-chain; refuse before signing so hot-wallet
			// fees are never burned in a retry loop.
			return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("source SPL token account %s is frozen", srcATA)))
		}
		if infos[1] != nil {
			if _, destFrozen, destOK := solrpc.DecodeSPLTokenAccountForSweep(infos[1]); destOK && destFrozen {
				return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("destination SPL token account %s is frozen", destATA)))
			}
		}
		createDestATA = infos[1] == nil
		// Only close the source ATA (reclaiming rent to HotSolana) when sweeping its
		// exact full balance; CloseAccount fails if non-zero tokens remain.
		closeSourceATA = srcBal == amount
	}

	// 5. Verify Vault Hot Wallet SOL fee-payer balance before signing.
	if e.wallet == nil {
		return e.jobError(ctx, job, atStep(StepSign, fmt.Errorf("wallet signer unavailable")))
	}
	signer, ok := e.wallet.(SolanaSweepSigner)
	if !ok {
		return e.jobError(ctx, job, atStep(StepSign, fmt.Errorf("wallet does not support Solana sweep signing")))
	}
	hotAddrs, err := e.wallet.HotAddresses(ctx)
	if err != nil || hotAddrs == nil || !validSolanaPubkey(hotAddrs.Solana) {
		return e.jobError(ctx, job, atStep(StepGasFund, fmt.Errorf("cannot resolve Solana hot fee-payer address")))
	}
	neededFee := solanaBaseTxFeeLamports
	if createDestATA {
		neededFee += solanaATARentExemptLamports
	}
	hotLamports, err := solClient.GetBalance(ctx, hotAddrs.Solana, solrpc.DefaultCommitment)
	if err != nil {
		return e.jobError(ctx, job, atStep(StepGasFund, err))
	}
	if hotLamports < neededFee {
		return e.deferJob(ctx, job, atStep(StepGasFund, errGasPayerUnderfunded))
	}

	// 6. Fetch fresh blockhash + lastValidBlockHeight and sign offline.
	bh, err := solClient.GetLatestBlockhash(ctx, solrpc.DefaultCommitment)
	if err != nil {
		return e.jobError(ctx, job, atStep(StepSign, err))
	}
	if bh.LastValidBlockHeight == 0 {
		return e.jobError(ctx, job, atStep(StepSign, fmt.Errorf("invalid Solana lastValidBlockHeight: 0")))
	}
	signToken := spec.Contract
	if spec.Native {
		signToken = NativeToken
	}
	signed, err := signer.SignSolanaSweep(ctx, SolanaSignRequest{
		Index:           job.DerivationIndex,
		Token:           signToken,
		Decimals:        uint8(spec.Decimals),
		To:              destAddr,
		Amount:          amount,
		RecentBlockhash: bh.Blockhash,
		CreateDestATA:   createDestATA,
		CloseSourceATA:  closeSourceATA,
	})
	if err != nil {
		return e.jobError(ctx, job, atStep(StepSign, err))
	}
	if signed == nil || strings.TrimSpace(signed.SignedTxBase64) == "" || strings.TrimSpace(signed.Signature) == "" {
		return e.jobError(ctx, job, atStep(StepSign, fmt.Errorf("empty Solana signed sweep result")))
	}

	// 7. DURABLE PERSIST BEFORE BROADCAST.
	// sweep_nonce holds lastValidBlockHeight (decimal digits matching DB CHECK).
	job.Status = "sweep_pending"
	job.SweepRaw = signed.SignedTxBase64
	job.SweepHash = signed.Signature
	job.SweepNonce = strconv.FormatUint(bh.LastValidBlockHeight, 10)
	job.Error = ""
	if err := e.verifySolanaSignedJob(ctx, job); err != nil {
		return e.jobError(ctx, job, atStep(StepSign, err))
	}
	if err := e.saveJob(ctx, job); err != nil {
		return pendingError(job, err)
	}

	// 8. Verified, GuardSweepBroadcast-protected broadcast & observe finality.
	if _, sendErr := e.broadcastSolanaSigned(ctx, solClient, job); sendErr != nil {
		slog.Warn("[cryptopay] solana sweep broadcast returned error; retaining durable sweep_pending for status verification",
			"job_id", job.ID, "signature", job.SweepHash, "error", rpc.SafeError(sendErr))
		job.Error = rpc.SafeRecordedError(sendErr.Error())
		if saveErr := e.saveJob(ctx, job); saveErr != nil {
			return pendingError(job, saveErr)
		}
	}
	return e.observeSolanaSweep(ctx, solClient, job)
}

func (e *Executor) updateUnsignedSolanaAmount(ctx context.Context, job *sweepJob, next *big.Int) error {
	if next == nil || next.Sign() <= 0 {
		return fmt.Errorf("invalid adjusted solana sweep amount")
	}
	result, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET
		amount=$2, raw_amount=$3, revision=revision+1, updated_at=NOW()
		WHERE id=$1 AND job_version=1 AND revision=$4
		AND status IN ('planned','gas_pending','gas_confirmed')
		AND sweep_raw_tx='' AND sweep_tx_hash=''`,
		job.ID, amountString(next, job.Decimals), next.String(), job.Revision)
	if err == nil {
		var changed int64
		changed, err = result.RowsAffected()
		if err == nil && changed != 1 {
			err = fmt.Errorf("unsigned solana sweep job changed before rent-dust adjustment")
		}
	}
	if err != nil {
		return &persistenceError{err}
	}
	job.RawAmount = new(big.Int).Set(next)
	job.AmountDecimal = toDecimal(job.RawAmount, job.Decimals)
	job.Revision++
	return nil
}

// verifySolanaSignedJob proves that persisted signed bytes match the job's
// immutable fields, active Solana destination lock, hot wallet feePayer, and
// recorded transaction signature before any broadcast or replay.
func (e *Executor) verifySolanaSignedJob(ctx context.Context, job *sweepJob) error {
	if job == nil || strings.TrimSpace(job.SweepRaw) == "" || strings.TrimSpace(job.SweepHash) == "" {
		return fmt.Errorf("missing signed solana sweep transaction")
	}
	destAddr := strings.TrimSpace(job.Destination)
	if cfgDest := strings.TrimSpace(e.config.HotWalletSolana); cfgDest != "" && destAddr != cfgDest {
		return fmt.Errorf("solana sweep destination %s does not match configured hot_wallet_solana", destAddr)
	}
	if locked, ok := e.wallet.(interface{ SolanaDestination() string }); ok {
		if want := strings.TrimSpace(locked.SolanaDestination()); want != "" && destAddr != want {
			return fmt.Errorf("solana sweep destination %s does not match wallet destination lock", destAddr)
		}
	}
	spec, _, err := e.validateEntry(job.PlanEntry)
	if err != nil {
		return err
	}
	if job.RawAmount == nil || job.RawAmount.Sign() <= 0 || !job.RawAmount.IsUint64() {
		return fmt.Errorf("invalid solana sweep amount")
	}
	if e.wallet == nil {
		return fmt.Errorf("wallet signer unavailable")
	}
	hotAddrs, err := e.wallet.HotAddresses(ctx)
	if err != nil || hotAddrs == nil || !validSolanaPubkey(hotAddrs.Solana) {
		return fmt.Errorf("cannot resolve solana hot fee-payer address for verification")
	}
	token := spec.Contract
	if spec.Native {
		token = NativeToken
	}
	return wallet.VerifySolanaSweepRaw(
		job.SweepRaw,
		job.SweepHash,
		hotAddrs.Solana,
		job.Address,
		destAddr,
		token,
		job.RawAmount.Uint64(),
		uint8(spec.Decimals),
	)
}

func isSolanaAlreadyProcessed(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already been processed") || strings.Contains(msg, "already processed")
}

// broadcastSolanaSigned verifies signed transaction bytes against the job and
// destination lock, sends under wallet.GuardSweepBroadcast, and asserts that
// the returned signature exactly matches job.SweepHash.
func (e *Executor) broadcastSolanaSigned(ctx context.Context, solClient *solrpc.Client, job *sweepJob) (string, error) {
	if err := e.verifySolanaSignedJob(ctx, job); err != nil {
		return "", fmt.Errorf("solana signed tx verification refused broadcast: %w", err)
	}
	sendFn := func() (string, error) {
		return solClient.SendTransaction(ctx, job.SweepRaw, false)
	}
	var returned string
	var sendErr error
	if guard, ok := e.wallet.(interface {
		GuardSweepBroadcast(context.Context, func() (string, error)) (string, error)
	}); ok {
		returned, sendErr = guard.GuardSweepBroadcast(ctx, sendFn)
	} else if guard, ok := e.wallet.(interface {
		ValidateSweepAuthorization(context.Context) error
	}); ok {
		if guardErr := guard.ValidateSweepAuthorization(ctx); guardErr != nil {
			return "", guardErr
		}
		returned, sendErr = sendFn()
	} else {
		returned, sendErr = sendFn()
	}
	if isSolanaAlreadyProcessed(sendErr) {
		return job.SweepHash, nil
	}
	if sendErr != nil {
		return "", sendErr
	}
	if strings.TrimSpace(returned) != strings.TrimSpace(job.SweepHash) {
		return "", fmt.Errorf("solana broadcast returned a different signature; outcome unknown")
	}
	return returned, nil
}

func (e *Executor) settleSolanaSweep(ctx context.Context, solClient *solrpc.Client, job *sweepJob) (SweepEntry, error) {
	state, err := checkSolanaSignatureState(ctx, solClient, job.SweepHash)
	if err != nil {
		return pendingError(job, atStep(StepReceipt, err))
	}
	switch state {
	case receiptConfirmed:
		return e.markSolanaSwept(ctx, job)
	case receiptReverted:
		return e.handleSolanaRevertedSweep(ctx, job)
	case receiptWaiting:
		return e.observeSolanaSweep(ctx, solClient, job)
	}

	// receiptAbsent: check whether lastValidBlockHeight has passed at finalized commitment.
	lastValid, parseErr := strconv.ParseUint(strings.TrimSpace(job.SweepNonce), 10, 64)
	if parseErr != nil || lastValid == 0 {
		job.Status = "manual_review"
		job.Error = rpc.SafeRecordedError("invalid solana lastValidBlockHeight in sweep_nonce; manual review required before replay or release")
		if saveErr := e.saveJob(ctx, job); saveErr != nil {
			return pendingError(job, saveErr)
		}
		out := job.outcome()
		out.Status = "manual_review"
		out.Error = job.Error
		if parseErr == nil {
			parseErr = fmt.Errorf("invalid solana lastValidBlockHeight: 0")
		}
		return out, atStep(StepReceipt, parseErr)
	}
	curHeight, heightErr := solClient.GetBlockHeight(ctx, solrpc.DefaultCommitment)
	if heightErr != nil {
		return pendingError(job, atStep(StepReceipt, heightErr))
	}
	if curHeight > lastValid {
		// Re-verify signature status AFTER proving block height exceeded
		// lastValidBlockHeight so a boundary-slot landing is never misclassified.
		recheck, recheckErr := checkSolanaSignatureState(ctx, solClient, job.SweepHash)
		if recheckErr != nil {
			return pendingError(job, atStep(StepReceipt, recheckErr))
		}
		switch recheck {
		case receiptConfirmed:
			return e.markSolanaSwept(ctx, job)
		case receiptReverted:
			return e.handleSolanaRevertedSweep(ctx, job)
		case receiptWaiting:
			return e.observeSolanaSweep(ctx, solClient, job)
		case receiptAbsent:
			return e.releaseSolanaJob(ctx, job, "stale pending released: solana blockhash expired")
		}
	}

	// Still within valid blockhash window: verify persisted bytes against job &
	// destination lock, then idempotently rebroadcast under GuardSweepBroadcast.
	if err := e.verifySolanaSignedJob(ctx, job); err != nil {
		job.Status = "manual_review"
		job.Error = rpc.SafeRecordedError("refused replay of invalid solana signed tx: " + err.Error())
		if saveErr := e.saveJob(ctx, job); saveErr != nil {
			return pendingError(job, saveErr)
		}
		out := job.outcome()
		out.Status = "manual_review"
		out.Error = job.Error
		return out, atStep(StepBroadcast, err)
	}
	if _, sendErr := e.broadcastSolanaSigned(ctx, solClient, job); sendErr != nil {
		slog.Debug("[cryptopay] solana sweep rebroadcast returned error",
			"job_id", job.ID, "signature", job.SweepHash, "error", rpc.SafeError(sendErr))
	}
	return e.observeSolanaSweep(ctx, solClient, job)
}

func (e *Executor) observeSolanaSweep(ctx context.Context, solClient *solrpc.Client, job *sweepJob) (SweepEntry, error) {
	pollInterval := e.confirmationInterval
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	for {
		state, err := checkSolanaSignatureState(ctx, solClient, job.SweepHash)
		if err != nil {
			return pendingError(job, atStep(StepReceipt, err))
		}
		switch state {
		case receiptConfirmed:
			return e.markSolanaSwept(ctx, job)
		case receiptReverted:
			return e.handleSolanaRevertedSweep(ctx, job)
		}
		if e.confirmationDeadline.IsZero() || !time.Now().Before(e.confirmationDeadline) {
			return job.outcome(), nil
		}
		wait := time.Until(e.confirmationDeadline)
		if wait > pollInterval {
			wait = pollInterval
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return pendingError(job, atStep(StepReceipt, ctx.Err()))
		case <-timer.C:
		}
	}
}

func (e *Executor) markSolanaSwept(ctx context.Context, job *sweepJob) (SweepEntry, error) {
	job.Status = "swept"
	job.Error = ""
	if err := e.saveJob(ctx, job); err != nil {
		return pendingError(job, err)
	}
	if e.onSolanaSwept != nil && strings.TrimSpace(job.Address) != "" {
		e.onSolanaSwept(strings.TrimSpace(job.Address))
	}
	return job.outcome(), nil
}

const confirmedRevertedTransferError = "confirmed transaction reverted; automatic replacement/funding refused"

// handleSolanaRevertedSweep enforces the consecutive-2-revert manual_review
// circuit breaker for confirmed on-chain Solana execution reverts (matching
// EVM's pattern). It persists status='manual_review' BEFORE calling
// handleRevertedManualReview so the revert-streak count includes this row and
// the status='manual_review' guard matches cleanly. Expired blockhashes never
// call this path and never increment the revert streak.
func (e *Executor) handleSolanaRevertedSweep(ctx context.Context, job *sweepJob) (SweepEntry, error) {
	oldStatus, oldErr := job.Status, job.Error
	job.Status = "manual_review"
	job.Error = confirmedRevertedTransferError
	if err := e.saveJob(ctx, job); err != nil {
		job.Status, job.Error = oldStatus, oldErr
		return pendingError(job, err)
	}
	return e.handleRevertedManualReview(ctx, job)
}

func (e *Executor) releaseSolanaJob(ctx context.Context, job *sweepJob, reason string) (SweepEntry, error) {
	oldStatus, oldErr := job.Status, job.Error
	job.Status = "failed"
	job.Error = reason
	if err := e.saveJob(ctx, job); err != nil {
		job.Status, job.Error = oldStatus, oldErr
		return pendingError(job, err)
	}
	return job.outcome(), nil
}

func checkSolanaSweptAudit(ctx context.Context, pool *rpc.Pool, job *sweepJob) (sweptObservation, string, error) {
	state, err := checkSolanaSignatureState(ctx, solrpc.NewClient(pool), job.SweepHash)
	if err != nil {
		return sweptStillConfirmed, "", err
	}
	switch state {
	case receiptConfirmed:
		return sweptStillConfirmed, "", nil
	case receiptReverted:
		return sweptRolledBack, "solana transaction failed on chain", nil
	case receiptAbsent:
		return sweptMissingReceipt, "solana transaction not found on chain", nil
	default:
		return sweptStillConfirmed, "", nil
	}
}
