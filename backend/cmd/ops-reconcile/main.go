// Command ops-reconcile codifies two idempotent, auditable production
// operations workflows against PostgreSQL (with optional targeted Redis cache
// synchronization):
//
//  1. reprice-refund — Recompute historical pure balance-billed usage_logs in
//     half-open [since, until) from an erroneous rate_multiplier to the target
//     rate, refund affected users with idempotent redeem_codes ledger rows
//     using 8-decimal per-row quantized debits, decrement quota_used (and
//     recover quota_exhausted keys), and optionally collapse erroneous
//     group_rate_history hops.
//  2. merge-group — Migrate active API keys, smart-routing api_key_group_routes
//     (3-case deduplication), and user_allowed_groups from source to target
//     group, validate/enqueue auth cache invalidations, and optionally detach
//     account_groups and soft-delete the source group without touching accounts.
//
// Safety defaults:
//   - Defaults to --dry-run (executes the full workflow and reconciliation
//     inside BEGIN; ... ROLLBACK;).
//   - --apply commits ONLY if every reconciliation invariant equals zero.
//   - --rollback verifies post-run drift guards before restoring pre-run state.
//   - --sync-redis-only resumes pending post-commit Redis syncs idempotently
//     without re-running business SQL.
//   - Prefer passing DSN and Redis password via environment variables
//     (DATABASE_DSN / OPS_RECONCILE_DSN, REDIS_PASSWORD / OPS_RECONCILE_REDIS_PASSWORD)
//     rather than CLI argv.
package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/Wei-Shaw/sub2api/internal/opsreconcile"
)

type cliDeps struct {
	openDB    func(dsn string) (*sql.DB, error)
	openRedis func(addr, password string, db int, enableTLS bool) (redis.UniversalClient, error)
	getenv    func(string) string
}

func defaultDeps() cliDeps {
	return cliDeps{
		openDB: func(dsn string) (*sql.DB, error) {
			return sql.Open("postgres", dsn)
		},
		openRedis: func(addr, password string, db int, enableTLS bool) (redis.UniversalClient, error) {
			return redis.NewClient(buildRedisOptions(addr, password, db, enableTLS)), nil
		},
		getenv: os.Getenv,
	}
}

func buildRedisOptions(addr, password string, db int, enableTLS bool) *redis.Options {
	opts := &redis.Options{
		Addr:         addr,
		Password:     password,
		DB:           db,
		DialTimeout:  5 * time.Second,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 5 * time.Second,
	}
	if enableTLS {
		opts.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: extractRedisHost(addr),
		}
	}
	return opts
}

func extractRedisHost(addr string) string {
	trimmed := strings.TrimSpace(addr)
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		return host
	}
	return strings.Trim(trimmed, "[]")
}

func isLoopbackRedisAddr(addr string) bool {
	host := strings.ToLower(strings.TrimSpace(extractRedisHost(addr)))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateRedisTransportSecurity(addr, password string, enableTLS, allowPlaintext bool) error {
	if strings.TrimSpace(addr) == "" || password == "" || enableTLS || allowPlaintext {
		return nil
	}
	if isLoopbackRedisAddr(addr) {
		return nil
	}
	return fmt.Errorf("refusing to send Redis credentials in plaintext to non-loopback address %q; pass --redis-tls (or REDIS_TLS=true) or explicitly opt in with --redis-allow-plaintext", strings.TrimSpace(addr))
}

func main() {
	if err := runCLI(context.Background(), os.Args[1:], defaultDeps(), os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "ops-reconcile:", err)
		os.Exit(1)
	}
}

func runCLI(ctx context.Context, args []string, deps cliDeps, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("subcommand required: reprice-refund or merge-group")
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUsage(stdout)
		return nil
	case "reprice-refund":
		return runRepriceRefundCmd(ctx, args[1:], deps, stdout, stderr)
	case "merge-group":
		return runMergeGroupCmd(ctx, args[1:], deps, stdout, stderr)
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown subcommand %q (expected reprice-refund or merge-group)", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: ops-reconcile <subcommand> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  reprice-refund   Recompute historical balance-billed usage_logs and refund users")
	fmt.Fprintln(w, "  merge-group      Merge API keys, multi-group routes, and allowed groups into a target group")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Run 'ops-reconcile <subcommand> --help' for subcommand flags.")
}

