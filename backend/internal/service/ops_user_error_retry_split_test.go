package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestExpandUserErrorRequests_TwoAttemptsDescAndAsc(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(400 * time.Millisecond)
	t2 := t0.Add(1000 * time.Millisecond)
	dur := 1000
	clientIP := "198.51.100.7"
	gid := int64(5)

	events := []*OpsUpstreamErrorEvent{
		{
			AtUnixMs:             t1.UnixMilli(),
			Platform:             PlatformAnthropic,
			AccountID:            88,
			AccountName:          "secret-acct-1",
			ProxyID:              func() *int64 { v := int64(7); return &v }(),
			ProxyName:            "secret-proxy-hk",
			UpstreamStatusCode:   http.StatusTooManyRequests,
			UpstreamRequestID:    "up-req-1",
			UpstreamURL:          "https://private-relay.example.invalid/v1/messages",
			UpstreamResponseBody: `{"type":"error","error":{"type":"rate_limit_error","message":"Number of request tokens has exceeded your rate limit"}}`,
			Kind:                 "failover",
			Message:              "Number of request tokens has exceeded your rate limit",
			ReportedHeaders:      map[string]string{"x-custom": "internal-val"},
		},
		{
			AtUnixMs:             t2.UnixMilli(),
			Platform:             PlatformAnthropic,
			AccountID:            89,
			AccountName:          "secret-acct-2",
			ProxyName:            "direct/no_proxy",
			UpstreamStatusCode:   http.StatusBadRequest,
			UpstreamRequestID:    "up-req-2",
			UpstreamURL:          "https://private-relay-2.example.invalid/v1/messages",
			UpstreamResponseBody: `{"type":"error","error":{"type":"invalid_request_error","message":"invalid request"}}`,
			Kind:                 "http_error",
			Message:              "invalid request",
		},
	}
	rawEvents, err := json.Marshal(events)
	require.NoError(t, err)

	src := &OpsErrorLog{
		ID:                501,
		CreatedAt:         t2,
		Phase:             "upstream",
		Type:              "invalid_request_error",
		StatusCode:        http.StatusBadRequest,
		Platform:          PlatformAnthropic,
		Model:             "claude-sonnet-4-5",
		RequestedModel:    "claude-sonnet-4-5",
		InboundEndpoint:   "/v1/messages",
		RequestID:         "req_shared_retry_501",
		Message:           "invalid request",
		APIKeyName:        "prod-key",
		ClientIP:          &clientIP,
		GroupID:           &gid,
		GroupName:         "Claude Max",
		DurationMs:        &dur,
		UpstreamModel:     "claude-sonnet-internal",
		ProviderErrorCode: "prov_code_secret",
		NetworkErrorType:  "net_err_secret",
		UpstreamErrors:    string(rawEvents),
	}

	// Default DESC: newest attempt (2/2, 400) first, oldest attempt (1/2, 429) second.
	desc := ExpandUserErrorRequests(src, false, false)
	require.Len(t, desc, 2)

	require.Equal(t, int64(501), desc[0].ID)
	require.Equal(t, "req_shared_retry_501", desc[0].RequestID)
	require.Equal(t, 2, desc[0].AttemptIndex)
	require.Equal(t, 2, desc[0].AttemptTotal)
	require.Equal(t, "501:2", desc[0].RowKey)
	require.Equal(t, http.StatusBadRequest, desc[0].StatusCode)
	require.Equal(t, "invalid_request", desc[0].Category)
	require.Equal(t, "invalid request", desc[0].Message)
	require.NotNil(t, desc[0].DurationMs)
	require.Equal(t, 1000, *desc[0].DurationMs)
	require.Equal(t, t2, desc[0].CreatedAt)

	require.Equal(t, int64(501), desc[1].ID)
	require.Equal(t, "req_shared_retry_501", desc[1].RequestID)
	require.Equal(t, 1, desc[1].AttemptIndex)
	require.Equal(t, 2, desc[1].AttemptTotal)
	require.Equal(t, "501:1", desc[1].RowKey)
	require.Equal(t, http.StatusTooManyRequests, desc[1].StatusCode)
	require.Equal(t, "rate_limit", desc[1].Category)
	require.Equal(t, "Number of request tokens has exceeded your rate limit", desc[1].Message)
	require.NotNil(t, desc[1].DurationMs)
	require.Equal(t, 400, *desc[1].DurationMs)
	require.Equal(t, t1, desc[1].CreatedAt)

	// Verify ZERO sensitive internal fields leak in serialized list JSON.
	serialized, err := json.Marshal(desc)
	require.NoError(t, err)
	rawJSON := string(serialized)
	for _, forbidden := range []string{
		"account_id", "account_name", "secret-acct",
		"proxy_id", "proxy_name", "secret-proxy",
		"upstream_url", "private-relay",
		"reported_headers", "internal-val",
		"api_key_prefix", "upstream_model", "claude-sonnet-internal",
		"provider_error_code", "prov_code_secret",
		"network_error_type", "net_err_secret",
		"group_id",
	} {
		require.NotContains(t, rawJSON, forbidden)
	}

	// ASC ordering: attempt 1/2 first, attempt 2/2 second.
	asc := ExpandUserErrorRequestsOrdered(src, false, false, true)
	require.Len(t, asc, 2)
	require.Equal(t, 1, asc[0].AttemptIndex)
	require.Equal(t, http.StatusTooManyRequests, asc[0].StatusCode)
	require.Equal(t, 2, asc[1].AttemptIndex)
	require.Equal(t, http.StatusBadRequest, asc[1].StatusCode)
}

