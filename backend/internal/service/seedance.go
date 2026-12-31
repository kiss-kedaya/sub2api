// Adapted from ranxi2001/sub2api @ 9620d315, LGPL-3.0-or-later.
package service

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	SeedanceEndpointCreate           GrokMediaEndpoint        = "seedance_create"
	SeedanceEndpointStatus           GrokMediaEndpoint        = "seedance_status"
	SeedanceEndpointDelete           GrokMediaEndpoint        = "seedance_delete"
	SeedanceEndpointContent          GrokMediaEndpoint        = "seedance_content"
	OpenAIEndpointCapabilitySeedance OpenAIEndpointCapability = "seedance"
)

func (e GrokMediaEndpoint) IsSeedance() bool {
	return e == SeedanceEndpointCreate || e == SeedanceEndpointStatus || e == SeedanceEndpointDelete || e == SeedanceEndpointContent
}

// SeedanceTaskKey isolates ownership and billing keys from other video providers.
func SeedanceTaskKey(id string) string { return "seedance:" + strings.TrimSpace(id) }

// seedanceDefaultWithAudio reports whether a Seedance model generates audio by
// default when the caller omits generate_audio (e.g. Seedance 1.5 Pro / 2.0 / 2.5).
func seedanceDefaultWithAudio(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	for _, needle := range []string{"seedance-1-5", "seedance-1.5", "seedance-2-0", "seedance-2.0", "seedance-2-5", "seedance-2.5"} {
		if strings.Contains(m, needle) {
			return true
		}
	}
	return false
}

func ParseSeedanceRequest(body []byte) (GrokMediaRequestInfo, error) {
	var info GrokMediaRequestInfo
	if !validJSON(body) || !gjson.ParseBytes(body).IsObject() {
		return info, fmt.Errorf("request body must be a JSON object")
	}
	model := gjson.GetBytes(body, "model")
	rawModel := model.String()
	if model.Type != gjson.String || strings.TrimSpace(rawModel) == "" {
		return info, fmt.Errorf("model is required")
	}
	if len(rawModel) > MaxGatewayModelNameLength {
		return info, ErrModelNameTooLong
	}
	content := gjson.GetBytes(body, "content")
	if !content.IsArray() || len(content.Array()) == 0 {
		return info, fmt.Errorf("content must be a non-empty array")
	}
	info.Model = strings.TrimSpace(model.String())
	if duration := gjson.GetBytes(body, "duration"); duration.Type == gjson.Number && duration.Float() >= 0 && duration.Float() <= 60 && duration.Float() == math.Trunc(duration.Float()) {
		info.DurationSeconds = int(duration.Int())
	}
	info.Resolution = gjson.GetBytes(body, "resolution").String()
	if audioVal, present := parseVideoWithAudioFlagExplicit(body); present {
		info.WithAudio = audioVal
	} else {
		info.WithAudio = seedanceDefaultWithAudio(info.Model)
	}
	var texts []string
	for _, item := range content.Array() {
		switch strings.ToLower(strings.TrimSpace(item.Get("type").String())) {
		case "text":
			texts = append(texts, item.Get("text").String())
		case "image_url":
			info.InputImageCount++
			info.InputImageURLs = append(info.InputImageURLs, item.Get("image_url.url").String())
		case "video_url":
			info.HasInputVideo = true
		default:
			hasVid, err := inspectJSONVideoValue(item.Get("video_url"))
			if err != nil {
				return info, err
			}
			if hasVid {
				info.HasInputVideo = true
			}
		}
	}
	for _, field := range []string{"video", "video_url", "reference_video", "base_video", "input_video"} {
		hasVid, err := inspectJSONVideoValue(gjson.GetBytes(body, field))
		if err != nil {
			return info, err
		}
		if hasVid {
			info.HasInputVideo = true
		}
	}
	info.Prompt = strings.Join(texts, "\n")
	return info, nil
}

func buildSeedanceURL(base string, endpoint GrokMediaEndpoint, taskID string) (string, error) {
	base = strings.TrimRight(base, "/")
	// Accept an origin, a proxy prefix, or the full Ark API base.
	if !strings.HasSuffix(base, "/api/v3") && !strings.HasSuffix(base, "/v3") {
		base += "/api/v3"
	}
	base += "/contents/generations/tasks"
	if endpoint != SeedanceEndpointCreate {
		if err := validateUpstreamPathSegment("Seedance task ID", taskID); err != nil || strings.TrimSpace(taskID) == "" {
			return "", fmt.Errorf("invalid Seedance task ID")
		}
		base += "/" + taskID
	}
	return base, nil
}

