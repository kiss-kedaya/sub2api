package webhook

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func publicResolverCtx(t *testing.T) context.Context {
	t.Helper()
	return urlvalidator.WithResolver(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
}

func TestValidateOfficialURL(t *testing.T) {
	t.Parallel()

	valid := []struct {
		provider string
		raw      string
	}{
		{ProviderFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/11111111-2222-3333-4444-555555555555"},
		{ProviderFeishu, "https://open.larksuite.com/open-apis/bot/v2/hook/abcd_EFGH-1234"},
		{ProviderWeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-wecom-token-01"},
	}
	for _, tc := range valid {
		require.NoError(t, ValidateOfficialURL(tc.provider, tc.raw), tc.raw)
	}

	invalid := []struct {
		provider string
		raw      string
	}{
		{"unknown", "https://open.feishu.cn/open-apis/bot/v2/hook/abc"},
		{ProviderFeishu, ""},
		{ProviderFeishu, "http://open.feishu.cn/open-apis/bot/v2/hook/abc"},
		{ProviderFeishu, "https://open.feishu.cn:443/open-apis/bot/v2/hook/abc"},
		{ProviderFeishu, "https://open.feishu.cn./open-apis/bot/v2/hook/abc"},
		{ProviderFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/"},
		{ProviderFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/abc?extra=1"},
		{ProviderFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/abc#frag"},
		{ProviderFeishu, "https://user:pass@open.feishu.cn/open-apis/bot/v2/hook/abc"},
		{ProviderFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/../other"},
		{ProviderFeishu, "https://open.feishu.cn/not-a-hook"},
		{ProviderFeishu, "https://evil.example.com/open-apis/bot/v2/hook/abc"},
		{ProviderFeishu, "https://127.0.0.1/open-apis/bot/v2/hook/abc"},
		{ProviderFeishu, "https://169.254.169.254/latest/meta-data"},
		{ProviderFeishu, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc"},
		{ProviderWeCom, "http://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc"},
		{ProviderWeCom, "https://qyapi.weixin.qq.com:443/cgi-bin/webhook/send?key=abc"},
		{ProviderWeCom, "https://qyapi.weixin.qq.com./cgi-bin/webhook/send?key=abc"},
		{ProviderWeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send"},
		{ProviderWeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key="},
		{ProviderWeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc&extra=1"},
		{ProviderWeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc;extra=1"},
		{ProviderWeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc&bad=%zz"},
		{ProviderWeCom, "https://open.feishu.cn/open-apis/bot/v2/hook/abc"},
		{ProviderWeCom, "https://localhost/cgi-bin/webhook/send?key=abc"},
		{ProviderWeCom, "https://[::1]/cgi-bin/webhook/send?key=abc"},
		{ProviderWeCom, "https://10.0.0.1/cgi-bin/webhook/send?key=abc"},
		{ProviderFeishu, " https://open.feishu.cn/open-apis/bot/v2/hook/abc"},
	}
	for _, tc := range invalid {
		err := ValidateOfficialURL(tc.provider, tc.raw)
		require.Error(t, err, "expected rejection for %s %q", tc.provider, tc.raw)
		if tc.raw != "" {
			require.NotContains(t, err.Error(), tc.raw, "error must not echo URL")
		}
	}
}

func TestValidateSecret(t *testing.T) {
	t.Parallel()

	require.NoError(t, ValidateSecret(ProviderFeishu, ""))
	require.NoError(t, ValidateSecret(ProviderFeishu, "sec_synthetic_123"))
	require.ErrorIs(t, ValidateSecret(ProviderFeishu, "bad\nsecret"), ErrInvalidSecret)
	require.ErrorIs(t, ValidateSecret(ProviderFeishu, strings.Repeat("a", MaxSecretLength+1)), ErrInvalidSecret)

	require.NoError(t, ValidateSecret(ProviderWeCom, ""))
	require.ErrorIs(t, ValidateSecret(ProviderWeCom, "wecom-has-no-secret"), ErrInvalidSecret)
}

func TestSendFeishuWithSigningAndPlaintextSanitization(t *testing.T) {
	t.Parallel()

	fixedNow := time.Unix(1700000000, 0).UTC()
	var gotPayload map[string]any
	sender := NewSender(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			require.Equal(t, http.MethodPost, req.Method)
			require.Equal(t, "application/json; charset=utf-8", req.Header.Get("Content-Type"))
			require.NoError(t, json.NewDecoder(req.Body).Decode(&gotPayload))
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"code":0,"msg":"success"}`)),
				Header:     http.Header{},
			}, nil
		}),
	})
	sender.now = func() time.Time { return fixedNow }

	err := sender.Send(
		publicResolverCtx(t),
		ProviderFeishu,
		"https://open.larksuite.com/open-apis/bot/v2/hook/synthetic-lark-hook",
		"synthetic-signing-secret",
		Message{
			Title: "余额不足\r\nAlert\x00",
			Body:  "当前余额 1.23\r\n请及时充值\x07",
			Level: "warning",
		},
	)
	require.NoError(t, err)
	require.Equal(t, "interactive", gotPayload["msg_type"])
	require.Equal(t, "1700000000", gotPayload["timestamp"])
	require.Equal(t, SignFeishu("1700000000", "synthetic-signing-secret"), gotPayload["sign"])

	card, ok := gotPayload["card"].(map[string]any)
	require.True(t, ok)
	header, ok := card["header"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "orange", header["template"])
	headerTitle, ok := header["title"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "plain_text", headerTitle["tag"])
	require.Equal(t, "余额不足 Alert", headerTitle["content"])

	elements, ok := card["elements"].([]any)
	require.True(t, ok)
	require.Len(t, elements, 1)
	elem, ok := elements[0].(map[string]any)
	require.True(t, ok)
	text, ok := elem["text"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "plain_text", text["tag"])
	require.Equal(t, "当前余额 1.23\n请及时充值", text["content"])
}

func TestSendWeComPlaintextAndStatusCodeCheck(t *testing.T) {
	t.Parallel()

	var gotPayload map[string]any
	sender := NewSender(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			require.NoError(t, json.NewDecoder(req.Body).Decode(&gotPayload))
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"errcode":0,"errmsg":"ok"}`)),
				Header:     http.Header{},
			}, nil
		}),
	})

	err := sender.Send(
		publicResolverCtx(t),
		ProviderWeCom,
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-wecom-key",
		"",
		Message{Title: "充值到账", Body: "余额 +10.000", Level: "info"},
	)
	require.NoError(t, err)
	require.Equal(t, "text", gotPayload["msgtype"])
	textObj, ok := gotPayload["text"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "充值到账\n余额 +10.000", textObj["content"])

	// Long multi-byte CJK payloads must stay strictly within WeCom's 2048-byte UTF-8 ceiling.
	longBody := strings.Repeat("余额提醒测试", 400) // 2400 runes = 7200 UTF-8 bytes
	err = sender.Send(
		publicResolverCtx(t),
		ProviderWeCom,
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-wecom-key",
		"",
		Message{Title: "超长通知测试", Body: longBody, Level: "warning"},
	)
	require.NoError(t, err)
	longTextObj, ok := gotPayload["text"].(map[string]any)
	require.True(t, ok)
	longContent, ok := longTextObj["content"].(string)
	require.True(t, ok)
	require.LessOrEqual(t, len(longContent), maxWeComContentBytes)
	require.True(t, strings.HasPrefix(longContent, "超长通知测试\n"))
}

func TestSendBlocksPrivateDNSRebindingAndRedirectsAndDoesNotLeakUpstreamBody(t *testing.T) {
	t.Parallel()

	t.Run("private DNS resolution rejected before HTTP send", func(t *testing.T) {
		called := false
		sender := NewSender(&http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				called = true
				return nil, nil
			}),
		})
		privateCtx := urlvalidator.WithResolver(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		})
		err := sender.Send(privateCtx, ProviderFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/secret-token-xyz", "", Message{Title: "t"})
		require.ErrorIs(t, err, ErrInvalidWebhookURL)
		require.False(t, called)
		require.NotContains(t, err.Error(), "secret-token-xyz")
		require.NotContains(t, err.Error(), "127.0.0.1")
	})

	t.Run("redirect response is not followed and fails cleanly", func(t *testing.T) {
		hops := 0
		sender := NewSender(&http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				hops++
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"http://169.254.169.254/latest/meta-data"}},
					Body:       io.NopCloser(strings.NewReader("redirect secret internal body")),
				}, nil
			}),
		})
		err := sender.Send(publicResolverCtx(t), ProviderWeCom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-secret-key", "", Message{Title: "t"})
		require.ErrorIs(t, err, ErrDeliveryFailed)
		require.Equal(t, 1, hops)
		require.NotContains(t, err.Error(), "synthetic-secret-key")
		require.NotContains(t, err.Error(), "169.254.169.254")
		require.NotContains(t, err.Error(), "redirect secret internal body")
	})

	t.Run("upstream non-zero error code does not leak response body", func(t *testing.T) {
		sender := NewSender(&http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"code":19021,"msg":"sign match fail raw detail"}`)),
					Header:     http.Header{},
				}, nil
			}),
		})
		err := sender.Send(publicResolverCtx(t), ProviderFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/synthetic-token", "sec", Message{Title: "t"})
		require.ErrorIs(t, err, ErrUpstreamRejected)
		require.NotContains(t, err.Error(), "19021")
		require.NotContains(t, err.Error(), "sign match fail")
	})

	t.Run("feishu legacy StatusCode 0 accepted", func(t *testing.T) {
		sender := NewSender(&http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"StatusCode":0,"StatusMessage":"success"}`)),
					Header:     http.Header{},
				}, nil
			}),
		})
		err := sender.Send(publicResolverCtx(t), ProviderFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/synthetic-token", "", Message{Title: "t"})
		require.NoError(t, err)
	})
}