type commonFlags struct {
	dsn                 string
	schema              string
	redisAddr           string
	redisPassword       string
	redisDB             int
	redisTLS            bool
	redisAllowPlaintext bool
	runID               string
	dryRun              bool
	apply               bool
	rollback            bool
	syncRedisOnly       bool
	lockTimeout         time.Duration
	statementTimeout    time.Duration
	jsonOutput          bool
}

func bindCommonFlags(fs *flag.FlagSet, cf *commonFlags) {
	fs.StringVar(&cf.dsn, "dsn", "", "PostgreSQL DSN (env: OPS_RECONCILE_DSN, DATABASE_DSN)")
	fs.StringVar(&cf.schema, "schema", opsreconcile.DefaultSchema, "PostgreSQL schema to pin all tables to (env: OPS_RECONCILE_SCHEMA)")
	fs.StringVar(&cf.redisAddr, "redis-addr", "", "optional Redis host:port for targeted cache refresh (env: OPS_RECONCILE_REDIS_ADDR, REDIS_ADDR)")
	fs.StringVar(&cf.redisPassword, "redis-password", "", "optional Redis password (env: OPS_RECONCILE_REDIS_PASSWORD, REDIS_PASSWORD)")
	fs.IntVar(&cf.redisDB, "redis-db", 0, "optional Redis DB index (env: OPS_RECONCILE_REDIS_DB, REDIS_DB)")
	fs.BoolVar(&cf.redisTLS, "redis-tls", false, "enable TLS (min TLS 1.2) for Redis connections (env: OPS_RECONCILE_REDIS_TLS, REDIS_TLS)")
	fs.BoolVar(&cf.redisAllowPlaintext, "redis-allow-plaintext", false, "explicitly allow plaintext credentials to a non-loopback Redis host")
	fs.StringVar(&cf.runID, "run-id", "", "required unique run identifier matching ^[a-z0-9_]{1,40}$")
	fs.BoolVar(&cf.dryRun, "dry-run", true, "execute inside BEGIN; ... ROLLBACK; with full reconciliation output (default)")
	fs.BoolVar(&cf.apply, "apply", false, "commit changes only if every reconciliation assertion passes")
	fs.BoolVar(&cf.rollback, "rollback", false, "restore pre-run state from backup tables for --run-id (with drift guards)")
	fs.BoolVar(&cf.syncRedisOnly, "sync-redis-only", false, "resume pending post-commit Redis sync for --run-id without re-running SQL")
	fs.DurationVar(&cf.lockTimeout, "lock-timeout", opsreconcile.DefaultLockTimeout, "PostgreSQL transaction-local lock_timeout")
	fs.DurationVar(&cf.statementTimeout, "statement-timeout", opsreconcile.DefaultStatementTimeout, "PostgreSQL transaction-local statement_timeout")
	fs.BoolVar(&cf.jsonOutput, "json", false, "emit report as formatted JSON")
}

