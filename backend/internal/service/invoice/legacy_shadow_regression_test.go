//go:build unit

package invoice

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type memShadowFinderRepo struct {
	*memInvoiceRepo
	shadowIDs map[int64]bool
	shadowErr error
	calledIDs []int64
}

func (m *memShadowFinderRepo) FindPaymentShadowRedeemCodeIDs(_ context.Context, _ int64, ids []int64) (map[int64]bool, error) {
	m.calledIDs = append([]int64(nil), ids...)
	if m.shadowErr != nil {
		return nil, m.shadowErr
	}
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if m.shadowIDs[id] {
			out[id] = true
		}
	}
	return out, nil
}

func TestLegacyPaymentOrCryptoShadowBalanceRedeemRejectedFromInvoice(t *testing.T) {
	ctx := context.Background()
	settingRepo := newMemInvoiceSettingRepo()
	settingRepo.vals[SettingKeyInvoiceEnabled] = "true"
	memRepo := newMemInvoiceRepo()
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(memRepo, settingRepo, nil, nil, encKey)

	enriched, err := svc.EnrichRedeemHistoryForUser(ctx, 7, []RedeemCodeSnapshot{
		{
			ID:         401,
			Code:       "PAY-7-1700000000",
			CodePrefix: "PAY-",
			Type:       RedeemTypeBalance,
			Value:      100,
			Status:     StatusUsed,
		},
		{
			ID:         402,
			Code:       "crypto-deadbeef01",
			CodePrefix: "crypto-",
			Type:       RedeemTypeBalance,
			Value:      50,
			Status:     StatusUsed,
		},
		{
			ID:         403,
			Code:       "GIFT-CARD-100",
			CodePrefix: "GIFT",
			Type:       RedeemTypeBalance,
			Value:      25,
			Status:     StatusUsed,
		},
	})
	require.NoError(t, err)
	require.False(t, enriched[401].InvoiceEligible, "legacy PAY-* shadow redeem_code (type=balance) must not be marked invoice_eligible")
	require.False(t, enriched[402].InvoiceEligible, "legacy crypto-* shadow redeem_code (type=balance) must not be marked invoice_eligible")
	require.True(t, enriched[403].InvoiceEligible, "genuine balance redeem code must remain invoice_eligible")
}

func TestScrubbedPaymentShadowBalanceRedeemGuard(t *testing.T) {
	ctx := context.Background()
	require.True(t, IsScrubbedPaymentShadowCandidate("scrubbed-35212", "", ""))
	require.True(t, IsScrubbedPaymentShadowCandidate("  SCRUBBED-99  ", " ", ""))
	require.False(t, IsScrubbedPaymentShadowCandidate("scrubbed-35212", "GIFT1234", ""))
	require.False(t, IsScrubbedPaymentShadowCandidate("scrubbed-35212", "", "admin_batch:1"))
	require.False(t, IsScrubbedPaymentShadowCandidate("GIFT-100", "", ""))

	rate := RedeemInvoiceBalanceRate{BalancePerCNY: decimal.NewFromInt(1)}
	_, err := ValidateRedeemCodeForInvoice(7, 0, InvoiceEligibleRedeemCode{
		ID:            35212,
		UserID:        7,
		HasUsedBy:     true,
		Code:          "scrubbed-35212",
		Type:          RedeemTypeBalance,
		Value:         decimal.NewFromInt(10),
		Status:        StatusUsed,
		PaymentShadow: true,
	}, rate, true)
	require.ErrorIs(t, err, ErrRedeemTypeUnsupported)

	settingRepo := newMemInvoiceSettingRepo()
	settingRepo.vals[SettingKeyInvoiceEnabled] = "true"
	shadowRepo := &memShadowFinderRepo{
		memInvoiceRepo: newMemInvoiceRepo(),
		shadowIDs:      map[int64]bool{35212: true},
	}
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(shadowRepo, settingRepo, nil, nil, encKey)

	enriched, err := svc.EnrichRedeemHistoryForUser(ctx, 7, []RedeemCodeSnapshot{
		{ID: 35212, Code: "scrubbed-35212", Type: RedeemTypeBalance, Value: 10, Status: StatusUsed},
		{ID: 35213, Code: "scrubbed-35213", Type: RedeemTypeBalance, Value: 20, Status: StatusUsed},
		{ID: 35214, Code: "GIFT-CARD-100", CodePrefix: "GIFT", Type: RedeemTypeBalance, Value: 30, Status: StatusUsed},
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{35212, 35213}, shadowRepo.calledIDs)
	require.False(t, enriched[35212].InvoiceEligible, "scrubbed payment shadow must be excluded from invoicing")
	require.True(t, enriched[35213].InvoiceEligible, "genuine scrubbed redeem code must remain eligible")
	require.True(t, enriched[35214].InvoiceEligible, "normal redeem code must remain eligible")

	// Fail closed if shadow lookup fails.
	shadowRepo.shadowErr = errors.New("db unavailable")
	_, err = svc.EnrichRedeemHistoryForUser(ctx, 7, []RedeemCodeSnapshot{
		{ID: 35212, Code: "scrubbed-35212", Type: RedeemTypeBalance, Value: 10, Status: StatusUsed},
	})
	require.Error(t, err)
}
