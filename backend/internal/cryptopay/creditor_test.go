package cryptopay

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

const (
	testRandomOrderIDMin int64 = 1_000_000_000
	testRandomOrderIDMax int64 = 9_999_999_999
)

type memUserRecord struct {
	ID        int64
	SubsiteID *int64
	Email     string
	Username  string
	Balance   float64
}

// memBalanceOrderHost is a thread-safe in-memory BalanceOrderHost for fast
// unit testing of DepositCreditor without importing ent or internal/payment.
type memBalanceOrderHost struct {
	mu          sync.Mutex
	db          *sql.DB
	users       map[int64]*memUserRecord
	ordersByID  map[int64]*BalanceOrder
	ordersByOut map[string]*BalanceOrder
	nextUserID  int64
}

func newMemBalanceOrderHost(db *sql.DB) *memBalanceOrderHost {
	return &memBalanceOrderHost{
		db:          db,
		users:       map[int64]*memUserRecord{},
		ordersByID:  map[int64]*BalanceOrder{},
		ordersByOut: map[string]*BalanceOrder{},
	}
}

func (h *memBalanceOrderHost) addUser(email string) *memUserRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextUserID++
	u := &memUserRecord{ID: h.nextUserID, Email: email}
	h.users[u.ID] = u
	return u
}

func (h *memBalanceOrderHost) user(id int64) memUserRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return *h.users[id]
}

func (h *memBalanceOrderHost) setUsername(id int64, username string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.users[id].Username = username
}

func (h *memBalanceOrderHost) setSubsiteID(id int64, subID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v := subID
	h.users[id].SubsiteID = &v
}

func (h *memBalanceOrderHost) orderCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.ordersByID)
}

func (h *memBalanceOrderHost) allOrders() []*BalanceOrder {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*BalanceOrder, 0, len(h.ordersByID))
	for _, o := range h.ordersByID {
		out = append(out, cloneBalanceOrder(o))
	}
	return out
}

func (h *memBalanceOrderHost) onlyOrder(t *testing.T) *BalanceOrder {
	t.Helper()
	all := h.allOrders()
	require.Len(t, all, 1)
	return all[0]
}

func (h *memBalanceOrderHost) seedOrder(o *BalanceOrder, outTradeNo string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cp := cloneBalanceOrder(o)
	h.ordersByID[cp.ID] = cp
	if outTradeNo != "" {
		h.ordersByOut[outTradeNo] = cp
	}
}

func cloneBalanceOrder(o *BalanceOrder) *BalanceOrder {
	if o == nil {
		return nil
	}
	cp := *o
	if o.SubsiteID != nil {
		v := *o.SubsiteID
		cp.SubsiteID = &v
	}
	if o.ProviderSnapshot != nil {
		cp.ProviderSnapshot = maps.Clone(o.ProviderSnapshot)
	}
	return &cp
}

func (h *memBalanceOrderHost) FindBalanceOrderByOutTradeNo(_ context.Context, outTradeNo string) (*BalanceOrder, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	o, ok := h.ordersByOut[outTradeNo]
	if !ok {
		return nil, false, nil
	}
	return cloneBalanceOrder(o), true, nil
}

func (h *memBalanceOrderHost) LoadBalanceOrderUser(_ context.Context, userID int64) (*BalanceOrderUser, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	u, ok := h.users[userID]
	if !ok {
		return nil, fmt.Errorf("user %d not found", userID)
	}
	var subID *int64
	if u.SubsiteID != nil {
		v := *u.SubsiteID
		subID = &v
	}
	return &BalanceOrderUser{
		ID:        u.ID,
		SubsiteID: subID,
		Email:     u.Email,
		Username:  u.Username,
	}, nil
}

