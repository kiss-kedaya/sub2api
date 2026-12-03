//go:build unit

package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func newHandlerTestEntClient(t *testing.T) *dbent.Client {
	t.Helper()
	dbName := fmt.Sprintf(
		"file:%s?mode=memory&cache=shared",
		strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()),
	)
	db, err := sql.Open("sqlite", dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

type r3HandlerBonusRedeemRepo struct {
	mu          sync.Mutex
	nextID      int64
	codes       map[int64]*service.RedeemCode
	byHash      map[string]*service.RedeemCode
	useCalls    int
	issueCalls  int
	revokeCalls int
}

func newR3HandlerBonusRedeemRepo() *r3HandlerBonusRedeemRepo {
	return &r3HandlerBonusRedeemRepo{
		nextID: 1,
		codes:  make(map[int64]*service.RedeemCode),
		byHash: make(map[string]*service.RedeemCode),
	}
}

func hashCodeHex(raw string) string {
	sum := sha256.Sum256([]byte(service.NormalizeRedeemCode(raw)))
	return hex.EncodeToString(sum[:])
}

func (r *r3HandlerBonusRedeemRepo) IssueSubsiteBonusRedeemCodesAtomic(_ context.Context, input service.SubsiteIssueBonusRedeemCodesInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.issueCalls++
	now := time.Now().UTC()
	val, _ := input.UnitValue.Float64()
	for _, item := range input.Codes {
		id := r.nextID
		r.nextID++
		sid := input.SubsiteID
		raw := item.Code
		prefix := item.CodePrefix
		if prefix == "" {
			prefix = raw
			if len(prefix) > 12 {
				prefix = prefix[:12]
			}
		}
		h := item.CodeHash
		if h == "" {
			h = hashCodeHex(raw)
		}
		rc := &service.RedeemCode{
			ID:         id,
			Code:       raw,
			CodeHash:   h,
			CodePrefix: prefix,
			Type:       service.RedeemTypeSubsiteBonus,
			Value:      val,
			Status:     service.StatusUnused,
			Notes:      item.Notes,
			ExpiresAt:  item.ExpiresAt,
			SubsiteID:  &sid,
			CreatedAt:  now,
		}
		r.codes[id] = rc
		r.byHash[rc.CodeHash] = rc
	}
	return nil
}

func (r *r3HandlerBonusRedeemRepo) RevokeUnusedSubsiteBonusRedeemCodeAtomic(_ context.Context, subsiteID, codeID int64) (*service.SubsiteRedeemCodeSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revokeCalls++
	rc, ok := r.codes[codeID]
	if !ok || rc.SubsiteID == nil || *rc.SubsiteID != subsiteID {
		return nil, service.ErrRedeemCodeNotFound
	}
	if rc.Status != service.StatusUnused {
		return nil, service.ErrRedeemCodeUsed
	}
	rc.Status = service.StatusRevoked
	return &service.SubsiteRedeemCodeSummary{
		ID:         rc.ID,
		CodePrefix: rc.Code[:12],
		Value:      rc.Value,
		Status:     rc.Status,
		Notes:      rc.Notes,
		ExpiresAt:  rc.ExpiresAt,
		CreatedAt:  rc.CreatedAt,
	}, nil
}

type r3HandlerSubsiteRepoCombined struct {
	*r1r2HandlerSubsiteRepo
	*r3HandlerBonusRedeemRepo
}

func (r *r3HandlerSubsiteRepoCombined) ListSubsiteRedeemCodes(_ context.Context, subsiteID int64, filter service.SubsiteRedeemCodeFilter) ([]service.SubsiteRedeemCodeSummary, *pagination.PaginationResult, error) {
	r.r3HandlerBonusRedeemRepo.mu.Lock()
	defer r.r3HandlerBonusRedeemRepo.mu.Unlock()
	items := make([]service.SubsiteRedeemCodeSummary, 0)
	for _, rc := range r.codes {
		if rc.SubsiteID == nil || *rc.SubsiteID != subsiteID {
			continue
		}
		if filter.CodeType != "" && rc.Type != filter.CodeType {
			continue
		}
		if filter.ExcludeCodeType != "" && rc.Type == filter.ExcludeCodeType {
			continue
		}
		if filter.Status != "" && rc.Status != filter.Status {
			continue
		}
		prefix := rc.Code
		if len(prefix) > 12 {
			prefix = prefix[:12]
		}
		items = append(items, service.SubsiteRedeemCodeSummary{
			ID:         rc.ID,
			CodePrefix: prefix,
			Value:      rc.Value,
			Status:     rc.Status,
			Notes:      rc.Notes,
			ExpiresAt:  rc.ExpiresAt,
			UsedBy:     rc.UsedBy,
			UsedAt:     rc.UsedAt,
			CreatedAt:  rc.CreatedAt,
		})
	}
	return items, &pagination.PaginationResult{Total: int64(len(items)), Page: filter.Page, PageSize: filter.Limit()}, nil
}

type r3HandlerBonusRepo struct {
	mu      sync.Mutex
	wallets map[[2]int64]*service.SubsiteBonusWallet
	ledger  []service.SubsiteBonusLedgerEntry
}

func newR3HandlerBonusRepo() *r3HandlerBonusRepo {
	return &r3HandlerBonusRepo{
		wallets: make(map[[2]int64]*service.SubsiteBonusWallet),
	}
}

func (r *r3HandlerBonusRepo) GetWallet(_ context.Context, subsiteID, userID int64) (*service.SubsiteBonusWallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.wallets[[2]int64{subsiteID, userID}]; ok {
		cp := *w
		return &cp, nil
	}
	return &service.SubsiteBonusWallet{SubsiteID: subsiteID, UserID: userID}, nil
}

func (r *r3HandlerBonusRepo) GetBalance(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error) {
	w, err := r.GetWallet(ctx, subsiteID, userID)
	if err != nil {
		return decimal.Zero, err
	}
	return w.Balance, nil
}

func (r *r3HandlerBonusRepo) CreditFromRedeemAtomic(_ context.Context, input service.SubsiteBonusCreditInput) (*service.SubsiteBonusMutationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := [2]int64{input.SubsiteID, input.UserID}
	w, ok := r.wallets[k]
	if !ok {
		w = &service.SubsiteBonusWallet{SubsiteID: input.SubsiteID, UserID: input.UserID}
		r.wallets[k] = w
	}
	before := w.Balance
	after := before.Add(input.Amount)
	w.Balance = after
	w.TotalRedeemed = w.TotalRedeemed.Add(input.Amount)
	id := int64(len(r.ledger) + 1)
	rcID := input.RedeemCodeID
	r.ledger = append(r.ledger, service.SubsiteBonusLedgerEntry{
		ID:            id,
		SubsiteID:     input.SubsiteID,
		UserID:        input.UserID,
		Action:        service.SubsiteBonusActionRedeem,
		Amount:        input.Amount,
		BalanceBefore: before,
		BalanceAfter:  after,
		RedeemCodeID:  &rcID,
		Remark:        input.Remark,
		CreatedAt:     time.Now().UTC(),
	})
	return &service.SubsiteBonusMutationResult{
		Applied:       true,
		Deducted:      input.Amount,
		BalanceBefore: before,
		BalanceAfter:  after,
		LedgerID:      id,
	}, nil
}

func (r *r3HandlerBonusRepo) DebitForConsumptionAtomic(_ context.Context, _ service.SubsiteBonusDebitInput) (*service.SubsiteBonusMutationResult, error) {
	panic("unexpected DebitForConsumptionAtomic")
}

func (r *r3HandlerBonusRepo) ListLedger(_ context.Context, filter service.SubsiteBonusLedgerFilter) ([]service.SubsiteBonusLedgerEntry, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.SubsiteBonusLedgerEntry, 0)
	for _, item := range r.ledger {
		if item.SubsiteID == filter.SubsiteID && item.UserID == filter.UserID {
			out = append(out, item)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: filter.Params.Page, PageSize: filter.Params.Limit()}, nil
}

type r3HandlerRedeemRepo struct {
	service.RedeemCodeRepository
	store *r3HandlerBonusRedeemRepo
}

func (r *r3HandlerRedeemRepo) GetByID(_ context.Context, id int64) (*service.RedeemCode, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	rc, ok := r.store.codes[id]
	if !ok {
		return nil, service.ErrRedeemCodeNotFound
	}
	cp := *rc
	return &cp, nil
}

func (r *r3HandlerRedeemRepo) GetByCode(_ context.Context, code string) (*service.RedeemCode, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	rc, ok := r.store.byHash[hashCodeHex(code)]
	if !ok {
		return nil, service.ErrRedeemCodeNotFound
	}
	cp := *rc
	return &cp, nil
}

func (r *r3HandlerRedeemRepo) Use(_ context.Context, id, userID int64) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	r.store.useCalls++
	rc, ok := r.store.codes[id]
	if !ok || rc.Status != service.StatusUnused {
		return service.ErrRedeemCodeUsed
	}
	now := time.Now().UTC()
	rc.Status = service.StatusUsed
	rc.UsedBy = &userID
	rc.UsedAt = &now
	return nil
}

