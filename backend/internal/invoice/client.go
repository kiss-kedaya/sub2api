package invoice

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/shopspring/decimal"
)

const (
	defaultAPITimeout      = 20 * time.Second
	defaultDownloadTimeout = 60 * time.Second
	maxJSONResponseBytes   = 2 << 20  // 2 MiB
	maxDownloadBytes       = 32 << 20 // 32 MiB
	webhookTimestampWindow = 300      // 5 minutes per OpenAPI v2 spec
)

// Upstream status constants defined by the invoice OpenAPI v2 specification.
const (
	StatusQueued     = "QUEUED"
	StatusSubmitting = "SUBMITTING"
	StatusUnknown    = "UNKNOWN"
	StatusPending    = "PENDING"
	StatusCompleted  = "COMPLETED"
	StatusCancelled  = "CANCELLED"
	StatusRejected   = "REJECTED"

	RedFlushStatusNone      = "NONE"
	RedFlushStatusCompleted = "COMPLETED"

	CategoryNormal  = "normal"
	CategorySpecial = "special"

	SellerDefault = "default"
	SellerTech    = "tech"
)

// Webhook header names.
const (
	HeaderWebhookID        = "X-Webhook-Id"
	HeaderWebhookEvent     = "X-Webhook-Event"
	HeaderWebhookTimestamp = "X-Webhook-Timestamp"
	HeaderWebhookSignature = "X-Webhook-Signature"
)

// Webhook event types.
const (
	EventInvoiceAccepted = "invoice.accepted"
	EventInvoiceUpdated  = "invoice.updated"
	EventWebhookTest     = "webhook.test"
)

// OptionsResponse is the response from GET /api/v1/options.
type OptionsResponse struct {
	Rates          map[string]decimal.Decimal `json:"rates"`
	TaxRates       map[string][]string        `json:"tax_rates"`
	ProcessingDays string                     `json:"processing_days"`
	AIEnabled      bool                       `json:"ai_enabled"`
}

// BalanceResponse is the response from GET /api/v1/balance.
type BalanceResponse struct {
	Balance  string `json:"balance"`
	Currency string `json:"currency"`
}

// Buyer identifies the invoice purchaser.
type Buyer struct {
	Name  string `json:"name"`
	TaxID string `json:"tax_id,omitempty"`
}

// CreateInvoiceRequest is the JSON body for POST /api/v1/invoices.
type CreateInvoiceRequest struct {
	OrderID       string `json:"order_id"`
	Buyer         Buyer  `json:"buyer"`
	Amount        string `json:"amount"`
	Item          string `json:"item"`
	Category      string `json:"category,omitempty"`
	Seller        string `json:"seller,omitempty"`
	TaxRate       string `json:"tax_rate,omitempty"`
	Specification string `json:"specification,omitempty"`
	Unit          string `json:"unit,omitempty"`
	Remark        string `json:"remark,omitempty"`
}

// InvoiceSnapshot represents the upstream invoice object returned by
// create, get, sync, cancel, and webhook payloads.
type InvoiceSnapshot struct {
	ID             string               `json:"id"`
	UserID         string               `json:"user_id,omitempty"`
	Username       string               `json:"username,omitempty"`
	Request        CreateInvoiceRequest `json:"request"`
	Current        json.RawMessage      `json:"current,omitempty"`
	Charge         string               `json:"charge"`
	Status         string               `json:"status"`
	Downloadable   bool                 `json:"downloadable"`
	Refunded       bool                 `json:"refunded"`
	RedFlushStatus string               `json:"red_flush_status"`
	CreatedAt      int64                `json:"created_at,omitempty"`
	UpdatedAt      int64                `json:"updated_at,omitempty"`
	RawJSON        json.RawMessage      `json:"-"`
}