func (h *memBalanceOrderHost) CreateBalanceOrder(_ context.Context, req CreateBalanceOrderRequest) (*BalanceOrder, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.ordersByID[req.ID]; exists {
		return nil, fmt.Errorf("duplicate primary key: %w", ErrBalanceOrderConstraint)
	}
	if _, exists := h.ordersByOut[req.OutTradeNo]; exists {
		return nil, fmt.Errorf("duplicate out_trade_no: %w", ErrBalanceOrderConstraint)
	}
	var subID *int64
	if req.SubsiteID != nil {
		v := *req.SubsiteID
		subID = &v
	}
	o := &BalanceOrder{
		ID:               req.ID,
		UserID:           req.UserID,
		SubsiteID:        subID,
		UserEmail:        req.UserEmail,
		UserName:         req.UserName,
		PaymentType:      req.PaymentType,
		OrderType:        req.OrderType,
		RechargeCode:     req.RechargeCode,
		PaymentTradeNo:   req.PaymentTradeNo,
		Amount:           req.Amount,
		PayAmount:        req.PayAmount,
		Status:           req.Status,
		ProviderSnapshot: maps.Clone(req.ProviderSnapshot),
	}
	if h.db != nil {
		if _, err := h.db.ExecContext(context.Background(),
			`INSERT INTO payment_orders(id, user_id, amount, out_trade_no) VALUES($1, $2, $3, $4)`,
			o.ID, o.UserID, o.Amount, req.OutTradeNo); err != nil {
			return nil, fmt.Errorf("mirror payment_orders row: %w", err)
		}
	}
	h.ordersByID[o.ID] = o
	h.ordersByOut[req.OutTradeNo] = o
	return cloneBalanceOrder(o), nil
}

func (h *memBalanceOrderHost) GetBalanceOrder(_ context.Context, orderID int64) (*BalanceOrder, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	o, ok := h.ordersByID[orderID]
	if !ok {
		return nil, fmt.Errorf("order %d not found", orderID)
	}
	return cloneBalanceOrder(o), nil
}

func (h *memBalanceOrderHost) BalanceOrderIDExists(_ context.Context, orderID int64) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.ordersByID[orderID]
	return ok, nil
}

func (h *memBalanceOrderHost) GenerateBalanceOrderID() (int64, error) {
	span := big.NewInt(testRandomOrderIDMax - testRandomOrderIDMin + 1)
	n, err := rand.Int(rand.Reader, span)
	if err != nil {
		return 0, err
	}
	return testRandomOrderIDMin + n.Int64(), nil
}

func (h *memBalanceOrderHost) ExecuteBalanceFulfillment(_ context.Context, orderID int64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	o, ok := h.ordersByID[orderID]
	if !ok {
		return fmt.Errorf("order %d not found", orderID)
	}
	if o.Status == BalanceOrderStatusCompleted {
		return nil
	}
	if o.Status != BalanceOrderStatusPaid {
		return fmt.Errorf("order %d is %s", orderID, o.Status)
	}
	u, ok := h.users[o.UserID]
	if !ok {
		return fmt.Errorf("user %d not found", o.UserID)
	}
	u.Balance += o.Amount
	o.Status = BalanceOrderStatusCompleted
	return nil
}

func (h *memBalanceOrderHost) RevokeProvisionalDepositCredit(_ context.Context, _ ProvisionalDepositRevocation) (*ProvisionalRevocationResult, error) {
	return nil, nil
}

