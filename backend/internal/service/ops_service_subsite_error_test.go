//go:build unit

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type stubOpsRepoForSubsiteErr struct {
	OpsRepository
	gotFilter         *OpsErrorLogFilter
	listToReturn      *OpsErrorLogList
	detailToReturn    *OpsErrorLogDetail
	detailErrToReturn error
}

func (s *stubOpsRepoForSubsiteErr) ListErrorLogs(_ context.Context, f *OpsErrorLogFilter) (*OpsErrorLogList, error) {
	cp := *f
	s.gotFilter = &cp
	if s.listToReturn != nil {
		return s.listToReturn, nil
	}
	return &OpsErrorLogList{Page: f.Page, PageSize: f.PageSize}, nil
}

func (s *stubOpsRepoForSubsiteErr) GetErrorLogByID(_ context.Context, _ int64) (*OpsErrorLogDetail, error) {
	if s.detailErrToReturn != nil {
		return nil, s.detailErrToReturn
	}
	return s.detailToReturn, nil
}

func TestListSubsiteErrorLogs_EnforcesStrictBoundsAndTenantIsolation(t *testing.T) {
	subA := int64(10)
	subB := int64(20)
	acctID := int64(999)
	resolved := true
	uid := int64(77)

	stub := &stubOpsRepoForSubsiteErr{
		listToReturn: &OpsErrorLogList{
			Errors: []*OpsErrorLog{
				{ID: 1, UserSubsiteID: &subA, StatusCode: 502, Phase: "upstream", Type: "upstream_error", Model: "claude-opus-4-5"},
				// Defense-in-depth: mismatched or nil subsite rows must never leak even if repo misbehaves.
				{ID: 2, UserSubsiteID: &subB, StatusCode: 502, Phase: "upstream", Type: "upstream_error", Model: "claude-opus-4-5"},
				{ID: 3, UserSubsiteID: nil, StatusCode: 502, Phase: "upstream", Type: "upstream_error", Model: "claude-opus-4-5"},
			},
			Total:    3,
			Page:     1,
			PageSize: 100,
		},
	}
	svc := &OpsService{opsRepo: stub}

	in := &OpsErrorLogFilter{
		UserID:                   &uid,
		AccountID:                &acctID,
		Owner:                    "platform",
		Source:                   "gateway",
		Phase:                    "upstream",
		IncludeRecoveredUpstream: true,
		UserQuery:                "victim@example.com",
		UpstreamRequestID:        "up-secret-1",
		ClientRequestID:          "cli-1",
		Query:                    "trgm-dos-bomb",
		Resolved:                 &resolved,
		StatusCodesOther:         true,
		View:                     "errors",
		Page:                     0,
		PageSize:                 500,
	}

	out, err := svc.ListSubsiteErrorLogs(context.Background(), subA, in, map[int64]string{})
	require.NoError(t, err)
	require.NotNil(t, stub.gotFilter)

	// Strict forced fields
	require.NotNil(t, stub.gotFilter.UserSubsiteID)
	require.Equal(t, subA, *stub.gotFilter.UserSubsiteID)
	require.Equal(t, "all", stub.gotFilter.View)
	require.True(t, stub.gotFilter.ExcludeCountTokens)
	require.False(t, stub.gotFilter.IncludeRecoveredUpstream)
	require.Equal(t, 1, stub.gotFilter.Page)
	require.Equal(t, SubsiteUsageErrorsMaxPageSize, stub.gotFilter.PageSize)

	// Admin/unbounded fields strictly cleared
	require.Nil(t, stub.gotFilter.AccountID)
	require.Empty(t, stub.gotFilter.Owner)
	require.Empty(t, stub.gotFilter.Source)
	require.Empty(t, stub.gotFilter.Phase)
	require.Empty(t, stub.gotFilter.UserQuery)
	require.Empty(t, stub.gotFilter.UpstreamRequestID)
	require.Empty(t, stub.gotFilter.ClientRequestID)
	require.Empty(t, stub.gotFilter.Query)
	require.Nil(t, stub.gotFilter.Resolved)
	require.False(t, stub.gotFilter.StatusCodesOther)

	// Default 7d time window bounded
	require.NotNil(t, stub.gotFilter.StartTime)
	require.NotNil(t, stub.gotFilter.EndTime)
	diff := stub.gotFilter.EndTime.Sub(*stub.gotFilter.StartTime)
	require.InDelta(t, SubsiteUsageErrorsDefaultWindow.Seconds(), diff.Seconds(), 2)

	// Caller filter not mutated
	require.Equal(t, "trgm-dos-bomb", in.Query)
	require.Equal(t, 500, in.PageSize)
	require.Nil(t, in.UserSubsiteID)

	// Defense-in-depth dropped cross-tenant and main-site rows
	require.Len(t, out.Items, 1)
	require.Equal(t, int64(1), out.Items[0].ID)

	// >30d window rejected
	st := time.Now().UTC().Add(-31 * 24 * time.Hour)
	et := time.Now().UTC()
	_, err = svc.ListSubsiteErrorLogs(context.Background(), subA, &OpsErrorLogFilter{StartTime: &st, EndTime: &et}, nil)
	require.Error(t, err)
	require.True(t, infraerrors.IsBadRequest(err))

	// Wildcard substring request_id rejected
	_, err = svc.ListSubsiteErrorLogs(context.Background(), subA, &OpsErrorLogFilter{RequestID: "*abc"}, nil)
	require.Error(t, err)
	require.True(t, infraerrors.IsBadRequest(err))

	// page > 500 rejected to prevent boundedListCountLimit offset inflation
	_, err = svc.ListSubsiteErrorLogs(context.Background(), subA, &OpsErrorLogFilter{Page: SubsiteUsageErrorsMaxPage + 1}, nil)
	require.Error(t, err)
	require.True(t, infraerrors.IsBadRequest(err))

	_, err = svc.ListSubsiteErrorLogs(context.Background(), subA, &OpsErrorLogFilter{Page: 1000000}, nil)
	require.Error(t, err)
	require.True(t, infraerrors.IsBadRequest(err))

	// Boundary page == 500 allowed
	_, err = svc.ListSubsiteErrorLogs(context.Background(), subA, &OpsErrorLogFilter{Page: SubsiteUsageErrorsMaxPage}, nil)
	require.NoError(t, err)
	require.Equal(t, SubsiteUsageErrorsMaxPage, stub.gotFilter.Page)

	// Zero-time boundaries rejected so ops_repo cannot drop created_at bounds
	zeroTime := time.Time{}
	beforeZero := time.Date(0, 12, 30, 0, 0, 0, 0, time.UTC)
	_, err = svc.ListSubsiteErrorLogs(context.Background(), subA, &OpsErrorLogFilter{StartTime: &beforeZero, EndTime: &zeroTime}, nil)
	require.Error(t, err)
	require.True(t, infraerrors.IsBadRequest(err))
}

