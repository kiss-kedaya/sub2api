package cryptopayhost

import (
	"context"
	"fmt"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// EntBalanceOrderHost implements cryptopay.BalanceOrderHost using the main
// site's Ent PaymentOrder/User models, payment random order IDs, and
// PaymentService fulfillment & provisional revocation pipelines.
type EntBalanceOrderHost struct {
	entClient *dbent.Client
	payments  *service.PaymentService
}

var _ cryptopay.BalanceOrderHost = (*EntBalanceOrderHost)(nil)

func NewEntBalanceOrderHost(entClient *dbent.Client, payments *service.PaymentService) *EntBalanceOrderHost {
	return &EntBalanceOrderHost{entClient: entClient, payments: payments}
}

func toBalanceOrder(o *service.PaymentOrder) *cryptopay.BalanceOrder {
	if o == nil {
		return nil
	}
	return &cryptopay.BalanceOrder{
		ID:               o.ID,
		UserID:           o.UserID,
		SubsiteID:        o.SubsiteID,
		UserEmail:        o.UserEmail,
		UserName:         o.UserName,
		PaymentType:      o.PaymentType,
		OrderType:        o.OrderType,
		RechargeCode:     o.RechargeCode,
		PaymentTradeNo:   o.PaymentTradeNo,
		Amount:           o.Amount,
		PayAmount:        o.PayAmount,
		Status:           o.Status,
		ProviderSnapshot: o.ProviderSnapshot,
	}
}

func (h *EntBalanceOrderHost) FindBalanceOrderByOutTradeNo(ctx context.Context, outTradeNo string) (*cryptopay.BalanceOrder, bool, error) {
	if h == nil || h.entClient == nil {
		return nil, false, fmt.Errorf("ent client unavailable")
	}
	order, err := service.GetPaymentOrderByOutTradeNo(ctx, h.entClient, outTradeNo)
	if err != nil {
		if service.IsPaymentSQLNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return toBalanceOrder(order), true, nil
}

func (h *EntBalanceOrderHost) LoadBalanceOrderUser(ctx context.Context, userID int64) (*cryptopay.BalanceOrderUser, error) {
	if h == nil || h.entClient == nil {
		return nil, fmt.Errorf("ent client unavailable")
	}
	user, err := service.GetUserByIDSQL(ctx, h.entClient, userID)
	if err != nil {
		return nil, err
	}
	return &cryptopay.BalanceOrderUser{
		ID:        user.ID,
		SubsiteID: user.SubsiteID,
		Email:     user.Email,
		Username:  user.Username,
	}, nil
}

func (h *EntBalanceOrderHost) CreateBalanceOrder(ctx context.Context, req cryptopay.CreateBalanceOrderRequest) (*cryptopay.BalanceOrder, error) {
	if h == nil || h.entClient == nil {
		return nil, fmt.Errorf("ent client unavailable")
	}
	providerKey := req.ProviderKey
	paidAt := req.PaidAt
	order, err := service.CreatePaymentOrder(ctx, h.entClient, &service.PaymentOrder{
		ID:               req.ID,
		UserID:           req.UserID,
		SubsiteID:        req.SubsiteID,
		UserEmail:        req.UserEmail,
		UserName:         req.UserName,
		Amount:           req.Amount,
		PayAmount:        req.PayAmount,
		FeeRate:          req.FeeRate,
		RechargeCode:     req.RechargeCode,
		OutTradeNo:       req.OutTradeNo,
		PaymentType:      req.PaymentType,
		PaymentTradeNo:   req.PaymentTradeNo,
		OrderType:        req.OrderType,
		ProviderKey:      &providerKey,
		Status:           req.Status,
		PaidAt:           &paidAt,
		ExpiresAt:        req.ExpiresAt,
		ClientIP:         req.ClientIP,
		SrcHost:          req.SrcHost,
		ProviderSnapshot: req.ProviderSnapshot,
	})
	if err != nil {
		if service.IsPaymentSQLConstraintError(err) {
			return nil, fmt.Errorf("%w: %w", cryptopay.ErrBalanceOrderConstraint, err)
		}
		return nil, err
	}
	return toBalanceOrder(order), nil
}

func (h *EntBalanceOrderHost) GetBalanceOrder(ctx context.Context, orderID int64) (*cryptopay.BalanceOrder, error) {
	if h == nil || h.entClient == nil {
		return nil, fmt.Errorf("ent client unavailable")
	}
	order, err := service.GetPaymentOrderByID(ctx, h.entClient, orderID)
	if err != nil {
		return nil, err
	}
	return toBalanceOrder(order), nil
}

func (h *EntBalanceOrderHost) BalanceOrderIDExists(ctx context.Context, orderID int64) (bool, error) {
	if h == nil || h.entClient == nil {
		return false, fmt.Errorf("ent client unavailable")
	}
	return service.PaymentOrderIDExists(ctx, h.entClient, orderID)
}

func (h *EntBalanceOrderHost) GenerateBalanceOrderID() (int64, error) {
	return payment.GenerateRandomOrderID()
}

func (h *EntBalanceOrderHost) ExecuteBalanceFulfillment(ctx context.Context, orderID int64) error {
	if h == nil || h.payments == nil {
		return fmt.Errorf("fulfillment unavailable")
	}
	return h.payments.ExecuteBalanceFulfillment(ctx, orderID)
}

func (h *EntBalanceOrderHost) RevokeProvisionalDepositCredit(ctx context.Context, in cryptopay.ProvisionalDepositRevocation) (*cryptopay.ProvisionalRevocationResult, error) {
	if h == nil || h.payments == nil {
		return nil, nil
	}
	res, err := h.payments.RevokeProvisionalDepositCredit(ctx, service.ProvisionalDepositRevocation{
		Chain:        in.Chain,
		TxHash:       in.TxHash,
		LogIndex:     in.LogIndex,
		RevokeReason: in.RevokeReason,
	})
	if err != nil || res == nil {
		return nil, err
	}
	return &cryptopay.ProvisionalRevocationResult{
		Revoked: res.Revoked,
		UserID:  res.UserID,
		Amount:  res.Amount,
	}, nil
}