func newCreditTest(t *testing.T) (*DepositCreditor, *memBalanceOrderHost, ledger.CreditRequest) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE payment_orders (
		id INTEGER PRIMARY KEY, user_id INTEGER, amount REAL, out_trade_no TEXT UNIQUE)`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE deposit_transactions (
		chain TEXT, tx_hash TEXT, log_index INTEGER, order_id INTEGER,
		from_address TEXT, to_address TEXT, token TEXT, amount NUMERIC,
		status TEXT, block_hash TEXT DEFAULT 'original-block',
		provisional INTEGER NOT NULL DEFAULT 0, credited_at TIMESTAMP, revoked_at TIMESTAMP, revoke_reason TEXT,
		UNIQUE(chain, tx_hash, log_index))`)
	require.NoError(t, err)
	host := newMemBalanceOrderHost(db)
	u := host.addUser("credit@example.invalid")
	req := ledger.CreditRequest{UserID: u.ID, Chain: "bsc", TxHash: "0xfixture", LogIndex: 2,
		BlockHash: "original-block", Token: "0xtoken", Amount: big.NewInt(10_000_000), Decimals: 6, CreditUSDT: 67,
		FromAddr: "0xfrom", ToAddr: "0xto"}
	_, err = db.Exec(`INSERT INTO deposit_transactions(chain,tx_hash,log_index,from_address,to_address,token,amount,status,block_hash)
		VALUES($1,$2,$3,$4,$5,$6,$7,'pending',$8)`, req.Chain, req.TxHash, req.LogIndex,
		req.FromAddr, req.ToAddr, req.Token, "10", req.BlockHash)
	require.NoError(t, err)
	c := NewDepositCreditor(host, db)
	return c, host, req
}

// logIndex is block-global. The same transaction can acquire a different
// logIndex when mined again after a reorg; that must not mint a second balance.
func TestReminedTransactionWithDifferentLogIndexCannotCreditAgain(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    string
		clearLink bool
	}{
		{name: "reverted linked", status: "reverted"},
		{name: "reverted link lost", status: "reverted", clearLink: true},
		{name: "pending order link lost", status: "pending", clearLink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, host, req := newCreditTest(t)
			require.NoError(t, c.CreditDeposit(t.Context(), req))
			_, err := c.db.ExecContext(t.Context(), `UPDATE deposit_transactions SET status=$1 WHERE log_index=$2`, tc.status, req.LogIndex)
			require.NoError(t, err) // retain the linked completed order across a reorg / failed status write
			if tc.clearLink {
				_, err = c.db.ExecContext(t.Context(), `UPDATE deposit_transactions SET order_id=NULL WHERE log_index=$1`, req.LogIndex)
				require.NoError(t, err) // order committed but order-link persistence was interrupted
			}
			before := host.user(req.UserID)
			req.LogIndex++
			_, err = c.db.ExecContext(t.Context(), `INSERT INTO deposit_transactions
				(chain,tx_hash,log_index,from_address,to_address,token,amount,status,block_hash)
				VALUES($1,$2,$3,$4,$5,$6,$7,'pending','remined-block')`, req.Chain, req.TxHash, req.LogIndex,
				req.FromAddr, req.ToAddr, req.Token, "12")
			require.NoError(t, err)
			req.BlockHash = "remined-block"
			req.Amount = big.NewInt(12_000_000) // same tx hash, changed execution output after reorg
			require.ErrorIs(t, c.CreditDeposit(t.Context(), req), ledger.ErrReorgedDuplicateTransfer)
			after := host.user(req.UserID)
			require.Equal(t, before.Balance, after.Balance, "one reminted transaction must not fulfill twice")
		})
	}
}

func TestMultipleTransferLogsInSameBlockCanEachCredit(t *testing.T) {
	c, host, req := newCreditTest(t)
	require.NoError(t, c.CreditDeposit(t.Context(), req))
	_, err := c.db.ExecContext(t.Context(), `UPDATE deposit_transactions SET status='credited' WHERE log_index=$1`, req.LogIndex)
	require.NoError(t, err)
	req.LogIndex++
	req.Amount = big.NewInt(20_000_000)
	req.CreditUSDT = 134
	_, err = c.db.ExecContext(t.Context(), `INSERT INTO deposit_transactions
		(chain,tx_hash,log_index,from_address,to_address,token,amount,status,block_hash)
		VALUES($1,$2,$3,$4,$5,$6,$7,'pending',$8)`, req.Chain, req.TxHash, req.LogIndex,
		req.FromAddr, req.ToAddr, req.Token, "20", req.BlockHash)
	require.NoError(t, err)
	require.NoError(t, c.CreditDeposit(t.Context(), req))
	require.Equal(t, 201.0, host.user(req.UserID).Balance)
}

