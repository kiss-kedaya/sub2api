package service

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"golang.org/x/sync/errgroup"
)

const (
	defaultPaymentDashboardStatsDays = 30
	maxPaymentDashboardStatsDays     = 365
)

func normalizePaymentDashboardStatsDays(days int) int {
	if days <= 0 {
		return defaultPaymentDashboardStatsDays
	}
	if days > maxPaymentDashboardStatsDays {
		return maxPaymentDashboardStatsDays
	}
	return days
}

func canParallelizePaymentClient(ctx context.Context, client *dbent.Client) bool {
	if client == nil || dbent.TxFromContext(ctx) != nil || client.IsTx() {
		return false
	}
	return client.DB() != nil
}

// --- Dashboard & Analytics ---

func (s *PaymentService) GetDashboardStats(ctx context.Context, days int) (*DashboardStats, error) {
	if s == nil || s.entClient == nil {
		return nil, errors.New("payment service is not initialized")
	}
	days = normalizePaymentDashboardStatsDays(days)
	now := timezone.Now()
	loc := now.Location()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	// Align the SQL window start with the first calendar day included in DailySeries
	// ([todayStart-(days-1), now]) in the configured application timezone.
	windowStart := todayStart.AddDate(0, 0, -(days - 1))
	seriesAnchor := windowStart.AddDate(0, 0, -1)

	// Include PARTIALLY_REFUNDED orders in gross paid revenue stats (using PayAmount
	// only — never PayAmount - RefundAmount, which mixes currency/fee units).
	paidStatuses := []string{
		OrderStatusCompleted,
		OrderStatusPaid,
		OrderStatusRecharging,
		OrderStatusPartiallyRefunded,
	}

	fetchPaidOrders := func(qctx context.Context) (out []*PaymentOrder, err error) {
		rows, err := s.entClient.QueryContext(
			qctx,
			`SELECT id, pay_amount, paid_at, payment_type, user_id, user_email, provider_snapshot
			 FROM payment_orders
			 WHERE status IN ($1, $2, $3, $4) AND paid_at >= $5`,
			paidStatuses[0], paidStatuses[1], paidStatuses[2], paidStatuses[3], windowStart.UTC(),
		)
		if err != nil {
			return nil, err
		}
		defer func() {
			if closeErr := rows.Close(); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}()
		out = make([]*PaymentOrder, 0)
		for rows.Next() {
			var (
				o           PaymentOrder
				paidAt      stdsql.NullTime
				snapshotRaw []byte
			)
			if scanErr := rows.Scan(
				&o.ID,
				&o.PayAmount,
				&paidAt,
				&o.PaymentType,
				&o.UserID,
				&o.UserEmail,
				&snapshotRaw,
			); scanErr != nil {
				return nil, scanErr
			}
			if paidAt.Valid {
				v := paidAt.Time
				o.PaidAt = &v
			}
			if len(snapshotRaw) > 0 && string(snapshotRaw) != "null" {
				if unmarshalErr := json.Unmarshal(snapshotRaw, &o.ProviderSnapshot); unmarshalErr != nil {
					return nil, unmarshalErr
				}
			}
			out = append(out, &o)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return out, nil
	}
	fetchPendingCount := func(qctx context.Context) (int, error) {
		return paymentQueryCount(
			qctx, s.entClient,
			`SELECT COUNT(*) FROM payment_orders WHERE status = $1`,
			OrderStatusPending,
		)
	}

	var (
		orders        []*PaymentOrder
		pendingOrders int
		err           error
	)
	if !canParallelizePaymentClient(ctx, s.entClient) {
		orders, err = fetchPaidOrders(ctx)
		if err != nil {
			return nil, err
		}
		pendingOrders, err = fetchPendingCount(ctx)
		if err != nil {
			return nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			var qErr error
			orders, qErr = fetchPaidOrders(gctx)
			return qErr
		})
		g.Go(func() error {
			var cErr error
			pendingOrders, cErr = fetchPendingCount(gctx)
			return cErr
		})
		if err = g.Wait(); err != nil {
			return nil, err
		}
	}

	st := &DashboardStats{PendingOrders: pendingOrders}
	computeBasicStats(st, orders, todayStart)
	st.DailySeries = buildDailySeries(orders, seriesAnchor, days)
	st.PaymentMethods = buildMethodDistribution(orders)
	st.TopUsers = buildTopUsers(orders)

	return st, nil
}

func computeBasicStats(st *DashboardStats, orders []*PaymentOrder, todayStart time.Time) {
	st.TotalAmount = make(CurrencyAmounts)
	st.TodayAmount = make(CurrencyAmounts)
	st.AvgAmount = make(CurrencyAmounts)
	currencyCounts := make(map[string]int)
	var todayCount int
	for _, o := range orders {
		currency := PaymentOrderCurrency(o)
		st.TotalAmount[currency] += o.PayAmount
		currencyCounts[currency]++
		if o.PaidAt != nil && !o.PaidAt.Before(todayStart) {
			st.TodayAmount[currency] += o.PayAmount
			todayCount++
		}
	}
	st.TotalCount = len(orders)
	st.TodayCount = todayCount
	for currency, totalAmount := range st.TotalAmount {
		st.AvgAmount[currency] = roundAmount(totalAmount / float64(currencyCounts[currency]))
	}
	roundCurrencyAmounts(st.TotalAmount)
	roundCurrencyAmounts(st.TodayAmount)
}