func TestExpandUserErrorRequests_DedupVsDistinctFinalGatewayError(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC)
	t1 := t0.Add(500 * time.Millisecond)

	// Case 1: single upstream event matching final upstream error -> single clean row, no retry numbering.
	singleEv, err := json.Marshal([]*OpsUpstreamErrorEvent{{
		AtUnixMs:           t0.UnixMilli(),
		UpstreamStatusCode: http.StatusTooManyRequests,
		Kind:               "http_error",
		Message:            "rate limit hit",
	}})
	require.NoError(t, err)
	single := ExpandUserErrorRequests(&OpsErrorLog{
		ID:             601,
		CreatedAt:      t0,
		Phase:          "upstream",
		Type:           "rate_limit_error",
		StatusCode:     http.StatusTooManyRequests,
		RequestID:      "req_single_601",
		Message:        "rate limit hit",
		UpstreamErrors: string(singleEv),
	}, false, false)
	require.Len(t, single, 1)
	require.Equal(t, 0, single[0].AttemptIndex)
	require.Equal(t, 0, single[0].AttemptTotal)
	require.Equal(t, "601", single[0].RowKey)
	require.Equal(t, http.StatusTooManyRequests, single[0].StatusCode)

	// Case 2: upstream 429 followed by distinct final gateway 503 routing exhaustion -> 2 attempts (no loss!).
	clientStatus503 := http.StatusServiceUnavailable
	routingExpanded := ExpandUserErrorRequestsOrdered(&OpsErrorLog{
		ID:               602,
		CreatedAt:        t1,
		Phase:            "routing",
		Type:             "no_available_accounts",
		StatusCode:       http.StatusTooManyRequests, // COALESCE(upstream_status_code, status_code) from repo
		ClientStatusCode: &clientStatus503,
		RequestID:        "req_routing_602",
		Message:          "No available accounts",
		UpstreamErrors:   string(singleEv),
	}, false, false, true)
	require.Len(t, routingExpanded, 2)
	require.Equal(t, 1, routingExpanded[0].AttemptIndex)
	require.Equal(t, 2, routingExpanded[0].AttemptTotal)
	require.Equal(t, http.StatusTooManyRequests, routingExpanded[0].StatusCode)
	require.Equal(t, "rate_limit", routingExpanded[0].Category)
	require.Equal(t, "602:1", routingExpanded[0].RowKey)

	require.Equal(t, 2, routingExpanded[1].AttemptIndex)
	require.Equal(t, 2, routingExpanded[1].AttemptTotal)
	require.Equal(t, http.StatusServiceUnavailable, routingExpanded[1].StatusCode)
	require.Equal(t, "service_unavailable", routingExpanded[1].Category)
	require.Equal(t, "No available accounts", routingExpanded[1].Message)
	require.Equal(t, "602:2", routingExpanded[1].RowKey)

	// Case 3: network request_error (status 0) followed by 503 -> attempt 1 gets 502 + IP redacted.
	netEvents, err := json.Marshal([]*OpsUpstreamErrorEvent{
		{
			AtUnixMs:           t0.UnixMilli(),
			UpstreamStatusCode: 0,
			Kind:               "request_error",
			Message:            "dial tcp 10.254.0.12:443: i/o timeout",
		},
		{
			AtUnixMs:           t1.UnixMilli(),
			UpstreamStatusCode: http.StatusServiceUnavailable,
			Kind:               "http_error",
			Message:            "overloaded",
		},
	})
	require.NoError(t, err)
	netExpanded := ExpandUserErrorRequestsOrdered(&OpsErrorLog{
		ID:             603,
		CreatedAt:      t1,
		Phase:          "upstream",
		StatusCode:     http.StatusServiceUnavailable,
		RequestID:      "req_net_603",
		UpstreamErrors: string(netEvents),
	}, false, false, true)
	require.Len(t, netExpanded, 2)
	require.Equal(t, http.StatusBadGateway, netExpanded[0].StatusCode)
	require.Equal(t, "upstream", netExpanded[0].Category)
	require.NotContains(t, netExpanded[0].Message, "10.254.0.12")
	require.Equal(t, http.StatusServiceUnavailable, netExpanded[1].StatusCode)

	// Case 4: empty / null upstream_errors -> single standard item.
	for _, raw := range []string{"", "null", "[]"} {
		emptyRes := ExpandUserErrorRequests(&OpsErrorLog{
			ID:             604,
			CreatedAt:      t0,
			Phase:          "auth",
			Type:           "authentication_error",
			StatusCode:     http.StatusUnauthorized,
			RequestID:      "req_empty_604",
			Message:        "invalid api key",
			UpstreamErrors: raw,
		}, false, false)
		require.Len(t, emptyRes, 1, "raw=%q", raw)
		require.Equal(t, "604", emptyRes[0].RowKey)
		require.Equal(t, "req_empty_604", emptyRes[0].RequestID)
		require.Equal(t, "auth", emptyRes[0].Category)
	}
}

