//go:build unit

package invoice

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestH01_SubsiteRedeemCodeBlockedFromVATInvoicing(t *testing.T) {
	rate := RedeemInvoiceBalanceRate{BalancePerCNY: decimal.NewFromInt(1)}

	t.Run("IsPaymentOrCryptoShadowRedeemCode blocks subsite source_ref variants", func(t *testing.T) {
		require.True(t, IsPaymentOrCryptoShadowRedeemCode("", "SUBR1234", "subsite:10:fund:balance:issue:1"))
		require.True(t, IsPaymentOrCryptoShadowRedeemCode("", "SUBR1234", "  SUBSITE:7:fund:commission:ref  "))
		require.True(t, IsPaymentOrCryptoShadowRedeemCode("", "SUBR1234", "subsite:0"))
		require.False(t, IsPaymentOrCryptoShadowRedeemCode("", "MAIN1234", ""))
		require.False(t, IsPaymentOrCryptoShadowRedeemCode("", "MAIN1234", "admin_batch:1"))
	})

	t.Run("ValidateRedeemCodeForInvoice rejects subsite_id > 0 on matching subsite tenant", func(t *testing.T) {
		rc := InvoiceEligibleRedeemCode{
			ID:        201,
			UserID:    42,
			HasUsedBy: true,
			Type:      RedeemTypeBalance,
			Value:     decimal.NewFromInt(50),
			Status:    StatusUsed,
			SubsiteID: 10,
		}
		_, err := ValidateRedeemCodeForInvoice(42, 10, rc, rate, true)
		require.ErrorIs(t, err, ErrRedeemTypeUnsupported)
	})

	t.Run("ValidateRedeemCodeForInvoice rejects subsite source_ref even if subsite_id is 0", func(t *testing.T) {
		rc := InvoiceEligibleRedeemCode{
			ID:        202,
			UserID:    7,
			HasUsedBy: true,
			Type:      RedeemTypeBalance,
			Value:     decimal.NewFromInt(50),
			Status:    StatusUsed,
			SubsiteID: 0,
			SourceRef: "  Subsite:10:fund:balance:ref1  ",
		}
		_, err := ValidateRedeemCodeForInvoice(7, 0, rc, rate, true)
		require.ErrorIs(t, err, ErrRedeemTypeUnsupported)
	})

	t.Run("ValidateRedeemCodeForInvoice preserves cross-tenant ErrInvoiceDisabled before type check", func(t *testing.T) {
		rc := InvoiceEligibleRedeemCode{
			ID:        203,
			UserID:    42,
			HasUsedBy: true,
			Type:      RedeemTypeBalance,
			Value:     decimal.NewFromInt(50),
			Status:    StatusUsed,
			SubsiteID: 20,
		}
		_, err := ValidateRedeemCodeForInvoice(42, 10, rc, rate, true)
		require.ErrorIs(t, err, ErrInvoiceDisabled)
	})

	t.Run("ValidateRedeemCodeForInvoice still allows main-site balance redeem code", func(t *testing.T) {
		rc := InvoiceEligibleRedeemCode{
			ID:        204,
			UserID:    7,
			HasUsedBy: true,
			Type:      RedeemTypeBalance,
			Value:     decimal.NewFromInt(100),
			Status:    StatusUsed,
			SubsiteID: 0,
			SourceRef: "",
		}
		cny, err := ValidateRedeemCodeForInvoice(7, 0, rc, rate, true)
		require.NoError(t, err)
		require.True(t, cny.Equal(decimal.NewFromInt(100)))
	})
}
