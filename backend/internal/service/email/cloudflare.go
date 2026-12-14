package email

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

const (
	EmailRelayProviderSMTP       = "smtp"
	EmailRelayProviderCloudflare = "cloudflare"

	cloudflareEmailAPIHost           = "api.cloudflare.com"
	cloudflareEmailAPIDefaultBaseURL = "https://api.cloudflare.com/client/v4"
	cloudflareEmailMaxResponseBytes  = 64 * 1024
	cloudflareEmailRetryAfterMin     = 5 * time.Second
	cloudflareEmailRetryAfterMax     = 10 * time.Minute
)

var (
	cloudflareEmailHTTPOnce   sync.Once
	cloudflareEmailHTTPClient *http.Client

	cloudflareEmailBaseURLMu       sync.RWMutex
	cloudflareEmailBaseURLOverride string
)

// SetCloudflareEmailAPIBaseURLForTest overrides the Cloudflare Email Service REST API
// base URL in unit tests. Pass "" to restore the production endpoint.
func SetCloudflareEmailAPIBaseURLForTest(baseURL string) {
	cloudflareEmailBaseURLMu.Lock()
	cloudflareEmailBaseURLOverride = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	cloudflareEmailBaseURLMu.Unlock()
}

func getCloudflareEmailAPIBaseURL() string {
	cloudflareEmailBaseURLMu.RLock()
	override := cloudflareEmailBaseURLOverride
	cloudflareEmailBaseURLMu.RUnlock()
	if override != "" {
		return override
	}
	return cloudflareEmailAPIDefaultBaseURL
}

func getCloudflareEmailHTTPClient() *http.Client {
	cloudflareEmailHTTPOnce.Do(func() {
		transport := &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				safeDial := urlvalidator.NewSafeDialContext(urlvalidator.OutboundPolicy{
					AllowPrivate: SMTPAllowPrivateTargetsFlag.Load(),
				})
				return safeDial(ctx, network, addr)
			},
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   smtpDialTimeout,
			ExpectContinueTimeout: 1 * time.Second,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		}
		cloudflareEmailHTTPClient = &http.Client{
			Transport: transport,
			Timeout:   smtpIOTimeout,
			// Never follow redirects on Bearer-token authenticated API calls
			// (prevents credential leakage and HTTPS->HTTP downgrades).
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	})
	return cloudflareEmailHTTPClient
}

// NormalizeEmailRelayProvider normalizes a relay transport provider identifier.
func NormalizeEmailRelayProvider(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case EmailRelayProviderCloudflare, "cloudflare_email", "cf":
		return EmailRelayProviderCloudflare
	default:
		return EmailRelayProviderSMTP
	}
}

// IsValidEmailRelayProvider reports whether raw is a recognized relay provider.
func IsValidEmailRelayProvider(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", EmailRelayProviderSMTP, EmailRelayProviderCloudflare:
		return true
	default:
		return false
	}
}

// IsValidCloudflareAccountID validates a Cloudflare account identifier so it is
// safe to interpolate into the Email Sending REST API path.
func IsValidCloudflareAccountID(raw string) bool {
	id := strings.TrimSpace(raw)
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		isDigit := ch >= '0' && ch <= '9'
		isLower := ch >= 'a' && ch <= 'z'
		isUpper := ch >= 'A' && ch <= 'Z'
		if !isDigit && !isLower && !isUpper && ch != '-' && ch != '_' {
			return false
		}
	}
	return true
}

// cloudflareEmailAPIError captures structured failures returned by Cloudflare Email Service.
type cloudflareEmailAPIError struct {
	HTTPStatus       int
	Code             int
	Message          string
	RecipientOnly    bool
	SenderSuppressed bool
	AllowFailover    bool
	RetryAfter       time.Duration
}

func (e *cloudflareEmailAPIError) Error() string {
	if e == nil {
		return ""
	}
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = http.StatusText(e.HTTPStatus)
	}
	if e.Code > 0 {
		return fmt.Sprintf("cloudflare email api error (status=%d, code=%d): %s", e.HTTPStatus, e.Code, msg)
	}
	return fmt.Sprintf("cloudflare email api error (status=%d): %s", e.HTTPStatus, msg)
}

type cloudflareEmailAddress struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
}

