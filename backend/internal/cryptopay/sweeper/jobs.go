package sweeper

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

type jobDB interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Shared by every executor instance. Do not acquire this lock in service.
const sweepLockKey int64 = 0x43525950544f5357

func joinErrors(a, b error) error { return errors.Join(a, b) }

// errAddressReserved marks a plan entry whose address already holds a durable
// reservation. The insert guard returns no row in that case, which is normal
// back-pressure: the address must wait for the existing job to finish or be
// reconciled. It is emphatically not a database failure.
var errAddressReserved = errors.New("address is already reserved by another sweep job")

// The connection holds a SESSION lock. All writes on it are autocommitted;
// holding an uncommitted transaction across broadcasts would lose the job on
// a crash. The planner's BalanceReader needs a second pool connection.
func (e *Executor) lock(ctx context.Context) (*sql.Conn, func() error, error) {
	if e.db == nil {
		return nil, nil, fmt.Errorf("sweep database is not configured")
	}
	if e.db.Stats().MaxOpenConnections == 1 {
		return nil, nil, fmt.Errorf("sweep requires at least two database connections (lock and balance reader)")
	}
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	discard := func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, sweepLockKey).Scan(&locked); err != nil {
		discard() // acquisition may have succeeded with a lost response
		_ = conn.Close()
		return nil, nil, fmt.Errorf("acquire sweep lock: %w", err)
	}
	if !locked {
		// A run that dies between acquiring the session lock and its deferred
		// unlock leaves an idle backend holding it forever, and every later
		// click fails with a misleading generic error. Reclaim only a holder
		// that has been idle for minutes (a live run is never idle that long
		// now that each RPC call is bounded), then try once more.
		_, _ = conn.ExecContext(ctx, `SELECT pg_terminate_backend(l.pid)
			FROM pg_locks l JOIN pg_stat_activity a USING (pid)
			WHERE l.locktype='advisory' AND l.granted
			  AND l.classid=($1::bigint >> 32)::int
			  AND l.objid=($1::bigint & 4294967295)::int
			  AND a.state='idle'
			  AND now()-a.state_change > interval '3 minutes'`, sweepLockKey)
		var retry bool
		if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, sweepLockKey).Scan(&retry); err != nil || !retry {
			_ = conn.Close()
			return nil, nil, ErrSweepLockHeld
		}
	}
	release := func() error {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var unlocked bool
		err := conn.QueryRowContext(cleanup, `SELECT pg_advisory_unlock($1)`, sweepLockKey).Scan(&unlocked)
		if err != nil || !unlocked {
			discard() // never return a possibly locked session to the pool
			if err == nil {
				err = fmt.Errorf("sweep advisory lock was not held")
			}
		}
		return joinErrors(err, conn.Close())
	}
	return conn, release, nil
}

type persistenceError struct{ cause error }

func (e *persistenceError) Error() string { return "persist sweep job: " + rpc.SafeError(e.cause) }
func (e *persistenceError) Unwrap() error { return e.cause }

func (e *Executor) queries() jobDB {
	if e.store != nil {
		return e.store
	}
	return e.db
}

type sweepJob struct {
	PlanEntry
	ID, Revision  int64
	Version       int
	Destination   string
	Status, Error string
	Confirmations uint64
	GasPayer      string
	GasAmount     string
	GasNonce      string
	GasRaw        string
	GasHash       string
	GasConfirmed  bool
	SweepNonce    string
	SweepRaw      string
	SweepHash     string
	// gasJustBroadcast is an in-memory per-call hint set by GasSequencer when
	// it already broadcast GasRaw under the chain lock so settle skips a
	// redundant immediate eth_sendRawTransaction.
	gasJustBroadcast bool
	// preFundGas marks a job created by deposit-triggered auto-gas pre-funding
	// (persisted via preFundGasPrefix on Error while SweepRaw is empty) so
	// scheduled sweeps reconcile gas receipts without bypassing GlobalThreshold.
	preFundGas bool
	// forwarderMeta caches verified CREATE2 forwarder metadata when this job
	// targets a create2_forwarder deposit address.
	forwarderMeta *ForwarderMeta
}