func buildDailySeries(orders []*PaymentOrder, since time.Time, days int) []DailyStats {
	if days <= 0 {
		return []DailyStats{}
	}
	if days > maxPaymentDashboardStatsDays {
		days = maxPaymentDashboardStatsDays
	}
	loc := since.Location()
	if loc == nil {
		loc = timezone.Location()
	}
	sinceLocal := since.In(loc)
	dailyMap := make(map[string]*DailyStats)
	for _, o := range orders {
		if o.PaidAt == nil {
			continue
		}
		date := o.PaidAt.In(loc).Format("2006-01-02")
		ds, ok := dailyMap[date]
		if !ok {
			ds = &DailyStats{Date: date, Amount: make(CurrencyAmounts)}
			dailyMap[date] = ds
		}
		ds.Amount[PaymentOrderCurrency(o)] += o.PayAmount
		ds.Count++
	}
	series := make([]DailyStats, 0, days)
	for i := 0; i < days; i++ {
		date := sinceLocal.AddDate(0, 0, i+1).Format("2006-01-02")
		if ds, ok := dailyMap[date]; ok {
			roundCurrencyAmounts(ds.Amount)
			series = append(series, *ds)
		} else {
			series = append(series, DailyStats{Date: date, Amount: make(CurrencyAmounts)})
		}
	}
	return series
}

func buildMethodDistribution(orders []*PaymentOrder) []PaymentMethodStat {
	methodMap := make(map[string]*PaymentMethodStat)
	for _, o := range orders {
		ms, ok := methodMap[o.PaymentType]
		if !ok {
			ms = &PaymentMethodStat{Type: o.PaymentType, Amount: make(CurrencyAmounts)}
			methodMap[o.PaymentType] = ms
		}
		ms.Amount[PaymentOrderCurrency(o)] += o.PayAmount
		ms.Count++
	}
	methods := make([]PaymentMethodStat, 0, len(methodMap))
	for _, ms := range methodMap {
		roundCurrencyAmounts(ms.Amount)
		methods = append(methods, *ms)
	}
	sort.Slice(methods, func(i, j int) bool {
		return methods[i].Type < methods[j].Type
	})
	return methods
}

func buildTopUsers(orders []*PaymentOrder) TopUsersByCurrency {
	userMap := make(map[string]map[int64]*TopUserStat)
	for _, o := range orders {
		currency := PaymentOrderCurrency(o)
		users, ok := userMap[currency]
		if !ok {
			users = make(map[int64]*TopUserStat)
			userMap[currency] = users
		}
		us, ok := users[o.UserID]
		if !ok {
			us = &TopUserStat{UserID: o.UserID, Email: o.UserEmail}
			users[o.UserID] = us
		}
		us.Amount += o.PayAmount
	}
	result := make(TopUsersByCurrency, len(userMap))
	for currency, users := range userMap {
		userList := make([]*TopUserStat, 0, len(users))
		for _, us := range users {
			us.Amount = roundAmount(us.Amount)
			userList = append(userList, us)
		}
		sort.Slice(userList, func(i, j int) bool {
			return userList[i].Amount > userList[j].Amount
		})
		limit := topUsersLimit
		if len(userList) < limit {
			limit = len(userList)
		}
		result[currency] = make([]TopUserStat, 0, limit)
		for i := 0; i < limit; i++ {
			result[currency] = append(result[currency], *userList[i])
		}
	}
	return result
}

func roundCurrencyAmounts(amounts CurrencyAmounts) {
	for currency, amount := range amounts {
		amounts[currency] = roundAmount(amount)
	}
}

func roundAmount(amount float64) float64 {
	return math.Round(amount*100) / 100
}

// --- Audit Logs ---

func (s *PaymentService) writeAuditLog(ctx context.Context, oid int64, action, op string, detail map[string]any) {
	if s == nil || s.entClient == nil {
		return
	}
	dj, _ := json.Marshal(detail)
	_, err := CreatePaymentAuditLog(ctx, s.entClient, &PaymentAuditLog{
		OrderID:  strconv.FormatInt(oid, 10),
		Action:   action,
		Detail:   string(dj),
		Operator: op,
	})
	if err != nil {
		slog.Error("audit log failed", "orderID", oid, "action", action, "error", err)
	}
}

func (s *PaymentService) GetOrderAuditLogs(ctx context.Context, oid int64) ([]*PaymentAuditLog, error) {
	return queryPaymentAuditLogRows(
		ctx, s.entClient,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 ORDER BY created_at ASC`,
		strconv.FormatInt(oid, 10),
	)
}
