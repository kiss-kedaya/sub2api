package cryptopay

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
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

func TestNormalizeSharedAddressConfigValidationAndDefaults(t *testing.T) {
	t.Run("nil shared_address keeps backward compatibility", func(t *testing.T) {
		cfg, err := NormalizeConfig(DefaultCryptoConfig())
		require.NoError(t, err)
		require.Nil(t, cfg.SharedAddress)
		require.False(t, cfg.SharedAddressEnabled())
	})

	t.Run("normalizes valid config and backfills chain confirmations and scan range", func(t *testing.T) {
		cfg := DefaultCryptoConfig()
		cfg.Enabled = false
		cfg.Confirmations = map[string]int{ChainBSC: 3}
		cfg.ScanRange = map[string]int{ChainBSC: 2000}
		cfg.RPC[ChainBase] = "https://mainnet.base.org"
		cfg.RPC[ChainBSC] = "https://bsc-dataseed.binance.org"
		sa := DefaultSharedAddressConfig()
		sa.Enabled = true
		sa.UserCooldownSeconds = 0 // 0 is valid and must NOT be coerced back to 60
		sa.Chains = map[string]CryptoSharedChainConfig{
			"BSC": {
				Enabled:        true,
				ReceiveAddress: "0xABCDEF1234567890ABCDEF1234567890ABCDEF12",
				Tokens:         []string{"usdt", "USDC", "usdt"},
			},
			"base": {
				Enabled:        true,
				ReceiveAddress: "0x1234567890abcdef1234567890abcdef12345678",
				Tokens:         []string{"usdc"},
			},
		}
		cfg.SharedAddress = &sa

		out, err := NormalizeConfig(cfg)
		require.NoError(t, err)
		require.True(t, out.SharedAddressEnabled())
		require.Equal(t, 0, out.SharedAddress.UserCooldownSeconds)
		require.Equal(t, "0xabcdef1234567890abcdef1234567890abcdef12", out.SharedAddress.Chains[ChainBSC].ReceiveAddress)
		require.Equal(t, []string{"USDT", "USDC"}, out.SharedAddress.Chains[ChainBSC].Tokens)
		require.Equal(t, []string{"USDC"}, out.SharedAddress.Chains[ChainBase].Tokens)
		require.Equal(t, 5, out.Confirmations[ChainBase])
		require.Equal(t, 2000, out.ScanRange[ChainBase])
	})

	t.Run("rejects invalid addresses, unsupported tokens, missing RPC, and out-of-bounds thresholds", func(t *testing.T) {
		validChain := map[string]CryptoSharedChainConfig{
			ChainBSC: {
				Enabled:        true,
				ReceiveAddress: "0x1111111111111111111111111111111111111111",
				Tokens:         []string{"USDT"},
			},
		}
		cases := []struct {
			name   string
			mutate func(*CryptoConfig)
		}{
			{"zero address", func(c *CryptoConfig) {
				c.SharedAddress.Chains[ChainBSC] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x0000000000000000000000000000000000000000", Tokens: []string{"USDT"}}
			}},
			{"malformed address", func(c *CryptoConfig) {
				c.SharedAddress.Chains[ChainBSC] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1234", Tokens: []string{"USDT"}}
			}},
			{"unsupported chain solana", func(c *CryptoConfig) {
				c.SharedAddress.Chains["solana"] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1111111111111111111111111111111111111111", Tokens: []string{"USDT"}}
			}},
			{"USDT not allowed on base", func(c *CryptoConfig) {
				c.RPC[ChainBase] = "https://mainnet.base.org"
				c.SharedAddress.Chains[ChainBase] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1111111111111111111111111111111111111111", Tokens: []string{"USDT"}}
			}},
			{"native coin ETH rejected", func(c *CryptoConfig) {
				c.RPC[ChainEthereum] = "https://eth.llamarpc.com"
				c.SharedAddress.Chains[ChainEthereum] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1111111111111111111111111111111111111111", Tokens: []string{"ETH"}}
			}},
			{"enabled chain missing tokens", func(c *CryptoConfig) {
				c.SharedAddress.Chains[ChainBSC] = CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x1111111111111111111111111111111111111111", Tokens: []string{}}
			}},
			{"enabled chain missing RPC when shared_address enabled", func(c *CryptoConfig) {
				delete(c.RPC, ChainBSC)
			}},
			{"invalid amount step", func(c *CryptoConfig) {
				c.SharedAddress.AmountStep = "0.05"
			}},
			{"min_amount below 0.1", func(c *CryptoConfig) {
				c.SharedAddress.MinAmount = 0.05
			}},
			{"max_amount < min_amount", func(c *CryptoConfig) {
				c.SharedAddress.MinAmount = 100
				c.SharedAddress.MaxAmount = 50
			}},
			{"ttl out of bounds", func(c *CryptoConfig) {
				c.SharedAddress.OrderTTLMinutes = 3
			}},
			{"max active orders > 5", func(c *CryptoConfig) {
				c.SharedAddress.MaxActiveOrdersPerUser = 6
			}},
			{"negative user cooldown", func(c *CryptoConfig) {
				c.SharedAddress.UserCooldownSeconds = -1
			}},
			{"slot reuse cooldown < 5", func(c *CryptoConfig) {
				c.SharedAddress.SlotReuseCooldownMinutes = 2
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg := DefaultCryptoConfig()
				cfg.RPC[ChainBSC] = "https://bsc-dataseed.binance.org"
				sa := DefaultSharedAddressConfig()
				sa.Enabled = true
				sa.Chains = map[string]CryptoSharedChainConfig{}
				for k, v := range validChain {
					sa.Chains[k] = v
				}
				cfg.SharedAddress = &sa
				tc.mutate(&cfg)
				_, err := NormalizeConfig(cfg)
				require.Error(t, err, tc.name)
			})
		}
	})
}