func resolveCommonFlags(fs *flag.FlagSet, cf *commonFlags, getenv func(string) string) (opsreconcile.ExecutionMode, error) {
	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	mode, err := resolveExecutionMode(setFlags["dry-run"], cf.dryRun, cf.apply, cf.rollback, cf.syncRedisOnly)
	if err != nil {
		return "", err
	}

	if !setFlags["schema"] {
		if envSchema := firstNonEmptyEnv(getenv, "OPS_RECONCILE_SCHEMA"); envSchema != "" {
			cf.schema = envSchema
		}
	}

	if strings.TrimSpace(cf.dsn) == "" {
		cf.dsn = firstNonEmptyEnv(getenv, "OPS_RECONCILE_DSN", "DATABASE_DSN")
	}
	if strings.TrimSpace(cf.dsn) == "" {
		return "", errors.New("--dsn (or OPS_RECONCILE_DSN / DATABASE_DSN) is required")
	}

	if strings.TrimSpace(cf.redisAddr) == "" {
		cf.redisAddr = firstNonEmptyEnv(getenv, "OPS_RECONCILE_REDIS_ADDR", "REDIS_ADDR")
	}
	if !setFlags["redis-password"] && cf.redisPassword == "" {
		cf.redisPassword = firstNonEmptyEnvRaw(getenv, "OPS_RECONCILE_REDIS_PASSWORD", "REDIS_PASSWORD")
	}
	if !setFlags["redis-db"] {
		if raw := firstNonEmptyEnv(getenv, "OPS_RECONCILE_REDIS_DB", "REDIS_DB"); raw != "" {
			parsed, parseErr := strconv.Atoi(raw)
			if parseErr != nil || parsed < 0 {
				return "", fmt.Errorf("invalid REDIS_DB value %q", raw)
			}
			cf.redisDB = parsed
		}
	}
	if cf.redisDB < 0 {
		return "", errors.New("--redis-db must not be negative")
	}
	if !setFlags["redis-tls"] {
		if raw := firstNonEmptyEnv(getenv, "OPS_RECONCILE_REDIS_TLS", "REDIS_TLS"); raw != "" {
			parsed, parseErr := strconv.ParseBool(raw)
			if parseErr != nil {
				return "", fmt.Errorf("invalid REDIS_TLS value %q", raw)
			}
			cf.redisTLS = parsed
		}
	}
	if mode == opsreconcile.ModeSyncRedisOnly && strings.TrimSpace(cf.redisAddr) == "" {
		return "", errors.New("--sync-redis-only requires --redis-addr (or OPS_RECONCILE_REDIS_ADDR / REDIS_ADDR)")
	}
	if mode != opsreconcile.ModeDryRun {
		if err := validateRedisTransportSecurity(cf.redisAddr, cf.redisPassword, cf.redisTLS, cf.redisAllowPlaintext); err != nil {
			return "", err
		}
	}
	return mode, nil
}

func resolveExecutionMode(dryRunSet, dryRun, apply, rollback, syncRedisOnly bool) (opsreconcile.ExecutionMode, error) {
	activeModes := 0
	if apply {
		activeModes++
	}
	if rollback {
		activeModes++
	}
	if syncRedisOnly {
		activeModes++
	}
	if activeModes > 1 {
		return "", errors.New("--apply, --rollback, and --sync-redis-only are mutually exclusive")
	}
	if dryRunSet && dryRun && activeModes > 0 {
		return "", errors.New("--dry-run cannot be combined with --apply, --rollback, or --sync-redis-only")
	}
	if dryRunSet && !dryRun && activeModes == 0 {
		return "", errors.New("specify --apply, --rollback, or --sync-redis-only when --dry-run=false")
	}
	switch {
	case apply:
		return opsreconcile.ModeApply, nil
	case rollback:
		return opsreconcile.ModeRollback, nil
	case syncRedisOnly:
		return opsreconcile.ModeSyncRedisOnly, nil
	default:
		return opsreconcile.ModeDryRun, nil
	}
}

