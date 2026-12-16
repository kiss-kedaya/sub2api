package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type handlerAffiliateLedgerStub struct {
	service.AffiliateRepository
	lastUserID   int64
	lastUserFilt service.UserAffiliateRecordFilter
	lastSubID    int64
	lastSubFilt  service.SubsiteAffiliateRecordFilter
	userItems    []service.UserAffiliateRecord
	userTotal    int64
	userSummary  *service.UserAffiliateRecordSummary
	subsiteItems []service.SubsiteAffiliateRecord
	subsiteTotal int64
	subsiteSum   *service.SubsiteAffiliateRecordSummary
}

func (s *handlerAffiliateLedgerStub) ListUserAffiliateRecords(_ context.Context, userID int64, filter service.UserAffiliateRecordFilter) ([]service.UserAffiliateRecord, int64, *service.UserAffiliateRecordSummary, error) {
	s.lastUserID = userID
	s.lastUserFilt = filter
	return s.userItems, s.userTotal, s.userSummary, nil
}

func (s *handlerAffiliateLedgerStub) ListSubsiteAffiliateRecords(_ context.Context, subsiteID int64, filter service.SubsiteAffiliateRecordFilter) ([]service.SubsiteAffiliateRecord, int64, *service.SubsiteAffiliateRecordSummary, error) {
	s.lastSubID = subsiteID
	s.lastSubFilt = filter
	return s.subsiteItems, s.subsiteTotal, s.subsiteSum, nil
}

