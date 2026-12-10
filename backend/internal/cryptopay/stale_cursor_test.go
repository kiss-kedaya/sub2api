package cryptopay

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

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
	svc.monitor().cursorMissingFor(ChainPlasma, false)

	expectedExact := pq.Array([]string{
		"plasma",
		"recent-replay:plasma",
		"wallet-security:plasma",
		"native-txlist:out:plasma",
	})
	expectedLike := pq.Array([]string{
		"native-txlist:in:plasma:%",
	})
	staleAt := time.Now().Add(-35 * 24 * time.Hour)
	mock.ExpectQuery(`DELETE FROM crypto_scan_cursors`).
		WithArgs(sqlmock.AnyArg(), expectedExact, expectedLike).
		WillReturnRows(sqlmock.NewRows([]string{"chain", "last_block", "updated_at"}).
			AddRow("plasma", int64(36_943_614), staleAt).
			AddRow("recent-replay:plasma", int64(36_887_506), staleAt))

	require.NoError(t, svc.ResetStaleReenabledCursors(t.Context(), []string{"plasma", "plasma", "solana", "unknown"}))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, svc.monitor().window(ChainPlasma), "cached rate samples must be cleared after stale cursor reset")
}

func TestResetStaleReenabledCursorsRespectsReadOnly(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "false")
	svc := &Service{}
	require.ErrorIs(t, svc.ResetStaleReenabledCursors(t.Context(), []string{ChainPlasma}), mode.ErrReadOnly)
}