func TestSubsiteUsageError_WhiteLabelRedaction_DistributedVsSelfOperated(t *testing.T) {
	subA := int64(10)
	subB := int64(20)
	uid := int64(1001)
	kid := int64(2002)
	gidMapped := int64(3003)
	gidUnmapped := int64(3004)
	acctID := int64(4004)
	upStatus := 529
	dur := 612

	groupNameMap := map[int64]string{
		gidMapped: "Subsite Custom Group",
	}

	// 1) Distributed row (account_subsite_id == nil)
	distDetail := &OpsErrorLogDetail{
		OpsErrorLog: OpsErrorLog{
			ID:                11,
			CreatedAt:         time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
			Phase:             "upstream",
			Type:              "upstream_error",
			StatusCode:        502,
			Platform:          "anthropic",
			Model:             "claude-sonnet-4-5-internal",
			RequestedModel:    "claude-sonnet-4-5",
			UpstreamModel:     "claude-sonnet-4-5-20260929",
			InboundEndpoint:   "/v1/messages",
			UpstreamEndpoint:  "https://relay.kedaya.ai/v1/messages",
			RequestID:         "req-dist-11",
			UpstreamRequestID: "up-secret-req-11",
			Message:           "upstream failed at https://api.kedaya.ai via 可达鸭 sub2api chanshui.dev account #4004",
			UserID:            &uid,
			UserEmail:         "buyer@sub-a.example",
			UserSubsiteID:     &subA,
			APIKeyID:          &kid,
			APIKeyName:        "buyer-key",
			AccountID:         &acctID,
			AccountName:       "main-pool-secret-acct",
			AccountSubsiteID:  nil,
			GroupID:           &gidUnmapped,
			GroupName:         "INTERNAL_PLATFORM_SECRET_GROUP",
			DurationMs:        &dur,
			ProviderErrorCode: "overloaded_error",
			NetworkErrorType:  "tls_handshake",
		},
		ErrorBody:               `{"error":{"message":"Contact support@kedaya.ai or 可达鸭 掺水 at https://internal.kedaya.ai/v1","upstream_request_id":"up-body-leak-1","provider_error_code":"upstream_overloaded_secret","details":[{"upstream_request_id":"up-body-leak-2","provider-error-code":"nested_secret_code"}]}}`,
		UpstreamStatusCode:      &upStatus,
		UpstreamErrorMessage:    "raw upstream secret",
		UpstreamErrorDetail:     `{"secret":"raw"}`,
		UpstreamErrors:          `[{"account_id":4004}]`,
		APIKeyPrefix:            "sk-pref",
		RequestHeaders:          OpsHeaderSnapshot{"authorization": "Bearer leaked"},
		UpstreamRequestHeaders:  OpsHeaderSnapshot{"x-api-key": "leaked"},
		UpstreamResponseHeaders: OpsHeaderSnapshot{"x-upstream-host": "10.254.0.10"},
	}

	gotDist := ToSubsiteUsageErrorDetail(distDetail, subA, groupNameMap)
	require.False(t, gotDist.IsSelfOperated)
	require.Nil(t, gotDist.AccountID)
	require.Empty(t, gotDist.AccountName)
	require.Empty(t, gotDist.UpstreamModel)
	require.Empty(t, gotDist.UpstreamRequestID)
	require.Empty(t, gotDist.ProviderErrorCode)
	require.Empty(t, gotDist.NetworkErrorType)
	// Unmapped platform group name must NEVER leak!
	require.Empty(t, gotDist.GroupName)

	rawDistJSON, err := json.Marshal(gotDist)
	require.NoError(t, err)
	distStr := string(rawDistJSON)
	for _, forbidden := range []string{
		"account_id", "account_name", "upstream_model", "upstream_request_id",
		"upstream_endpoint", "upstream_error_message", "upstream_error_detail",
		"upstream_errors", "request_headers", "upstream_request_headers",
		"upstream_response_headers", "provider_error_code", "provider-error-code", "network_error_type",
		"api_key_prefix", "resolved", "main-pool-secret-acct", "INTERNAL_PLATFORM_SECRET_GROUP",
		"up-body-leak-1", "up-body-leak-2", "upstream_overloaded_secret", "nested_secret_code",
		"kedaya", "可达鸭", "sub2api", "chanshui", "掺水", "10.254.0.10", "support@",
	} {
		require.NotContains(t, distStr, forbidden, "distributed JSON leaked %q: %s", forbidden, distStr)
	}
	require.Equal(t, "buyer@sub-a.example", gotDist.UserEmail)
	require.Equal(t, "claude-sonnet-4-5", gotDist.Model)
	require.Equal(t, "req-dist-11", gotDist.RequestID)
	require.NotNil(t, gotDist.UpstreamStatusCode)
	require.Equal(t, 529, *gotDist.UpstreamStatusCode)

	// 2) Cross-subsite account_subsite_id (subB != subA) is treated as NOT self-operated
	distOtherAcct := *distDetail
	distOtherAcct.AccountSubsiteID = &subB
	gotOtherAcct := ToSubsiteUsageErrorDetail(&distOtherAcct, subA, groupNameMap)
	require.False(t, gotOtherAcct.IsSelfOperated)
	require.Nil(t, gotOtherAcct.AccountID)
	require.Empty(t, gotOtherAcct.AccountName)

	// 3) Self-operated row (account_subsite_id == subA) exposes safe own diagnostics + overlaid group name
	selfDetail := *distDetail
	selfDetail.AccountSubsiteID = &subA
	selfDetail.AccountName = "SubA Own Upstream"
	selfDetail.GroupID = &gidMapped
	selfDetail.GroupName = "RAW_GROUP_NAME_SHOULD_BE_OVERRIDDEN"

	gotSelf := ToSubsiteUsageErrorDetail(&selfDetail, subA, groupNameMap)
	require.True(t, gotSelf.IsSelfOperated)
	require.NotNil(t, gotSelf.AccountID)
	require.Equal(t, acctID, *gotSelf.AccountID)
	require.Equal(t, "SubA Own Upstream", gotSelf.AccountName)
	require.Equal(t, "claude-sonnet-4-5-20260929", gotSelf.UpstreamModel)
	require.Equal(t, "up-secret-req-11", gotSelf.UpstreamRequestID)
	require.Equal(t, "overloaded_error", gotSelf.ProviderErrorCode)
	require.Equal(t, "tls_handshake", gotSelf.NetworkErrorType)
	require.Equal(t, "Subsite Custom Group", gotSelf.GroupName)
	// Self-operated rows keep permitted diagnostics in ErrorBody while still redacting brand/URLs
	require.Contains(t, gotSelf.ErrorBody, "up-body-leak-1")
	require.Contains(t, gotSelf.ErrorBody, "upstream_overloaded_secret")

	rawSelfJSON, err := json.Marshal(gotSelf)
	require.NoError(t, err)
	selfStr := string(rawSelfJSON)
	for _, stillForbidden := range []string{
		"upstream_endpoint", "request_headers", "upstream_request_headers",
		"upstream_response_headers", "api_key_prefix", "kedaya", "可达鸭",
		"sub2api", "chanshui", "掺水", "RAW_GROUP_NAME_SHOULD_BE_OVERRIDDEN",
	} {
		require.NotContains(t, selfStr, stillForbidden, "self-operated JSON leaked %q: %s", stillForbidden, selfStr)
	}
}