func TestToUserErrorRequestDetailForAttempt_SelectionAndBounds(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(350 * time.Millisecond)
	t2 := t0.Add(1000 * time.Millisecond)
	dur := 1000
	up400 := http.StatusBadRequest

	events, err := json.Marshal([]*OpsUpstreamErrorEvent{
		{
			AtUnixMs:             t1.UnixMilli(),
			UpstreamStatusCode:   http.StatusTooManyRequests,
			Kind:                 "failover",
			Message:              "Number of request tokens has exceeded your rate limit",
			UpstreamResponseBody: `{"error":{"type":"rate_limit_error","message":"Number of request tokens has exceeded your rate limit","account_id":12,"proxy_name":"hk-1"}}`,
		},
		{
			AtUnixMs:             t2.UnixMilli(),
			UpstreamStatusCode:   http.StatusBadRequest,
			Kind:                 "http_error",
			Message:              "invalid request",
			UpstreamResponseBody: `{"error":{"type":"invalid_request_error","message":"invalid request","upstream_url":"https://relay.example.invalid/v1"}}`,
		},
	})
	require.NoError(t, err)

	src := &OpsErrorLogDetail{
		OpsErrorLog: OpsErrorLog{
			ID:              701,
			CreatedAt:       t2,
			Phase:           "upstream",
			Type:            "invalid_request_error",
			StatusCode:      http.StatusBadRequest,
			Platform:        PlatformAnthropic,
			Model:           "claude-sonnet-4-5",
			InboundEndpoint: "/v1/messages",
			RequestID:       "req_detail_701",
			Message:         "invalid request",
			DurationMs:      &dur,
		},
		ErrorBody:          `{"error":{"type":"invalid_request_error","message":"invalid request"}}`,
		UpstreamStatusCode: &up400,
		UpstreamErrors:     string(events),
	}

	// attempt=1 -> first 429 attempt with forbidden internal JSON keys stripped.
	d1, err := ToUserErrorRequestDetailForAttempt(src, 1, false, false)
	require.NoError(t, err)
	require.Equal(t, int64(701), d1.ID)
	require.Equal(t, "req_detail_701", d1.RequestID)
	require.Equal(t, 1, d1.AttemptIndex)
	require.Equal(t, 2, d1.AttemptTotal)
	require.Equal(t, "701:1", d1.RowKey)
	require.Equal(t, http.StatusTooManyRequests, d1.StatusCode)
	require.NotNil(t, d1.UpstreamStatusCode)
	require.Equal(t, http.StatusTooManyRequests, *d1.UpstreamStatusCode)
	require.Equal(t, "rate_limit", d1.Category)
	require.Equal(t, t1, d1.CreatedAt)
	require.Contains(t, d1.ErrorBody, "Number of request tokens has exceeded your rate limit")
	require.NotContains(t, d1.ErrorBody, "account_id")
	require.NotContains(t, d1.ErrorBody, "proxy_name")
	require.NotContains(t, d1.ErrorBody, "hk-1")

	// attempt=2 -> second 400 attempt with upstream_url stripped.
	d2, err := ToUserErrorRequestDetailForAttempt(src, 2, false, false)
	require.NoError(t, err)
	require.Equal(t, 2, d2.AttemptIndex)
	require.Equal(t, 2, d2.AttemptTotal)
	require.Equal(t, "701:2", d2.RowKey)
	require.Equal(t, http.StatusBadRequest, d2.StatusCode)
	require.Contains(t, d2.ErrorBody, "invalid request")
	require.NotContains(t, d2.ErrorBody, "upstream_url")
	require.NotContains(t, d2.ErrorBody, "relay.example.invalid")
	require.NotNil(t, d2.DurationMs)
	require.Equal(t, 1000, *d2.DurationMs)

	// attempt=0 -> backward-compatible default (final attempt = 2/2).
	d0, err := ToUserErrorRequestDetailForAttempt(src, 0, false, false)
	require.NoError(t, err)
	require.Equal(t, 2, d0.AttemptIndex)
	require.Equal(t, http.StatusBadRequest, d0.StatusCode)

	// attempt=999 -> 404 OPS_ERROR_NOT_FOUND.
	dMissing, err := ToUserErrorRequestDetailForAttempt(src, 999, false, false)
	require.Nil(t, dMissing)
	require.Error(t, err)
	require.True(t, infraerrors.IsNotFound(err))
}

