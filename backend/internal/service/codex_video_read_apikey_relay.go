package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	openAIVideoAPIKeyFilesPurpose     = "user_data"
	openAIVideoAPIKeyUploadTimeout    = openaivideo.DefaultUploadTimeout
	openAIVideoAPIKeyDeleteTimeout    = 5 * time.Second
	maxOpenAIAPIKeyFilesResponseBytes = 1 << 20
	maxOpenAIAPIKeyFileIDLen          = 256
)

func (s *OpenAIGatewayService) resolveOpenAIAPIKeyVideoReadURLs(account *Account) (filesURL, responsesURL string, err error) {
	if account == nil || account.Type != AccountTypeAPIKey {
		return "", "", errors.New("account must be an OpenAI API key account")
	}
	baseURL := strings.TrimSpace(account.GetOpenAIBaseURL())
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	validatedURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return "", "", err
	}
	return buildOpenAIFilesURL(validatedURL, "", false), buildOpenAIResponsesURLForPlatform(account.Platform, validatedURL), nil
}

func resolveOpenAIAPIKeyVideoHeaderTimeout(idleTimeout time.Duration) time.Duration {
	if idleTimeout <= 0 {
		return 0
	}
	return idleTimeout * openaivideo.MaxInferenceTurns
}

func isValidUpstreamVideoFileID(id string) bool {
	if len(id) == 0 || len(id) > maxOpenAIAPIKeyFileIDLen {
		return false
	}
	if id == "." || id == ".." || strings.Contains(id, "..") {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c <= 0x20 || c >= 0x7f {
			return false
		}
		switch c {
		case '/', '\\', '?', '#', '%':
			return false
		}
	}
	return true
}

func buildVideoMultipartFraming(filename string) (contentType string, prefixBytes, suffixBytes []byte) {
	boundary := multipart.NewWriter(io.Discard).Boundary()
	safeFilename := openaivideo.SanitizeFilename(filename)

	prefixBytes = []byte("--" + boundary +
		"\r\nContent-Disposition: form-data; name=\"purpose\"\r\n\r\n" +
		openAIVideoAPIKeyFilesPurpose +
		"\r\n--" + boundary +
		"\r\nContent-Disposition: form-data; name=\"file\"; filename=\"" +
		safeFilename +
		"\"\r\nContent-Type: video/mp4\r\n\r\n")
	suffixBytes = []byte("\r\n--" + boundary + "--\r\n")
	contentType = "multipart/form-data; boundary=" + boundary
	return contentType, prefixBytes, suffixBytes
}

