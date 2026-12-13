package cryptopayhost

import (
	"context"
	"fmt"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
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

func toBalanceOrder(o *dbent.PaymentOrder) *cryptopay.BalanceOrder {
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
	order, err := h.entClient.PaymentOrder.Query().Where(paymentorder.OutTradeNoEQ(outTradeNo)).Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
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
	user, err := h.entClient.User.Get(ctx, userID)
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
	order, err := h.entClient.PaymentOrder.Create().
		SetID(req.ID).
		SetUserID(req.UserID).
		SetNillableSubsiteID(req.SubsiteID).
		SetUserEmail(req.UserEmail).
		SetUserName(req.UserName).
		SetAmount(req.Amount).
		SetPayAmount(req.PayAmount).
		SetFeeRate(req.FeeRate).
		SetRechargeCode(req.RechargeCode).
		SetOutTradeNo(req.OutTradeNo).
		SetPaymentType(req.PaymentType).
		SetPaymentTradeNo(req.PaymentTradeNo).
		SetOrderType(req.OrderType).
		SetProviderKey(req.ProviderKey).
		SetStatus(req.Status).
		SetPaidAt(req.PaidAt).
		SetExpiresAt(req.ExpiresAt).
		SetClientIP(req.ClientIP).
		SetSrcHost(req.SrcHost).
		SetProviderSnapshot(req.ProviderSnapshot).
		Save(ctx)
	if err != nil {
		if dbent.IsConstraintError(err) {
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
	order, err := h.entClient.PaymentOrder.Get(ctx, orderID)
	if err != nil {
		return nil, err
	}
	return toBalanceOrder(order), nil
}

func (h *EntBalanceOrderHost) BalanceOrderIDExists(ctx context.Context, orderID int64) (bool, error) {
	if h == nil || h.entClient == nil {
		return false, fmt.Errorf("ent client unavailable")
	}
	return h.entClient.PaymentOrder.Query().Where(paymentorder.IDEQ(orderID)).Exist(ctx)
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
