package cryptopay

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func okxC2CFixturePayload(prices ...string) []byte {
	type order struct {
		Price string `json:"price"`
	}
	sell := make([]order, 0, len(prices))
	for _, price := range prices {
		sell = append(sell, order{Price: price})
	}
	raw, err := json.Marshal(map[string]any{
		"code": 0,
		"msg":  "",
		"data": map[string]any{"sell": sell},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func TestNormalizeConfigCreditRateModesAndBounds(t *testing.T) {
	cfg, err := NormalizeConfig(CryptoConfig{})
	require.NoError(t, err)
	require.Equal(t, CreditRateModeCustom, cfg.CreditRateMode)
	require.Equal(t, usdtrate.DefaultOKXC2CURL, cfg.OKXC2CPriceURL)
	require.Equal(t, 6.7, cfg.CreditMultiplier)

	okxCfg, err := NormalizeConfig(CryptoConfig{
		CreditRateMode:   "  OKX_C2C ",
		CreditMultiplier: 7.12,
		OKXC2CPriceURL:   "  https://mirror.example.com/okx/books  ",
	})
	require.NoError(t, err)
	require.Equal(t, CreditRateModeOKXC2C, okxCfg.CreditRateMode)
	require.Equal(t, 7.12, okxCfg.CreditMultiplier)
	require.Equal(t, "https://mirror.example.com/okx/books", okxCfg.OKXC2CPriceURL)

	for _, bad := range []CryptoConfig{
		{CreditRateMode: "binance_c2c"},
		{CreditMultiplier: -1},
		{CreditMultiplier: 1000.01},
		{CreditMultiplier: math.NaN()},
		{CreditMultiplier: math.Inf(1)},
		{OKXC2CPriceURL: "http://www.okx.com/v3/c2c/tradingOrders/books"},
		{OKXC2CPriceURL: "https://127.0.0.1/books"},
		{OKXC2CPriceURL: "https://169.254.169.254/latest/meta-data"},
		{OKXC2CPriceURL: "https://metadata.google.internal/books"},
		{OKXC2CPriceURL: "https://2130706433/books"},
	} {
		_, err := NormalizeConfig(bad)
		require.Error(t, err, "invalid credit rate config must be rejected: %+v", bad)
	}
}

func TestConfigPatchAppliesCreditRateFieldsWithoutClobberingOmitted(t *testing.T) {
	base := DefaultCryptoConfig()
	base.CreditMultiplier = 6.88
	base.CreditRateMode = CreditRateModeOKXC2C
	base.OKXC2CPriceURL = "https://mirror.example.com/okx/books"

	// Unrelated patch keeps all credit rate fields intact.
	minAmt := 2.0
	unchanged := CryptoConfigPatch{CreditMinAmount: &minAmt}.Apply(base)
	require.Equal(t, 6.88, unchanged.CreditMultiplier)
	require.Equal(t, CreditRateModeOKXC2C, unchanged.CreditRateMode)
	require.Equal(t, "https://mirror.example.com/okx/books", unchanged.OKXC2CPriceURL)

	// Explicit patch updates them.
	mode := CreditRateModeCustom
	mult := 7.05
	url := "https://mirror2.example.com/books"
	updated := CryptoConfigPatch{
		CreditRateMode:   &mode,
		CreditMultiplier: &mult,
		OKXC2CPriceURL:   &url,
	}.Apply(base)
	require.Equal(t, CreditRateModeCustom, updated.CreditRateMode)
	require.Equal(t, 7.05, updated.CreditMultiplier)
	require.Equal(t, "https://mirror2.example.com/books", updated.OKXC2CPriceURL)
}

func TestServiceCreditRatePreviewAndDepositInfoOKXC2C(t *testing.T) {
	restore := usdtrate.SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	var hits atomic.Int32
	var price atomic.Int32
	price.Store(1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		switch price.Load() {
		case 1:
			// Lowest 10: 6.61 x3 + 6.62 x7 => 6.617
			_, _ = w.Write(okxC2CFixturePayload(
				"6.90", "6.62", "6.61", "6.62", "6.62", "6.61",
				"6.62", "6.62", "6.62", "6.61", "6.62", "6.80",
			))
		case 2:
			_, _ = w.Write(okxC2CFixturePayload("6.70", "6.72"))
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	t.Cleanup(srv.Close)

	cfg := depositInfoConfig()
	cfg.CreditRateMode = CreditRateModeOKXC2C
	cfg.OKXC2CPriceURL = srv.URL
	s := &Service{config: cfg}

	// Custom override preview does not call OKX.
	customPreview := s.CreditRatePreview(t.Context(), CreditRateModeCustom, false)
	require.Equal(t, CreditRateModeCustom, customPreview.Mode)
	require.Equal(t, CreditRateModeOKXC2C, customPreview.ConfiguredMode)
	require.NotNil(t, customPreview.EffectiveRate)
	require.Equal(t, 6.7, *customPreview.EffectiveRate)
	require.EqualValues(t, 0, hits.Load())

	// OKX C2C preview fetches and caches lowest-10 average.
	p1 := s.CreditRatePreview(t.Context(), "", false)
	require.Equal(t, CreditRateModeOKXC2C, p1.Mode)
	require.Empty(t, p1.Error)
	require.NotNil(t, p1.EffectiveRate)
	require.InDelta(t, 6.617, *p1.EffectiveRate, 1e-9)
	require.False(t, p1.Cached)
	require.Equal(t, 10, p1.SampleCount)
	require.Equal(t, 12, p1.TotalOrders)
	require.Len(t, p1.SamplePrices, 10)
	require.EqualValues(t, 1, hits.Load())

	// Second call hits 10-minute cache.
	p2 := s.CreditRatePreview(t.Context(), CreditRateModeOKXC2C, false)
	require.True(t, p2.Cached)
	require.NotNil(t, p2.EffectiveRate)
	require.InDelta(t, 6.617, *p2.EffectiveRate, 1e-9)
	require.EqualValues(t, 1, hits.Load())

	// DepositInfo attaches cached OKX C2C rate to stablecoins only, leaving ETH market_priced.
	info := buildDepositInfo(cfg, depositInfoAssigned())
	require.Equal(t, CreditRateModeOKXC2C, info.RateSource)
	require.Nil(t, depositInfoAsset(t, info, ChainEthereum, "USDT").Rate, "buildDepositInfo must not inject custom rate in okx_c2c mode")
	s.attachCreditRate(t.Context(), cfg, info)
	usdt := depositInfoAsset(t, info, ChainEthereum, "USDT")
	require.NotNil(t, usdt.Rate)
	require.InDelta(t, 6.617, *usdt.Rate, 1e-9)
	require.NotEmpty(t, info.RateUpdatedAt)
	eth := depositInfoAsset(t, info, ChainEthereum, "ETH")
	require.True(t, eth.MarketPriced)
	require.Nil(t, eth.Rate)
	require.EqualValues(t, 1, hits.Load())

	// Force refresh fetches new price.
	price.Store(2)
	p3 := s.CreditRatePreview(t.Context(), CreditRateModeOKXC2C, true)
	require.Empty(t, p3.Error)
	require.False(t, p3.Cached)
	require.NotNil(t, p3.EffectiveRate)
	require.InDelta(t, 6.71, *p3.EffectiveRate, 1e-9)
	require.EqualValues(t, 2, hits.Load())

	// Unreachable OKX on fresh provider leaves DepositInfo stablecoin Rate nil gracefully.
	price.Store(3)
	sFail := &Service{config: cfg}
	failInfo := buildDepositInfo(cfg, depositInfoAssigned())
	sFail.attachCreditRate(t.Context(), cfg, failInfo)
	require.Nil(t, depositInfoAsset(t, failInfo, ChainEthereum, "USDT").Rate)
	require.Equal(t, CreditRateModeOKXC2C, failInfo.RateSource)
}

func TestCreditBonusPercentNormalizationMathPreviewAndAdapter(t *testing.T) {
	restore := usdtrate.SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	// Bounds and -0 normalization.
	negZero := math.Copysign(0, -1)
	normZero, err := NormalizeConfig(CryptoConfig{CreditBonusPercent: negZero})
	require.NoError(t, err)
	require.Equal(t, 0.0, normZero.CreditBonusPercent)
	require.False(t, math.Signbit(normZero.CreditBonusPercent))

	normOne, err := NormalizeConfig(CryptoConfig{CreditBonusPercent: 1.5})
	require.NoError(t, err)
	require.Equal(t, 1.5, normOne.CreditBonusPercent)

	normMax, err := NormalizeConfig(CryptoConfig{CreditBonusPercent: 100})
	require.NoError(t, err)
	require.Equal(t, 100.0, normMax.CreditBonusPercent)

	for _, bad := range []float64{-0.01, -1, 100.01, 500, math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err := NormalizeConfig(CryptoConfig{CreditBonusPercent: bad})
		require.Error(t, err, "invalid bonus percent must fail: %v", bad)
	}

	// Patch preserves omitted bonus and applies explicit updates (including reset to 0).
	base := DefaultCryptoConfig()
	base.CreditBonusPercent = 1.0
	minAmt := 2.0
	kept := CryptoConfigPatch{CreditMinAmount: &minAmt}.Apply(base)
	require.Equal(t, 1.0, kept.CreditBonusPercent)
	zero := 0.0
	cleared := CryptoConfigPatch{CreditBonusPercent: &zero}.Apply(base)
	require.Equal(t, 0.0, cleared.CreditBonusPercent)

	// Exact decimal math: 6.606 * 1.01 = 6.67206; 6.7 * 1.01 = 6.767.
	require.Equal(t, "6.67206", ApplyCreditBonus(decimal.RequireFromString("6.606"), 1).String())
	require.Equal(t, "6.767", ApplyCreditBonus(decimal.RequireFromString("6.7"), 1).String())
	require.Equal(t, "6.606", ApplyCreditBonus(decimal.RequireFromString("6.606"), 0).String())
	require.Equal(t, "6.606", ApplyCreditBonus(decimal.RequireFromString("6.606"), -5).String())
	require.Equal(t, "6.606", ApplyCreditBonus(decimal.RequireFromString("6.606"), 101).String())
	require.InDelta(t, 6.67206, ApplyCreditBonusFloat(6.606, 1), 1e-12)

	// End-to-end with OKX C2C feed returning average 6.606 (6.60 x4 + 6.61 x6) and +1% bonus.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(okxC2CFixturePayload(
			"6.60", "6.60", "6.60", "6.60", "6.61", "6.61", "6.61", "6.61", "6.61", "6.61",
		))
	}))
	t.Cleanup(srv.Close)

	cfg := depositInfoConfig()
	cfg.CreditMultiplier = 6.7
	cfg.CreditBonusPercent = 1
	cfg.CreditRateMode = CreditRateModeOKXC2C
	cfg.OKXC2CPriceURL = srv.URL
	s := &Service{config: cfg}

	// Custom mode preview reflects +1% bonus (6.7 -> 6.767).
	customPreview := s.CreditRatePreview(t.Context(), CreditRateModeCustom, false)
	require.Equal(t, 1.0, customPreview.BonusPercent)
	require.NotNil(t, customPreview.BaseRate)
	require.Equal(t, 6.7, *customPreview.BaseRate)
	require.NotNil(t, customPreview.EffectiveRate)
	require.InDelta(t, 6.767, *customPreview.EffectiveRate, 1e-9)

	// OKX C2C mode preview reflects +1% bonus (6.606 -> 6.67206).
	okxPreview := s.CreditRatePreview(t.Context(), CreditRateModeOKXC2C, false)
	require.Empty(t, okxPreview.Error)
	require.Equal(t, 1.0, okxPreview.BonusPercent)
	require.NotNil(t, okxPreview.BaseRate)
	require.InDelta(t, 6.606, *okxPreview.BaseRate, 1e-9)
	require.NotNil(t, okxPreview.EffectiveRate)
	require.InDelta(t, 6.67206, *okxPreview.EffectiveRate, 1e-9)

	// Ledger adapter quotes full-precision effective rate + base rate + bonus metadata.
	ledgerQuote, err := s.liveCreditRateProvider(cfg).Quote(t.Context())
	require.NoError(t, err)
	require.Equal(t, "6.67206", ledgerQuote.Rate.String())
	require.Equal(t, "6.606", ledgerQuote.BaseRate.String())
	require.Equal(t, 1.0, ledgerQuote.BonusPercent)

	// User DepositInfo carries boosted stablecoin rate + bonus_percent while leaving ETH market_priced.
	info := buildDepositInfo(cfg, depositInfoAssigned())
	require.Equal(t, 1.0, info.BonusPercent)
	s.attachCreditRate(t.Context(), cfg, info)
	usdt := depositInfoAsset(t, info, ChainEthereum, "USDT")
	require.NotNil(t, usdt.Rate)
	require.InDelta(t, 6.67206, *usdt.Rate, 1e-9)
	eth := depositInfoAsset(t, info, ChainEthereum, "ETH")
	require.True(t, eth.MarketPriced)
	require.Nil(t, eth.Rate)

	// Custom mode DepositInfo also carries boosted rate (6.7 -> 6.767) and bonus_percent.
	customCfg := cfg
	customCfg.CreditRateMode = CreditRateModeCustom
	customInfo := buildDepositInfo(customCfg, depositInfoAssigned())
	require.Equal(t, 1.0, customInfo.BonusPercent)
	customUSDT := depositInfoAsset(t, customInfo, ChainEthereum, "USDT")
	require.NotNil(t, customUSDT.Rate)
	require.InDelta(t, 6.767, *customUSDT.Rate, 1e-9)

	// Sub-display-precision bonus (< 0.00005%) normalizes to 0 so UI never shows "+0%".
	tinyCfg, err := NormalizeConfig(CryptoConfig{CreditBonusPercent: 0.00004})
	require.NoError(t, err)
	require.Equal(t, 0.0, tinyCfg.CreditBonusPercent)
	require.Equal(t, 0.0, (CryptoConfig{CreditBonusPercent: 0.00004}).EffectiveCreditBonusPercent())
	require.Equal(t, "6.625", ApplyCreditBonus(decimal.RequireFromString("6.625"), 0.00004).String())

	// Exact decimal shift & half-away-from-zero midpoint parity with frontend BigInt helper.
	require.Equal(t, "6.658125", ApplyCreditBonus(decimal.RequireFromString("6.625"), 0.5).String())
	require.InDelta(t, 6.658125, ApplyCreditBonusFloat(6.625, 0.5), 1e-12)
	require.InDelta(t, 6.628313, ApplyCreditBonusFloat(6.625, 0.05), 1e-12)
	// Tiny valid positive rates must never be rounded down to zero.
	require.InDelta(t, 0.000002, ApplyCreditBonusFloat(0.000002, 1), 1e-12)
	require.InDelta(t, 0.000000202, ApplyCreditBonusFloat(0.0000002, 1), 1e-15)

	// Unvalidated in-memory configs with non-finite CreditMultiplier must never panic.
	for _, badMult := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, -1} {
		badOKX := depositInfoConfig()
		badOKX.CreditRateMode = CreditRateModeOKXC2C
		badOKX.CreditMultiplier = badMult
		badOKX.CreditBonusPercent = 1
		require.NotPanics(t, func() {
			info := buildDepositInfo(badOKX, depositInfoAssigned())
			require.Nil(t, depositInfoAsset(t, info, ChainEthereum, "USDT").Rate)
		})

		badCustom := depositInfoConfig()
		badCustom.CreditRateMode = CreditRateModeCustom
		badCustom.CreditMultiplier = badMult
		badCustom.CreditBonusPercent = 1
		require.NotPanics(t, func() {
			info := buildDepositInfo(badCustom, depositInfoAssigned())
			usdt := depositInfoAsset(t, info, ChainEthereum, "USDT")
			require.NotNil(t, usdt.Rate)
			require.InDelta(t, 6.767, *usdt.Rate, 1e-9)
		})

		_, qErr := newLedgerCreditRateProvider(badCustom, nil).Quote(t.Context())
		require.Error(t, qErr)
	}
}