// WebhookConfigResponse is returned by GET /api/v1/webhook and PUT /api/v1/webhook.
type WebhookConfigResponse struct {
	URL       string `json:"url"`
	Enabled   bool   `json:"enabled"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
	Secret    string `json:"secret,omitempty"` // Only returned once on PUT.
}

// SaveWebhookRequest is the body for PUT /api/v1/webhook.
type SaveWebhookRequest struct {
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

// WebhookTestResponse is returned by POST /api/v1/webhook/test.
type WebhookTestResponse struct {
	Queued bool `json:"queued"`
}

// WebhookEvent is the envelope sent to the configured webhook endpoint.
type WebhookEvent struct {
	ID        string          `json:"id"`
	Sequence  int64           `json:"sequence"`
	Type      string          `json:"type"`
	CreatedAt int64           `json:"created_at"`
	Data      json.RawMessage `json:"data"`
}

// DownloadResult carries the downloaded file bytes and safe metadata.
type DownloadResult struct {
	ContentType        string
	ContentDisposition string
	Data               []byte
}

// UpstreamError represents an HTTP error returned by the invoice upstream API.
type UpstreamError struct {
	StatusCode int
	Code       string
	Message    string
	RequestID  string
	RetryAfter string
}

func (e *UpstreamError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("invoice upstream error (http=%d code=%s request_id=%s): %s", e.StatusCode, e.Code, e.RequestID, e.Message)
	}
	return fmt.Sprintf("invoice upstream error (http=%d request_id=%s): %s", e.StatusCode, e.RequestID, e.Message)
}

// IsDefiniteRejection reports whether an upstream error definitely did not accept
// the create request (so the invoice request can safely return to PENDING_REVIEW
// without risking duplicate upstream issuance).
func (e *UpstreamError) IsDefiniteRejection() bool {
	if e == nil {
		return false
	}
	switch e.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity:
		return true
	case http.StatusConflict:
		code := strings.ToLower(strings.TrimSpace(e.Code))
		// Only treat explicit non-duplicate conflicts (e.g. insufficient balance)
		// as definite rejections; generic/duplicate conflicts stay UNKNOWN so
		// operators sync before retrying.
		return strings.Contains(code, "balance") || strings.Contains(code, "insufficient") || strings.Contains(code, "quota")
	default:
		return false
	}
}

type upstreamErrorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	RequestID string `json:"request_id"`
}

// NormalizeBaseURL validates and normalizes the upstream invoice API base URL.
// It accepts either "https://host" or "https://host/api/v1" (with optional trailing slash)
// and always returns the origin root without "/api/v1" or trailing slash.
func NormalizeBaseURL(raw string, allowPrivate bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("invoice api base url is required")
	}
	if strings.ContainsAny(trimmed, "\r\n\t\\") {
		return "", errors.New("invoice api base url contains invalid characters")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Hostname() == "" {
		return "", errors.New("invalid invoice api base url")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("invoice api base url must not contain credentials, query, or fragment")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if !allowPrivate && scheme != "https" {
		return "", errors.New("invoice api base url must use https")
	}
	if scheme != "https" && scheme != "http" {
		return "", errors.New("invoice api base url must use https")
	}
	cleanPath := strings.TrimRight(parsed.Path, "/")
	cleanPath = strings.TrimSuffix(cleanPath, "/api/v1")
	if cleanPath != "" {
		return "", errors.New("invoice api base url must be an origin root or end with /api/v1")
	}
	normalized := scheme + "://" + parsed.Host
	if !allowPrivate {
		if err := urlvalidator.ValidateHTTPSOrigin(normalized); err != nil {
			return "", fmt.Errorf("invoice api base url rejected: %w", err)
		}
	}
	return normalized, nil
}

// BaseURLOrigin returns a canonical scheme://host[:port] string for credential-origin binding.
func BaseURLOrigin(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	return urlvalidator.CanonicalOrigin(parsed)
}

// Client talks to the upstream Banknote Hub OpenAPI v2 service.
type Client struct {
	apiHTTP      *http.Client
	downloadHTTP *http.Client
	policy       urlvalidator.OutboundPolicy
}

// NewClient constructs a pooled SSRF-safe invoice API client.
func NewClient() *Client {
	return newClientWithPolicy(urlvalidator.OutboundPolicy{
		AllowPrivate:      false,
		AllowInsecureHTTP: false,
	})
}

// NewClientForTest constructs a client that allows loopback test servers (unit tests only).
func NewClientForTest() *Client {
	if !testing.Testing() {
		panic("invoice.NewClientForTest called outside tests")
	}
	return newClientWithPolicy(urlvalidator.OutboundPolicy{
		AllowPrivate:      true,
		AllowInsecureHTTP: true,
	})
}

// SanitizeDownloadFile validates the upstream Content-Type against a strict safe attachment
// allowlist (forbidding active content such as text/html or image/svg+xml) and produces a
// sanitized ASCII download filename.
func SanitizeDownloadFile(invoiceNo, format, rawContentType string) (mediaType, filename string) {
	safeBase := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return -1
	}, invoiceNo)
	if safeBase == "" {
		safeBase = "invoice"
	}

	if strings.EqualFold(strings.TrimSpace(format), "pdf") {
		return "application/pdf", safeBase + ".pdf"
	}

	parsed := ""
	if trimmed := strings.TrimSpace(rawContentType); trimmed != "" {
		if mt, _, err := mime.ParseMediaType(trimmed); err == nil {
			parsed = strings.ToLower(strings.TrimSpace(mt))
		}
	}

	switch parsed {
	case "application/pdf":
		return "application/pdf", safeBase + ".pdf"
	case "application/xml", "text/xml":
		return parsed, safeBase + ".xml"
	case "application/ofd":
		return "application/ofd", safeBase + ".ofd"
	case "application/zip":
		return "application/zip", safeBase + ".zip"
	case "image/png":
		return "image/png", safeBase + ".png"
	case "image/jpeg":
		return "image/jpeg", safeBase + ".jpg"
	case "application/octet-stream":
		return "application/octet-stream", safeBase + ".bin"
	default:
		return "application/octet-stream", safeBase + ".bin"
	}
}

func newClientWithPolicy(policy urlvalidator.OutboundPolicy) *Client {
	apiClient := urlvalidator.NewSafeHTTPClient(policy, urlvalidator.HTTPClientOptions{
		Timeout:               defaultAPITimeout,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
	})
	// API calls carry a Bearer secret and must never follow 3xx redirects.
	apiClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("redirects are not allowed for invoice api calls")
	}

	downloadClient := urlvalidator.NewSafeHTTPClient(policy, urlvalidator.HTTPClientOptions{
		Timeout:               defaultDownloadTimeout,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   8,
	})
	// Downloads use NewRedirectGuard which blocks private IPs & HTTPS->HTTP downgrade
	// and strips Authorization headers on any cross-origin redirect.

	return &Client{
		apiHTTP:      apiClient,
		downloadHTTP: downloadClient,
		policy:       policy,
	}
}

func (c *Client) prepareEndpoint(ctx context.Context, baseURL, path string) (string, error) {
	normalized, err := NormalizeBaseURL(baseURL, c.policy.AllowPrivate)
	if err != nil {
		return "", err
	}
	if !c.policy.AllowPrivate {
		if _, err := urlvalidator.ValidateOutboundURL(ctx, normalized, c.policy); err != nil {
			return "", fmt.Errorf("invoice upstream target blocked: %w", err)
		}
	}
	return normalized + "/api/v1" + path, nil
}

func (c *Client) doJSON(ctx context.Context, method, baseURL, apiKey, path string, reqBody any, dst any) ([]byte, int, error) {
	endpoint, err := c.prepareEndpoint(ctx, baseURL, path)
	if err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil, 0, errors.New("invoice api key is not configured")
	}

	var bodyReader io.Reader
	if reqBody != nil {
		raw, marshalErr := json.Marshal(reqBody)
		if marshalErr != nil {
			return nil, 0, fmt.Errorf("marshal invoice request: %w", marshalErr)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return nil, 0, fmt.Errorf("build invoice request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.apiHTTP.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("invoice upstream request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read invoice upstream response: %w", err)
	}
	if len(rawResp) > maxJSONResponseBytes {
		return nil, resp.StatusCode, errors.New("invoice upstream response exceeded maximum size")
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return rawResp, resp.StatusCode, parseUpstreamError(resp.StatusCode, resp.Header.Get("Retry-After"), rawResp)
	}

	if dst != nil && len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, dst); err != nil {
			return rawResp, resp.StatusCode, fmt.Errorf("decode invoice upstream response: %w", err)
		}
	}
	return rawResp, resp.StatusCode, nil
}

func parseUpstreamError(statusCode int, retryAfter string, body []byte) *UpstreamError {
	ue := &UpstreamError{
		StatusCode: statusCode,
		RetryAfter: strings.TrimSpace(retryAfter),
	}
	var env upstreamErrorEnvelope
	if json.Unmarshal(body, &env) == nil && (env.Error.Code != "" || env.Error.Message != "") {
		ue.Code = strings.TrimSpace(env.Error.Code)
		ue.Message = strings.TrimSpace(env.Error.Message)
		ue.RequestID = strings.TrimSpace(env.RequestID)
		return ue
	}
	msg := strings.TrimSpace(string(body))
	if len(msg) > 256 {
		msg = msg[:256]
	}
	if msg == "" {
		msg = http.StatusText(statusCode)
	}
	ue.Message = msg
	return ue
}

// GetOptions fetches fee rates and allowed tax rates from GET /api/v1/options.
func (c *Client) GetOptions(ctx context.Context, baseURL, apiKey string) (*OptionsResponse, error) {
	var out OptionsResponse
	if _, _, err := c.doJSON(ctx, http.MethodGet, baseURL, apiKey, "/options", nil, &out); err != nil {
		return nil, err
	}
	if out.Rates == nil {
		out.Rates = map[string]decimal.Decimal{}
	}
	if out.TaxRates == nil {
		out.TaxRates = map[string][]string{}
	}
	return &out, nil
}

// GetBalance queries the merchant's remaining service-fee quota from GET /api/v1/balance.
func (c *Client) GetBalance(ctx context.Context, baseURL, apiKey string) (*BalanceResponse, error) {
	var out BalanceResponse
	if _, _, err := c.doJSON(ctx, http.MethodGet, baseURL, apiKey, "/balance", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateInvoice submits an invoice application via POST /api/v1/invoices.
// Returns the upstream snapshot (HTTP 202 new or HTTP 200 idempotent replay).
func (c *Client) CreateInvoice(ctx context.Context, baseURL, apiKey string, req CreateInvoiceRequest) (*InvoiceSnapshot, error) {
	var out InvoiceSnapshot
	raw, _, err := c.doJSON(ctx, http.MethodPost, baseURL, apiKey, "/invoices", req, &out)
	if err != nil {
		return nil, err
	}
	out.RawJSON = append(json.RawMessage(nil), raw...)
	return &out, nil
}

// GetInvoice reads the latest saved upstream snapshot via GET /api/v1/invoices/{order_id}.
func (c *Client) GetInvoice(ctx context.Context, baseURL, apiKey, orderID string) (*InvoiceSnapshot, error) {
	var out InvoiceSnapshot
	raw, _, err := c.doJSON(ctx, http.MethodGet, baseURL, apiKey, "/invoices/"+url.PathEscape(strings.TrimSpace(orderID)), nil, &out)
	if err != nil {
		return nil, err
	}
	out.RawJSON = append(json.RawMessage(nil), raw...)
	return &out, nil
}

// SyncInvoice actively refreshes upstream state via POST /api/v1/invoices/{order_id}/sync (NO body).
func (c *Client) SyncInvoice(ctx context.Context, baseURL, apiKey, orderID string) (*InvoiceSnapshot, error) {
	var out InvoiceSnapshot
	raw, _, err := c.doJSON(ctx, http.MethodPost, baseURL, apiKey, "/invoices/"+url.PathEscape(strings.TrimSpace(orderID))+"/sync", nil, &out)
	if err != nil {
		return nil, err
	}
	out.RawJSON = append(json.RawMessage(nil), raw...)
	return &out, nil
}

// CancelInvoice cancels a QUEUED or PENDING upstream invoice via POST /api/v1/invoices/{order_id}/cancel (NO body).
func (c *Client) CancelInvoice(ctx context.Context, baseURL, apiKey, orderID string) (*InvoiceSnapshot, error) {
	var out InvoiceSnapshot
	raw, _, err := c.doJSON(ctx, http.MethodPost, baseURL, apiKey, "/invoices/"+url.PathEscape(strings.TrimSpace(orderID))+"/cancel", nil, &out)
	if err != nil {
		return nil, err
	}
	out.RawJSON = append(json.RawMessage(nil), raw...)
	return &out, nil
}

// DownloadInvoice fetches the binary PDF or original invoice attachment from
// GET /api/v1/invoices/{order_id}/download?format=pdf|original (NO body).
func (c *Client) DownloadInvoice(ctx context.Context, baseURL, apiKey, orderID, format string) (*DownloadResult, error) {
	switch format {
	case "pdf", "original":
	default:
		return nil, fmt.Errorf("invalid download format: %q", format)
	}
	endpoint, err := c.prepareEndpoint(ctx, baseURL, "/invoices/"+url.PathEscape(strings.TrimSpace(orderID))+"/download?format="+url.QueryEscape(format))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("invoice api key is not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build invoice download request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))

	resp, err := c.downloadHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("invoice download request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponseBytes))
		return nil, parseUpstreamError(resp.StatusCode, resp.Header.Get("Retry-After"), rawErr)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read invoice download body: %w", err)
	}
	if len(data) > maxDownloadBytes {
		return nil, errors.New("invoice attachment exceeded maximum allowed size")
	}

	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if ct == "" {
		if format == "pdf" {
			ct = "application/pdf"
		} else {
			ct = "application/octet-stream"
		}
	}
	return &DownloadResult{
		ContentType:        ct,
		ContentDisposition: strings.TrimSpace(resp.Header.Get("Content-Disposition")),
		Data:               data,
	}, nil
}

// GetWebhook queries the configured webhook endpoint via GET /api/v1/webhook.
func (c *Client) GetWebhook(ctx context.Context, baseURL, apiKey string) (*WebhookConfigResponse, error) {
	var out WebhookConfigResponse
	if _, _, err := c.doJSON(ctx, http.MethodGet, baseURL, apiKey, "/webhook", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SaveWebhook updates the upstream webhook configuration via PUT /api/v1/webhook and rotates the secret.
func (c *Client) SaveWebhook(ctx context.Context, baseURL, apiKey string, req SaveWebhookRequest) (*WebhookConfigResponse, error) {
	var out WebhookConfigResponse
	if _, _, err := c.doJSON(ctx, http.MethodPut, baseURL, apiKey, "/webhook", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TestWebhook queues a test webhook delivery via POST /api/v1/webhook/test (NO body).
func (c *Client) TestWebhook(ctx context.Context, baseURL, apiKey string) (*WebhookTestResponse, error) {
	var out WebhookTestResponse
	if _, _, err := c.doJSON(ctx, http.MethodPost, baseURL, apiKey, "/webhook/test", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// VerifyWebhook verifies the HMAC-SHA256 signature, replay window (<=300s), and header/body consistency
// on raw bytes BEFORE any JSON re-serialization, per OpenAPI v2 Webhook spec.
func VerifyWebhook(headers http.Header, rawBody []byte, secret string, now time.Time) (*WebhookEvent, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return nil, errors.New("webhook secret is not configured")
	}
	webhookID := strings.TrimSpace(headers.Get(HeaderWebhookID))
	webhookEvent := strings.TrimSpace(headers.Get(HeaderWebhookEvent))
	tsRaw := strings.TrimSpace(headers.Get(HeaderWebhookTimestamp))
	sig := strings.TrimSpace(headers.Get(HeaderWebhookSignature))

	if webhookID == "" || webhookEvent == "" || tsRaw == "" || sig == "" {
		return nil, errors.New("missing required webhook headers")
	}
	for i := 0; i < len(tsRaw); i++ {
		if tsRaw[i] < '0' || tsRaw[i] > '9' {
			return nil, errors.New("invalid webhook timestamp format")
		}
	}
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return nil, errors.New("invalid webhook timestamp")
	}
	diff := now.Unix() - ts
	if diff < 0 {
		diff = -diff
	}
	if diff > webhookTimestampWindow {
		return nil, errors.New("webhook timestamp outside allowed window")
	}

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(tsRaw))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(rawBody)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return nil, errors.New("invalid webhook signature")
	}

	var evt WebhookEvent
	if err := json.Unmarshal(rawBody, &evt); err != nil {
		return nil, fmt.Errorf("invalid webhook json payload: %w", err)
	}
	if strings.TrimSpace(evt.ID) == "" || evt.ID != webhookID {
		return nil, errors.New("webhook payload id mismatch")
	}
	if strings.TrimSpace(evt.Type) == "" || evt.Type != webhookEvent {
		return nil, errors.New("webhook payload event mismatch")
	}
	return &evt, nil
}