// buildStreamingStageVideoMultipartBody streams a staged MP4 directly from the
// cross-node OpenAIVideoStageStore into an io.Pipe() with exact Content-Length
// and O(1) RAM overhead (no full-file heap buffering).
func buildStreamingStageVideoMultipartBody(
	ctx context.Context,
	store OpenAIVideoStageStore,
	record *OpenAIFileRecord,
) (contentType string, contentLength int64, openBody func() io.ReadCloser) {
	contentType, prefixBytes, suffixBytes := buildVideoMultipartFraming(record.Filename)
	contentLength = int64(len(prefixBytes)) + record.Bytes + int64(len(suffixBytes))
	openBody = func() io.ReadCloser {
		pr, pw := io.Pipe()
		var stop func() bool
		if ctx != nil {
			stop = context.AfterFunc(ctx, func() {
				_ = pw.CloseWithError(ctx.Err())
			})
		}
		go func() {
			if stop != nil {
				defer stop()
			}
			if _, err := pw.Write(prefixBytes); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			cw := &countingWriter{w: pw}
			if err := store.OpenToWriter(ctx, record.FileID, record.ChunkCount, cw); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			if cw.n != record.Bytes {
				_ = pw.CloseWithError(fmt.Errorf("staged video stream size mismatch: got %d want %d", cw.n, record.Bytes))
				return
			}
			if _, err := pw.Write(suffixBytes); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			_ = pw.Close()
		}()
		return pr
	}
	return contentType, contentLength, openBody
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func buildZeroCopyVideoMultipartBody(filename string, videoData []byte) (contentType string, contentLength int64, openBody func() io.ReadCloser) {
	contentType, prefixBytes, suffixBytes := buildVideoMultipartFraming(filename)
	contentLength = int64(len(prefixBytes)) + int64(len(videoData)) + int64(len(suffixBytes))
	openBody = func() io.ReadCloser {
		return io.NopCloser(io.MultiReader(
			bytes.NewReader(prefixBytes),
			bytes.NewReader(videoData),
			bytes.NewReader(suffixBytes),
		))
	}
	return contentType, contentLength, openBody
}

func (s *OpenAIGatewayService) prepareOpenAIAPIKeyVideoReadPayload(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	originalModel string,
	billingModel string,
	upstreamModel string,
) ([]byte, string, *string, *string, string, error) {
	working := body
	if !account.IsOpenAIPassthroughEnabled() && upstreamModel != "" && strings.TrimSpace(gjson.GetBytes(working, "model").String()) != upstreamModel {
		patched, err := sjson.SetBytes(working, "model", upstreamModel)
		if err != nil {
			return nil, "", nil, nil, "", fmt.Errorf("set video relay model: %w", err)
		}
		working = patched
	}

	policyModel := strings.TrimSpace(gjson.GetBytes(working, "model").String())
	if policyModel == "" {
		policyModel = firstNonEmpty(upstreamModel, originalModel)
	}

	normalizedGPT63, err := normalizeGPT63ResponsesRequest(working, policyModel)
	if err != nil {
		return nil, "", nil, nil, "", err
	}
	working = normalizedGPT63

	filteredNone, err := filterOpenAIResponsesNoneReasoningEffortForAccount(c, account, working)
	if err != nil {
		return nil, "", nil, nil, "", err
	}
	working = filteredNone

	updatedBody, policyErr := s.applyOpenAIFastPolicyToBody(ctx, account, policyModel, working)
	if policyErr != nil {
		return nil, "", nil, nil, "", policyErr
	}
	working = updatedBody

	view := newOpenAIRequestView(working)
	serviceTier := normalizeOpenAIServiceTier(view.ServiceTier)
	reasoningEffort := extractOpenAIReasoningEffortFromBody(c, working, policyModel, billingModel, originalModel)
	return working, strings.TrimSpace(view.PromptCacheKey), serviceTier, reasoningEffort, policyModel, nil
}

func (s *OpenAIGatewayService) applyOpenAIAPIKeyVideoFileHeaders(
	ctx context.Context,
	req *http.Request,
	account *Account,
	token string,
	contentType string,
) error {
	authHeaders, err := s.buildOpenAIAuthenticationHeaders(ctx, account, token)
	if err != nil {
		return fmt.Errorf("build openai authentication headers: %w", err)
	}
	for key, values := range authHeaders {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	req.Header.Set("Accept", "application/json")
	if customUA := account.GetOpenAIUserAgent(); customUA != "" {
		req.Header.Set("User-Agent", customUA)
	}
	if s.cfg != nil && s.cfg.Gateway.ForceCodexCLI {
		req.Header.Set("User-Agent", CodexCanonicalUserAgent())
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return nil
}

func (s *OpenAIGatewayService) uploadOpenAIAPIKeyVideoFile(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	filesURL string,
	token string,
	proxyURL string,
	record *OpenAIFileRecord,
	filename string,
	videoData []byte,
	upstreamModel string,
) (string, error) {
	uploadCtx, cancelUpload := context.WithTimeout(ctx, openAIVideoAPIKeyUploadTimeout)
	defer cancelUpload()

	var (
		contentType   string
		contentLength int64
		openBody      func() io.ReadCloser
	)
	if record != nil && record.IsGatewayStaged() && s.videoStageStore != nil {
		contentType, contentLength, openBody = buildStreamingStageVideoMultipartBody(uploadCtx, s.videoStageStore, record)
	} else {
		contentType, contentLength, openBody = buildZeroCopyVideoMultipartBody(filename, videoData)
	}

	body := openBody()
	req, err := http.NewRequestWithContext(uploadCtx, http.MethodPost, filesURL, body)
	if err != nil {
		_ = body.Close()
		return "", fmt.Errorf("build upstream video file upload request: %w", err)
	}
	req.ContentLength = contentLength
	req.GetBody = func() (io.ReadCloser, error) {
		return openBody(), nil
	}
	if err := s.applyOpenAIAPIKeyVideoFileHeaders(uploadCtx, req, account, token, contentType); err != nil {
		_ = body.Close()
		return "", err
	}

	resp, doErr := s.doOpenAIVideoDirectHTTP(req, proxyURL, account, false)
	if doErr != nil {
		_ = body.Close()
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if uploadCtx.Err() != nil {
			return "", s.writeOpenAIVideoLocalError(c, http.StatusGatewayTimeout, "upstream_error", "Video upload to upstream timed out", openaivideo.ErrIdleTimeout)
		}
		if errors.Is(doErr, openaivideo.ErrRedirectBlocked) {
			return "", s.writeOpenAIVideoPostUploadFailure(c, openaivideo.NewPostUploadStatusError(http.StatusBadGateway))
		}
		return "", s.handleOpenAIUpstreamTransportError(ctx, c, account, doErr, false)
	}
	stopCloseOnDeadline := context.AfterFunc(uploadCtx, func() {
		_ = resp.Body.Close()
	})
	defer stopCloseOnDeadline()
	defer func() { _ = resp.Body.Close() }()

	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxOpenAIAPIKeyFilesResponseBytes+1))
	if readErr != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if uploadCtx.Err() != nil {
			return "", s.writeOpenAIVideoLocalError(c, http.StatusGatewayTimeout, "upstream_error", "Video upload to upstream timed out", openaivideo.ErrIdleTimeout)
		}
		return "", s.writeOpenAIVideoPostUploadFailure(c, openaivideo.NewPostUploadStatusError(http.StatusBadGateway))
	}
	if int64(len(respBody)) > maxOpenAIAPIKeyFilesResponseBytes {
		return "", s.writeOpenAIVideoPostUploadFailure(c, openaivideo.NewPostUploadStatusError(http.StatusBadGateway))
	}

	if resp.StatusCode >= http.StatusBadRequest {
		errBody := redactAgentIdentitySensitiveBodyForAccount(uploadCtx, s.accountRepo, account, respBody)
		if hit, code, cyberMsg := detectOpenAICyberPolicy(errBody); hit {
			MarkOpsCyberPolicy(c, CyberPolicyMark{
				Code:           code,
				Message:        cyberMsg,
				Body:           truncateString(string(errBody), 4096),
				UpstreamStatus: resp.StatusCode,
			})
			setOpsUpstreamError(c, resp.StatusCode, cyberMsg, truncateString(string(errBody), 2048))
			if ctx.Err() == nil && c != nil && c.Writer != nil && !c.Writer.Written() {
				writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
				respCT := resp.Header.Get("Content-Type")
				if respCT == "" {
					respCT = "application/json"
				}
				MarkResponseCommitted(c)
				c.Writer.Header().Set("Content-Type", respCT)
				c.Data(resp.StatusCode, respCT, errBody)
			}
			return "", openaivideo.NewPostUploadStatusError(resp.StatusCode)
		}

		upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(errBody)))
		upstreamCode := strings.TrimSpace(extractUpstreamErrorCode(errBody))
		setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, "")
		if resp.StatusCode == http.StatusForbidden &&
			strings.EqualFold(strings.TrimSpace(gjson.GetBytes(errBody, "error.type").String()), "content_policy_violation") {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", s.writeOpenAIVideoPostUploadFailure(c, openaivideo.NewModerationError(http.StatusForbidden, "Request blocked by content policy"))
		}

		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusUnsupportedMediaType:
			msg := upstreamMsg
			if msg == "" {
				msg = "Video upstream rejected the uploaded file"
			}
			return "", s.writeOpenAIVideoLocalError(
				c,
				http.StatusBadRequest,
				"invalid_request_error",
				msg,
				openaivideo.NewTurnError(msg),
			)
		case http.StatusRequestEntityTooLarge:
			return "", s.writeOpenAIVideoLocalError(
				c,
				http.StatusRequestEntityTooLarge,
				"invalid_request_error",
				"Video file exceeds the upstream size limit",
				openaivideo.NewTurnError("video file exceeds upstream size limit"),
			)
		case http.StatusUnprocessableEntity:
			msg := upstreamMsg
			if msg == "" {
				msg = openaivideo.ErrUnsupported.Error()
			}
			return "", s.writeOpenAIVideoLocalError(
				c,
				http.StatusUnprocessableEntity,
				"invalid_request_error",
				msg,
				openaivideo.NewTurnError(msg),
			)
		}

		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  resp.Header.Get("x-request-id"),
			Kind:               "failover",
			Message:            upstreamMsg,
		})

		isFilesCompatOrStoragePressure := resp.StatusCode == http.StatusNotFound ||
			resp.StatusCode == http.StatusMethodNotAllowed ||
			resp.StatusCode == http.StatusNotImplemented ||
			(resp.StatusCode == http.StatusTooManyRequests && upstreamCode == "video_storage_quota_exceeded") ||
			(resp.StatusCode == http.StatusServiceUnavailable && upstreamCode == "video_storage_full")
		if isFilesCompatOrStoragePressure {
			return "", &UpstreamFailoverError{
				StatusCode:      resp.StatusCode,
				ResponseHeaders: resp.Header.Clone(),
				ResponseBody:    errBody,
				Stage:           GatewayFailureStageRequestCompatibility,
			}
		}

		synthResp := &http.Response{
			StatusCode: resp.StatusCode,
			Header:     resp.Header.Clone(),
			Body:       io.NopCloser(bytes.NewReader(errBody)),
		}
		shouldDisable := s.handleFailoverSideEffects(ctx, synthResp, account, errBody, upstreamModel)
		return "", s.newOpenAIAccountFailoverError(account, resp.StatusCode, resp.Header, errBody, upstreamMsg, shouldDisable, false)
	}

	if !gjson.ValidBytes(respBody) || !gjson.ParseBytes(respBody).IsObject() {
		return "", s.writeOpenAIVideoPostUploadFailure(c, openaivideo.NewPostUploadStatusError(http.StatusBadGateway))
	}
	upstreamFileID := strings.TrimSpace(gjson.GetBytes(respBody, "id").String())
	if !isValidUpstreamVideoFileID(upstreamFileID) {
		return "", s.writeOpenAIVideoPostUploadFailure(c, openaivideo.NewPostUploadStatusError(http.StatusBadGateway))
	}
	return upstreamFileID, nil
}