func (j *sweepJob) isPreFundGas() bool {
	return j != nil && (j.preFundGas || strings.HasPrefix(strings.TrimSpace(j.Error), preFundGasPrefix))
}

func (j *sweepJob) decorateError(msg string) string {
	trimmed := strings.TrimSpace(msg)
	if j.isPreFundGas() && j.SweepRaw == "" && j.SweepHash == "" && j.Status != "swept" && j.Status != "failed" {
		if trimmed == "" {
			if j.GasConfirmed {
				return preFundGasPrefix + reasonPreFundedGasReady
			}
			return preFundGasPrefix + reasonAwaitingReceipt
		}
		if !strings.HasPrefix(trimmed, preFundGasPrefix) {
			return preFundGasPrefix + trimmed
		}
	}
	return trimmed
}

func (j *sweepJob) promoteFromPreFund() {
	if j == nil {
		return
	}
	j.preFundGas = false
	trimmed := strings.TrimPrefix(strings.TrimSpace(j.Error), preFundGasPrefix)
	if trimmed == reasonPreFundedGasReady || trimmed == reasonAwaitingReceipt {
		j.Error = ""
		return
	}
	j.Error = trimmed
}

func (j *sweepJob) outcome() SweepEntry {
	amount := ""
	if j.RawAmount != nil {
		amount = j.RawAmount.String()
	}
	status := "pending"
	if j.Status == "swept" || j.Status == "manual_review" || j.Status == "failed" {
		status = j.Status
	}
	return SweepEntry{JobID: j.ID, Chain: j.Chain, Token: j.Token, Address: j.Address, Amount: amount,
		GasTxHash: j.GasHash, SweepTxHash: j.SweepHash, Status: status, Error: rpc.SafeRecordedError(j.Error)}
}

// Legacy rows can contain duplicate attempts and inaccurate amounts. They
// remain outside the new partial unique index and must never be auto-resigned.
// Failed jobs with hashes stay reserved but are excluded from automatic resume
// until an operator explicitly reconciles them.
const unfinishedPredicate = `status NOT IN ('swept','failed') AND job_version = 1
	OR job_version = 0 AND status <> 'swept' AND
	(status IN ('manual_review','gas_sent') OR gas_tx_hash <> '' OR sweep_tx_hash <> '')`

const reservedPredicate = `status NOT IN ('swept','failed') AND job_version = 1
	OR job_version = 1 AND status = 'failed' AND (gas_tx_hash <> '' OR sweep_tx_hash <> '')
	   AND COALESCE(error,'') NOT LIKE 'stale pending released:%'
	   AND COALESCE(error,'') NOT LIKE 'swept rollback released:%'
	OR job_version = 0 AND status <> 'swept' AND
	(status IN ('manual_review','gas_sent') OR gas_tx_hash <> '' OR sweep_tx_hash <> '')`

const jobColumns = `id, chain, from_address, to_address, token, raw_amount,
	token_decimals, derivation_index, status, error, job_version, revision,
	confirmations_required, gas_payer, gas_amount, gas_nonce, gas_raw_tx,
	gas_tx_hash, gas_confirmed, sweep_nonce, sweep_raw_tx, sweep_tx_hash`