func TestUserErrorRetrySplit_RedactUpstreamErrorsAndFinancialAndSubsiteWhiteLabel(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 13, 0, 0, 0, time.UTC)
	events, err := json.Marshal([]*OpsUpstreamErrorEvent{
		{
			AtUnixMs:             t0.UnixMilli(),
			UpstreamStatusCode:   http.StatusPaymentRequired,
			Kind:                 "failover",
			Message:              "Your credit balance is too low to access the API",
			UpstreamResponseBody: `{"error":{"type":"billing_error","message":"Your credit balance is too low to access the API"}}`,
		},
		{
			AtUnixMs:             t0.Add(200 * time.Millisecond).UnixMilli(),
			UpstreamStatusCode:   http.StatusTooManyRequests,
			Kind:                 "http_error",
			Message:              "vendor-pool-internal-42 exceeded on kedaya.ai via sub2api (request id: abc123)",
			UpstreamResponseBody: `{"error":{"type":"new_api_error","message":"vendor-pool-internal-42 exceeded on kedaya.ai","upstream_request_id":"up-req-secret-99","provider_error_code":"vendor_429"}}`,
			Detail:               "raw-vendor-detail-trace-77",
		},
	})
	require.NoError(t, err)

	detail := &OpsErrorLogDetail{
		OpsErrorLog: OpsErrorLog{
			ID:             801,
			CreatedAt:      t0.Add(200 * time.Millisecond),
			Phase:          "upstream",
			StatusCode:     http.StatusTooManyRequests,
			Platform:       PlatformOpenAI,
			Model:          "gpt-5",
			RequestID:      "req_privacy_801",
			UpstreamErrors: string(events),
		},
		UpstreamErrors: string(events),
	}

	// 1. Even with redactUpstream=false, supplier financial error on attempt 1 is ALWAYS shielded to 502!
	finAttempt, err := ToUserErrorRequestDetailForAttempt(detail, 1, false, false)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadGateway, finAttempt.StatusCode)
	require.Nil(t, finAttempt.UpstreamStatusCode)
	require.Equal(t, UpstreamUnavailableMessage, finAttempt.Message)
	require.NotContains(t, strings.ToLower(finAttempt.ErrorBody), "credit balance")

	// 2. With redactUpstream=true (group.RedactUpstreamErrors=true): raw UpstreamResponseBody / Detail NEVER exposed.
	redactedList := ExpandUserErrorRequestsOrdered(&detail.OpsErrorLog, true, false, true)
	require.Len(t, redactedList, 2)
	require.Equal(t, "Upstream rate limit exceeded", redactedList[1].Message)
	require.NotContains(t, redactedList[1].Message, "vendor-pool-internal-42")

	redactedDetail, err := ToUserErrorRequestDetailForAttempt(detail, 2, true, false)
	require.NoError(t, err)
	require.Equal(t, "Upstream rate limit exceeded", redactedDetail.Message)
	require.NotContains(t, redactedDetail.ErrorBody, "vendor-pool-internal-42")
	require.NotContains(t, redactedDetail.ErrorBody, "raw-vendor-detail-trace-77")
	require.NotContains(t, redactedDetail.ErrorBody, "up-req-secret-99")
	require.True(t, json.Valid([]byte(redactedDetail.ErrorBody)))

	// 3. Subsite end user (isSubsiteUser=true) with redactUpstream=false: main-site brand + upstream_request_id stripped!
	subsiteDetail, err := ToUserErrorRequestDetailForAttempt(detail, 2, false, true)
	require.NoError(t, err)
	for _, leaked := range []string{"kedaya.ai", "sub2api", "up-req-secret-99", "upstream_request_id", "provider_error_code", "request id: abc123"} {
		require.NotContains(t, subsiteDetail.Message, leaked)
		require.NotContains(t, subsiteDetail.ErrorBody, leaked)
	}
}