func TestSharedOrderExactArithmeticAndSlotAllocationConcurrency(t *testing.T) {
	// 18-decimal BSC precision without float64 drift.
	d, err := parseSharedBaseAmount("50.25")
	require.NoError(t, err)
	raw18, err := decimalAmountToRawUnits(d.Add(decimal.RequireFromString("0.0001")), 18)
	require.NoError(t, err)
	require.Equal(t, "50250100000000000000", raw18.String())

	// Base amount rejects > 2 decimals and malformed inputs.
	for _, bad := range []string{"", "0", "-10", "50.123", "1e2", "NaN", " 50.10 "} {
		if bad == " 50.10 " {
			got, okErr := parseSharedBaseAmount(bad)
			require.NoError(t, okErr)
			require.Equal(t, "50.1", got.String())
			continue
		}
		_, parseErr := parseSharedBaseAmount(bad)
		require.Error(t, parseErr, bad)
	}

	// Non-zero offset probe skips occupied slots and exhausts cleanly after 100.
	base := decimal.NewFromInt(50)
	occupied := make(map[string]struct{})
	seen := make(map[string]bool)
	for i := 0; i < sharedOrderMaxSlotAttempts; i++ {
		payable, raw, allocErr := allocateSharedOrderSlot(base, "0.01", 6, occupied, (i*7)%sharedOrderMaxSlotAttempts)
		require.NoError(t, allocErr)
		require.False(t, payable.Equal(base), "payable amount must never equal raw base amount (offset 0 forbidden)")
		require.False(t, seen[raw.String()], "duplicate slot allocated")
		seen[raw.String()] = true
		occupied[raw.String()] = struct{}{}
	}
	_, _, exhaustErr := allocateSharedOrderSlot(base, "0.01", 6, occupied, 0)
	require.ErrorIs(t, exhaustErr, ErrSharedOrderSlotsExhausted)

	// Concurrent 128-bit order_no generation is race-free and unique.
	const n = 64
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
		require.True(t, strings.HasPrefix(id, "CSU"))
		require.Len(t, id, 35)
		require.False(t, uniq[id])
		uniq[id] = true
	}
}