func runRepriceRefundCmd(ctx context.Context, args []string, deps cliDeps, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("reprice-refund", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		cf               commonFlags
		groupID          int64
		fromRateRaw      string
		toRateRaw        string
		sinceRaw         string
		untilRaw         string
		cleanRateHistory bool
		note             string
	)
	bindCommonFlags(fs, &cf)
	fs.Int64Var(&groupID, "group-id", 0, "target group ID")
	fs.StringVar(&fromRateRaw, "from-rate", "", "erroneous historical rate_multiplier (<=4 decimals, e.g. 2.0)")
	fs.StringVar(&toRateRaw, "to-rate", "", "target corrected rate_multiplier (<=4 decimals, e.g. 1.0)")
	fs.StringVar(&sinceRaw, "since", "", "inclusive start timestamp in RFC3339 for half-open [since, until)")
	fs.StringVar(&untilRaw, "until", "", "exclusive end timestamp in RFC3339 for half-open [since, until)")
	fs.BoolVar(&cleanRateHistory, "clean-rate-history", false, "collapse erroneous prev -> from_rate -> to_rate hops in group_rate_history")
	fs.StringVar(&note, "note", "", "optional user-visible note stored on redeem_codes rows")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}

	mode, err := resolveCommonFlags(fs, &cf, deps.getenv)
	if err != nil {
		return err
	}

	opts := opsreconcile.RepriceRefundOptions{
		RunID:            strings.TrimSpace(cf.runID),
		Schema:           strings.TrimSpace(cf.schema),
		GroupID:          groupID,
		Mode:             mode,
		CleanRateHistory: cleanRateHistory,
		Note:             note,
		LockTimeout:      cf.lockTimeout,
		StatementTimeout: cf.statementTimeout,
	}

	if mode != opsreconcile.ModeRollback && mode != opsreconcile.ModeSyncRedisOnly {
		if strings.TrimSpace(fromRateRaw) == "" || strings.TrimSpace(toRateRaw) == "" {
			return errors.New("--from-rate and --to-rate are required")
		}
		if opts.FromRate, err = decimal.NewFromString(strings.TrimSpace(fromRateRaw)); err != nil {
			return fmt.Errorf("invalid --from-rate %q: %w", fromRateRaw, err)
		}
		if opts.ToRate, err = decimal.NewFromString(strings.TrimSpace(toRateRaw)); err != nil {
			return fmt.Errorf("invalid --to-rate %q: %w", toRateRaw, err)
		}
		if strings.TrimSpace(sinceRaw) == "" || strings.TrimSpace(untilRaw) == "" {
			return errors.New("--since and --until (RFC3339) are required")
		}
		if opts.Since, err = time.Parse(time.RFC3339, strings.TrimSpace(sinceRaw)); err != nil {
			return fmt.Errorf("invalid --since %q: %w", sinceRaw, err)
		}
		if opts.Until, err = time.Parse(time.RFC3339, strings.TrimSpace(untilRaw)); err != nil {
			return fmt.Errorf("invalid --until %q: %w", untilRaw, err)
		}
	}

	if err := opts.Validate(); err != nil {
		return err
	}

	db, err := deps.openDB(cf.dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = db.Close() }()

	var redisSync *opsreconcile.RedisCacheSyncer
	if strings.TrimSpace(cf.redisAddr) != "" && mode != opsreconcile.ModeDryRun {
		rdb, err := deps.openRedis(strings.TrimSpace(cf.redisAddr), cf.redisPassword, cf.redisDB, cf.redisTLS)
		if err != nil {
			return fmt.Errorf("open redis: %w", err)
		}
		defer func() { _ = rdb.Close() }()
		redisSync = opsreconcile.NewRedisCacheSyncer(rdb)
	}

	report, runErr := opsreconcile.RunRepriceRefund(ctx, db, redisSync, opts)
	if report != nil {
		if writeErr := writeReport(stdout, report, cf.jsonOutput, printRepriceRefundReport); writeErr != nil && runErr == nil {
			return writeErr
		}
	}
	return runErr
}