func TestUserHandler_ListAffiliateRecords_IDORPrivacyAndValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	now := time.Now().UTC().Truncate(time.Second)
	orderAmt := 100.0
	srcUID := int64(99)
	stub := &handlerAffiliateLedgerStub{
		userItems: []service.UserAffiliateRecord{{
			ID:              10,
			Action:          service.AffiliateLedgerActionAccrue,
			SourceType:      service.AffiliateSourceTypePaymentOrder,
			Status:          service.AffiliateRecordStatusFrozen,
			Amount:          10.0,
			OrderAmount:     &orderAmt,
			SourceUserID:    &srcUID,
			InviteeEmail:    "invitee@example.test",
			InviteeUsername: "invitee",
			FrozenUntil:     &now,
			CreatedAt:       now,
		}},
		userTotal: 1,
		userSummary: &service.UserAffiliateRecordSummary{
			TotalAccrued:     10.0,
			TotalTransferred: 0.0,
			TotalReversed:    0.0,
			FrozenAmount:     10.0,
			AvailableAmount:  0.0,
		},
	}
	affSvc := service.NewAffiliateService(stub, nil, nil, nil)
	h := NewUserHandler(nil, nil, nil, nil, affSvc, nil)

	// 1. Unauthenticated -> 401.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/user/aff/records", nil)
	h.ListAffiliateRecords(c)
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// 2. Spoofed user_id query param is ignored; strictly scoped to authenticated subject.UserID=7.
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/user/aff/records?user_id=999&source_user_id=99&action=accrue&status=frozen&end_at=2026-12-16&timezone=Asia/Shanghai&page=1&page_size=250", nil)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	response.SetPaginationLimitsLoader(c, func() (int, int) { return 20, 1000 })
	h.ListAffiliateRecords(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, int64(7), stub.lastUserID)
	require.Equal(t, 100, stub.lastUserFilt.PageSize)
	require.NotNil(t, stub.lastUserFilt.SourceUserID)
	require.Equal(t, int64(99), *stub.lastUserFilt.SourceUserID)
	require.True(t, stub.lastUserFilt.EndExclusive)

	body := w.Body.String()
	for _, forbidden := range []string{
		"invitee@example.test",
		"out_trade_no", "pay_amount", "payment_type",
		"platform_amount", "subsite_owner_excess_amount",
		"owner_commission_deducted", "owner_balance_deducted",
		"subsite_id", "sub2api", "kedaya",
	} {
		require.NotContains(t, strings.ToLower(body), forbidden)
	}
	require.Contains(t, body, `"i***@e***.test"`)

	var parsed struct {
		Code int `json:"code"`
		Data struct {
			Items    []service.UserAffiliateRecord      `json:"items"`
			Total    int64                              `json:"total"`
			PageSize int                                `json:"page_size"`
			Summary  service.UserAffiliateRecordSummary `json:"summary"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
	require.Equal(t, 0, parsed.Code)
	require.Len(t, parsed.Data.Items, 1)
	require.Equal(t, "i***@e***.test", parsed.Data.Items[0].InviteeEmail)
	require.Equal(t, 100, parsed.Data.PageSize)
	require.InDelta(t, 10.0, parsed.Data.Summary.FrozenAmount, 1e-9)

	// 3. Invalid source_user_id -> 400 INVALID_SOURCE_USER_ID.
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/user/aff/records?source_user_id=-5", nil)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	h.ListAffiliateRecords(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), `"INVALID_SOURCE_USER_ID"`)

	// 4. Malformed start_at / end_at -> 400 INVALID_START_AT / INVALID_END_AT.
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/user/aff/records?start_at=bad-date", nil)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	h.ListAffiliateRecords(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), `"INVALID_START_AT"`)

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/user/aff/records?end_at=2026-99-99", nil)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 7})
	h.ListAffiliateRecords(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), `"INVALID_END_AT"`)
}

func TestSubsiteAdminHandler_ListAffiliateRecords_StrictTenantAndWhiteLabel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	now := time.Now().UTC().Truncate(time.Second)
	principal := 100.0
	stub := &handlerAffiliateLedgerStub{
		subsiteItems: []service.SubsiteAffiliateRecord{{
			ID:                       20,
			Action:                   service.AffiliateLedgerActionAccrue,
			SourceType:               service.AffiliateSourceTypePaymentOrder,
			Status:                   service.AffiliateRecordStatusAvailable,
			InviterID:                10,
			InviterEmail:             "inv@sub.test",
			InviterUsername:          "inv",
			InviteeID:                11,
			InviteeEmail:             "usr@sub.test",
			InviteeUsername:          "usr",
			PrincipalAmount:          &principal,
			RebateAmount:             15.0,
			PlatformAmount:           10.0,
			SubsiteOwnerExcessAmount: 5.0,
			OwnerCommissionDeducted:  3.0,
			OwnerBalanceDeducted:     2.0,
			CreatedAt:                now,
		}},
		subsiteTotal: 1,
		subsiteSum: &service.SubsiteAffiliateRecordSummary{
			TotalAccrued:             15.0,
			TotalReversed:            0.0,
			PlatformAmount:           10.0,
			SubsiteOwnerExcessAmount: 5.0,
			OwnerCommissionDeducted:  3.0,
			OwnerBalanceDeducted:     2.0,
		},
	}
	affSvc := service.NewAffiliateService(stub, nil, nil, nil)
	subSvc := service.NewSubsiteService(nil, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetAffiliateService(affSvc)
	h := NewSubsiteAdminHandler(consoleSvc)

	// Spoofed subsite_id query param is ignored; middleware subsite.ID=77 is enforced.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/affiliate-records?subsite_id=999&action=accrue&page=1&page_size=200", nil)
	c.Set(middleware2.ContextKeySubsiteOwnerSubsite, &service.Subsite{ID: 77, OwnerUserID: 101, Status: service.SubsiteStatusActive})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 101})
	h.ListAffiliateRecords(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, int64(77), stub.lastSubID)
	require.Equal(t, 100, stub.lastSubFilt.PageSize)

	body := w.Body.String()
	for _, forbidden := range []string{"out_trade_no", "pay_amount", "payment_type", "sub2api", "kedaya"} {
		require.NotContains(t, strings.ToLower(body), forbidden)
	}
	require.Contains(t, body, `"subsite_owner_excess_amount":5`)
	require.Contains(t, body, `"platform_amount":10`)

	// Rejects transfer action and malformed date params on subsite-admin endpoint.
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/affiliate-records?action=transfer", nil)
	c.Set(middleware2.ContextKeySubsiteOwnerSubsite, &service.Subsite{ID: 77, OwnerUserID: 101, Status: service.SubsiteStatusActive})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 101})
	h.ListAffiliateRecords(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), `"INVALID_ACTION"`)

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/affiliate-records?end_at=invalid", nil)
	c.Set(middleware2.ContextKeySubsiteOwnerSubsite, &service.Subsite{ID: 77, OwnerUserID: 101, Status: service.SubsiteStatusActive})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 101})
	h.ListAffiliateRecords(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), `"INVALID_END_AT"`)
}