func TestDepositInfoSharedAddressOnlySkipsHDAssignmentAndWorksWithoutHDWallet(t *testing.T) {
	cfg := DefaultCryptoConfig()
	cfg.Enabled = false
	cfg.RPC[ChainBSC] = "https://bsc-dataseed.binance.org"
	cfg.CreditMultiplier = 7.0
	cfg.CreditBonusPercent = 2
	sa := DefaultSharedAddressConfig()
	sa.Enabled = true
	sa.Chains = map[string]CryptoSharedChainConfig{
		ChainBSC: {
			Enabled:        true,
			ReceiveAddress: "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Tokens:         []string{"USDT", "USDC"},
		},
	}
	cfg.SharedAddress = &sa
	cfg, err := NormalizeConfig(cfg)
	require.NoError(t, err)

	// Service with NIL addresses and NIL HD wallet: DepositInfo must still succeed for shared-only!
	s := &Service{config: cfg}
	info, err := s.DepositInfo(context.Background(), 42)
	require.NoError(t, err)
	require.True(t, info.Enabled)
	require.False(t, info.HDEnabled)
	require.Empty(t, info.Chains)
	require.NotNil(t, info.SharedAddress)
	require.True(t, info.SharedAddress.Enabled)
	require.Equal(t, 10.0, info.SharedAddress.MinAmount)
	require.Equal(t, 5000.0, info.SharedAddress.MaxAmount)
	require.Equal(t, 15, info.SharedAddress.OrderTTLMinutes)
	require.Equal(t, "0.01", info.SharedAddress.AmountStep)
	require.NotNil(t, info.SharedAddress.Rate)
	require.InDelta(t, 7.14, *info.SharedAddress.Rate, 1e-6)
	require.Len(t, info.SharedAddress.Chains, 1)
	require.Equal(t, ChainBSC, info.SharedAddress.Chains[0].Chain)
	require.Equal(t, []string{"USDT", "USDC"}, info.SharedAddress.Chains[0].Tokens)
	require.Equal(t, 3, info.SharedAddress.Chains[0].Confirmations)

	// Verify applyConfigLocked in shared-address-only mode does NOT require HD wallet security!
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")
	svc := &Service{pools: map[string]*rpc.Pool{}}
	fp, err := configFingerprint(cfg)
	require.NoError(t, err)
	require.NoError(t, svc.applyConfigLocked(context.Background(), cfg, fp))
	require.False(t, svc.Config().Enabled)
	require.True(t, svc.Config().SharedAddressEnabled())
}

func TestCreateSharedOrderSQLFlowAndGuards(t *testing.T) {
	makeCfg := func() CryptoConfig {
		cfg := DefaultCryptoConfig()
		cfg.Enabled = false
		cfg.RPC[ChainBSC] = "https://bsc-dataseed.binance.org"
		cfg.CreditMultiplier = 6.7
		sa := DefaultSharedAddressConfig()
		sa.Enabled = true
		sa.UserCooldownSeconds = 60
		sa.Chains = map[string]CryptoSharedChainConfig{
			ChainBSC: {
				Enabled:        true,
				ReceiveAddress: "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				Tokens:         []string{"USDT"},
			},
		}
		cfg.SharedAddress = &sa
		out, err := NormalizeConfig(cfg)
		require.NoError(t, err)
		return out
	}

	t.Run("happy path allocates non-zero slot and freezes rate", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock($1, $2)`)).
			WithArgs(sharedOrderUserLockNamespace, foldLockID(99)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock(hashtext($1))`)).
			WithArgs("bsc|0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa|0x55d398326f99059ff775485246999027b3197955").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT NOW()`)).
			WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(now))
		mock.ExpectExec(`UPDATE crypto_shared_orders`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT COUNT\(\*\)`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`SELECT MAX\(COALESCE\(cancelled_at, expires_at\)\)`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
		mock.ExpectQuery(`SELECT subsite_id FROM users`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
		mock.ExpectQuery(`SELECT payable_raw_units::text`).
			WillReturnRows(sqlmock.NewRows([]string{"payable_raw_units"}))
		mock.ExpectQuery(`INSERT INTO crypto_shared_orders`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(501), now))
		mock.ExpectCommit()

		s := &Service{db: db, config: makeCfg()}
		dto, err := s.CreateSharedOrder(context.Background(), 99, CreateSharedOrderRequest{
			Chain: "bsc", Token: "USDT", Amount: "50",
		})
		require.NoError(t, err)
		require.Equal(t, int64(501), dto.ID)
		require.True(t, strings.HasPrefix(dto.OrderNo, "CSU"))
		require.Equal(t, "50", dto.BaseAmount)
		require.NotEqual(t, "50.00", dto.PayableAmount, "non-zero suffix required")
		require.Equal(t, "6.7", dto.CreditRate)
		require.Equal(t, SharedOrderStatusPending, dto.Status)
		require.Equal(t, 3, dto.RequiredConfirmations)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("enforces max_active_orders_per_user", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1, \$2\)`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtext\(\$1\)\)`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT NOW\(\)`).WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(now))
		mock.ExpectExec(`UPDATE crypto_shared_orders`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT COUNT\(\*\)`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectRollback()

		s := &Service{db: db, config: makeCfg()}
		_, err = s.CreateSharedOrder(context.Background(), 99, CreateSharedOrderRequest{
			Chain: "bsc", Token: "USDT", Amount: "50",
		})
		require.ErrorIs(t, err, ErrSharedOrderActiveLimit)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("enforces user_cooldown_seconds after cancel or expiry", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(\$1, \$2\)`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtext\(\$1\)\)`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT NOW\(\)`).WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(now))
		mock.ExpectExec(`UPDATE crypto_shared_orders`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT COUNT\(\*\)`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(`SELECT MAX\(COALESCE\(cancelled_at, expires_at\)\)`).
			WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(now.Add(-20 * time.Second)))
		mock.ExpectRollback()

		s := &Service{db: db, config: makeCfg()}
		_, err = s.CreateSharedOrder(context.Background(), 99, CreateSharedOrderRequest{
			Chain: "bsc", Token: "USDT", Amount: "50",
		})
		require.ErrorIs(t, err, ErrSharedOrderUserCooldown)
		var coolErr *SharedOrderCooldownError
		require.ErrorAs(t, err, &coolErr)
		require.Equal(t, 40, coolErr.RetryAfterSeconds)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fails closed when OKX C2C rate is unavailable", func(t *testing.T) {
		cfg := makeCfg()
		cfg.CreditRateMode = CreditRateModeOKXC2C
		badOKX := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "down", http.StatusBadGateway)
		}))
		defer badOKX.Close()
		cfg.OKXC2CPriceURL = badOKX.URL

		db, _, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		s := &Service{db: db, config: cfg, usdtRate: usdtrate.New(badOKX.URL)}
		_, err = s.CreateSharedOrder(context.Background(), 99, CreateSharedOrderRequest{
			Chain: "bsc", Token: "USDT", Amount: "50",
		})
		require.ErrorIs(t, err, ErrSharedRateUnavailable)
	})
}