func TestCreditResumesFailedOrderAndFreezesOriginalTerms(t *testing.T) {
	c, host, req := newCreditTest(t)
	c.fulfill = func(context.Context, int64) error { return errors.New("temporary fulfillment outage") }
	require.ErrorContains(t, c.CreditDeposit(t.Context(), req), "temporary fulfillment")
	require.Equal(t, 1, host.orderCount())
	c.fulfill = nil
	// Rates changed during the outage. The already-created 67 balance order
	// must resume, rather than create another order or reprice it to 60.
	req.CreditUSDT = 60
	require.NoError(t, c.CreditDeposit(t.Context(), req))
	require.NoError(t, c.CreditDeposit(t.Context(), req))
	require.Equal(t, 1, host.orderCount())
	require.Equal(t, 67.0, host.user(req.UserID).Balance)
	o := host.onlyOrder(t)
	require.Equal(t, 10.0, o.PayAmount, "token payment and credited balance are different units")
	var linked int64
	require.NoError(t, c.db.QueryRow(`SELECT order_id FROM deposit_transactions`).Scan(&linked))
	require.Equal(t, o.ID, linked)
}

func TestCreditMustPersistOrderLinkBeforeFulfillment(t *testing.T) {
	c, host, req := newCreditTest(t)
	_, err := c.db.Exec(`CREATE TRIGGER reject_link BEFORE UPDATE OF order_id ON deposit_transactions
		BEGIN SELECT RAISE(FAIL, 'link unavailable'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, c.CreditDeposit(t.Context(), req), "link order")
	require.Zero(t, host.user(req.UserID).Balance)
	_, err = c.db.Exec(`DROP TRIGGER reject_link`)
	require.NoError(t, err)
	require.NoError(t, c.CreditDeposit(t.Context(), req))
	require.Equal(t, 1, host.orderCount())
	require.Equal(t, 67.0, host.user(req.UserID).Balance)
}

func TestCreditRejectsMismatchedExistingIdentity(t *testing.T) {
	c, _, req := newCreditTest(t)
	require.NoError(t, c.CreditDeposit(t.Context(), req))
	req.Amount = big.NewInt(11_000_000)
	require.ErrorContains(t, c.CreditDeposit(t.Context(), req), "amount mismatch")
	req.Amount = big.NewInt(10_000_000)
	req.UserID++
	require.ErrorContains(t, c.CreditDeposit(t.Context(), req), "identity mismatch")
}

// A user row may have no username. The order snapshot requires a non-empty
// value, and before this fix an empty one failed the insert, which left the
// deposit pending forever: the money was on-chain but never credited. The
// fallback must be deterministic so a retry produces the same order identity
// and cannot mint a second balance.
func TestCreditUsesDeterministicDisplayNameWhenUsernameEmpty(t *testing.T) {
	creditor, host, req := newCreditTest(t)
	ctx := t.Context()

	host.setUsername(req.UserID, "")

	require.NoError(t, creditor.CreditDeposit(ctx, req))

	order := host.onlyOrder(t)
	require.Equal(t, "user-"+strconv.FormatInt(req.UserID, 10), order.UserName,
		"an empty username must become a deterministic display name")
	require.Equal(t, BalanceOrderStatusCompleted, order.Status)

	// The real username must never be overwritten by the fallback.
	require.Equal(t, "", host.user(req.UserID).Username, "users table must not be modified")
}

// Retrying the same deposit must reuse the same order instead of creating a
// second one, which is what keeps a repeated scan from crediting twice.
func TestCreditWithEmptyUsernameIsIdempotent(t *testing.T) {
	creditor, host, req := newCreditTest(t)
	ctx := t.Context()

	host.setUsername(req.UserID, "")

	require.NoError(t, creditor.CreditDeposit(ctx, req))
	require.NoError(t, creditor.CreditDeposit(ctx, req))

	require.Equal(t, 1, host.orderCount(), "a retry must not create a second order")
	require.InDelta(t, req.CreditUSDT, host.user(req.UserID).Balance, 0.0001, "the balance must be credited exactly once")
}

// A present username must be preserved verbatim.
func TestCreditKeepsExistingUsername(t *testing.T) {
	creditor, host, req := newCreditTest(t)
	ctx := t.Context()

	host.setUsername(req.UserID, "real-user")
	require.NoError(t, creditor.CreditDeposit(ctx, req))

	order := host.onlyOrder(t)
	require.Equal(t, "real-user", order.UserName)
}

// M-3: Crypto deposits from a subsite user MUST propagate users.subsite_id onto payment_orders.subsite_id.
func TestCreditDepositPropagatesUserSubsiteID(t *testing.T) {
	creditor, host, req := newCreditTest(t)
	ctx := t.Context()
	subID := int64(42)

	host.setSubsiteID(req.UserID, subID)
	require.NoError(t, creditor.CreditDeposit(ctx, req))

	order := host.onlyOrder(t)
	require.NotNil(t, order.SubsiteID)
	require.Equal(t, subID, *order.SubsiteID)
}

func TestCreditDepositFreezesCreditRateInSnapshot(t *testing.T) {
	creditor, host, req := newCreditTest(t)
	ctx := t.Context()
	observedAt := time.Date(2026, 12, 2, 12, 15, 0, 0, time.UTC)
	req.CreditUSDT = 66.17
	req.CreditRate = "6.617"
	req.CreditRateSource = CreditRateModeOKXC2C
	req.CreditRateAt = observedAt

	require.NoError(t, creditor.CreditDeposit(ctx, req))

	order := host.onlyOrder(t)
	require.Equal(t, "6.617", order.ProviderSnapshot["credit_rate"])
	require.Equal(t, CreditRateModeOKXC2C, order.ProviderSnapshot["credit_rate_source"])
	require.Equal(t, observedAt.Format(time.RFC3339), order.ProviderSnapshot["credit_rate_at"])
	require.NotContains(t, order.ProviderSnapshot, "credit_base_rate")
	require.NotContains(t, order.ProviderSnapshot, "credit_bonus_percent")
}

func TestCreditDepositFreezesCreditBonusInSnapshot(t *testing.T) {
	creditor, host, req := newCreditTest(t)
	ctx := t.Context()
	observedAt := time.Date(2026, 12, 3, 2, 22, 34, 0, time.UTC)
	req.CreditUSDT = 667.206
	req.CreditRate = "6.67206"
	req.CreditBaseRate = "6.606"
	req.CreditBonusPercent = 1
	req.CreditRateSource = CreditRateModeOKXC2C
	req.CreditRateAt = observedAt

	require.NoError(t, creditor.CreditDeposit(ctx, req))

	order := host.onlyOrder(t)
	require.Equal(t, "6.67206", order.ProviderSnapshot["credit_rate"])
	require.Equal(t, "6.606", order.ProviderSnapshot["credit_base_rate"])
	require.Equal(t, float64(1), order.ProviderSnapshot["credit_bonus_percent"])
	require.Equal(t, CreditRateModeOKXC2C, order.ProviderSnapshot["credit_rate_source"])
	require.Equal(t, observedAt.Format(time.RFC3339), order.ProviderSnapshot["credit_rate_at"])
}

func TestCreditDepositOmitsNonFiniteCreditBonusFromSnapshot(t *testing.T) {
	for _, badBonus := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		creditor, host, req := newCreditTest(t)
		req.CreditUSDT = 67
		req.CreditRate = "6.7"
		req.CreditBonusPercent = badBonus
		req.CreditRateSource = CreditRateModeCustom
		require.NoError(t, creditor.CreditDeposit(t.Context(), req))
		order := host.onlyOrder(t)
		require.NotContains(t, order.ProviderSnapshot, "credit_bonus_percent")
	}
}