type cloudflareSendEmailPayload struct {
	From    any    `json:"from"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	HTML    string `json:"html"`
	Text    string `json:"text,omitempty"`
}

type cloudflareAPIErrorItem struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cloudflareSendEmailResult struct {
	MessageID            string   `json:"message_id"`
	Delivered            []string `json:"delivered"`
	Queued               []string `json:"queued"`
	PermanentBounces     []string `json:"permanent_bounces"`
	SuppressedRecipients []string `json:"suppressed_recipients"`
}

type cloudflareSendEmailResponse struct {
	Success bool                       `json:"success"`
	Errors  []cloudflareAPIErrorItem   `json:"errors"`
	Result  *cloudflareSendEmailResult `json:"result"`
}

type cloudflareBaseEnvelope struct {
	Success bool                     `json:"success"`
	Errors  []cloudflareAPIErrorItem `json:"errors"`
}

func firstCloudflareAPIError(items []cloudflareAPIErrorItem, httpStatus int) (int, string) {
	for _, item := range items {
		if item.Code != 0 || strings.TrimSpace(item.Message) != "" {
			return item.Code, strings.TrimSpace(item.Message)
		}
	}
	return 0, http.StatusText(httpStatus)
}

func parseCloudflareRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	var d time.Duration
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return 0
		}
		d = time.Duration(secs) * time.Second
	} else if t, err := http.ParseTime(raw); err == nil {
		d = t.Sub(now)
		if d <= 0 {
			return 0
		}
	} else {
		return 0
	}
	if d < cloudflareEmailRetryAfterMin {
		return cloudflareEmailRetryAfterMin
	}
	if d > cloudflareEmailRetryAfterMax {
		return cloudflareEmailRetryAfterMax
	}
	return d
}

func classifyCloudflareEmailAPIError(apiErr *cloudflareEmailAPIError) (class string, recipientOnly bool, initialCooldown time.Duration) {
	if apiErr == nil {
		return "", false, 0
	}
	if apiErr.SenderSuppressed {
		return "sender_suppressed", false, 10 * time.Minute
	}
	if apiErr.RecipientOnly {
		return "recipient_invalid", true, 0
	}
	msg := strings.ToLower(strings.TrimSpace(apiErr.Message))

	// Code 10205 can indicate either a suppressed recipient or a suppressed sender.
	// Callers that resolved sender suppression set SenderSuppressed=true above;
	// when the disambiguation probe fails, AllowFailover=true fails open to backup
	// relays instead of misclassifying as recipient-only; fallback string check
	// handles direct error construction.
	if apiErr.Code == 10205 {
		if strings.Contains(msg, "sender") {
			return "sender_suppressed", false, 10 * time.Minute
		}
		if apiErr.AllowFailover {
			return "cloudflare_api_error", false, 30 * time.Second
		}
		return "recipient_invalid", true, 0
	}

	// Plan restriction (403 / 10208): Workers Free plan only allows verified destination addresses.
	// Allow failover to backup SMTP relays with a short cooldown so verified/other traffic can recover.
	if apiErr.Code == 10208 || strings.Contains(msg, "recipient_plan_restricted") {
		return "policy_blocked", false, 2 * time.Minute
	}

	// Auth / permission / account / sender-domain misconfiguration: fail over with 10m cooldown.
	switch apiErr.Code {
	case 10101, 10102, 10103, 10105, 10203, 10204, 10207:
		return "auth_failed", false, 10 * time.Minute
	}
	if apiErr.HTTPStatus == http.StatusUnauthorized || apiErr.HTTPStatus == http.StatusForbidden {
		return "auth_failed", false, 10 * time.Minute
	}

	// Rate limit (429 / 10004) or setup in progress (409 / 10206).
	if apiErr.HTTPStatus == http.StatusTooManyRequests || apiErr.HTTPStatus == http.StatusConflict ||
		apiErr.Code == 10004 || apiErr.Code == 10206 {
		cooldown := 30 * time.Second
		if (apiErr.HTTPStatus == http.StatusTooManyRequests || apiErr.Code == 10004) && apiErr.RetryAfter > 0 {
			cooldown = apiErr.RetryAfter
		}
		return "rate_or_policy", false, cooldown
	}

	// 5xx transient server / upstream auth errors.
	if apiErr.HTTPStatus >= http.StatusInternalServerError || apiErr.Code == 10002 || apiErr.Code == 10003 || apiErr.Code == 10100 {
		return "transport_error", false, 30 * time.Second
	}

	return "cloudflare_api_error", false, 30 * time.Second
}

// CloudflareEmailPublicTestMessage maps internal Cloudflare Email Service test errors
// to safe, actionable admin-facing messages without leaking tokens or internal network details.
func CloudflareEmailPublicTestMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrEmailRecipientUnroutable) {
		return "Cloudflare Email Service test failed: recipient email domain cannot receive mail"
	}
	var apiErr *cloudflareEmailAPIError
	if errors.As(err, &apiErr) && apiErr != nil {
		switch apiErr.Code {
		case 10101, 10102, 10103, 10105:
			return "Cloudflare Email Service test failed: invalid API token or missing Email Sending Edit permission"
		case 10203, 10204:
			return "Cloudflare Email Service test failed: sender domain is not configured or Email Sending is disabled"
		case 10207:
			return "Cloudflare Email Service test failed: Email Sending is suspended for this Cloudflare account"
		case 10208:
			return "Cloudflare Email Service test failed: current Cloudflare plan only allows sending to verified destination addresses"
		case 10205:
			return "Cloudflare Email Service test failed: recipient or sender address is on the suppression list"
		case 10206:
			return "Cloudflare Email Service test failed: domain setup is still in progress, please retry later"
		case 10004:
			return "Cloudflare Email Service test failed: rate limit or daily sending quota exceeded"
		}
		if apiErr.HTTPStatus == http.StatusUnauthorized || apiErr.HTTPStatus == http.StatusForbidden {
			return "Cloudflare Email Service test failed: authentication or permission denied (check Account ID and API token)"
		}
		if apiErr.HTTPStatus == http.StatusNotFound {
			return "Cloudflare Email Service test failed: account or Email Sending resource not found (check Account ID)"
		}
		if apiErr.HTTPStatus == http.StatusTooManyRequests {
			return "Cloudflare Email Service test failed: rate limit or daily sending quota exceeded"
		}
		if apiErr.RecipientOnly {
			return "Cloudflare Email Service test failed: recipient address was rejected or suppressed"
		}
	}
	return "Cloudflare Email Service test failed: unable to connect or send"
}

func (s *EmailService) sendViaCloudflareEmailAPI(ctx context.Context, config *SMTPConfig, to, subject, body string) error {
	if config == nil {
		return errors.New("missing cloudflare email configuration")
	}
	accountID := strings.TrimSpace(config.AccountID)
	if !IsValidCloudflareAccountID(accountID) {
		return errors.New("invalid cloudflare account id")
	}
	apiToken := strings.TrimSpace(config.Password)
	if apiToken == "" {
		return errors.New("cloudflare api token is required")
	}
	if ContainsSMTPUnsafeChars(apiToken) || ContainsSMTPUnsafeChars(config.From) ||
		ContainsSMTPUnsafeChars(config.FromName) || ContainsSMTPUnsafeChars(to) || ContainsSMTPUnsafeChars(subject) {
		return ErrSubsiteSMTPHeaderInjection
	}

	fromAddress, err := ParseSMTPAddress(config.From, "from")
	if err != nil {
		return err
	}
	recipientAddress, err := ParseSMTPAddress(to, "recipient")
	if err != nil {
		return err
	}
	if err := CheckRecipientDeliverability(ctx, recipientAddress.Address, nil); err != nil {
		return err
	}

	fromName := SanitizeEmailHeader(config.FromName)
	if strings.TrimSpace(fromName) == "" {
		fromName = fromAddress.Name
	}
	var fromField any = fromAddress.Address
	if fromName != "" {
		fromField = cloudflareEmailAddress{
			Address: fromAddress.Address,
			Name:    fromName,
		}
	}

	payload := cloudflareSendEmailPayload{
		From:    fromField,
		To:      recipientAddress.Address,
		Subject: SanitizeEmailHeader(subject),
		HTML:    body,
		Text:    htmlToPlainText(body),
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal cloudflare email payload: %w", err)
	}

	reqCtx := ctx
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	var wroteRequest atomic.Bool
	traceCtx := httptrace.WithClientTrace(reqCtx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				wroteRequest.Store(true)
			}
		},
	})

	endpoint := fmt.Sprintf("%s/accounts/%s/email/sending/send", getCloudflareEmailAPIBaseURL(), url.PathEscape(accountID))
	req, err := http.NewRequestWithContext(traceCtx, http.MethodPost, endpoint, bytes.NewReader(payloadBytes))
	if err != nil {
		return fmt.Errorf("build cloudflare email request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := getCloudflareEmailHTTPClient().Do(req)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return err
		}
		if urlvalidator.IsOutboundTargetRejected(err) || IsSMTPSecurityRejection(err) {
			return ErrSMTPTargetBlocked
		}
		if wroteRequest.Load() {
			return smtpAmbiguousSubmissionError{err: fmt.Errorf("cloudflare email api post-write error: %w", err)}
		}
		return fmt.Errorf("cloudflare email api request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, cloudflareEmailMaxResponseBytes))
	if readErr != nil {
		if ctx != nil && ctx.Err() != nil {
			return readErr
		}
		if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
			return smtpAmbiguousSubmissionError{err: fmt.Errorf("cloudflare email api read response: %w", readErr)}
		}
		return fmt.Errorf("cloudflare email api read error response: %w", readErr)
	}

	var parsed cloudflareSendEmailResponse
	unmarshalErr := json.Unmarshal(respBytes, &parsed)

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		if unmarshalErr != nil {
			return smtpAmbiguousSubmissionError{err: fmt.Errorf("cloudflare email api decode 2xx response: %w", unmarshalErr)}
		}
		if !parsed.Success {
			return s.buildCloudflareEmailAPIError(reqCtx, resp.StatusCode, resp.Header.Get("Retry-After"), parsed.Errors, accountID, apiToken, fromAddress.Address)
		}
		if parsed.Result != nil && len(parsed.Result.Delivered) == 0 && len(parsed.Result.Queued) == 0 {
			if len(parsed.Result.PermanentBounces) > 0 {
				return &cloudflareEmailAPIError{
					HTTPStatus:    resp.StatusCode,
					Code:          10299,
					Message:       "recipient permanently bounced",
					RecipientOnly: true,
				}
			}
			if len(parsed.Result.SuppressedRecipients) > 0 {
				return &cloudflareEmailAPIError{
					HTTPStatus:    resp.StatusCode,
					Code:          10205,
					Message:       "email.sending.error.email.recipient_suppressed",
					RecipientOnly: true,
				}
			}
		}
		return nil
	}

	return s.buildCloudflareEmailAPIError(reqCtx, resp.StatusCode, resp.Header.Get("Retry-After"), parsed.Errors, accountID, apiToken, fromAddress.Address)
}

func (s *EmailService) buildCloudflareEmailAPIError(
	ctx context.Context,
	httpStatus int,
	retryAfterHeader string,
	errorsList []cloudflareAPIErrorItem,
	accountID, apiToken, senderAddress string,
) *cloudflareEmailAPIError {
	code, msg := firstCloudflareAPIError(errorsList, httpStatus)
	var (
		senderSuppressed bool
		recipientOnly    bool
		allowFailover    bool
	)
	if code == 10205 {
		if strings.Contains(strings.ToLower(msg), "sender") {
			senderSuppressed = true
		} else {
			suppressed, probeErr := s.checkCloudflareSenderSuppressed(ctx, accountID, apiToken, senderAddress)
			switch {
			case probeErr != nil:
				// Probe failed (network/timeout/5xx/429/invalid JSON): fail open to failover.
				allowFailover = true
			case suppressed:
				senderSuppressed = true
			default:
				recipientOnly = true
			}
		}
	}
	var retryAfter time.Duration
	if httpStatus == http.StatusTooManyRequests || code == 10004 {
		now := time.Now()
		if s != nil {
			now = s.ensureRelayPool().currentTime()
		}
		retryAfter = parseCloudflareRetryAfter(retryAfterHeader, now)
	}
	return &cloudflareEmailAPIError{
		HTTPStatus:       httpStatus,
		Code:             code,
		Message:          msg,
		RecipientOnly:    recipientOnly,
		SenderSuppressed: senderSuppressed,
		AllowFailover:    allowFailover,
		RetryAfter:       retryAfter,
	}
}

type cloudflareSuppressionEntry struct {
	Address   string `json:"address"`
	Email     string `json:"email"`
	Direction string `json:"direction"`
}

type cloudflareSuppressionsListResponse struct {
	Success bool                         `json:"success"`
	Result  []cloudflareSuppressionEntry `json:"result"`
}

// checkCloudflareSenderSuppressed disambiguates Cloudflare's 10205 error code
// (which uses the same message for both suppressed senders and suppressed recipients)
// by checking the account's suppression list for the configured sender address.
// Returns a non-nil error if the probe could not be completed so callers can fail open.
func (s *EmailService) checkCloudflareSenderSuppressed(ctx context.Context, accountID, apiToken, senderAddress string) (bool, error) {
	sender := strings.ToLower(strings.TrimSpace(senderAddress))
	if sender == "" || !IsValidCloudflareAccountID(accountID) || strings.TrimSpace(apiToken) == "" {
		return false, errors.New("incomplete cloudflare suppression probe parameters")
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(baseCtx, 3*time.Second)
	defer cancel()

	endpoint := fmt.Sprintf(
		"%s/accounts/%s/email/sending/suppressions?direction=from&per_page=10&search=%s",
		getCloudflareEmailAPIBaseURL(),
		url.PathEscape(accountID),
		url.QueryEscape(sender),
	)
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+apiToken)
	req.Header.Set("Accept", "application/json")

	resp, err := getCloudflareEmailHTTPClient().Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Errorf("cloudflare suppressions probe returned status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, cloudflareEmailMaxResponseBytes))
	if err != nil {
		return false, err
	}
	var parsed cloudflareSuppressionsListResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return false, err
	}
	if !parsed.Success {
		return false, errors.New("cloudflare suppressions probe returned success=false")
	}
	for _, entry := range parsed.Result {
		if entry.Direction != "" && !strings.EqualFold(strings.TrimSpace(entry.Direction), "from") {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(entry.Address), sender) ||
			strings.EqualFold(strings.TrimSpace(entry.Email), sender) {
			return true, nil
		}
	}
	return false, nil
}

func (s *EmailService) testCloudflareEmailConnection(ctx context.Context, config *SMTPConfig) error {
	if config == nil {
		return errors.New("missing cloudflare email configuration")
	}
	accountID := strings.TrimSpace(config.AccountID)
	if !IsValidCloudflareAccountID(accountID) {
		return errors.New("invalid cloudflare account id")
	}
	apiToken := strings.TrimSpace(config.Password)
	if apiToken == "" {
		return errors.New("cloudflare api token is required")
	}
	if ContainsSMTPUnsafeChars(apiToken) || ContainsSMTPUnsafeChars(config.From) {
		return ErrSubsiteSMTPHeaderInjection
	}
	if strings.TrimSpace(config.From) != "" {
		if _, err := ParseSMTPAddress(config.From, "from"); err != nil {
			return err
		}
	}

	reqCtx := ctx
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	// GET /accounts/{account_id}/email/sending/suppressions?per_page=1 accepts
	// "Email Sending Write" (the same permission required for /send) as well as
	// "Email Sending Read", validating both Account ID and API token without sending mail.
	endpoint := fmt.Sprintf("%s/accounts/%s/email/sending/suppressions?per_page=1", getCloudflareEmailAPIBaseURL(), url.PathEscape(accountID))
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("build cloudflare email verify request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiToken)
	req.Header.Set("Accept", "application/json")

	resp, err := getCloudflareEmailHTTPClient().Do(req)
	if err != nil {
		if urlvalidator.IsOutboundTargetRejected(err) || IsSMTPSecurityRejection(err) {
			return ErrSMTPTargetBlocked
		}
		return fmt.Errorf("cloudflare email verify request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, cloudflareEmailMaxResponseBytes))
	if err != nil {
		return fmt.Errorf("cloudflare email verify read response: %w", err)
	}

	var parsed cloudflareBaseEnvelope
	_ = json.Unmarshal(respBytes, &parsed)

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices && parsed.Success {
		return nil
	}

	code, msg := firstCloudflareAPIError(parsed.Errors, resp.StatusCode)
	return &cloudflareEmailAPIError{
		HTTPStatus: resp.StatusCode,
		Code:       code,
		Message:    msg,
	}
}

// htmlToPlainText derives a readable plain-text twin from an HTML email body so
// Cloudflare Email Service always delivers multipart text+html for better inbox placement.
func htmlToPlainText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))

	inTag := false
	skipTag := ""
	tagBuf := strings.Builder{}
	inAnchor := false
	anchorHref := ""
	anchorText := strings.Builder{}
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if inTag {
			if ch == '>' {
				inTag = false
				rawTag := strings.TrimSpace(tagBuf.String())
				tagBuf.Reset()
				tag := strings.ToLower(rawTag)
				tagName := tag
				if idx := strings.IndexAny(tagName, " \t\r\n/"); idx >= 0 {
					if strings.HasPrefix(tagName, "/") {
						closing := strings.TrimPrefix(tagName, "/")
						if sp := strings.IndexAny(closing, " \t\r\n"); sp >= 0 {
							closing = closing[:sp]
						}
						if skipTag != "" && closing == skipTag {
							skipTag = ""
							continue
						}
						if skipTag == "" && closing == "a" && inAnchor {
							if anchorHref != "" {
								visible := strings.TrimSpace(html.UnescapeString(anchorText.String()))
								if !strings.Contains(strings.ToLower(visible), strings.ToLower(anchorHref)) {
									if visible != "" {
										_, _ = b.WriteString(" (")
										_, _ = b.WriteString(html.EscapeString(anchorHref))
										_ = b.WriteByte(')')
									} else {
										_, _ = b.WriteString(html.EscapeString(anchorHref))
									}
								}
							}
							inAnchor = false
							anchorHref = ""
							anchorText.Reset()
							continue
						}
						if skipTag == "" && isHTMLBlockBreakTag(closing) {
							_ = b.WriteByte('\n')
						}
						continue
					}
					tagName = tagName[:idx]
				}
				if skipTag != "" {
					continue
				}
				switch tagName {
				case "style", "script", "head":
					skipTag = tagName
				case "br", "hr":
					_ = b.WriteByte('\n')
				case "a":
					inAnchor = true
					anchorHref = extractSafeHTMLAnchorHref(rawTag)
					anchorText.Reset()
				}
			} else {
				_ = tagBuf.WriteByte(ch)
			}
			continue
		}
		if ch == '<' {
			inTag = true
			tagBuf.Reset()
			continue
		}
		if skipTag != "" {
			continue
		}
		_ = b.WriteByte(ch)
		if inAnchor {
			_ = anchorText.WriteByte(ch)
		}
	}

	unescaped := html.UnescapeString(b.String())
	lines := strings.Split(strings.ReplaceAll(unescaped, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blankRun := 0
	for _, line := range lines {
		clean := strings.Join(strings.Fields(line), " ")
		if clean == "" {
			blankRun++
			if blankRun <= 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, clean)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func isHTMLBlockBreakTag(tag string) bool {
	switch tag {
	case "p", "div", "tr", "li", "h1", "h2", "h3", "h4", "h5", "h6", "section", "article", "header", "footer":
		return true
	default:
		return false
	}
}

// extractSafeHTMLAnchorHref extracts an http/https/mailto href destination from
// an opening <a> tag (preserving original URL casing and unescaping HTML entities).
func extractSafeHTMLAnchorHref(rawTag string) string {
	lower := strings.ToLower(rawTag)
	searchFrom := 0
	for {
		rel := strings.Index(lower[searchFrom:], "href")
		if rel < 0 {
			return ""
		}
		idx := searchFrom + rel
		// Require whitespace before attribute name (avoid matching data-href, etc.).
		if idx == 0 || !strings.ContainsRune(" \t\r\n", rune(lower[idx-1])) {
			searchFrom = idx + 4
			continue
		}
		pos := idx + 4
		for pos < len(rawTag) && strings.ContainsRune(" \t\r\n", rune(rawTag[pos])) {
			pos++
		}
		if pos >= len(rawTag) || rawTag[pos] != '=' {
			searchFrom = pos
			continue
		}
		pos++
		for pos < len(rawTag) && strings.ContainsRune(" \t\r\n", rune(rawTag[pos])) {
			pos++
		}
		if pos >= len(rawTag) {
			return ""
		}
		var rawVal string
		if quote := rawTag[pos]; quote == '"' || quote == '\'' {
			end := strings.IndexByte(rawTag[pos+1:], quote)
			if end < 0 {
				return ""
			}
			rawVal = rawTag[pos+1 : pos+1+end]
		} else {
			end := strings.IndexAny(rawTag[pos:], " \t\r\n>")
			if end < 0 {
				rawVal = rawTag[pos:]
			} else {
				rawVal = rawTag[pos : pos+end]
			}
		}
		href := strings.TrimSpace(html.UnescapeString(rawVal))
		hrefLower := strings.ToLower(href)
		if strings.HasPrefix(hrefLower, "https://") || strings.HasPrefix(hrefLower, "http://") || strings.HasPrefix(hrefLower, "mailto:") {
			return href
		}
		return ""
	}
}