func TestGetSubsiteErrorLogDetail_OwnershipAndVisibilityGuards(t *testing.T) {
	subA := int64(10)
	subB := int64(20)
	status200 := 200
	status502 := 502

	cases := []struct {
		name      string
		detail    *OpsErrorLogDetail
		repoErr   error
		wantFound bool
	}{
		{
			name:      "not found in repo",
			repoErr:   sql.ErrNoRows,
			wantFound: false,
		},
		{
			name: "main-site nil user_subsite_id blocked with 404",
			detail: &OpsErrorLogDetail{
				OpsErrorLog:      OpsErrorLog{ID: 1, UserSubsiteID: nil, StatusCode: 502},
				ClientStatusCode: &status502,
			},
			wantFound: false,
		},
		{
			name: "other subsite blocked with 404",
			detail: &OpsErrorLogDetail{
				OpsErrorLog:      OpsErrorLog{ID: 2, UserSubsiteID: &subB, StatusCode: 502},
				ClientStatusCode: &status502,
			},
			wantFound: false,
		},
		{
			name: "recovered upstream row (client status 200) blocked with 404",
			detail: &OpsErrorLogDetail{
				OpsErrorLog:      OpsErrorLog{ID: 3, UserSubsiteID: &subA, StatusCode: 502, Type: "upstream_error"},
				ClientStatusCode: &status200,
			},
			wantFound: false,
		},
		{
			name: "count_tokens probe row blocked with 404",
			detail: &OpsErrorLogDetail{
				OpsErrorLog:      OpsErrorLog{ID: 4, UserSubsiteID: &subA, StatusCode: 400},
				ClientStatusCode: &status502,
				IsCountTokens:    true,
			},
			wantFound: false,
		},
		{
			name: "streaming cyber_policy (client status 200) allowed for own subsite",
			detail: &OpsErrorLogDetail{
				OpsErrorLog:      OpsErrorLog{ID: 5, UserSubsiteID: &subA, StatusCode: 200, Phase: "request", Type: "cyber_policy"},
				ClientStatusCode: &status200,
			},
			wantFound: true,
		},
		{
			name: "own subsite 502 error allowed",
			detail: &OpsErrorLogDetail{
				OpsErrorLog:      OpsErrorLog{ID: 6, UserSubsiteID: &subA, StatusCode: 502, Phase: "upstream", Type: "upstream_error"},
				ClientStatusCode: &status502,
			},
			wantFound: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubOpsRepoForSubsiteErr{detailToReturn: tc.detail, detailErrToReturn: tc.repoErr}
			svc := &OpsService{opsRepo: stub}
			got, err := svc.GetSubsiteErrorLogDetail(context.Background(), subA, 1, nil)
			if tc.wantFound {
				require.NoError(t, err)
				require.NotNil(t, got)
			} else {
				require.Nil(t, got)
				require.Error(t, err)
				require.True(t, infraerrors.IsNotFound(err), "expected NotFound, got %v", err)
			}
		})
	}
}