func (s *OpenAIGatewayService) deleteOpenAIAPIKeyVideoFile(
	ctx context.Context,
	account *Account,
	baseFilesURL string,
	upstreamFileID string,
	token string,
	proxyURL string,
) {
	if s == nil || s.httpUpstream == nil || account == nil || upstreamFileID == "" || !isValidUpstreamVideoFileID(upstreamFileID) {
		return
	}
	deleteURL := strings.TrimRight(baseFilesURL, "/") + "/" + upstreamFileID
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	deleteCtx, cancel := context.WithTimeout(baseCtx, openAIVideoAPIKeyDeleteTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(deleteCtx, http.MethodDelete, deleteURL, nil)
	if err != nil {
		return
	}
	if err := s.applyOpenAIAPIKeyVideoFileHeaders(deleteCtx, req, account, token, ""); err != nil {
		return
	}
	resp, err := s.doOpenAIVideoDirectHTTP(req, proxyURL, account, false)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		slog.Debug("openai api-key video_read upstream file cleanup failed", "account_id", account.ID, "error", err)
		return
	}
	stopCloseOnDeadline := context.AfterFunc(deleteCtx, func() {
		_ = resp.Body.Close()
	})
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	stopCloseOnDeadline()
	_ = resp.Body.Close()
}

func validateOpenAIAPIKeyVideoResponsePayload(payload []byte) bool {
	if len(payload) == 0 || !gjson.ValidBytes(payload) {
		return false
	}
	root := gjson.ParseBytes(payload)
	if !root.IsObject() || root.Get("error").IsObject() {
		return false
	}
	status := strings.ToLower(strings.TrimSpace(root.Get("status").String()))
	switch status {
	case "failed", "cancelled", "canceled":
		return false
	case "incomplete":
		if len(root.Get("output").Array()) > 0 || root.Get("incomplete_details").IsObject() {
			return true
		}
		usage, ok := extractOpenAIUsageFromJSONBytes(payload)
		return ok && openAIUsageHasBillableTokens(usage)
	default:
		return openAIVideoTurnPayloadIsUsable(payload)
	}
}

