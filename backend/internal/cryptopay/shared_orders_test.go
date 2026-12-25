package cryptopay

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type fakeSharedCreditor struct {
	mu    sync.Mutex
	calls []ledger.CreditRequest
	err   error
}

func (f *fakeSharedCreditor) CreditDeposit(_ context.Context, req ledger.CreditRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)
	return f.err
}

var (
	testSettlementCols = []string{
		"id", "order_no", "user_id", "chain", "token_symbol", "token_contract", "token_decimals",
		"receive_address", "payable_amount", "payable_raw_units",
		"credit_rate", "credit_base_rate", "credit_bonus_percent",
		"credit_rate_source", "credit_rate_at", "expected_credit", "status",
		"tx_hash", "log_index", "required_confirmations", "expires_at", "created_at",
	}
	testDTOWithEmailAndNowCols = []string{
		"id", "order_no", "user_id", "chain", "token_symbol", "token_contract",
		"receive_address", "base_amount", "payable_amount",
		"credit_rate", "credit_base_rate", "credit_bonus_percent",
		"credit_rate_source", "expected_credit", "status",
		"tx_hash", "log_index", "from_address", "block_number",
		"confirmations", "required_confirmations", "manual_confirm_note",
		"expires_at", "paid_at", "cancelled_at", "created_at", "email", "now",
	}
)

func makeSharedTestCfg(t *testing.T, receiveAddr string) CryptoConfig {
	t.Helper()
	cfg := DefaultCryptoConfig()
	cfg.Enabled = false
	cfg.RPC[ChainBSC] = "https://bsc-dataseed.binance.org"
	cfg.CreditMultiplier = 6.7
	sa := DefaultSharedAddressConfig()
	sa.Enabled = true
	sa.UserCooldownSeconds = 60
	sa.Chains = map[string]CryptoSharedChainConfig{
		ChainBSC: {Enabled: true, ReceiveAddress: receiveAddr, Tokens: []string{"USDT"}},
	}
	cfg.SharedAddress = &sa
	out, err := NormalizeConfig(cfg)
	require.NoError(t, err)
	return out
}

func TestNormalizeSharedAddressConfigValidationAndDefaults(t *testing.T) {
	cfg, err := NormalizeConfig(DefaultCryptoConfig())
	require.NoError(t, err)
	require.Nil(t, cfg.SharedAddress)
	require.False(t, cfg.SharedAddressEnabled())

	// Valid multi-chain normalization + backfills confirmations & scan_range.
	cfg = DefaultCryptoConfig()
	cfg.Enabled = false
	cfg.Confirmations = map[string]int{ChainBSC: 3}
	cfg.ScanRange = map[string]int{ChainBSC: 2000}
	cfg.RPC[ChainBase] = "https://mainnet.base.org"
	cfg.RPC[ChainBSC] = "https://bsc-dataseed.binance.org"
	sa := DefaultSharedAddressConfig()
	sa.Enabled = true
	sa.UserCooldownSeconds = 0
	sa.Chains = map[string]CryptoSharedChainConfig{
		"BSC":  {Enabled: true, ReceiveAddress: "0xABCDEF1234567890ABCDEF1234567890ABCDEF12", Tokens: []string{"usdt", "USDC", "usdt"}},
		"base": {Enabled: true, ReceiveAddress: "0x1234567890abcdef1234567890abcdef12345678", Tokens: []string{"usdc"}},
	}
	cfg.SharedAddress = &sa
	out, err := NormalizeConfig(cfg)
	require.NoError(t, err)
	require.True(t, out.SharedAddressEnabled())
	require.Equal(t, 0, out.SharedAddress.UserCooldownSeconds)
	require.Equal(t, "0xabcdef1234567890abcdef1234567890abcdef12", out.SharedAddress.Chains[ChainBSC].ReceiveAddress)
	require.Equal(t, []string{"USDT", "USDC"}, out.SharedAddress.Chains[ChainBSC].Tokens)
	require.Equal(t, 5, out.Confirmations[ChainBase])

	invalidCases := []struct {
		name   string
		mutate func(*CryptoConfig)
	}{
		{"enabled with zero chains (L1.1)", func(c *CryptoConfig) { c.SharedAddress.Chains = map[string]CryptoSharedChainConfig{} }},
		{"zero address", func(c *CryptoConfig) {
			c.SharedAddress.Chains[ChainBSC] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x0000000000000000000000000000000000000000", Tokens: []string{"USDT"}}
		}},
		{"malformed address", func(c *CryptoConfig) {
			c.SharedAddress.Chains[ChainBSC] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1234", Tokens: []string{"USDT"}}
		}},
		{"solana unsupported", func(c *CryptoConfig) {
			c.SharedAddress.Chains["solana"] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1111111111111111111111111111111111111111", Tokens: []string{"USDT"}}
		}},
		{"USDT not on base", func(c *CryptoConfig) {
			c.RPC[ChainBase] = "https://mainnet.base.org"
			c.SharedAddress.Chains[ChainBase] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1111111111111111111111111111111111111111", Tokens: []string{"USDT"}}
		}},
		{"native ETH rejected", func(c *CryptoConfig) {
			c.RPC[ChainEthereum] = "https://eth.llamarpc.com"
			c.SharedAddress.Chains[ChainEthereum] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1111111111111111111111111111111111111111", Tokens: []string{"ETH"}}
		}},
		{"missing tokens", func(c *CryptoConfig) {
			c.SharedAddress.Chains[ChainBSC] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1111111111111111111111111111111111111111"}
		}},
		{"missing RPC when enabled", func(c *CryptoConfig) { delete(c.RPC, ChainBSC) }},
		{"comma-only RPC when enabled", func(c *CryptoConfig) { c.RPC[ChainBSC] = " , " }},
		{"explicit zero confirmations on enabled shared chain", func(c *CryptoConfig) { c.Confirmations[ChainBSC] = 0 }},
		{"explicit negative confirmations on enabled shared chain", func(c *CryptoConfig) { c.Confirmations[ChainBSC] = -2 }},
		{"bad step", func(c *CryptoConfig) { c.SharedAddress.AmountStep = "0.05" }},
		{"min < 0.1", func(c *CryptoConfig) { c.SharedAddress.MinAmount = 0.05 }},
		{"max < min", func(c *CryptoConfig) { c.SharedAddress.MinAmount, c.SharedAddress.MaxAmount = 100, 50 }},
		{"ttl < 5", func(c *CryptoConfig) { c.SharedAddress.OrderTTLMinutes = 3 }},
		{"max active > 5", func(c *CryptoConfig) { c.SharedAddress.MaxActiveOrdersPerUser = 6 }},
		{"negative cooldown", func(c *CryptoConfig) { c.SharedAddress.UserCooldownSeconds = -1 }},
		{"slot reuse < 5", func(c *CryptoConfig) { c.SharedAddress.SlotReuseCooldownMinutes = 2 }},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			c := makeSharedTestCfg(t, "0x1111111111111111111111111111111111111111")
			tc.mutate(&c)
			_, err := NormalizeConfig(c)
			require.Error(t, err)
		})
	}
}