func (e *Executor) loadUnfinished(ctx context.Context) ([]*sweepJob, error) {
	rows, err := e.queries().QueryContext(ctx, `SELECT `+jobColumns+` FROM sweep_records
		WHERE (`+unfinishedPredicate+`) ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var jobs []*sweepJob
	for rows.Next() {
		j := &sweepJob{}
		var raw string
		if err := rows.Scan(&j.ID, &j.Chain, &j.Address, &j.Destination, &j.Token, &raw,
			&j.Decimals, &j.DerivationIndex, &j.Status, &j.Error, &j.Version, &j.Revision,
			&j.Confirmations, &j.GasPayer, &j.GasAmount, &j.GasNonce, &j.GasRaw,
			&j.GasHash, &j.GasConfirmed, &j.SweepNonce, &j.SweepRaw, &j.SweepHash); err != nil {
			return nil, err
		}
		if j.Version == 1 {
			var ok bool
			j.RawAmount, ok = new(big.Int).SetString(raw, 10)
			if !ok || j.RawAmount.Sign() <= 0 {
				return nil, fmt.Errorf("invalid immutable amount for sweep job %d", j.ID)
			}
		}
		j.preFundGas = strings.HasPrefix(strings.TrimSpace(j.Error), preFundGasPrefix)
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (e *Executor) createJob(ctx context.Context, entry PlanEntry) (*sweepJob, error) {
	return e.createJobWithDestination(ctx, entry, e.destinationForChain(entry.Chain))
}

func (e *Executor) createJobWithDestination(ctx context.Context, entry PlanEntry, destination string) (*sweepJob, error) {
	j := &sweepJob{PlanEntry: entry, Version: 1, Destination: destination,
		Status: "planned", Confirmations: e.config.Confirmations[entry.Chain]}
	// The lock covers planning and this reservation. The unique index is a
	// second guard; legacy blockers are checked explicitly (no dedup of old rows).
	var err error
	if isSolanaChain(entry.Chain) {
		err = e.queries().QueryRowContext(ctx, `INSERT INTO sweep_records
			(chain, from_address, to_address, token, amount, raw_amount, token_decimals,
			 derivation_index, status, job_version, confirmations_required)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8,'planned',1,$9
			WHERE NOT EXISTS (SELECT 1 FROM sweep_records WHERE chain=$1
			 AND from_address=$2 AND (`+reservedPredicate+`)) RETURNING id`,
			entry.Chain, entry.Address, j.Destination, entry.Token, amountString(entry.RawAmount, entry.Decimals),
			entry.RawAmount.String(), entry.Decimals, int64(entry.DerivationIndex),
			strconv.FormatUint(j.Confirmations, 10)).Scan(&j.ID)
	} else {
		err = e.queries().QueryRowContext(ctx, `INSERT INTO sweep_records
			(chain, from_address, to_address, token, amount, raw_amount, token_decimals,
			 derivation_index, status, job_version, confirmations_required)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8,'planned',1,$9
			WHERE NOT EXISTS (SELECT 1 FROM sweep_records WHERE chain=$1
			 AND lower(from_address)=lower($2) AND (`+reservedPredicate+`)) RETURNING id`,
			entry.Chain, entry.Address, j.Destination, entry.Token, amountString(entry.RawAmount, entry.Decimals),
			entry.RawAmount.String(), entry.Decimals, int64(entry.DerivationIndex),
			strconv.FormatUint(j.Confirmations, 10)).Scan(&j.ID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		// The guard matched: another job still reserves this address. Returning
		// a persistence error here made Run treat back-pressure as a broken
		// database, so a handful of reserved addresses aborted the whole run.
		return nil, fmt.Errorf("%w (chain %s)", errAddressReserved, entry.Chain)
	}
	if err != nil {
		return nil, &persistenceError{err}
	}
	return j, nil
}

// createPreFundJob inserts a planned row with preFundGasPrefix already
// persisted in the durable error column so a crash or failed first gas write
// can never leave an ordinary planned row that bypasses GlobalThreshold.
func (e *Executor) createPreFundJob(ctx context.Context, entry PlanEntry) (*sweepJob, error) {
	initialErr := preFundGasPrefix + reasonGasBroadcastUnconfirmed
	j := &sweepJob{
		PlanEntry:     entry,
		Version:       1,
		Destination:   e.config.HotWalletEVM,
		Status:        "planned",
		Error:         initialErr,
		Confirmations: e.config.Confirmations[entry.Chain],
		preFundGas:    true,
	}
	err := e.queries().QueryRowContext(ctx, `INSERT INTO sweep_records
		(chain, from_address, to_address, token, amount, raw_amount, token_decimals,
		 derivation_index, status, error, job_version, confirmations_required)
		SELECT $1,$2,$3,$4,$5,$6,$7,$8,'planned',$9,1,$10
		WHERE NOT EXISTS (SELECT 1 FROM sweep_records WHERE chain=$1
		 AND lower(from_address)=lower($2) AND (`+reservedPredicate+`)) RETURNING id`,
		entry.Chain, entry.Address, j.Destination, entry.Token, amountString(entry.RawAmount, entry.Decimals),
		entry.RawAmount.String(), entry.Decimals, int64(entry.DerivationIndex), initialErr,
		strconv.FormatUint(j.Confirmations, 10)).Scan(&j.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w (chain %s)", errAddressReserved, entry.Chain)
	}
	if err != nil {
		return nil, &persistenceError{err}
	}
	return j, nil
}

// Every state change checks its revision, including the final ledger write.
// Amount refreshes have a separate CAS that refuses an existing token signature.
func (e *Executor) saveJob(ctx context.Context, j *sweepJob) error {
	j.Error = rpc.SafeRecordedError(j.Error)
	result, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET
		status=$2, error=$3, confirmations_required=$4, gas_payer=$5, gas_amount=$6,
		gas_nonce=$7, gas_raw_tx=$8, gas_tx_hash=$9, gas_confirmed=$10,
		sweep_nonce=$11, sweep_raw_tx=$12, sweep_tx_hash=$13,
		revision=revision+1, updated_at=NOW() WHERE id=$1 AND job_version=1 AND revision=$14`,
		j.ID, j.Status, j.Error, strconv.FormatUint(j.Confirmations, 10), j.GasPayer, j.GasAmount,
		j.GasNonce, j.GasRaw, j.GasHash, j.GasConfirmed, j.SweepNonce, j.SweepRaw, j.SweepHash, j.Revision)
	if err == nil {
		var n int64
		n, err = result.RowsAffected()
		if err == nil && n != 1 {
			err = fmt.Errorf("job %d revision conflict or missing record", j.ID)
		}
	}
	if err != nil {
		return &persistenceError{err}
	}
	j.Revision++
	return nil
}

