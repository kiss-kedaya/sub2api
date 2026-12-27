//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestForwardCountTokens_UpstreamErrorResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const invalidField = `{"type":"error","error":{"type":"invalid_request_error","message":"tools.0.custom.strict: Input should be a valid boolean"},"request_id":"req_1"}`
	const creditBalance = `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`
	const orgDisabled = `{"type":"error","error":{"type":"invalid_request_error","message":"This organization has been disabled."}}`
	const leaky400 = `{"type":"error","error":{"type":"invalid_request_error","message":"bad field from https://internal-relay.example.com/v1"}}`
	gatewayError := func(message string) string {
		return `{"error":{"message":"` + message + `","type":"upstream_error"},"type":"error"}`
	}

	tests := []struct {
		name              string
		status            int
		upstream          string
		rule              *model.ErrorPassthroughRule
		customErrorCodes  []any
		redactUpstream    bool
		wantStatus        int
		wantPassthroughSt int
		want              string
		wantPassthrough   string
		wantNotContains   string
	}{
		{
			name:              "400 about the request",
			status:            http.StatusBadRequest,
			upstream:          invalidField,
			redactUpstream:    true,
			wantStatus:        http.StatusBadRequest,
			wantPassthroughSt: http.StatusBadRequest,
			want:              invalidField,
			wantPassthrough:   invalidField,
		},
		{
			name:              "400 matching an error passthrough rule",
			status:            http.StatusBadRequest,
			upstream:          invalidField,
			rule:              newNonFailoverPassthroughRule(http.StatusBadRequest, "valid boolean", http.StatusTeapot, "Check your tools"),
			redactUpstream:    false,
			wantStatus:        http.StatusTeapot,
			wantPassthroughSt: http.StatusTeapot,
			want:              gatewayError("Check your tools"),
			wantPassthrough:   gatewayError("Check your tools"),
		},
		{
			name:              "400 about account credit balance shielded",
			status:            http.StatusBadRequest,
			upstream:          creditBalance,
			redactUpstream:    false,
			wantStatus:        http.StatusBadRequest,
			wantPassthroughSt: http.StatusBadGateway,
			want:              gatewayError("Upstream request failed"),
			wantNotContains:   "credit balance",
		},
		{
			name:              "400 about disabled organization shielded",
			status:            http.StatusBadRequest,
			upstream:          orgDisabled,
			redactUpstream:    false,
			wantStatus:        http.StatusBadRequest,
			wantPassthroughSt: http.StatusBadRequest,
			want:              gatewayError("Upstream request failed"),
			wantPassthrough:   gatewayError("Upstream request failed"),
			wantNotContains:   "organization has been disabled",
		},
		{
			name:              "400 outside the account's custom error codes",
			status:            http.StatusBadRequest,
			upstream:          invalidField,
			customErrorCodes:  []any{float64(http.StatusUnauthorized)},
			redactUpstream:    false,
			wantStatus:        http.StatusBadRequest,
			wantPassthroughSt: http.StatusBadRequest,
			want:              gatewayError("Upstream request failed"),
			wantPassthrough:   gatewayError("Upstream request failed"),
		},
		{
			name:              "400 without an error message",
			status:            http.StatusBadRequest,
			upstream:          "<html>400 Bad Request</html>",
			redactUpstream:    false,
			wantStatus:        http.StatusBadRequest,
			wantPassthroughSt: http.StatusBadRequest,
			want:              gatewayError("Upstream request failed"),
			wantPassthrough:   gatewayError("Upstream request failed"),
		},
		{
			name:              "400 redacts upstream URL under redacted group",
			status:            http.StatusBadRequest,
			upstream:          leaky400,
			redactUpstream:    true,
			wantStatus:        http.StatusBadRequest,
			wantPassthroughSt: http.StatusBadRequest,
			wantNotContains:   "internal-relay.example.com",
		},
		{
			name:              "429 redacted keeps generic message",
			status:            http.StatusTooManyRequests,
			upstream:          `{"type":"error","error":{"type":"rate_limit_error","message":"upstream words"}}`,
			redactUpstream:    true,
			wantStatus:        http.StatusTooManyRequests,
			wantPassthroughSt: http.StatusTooManyRequests,
			want:              gatewayError("Rate limit exceeded"),
			wantPassthrough:   gatewayError("Rate limit exceeded"),
		},
	}

	for route, passthrough := range map[string]bool{"ordinary": false, "api key passthrough": true} {
		for _, tt := range tests {
			t.Run(route+"/"+tt.name, func(t *testing.T) {
				account := newAnthropicAPIKeyAccountForTest()
				account.Extra["anthropic_passthrough"] = passthrough
				if tt.customErrorCodes != nil {
					account.Credentials["custom_error_codes_enabled"] = true
					account.Credentials["custom_error_codes"] = tt.customErrorCodes
				}
				parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)), PlatformAnthropic)
				require.NoError(t, err)
				cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
				svc := &GatewayService{
					cfg:                  cfg,
					responseHeaderFilter: compileResponseHeaderFilter(cfg),
					httpUpstream: &anthropicHTTPUpstreamRecorder{resp: &http.Response{
						StatusCode: tt.status,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(tt.upstream)),
					}},
					rateLimitService: NewRateLimitService(&rateLimitAccountRepoStub{}, nil, cfg, nil, nil),
					settingService:   NewSettingService(&gatewayTTLSettingRepo{}, cfg),
				}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				reqCtx := context.WithValue(context.Background(), ctxkey.Group, &Group{ID: 1, RedactUpstreamErrors: tt.redactUpstream})
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil).WithContext(reqCtx)
				if tt.rule != nil {
					rules := &ErrorPassthroughService{}
					rules.setLocalCache([]*model.ErrorPassthroughRule{tt.rule})
					BindErrorPassthroughService(c, rules)
				}

				require.Error(t, svc.ForwardCountTokens(context.Background(), c, account, parsed))
				wantStatus := tt.wantStatus
				wantBody := tt.want
				if passthrough {
					wantStatus = tt.wantPassthroughSt
					wantBody = tt.wantPassthrough
				}
				require.Equal(t, wantStatus, rec.Code)
				if wantBody != "" {
					require.Equal(t, wantBody, rec.Body.String())
				}
				if tt.wantNotContains != "" {
					require.NotContains(t, rec.Body.String(), tt.wantNotContains)
				}
			})
		}
	}
}
