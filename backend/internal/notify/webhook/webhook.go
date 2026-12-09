// Package webhook validates and delivers outbound notifications to official
// chat-bot webhook endpoints (Feishu/Lark and WeCom) with SSRF protection,
// optional HMAC-SHA256 signing, and non-leaky error handling.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

const (
	// ProviderFeishu identifies Feishu / Lark custom bot webhooks.
	ProviderFeishu = "feishu"
	// ProviderWeCom identifies WeCom (企业微信) group bot webhooks.
	ProviderWeCom = "wecom"

	// MaxURLLength caps stored webhook URLs to prevent oversized inputs.
	MaxURLLength = 512
	// MaxSecretLength caps optional signing secrets.
	MaxSecretLength = 256
	// MaxResponseBytes caps upstream webhook response reads.
	MaxResponseBytes = 16384
	// DefaultTimeout bounds outbound webhook HTTP delivery.
	DefaultTimeout = 10 * time.Second

	maxTitleRunes        = 200
	maxBodyRunes         = 2000
	maxWeComContentBytes = 2048
)

var (
	// ErrUnsupportedProvider indicates an unknown webhook channel type.
	ErrUnsupportedProvider = errors.New("unsupported notification channel")
	// ErrInvalidWebhookURL indicates the URL failed HTTPS or official provider validation.
	ErrInvalidWebhookURL = errors.New("invalid official webhook HTTPS URL")
	// ErrInvalidSecret indicates a malformed or unsupported signing secret.
	ErrInvalidSecret = errors.New("invalid webhook signing secret")
	// ErrDeliveryFailed indicates a network, HTTP status, or response parse error without leaking upstream details.
	ErrDeliveryFailed = errors.New("webhook notification delivery failed")
	// ErrUpstreamRejected indicates the provider API returned a non-zero error code without leaking upstream details.
	ErrUpstreamRejected = errors.New("webhook provider rejected notification")
)

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Message describes one plaintext notification to deliver over a chat bot webhook.
type Message struct {
	Title string
	Body  string
	// Level is "info", "warning", or "critical".
	Level string
	Group string
}

// Sender delivers webhook messages using an SSRF-safe HTTP client.
type Sender struct {
	client *http.Client
	now    func() time.Time
}

// NewSender builds a webhook sender backed by an SSRF-safe, no-redirect HTTP client.
func NewSender(client *http.Client) *Sender {
	if client == nil {
		client = NewSafeHTTPClient(DefaultTimeout)
	}
	return &Sender{
		client: client,
		now:    time.Now,
	}
}

// NewSafeHTTPClient builds an HTTP client that enforces urlvalidator's dial-time
// public-IP check (blocking DNS rebinding, private, loopback, link-local, and
// metadata targets) and rejects all HTTP redirects so POST credentials cannot
// be redirected off-origin.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	client := urlvalidator.NewSafeHTTPClient(urlvalidator.OutboundPolicy{}, urlvalidator.HTTPClientOptions{
		Timeout:               timeout,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
	})
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client
}

// IsSupportedProvider reports whether provider is a supported user webhook channel.
func IsSupportedProvider(provider string) bool {
	return provider == ProviderFeishu || provider == ProviderWeCom
}

// ValidateOfficialURL performs static syntax, HTTPS, urlvalidator, and official
// host/path/query validation for Feishu/Lark and WeCom robot webhooks.
// Returned errors never echo the input URL or embedded credentials.
func ValidateOfficialURL(provider, raw string) error {
	if !IsSupportedProvider(provider) {
		return ErrUnsupportedProvider
	}
	if raw == "" || len(raw) > MaxURLLength {
		return ErrInvalidWebhookURL
	}
	if strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\r\n\t ") {
		return ErrInvalidWebhookURL
	}
	if _, err := urlvalidator.ValidateHTTPSURL(raw, urlvalidator.ValidationOptions{}); err != nil {
		return ErrInvalidWebhookURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil ||
		u.Fragment != "" || strings.Contains(raw, "#") || u.Port() != "" ||
		u.RawPath != "" || strings.Contains(u.RawQuery, ";") {
		return ErrInvalidWebhookURL
	}
	host := strings.ToLower(u.Host)
	if host == "" || strings.HasSuffix(host, ".") {
		return ErrInvalidWebhookURL
	}
	switch provider {
	case ProviderFeishu:
		if host != "open.feishu.cn" && host != "open.larksuite.com" {
			return ErrInvalidWebhookURL
		}
		if u.RawQuery != "" || !strings.HasPrefix(u.Path, "/open-apis/bot/v2/hook/") {
			return ErrInvalidWebhookURL
		}
		token := strings.TrimPrefix(u.Path, "/open-apis/bot/v2/hook/")
		if !tokenPattern.MatchString(token) {
			return ErrInvalidWebhookURL
		}
		return nil
	case ProviderWeCom:
		if host != "qyapi.weixin.qq.com" || u.Path != "/cgi-bin/webhook/send" {
			return ErrInvalidWebhookURL
		}
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(q) != 1 || len(q["key"]) != 1 {
			return ErrInvalidWebhookURL
		}
		if !tokenPattern.MatchString(q.Get("key")) {
			return ErrInvalidWebhookURL
		}
		return nil
	default:
		return ErrUnsupportedProvider
	}
}

