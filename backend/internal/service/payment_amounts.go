package service

import (
	"math"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/shopspring/decimal"
)

const defaultBalanceRechargeMultiplier = 1.0

func normalizeBalanceRechargeMultiplier(multiplier float64) float64 {
	if math.IsNaN(multiplier) || math.IsInf(multiplier, 0) || multiplier <= 0 {
		return defaultBalanceRechargeMultiplier
	}
	return multiplier
}

// normalizeSubscriptionUSDToCNYRate 将非法值归一为 0（换算关闭）。
// 与余额倍率不同，0 是合法状态：表示订阅保持 price 直付的存量行为。
func normalizeSubscriptionUSDToCNYRate(rate float64) float64 {
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 {
		return 0
	}
	return rate
}

func resolveInstanceRechargeTerms(cfg *PaymentConfig, sel *payment.InstanceSelection) (feeRate, multiplier float64) {
	if cfg != nil {
		feeRate = cfg.RechargeFeeRate
		multiplier = normalizeBalanceRechargeMultiplier(cfg.BalanceRechargeMultiplier)
	} else {
		multiplier = defaultBalanceRechargeMultiplier
	}
	if sel != nil {
		if sel.RechargeFeeRate != nil {
			feeRate = *sel.RechargeFeeRate
		}
		if sel.BalanceRechargeMultiplier != nil {
			multiplier = normalizeBalanceRechargeMultiplier(*sel.BalanceRechargeMultiplier)
		}
	}
	return feeRate, multiplier
}

func calculateCreditedBalance(paymentAmount, multiplier float64) float64 {
	return decimal.NewFromFloat(paymentAmount).
		Mul(decimal.NewFromFloat(normalizeBalanceRechargeMultiplier(multiplier))).
		Round(2).
		InexactFloat64()
}

func calculateGatewayRefundAmount(orderAmount, payAmount, refundAmount float64, currency string) float64 {
	if math.IsNaN(orderAmount) || math.IsInf(orderAmount, 0) ||
		math.IsNaN(payAmount) || math.IsInf(payAmount, 0) ||
		math.IsNaN(refundAmount) || math.IsInf(refundAmount, 0) ||
		orderAmount <= 0 || payAmount <= 0 || refundAmount <= 0 {
		return 0
	}
	fractionDigits := int32(payment.CurrencyMaxFractionDigits(currency))
	// Only snap to 100% payAmount when refundAmount covers the full order amount
	// (allowing sub-cent float noise). Never snap a deliberate partial refund
	// like 19.99 on a 20.00 order to a full gateway refund.
	if refundAmount >= orderAmount-1e-9 {
		return decimal.NewFromFloat(payAmount).Round(fractionDigits).InexactFloat64()
	}
	return decimal.NewFromFloat(payAmount).
		Mul(decimal.NewFromFloat(refundAmount)).
		Div(decimal.NewFromFloat(orderAmount)).
		Round(fractionDigits).
		InexactFloat64()
}