// ForwardSeedance preserves the Ark protocol, including multimodal content and
// future fields. Only model is rewritten using the account's configured mapping.
func (s *OpenAIGatewayService) ForwardSeedance(ctx context.Context, c *gin.Context, account *Account, endpoint GrokMediaEndpoint, taskID string, body []byte) (*OpenAIForwardResult, error) {
	if account == nil || !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance) || !endpoint.IsSeedance() {
		return nil, fmt.Errorf("seedance requires an OpenAI API key account with a custom base URL")
	}
	base, err := s.validateUpstreamBaseURL(account.GetCredential("base_url"))
	if err != nil {
		return nil, err
	}
	target, err := buildSeedanceURL(base, endpoint, strings.TrimPrefix(taskID, "seedance:"))
	if err != nil {
		return nil, err
	}
	if endpoint == SeedanceEndpointDelete {
		// Deleting an already completed task must not erase its only usage
		// evidence before the durable ledger has settled it.
		writer := &mediaStatusWriter{headers: make(http.Header)}
		statusContext, _ := gin.CreateTestContext(writer)
		statusContext.Request = c.Request.Clone(ctx)
		if _, err := s.ForwardSeedance(ctx, statusContext, account, SeedanceEndpointStatus, taskID, nil); err != nil {
			return nil, fmt.Errorf("video task state must be verified before deletion")
		}
	}
	model, upstreamModel := "", ""
	method := http.MethodGet
	switch endpoint {
	case SeedanceEndpointCreate:
		info, parseErr := ParseSeedanceRequest(body)
		if parseErr != nil {
			return nil, parseErr
		}
		model = info.Model
		upstreamModel = account.GetMappedModel(model)
		body, err = sjson.SetBytes(body, "model", upstreamModel)
		if err != nil {
			return nil, err
		}
		method = http.MethodPost
	case SeedanceEndpointDelete:
		method = http.MethodDelete
	}
	token := strings.TrimSpace(account.GetCredential("api_key"))
	if token == "" {
		return nil, fmt.Errorf("seedance account missing api_key")
	}
	started := time.Now()
	upstreamCtx, releaseCtx := detachUpstreamContext(ctx)
	defer releaseCtx()
	req, err := http.NewRequestWithContext(WithHTTPUpstreamRedirectsDisabled(upstreamCtx), method, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	proxy := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxy = account.Proxy.URL()
	}
	if endpoint == SeedanceEndpointCreate {
		if owner, ok := grokVideoBindOwnerFrom(ctx); ok && owner.OnRequestStarted != nil {
			owner.OnRequestStarted()
		}
	}
	SetActualOpenAIUpstreamEndpoint(c, "/api/v3/contents/generations/tasks")
	req = applySelfOperatedAccountOutboundGuard(req, account)
	resp, err := s.httpUpstream.Do(req, proxy, account.ID, account.Concurrency)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(started).Milliseconds())
	if err != nil {
		return nil, fmt.Errorf("seedance upstream transport failed")
	}
	defer func() { _ = resp.Body.Close() }()
	responseBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return nil, err
	}
	// Do not retry ambiguous asynchronous creates: the upstream may already have
	// accepted a billable job. Preserve native error codes and response bodies.
	if resp.StatusCode >= 300 {
		if endpoint == SeedanceEndpointCreate && resp.StatusCode >= 400 {
			if err := rejectVideoProviderCreate(ctx); err != nil {
				return nil, err
			}
		}
		return nil, writeVideoProviderError(c, resp)
	}
	if endpoint != SeedanceEndpointDelete && (!validJSON(responseBody) || !gjson.ParseBytes(responseBody).IsObject()) {
		return nil, fmt.Errorf("invalid Seedance response")
	}
	result := &OpenAIForwardResult{ResponseID: taskID, Model: model, BillingModel: model, UpstreamModel: upstreamModel, Duration: time.Since(started), ResponseHeaders: resp.Header.Clone(), UpstreamHeaders: resp.Header.Clone()}
	if endpoint == SeedanceEndpointCreate {
		id := strings.TrimSpace(gjson.GetBytes(responseBody, "id").String())
		if _, err := buildSeedanceURL(base, SeedanceEndpointStatus, id); err != nil {
			return nil, fmt.Errorf("seedance create response missing task ID")
		}
		result.ResponseID = SeedanceTaskKey(id)
		if err := s.acceptVideoProviderTask(ctx, account, result); err != nil {
			return nil, err
		}
	}
	if endpoint == SeedanceEndpointStatus || endpoint == SeedanceEndpointContent {
		result.ResponseID = taskID
		result.UpstreamModel = gjson.GetBytes(responseBody, "model").String()
		if err := parseSeedanceCompletion(responseBody, result); err != nil {
			return nil, err
		}
		if endpoint == SeedanceEndpointContent {
			if result.VideoCount != 1 {
				return nil, fmt.Errorf("seedance video is not ready")
			}
			return s.forwardVideoProviderContent(upstreamCtx, c, account, gjson.GetBytes(responseBody, "content.video_url").String(), result)
		}
		if raw := gjson.GetBytes(responseBody, "content.video_url").String(); raw != "" {
			responseBody, err = sjson.SetBytes(responseBody, "content.video_url", videoProviderContentProxyURL(VideoProviderSeedance, taskID))
			if err != nil {
				return nil, err
			}
		}
	}
	if err := runGrokMediaBeforePublish(ctx, result); err != nil {
		return nil, err
	}
	c.Header("Cache-Control", "private, no-store")
	writeGrokMediaResponse(c, resp, responseBody, s.responseHeaderFilter)
	return result, nil
}
