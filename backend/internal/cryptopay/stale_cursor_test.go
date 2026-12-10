package cryptopay

import (
	"database/sql/driver"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type timeWindowArg struct {
	min, max time.Time
}

func (a timeWindowArg) Match(v driver.Value) bool {
	ts, ok := v.(time.Time)
	if !ok {
		return false
	}
	return !ts.Before(a.min) && !ts.After(a.max)
}

func TestNewlyEnabledScanChains(t *testing.T) {
	t.Run("single chain re-enabled", func(t *testing.T) {
		before := CryptoConfig{Enabled: true, Chains: []string{ChainBSC, ChainEthereum, ChainPolygon}}
		after := CryptoConfig{Enabled: true, Chains: []string{ChainBSC, ChainEthereum, ChainPolygon, ChainPlasma}}
		require.Equal(t, []string{ChainPlasma}, NewlyEnabledScanChains(before, after))
	})

	t.Run("unchanged chains returns empty", func(t *testing.T) {
		cfg := CryptoConfig{Enabled: true, Chains: []string{ChainBSC, ChainPolygon}}
		require.Empty(t, NewlyEnabledScanChains(cfg, cfg))
	})

	t.Run("disabling chain returns empty", func(t *testing.T) {
		before := CryptoConfig{Enabled: true, Chains: []string{ChainBSC, ChainPlasma}}
		after := CryptoConfig{Enabled: true, Chains: []string{ChainBSC}}
		require.Empty(t, NewlyEnabledScanChains(before, after))
	})

	t.Run("whole channel re-enabled returns all configured EVM chains", func(t *testing.T) {
		before := CryptoConfig{Enabled: false, Chains: []string{ChainBSC, ChainPlasma}}
		after := CryptoConfig{Enabled: true, Chains: []string{ChainBSC, ChainPlasma}}
		require.Equal(t, []string{ChainBSC, ChainPlasma}, NewlyEnabledScanChains(before, after))
	})

	t.Run("shared address chain newly enabled", func(t *testing.T) {
		addr := "0x1111111111111111111111111111111111111111"
		before := CryptoConfig{Enabled: false}
		after := CryptoConfig{
			Enabled: false,
			SharedAddress: &CryptoSharedAddressConfig{
				Enabled: true,
				Chains: map[string]CryptoSharedChainConfig{
					ChainPlasma: {Enabled: true, ReceiveAddress: addr, Tokens: []string{"USDT"}},
				},
			},
		}
		require.Equal(t, []string{ChainPlasma}, NewlyEnabledScanChains(before, after))
	})
}

func TestResetStaleReenabledCursors(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	svc := &Service{db: db}
	svc.monitor().init()
	svc.monitor().record(ChainPlasma, 36_943_614, 39_938_032)
	svc.monitor().record(ChainBSC, 138_548_000, 138_548_100)
	svc.monitor().cursorMissingFor(ChainPlasma, false)

	// Strictly verify the atomic TX: 72h cutoff, exact block-scan keys only
	// (preserving wallet-security:*, native-txlist:*, security-gaps:*, fresh <72h
	// plasma rows, and unrelated chains such as bsc), pending-deposit guard,
	// and handoff of the previous screened watermark via security-reset-from:plasma.
	expectedExact := pq.Array([]string{
		"plasma",
		"recent-replay:plasma",
	})
	beforeCall := time.Now().Add(-StaleReenabledCursorAge).Add(-2 * time.Second)
	afterWindow := time.Now().Add(-StaleReenabledCursorAge).Add(10 * time.Second)
	staleAt := time.Now().Add(-35 * 24 * time.Hour)
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)DELETE FROM crypto_scan_cursors\s+WHERE chain = ANY\(\$2\)\s+AND \(updated_at < \$1.*AND NOT EXISTS \(\s+SELECT 1 FROM deposit_transactions dt\s+WHERE dt\.status = 'pending'`).
		WithArgs(timeWindowArg{min: beforeCall, max: afterWindow}, expectedExact).
		WillReturnRows(sqlmock.NewRows([]string{"chain", "last_block", "updated_at"}).
			AddRow("plasma", int64(36_943_614), staleAt).
			AddRow("recent-replay:plasma", int64(36_887_506), staleAt))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors .*GREATEST`).
		WithArgs(scanner.SecurityResetFromPrefix+"plasma", int64(36_943_614)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, svc.ResetStaleReenabledCursors(t.Context(), []string{"plasma", "plasma", "solana", "unknown"}))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, svc.monitor().window(ChainPlasma), "cached rate samples must be cleared after stale cursor reset")
	require.Len(t, svc.monitor().window(ChainBSC), 1, "unrelated chain samples must survive")
}

func TestResetStaleReenabledCursorsRespectsReadOnly(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "false")
	svc := &Service{}
	require.ErrorIs(t, svc.ResetStaleReenabledCursors(t.Context(), []string{ChainPlasma}), mode.ErrReadOnly)
}

func TestChainMonitorRejectsPreResetObservationAfterClear(t *testing.T) {
	var mon chainMonitor
	mon.init()
	base := time.Unix(1_700_000_000, 0)
	mon.now = func() time.Time { return base }

	genBefore := mon.chainGeneration(ChainPlasma)
	mon.clearChain(ChainPlasma)
	genAfter := mon.chainGeneration(ChainPlasma)
	require.Greater(t, genAfter, genBefore)

	// A status probe that read cursors before clearChain must not recreate the ring.
	mon.recordIfGen(ChainPlasma, genBefore, 36_943_614, 39_938_032)
	require.Empty(t, mon.window(ChainPlasma))

	// A fresh observation taken at the new generation is accepted normally.
	mon.recordIfGen(ChainPlasma, genAfter, 39_938_000, 39_938_032)
	require.Len(t, mon.window(ChainPlasma), 1)
}
