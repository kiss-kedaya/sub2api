//go:build unit

package service

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

func TestPaymentService_CreateOrder_RejectsConcurrentlySoftDeletedUser(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	subID := int64(37)
	user, err := CreateUserSQL(ctx, client, &User{
		Email:        "race-delete-order@example.com",
		PasswordHash: "hash",
		Username:     "race-delete-order",
		Status:       payment.EntityStatusActive,
		SubsiteID:    &subID,
	})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeEasyPay,
		Name:           "EasyPay Race Test",
		Config:         "{}",
		SupportedTypes: "alipay",
		Enabled:        true,
		SortOrder:      1,
	})
	require.NoError(t, err)

	// Simulate the TOCTOU window: CreateOrder's pre-tx userRepo.GetByID returned a stale
	// active user snapshot, and before createOrderInSingleTx acquires users FOR SHARE,
	// SoftDeleteSubsiteUserAtomic commits users.deleted_at = NOW().
	_, err = client.ExecContext(ctx, `UPDATE users SET deleted_at = $1 WHERE id = $2`, time.Now().UTC(), user.ID)
	require.NoError(t, err)

	settingRepo := &paymentConfigSettingRepoStub{
		values: map[string]string{
			SettingPaymentEnabled:                    "true",
			SettingPaymentVisibleMethodAlipayEnabled: "true",
			SettingPaymentVisibleMethodAlipaySource:  VisibleMethodSourceEasyPayAlipay,
		},
	}
	cfgSvc := &PaymentConfigService{
		entClient:   client,
		settingRepo: settingRepo,
	}
	staleUserRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:        user.ID,
			Email:     user.Email,
			Username:  user.Username,
			Status:    payment.EntityStatusActive,
			SubsiteID: &subID,
		},
	}
	svc := &PaymentService{
		entClient:     client,
		configService: cfgSvc,
		userRepo:      staleUserRepo,
		loadBalancer: &staticPaymentOrderTestLB{
			sel: &payment.InstanceSelection{
				InstanceID:     strconv.FormatInt(inst.ID, 10),
				ProviderKey:    payment.TypeEasyPay,
				SupportedTypes: "alipay",
				PaymentMode:    "popup",
				Config: map[string]string{
					"pid":       "m1",
					"pkey":      "secret-test-key",
					"apiBase":   "https://easypay.example.com",
					"notifyUrl": "https://app.example.com/api/v1/payment/webhook/easypay",
				},
			},
		},
	}

	_, err = svc.CreateOrder(ctx, CreateOrderRequest{
		UserID:      user.ID,
		Amount:      25,
		PaymentType: payment.TypeAlipay,
		OrderType:   payment.OrderTypeBalance,
		ClientIP:    "127.0.0.1",
		SrcHost:     "app.example.com",
	})
	require.ErrorIs(t, err, ErrUserNotFound)

	orders, listErr := listPaymentOrdersByUserForTest(ctx, client, user.ID)
	require.NoError(t, listErr)
	require.Empty(t, orders, "soft-deleted user must NOT have any payment_orders row inserted")

	// Also verify loadLiveUserSubsiteIDForRedeemTx rejects a soft-deleted user row instead
	// of silently falling back to the stale pre-tx user snapshot.
	tx, txErr := client.Tx(ctx)
	require.NoError(t, txErr)
	defer func() { _ = tx.Rollback() }()

	_, redeemErr := loadLiveUserSubsiteIDForRedeemTx(ctx, client, tx, user.ID, staleUserRepo.getByIDUser)
	require.ErrorIs(t, redeemErr, ErrUserNotFound)
}