func TestOpsErrorLogAndDetailJSONShadowing(t *testing.T) {
	// OpsErrorLog hides UpstreamErrors from JSON (admin list stays unchanged).
	logJSON, err := json.Marshal(&OpsErrorLog{
		ID:             10,
		UpstreamErrors: `[{"upstream_status_code":429}]`,
	})
	require.NoError(t, err)
	require.NotContains(t, string(logJSON), "upstream_errors")

	// OpsErrorLogDetail still serializes its outer UpstreamErrors field for admin detail API.
	detailJSON, err := json.Marshal(&OpsErrorLogDetail{
		OpsErrorLog:    OpsErrorLog{ID: 10},
		UpstreamErrors: `[{"upstream_status_code":429}]`,
	})
	require.NoError(t, err)
	require.Contains(t, string(detailJSON), `"upstream_errors"`)
}

type stubUserErrSplitOpsRepo struct {
	OpsRepository
	gotFilter *OpsErrorLogFilter
	list      *OpsErrorLogList
	detail    *OpsErrorLogDetail
}

func (s *stubUserErrSplitOpsRepo) ListErrorLogs(_ context.Context, f *OpsErrorLogFilter) (*OpsErrorLogList, error) {
	cp := *f
	s.gotFilter = &cp
	return s.list, nil
}

func (s *stubUserErrSplitOpsRepo) GetErrorLogByID(_ context.Context, _ int64) (*OpsErrorLogDetail, error) {
	return s.detail, nil
}

type stubUserErrSplitGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (s *stubUserErrSplitGroupRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	if g, ok := s.groups[id]; ok {
		cp := *g
		return &cp, nil
	}
	return nil, ErrGroupNotFound
}