func runMergeGroupCmd(ctx context.Context, args []string, deps cliDeps, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("merge-group", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		cf                 commonFlags
		sourceGroupID      int64
		targetGroupID      int64
		allowCrossPlatform bool
		deleteSource       bool
	)
	bindCommonFlags(fs, &cf)
	fs.Int64Var(&sourceGroupID, "source-group-id", 0, "source group ID to migrate away from")
	fs.Int64Var(&targetGroupID, "target-group-id", 0, "target group ID to migrate into")
	fs.BoolVar(&allowCrossPlatform, "allow-cross-platform", false, "allow merging groups with different platforms")
	fs.BoolVar(&deleteSource, "delete-source", false, "detach account_groups and soft-delete composite_model_routes and source group after invariants pass")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}

	mode, err := resolveCommonFlags(fs, &cf, deps.getenv)
	if err != nil {
		return err
	}

	opts := opsreconcile.MergeGroupOptions{
		RunID:              strings.TrimSpace(cf.runID),
		Schema:             strings.TrimSpace(cf.schema),
		SourceGroupID:      sourceGroupID,
		TargetGroupID:      targetGroupID,
		Mode:               mode,
		AllowCrossPlatform: allowCrossPlatform,
		DeleteSource:       deleteSource,
		LockTimeout:        cf.lockTimeout,
		StatementTimeout:   cf.statementTimeout,
	}
	if err := opts.Validate(); err != nil {
		return err
	}

	db, err := deps.openDB(cf.dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = db.Close() }()

	var redisSync *opsreconcile.RedisCacheSyncer
	if strings.TrimSpace(cf.redisAddr) != "" && mode != opsreconcile.ModeDryRun {
		rdb, err := deps.openRedis(strings.TrimSpace(cf.redisAddr), cf.redisPassword, cf.redisDB, cf.redisTLS)
		if err != nil {
			return fmt.Errorf("open redis: %w", err)
		}
		defer func() { _ = rdb.Close() }()
		redisSync = opsreconcile.NewRedisCacheSyncer(rdb)
	}

	report, runErr := opsreconcile.RunMergeGroup(ctx, db, redisSync, opts)
	if report != nil {
		if writeErr := writeReport(stdout, report, cf.jsonOutput, printMergeGroupReport); writeErr != nil && runErr == nil {
			return writeErr
		}
	}
	return runErr
}

func writeReport[T any](w io.Writer, report T, asJSON bool, plain func(io.Writer, T)) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	plain(w, report)
	return nil
}

func printRepriceRefundReport(w io.Writer, r *opsreconcile.RepriceRefundReport) {
	fmt.Fprintf(w, "workflow=reprice-refund mode=%s schema=%s run_id=%s run_no=%d group_id=%d committed=%t no_op=%t redis_sync_pending=%t\n",
		r.Mode, r.Tables.Schema, r.RunID, r.RunNo, r.GroupID, r.Committed, r.NoOp, r.RedisSyncPending)
	if r.Mode == opsreconcile.ModeDryRun || r.Mode == opsreconcile.ModeApply {
		fmt.Fprintf(w, "preflight total=%d eligible=%d excluded_subscription=%d excluded_team=%d excluded_subsite_bonus=%d excluded_subsite_commission=%d excluded_non_positive=%d\n",
			r.Preflight.TotalMatchedRows,
			r.Preflight.EligibleRows,
			r.Preflight.ExcludedSubscriptionRows,
			r.Preflight.ExcludedTeamRows,
			r.Preflight.ExcludedSubsiteBonusRows,
			r.Preflight.ExcludedSubsiteCommissionHit,
			r.Preflight.ExcludedNonPositiveRefund,
		)
	}
	fmt.Fprintf(w, "changes usage_rows=%d users=%d total_refund_usd=%s redeem_issued=%d redeem_deleted=%d api_keys_quota=%d reactivated=%d reexhausted=%d\n",
		r.UsageRowsUpdated,
		r.UsersRefunded,
		r.TotalRefundUSD.StringFixed(opsreconcile.BalancePrecision),
		r.RedeemCodesIssued,
		r.RedeemCodesDeleted,
		r.APIKeysUpdated,
		r.APIKeysReactivated,
		r.APIKeysReexhausted,
	)
	if r.RateHistory.MatchedHops > 0 || r.RateHistoryRestored > 0 {
		fmt.Fprintf(w, "rate_history matched_hops=%d collapsed=%d deleted_pairs=%d restored=%d\n",
			r.RateHistory.MatchedHops, r.RateHistory.Collapsed, r.RateHistory.DeletedPairs, r.RateHistoryRestored)
	}
	if r.Reconciliation != nil {
		fmt.Fprintf(w, "reconciliation passed=%t max_balance_drift=%s users_missing_redeem=%d remaining_from_rate_rows=%d quota_drift=%s\n",
			r.Reconciliation.Passed(),
			r.Reconciliation.MaxBalanceDrift.String(),
			r.Reconciliation.UsersMissingRedeem,
			r.Reconciliation.RemainingFromRateRows,
			r.Reconciliation.QuotaDrift.String(),
		)
	}
	if r.Redis.Enabled {
		fmt.Fprintf(w, "redis balance_adj=%d balance_done=%d balance_miss=%d quota_del=%d auth_pub=%d auth_del=%d\n",
			r.Redis.BalanceKeysAdjusted,
			r.Redis.BalanceKeysAlreadyDone,
			r.Redis.BalanceKeysMissing,
			r.Redis.QuotaKeysDeleted,
			r.Redis.AuthInvalidationsSent,
			r.Redis.AuthCacheEntriesDeleted,
		)
	}
}