func TestSharedOrderExactArithmeticAndSlotAllocationConcurrency(t *testing.T) {
	d, err := parseSharedBaseAmount("50.25")
	require.NoError(t, err)
	raw18, err := decimalAmountToRawUnits(d.Add(decimal.RequireFromString("0.0001")), 18)
	require.NoError(t, err)
	require.Equal(t, "50250100000000000000", raw18.String())

	for _, bad := range []string{"", "0", "-10", "50.123", "1e2", "NaN"} {
		_, err := parseSharedBaseAmount(bad)
		require.Error(t, err, bad)
	}
	trimmed, err := parseSharedBaseAmount(" 50.10 ")
	require.NoError(t, err)
	require.Equal(t, "50.1", trimmed.String())

	base := decimal.NewFromInt(50)
	occupied, seen := map[string]struct{}{}, map[string]bool{}
	for i := 0; i < sharedOrderMaxSlotAttempts; i++ {
		payable, raw, err := allocateSharedOrderSlot(base, "0.01", 6, occupied, (i*7)%sharedOrderMaxSlotAttempts)
		require.NoError(t, err)
		require.False(t, payable.Equal(base))
		require.False(t, seen[raw.String()])
		seen[raw.String()] = true
		occupied[raw.String()] = struct{}{}
	}
	_, _, err = allocateSharedOrderSlot(base, "0.01", 6, occupied, 0)
	require.ErrorIs(t, err, ErrSharedOrderSlotsExhausted)

	const n = 32
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id, genErr := generateSharedOrderNo()
			require.NoError(t, genErr)
			ids[idx] = id
		}(i)
	}
	wg.Wait()
	uniq := map[string]bool{}
	for _, id := range ids {
		require.True(t, strings.HasPrefix(id, "CSU") && len(id) == 35)
		require.False(t, uniq[id])
		uniq[id] = true
	}
}

func TestSharedOnlyDepositInfoScanPlansAndMidFlightDrain(t *testing.T) {
	cfg := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	cfg.CreditMultiplier, cfg.CreditBonusPercent = 7.0, 2

	// DepositInfo works with nil addresses & nil HD wallet; skips HD assignment.
	info, err := (&Service{config: cfg}).DepositInfo(context.Background(), 42)
	require.NoError(t, err)
	require.True(t, info.Enabled)
	require.False(t, info.HDEnabled)
	require.Empty(t, info.Chains)
	require.NotNil(t, info.SharedAddress)
	require.InDelta(t, 7.14, *info.SharedAddress.Rate, 1e-6)

	// H2: pure shared-mode validateScanChains & chainPlans recognize shared-only chains even when cfg.Chains is empty.
	pureSharedCfg := cfg
	pureSharedCfg.Chains = nil
	s := &Service{config: pureSharedCfg, pools: map[string]*rpc.Pool{}}
	require.NoError(t, s.validateScanChains([]string{ChainBSC}))
	require.ErrorIs(t, s.validateScanChains([]string{ChainArbitrum}), ErrInvalidScanChain)
	plans := s.chainPlans()
	require.Len(t, plans, 1)
	require.Equal(t, ChainBSC, plans[0].Chain)
	require.True(t, plans[0].Enabled)

	// H3 + R2-M1: disabling global shared_address OR disabling one single shared chain retains draining chains!
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "true")
	t.Setenv("SUB2API_DISABLE_BACKGROUND_JOBS", "true")
	for _, tc := range []struct {
		name       string
		globalOn   bool
		active     []string
		wantChains []string
	}{
		{"global disable drains bsc", false, []string{ChainBSC}, []string{ChainBSC}},
		{"single-chain disable drains polygon while bsc stays enabled (R2-M1)", true, []string{ChainBSC, ChainPolygon}, []string{ChainBSC, ChainPolygon}},
	} {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		c := cfg
		c.RPC[ChainPolygon] = "https://polygon-rpc.com"
		saCopy := *cfg.SharedAddress
		saCopy.Enabled = tc.globalOn
		c.SharedAddress = &saCopy
		rows := sqlmock.NewRows([]string{"chain"})
		for _, ch := range tc.active {
			rows.AddRow(ch)
		}
		mock.ExpectQuery(`SELECT DISTINCT chain FROM crypto_shared_orders WHERE`).WillReturnRows(rows)
		fp, err := configFingerprint(c)
		require.NoError(t, err)
		drainSvc := &Service{db: db, pools: map[string]*rpc.Pool{}}
		require.NoError(t, drainSvc.applyConfigLocked(context.Background(), c, fp))
		require.NotNil(t, drainSvc.worker, tc.name)
		require.Equal(t, tc.wantChains, drainSvc.effectiveScanChainsLocked(), tc.name)
		require.NoError(t, mock.ExpectationsWereMet())
		_ = db.Close()
	}

	// Gateway (CRYPTO_INSTANCE_ENABLED=false) allocates zero RPC pools.
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")
	gw := &Service{pools: map[string]*rpc.Pool{}}
	fpOn, err := configFingerprint(cfg)
	require.NoError(t, err)
	require.NoError(t, gw.applyConfigLocked(context.Background(), cfg, fpOn))
	require.Empty(t, gw.pools)
}

