package cryptopay

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

const testSecurityInvalidatedAt = "2026-11-20T19:51:46Z"

// expectSecurityPauseOnce queues the claim + conditional disable + commit that
// a single lock episode applies exactly once.
func expectSecurityPauseOnce(mock sqlmock.Sqlmock, episode string) {
	mock.ExpectBegin()
	mock.ExpectQuery("INSERT INTO settings").
		WithArgs(SettingKeySecurityPauseMarker, episode).
		WillReturnRows(sqlmock.NewRows([]string{"claimed"}).AddRow(1))
	mock.ExpectExec("UPDATE settings SET value=jsonb_set").
		WithArgs(SettingKeyCryptoConfig).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

func TestSecurityPauseDoesNotWaitOnReloadAndPreservesOtherConfig(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	svc := &Service{db: db, wallet: wallet.New(db), config: CryptoConfig{Enabled: true, Chains: []string{"base"}, SweepAuto: true}}
	// The scanner can discover an incident while reload holds this mutex
	// waiting for it. Pausing/notifying must never reacquire that mutex.
	expectSecurityPauseOnce(mock, "unauthorized_token_outflow")
	svc.mu.Lock()
	done := make(chan error, 1)
	go func() {
		done <- svc.handleSecurityIncident(context.Background(), wallet.SecurityStatus{Enabled: true, Initialized: true, Locked: true, DepositsPaused: true, Reason: "unauthorized_token_outflow"})
	}()
	select {
	case err := <-done:
		svc.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		svc.mu.Unlock()
		t.Fatal("security pause deadlocked with configuration reload")
	}
	cfg := svc.Config()
	if cfg.Enabled || !cfg.SweepAuto || len(cfg.Chains) != 1 || cfg.Chains[0] != "base" {
		t.Fatal("pause altered unrelated settings", cfg)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFailedPersistentChannelPauseStillStopsLocalActivity(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	svc := &Service{db: db, wallet: wallet.New(db), config: CryptoConfig{Enabled: true}}
	mock.ExpectBegin()
	mock.ExpectQuery("INSERT INTO settings").WillReturnError(errors.New("database offline"))
	if err := svc.handleSecurityIncident(t.Context(), wallet.SecurityStatus{Locked: true}); err == nil {
		t.Fatal("persistence failure hidden")
	}
	if !svc.securityPaused.Load() || svc.Config().Enabled {
		t.Fatal("write failure reopened local payment gate")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// The security monitor observes a persistent lock every tick. The channel has
// to be paused once per incident, not on every observation: otherwise an
// operator's explicit re-enable is silently reverted seconds later.
func TestSecurityPauseIsAppliedOncePerIncident(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	svc := &Service{db: db, wallet: wallet.New(db), config: CryptoConfig{Enabled: true}}
	status := wallet.SecurityStatus{Enabled: true, Initialized: true, Locked: true, DepositsPaused: true, Reason: "deposit_address_changed", LockedAt: testSecurityInvalidatedAt}

	expectSecurityPauseOnce(mock, testSecurityInvalidatedAt)
	require.NoError(t, svc.handleSecurityIncident(t.Context(), status))

	// An operator re-enables the channel; the same incident must not rewrite it.
	mock.ExpectBegin()
	mock.ExpectQuery("INSERT INTO settings").
		WithArgs(SettingKeySecurityPauseMarker, testSecurityInvalidatedAt).
		WillReturnRows(sqlmock.NewRows([]string{"claimed"}))
	mock.ExpectCommit()
	require.NoError(t, svc.handleSecurityIncident(t.Context(), status), "a repeated observation must not fail the guard")
	require.NoError(t, mock.ExpectationsWereMet(), "re-enable survived the repeated guard tick without another write")

	// A genuinely new incident pauses the channel again.
	next := wallet.SecurityStatus{Enabled: true, Locked: true, Reason: "unauthorized_token_outflow", LockedAt: "2026-11-21T01:02:03Z"}
	expectSecurityPauseOnce(mock, next.LockedAt)
	require.NoError(t, svc.handleSecurityIncident(t.Context(), next))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSecurityLockEpisodeFallsBackToReason(t *testing.T) {
	if got := securityLockEpisode(wallet.SecurityStatus{Locked: true, LockedAt: " 2026-11-20T19:51:46Z "}); got != "2026-11-20T19:51:46Z" {
		t.Fatalf("episode = %q, want the trimmed lock time", got)
	}
	if got := securityLockEpisode(wallet.SecurityStatus{Locked: true, Reason: "vault_unavailable"}); got != "vault_unavailable" {
		t.Fatalf("episode = %q, want the reason when LockedAt is empty", got)
	}
	if got := securityLockEpisode(wallet.SecurityStatus{Locked: true}); got != "locked" {
		t.Fatalf("episode = %q, want the stable fallback", got)
	}
}

func TestIdleGuardTargetChainsExcludesUnusedRemovedChainsAndKeepsExposedOrConfigured(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	svc := &Service{db: db}
	cfg := CryptoConfig{
		Enabled: false,
		Chains:  []string{ChainBSC, ChainEthereum, ChainPolygon, ChainPlasma, ChainSolana},
		RPC: map[string]string{
			ChainBase:     "https://base.example.test",
			ChainArbitrum: "https://arb.example.test",
		},
	}

	// arbitrum has no pending/unresolved/unswept/ignored exposure -> excluded and cached.
	mock.ExpectQuery("status IN \\('ignored', 'dead_letter'\\)").WithArgs(ChainArbitrum).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	// base has residual exposure (e.g. funded ignored/dead_letter deposit) -> kept under idle guard protection.
	mock.ExpectQuery("status IN \\('ignored', 'dead_letter'\\)").WithArgs(ChainBase).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	got := svc.idleGuardTargetChains(t.Context(), cfg)
	require.Equal(t, []string{ChainBSC, ChainEthereum, ChainPolygon, ChainPlasma, ChainBase}, got)

	// Cached results prevent repeating the DB query within idleGuardExposureCacheTTL.
	got2 := svc.idleGuardTargetChains(t.Context(), cfg)
	require.Equal(t, got, got2)

	// DB error on xlayer fails safe to keeping idle guard active without caching the error.
	cfg.RPC[ChainXLayer] = "https://xlayer.example.test"
	mock.ExpectQuery("SELECT EXISTS").WithArgs(ChainXLayer).WillReturnError(errors.New("db hiccup"))
	got3 := svc.idleGuardTargetChains(t.Context(), cfg)
	require.Equal(t, []string{ChainBSC, ChainEthereum, ChainPolygon, ChainPlasma, ChainBase, ChainXLayer}, got3)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestIdleGuardPoolCachePruneExceptAndSharedNativeReporter(t *testing.T) {
	var cache idleGuardPoolCache
	basePool := cache.poolFor(ChainBase, "https://base.example.test", 8453, nil)
	arbPool := cache.poolFor(ChainArbitrum, "https://arb.example.test", 42161, nil)
	require.NotNil(t, basePool)
	require.NotNil(t, arbPool)

	cache.pruneExcept(map[string]bool{ChainBase: true})
	require.Same(t, basePool, cache.poolFor(ChainBase, "https://base.example.test", 8453, nil))
	require.NotSame(t, arbPool, cache.poolFor(ChainArbitrum, "https://arb.example.test", 42161, nil))

	r1 := cache.nativeReportFunc()
	r2 := cache.nativeReportFunc()
	require.NotNil(t, r1)
	logs := captureLogs(t)
	r1("ethereum", errors.New("boom"))
	r2("ethereum", errors.New("boom"))
	require.Equal(t, 1, strings.Count(logs.String(), "native txlist scan incomplete"))
}

func TestIdleGuardKeepsSharedChainsGuardedWhenHDDisabled(t *testing.T) {
	cfg := CryptoConfig{
		Enabled: false,
		Chains:  []string{ChainBSC},
		SharedAddress: &CryptoSharedAddressConfig{
			Enabled: true,
			Chains: map[string]CryptoSharedChainConfig{
				ChainPolygon: {
					Enabled:        true,
					ReceiveAddress: "0x1111111111111111111111111111111111111111",
					Tokens:         []string{"usdt"},
				},
			},
		},
	}
	// Non-nil worker exists for shared-address orders without SetSecurityGuards when Enabled=false.
	svc := &Service{config: cfg, worker: &scanner.Worker{}}
	active := svc.activeGuardChains()
	require.Empty(t, active, "shared-only worker without HD security guards must not suppress idle guard")

	targets := svc.idleGuardTargetChains(t.Context(), cfg)
	idleSet := make(map[string]bool, len(targets))
	for _, chain := range targets {
		if !active[chain] {
			idleSet[chain] = true
		}
	}
	require.True(t, idleSet[ChainBSC], "configured HD chain must stay guarded while disabled")
	require.True(t, idleSet[ChainPolygon], "enabled shared chain must stay guarded when HD is disabled")
	require.False(t, idleSet[ChainBase], "unused removed chain must stay excluded")
	require.False(t, idleSet[ChainArbitrum], "unused removed chain must stay excluded")

	// When HD is enabled, s.worker installs SetSecurityGuards for EffectiveScanChains().
	svc.config.Enabled = true
	activeEnabled := svc.activeGuardChains()
	require.True(t, activeEnabled[ChainBSC])
	require.True(t, activeEnabled[ChainPolygon])
	nativeActive := svc.activeNativeGuardChains()
	require.True(t, nativeActive[ChainBSC], "HD chain native poll is owned by the active poller")
	require.False(t, nativeActive[ChainPolygon], "shared-only chain has Native=false and must stay in idle native polling")
}

func TestHasResidualChainExposureIgnoresBelowMinDust(t *testing.T) {
	setupDB := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		for _, stmt := range []string{
			`CREATE TABLE deposit_transactions (chain TEXT, status TEXT, reason TEXT, to_address TEXT, token TEXT, amount NUMERIC)`,
			`CREATE TABLE sweep_records (chain TEXT, status TEXT, from_address TEXT, token TEXT, amount NUMERIC)`,
		} {
			_, err := db.Exec(stmt)
			require.NoError(t, err)
		}
		return db
	}

	cases := []struct {
		name   string
		status string
		reason any
		want   bool
	}{
		{"ignored below_min dust excluded", "ignored", ledger.ReasonBelowMin, false},
		{"ignored above_max kept", "ignored", ledger.ReasonAboveMax, true},
		{"ignored address_unassigned kept", "ignored", ledger.ReasonUnassigned, true},
		{"ignored null reason kept", "ignored", nil, true},
		{"dead_letter kept even with below_min reason", "dead_letter", ledger.ReasonBelowMin, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupDB(t)
			_, err := db.Exec(`INSERT INTO deposit_transactions(chain, status, reason, to_address, token, amount) VALUES ('base', ?, ?, '0xabc', 'usdt', 1)`,
				tc.status, tc.reason)
			require.NoError(t, err)
			svc := &Service{db: db}
			got := svc.hasResidualChainExposure(t.Context(), ChainBase, time.Now())
			require.Equal(t, tc.want, got)
		})
	}
}

func TestObserverServiceFailsClosedLocallyWithoutPoisoningPG(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")

	masterHex := strings.Repeat("66", 32)
	v3VaultRaw := "sub2api-wallet:v3:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x33}, 48))

	t.Run("non-worker observer applyConfigLocked and validateWalletAssignment never mutate PG on mismatch or unknown address_kind", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		w := wallet.New(db, masterHex)
		w.EnableSecurityMonitoring()
		w.SetSecurityObserverOnly(true)
		svc := &Service{db: db, wallet: w, config: CryptoConfig{Enabled: true}}

		unlockedEnvelope := testSignedSecurityEnvelope(t, masterHex, false, "")
		// Observer applyConfigLocked runs ObserveSecurityLock (plain read-only SELECTs, NO FOR UPDATE, NO writes)
		// and hits a forwarder derivation mismatch (missing pin / validator returns false).
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT value FROM settings WHERE key=\$1`).WithArgs("crypto.signer.vault").
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v3VaultRaw))
		mock.ExpectQuery(`SELECT value FROM settings WHERE key=\$1`).WithArgs(walletSecuritySettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(unlockedEnvelope))
		mock.ExpectQuery(`SELECT 'pool'.*UNION ALL SELECT 'assignment'`).
			WillReturnRows(sqlmock.NewRows([]string{"kind", "id", "user_id", "family", "index", "address", "address_kind", "forwarder_salt", "forwarder_hub", "forwarder_init_code_hash"}).
				AddRow("pool", int64(1), int64(0), "evm", int64(7), "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef", addresses.AddressKindCreate2Forwarder, "", "", ""))
		mock.ExpectRollback()

		cfg := DefaultCryptoConfig()
		cfg.Enabled = true
		err = svc.applyConfigLocked(t.Context(), cfg, "fp-observer-mismatch")
		require.ErrorIs(t, err, wallet.ErrSecurityLocked)
		require.False(t, svc.Config().Enabled, "observer must disable local HD serving on security guard failure")
		require.True(t, svc.securityPaused.Load())

		// Calling handleSecurityIncident directly on observer must also NOT write crypto.config.enabled=false or pause marker!
		require.NoError(t, svc.handleSecurityIncident(t.Context(), wallet.SecurityStatus{
			Enabled: true, Initialized: true, Locked: true, DepositsPaused: true, Reason: "deposit_pool_derivation_mismatch",
		}))

		// validateWalletAssignment with unknown future address_kind fails closed locally with zero DB writes.
		valErr := svc.validateWalletAssignment(t.Context(), addresses.Assignment{
			ID: 50, UserID: 10, Family: addresses.FamilyEVM, DerivationIndex: 5,
			Address: "0x1111111111111111111111111111111111111111", AddressKind: "future_kind_v2",
		})
		require.ErrorIs(t, valErr, wallet.ErrIncompatibleSecuritySchema)

		require.NoError(t, mock.ExpectationsWereMet(), "observer must NEVER write crypto.wallet.security.v1 or crypto.config.enabled")
	})

	t.Run("worker hitting unknown future address_kind fails closed locally without poisoning crypto.config.enabled", func(t *testing.T) {
		t.Setenv("CRYPTO_INSTANCE_ENABLED", "true")
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		w := wallet.New(db, masterHex)
		w.EnableSecurityMonitoring()
		svc := &Service{db: db, wallet: w, config: CryptoConfig{Enabled: true}}

		unlockedEnvelope := testSignedSecurityEnvelope(t, masterHex, false, "")
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT value FROM settings WHERE key.*FOR UPDATE`).WithArgs("crypto.signer.vault").
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v3VaultRaw))
		mock.ExpectQuery(`SELECT value FROM settings WHERE key.*FOR UPDATE`).WithArgs(walletSecuritySettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(unlockedEnvelope))
		mock.ExpectQuery(`SELECT 'pool'.*UNION ALL SELECT 'assignment'`).
			WillReturnRows(sqlmock.NewRows([]string{"kind", "id", "user_id", "family", "index", "address", "address_kind", "forwarder_salt", "forwarder_hub", "forwarder_init_code_hash"}).
				AddRow("pool", int64(2), int64(0), "evm", int64(9), "0x2222222222222222222222222222222222222222", "future_kind_v2", "", "", ""))
		mock.ExpectRollback()

		checkErr := svc.checkWalletSecurity(t.Context())
		require.ErrorIs(t, checkErr, wallet.ErrIncompatibleSecuritySchema)
		require.True(t, svc.securityPaused.Load())
		require.NoError(t, mock.ExpectationsWereMet(), "worker must NOT write persistIncident or crypto.config.enabled=false on unknown future address_kind")
	})
}

func TestV3SealedVaultPersistedSecurityLockBlocksWalletSecurityAndUserVerifyGate(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	masterHex := strings.Repeat("77", 32)
	v3VaultRaw := "sub2api-wallet:v3:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x44}, 48))
	lockedEnvelope := testSignedSecurityEnvelope(t, masterHex, true, "unauthorized_token_outflow")

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	w := wallet.New(db, masterHex)
	w.EnableSecurityMonitoring()
	svc := &Service{db: db, wallet: w, config: CryptoConfig{Enabled: true}}

	expectV3Prelude := func() {
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault").
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v3VaultRaw))
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault").
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v3VaultRaw))
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
			WillReturnRows(sqlmock.NewRows([]string{"value"}))
	}

	// 1) WalletSecurity (used by AdminUpdateConfig.walletSecurityLock) observes persisted lock on sealed v3 vault
	//    and caches its updated_at:xmin version.
	expectV3Prelude()
	mock.ExpectQuery(`SELECT value, COALESCE\(updated_at::text \|\| ':' \|\| xmin::text, ''\) FROM settings WHERE key = \$1`).
		WithArgs(walletSecuritySettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value", "ver"}).AddRow(lockedEnvelope, "2026-12-24 16:35:00+00:701"))

	sec, err := svc.WalletSecurity(t.Context())
	require.NoError(t, err)
	require.True(t, sec.Locked)
	require.Equal(t, "unauthorized_token_outflow", sec.Reason)

	// 2) userVerifySecurityGate reuses cached locked status via lightweight probe (ZERO TOAST read) and blocks!
	expectV3Prelude()
	mock.ExpectQuery(`SELECT COALESCE\(updated_at::text \|\| ':' \|\| xmin::text, ''\) FROM settings WHERE key = \$1`).
		WithArgs(walletSecuritySettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"ver"}).AddRow("2026-12-24 16:35:00+00:701"))

	require.ErrorIs(t, svc.userVerifySecurityGate(t.Context()), ErrUserTxVerifySecurityLocked)

	// 3) Even when crypto.signer.vault row is missing/deleted, persisted locked crypto.wallet.security.v1 STILL blocks!
	db2, mock2, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db2.Close() }()
	w2 := wallet.New(db2, masterHex)
	w2.EnableSecurityMonitoring()
	svc2 := &Service{db: db2, wallet: w2, config: CryptoConfig{Enabled: true}}

	mock2.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault").
		WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock2.ExpectQuery(`SELECT value, COALESCE\(updated_at::text \|\| ':' \|\| xmin::text, ''\) FROM settings WHERE key = \$1`).
		WithArgs(walletSecuritySettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value", "ver"}).AddRow(lockedEnvelope, "2026-12-24 16:35:00+00:702"))
	require.ErrorIs(t, svc2.userVerifySecurityGate(t.Context()), ErrUserTxVerifySecurityLocked)

	mock2.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault").
		WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock2.ExpectQuery(`SELECT COALESCE\(updated_at::text \|\| ':' \|\| xmin::text, ''\) FROM settings WHERE key = \$1`).
		WithArgs(walletSecuritySettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"ver"}).AddRow("2026-12-24 16:35:00+00:702"))
	require.ErrorIs(t, svc2.depositConfirmGate(t.Context()), ErrDepositConfirmSecurityLocked)

	require.NoError(t, mock.ExpectationsWereMet())
	require.NoError(t, mock2.ExpectationsWereMet())
}