func printMergeGroupReport(w io.Writer, r *opsreconcile.MergeGroupReport) {
	fmt.Fprintf(w, "workflow=merge-group mode=%s schema=%s run_id=%s source=%d(%s) target=%d(%s) delete_source=%t committed=%t already_applied=%t no_op=%t redis_sync_pending=%t\n",
		r.Mode, r.Tables.Schema, r.RunID, r.SourceGroupID, r.SourcePlatform, r.TargetGroupID, r.TargetPlatform,
		r.DeleteSource, r.Committed, r.AlreadyApplied, r.NoOp, r.RedisSyncPending)
	fmt.Fprintf(w, "changes api_keys=%d routes_updated=%d routes_overlap_src_del=%d routes_overlap_tgt_del=%d routes_stale_del=%d routes_restored=%d allowed=%d outbox=%d\n",
		r.APIKeysMigrated,
		r.RouteStats.SourceUpdatedToTarget,
		r.RouteStats.OverlapSourceDeleted,
		r.RouteStats.OverlapTargetLaterDeleted,
		r.RouteStats.StaleDeletedKeyRoutesDeleted,
		r.RoutesRestored,
		r.AllowedMigrated,
		r.OutboxEnqueued,
	)
	if r.DeleteSource {
		fmt.Fprintf(w, "source_group soft_deleted=%t restored=%t account_groups_detached=%d account_groups_restored=%d composite_routes=%d\n",
			r.SourceGroupSoftDeleted, r.SourceGroupRestored,
			r.AccountGroupsDetached, r.AccountGroupsRestored, r.CompositeRoutesTouched)
	}
	if r.Reconciliation != nil {
		fmt.Fprintf(w, "reconciliation passed=%t rem_active_keys_src=%d rem_routes_src=%d dup_tgt_routes=%d route_keys_missing_tgt=%d other_routes_drift=%d rem_allowed_src=%d active_accounts_drift=%d\n",
			r.Reconciliation.AllPassed(),
			r.Reconciliation.RemActiveKeysSrc,
			r.Reconciliation.RemRoutesSrc,
			r.Reconciliation.DuplicateTgtRoutes,
			r.Reconciliation.RouteKeysMissingTgt,
			r.Reconciliation.OtherRoutesDrift,
			r.Reconciliation.RemAllowedSrc,
			r.Reconciliation.ActiveAccountsDrift,
		)
	}
	if r.Redis.Enabled {
		fmt.Fprintf(w, "redis auth_del=%d auth_pub=%d\n", r.Redis.AuthCacheEntriesDeleted, r.Redis.AuthInvalidationsSent)
	}
}

func firstNonEmptyEnv(getenv func(string) string, names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return v
		}
	}
	return ""
}

// firstNonEmptyEnvRaw returns the first non-empty environment variable without
// trimming whitespace (preserves exact bytes for passwords/secrets).
func firstNonEmptyEnvRaw(getenv func(string) string, names ...string) string {
	for _, name := range names {
		if v := getenv(name); v != "" {
			return v
		}
	}
	return ""
}