func (e *Executor) addressBusy(ctx context.Context, j *sweepJob) (bool, error) {
	var busy bool
	var err error
	if isSolanaChain(j.Chain) {
		err = e.queries().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sweep_records
			WHERE chain=$1 AND from_address=$2 AND id<>$3
			AND (`+reservedPredicate+`) AND
			(gas_tx_hash<>'' OR sweep_tx_hash<>'' OR status='manual_review'))`, j.Chain, j.Address, j.ID).Scan(&busy)
	} else {
		err = e.queries().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sweep_records
			WHERE chain=$1 AND lower(from_address)=lower($2) AND id<>$3
			AND (`+reservedPredicate+`) AND
			(gas_tx_hash<>'' OR sweep_tx_hash<>'' OR status='manual_review'))`, j.Chain, j.Address, j.ID).Scan(&busy)
	}
	return busy, err
}

// gasPayerBusy reports whether another job on this chain is holding an
// unconfirmed gas top-up from the same payer.
//
// It must NOT use reservedPredicate. That predicate also matches
// `manual_review`, and a reverted gas top-up is parked there with
// gas_confirmed=false forever (settle marks a reverted gas transaction
// manual_review and never confirms it). Including it meant one reverted top-up
// blocked every later gas top-up on the chain permanently — which is exactly
// how Plasma reached a 0% sweep rate: a single bad top-up, then nothing.
//
// Only a gas transaction that is still expected to confirm should hold the
// payer. manual_review and failed rows are waiting for a human, not for the
// chain, so they must not serialize anything.
func (e *Executor) gasPayerBusy(ctx context.Context, j *sweepJob, payer string) (bool, error) {
	var busy bool
	err := e.queries().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sweep_records
		WHERE chain=$1 AND id<>$2
		AND status NOT IN ('swept','failed','manual_review')
		AND gas_tx_hash<>'' AND NOT gas_confirmed
		AND (gas_payer='' OR lower(gas_payer)=lower($3)))`, j.Chain, j.ID, payer).Scan(&busy)
	return busy, err
}