func TestCheckSharedAddressCollisionsRejectsPoolAndDepositAddresses(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	s := &Service{db: db}
	sa := &CryptoSharedAddressConfig{
		Enabled: true,
		Chains: map[string]CryptoSharedChainConfig{
			ChainBSC: {Enabled: true, ReceiveAddress: "0x1111111111111111111111111111111111111111", Tokens: []string{"USDT"}},
		},
	}
	err = s.CheckSharedAddressCollisions(context.Background(), sa)
	require.ErrorIs(t, err, ErrSharedAddressCollision)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCancelUserSharedOrderRefusesConfirming(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT status, expires_at, NOW\(\)`).
		WithArgs(int64(88), int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"status", "expires_at", "now"}).
			AddRow(SharedOrderStatusConfirming, now.Add(10*time.Minute), now))
	mock.ExpectRollback()

	s := &Service{db: db}
	_, err = s.CancelUserSharedOrder(context.Background(), 42, 88)
	require.ErrorIs(t, err, ErrSharedOrderCannotCancel)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAdminConfirmSharedOrderLiveRPCVerificationAndGuards(t *testing.T) {
	const (
		txHash      = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		blockHash   = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		receiveAddr = "0x9999999999999999999999999999999999999999"
		senderAddr  = "0x7777777777777777777777777777777777777777"
		tokenAddr   = "0x55d398326f99059ff775485246999027b3197955" // BSC USDT (18 decimals)
		transferSig = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
	)
	padAddr := func(addr string) string {
		return "0x" + strings.Repeat("0", 24) + strings.TrimPrefix(strings.ToLower(addr), "0x")
	}
	padVal := func(v string) string {
		bi, _ := new(big.Int).SetString(v, 10)
		h := bi.Text(16)
		return "0x" + strings.Repeat("0", 64-len(h)) + h
	}

	orderCreatedAt := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	blockTime := orderCreatedAt.Add(2 * time.Minute)
	rawAmount18 := "50020000000000000000" // exact 50.02 USDT (18 decimals)

	newMockRPC := func(logs []map[string]any, blockTS time.Time, headHex, finalizedHex string) *httptest.Server {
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
				result = "0x38" // BSC 56
			case "eth_getTransactionReceipt":
				result = map[string]any{
					"status":          "0x1",
					"blockNumber":     "0x64", // 100
					"blockHash":       blockHash,
					"transactionHash": txHash,
					"logs":            logs,
				}
			case "eth_getBlockByNumber":
				var tag string
				_ = json.Unmarshal(req.Params[0], &tag)
				if tag == "finalized" {
					result = map[string]any{"number": finalizedHex, "hash": blockHash}
				} else {
					result = map[string]any{
						"number":     "0x64",
						"hash":       blockHash,
						"parentHash": "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
						"timestamp":  "0x" + big.NewInt(blockTS.Unix()).Text(16),
					}
				}
			case "eth_blockNumber":
				result = headHex
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		}))
	}

	matchingLog := func(logIdxHex, val string) map[string]any {
		return map[string]any{
			"address":         tokenAddr,
			"topics":          []string{transferSig, padAddr(senderAddr), padAddr(receiveAddr)},
			"data":            padVal(val),
			"blockNumber":     "0x64",
			"blockHash":       blockHash,
			"transactionHash": txHash,
			"logIndex":        logIdxHex,
			"removed":         false,
		}
	}

	expectOrderLoad := func(mock sqlmock.Sqlmock, status string) {
		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery(`SELECT id, order_no, user_id`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "order_no", "user_id", "chain", "token_symbol", "token_contract", "token_decimals",
				"receive_address", "payable_amount", "payable_raw_units",
				"credit_rate", "credit_base_rate", "credit_bonus_percent",
				"credit_rate_source", "credit_rate_at", "expected_credit", "status",
				"tx_hash", "log_index", "required_confirmations", "expires_at", "created_at",
			}).AddRow(
				int64(10), "CSU001", int64(42), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", rawAmount18,
				"6.7", "6.7", "0",
				"custom", orderCreatedAt, "335.134", status,
				"", -1, 3, orderCreatedAt.Add(15*time.Minute), orderCreatedAt,
			))
	}

	t.Run("settles expired order after live RPC proof and reopens ignored late deposit", func(t *testing.T) {
		srv := newMockRPC([]map[string]any{matchingLog("0x4", rawAmount18)}, blockTime, "0x70", "0x6e")
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()

		expectOrderLoad(mock, SharedOrderStatusExpired)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM crypto_shared_orders`).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, order_id`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "reason", "to_address", "order_id"}).
				AddRow(int64(700), "ignored", SharedDepositReasonExpiredLate, receiveAddr, nil))
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'pending'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE crypto_shared_orders`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		mock.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(8001)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT NOW\(\)`).WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(blockTime))
		mock.ExpectQuery(`SELECT\s+o\.id, o\.order_no`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "order_no", "user_id", "chain", "token_symbol", "token_contract",
				"receive_address", "base_amount", "payable_amount",
				"credit_rate", "credit_base_rate", "credit_bonus_percent",
				"credit_rate_source", "expected_credit", "status",
				"tx_hash", "log_index", "from_address", "block_number",
				"confirmations", "required_confirmations", "manual_confirm_note",
				"expires_at", "paid_at", "cancelled_at", "created_at", "email",
			}).AddRow(
				int64(10), "CSU001", int64(42), ChainBSC, "USDT", tokenAddr,
				receiveAddr, "50", "50.02",
				"6.7", "6.7", "0",
				"custom", "335.134", SharedOrderStatusPaid,
				txHash, 4, senderAddr, int64(100),
				3, 3, "recovered late transfer",
				orderCreatedAt.Add(15*time.Minute), blockTime, nil, orderCreatedAt, "buyer@example.com",
			))
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cred := &fakeSharedCreditor{}
		cfg := DefaultCryptoConfig()
		cfg.RPC[ChainBSC] = srv.URL
		s := &Service{db: db, config: cfg, creditor: cred, pools: map[string]*rpc.Pool{ChainBSC: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}}

		dto, err := s.AdminConfirmSharedOrder(context.Background(), 1, 10, AdminConfirmSharedOrderRequest{
			TxHash: txHash, Note: "recovered late transfer",
		})
		require.NoError(t, err)
		require.Equal(t, SharedOrderStatusPaid, dto.Status)
		require.Equal(t, 4, dto.LogIndex)
		require.Len(t, cred.calls, 1)
		require.Equal(t, int64(42), cred.calls[0].UserID)
		require.InDelta(t, 335.134, cred.calls[0].CreditUSDT, 1e-6)
		require.Equal(t, rawAmount18, cred.calls[0].Amount.String())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects 18-decimal precision mismatch (50.02 + 1 wei)", func(t *testing.T) {
		srv := newMockRPC([]map[string]any{matchingLog("0x4", "50020000000000000001")}, blockTime, "0x70", "0x6e")
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()

		expectOrderLoad(mock, SharedOrderStatusPending)
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cfg := DefaultCryptoConfig()
		cfg.RPC[ChainBSC] = srv.URL
		s := &Service{db: db, config: cfg, creditor: &fakeSharedCreditor{}, pools: map[string]*rpc.Pool{ChainBSC: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}}

		_, err = s.AdminConfirmSharedOrder(context.Background(), 1, 10, AdminConfirmSharedOrderRequest{TxHash: txHash})
		require.ErrorIs(t, err, ErrSharedConfirmTransferMismatch)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects non-final tx", func(t *testing.T) {
		srv := newMockRPC([]map[string]any{matchingLog("0x4", rawAmount18)}, blockTime, "0x65", "0x60")
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()

		expectOrderLoad(mock, SharedOrderStatusPending)
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cfg := DefaultCryptoConfig()
		cfg.RPC[ChainBSC] = srv.URL
		s := &Service{db: db, config: cfg, creditor: &fakeSharedCreditor{}, pools: map[string]*rpc.Pool{ChainBSC: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}}

		_, err = s.AdminConfirmSharedOrder(context.Background(), 1, 10, AdminConfirmSharedOrderRequest{TxHash: txHash})
		require.ErrorIs(t, err, ErrSharedConfirmTxNotFinal)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects pre-order historical tx replay", func(t *testing.T) {
		srv := newMockRPC([]map[string]any{matchingLog("0x4", rawAmount18)}, orderCreatedAt.Add(-5*time.Second), "0x70", "0x6e")
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()

		expectOrderLoad(mock, SharedOrderStatusPending)
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cfg := DefaultCryptoConfig()
		cfg.RPC[ChainBSC] = srv.URL
		s := &Service{db: db, config: cfg, creditor: &fakeSharedCreditor{}, pools: map[string]*rpc.Pool{ChainBSC: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}}

		_, err = s.AdminConfirmSharedOrder(context.Background(), 1, 10, AdminConfirmSharedOrderRequest{TxHash: txHash})
		require.ErrorIs(t, err, ErrSharedConfirmPreOrderTx)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects ambiguous multi-log tx without log_index", func(t *testing.T) {
		srv := newMockRPC([]map[string]any{
			matchingLog("0x4", rawAmount18),
			matchingLog("0x7", rawAmount18),
		}, blockTime, "0x70", "0x6e")
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()

		expectOrderLoad(mock, SharedOrderStatusPending)
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cfg := DefaultCryptoConfig()
		cfg.RPC[ChainBSC] = srv.URL
		s := &Service{db: db, config: cfg, creditor: &fakeSharedCreditor{}, pools: map[string]*rpc.Pool{ChainBSC: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}}

		_, err = s.AdminConfirmSharedOrder(context.Background(), 1, 10, AdminConfirmSharedOrderRequest{TxHash: txHash})
		require.ErrorIs(t, err, ErrSharedConfirmAmbiguousLog)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects already paid order before RPC call", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()

		expectOrderLoad(mock, SharedOrderStatusPaid)
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		s := &Service{db: db, config: DefaultCryptoConfig(), creditor: &fakeSharedCreditor{}}
		_, err = s.AdminConfirmSharedOrder(context.Background(), 1, 10, AdminConfirmSharedOrderRequest{TxHash: txHash})
		require.ErrorIs(t, err, ErrSharedOrderAlreadyPaid)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects own sender hot wallet", func(t *testing.T) {
		srv := newMockRPC([]map[string]any{matchingLog("0x4", rawAmount18)}, blockTime, "0x70", "0x6e")
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()

		expectOrderLoad(mock, SharedOrderStatusPending)
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cfg := DefaultCryptoConfig()
		cfg.RPC[ChainBSC] = srv.URL
		cfg.HotWalletEVM = senderAddr
		s := &Service{db: db, config: cfg, creditor: &fakeSharedCreditor{}, pools: map[string]*rpc.Pool{ChainBSC: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}}

		_, err = s.AdminConfirmSharedOrder(context.Background(), 1, 10, AdminConfirmSharedOrderRequest{TxHash: txHash})
		require.ErrorIs(t, err, ErrSharedConfirmOwnSender)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestDepositNetworkStatusSupportsSharedAddressOnlyPolicy(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	raw := `{"enabled":false,"rpc":{"arbitrum":"https://arb1.arbitrum.io/rpc"},"shared_address":{"enabled":true,"chains":{"arbitrum":{"enabled":true,"receive_address":"0x1111111111111111111111111111111111111111","tokens":["USDT"]}}}}`
	policy, ok := decodeNetworkStatusPolicy(raw, now)
	require.True(t, ok)
	require.True(t, policy.enabled)
	require.Equal(t, []string{ChainArbitrum}, policy.chains)
	require.True(t, policy.explicitChains)
	require.False(t, errors.Is(ErrSharedOrderNotFound, ErrSharedOrderInvalid))
}
