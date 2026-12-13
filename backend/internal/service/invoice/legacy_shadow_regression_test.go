//go:build unit

package invoice

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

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