func TestOpsService_ListAndDetailHonorGroupRedactionAndSubsiteContext(t *testing.T) {
	uid := int64(42)
	gid := int64(7)
	redactTrue := true
	now := time.Date(2026, 12, 18, 14, 0, 0, 0, time.UTC)
	rawEv, err := json.Marshal([]*OpsUpstreamErrorEvent{
		{
			AtUnixMs:             now.Add(-400 * time.Millisecond).UnixMilli(),
			UpstreamStatusCode:   http.StatusTooManyRequests,
			Kind:                 "failover",
			Message:              "secret-vendor-msg-1 on kedaya.ai",
			UpstreamResponseBody: `{"error":{"message":"secret-vendor-msg-1 on kedaya.ai","upstream_request_id":"up-1"}}`,
		},
		{
			AtUnixMs:             now.UnixMilli(),
			UpstreamStatusCode:   http.StatusBadRequest,
			Kind:                 "http_error",
			Message:              "secret-vendor-msg-2 on kedaya.ai",
			UpstreamResponseBody: `{"error":{"message":"secret-vendor-msg-2 on kedaya.ai","upstream_request_id":"up-2"}}`,
		},
	})
	require.NoError(t, err)

	repo := &stubUserErrSplitOpsRepo{
		list: &OpsErrorLogList{
			Errors: []*OpsErrorLog{{
				ID:                        901,
				CreatedAt:                 now,
				Phase:                     "upstream",
				StatusCode:                http.StatusBadRequest,
				Platform:                  PlatformOpenAI,
				Model:                     "gpt-5",
				RequestID:                 "req_svc_901",
				UserID:                    &uid,
				GroupID:                   &gid,
				UpstreamErrors:            string(rawEv),
				GroupRedactUpstreamErrors: &redactTrue,
			}},
			Total:    1,
			Page:     1,
			PageSize: 20,
		},
		detail: &OpsErrorLogDetail{
			OpsErrorLog: OpsErrorLog{
				ID:         901,
				CreatedAt:  now,
				Phase:      "upstream",
				StatusCode: http.StatusBadRequest,
				Platform:   PlatformOpenAI,
				Model:      "gpt-5",
				RequestID:  "req_svc_901",
				UserID:     &uid,
				GroupID:    &gid,
			},
			UpstreamErrors: string(rawEv),
		},
	}

	groupRepo := &stubUserErrSplitGroupRepo{
		groups: map[int64]*Group{
			gid: {ID: gid, Platform: PlatformOpenAI, RedactUpstreamErrors: true},
		},
	}
	svc := &OpsService{
		opsRepo:       repo,
		apiKeyService: &APIKeyService{groupRepo: groupRepo},
	}

	listOut, err := svc.ListUserErrorRequests(context.Background(), uid, &OpsErrorLogFilter{SortOrder: "asc"})
	require.NoError(t, err)
	require.True(t, repo.gotFilter.IncludeUpstreamErrors)
	require.Len(t, listOut.Items, 2)
	require.Equal(t, "901:1", listOut.Items[0].RowKey)
	require.Equal(t, "Upstream rate limit exceeded", listOut.Items[0].Message)
	require.Equal(t, "901:2", listOut.Items[1].RowKey)
	require.Equal(t, "Invalid request", listOut.Items[1].Message)
	require.NotContains(t, listOut.Items[0].Message, "secret-vendor-msg")

	// Detail endpoint loads group RedactUpstreamErrors via apiKeyService.GetGroupByIDLite.
	d1, err := svc.GetUserErrorRequestDetailForAttempt(context.Background(), uid, 901, 1, false)
	require.NoError(t, err)
	require.Equal(t, http.StatusTooManyRequests, d1.StatusCode)
	require.Equal(t, "Upstream rate limit exceeded", d1.Message)
	require.NotContains(t, d1.ErrorBody, "secret-vendor-msg")

	// Subsite host context with non-redacting group strips main-site brand & upstream_request_id.
	groupRepo.groups[gid].RedactUpstreamErrors = false
	subCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{ID: 55, Status: SubsiteStatusActive})
	d2, err := svc.GetUserErrorRequestDetailForAttempt(subCtx, uid, 901, 2, false)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, d2.StatusCode)
	require.NotContains(t, d2.Message, "kedaya.ai")
	require.NotContains(t, d2.ErrorBody, "kedaya.ai")
	require.NotContains(t, d2.ErrorBody, "upstream_request_id")
}