type r3HandlerUserRepo struct {
	*r1r2HandlerUserRepo
}

func (r *r3HandlerUserRepo) UpdateBalance(_ context.Context, _ int64, _ float64) error {
	panic("subsite bonus redeem must never update users.balance")
}

func (r *r3HandlerUserRepo) GetUserAvatar(_ context.Context, _ int64) (*service.UserAvatar, error) {
	return nil, nil
}

func (r *r3HandlerUserRepo) ListUserAuthIdentities(_ context.Context, _ int64) ([]service.UserAuthIdentityRecord, error) {
	return nil, nil
}

func TestHandlers_R3_FrozenContracts_BonusCodes_Redeem_BonusOverview_And_AuthMe(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subID := int64(10)
	baseSubRepo := newR1R2HandlerSubsiteRepo()
	baseSubRepo.subsites[subID] = &service.Subsite{
		ID:          subID,
		OwnerUserID: 1,
		Status:      service.SubsiteStatusActive,
	}
	baseSubRepo.wallets[subID] = &service.SubsiteWallet{SubsiteID: subID, AvailableCommission: 50}
	bonusCodeStore := newR3HandlerBonusRedeemRepo()
	combinedRepo := &r3HandlerSubsiteRepoCombined{
		r1r2HandlerSubsiteRepo:   baseSubRepo,
		r3HandlerBonusRedeemRepo: bonusCodeStore,
	}
	bonusRepo := newR3HandlerBonusRepo()
	userRepo := &r3HandlerUserRepo{
		r1r2HandlerUserRepo: &r1r2HandlerUserRepo{
			users: map[int64]*service.User{
				1:   {ID: 1, Role: service.RoleUser, Email: "owner@test.com", Status: service.StatusActive, Balance: 80},
				101: {ID: 101, Role: service.RoleUser, Email: "subuser@test.com", Status: service.StatusActive, Balance: 5, SubsiteID: &subID},
				202: {ID: 202, Role: service.RoleUser, Email: "main@test.com", Status: service.StatusActive, Balance: 15},
			},
		},
	}

	subSvc := service.NewSubsiteService(combinedRepo, nil, nil, nil, nil, nil)
	subSvc.SetBonusRepository(bonusRepo)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)
	adminHandler := NewSubsiteAdminHandler(consoleSvc)
	subsiteHandler := NewSubsiteHandler(subSvc, &config.Config{})
	subsiteHandler.SetConsoleService(consoleSvc)

	// 1. SubsiteAdmin: issue & list & revoke bonus redeem codes
	rAdmin := gin.New()
	rAdmin.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1})
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, baseSubRepo.subsites[subID])
		c.Next()
	})
	rAdmin.POST("/subsite-admin/bonus-redeem-codes", adminHandler.CreateBonusRedeemCodes)
	rAdmin.GET("/subsite-admin/bonus-redeem-codes", adminHandler.ListBonusRedeemCodes)
	rAdmin.POST("/subsite-admin/bonus-redeem-codes/:id/revoke", adminHandler.RevokeBonusRedeemCode)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/subsite-admin/bonus-redeem-codes", bytes.NewBufferString(`{"value":12.5,"count":2,"notes":"promo"}`))
	req.Header.Set("Content-Type", "application/json")
	rAdmin.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var issueResp struct {
		Code int `json:"code"`
		Data struct {
			Codes []string `json:"codes"`
			Count int      `json:"count"`
			Value float64  `json:"value"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &issueResp))
	require.Equal(t, 2, issueResp.Data.Count)
	require.InDelta(t, 12.5, issueResp.Data.Value, 1e-9)
	require.Len(t, issueResp.Data.Codes, 2)
	require.Contains(t, issueResp.Data.Codes[0], "SBNS-")
	// Zero cost to owner
	require.InDelta(t, 80.0, userRepo.users[1].Balance, 1e-9)
	require.InDelta(t, 50.0, baseSubRepo.wallets[subID].AvailableCommission, 1e-9)

	// List bonus redeem codes
	w = httptest.NewRecorder()
	rAdmin.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/subsite-admin/bonus-redeem-codes?page=1&page_size=20", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var listResp struct {
		Data struct {
			Items []struct {
				ID         int64   `json:"id"`
				CodePrefix string  `json:"code_prefix"`
				Value      float64 `json:"value"`
				Status     string  `json:"status"`
				Notes      string  `json:"notes"`
			} `json:"items"`
			Total    int64 `json:"total"`
			Page     int   `json:"page"`
			PageSize int   `json:"page_size"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	require.Equal(t, int64(2), listResp.Data.Total)
	require.Equal(t, 1, listResp.Data.Page)
	require.Equal(t, 20, listResp.Data.PageSize)
	require.Len(t, listResp.Data.Items, 2)
	require.Equal(t, "promo", listResp.Data.Items[0].Notes)

	// Revoke code #2
	w = httptest.NewRecorder()
	rAdmin.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/subsite-admin/bonus-redeem-codes/2/revoke", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var revokeResp struct {
		Data struct {
			Code struct {
				ID     int64  `json:"id"`
				Status string `json:"status"`
			} `json:"code"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &revokeResp))
	require.Equal(t, int64(2), revokeResp.Data.Code.ID)
	require.Equal(t, service.StatusRevoked, revokeResp.Data.Code.Status)
	require.InDelta(t, 50.0, baseSubRepo.wallets[subID].AvailableCommission, 1e-9)

	// 2. Redeem code #1 via POST /api/v1/redeem
	redeemSvc := service.NewRedeemService(&r3HandlerRedeemRepo{store: bonusCodeStore}, userRepo, nil, nil, nil, newHandlerTestEntClient(t), nil, nil)
	redeemSvc.SetSubsiteBonusRepository(bonusRepo)
	redeemHandler := NewRedeemHandler(redeemSvc)

	rUser := gin.New()
	rUser.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 101})
		c.Next()
	})
	rUser.POST("/redeem", redeemHandler.Redeem)
	rUser.GET("/user/subsite-bonus", subsiteHandler.GetMySubsiteBonus)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/redeem", bytes.NewBufferString(`{"code":"`+issueResp.Data.Codes[0]+`"}`))
	req.Header.Set("Content-Type", "application/json")
	rUser.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var redeemResp struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &redeemResp))
	require.Equal(t, "bonus", redeemResp.Data["type"])
	require.InDelta(t, 12.5, redeemResp.Data["value"], 1e-9)
	require.InDelta(t, 12.5, redeemResp.Data["new_bonus_balance"], 1e-9)
	_, hasLegacyBonusBal := redeemResp.Data["new_subsite_bonus_balance"]
	require.False(t, hasLegacyBonusBal, "new_subsite_bonus_balance must be omitted under zero-trace contract")
	_, hasSubID := redeemResp.Data["subsite_id"]
	require.False(t, hasSubID, "subsite_id must be omitted under zero-trace contract")
	_, hasNewBal := redeemResp.Data["new_balance"]
	require.False(t, hasNewBal, "new_balance must be omitted for bonus redeem")
	require.InDelta(t, 5.0, userRepo.users[101].Balance, 1e-9)

	// 3. GET /api/v1/user/subsite-bonus
	w = httptest.NewRecorder()
	rUser.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/user/subsite-bonus?page=1&page_size=20", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var bonusOverviewResp struct {
		Data struct {
			SubsiteID     *int64  `json:"subsite_id"`
			Balance       float64 `json:"balance"`
			TotalRedeemed float64 `json:"total_redeemed"`
			TotalConsumed float64 `json:"total_consumed"`
			Ledger        struct {
				Items    []service.SubsiteBonusLedgerEntry `json:"items"`
				Total    int64                             `json:"total"`
				Page     int                               `json:"page"`
				PageSize int                               `json:"page_size"`
			} `json:"ledger"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bonusOverviewResp))
	require.NotContains(t, w.Body.String(), `"subsite_id"`)
	require.Nil(t, bonusOverviewResp.Data.SubsiteID)
	require.InDelta(t, 12.5, bonusOverviewResp.Data.Balance, 1e-9)
	require.InDelta(t, 12.5, bonusOverviewResp.Data.TotalRedeemed, 1e-9)
	require.InDelta(t, 0.0, bonusOverviewResp.Data.TotalConsumed, 1e-9)
	require.Equal(t, int64(1), bonusOverviewResp.Data.Ledger.Total)
	require.Len(t, bonusOverviewResp.Data.Ledger.Items, 1)

	// 4. GET /api/v1/auth/me includes neutral bonus_balance for subsite user & omits for main user
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	authHandler := NewAuthHandler(&config.Config{}, nil, userSvc, nil, nil, nil, nil, nil)
	authHandler.subsiteService = subSvc

	rAuth := gin.New()
	rAuth.GET("/auth/me", func(c *gin.Context) {
		uid := int64(101)
		if c.Query("main") == "1" {
			uid = 202
		}
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: uid})
		authHandler.GetCurrentUser(c)
	})

	// Cache miss
	w = httptest.NewRecorder()
	rAuth.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/auth/me", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var meResp struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meResp))
	require.InDelta(t, 12.5, meResp.Data["bonus_balance"], 1e-9)
	require.Equal(t, true, meResp.Data["tenant_isolated"])
	_, hasLegacyMeBonus := meResp.Data["subsite_bonus_balance"]
	require.False(t, hasLegacyMeBonus)

	// Cache hit reflects updated live bonus balance!
	_, _ = bonusRepo.CreditFromRedeemAtomic(context.Background(), service.SubsiteBonusCreditInput{
		SubsiteID:    subID,
		UserID:       101,
		Amount:       decimal.NewFromFloat(2.5),
		RedeemCodeID: 99,
	})
	w = httptest.NewRecorder()
	rAuth.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/auth/me", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meResp))
	require.InDelta(t, 15.0, meResp.Data["bonus_balance"], 1e-9)

	// Main-site user omits bonus_balance and subsite_bonus_balance
	w = httptest.NewRecorder()
	rAuth.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/auth/me?main=1", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var meRespMain struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meRespMain))
	_, hasBonus := meRespMain.Data["bonus_balance"]
	require.False(t, hasBonus)
	_, hasLegacyBonus := meRespMain.Data["subsite_bonus_balance"]
	require.False(t, hasLegacyBonus)
}

func TestWrapUsageRecordTaskContext_PropagatesSelfOperatedSnapshot(t *testing.T) {
	rate := 2.4
	snap := &service.SubsiteSelfOperatedSnapshot{
		SubsiteID:      10,
		GroupID:        77,
		FundingMode:    service.SubsiteFundingModeBonusOnly,
		EffectiveRate:  &rate,
		IsSelfOperated: true,
	}
	parentCtx := service.WithSubsiteSelfOperatedSnapshot(context.Background(), snap)
	var gotSnap *service.SubsiteSelfOperatedSnapshot
	var gotOK bool
	task, abandon := wrapUsageRecordTaskContext(parentCtx, func(ctx context.Context) {
		gotSnap, gotOK = service.SubsiteSelfOperatedSnapshotFromContext(ctx)
	})
	defer abandon()

	task(context.Background())
	require.True(t, gotOK)
	require.NotNil(t, gotSnap)
	require.Equal(t, int64(10), gotSnap.SubsiteID)
	require.Equal(t, service.SubsiteFundingModeBonusOnly, gotSnap.FundingMode)
	require.NotNil(t, gotSnap.EffectiveRate)
	require.InDelta(t, 2.4, *gotSnap.EffectiveRate, 1e-9)
}