func (s *OpenAIGatewayService) forwardOpenAIAPIKeyVideoRead(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	record *OpenAIFileRecord,
	body []byte,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	beginUpstreamResponseModelObservation(c)
	ClearActualOpenAIUpstreamEndpoint(c)
	SetActualOpenAIUpstreamEndpoint(c, openAIVideoResponsesEndpoint)

	videoData := openaivideo.File(ctx)
	localFileID := openaivideo.FileID(ctx)
	videoFilename := openaivideo.FileName(ctx)
	if record != nil && record.IsGatewayStaged() {
		localFileID = record.FileID
		if strings.TrimSpace(record.Filename) != "" {
			videoFilename = record.Filename
		}
	}
	hasStageSource := record != nil && record.IsGatewayStaged() && s.videoStageStore != nil && record.Bytes > 0 && record.ChunkCount > 0
	if refID, matched, refErr := openaivideo.Reference(body); !matched || refErr != nil || (!hasStageSource && len(videoData) == 0) || refID != localFileID {
		err := openaivideo.NewTurnError("invalid hosted video request")
		return nil, s.writeOpenAIVideoLocalError(c, http.StatusUnprocessableEntity, "invalid_request_error", err.Error(), err)
	}
	if s.httpUpstream == nil {
		return nil, s.writeOpenAIVideoLocalError(c, http.StatusBadGateway, "upstream_error", "Video upstream client is not configured", errors.New("httpUpstream is nil"))
	}

	forwardInputModel := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	clientModel := resolveOpenAIVideoClientModel(ctx, forwardInputModel)
	billingModel, upstreamModel := resolveOpenAIForwardMappedModels(account, forwardInputModel, false)
	if isCodexSparkModel(upstreamModel) {
		msg := fmt.Sprintf("model %s does not support video_read", upstreamModel)
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
		return nil, s.writeOpenAIVideoLocalError(
			c,
			http.StatusBadRequest,
			"invalid_request_error",
			msg,
			openaivideo.NewTurnError(msg),
		)
	}
	SetOpsUpstreamModel(c, upstreamModel)

	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, s.writeOpenAIVideoLocalError(c, http.StatusUnprocessableEntity, "invalid_request_error", openaivideo.ErrUnsupported.Error(), openaivideo.ErrUnsupported)
	}
	filesURL, responsesURL, err := s.resolveOpenAIAPIKeyVideoReadURLs(account)
	if err != nil {
		return nil, s.writeOpenAIVideoLocalError(c, http.StatusBadGateway, "upstream_error", "Invalid video upstream URL", err)
	}

	workingLease := openaivideo.WorkingLeaseFromContext(ctx)
	if workingLease != nil {
		defer func() {
			_ = workingLease.SetTransformBytes(0)
			_ = workingLease.SetInferResponseBytes(0)
			_ = workingLease.SetTurnPayloadBytes(0)
		}()
		if err := workingLease.SetTransformBytes(int64(len(body))*2 + 64<<10); err != nil {
			return nil, s.writeOpenAIVideoPostUploadFailure(c, err)
		}
	}

	preparedTemplateBody, promptCacheKey, serviceTier, reasoningEffort, finalModel, prepErr := s.prepareOpenAIAPIKeyVideoReadPayload(
		ctx, c, account, body, forwardInputModel, billingModel, upstreamModel,
	)
	if prepErr != nil {
		var fastBlockedErr *OpenAIFastBlockedError
		if errors.As(prepErr, &fastBlockedErr) {
			writeOpenAIFastPolicyBlockedResponse(c, fastBlockedErr)
			MarkResponseCommitted(c)
			return nil, fastBlockedErr
		}
		if IsReasoningEffortPolicyDenied(prepErr) {
			MarkResponseCommitted(c)
			if c != nil && c.Writer != nil && !c.Writer.Written() {
				c.JSON(http.StatusBadRequest, gin.H{
					"error": gin.H{
						"type":    "invalid_request_error",
						"message": prepErr.Error(),
					},
				})
			}
			return nil, prepErr
		}
		return nil, s.writeOpenAIVideoLocalError(c, http.StatusBadRequest, "invalid_request_error", prepErr.Error(), openaivideo.NewTurnError(prepErr.Error()))
	}
	if workingLease != nil {
		if err := workingLease.SetTransformBytes(int64(len(preparedTemplateBody))); err != nil {
			return nil, s.writeOpenAIVideoPostUploadFailure(c, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	isCodexCLI := false
	if c != nil {
		isCodexCLI = openai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator"))
	}
	if s.cfg != nil && s.cfg.Gateway.ForceCodexCLI {
		isCodexCLI = true
	}

	upstreamFileID, uploadErr := s.uploadOpenAIAPIKeyVideoFile(
		ctx, c, account, filesURL, token, proxyURL, record, videoFilename, videoData, finalModel,
	)
	if uploadErr != nil {
		return nil, uploadErr
	}
	defer s.deleteOpenAIAPIKeyVideoFile(ctx, account, filesURL, upstreamFileID, token, proxyURL)

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if workingLease != nil {
		if err := workingLease.SetTransformBytes(int64(len(preparedTemplateBody))*2 + 64<<10); err != nil {
			return nil, s.writeOpenAIVideoPostUploadFailure(c, err)
		}
	}
	rewrittenBody, rewriteErr := openaivideo.RewriteReferenceFileID(preparedTemplateBody, localFileID, upstreamFileID)
	if rewriteErr != nil {
		return nil, s.writeOpenAIVideoPostUploadFailure(c, rewriteErr)
	}
	if workingLease != nil {
		if err := workingLease.SetTransformBytes(int64(len(rewrittenBody))); err != nil {
			return nil, s.writeOpenAIVideoPostUploadFailure(c, err)
		}
	}

	var (
		upstreamReq *http.Request
		buildErr    error
	)
	if account.IsOpenAIPassthroughEnabled() {
		upstreamReq, buildErr = s.buildUpstreamRequestOpenAIPassthrough(ctx, c, account, rewrittenBody, token)
	} else {
		upstreamReq, buildErr = s.buildUpstreamRequest(ctx, c, account, rewrittenBody, token, false, promptCacheKey, isCodexCLI)
	}
	if buildErr != nil {
		return nil, s.writeOpenAIVideoPostUploadFailure(c, buildErr)
	}
	upstreamReq.Header.Set("Accept", "application/json")
	upstreamReq.Header.Del(responsesLiteHeaderKey)
	upstreamReq.Header.Del("X-Codex-Turn-State")

	if upstreamReq.URL == nil || upstreamReq.URL.String() != responsesURL {
		return nil, s.writeOpenAIVideoLocalError(c, http.StatusUnprocessableEntity, "invalid_request_error", openaivideo.ErrUnsupported.Error(), openaivideo.ErrUnsupported)
	}

	idleTimeout := resolveOpenAIVideoStreamIdleTimeout(s.cfg)
	headerTimeout := resolveOpenAIAPIKeyVideoHeaderTimeout(idleTimeout)

	detachedTurnCtx, releaseDetachedTurnCtx := detachUpstreamContext(ctx)
	defer releaseDetachedTurnCtx()
	turnReqCtx, cancelTurnReq := context.WithCancel(detachedTurnCtx)
	defer cancelTurnReq()
	upstreamReq = upstreamReq.WithContext(turnReqCtx)

	var turnHeaderTimedOut bool
	var turnHeaderMu sync.Mutex
	var turnHeaderTimer *time.Timer
	if headerTimeout > 0 {
		turnHeaderTimer = time.AfterFunc(headerTimeout, func() {
			turnHeaderMu.Lock()
			turnHeaderTimedOut = true
			turnHeaderMu.Unlock()
			cancelTurnReq()
		})
	}

	resultModel := forwardInputModel
	if resultModel == "" {
		resultModel = clientModel
	}
	clientGoneResult := func() *OpenAIForwardResult {
		return buildOpenAIVideoRelayClientGoneResult(
			c, account, rewrittenBody, resultModel, billingModel, finalModel, reasoningEffort, startTime, serviceTier,
		)
	}

	upstreamStart := time.Now()
	resp, doErr := s.doOpenAIVideoDirectHTTP(upstreamReq, proxyURL, account, false)
	if turnHeaderTimer != nil {
		turnHeaderTimer.Stop()
	}
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
	if doErr != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		turnHeaderMu.Lock()
		timedOut := turnHeaderTimedOut
		turnHeaderMu.Unlock()
		if timedOut && ctx.Err() == nil {
			return nil, s.writeOpenAIVideoPostUploadFailure(c, openaivideo.ErrIdleTimeout)
		}
		if ctx.Err() != nil {
			if errors.Is(doErr, errOpenAIRequestNotSent) {
				return nil, ctx.Err()
			}
			return clientGoneResult(), ctx.Err()
		}
		return nil, s.writeOpenAIVideoPostUploadFailure(c, doErr)
	}
	idleRespBody := openaivideo.NewIdleTimeoutReader(resp.Body, idleTimeout, cancelTurnReq)
	defer func() { _ = idleRespBody.Close() }()
	resp.Body = idleRespBody

	buildForwardResult := func(usage OpenAIUsage, responseID string, clientDisconnect bool) *OpenAIForwardResult {
		return &OpenAIForwardResult{
			RequestID:                     resp.Header.Get("x-request-id"),
			UpstreamHeaders:               resp.Header.Clone(),
			ResponseHeaders:               resp.Header.Clone(),
			ResponseID:                    responseID,
			Usage:                         usage,
			Model:                         resultModel,
			BillingModel:                  billingModel,
			UpstreamModel:                 finalModel,
			UpstreamEndpoint:              openAIVideoResponsesEndpoint,
			UpstreamResponseModel:         observedUpstreamResponseModel(c),
			UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
			UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
			ServiceTier:                   resolvedOpenAIUpstreamServiceTier(c, serviceTier),
			ReasoningEffort:               reasoningEffort,
			Stream:                        false,
			OpenAIWSMode:                  false,
			Duration:                      time.Since(startTime),
			ClientDisconnect:              clientDisconnect,
		}
	}

	if resp.StatusCode >= http.StatusBadRequest {
		errBody := s.readUpstreamErrorBody(resp)
		errBody = redactAgentIdentitySensitiveBodyForAccount(turnReqCtx, s.accountRepo, account, errBody)
		if hit, code, cyberMsg := detectOpenAICyberPolicy(errBody); hit {
			MarkOpsCyberPolicy(c, CyberPolicyMark{
				Code:           code,
				Message:        cyberMsg,
				Body:           truncateString(string(errBody), 4096),
				UpstreamStatus: resp.StatusCode,
			})
			setOpsUpstreamError(c, resp.StatusCode, cyberMsg, truncateString(string(errBody), 2048))
			if ctx.Err() == nil && c != nil && c.Writer != nil && !c.Writer.Written() {
				writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
				contentType := resp.Header.Get("Content-Type")
				if contentType == "" {
					contentType = "application/json"
				}
				MarkResponseCommitted(c)
				c.Writer.Header().Set("Content-Type", contentType)
				c.Data(resp.StatusCode, contentType, errBody)
			}
			return nil, openaivideo.NewPostUploadStatusError(resp.StatusCode)
		}

		upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(errBody)))
		setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, "")
		if resp.StatusCode == http.StatusForbidden &&
			strings.EqualFold(strings.TrimSpace(gjson.GetBytes(errBody, "error.type").String()), "content_policy_violation") {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, s.writeOpenAIVideoPostUploadFailure(c, openaivideo.NewModerationError(http.StatusForbidden, "Request blocked by content policy"))
		}
		if resp.StatusCode == http.StatusUnprocessableEntity {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			msg := upstreamMsg
			if msg == "" {
				msg = openaivideo.ErrUnsupported.Error()
			}
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalModelConfiguration)
			return nil, s.writeOpenAIVideoLocalError(c, http.StatusUnprocessableEntity, "invalid_request_error", msg, openaivideo.NewTurnError(msg))
		}
		if resp.StatusCode == http.StatusBadRequest {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			msg := upstreamMsg
			if msg == "" {
				msg = "Video upstream rejected the request"
			}
			return nil, s.writeOpenAIVideoLocalError(c, http.StatusBadRequest, "invalid_request_error", msg, openaivideo.NewTurnError(msg))
		}

		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  resp.Header.Get("x-request-id"),
			Kind:               "error",
			Message:            upstreamMsg,
		})
		_ = s.handleFailoverSideEffects(turnReqCtx, resp, account, errBody, finalModel)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, s.writeOpenAIVideoPostUploadFailure(c, openaivideo.NewPostUploadStatusError(resp.StatusCode))
	}

	rawRespBody, readErr := readOpenAIVideoTurnResponseBody(
		resp.Body,
		isEventStreamResponse(resp.Header),
		resolveOpenAIVideoTurnResponseReadLimit(s.cfg),
		workingLease,
	)
	if readErr != nil {
		var partialRes *OpenAIForwardResult
		if partialUsage, _, ok := s.extractPartialOpenAIVideoTurnUsage(c, rawRespBody, true); ok {
			partialRes = buildForwardResult(partialUsage, "", ctx.Err() != nil)
		}
		if ctx.Err() != nil {
			if partialRes == nil {
				partialRes = clientGoneResult()
			}
			return partialRes, ctx.Err()
		}
		return partialRes, s.writeOpenAIVideoPostUploadFailure(c, readErr)
	}

	if workingLease != nil && len(rawRespBody) > 0 {
		if err := workingLease.SetInferResponseBytes(int64(cap(rawRespBody) + len(rawRespBody))); err != nil {
			var partialRes *OpenAIForwardResult
			if partialUsage, _, ok := s.extractPartialOpenAIVideoTurnUsage(c, rawRespBody, true); ok {
				partialRes = buildForwardResult(partialUsage, "", ctx.Err() != nil)
			}
			return partialRes, s.writeOpenAIVideoPostUploadFailure(c, err)
		}
	}

	finalPayload, turnUsage, hasTurnUsage, _, parseErr := s.extractOpenAIVideoTurnResponseJSON(c, resp, account, rawRespBody, finalModel, nil, true)
	billableResult := func(clientDisconnect bool) *OpenAIForwardResult {
		if !hasTurnUsage || !openAIUsageHasBillableTokens(turnUsage) {
			if clientDisconnect {
				return clientGoneResult()
			}
			return nil
		}
		return buildForwardResult(turnUsage, strings.TrimSpace(extractOpenAIResponseIDFromJSONBytes(finalPayload)), clientDisconnect)
	}
	if parseErr != nil {
		if ctx.Err() != nil {
			return billableResult(true), ctx.Err()
		}
		return billableResult(false), s.writeOpenAIVideoPostUploadFailure(c, parseErr)
	}
	if !validateOpenAIAPIKeyVideoResponsePayload(finalPayload) {
		if hit, code, cyberMsg := detectOpenAICyberPolicy(finalPayload); hit {
			MarkOpsCyberPolicy(c, CyberPolicyMark{
				Code:           code,
				Message:        cyberMsg,
				Body:           truncateString(string(finalPayload), 4096),
				UpstreamStatus: resp.StatusCode,
				UpstreamInTok:  turnUsage.InputTokens,
				UpstreamOutTok: turnUsage.OutputTokens,
			})
			setOpsUpstreamError(c, http.StatusBadRequest, cyberMsg, truncateString(string(finalPayload), 2048))
			if ctx.Err() == nil && c != nil && c.Writer != nil && !c.Writer.Written() {
				responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
				c.Writer.Header().Set("Content-Type", "application/json")
				msg := cyberMsg
				if msg == "" {
					msg = "Request blocked by content policy"
				}
				MarkResponseCommitted(c)
				c.JSON(http.StatusBadRequest, gin.H{
					"error": gin.H{
						"type":    "invalid_request_error",
						"code":    code,
						"message": msg,
					},
				})
			}
			return billableResult(ctx.Err() != nil), openaivideo.NewPostUploadStatusError(http.StatusBadRequest)
		}
		if ctx.Err() != nil {
			return billableResult(true), ctx.Err()
		}
		return billableResult(false), s.writeOpenAIVideoPostUploadFailure(c, openaivideo.NewPostUploadStatusError(http.StatusBadGateway))
	}

	if ctx.Err() != nil {
		return billableResult(true), ctx.Err()
	}

	if workingLease != nil {
		_ = workingLease.SetInferResponseBytes(0)
	}
	if clientModel != "" {
		fromModel := strings.TrimSpace(gjson.GetBytes(finalPayload, "model").String())
		if fromModel == "" {
			fromModel = firstNonEmpty(finalModel, upstreamModel, forwardInputModel)
		}
		if fromModel != "" && fromModel != clientModel {
			finalPayload = s.replaceModelInResponseBody(finalPayload, fromModel, clientModel)
		}
	}
	if workingLease != nil {
		if err := workingLease.SetTurnPayloadBytes(int64(len(finalPayload))); err != nil {
			return billableResult(false), s.writeOpenAIVideoPostUploadFailure(c, err)
		}
	}
	if c != nil && c.Writer != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		c.Writer.Header().Set("Content-Type", "application/json")
		c.Data(http.StatusOK, "application/json", finalPayload)
	}

	return buildForwardResult(turnUsage, strings.TrimSpace(extractOpenAIResponseIDFromJSONBytes(finalPayload)), false), nil
}

func buildOpenAIVideoRelayClientGoneResult(
	c *gin.Context,
	account *Account,
	requestBody []byte,
	originalModel, billingModel, upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
	serviceTier *string,
) *OpenAIForwardResult {
	res := newClientGoneOpenAIForwardResult(
		c, account, requestBody, originalModel, billingModel, upstreamModel, reasoningEffort, false, startTime,
	)
	if res == nil {
		return nil
	}
	res.UpstreamEndpoint = openAIVideoResponsesEndpoint
	res.ServiceTier = resolvedOpenAIUpstreamServiceTier(c, serviceTier)
	return res
}