func TestCreateCancelAndExpireSharedOrders(t *testing.T) {
	cfg := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	cfgRawBytes, err := json.Marshal(cfg)
	require.NoError(t, err)
	cfgRaw := string(cfgRawBytes)

	t.Run("create unconditionally locks then expires under fresh snapshot (R2-C1)", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectBegin()
		mock.ExpectQuery(`WITH cfg_lock AS MATERIALIZED \(SELECT pg_advisory_xact_lock_shared\(\$1\)\),\s+u_lock AS MATERIALIZED \(SELECT pg_advisory_xact_lock\(\$2, \$3\) FROM cfg_lock\)\s+SELECT pg_advisory_xact_lock\(hashtext\(\$4\)\)::text FROM u_lock`).
			WillReturnRows(sqlmock.NewRows([]string{"lock"}).AddRow(""))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'expired'`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`WITH busy AS`).
			WillReturnRows(sqlmock.NewRows([]string{"now", "cnt", "last", "sub", "status", "bd", "nd", "cfg", "busy"}).
				AddRow(now, 0, nil, int64(7), "active", false, true, cfgRaw, pq.StringArray{}))
		mock.ExpectQuery(`INSERT INTO crypto_shared_orders`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(501), now))
		mock.ExpectCommit()

		dto, err := (&Service{db: db, config: cfg}).CreateSharedOrder(context.Background(), 99, CreateSharedOrderRequest{
			Chain: "bsc", Token: "USDT", Amount: "50",
		})
		require.NoError(t, err)
		require.Equal(t, int64(501), dto.ID)
		require.NotEqual(t, "50.00", dto.PayableAmount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("enforces active limit, user cooldown, user status/balance_disabled, and post-lock DB config recheck", func(t *testing.T) {
		disabledCfg := cfg
		saDisabled := *cfg.SharedAddress
		saDisabled.Enabled = false
		disabledCfg.SharedAddress = &saDisabled
		disabledCfgBytes, _ := json.Marshal(disabledCfg)

		for _, tc := range []struct {
			name       string
			activeCnt  int
			lastClosed any
			userStatus string
			balDis     bool
			notDeleted bool
			dbCfg      any
			wantErr    error
		}{
			{"active limit", 1, nil, "active", false, true, cfgRaw, ErrSharedOrderActiveLimit},
			{"cooldown", 0, now.Add(-20 * time.Second), "active", false, true, cfgRaw, ErrSharedOrderUserCooldown},
			{"balance disabled (#902 x #909)", 0, nil, "active", true, true, cfgRaw, ErrSharedOrderBalanceDisabled},
			{"inactive user (#902 x #909)", 0, nil, "disabled", false, true, cfgRaw, ErrSharedOrderUserInactive},
			{"soft-deleted user (#902 x #909)", 0, nil, "active", false, false, cfgRaw, ErrSharedOrderUserInactive},
			{"concurrently disabled config in DB (Arch #4)", 0, nil, "active", false, true, string(disabledCfgBytes), ErrSharedAddressDisabled},
		} {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			mock.ExpectBegin()
			mock.ExpectQuery(`WITH cfg_lock AS MATERIALIZED`).WillReturnRows(sqlmock.NewRows([]string{"lock"}).AddRow(""))
			mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'expired'`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(`WITH busy AS`).
				WillReturnRows(sqlmock.NewRows([]string{"now", "cnt", "last", "sub", "status", "bd", "nd", "cfg", "busy"}).
					AddRow(now, tc.activeCnt, tc.lastClosed, nil, tc.userStatus, tc.balDis, tc.notDeleted, tc.dbCfg, pq.StringArray{}))
			mock.ExpectRollback()
			_, err = (&Service{db: db, config: cfg}).CreateSharedOrder(context.Background(), 99, CreateSharedOrderRequest{
				Chain: "bsc", Token: "USDT", Amount: "50",
			})
			require.ErrorIs(t, err, tc.wantErr, tc.name)
			require.NoError(t, mock.ExpectationsWereMet())
			_ = db.Close()
		}
	})

	t.Run("R2-L1 huge numeric search returns empty via AND 1=0", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(`WHERE 1=1 AND 1=0`).
			WillReturnRows(sqlmock.NewRows([]string{"p", "cf", "pd", "ex", "cn", "tot", "now"}).
				AddRow(int64(0), int64(0), int64(0), int64(0), int64(0), "0", now))
		res, err := (&Service{db: db}).AdminListSharedOrders(context.Background(), AdminSharedOrderFilter{
			Search: "999999999999999999999999999999",
		})
		require.NoError(t, err)
		require.Equal(t, int64(0), res.Total)
		require.Empty(t, res.Items)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fails closed when OKX C2C rate unavailable", func(t *testing.T) {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "down", http.StatusBadGateway) }))
		defer bad.Close()
		c := cfg
		c.CreditRateMode, c.OKXC2CPriceURL, c.BinanceC2CPriceURL = CreditRateModeOKXC2C, bad.URL, bad.URL
		db, _, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		_, err = (&Service{db: db, config: c, usdtRate: usdtrate.NewDual(bad.URL, bad.URL)}).CreateSharedOrder(context.Background(), 99, CreateSharedOrderRequest{
			Chain: "bsc", Token: "USDT", Amount: "50",
		})
		require.ErrorIs(t, err, ErrSharedRateUnavailable)
	})

	t.Run("cancel enforces GREATEST(cooldown_until) (M1), rejects tx-bound/confirming & overdue admin cancel (L2, Arch #2)", func(t *testing.T) {
		// M1: cancel updates with GREATEST(cooldown_until, $3).
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT status, chain, tx_hash, log_index, expires_at, NOW\(\)`).
			WillReturnRows(sqlmock.NewRows([]string{"status", "chain", "tx_hash", "log_index", "expires_at", "now"}).
				AddRow(SharedOrderStatusPending, ChainBSC, "", -1, now.Add(30*time.Minute), now))
		mock.ExpectExec(`cooldown_until = GREATEST\(cooldown_until, \$3\)`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT\s+o\.id, o\.order_no`).
			WillReturnRows(sqlmock.NewRows(testDTOWithEmailAndNowCols[:26]).AddRow(
				int64(1), "CSU1", int64(42), ChainBSC, "USDT", "0x55d398326f99059ff775485246999027b3197955",
				"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "50", "50.02",
				"6.7", "6.7", "0", "custom", "335.134", SharedOrderStatusCancelled,
				"", -1, "", int64(0), 0, 3, "", now.Add(30*time.Minute), nil, now, now))
		mock.ExpectCommit()
		dto, err := (&Service{db: db, config: cfg}).CancelUserSharedOrder(context.Background(), 42, 1)
		require.NoError(t, err)
		require.Equal(t, SharedOrderStatusCancelled, dto.Status)
		require.NoError(t, mock.ExpectationsWereMet())

		// L2: AdminCancelSharedOrder on overdue pending expires instead of cancelling.
		db2, mock2, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db2.Close() }()
		mock2.ExpectBegin()
		mock2.ExpectQuery(`SELECT status, chain, tx_hash, log_index, expires_at, NOW\(\)`).
			WillReturnRows(sqlmock.NewRows([]string{"status", "chain", "tx_hash", "log_index", "expires_at", "now"}).
				AddRow(SharedOrderStatusPending, ChainBSC, "", -1, now.Add(-1*time.Minute), now))
		mock2.ExpectExec(`UPDATE crypto_shared_orders SET status = 'expired'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock2.ExpectCommit()
		_, err = (&Service{db: db2, config: cfg}).AdminCancelSharedOrder(context.Background(), 1, 88, "")
		require.ErrorIs(t, err, ErrSharedOrderCannotCancel)
		require.NoError(t, mock2.ExpectationsWereMet())

		// Arch #2: cancel rejects an order that already has a bound on-chain tx_hash/log_index.
		db3, mock3, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db3.Close() }()
		mock3.ExpectBegin()
		mock3.ExpectQuery(`SELECT status, chain, tx_hash, log_index, expires_at, NOW\(\)`).
			WillReturnRows(sqlmock.NewRows([]string{"status", "chain", "tx_hash", "log_index", "expires_at", "now"}).
				AddRow(SharedOrderStatusPending, ChainBSC, "0x"+strings.Repeat("ab", 32), 2, now.Add(10*time.Minute), now))
		mock3.ExpectRollback()
		_, err = (&Service{db: db3, config: cfg}).CancelUserSharedOrder(context.Background(), 42, 99)
		require.ErrorIs(t, err, ErrSharedOrderCannotCancel)
		require.NoError(t, mock3.ExpectationsWereMet())
	})

	t.Run("C1 ExpireOverdueSharedOrders guards tx-bound pending and manually-claimed confirming", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(`WHERE status = 'pending' AND tx_hash = '' AND log_index < 0 AND expires_at <= NOW\(\)`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`WHERE o\.status = 'confirming'\s+AND o\.manual_confirmed_by IS NULL\s+AND o\.expires_at <= NOW\(\) - INTERVAL '10 minutes'`).WillReturnResult(sqlmock.NewResult(0, 1))
		n, err := (&Service{db: db}).ExpireOverdueSharedOrders(context.Background())
		require.NoError(t, err)
		require.Equal(t, int64(2), n)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("collision check rejects pool/deposit match", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		err = (&Service{db: db}).CheckSharedAddressCollisions(context.Background(), cfg.SharedAddress)
		require.ErrorIs(t, err, ErrSharedAddressCollision)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAdminConfirmSharedOrderLiveRPCVerificationAndC1Override(t *testing.T) {
	const (
		txHash      = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		oldTxHash   = "0x1111111111111111111111111111111111111111111111111111111111111111"
		blockHash   = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		receiveAddr = "0x9999999999999999999999999999999999999999"
		senderAddr  = "0x7777777777777777777777777777777777777777"
		tokenAddr   = "0x55d398326f99059ff775485246999027b3197955"
		transferSig = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
		rawAmount18 = "50020000000000000000"
	)
	padAddr := func(a string) string { return "0x" + strings.Repeat("0", 24) + strings.TrimPrefix(a, "0x") }
	padVal := func(v string) string {
		bi, _ := new(big.Int).SetString(v, 10)
		h := bi.Text(16)
		return "0x" + strings.Repeat("0", 64-len(h)) + h
	}
	createdAt := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	blockTime := createdAt.Add(2 * time.Minute)
	mkLog := func(idx, val string) map[string]any {
		return map[string]any{
			"address": tokenAddr, "topics": []string{transferSig, padAddr(senderAddr), padAddr(receiveAddr)},
			"data": padVal(val), "blockNumber": "0x64", "blockHash": blockHash, "transactionHash": txHash, "logIndex": idx, "removed": false,
		}
	}
	newRPC := func(logs []map[string]any, ts time.Time, headHex, finHex string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     any               `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			var result any
			switch req.Method {
			case "eth_chainId":
				result = "0x38"
			case "eth_getTransactionReceipt":
				result = map[string]any{"status": "0x1", "blockNumber": "0x64", "blockHash": blockHash, "transactionHash": txHash, "logs": logs}
			case "eth_getBlockByNumber":
				var tag string
				_ = json.Unmarshal(req.Params[0], &tag)
				if tag == "finalized" {
					result = map[string]any{"number": finHex, "hash": blockHash}
				} else {
					result = map[string]any{"number": "0x64", "hash": blockHash, "parentHash": "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", "timestamp": "0x" + big.NewInt(ts.Unix()).Text(16)}
				}
			case "eth_blockNumber":
				result = headHex
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		}))
	}
	expectLoad := func(mock sqlmock.Sqlmock, status, boundTx string, boundLog int) {
		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery(`SELECT\s+id, order_no, user_id`).WithArgs(int64(10)).WillReturnRows(
			sqlmock.NewRows(testSettlementCols).AddRow(
				int64(10), "CSU001", int64(42), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", rawAmount18, "6.7", "6.7", "0", "custom", createdAt, "335.134", status,
				boundTx, boundLog, 3, createdAt.Add(15*time.Minute), createdAt))
	}

	// Happy path + C1 + R2-H1: settles confirming order with RBF txHash, atomically supersedes oldTxHash -> reverted, and reopens ignored deposit.
	t.Run("settles confirming/expired order, supersedes old tx (R2-H1), and reopens ignored deposit", func(t *testing.T) {
		srv := newRPC([]map[string]any{mkLog("0x4", rawAmount18)}, blockTime, "0x70", "0x6e")
		defer srv.Close()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()

		expectLoad(mock, SharedOrderStatusConfirming, oldTxHash, 1)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id, status, order_id\s+FROM deposit_transactions`).
			WithArgs(ChainBSC, oldTxHash, 1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "order_id"}).AddRow(int64(699), "pending", nil))
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'reverted', reason = 'superseded_by_manual_confirm'`).
			WithArgs(int64(699)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "reason", "to_address", "token", "amount", "block_number", "block_hash", "order_id", "credited_at", "po_status"}).
				AddRow(int64(700), "ignored", SharedDepositReasonExpiredLate, receiveAddr, tokenAddr, "50.02", uint64(100), blockHash, nil, nil, ""))
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'pending', reason = 'manual_shared_confirm',\s+from_address = \$2, token = \$5, amount = \$6`).
			WithArgs(int64(700), senderAddr, uint64(100), blockHash, tokenAddr, "50.02").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE crypto_shared_orders[\s\S]+AND lower\(tx_hash\) = lower\(\$12\)\s+AND log_index = \$13`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectBegin()
		mock.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(8001)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT\s+o\.id, o\.order_no`).WithArgs(int64(10)).WillReturnRows(
			sqlmock.NewRows(testDTOWithEmailAndNowCols).AddRow(
				int64(10), "CSU001", int64(42), ChainBSC, "USDT", tokenAddr,
				receiveAddr, "50", "50.02", "6.7", "6.7", "0", "custom", "335.134", SharedOrderStatusPaid,
				txHash, 4, senderAddr, int64(100), 3, 3, "rbf override",
				createdAt.Add(15*time.Minute), blockTime, nil, createdAt, "buyer@example.com", blockTime))
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cred := &fakeSharedCreditor{}
		cfg := DefaultCryptoConfig()
		cfg.RPC[ChainBSC] = srv.URL
		s := &Service{db: db, config: cfg, creditor: cred, pools: map[string]*rpc.Pool{ChainBSC: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}}
		dto, err := s.AdminConfirmSharedOrder(context.Background(), 1, 10, AdminConfirmSharedOrderRequest{TxHash: txHash, Note: "rbf override"})
		require.NoError(t, err)
		require.Equal(t, SharedOrderStatusPaid, dto.Status)
		require.Len(t, cred.calls, 1)
		require.InDelta(t, 335.134, cred.calls[0].CreditUSDT, 1e-6)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// Table-driven rejection cases.
	rejectCases := []struct {
		name, status, head, fin, hot string
		ts                           time.Time
		logs                         []map[string]any
		wantErr                      error
	}{
		{"18-dec +1 wei mismatch", SharedOrderStatusPending, "0x70", "0x6e", "", blockTime, []map[string]any{mkLog("0x4", "50020000000000000001")}, ErrSharedConfirmTransferMismatch},
		{"non-final tx", SharedOrderStatusPending, "0x65", "0x60", "", blockTime, []map[string]any{mkLog("0x4", rawAmount18)}, ErrSharedConfirmTxNotFinal},
		{"pre-order tx replay", SharedOrderStatusPending, "0x70", "0x6e", "", createdAt.Add(-5 * time.Second), []map[string]any{mkLog("0x4", rawAmount18)}, ErrSharedConfirmPreOrderTx},
		{"ambiguous multi-log", SharedOrderStatusPending, "0x70", "0x6e", "", blockTime, []map[string]any{mkLog("0x4", rawAmount18), mkLog("0x7", rawAmount18)}, ErrSharedConfirmAmbiguousLog},
		{"already paid order", SharedOrderStatusPaid, "0x70", "0x6e", "", blockTime, nil, ErrSharedOrderAlreadyPaid},
		{"own hot wallet sender", SharedOrderStatusPending, "0x70", "0x6e", senderAddr, blockTime, []map[string]any{mkLog("0x4", rawAmount18)}, ErrSharedConfirmOwnSender},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			db.SetMaxOpenConns(4)
			defer func() { _ = db.Close() }()
			expectLoad(mock, tc.status, "", -1)
			mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

			cfg := DefaultCryptoConfig()
			cfg.HotWalletEVM = tc.hot
			s := &Service{db: db, config: cfg, creditor: &fakeSharedCreditor{}}
			if tc.logs != nil {
				srv := newRPC(tc.logs, tc.ts, tc.head, tc.fin)
				defer srv.Close()
				cfg.RPC[ChainBSC] = srv.URL
				s.config = cfg
				s.pools = map[string]*rpc.Pool{ChainBSC: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}
			}
			_, err = s.AdminConfirmSharedOrder(context.Background(), 1, 10, AdminConfirmSharedOrderRequest{TxHash: txHash})
			require.ErrorIs(t, err, tc.wantErr)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDepositNetworkStatusSupportsSharedAddressOnlyPolicy(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	raw := `{"enabled":false,"rpc":{"arbitrum":"https://arb1.arbitrum.io/rpc"},"shared_address":{"enabled":true,"chains":{"arbitrum":{"enabled":true,"receive_address":"0x1111111111111111111111111111111111111111","tokens":["USDT"]}}}}`
	policy, ok := decodeNetworkStatusPolicy(raw, now)
	require.True(t, ok)
	require.True(t, policy.enabled)
	require.Equal(t, []string{ChainArbitrum}, policy.chains)
	require.False(t, errors.Is(ErrSharedOrderNotFound, ErrSharedOrderInvalid))
}

func TestCodeRabbitBackendFixesConfigServiceAndManualConfirm(t *testing.T) {
	t.Run("HD-only explicit zero confirmations stays allowed even with disabled shared entry while active shared rejects zero", func(t *testing.T) {
		hdOnly := DefaultCryptoConfig()
		hdOnly.Enabled = true
		hdOnly.Confirmations[ChainBSC] = 0
		out, err := NormalizeConfig(hdOnly)
		require.NoError(t, err)
		require.Equal(t, 0, out.Confirmations[ChainBSC])

		// Disabled shared_address with entry.Enabled=true must not break HD-only confirmations=0.
		disabledShared := makeSharedTestCfg(t, "0x1111111111111111111111111111111111111111")
		disabledShared.Enabled = true
		disabledShared.SharedAddress.Enabled = false
		disabledShared.Confirmations[ChainBSC] = 0
		outDisabled, err := NormalizeConfig(disabledShared)
		require.NoError(t, err)
		require.Equal(t, 0, outDisabled.Confirmations[ChainBSC])

		// Active shared_address rejects confirmations=0 on an enabled shared chain.
		activeZero := makeSharedTestCfg(t, "0x1111111111111111111111111111111111111111")
		activeZero.Confirmations[ChainBSC] = 0
		_, err = NormalizeConfig(activeZero)
		require.Error(t, err)

		shared := makeSharedTestCfg(t, "0x1111111111111111111111111111111111111111")
		shared.RPC[ChainBSC] = " , https://bsc-dataseed.binance.org , "
		shared.Confirmations = map[string]int{} // absent key falls back to default >= 3
		shared.Chains = nil
		outShared, err := NormalizeConfig(shared)
		require.NoError(t, err)
		require.GreaterOrEqual(t, outShared.Confirmations[ChainBSC], 3)
	})

	t.Run("CheckActiveSharedOrderRPCs rejects dropping RPC on active shared chain and allows keeping RPC", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		cfgDropped := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		cfgDropped.SharedAddress.Enabled = false
		cfgDropped.RPC[ChainBSC] = " , "
		mock.ExpectQuery(`SELECT DISTINCT chain FROM crypto_shared_orders`).
			WillReturnRows(sqlmock.NewRows([]string{"chain"}).AddRow(ChainBSC))
		err = (&Service{db: db}).CheckActiveSharedOrderRPCs(context.Background(), cfgDropped)
		require.ErrorIs(t, err, ErrSharedActiveOrdersNeedRPC)

		cfgKept := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		cfgKept.SharedAddress.Enabled = false
		mock.ExpectQuery(`SELECT DISTINCT chain FROM crypto_shared_orders`).
			WillReturnRows(sqlmock.NewRows([]string{"chain"}).AddRow(ChainBSC))
		err = (&Service{db: db}).CheckActiveSharedOrderRPCs(context.Background(), cfgKept)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("applyConfigLocked preserves existing worker and fingerprint when activeSharedOrderChains fails", func(t *testing.T) {
		t.Setenv("CRYPTO_INSTANCE_ENABLED", "true")
		t.Setenv("SUB2API_DISABLE_BACKGROUND_JOBS", "true")
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		cfg := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		saDisabled := *cfg.SharedAddress
		saDisabled.Enabled = false
		cfgDisabled := cfg
		cfgDisabled.SharedAddress = &saDisabled

		mock.ExpectQuery(`SELECT DISTINCT chain FROM crypto_shared_orders`).
			WillReturnError(errors.New("pg transient error"))
		svc := &Service{
			db:                db,
			config:            cfg,
			configFingerprint: "fp-before",
			pools:             map[string]*rpc.Pool{},
		}
		err = svc.applyConfigLocked(context.Background(), cfgDisabled, "fp-after")
		require.Error(t, err)
		require.Equal(t, "fp-before", svc.configFingerprint)
		require.True(t, svc.reloadFailed)
		require.True(t, svc.config.SharedAddressEnabled())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("addressLister fails closed when sharedChainState query fails", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(`SELECT lower\(receive_address\), lower\(token_contract\), 1`).
			WillReturnError(errors.New("db unavailable"))
		cfg := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		svc := &Service{db: db, config: cfg}
		addrs, err := svc.buildAddressLister(cfg, false, true)(context.Background(), ChainBSC)
		require.Error(t, err)
		require.Nil(t, addrs)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("DepositInfo fails closed when HD assignment fails in dual mode (no shared_address fallback)", func(t *testing.T) {
		cfg := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		cfg.Enabled = true // dual mode; s.addresses is nil so HD assignment fails
		info, err := (&Service{config: cfg}).DepositInfo(context.Background(), 42)
		require.Error(t, err)
		require.Nil(t, info)

		// Shared-only mode (HD disabled, env disable unset) continues to work.
		sharedOnly := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		sharedOnly.Enabled = false
		info, err = (&Service{config: sharedOnly}).DepositInfo(context.Background(), 42)
		require.NoError(t, err)
		require.True(t, info.Enabled)
		require.False(t, info.HDEnabled)
		require.NotNil(t, info.SharedAddress)
		require.True(t, info.SharedAddress.Enabled)

		// HD-only mode preserves the error.
		hdOnly := DefaultCryptoConfig()
		hdOnly.Enabled = true
		_, err = (&Service{config: hdOnly}).DepositInfo(context.Background(), 42)
		require.Error(t, err)
	})

	t.Run("CRYPTO_SHARED_ADDRESS_DISABLED forces shared_address off, preserves drain config, and fails closed in DepositInfo and CreateSharedOrder", func(t *testing.T) {
		baseShared := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		for _, envVal := range []string{"true", "1"} {
			t.Run("env="+envVal, func(t *testing.T) {
				t.Setenv(EnvSharedAddressDisabled, envVal)
				require.True(t, SharedAddressEnvDisabled())

				raw := `{"enabled":true,"chains":["bsc"],"rpc":{"bsc":"https://bsc-dataseed.binance.org"},"shared_address":{"enabled":true,"chains":{"bsc":{"enabled":true,"receive_address":"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","tokens":["USDT"]}}}}`
				store := &recordingSettingStore{raw: raw}
				loaded, err := LoadConfig(context.Background(), store)
				require.NoError(t, err)
				require.True(t, loaded.Enabled)
				// The block and its receiving addresses survive the env switch so
				// drainable orders keep discovery; only the switch is forced off.
				require.NotNil(t, loaded.SharedAddress)
				require.False(t, loaded.SharedAddress.Enabled)
				require.Equal(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", loaded.SharedAddress.Chains[ChainBSC].ReceiveAddress)
				require.False(t, loaded.SharedAddressEnabled())

				// Direct write attempting to enable shared_address is rejected.
				attempt := baseShared
				attempt.SharedAddress = cloneSharedAddressConfig(baseShared.SharedAddress)
				_, err = NormalizeConfig(attempt)
				require.Error(t, err)
				require.Contains(t, err.Error(), EnvSharedAddressDisabled)

				// Write with shared_address disabled keeps the configured chains.
				attemptDisabled := baseShared
				attemptDisabled.SharedAddress = cloneSharedAddressConfig(baseShared.SharedAddress)
				attemptDisabled.SharedAddress.Enabled = false
				normDisabled, err := NormalizeConfig(attemptDisabled)
				require.NoError(t, err)
				require.NotNil(t, normDisabled.SharedAddress)
				require.False(t, normDisabled.SharedAddress.Enabled)
				require.Equal(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", normDisabled.SharedAddress.Chains[ChainBSC].ReceiveAddress)

				// Even with in-memory shared-only config, DepositInfo and CreateSharedOrder fail closed.
				inMem := baseShared
				inMem.SharedAddress = cloneSharedAddressConfig(baseShared.SharedAddress)
				inMem.Enabled = false
				svc := &Service{config: inMem}
				info, err := svc.DepositInfo(context.Background(), 42)
				require.NoError(t, err)
				require.False(t, info.Enabled)
				require.False(t, info.HDEnabled)
				require.Nil(t, info.SharedAddress)

				_, err = svc.CreateSharedOrder(context.Background(), 42, CreateSharedOrderRequest{
					Chain: ChainBSC, Token: "USDT", Amount: "100",
				})
				require.ErrorIs(t, err, ErrSharedAddressDisabled)

				// decodeNetworkStatusPolicy ignores DB shared_address and preserves HD chains.
				now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
				policy, ok := decodeNetworkStatusPolicy(raw, now)
				require.True(t, ok)
				require.True(t, policy.enabled)
				require.Equal(t, []string{ChainBSC}, policy.chains)
			})
		}
	})

	t.Run("claimSharedManualConfirm reopens uncredited reorg_receipt_missing, rejects superseded/credited, and recovers bound credited", func(t *testing.T) {
		const (
			txHash      = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			blockHash   = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
			receiveAddr = "0x9999999999999999999999999999999999999999"
			senderAddr  = "0x7777777777777777777777777777777777777777"
			tokenAddr   = "0x55d398326f99059ff775485246999027b3197955"
		)
		now := time.Date(2026, 12, 5, 12, 5, 0, 0, time.UTC)
		rawAmt, _ := new(big.Int).SetString("50020000000000000000", 10)
		baseOrder := sharedOrderSettlementRow{
			id: 10, orderNo: "CSU10", userID: 42, chain: ChainBSC, tokenSymbol: "USDT",
			tokenContract: tokenAddr, tokenDecimals: 18, receiveAddress: receiveAddr,
			status: SharedOrderStatusPending, txHash: "", logIndex: -1, requiredConfirmations: 3,
		}
		tr := scanner.Transfer{
			Chain: ChainBSC, TxHash: txHash, LogIndex: 4, From: senderAddr, To: receiveAddr,
			Token: tokenAddr, Amount: rawAmt, BlockNumber: 120, BlockHash: blockHash, BlockTimestamp: now,
		}

		depLockCols := []string{"id", "status", "reason", "to_address", "token", "amount", "block_number", "block_hash", "order_id", "credited_at", "po_status"}

		// 1. Reopens uncredited unlinked reorg_receipt_missing with fresh canonical metadata.
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows(depLockCols).
				AddRow(int64(701), "reverted", "reorg_receipt_missing", receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, nil, nil, ""))
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'pending', reason = 'manual_shared_confirm'`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE crypto_shared_orders`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		depID, alreadyCredited, err := (&Service{db: db}).claimSharedManualConfirm(context.Background(), baseOrder, tr, 3, 1, "reopen")
		require.NoError(t, err)
		require.Equal(t, int64(701), depID)
		require.False(t, alreadyCredited)
		require.NoError(t, mock.ExpectationsWereMet())
		_ = db.Close()

		// 2. Strictly refuses superseded_by_manual_confirm and credited_at != nil rows.
		for _, tc := range []struct {
			name       string
			reason     string
			orderID    any
			creditedAt any
		}{
			{"superseded_by_manual_confirm", "superseded_by_manual_confirm", nil, nil},
			{"reorg_receipt_missing with order_id", "reorg_receipt_missing", int64(55), nil},
			{"reorg_receipt_missing with credited_at", "reorg_receipt_missing", nil, now},
		} {
			db2, mock2, err := sqlmock.New()
			require.NoError(t, err)
			mock2.ExpectBegin()
			mock2.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
			mock2.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock2.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
				WillReturnRows(sqlmock.NewRows(depLockCols).
					AddRow(int64(702), "reverted", tc.reason, receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, tc.orderID, tc.creditedAt, ""))
			mock2.ExpectRollback()
			_, _, err = (&Service{db: db2}).claimSharedManualConfirm(context.Background(), baseOrder, tr, 3, 1, "nope")
			require.ErrorIs(t, err, ErrSharedConfirmTxAlreadyUsed, tc.name)
			require.NoError(t, mock2.ExpectationsWereMet())
			_ = db2.Close()
		}

		// 3. Finalizes already-bound credited order without issuing a second credit.
		boundOrder := baseOrder
		boundOrder.status = SharedOrderStatusConfirming
		boundOrder.txHash = txHash
		boundOrder.logIndex = 4
		db3, mock3, err := sqlmock.New()
		require.NoError(t, err)
		mock3.ExpectBegin()
		mock3.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
		mock3.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock3.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows(depLockCols).
				AddRow(int64(703), "credited", "", receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, int64(8888), now, BalanceOrderStatusCompleted))
		mock3.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock3.ExpectCommit()
		depID, alreadyCredited, err = (&Service{db: db3}).claimSharedManualConfirm(context.Background(), boundOrder, tr, 3, 1, "finish")
		require.NoError(t, err)
		require.Equal(t, int64(703), depID)
		require.True(t, alreadyCredited)
		require.NoError(t, mock3.ExpectationsWereMet())
		_ = db3.Close()

		// 4. Finalizes fulfilled pending deposit (order_id IS NOT NULL + COMPLETED) in one tx without a second credit.
		db4, mock4, err := sqlmock.New()
		require.NoError(t, err)
		mock4.ExpectBegin()
		mock4.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
		mock4.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock4.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows(depLockCols).
				AddRow(int64(704), "pending", "", receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, int64(8889), nil, BalanceOrderStatusCompleted))
		mock4.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'credited'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock4.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock4.ExpectCommit()
		depID, alreadyCredited, err = (&Service{db: db4}).claimSharedManualConfirm(context.Background(), boundOrder, tr, 3, 1, "recover-pending")
		require.NoError(t, err)
		require.Equal(t, int64(704), depID)
		require.True(t, alreadyCredited)
		require.NoError(t, mock4.ExpectationsWereMet())
		_ = db4.Close()

		// 5. Rejects credited row whose stored amount/blockHash mismatches verified canonical transfer.
		db5, mock5, err := sqlmock.New()
		require.NoError(t, err)
		mock5.ExpectBegin()
		mock5.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
		mock5.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock5.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows(depLockCols).
				AddRow(int64(705), "credited", "", receiveAddr, tokenAddr, "99.99", uint64(120), blockHash, int64(8890), now, BalanceOrderStatusCompleted))
		mock5.ExpectRollback()
		_, _, err = (&Service{db: db5}).claimSharedManualConfirm(context.Background(), boundOrder, tr, 3, 1, "stale-credit")
		require.ErrorIs(t, err, ErrSharedConfirmTxAlreadyUsed)
		require.NoError(t, mock5.ExpectationsWereMet())
		_ = db5.Close()

		// 6. Arch #1: Reopens uncredited unlinked reorg_noncanonical_block and reorg_noncanonical.
		for _, reason := range []string{"reorg_noncanonical_block", "reorg_noncanonical"} {
			db6, mock6, err := sqlmock.New()
			require.NoError(t, err)
			mock6.ExpectBegin()
			mock6.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
			mock6.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock6.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
				WillReturnRows(sqlmock.NewRows(depLockCols).
					AddRow(int64(706), "reverted", reason, receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, nil, nil, ""))
			mock6.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'pending', reason = 'manual_shared_confirm'`).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock6.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE WHEN status = 'pending' THEN 'confirming'`).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock6.ExpectCommit()
			depID, alreadyCredited, err := (&Service{db: db6}).claimSharedManualConfirm(context.Background(), baseOrder, tr, 3, 1, "reopen-noncanonical")
			require.NoError(t, err, reason)
			require.Equal(t, int64(706), depID)
			require.False(t, alreadyCredited)
			require.NoError(t, mock6.ExpectationsWereMet())
			_ = db6.Close()
		}

		// 7. Major #5: Linked pending deposit reincluded in new canonical block recovers for BOTH
		// COMPLETED (no double credit) and incomplete payment_order (refreshes block metadata & resumes).
		const reorgBlockHash = "0xdddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
		trReorg := tr
		trReorg.BlockNumber = 126
		trReorg.BlockHash = reorgBlockHash

		db7, mock7, err := sqlmock.New()
		require.NoError(t, err)
		mock7.ExpectBegin()
		mock7.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
		mock7.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock7.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows(depLockCols).
				AddRow(int64(707), "pending", "", receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, int64(8891), nil, BalanceOrderStatusCompleted))
		mock7.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'credited', provisional = FALSE, confirmations = \$2,\s+block_number = \$3, block_hash = \$4`).
			WithArgs(int64(707), 3, uint64(126), reorgBlockHash).WillReturnResult(sqlmock.NewResult(0, 1))
		mock7.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock7.ExpectCommit()
		depID, alreadyCredited, err = (&Service{db: db7}).claimSharedManualConfirm(context.Background(), boundOrder, trReorg, 3, 1, "recover-reorg-completed")
		require.NoError(t, err)
		require.Equal(t, int64(707), depID)
		require.True(t, alreadyCredited)
		require.NoError(t, mock7.ExpectationsWereMet())
		_ = db7.Close()

		db8, mock8, err := sqlmock.New()
		require.NoError(t, err)
		mock8.ExpectBegin()
		mock8.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
		mock8.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock8.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows(depLockCols).
				AddRow(int64(708), "pending", "", receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, int64(8892), nil, BalanceOrderStatusPaid))
		mock8.ExpectExec(`UPDATE deposit_transactions\s+SET block_number = \$2, block_hash = \$3, last_attempt_at = NOW\(\)\s+WHERE id = \$1 AND status = 'pending' AND order_id IS NOT NULL`).
			WithArgs(int64(708), uint64(126), reorgBlockHash).WillReturnResult(sqlmock.NewResult(0, 1))
		mock8.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock8.ExpectCommit()
		depID, alreadyCredited, err = (&Service{db: db8}).claimSharedManualConfirm(context.Background(), boundOrder, trReorg, 3, 1, "recover-reorg-incomplete")
		require.NoError(t, err)
		require.Equal(t, int64(708), depID)
		require.False(t, alreadyCredited)
		require.NoError(t, mock8.ExpectationsWereMet())
		_ = db8.Close()

		// 8. Arch #2: claimSharedManualConfirm rejects with ErrSharedConfirmBusy if pending order was concurrently cancelled.
		db9, mock9, err := sqlmock.New()
		require.NoError(t, err)
		mock9.ExpectBegin()
		mock9.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
		mock9.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock9.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows(depLockCols).
				AddRow(int64(709), "pending", "", receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, nil, nil, ""))
		mock9.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock9.ExpectQuery(`SELECT status FROM crypto_shared_orders WHERE id = \$1`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(SharedOrderStatusCancelled))
		mock9.ExpectRollback()
		_, _, err = (&Service{db: db9}).claimSharedManualConfirm(context.Background(), baseOrder, tr, 3, 1, "raced-cancel")
		require.ErrorIs(t, err, ErrSharedConfirmBusy)
		require.NoError(t, mock9.ExpectationsWereMet())
		_ = db9.Close()
	})

	t.Run("Arch #3/#4 SaveConfigAtomicSharedAdmission locks exclusively, validates drainable orders, and commits CAS", func(t *testing.T) {
		cfgDrop := makeSharedTestCfg(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		cfgDrop.SharedAddress.Enabled = false
		cfgDrop.RPC[ChainBSC] = ""
		expected := `{"old":true}`

		// 1. Drainable order present while RPC removed -> rejects with ErrSharedActiveOrdersNeedRPC and rolls back.
		db1, mock1, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db1.Close() }()
		mock1.ExpectBegin()
		mock1.ExpectQuery(`SELECT pg_advisory_xact_lock\(\$1\)::text`).WithArgs(sharedConfigAdmissionLockKey).
			WillReturnRows(sqlmock.NewRows([]string{"lock"}).AddRow(""))
		mock1.ExpectQuery(`SELECT DISTINCT chain FROM crypto_shared_orders WHERE[\s\S]+status = 'expired'[\s\S]+OR \(status <> 'paid' AND tx_hash <> '' AND log_index >= 0\)`).
			WillReturnRows(sqlmock.NewRows([]string{"chain"}).AddRow(ChainBSC))
		mock1.ExpectRollback()
		err = (&Service{db: db1}).SaveConfigAtomicSharedAdmission(context.Background(), nil, cfgDrop, &expected)
		require.ErrorIs(t, err, ErrSharedActiveOrdersNeedRPC)
		require.NoError(t, mock1.ExpectationsWereMet())

		// 2. No drainable orders -> commits CAS UPDATE on settings under the same exclusive lock.
		db2, mock2, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db2.Close() }()
		mock2.ExpectBegin()
		mock2.ExpectQuery(`SELECT pg_advisory_xact_lock\(\$1\)::text`).WithArgs(sharedConfigAdmissionLockKey).
			WillReturnRows(sqlmock.NewRows([]string{"lock"}).AddRow(""))
		mock2.ExpectQuery(`SELECT DISTINCT chain FROM crypto_shared_orders WHERE[\s\S]+status = 'expired'`).
			WillReturnRows(sqlmock.NewRows([]string{"chain"}))
		mock2.ExpectExec(`UPDATE settings\s+SET value = \$2, updated_at = NOW\(\)\s+WHERE key = \$1 AND value = \$3`).
			WithArgs(SettingKeyCryptoConfig, sqlmock.AnyArg(), expected).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock2.ExpectCommit()
		err = (&Service{db: db2}).SaveConfigAtomicSharedAdmission(context.Background(), nil, cfgDrop, &expected)
		require.NoError(t, err)
		require.NoError(t, mock2.ExpectationsWereMet())

		// 3. Stale expected snapshot -> returns ErrConfigConflict and rolls back.
		db3, mock3, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db3.Close() }()
		mock3.ExpectBegin()
		mock3.ExpectQuery(`SELECT pg_advisory_xact_lock\(\$1\)::text`).WithArgs(sharedConfigAdmissionLockKey).
			WillReturnRows(sqlmock.NewRows([]string{"lock"}).AddRow(""))
		mock3.ExpectQuery(`SELECT DISTINCT chain FROM crypto_shared_orders WHERE[\s\S]+status = 'expired'`).
			WillReturnRows(sqlmock.NewRows([]string{"chain"}))
		mock3.ExpectExec(`UPDATE settings\s+SET value = \$2, updated_at = NOW\(\)\s+WHERE key = \$1 AND value = \$3`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock3.ExpectRollback()
		err = (&Service{db: db3}).SaveConfigAtomicSharedAdmission(context.Background(), nil, cfgDrop, &expected)
		require.ErrorIs(t, err, ErrConfigConflict)
		require.NoError(t, mock3.ExpectationsWereMet())
	})
}

func TestCreditBoundSharedOrderNilCreditorReturnsError(t *testing.T) {
	s := &Service{}
	err := s.creditBoundSharedOrder(t.Context(), sharedOrderSettlementRow{
		id:             99,
		expectedCredit: "50.000",
	}, scanner.Transfer{}, 1, 3)
	require.ErrorContains(t, err, "creditor unavailable")
}