// ValidateSecret validates an optional webhook signing secret.
// Only Feishu supports custom bot signing secrets; WeCom must leave it empty.
func ValidateSecret(provider, secret string) error {
	if !IsSupportedProvider(provider) {
		return ErrUnsupportedProvider
	}
	if secret == "" {
		return nil
	}
	if provider != ProviderFeishu {
		return ErrInvalidSecret
	}
	if len(secret) > MaxSecretLength || !utf8.ValidString(secret) {
		return ErrInvalidSecret
	}
	for _, r := range secret {
		if unicode.IsControl(r) {
			return ErrInvalidSecret
		}
	}
	return nil
}

// SignFeishu computes Feishu/Lark's custom robot HMAC-SHA256 signature.
// Specification: key = timestamp + "\n" + secret, payload = "", base64(HMAC-SHA256).
func SignFeishu(timestamp, secret string) string {
	h := hmac.New(sha256.New, []byte(timestamp+"\n"+secret))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// CheckRobotResponse validates a provider's HTTP 200 JSON body without returning
// any upstream body content in error values.
func CheckRobotResponse(provider string, statusCode int, body []byte) error {
	if statusCode != http.StatusOK {
		return ErrDeliveryFailed
	}
	if len(body) > MaxResponseBytes {
		return ErrDeliveryFailed
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return ErrDeliveryFailed
	}
	key := "errcode"
	if provider == ProviderFeishu {
		key = "code"
		if _, ok := fields[key]; !ok {
			key = "StatusCode"
		}
	}
	rawCode, ok := fields[key]
	if !ok {
		return ErrUpstreamRejected
	}
	var code *int
	if json.Unmarshal(rawCode, &code) != nil || code == nil || *code != 0 {
		return ErrUpstreamRejected
	}
	return nil
}

// Send validates the destination with urlvalidator (including DNS/IP checks)
// and delivers one plaintext notification to Feishu or WeCom.
func (s *Sender) Send(ctx context.Context, provider, webhookURL, secret string, msg Message) error {
	if err := ValidateOfficialURL(provider, webhookURL); err != nil {
		return err
	}
	if err := ValidateSecret(provider, secret); err != nil {
		return err
	}
	if _, err := urlvalidator.ValidateOutboundURL(ctx, webhookURL, urlvalidator.OutboundPolicy{}); err != nil {
		return ErrInvalidWebhookURL
	}
	nowFn := time.Now
	if s != nil && s.now != nil {
		nowFn = s.now
	}
	payload, err := buildPayload(provider, secret, msg, nowFn())
	if err != nil {
		return ErrDeliveryFailed
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ErrDeliveryFailed
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return ErrDeliveryFailed
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	client := NewSafeHTTPClient(DefaultTimeout)
	if s != nil && s.client != nil {
		cloned := *s.client
		cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		client = &cloned
	}
	resp, err := client.Do(req)
	if err != nil {
		// Never return url.Error directly because it embeds the webhook URL and bot token.
		return ErrDeliveryFailed
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return ErrDeliveryFailed
	}
	return CheckRobotResponse(provider, resp.StatusCode, respBody)
}

func buildPayload(provider, secret string, msg Message, now time.Time) (map[string]any, error) {
	title := sanitizePlaintext(msg.Title, maxTitleRunes, true)
	body := sanitizePlaintext(msg.Body, maxBodyRunes, false)
	if title == "" {
		title = "Notification"
	}
	switch provider {
	case ProviderFeishu:
		template := feishuHeaderTemplate(msg.Level)
		content := body
		if content == "" {
			content = title
		}
		payload := map[string]any{
			"msg_type": "interactive",
			"card": map[string]any{
				"header": map[string]any{
					"template": template,
					"title": map[string]any{
						"tag":     "plain_text",
						"content": title,
					},
				},
				"elements": []any{
					map[string]any{
						"tag": "div",
						"text": map[string]any{
							"tag":     "plain_text",
							"content": content,
						},
					},
				},
			},
		}
		if secret != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			payload["timestamp"] = ts
			payload["sign"] = SignFeishu(ts, secret)
		}
		return payload, nil
	case ProviderWeCom:
		content := title
		if body != "" {
			content = title + "\n" + body
		}
		content = truncateUTF8Bytes(content, maxWeComContentBytes)
		return map[string]any{
			"msgtype": "text",
			"text": map[string]any{
				"content": content,
			},
		}, nil
	default:
		return nil, ErrUnsupportedProvider
	}
}

func feishuHeaderTemplate(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "critical":
		return "red"
	case "warning":
		return "orange"
	default:
		return "blue"
	}
}

func sanitizePlaintext(raw string, maxRunes int, singleLine bool) string {
	if raw == "" {
		return ""
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	var b strings.Builder
	b.Grow(len(normalized))
	runes := 0
	for _, r := range normalized {
		if r == '\n' {
			if singleLine {
				r = ' '
			}
		} else if r == '\t' {
			r = ' '
		} else if unicode.IsControl(r) {
			continue
		}
		if maxRunes > 0 && runes >= maxRunes {
			break
		}
		_, _ = b.WriteRune(r)
		runes++
	}
	return strings.TrimSpace(b.String())
}

// truncateUTF8Bytes trims s to at most maxBytes without splitting multi-byte UTF-8 runes.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	return strings.TrimSpace(s[:cut])
}
