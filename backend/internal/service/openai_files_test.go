//go:build unit

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func buildTestMultipartUpload(t *testing.T, parts []struct {
	field       string
	filename    string
	contentType string
	content     []byte
}) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, p := range parts {
		if p.filename != "" {
			h := make(textproto.MIMEHeader)
			h.Set("Content-Disposition", `form-data; name="`+p.field+`"; filename="`+p.filename+`"`)
			if p.contentType != "" {
				h.Set("Content-Type", p.contentType)
			}
			pw, err := w.CreatePart(h)
			require.NoError(t, err)
			_, err = pw.Write(p.content)
			require.NoError(t, err)
		} else {
			require.NoError(t, w.WriteField(p.field, string(p.content)))
		}
	}
	require.NoError(t, w.Close())
	return w.FormDataContentType(), buf.Bytes()
}

func TestValidateOpenAIFileID(t *testing.T) {
	valid := []string{"file-abc123", "file_XYZ_01", "A", "0123456789-abc_DEF"}
	for _, id := range valid {
		require.True(t, ValidateOpenAIFileID(id), "expected valid: %q", id)
	}
	invalid := []string{
		"",
		"..",
		"../etc/passwd",
		"file/123",
		`file\123`,
		"file%2f123",
		"file?foo=bar",
		"file#frag",
		"file.mp4",
		"-leading-dash",
		"_leading-underscore",
		"file with space",
		"file\r\nheader",
		strings.Repeat("a", 129),
	}
	for _, id := range invalid {
		require.False(t, ValidateOpenAIFileID(id), "expected invalid: %q", id)
	}
}

func TestSanitizeOpenAIFileDownloadName(t *testing.T) {
	require.Equal(t, "clip.mp4", SanitizeOpenAIFileDownloadName("../../clip.mp4"))
	require.Equal(t, "video.mp4", SanitizeOpenAIFileDownloadName(`C:\evil\path\video.mp4`))
	require.Equal(t, "a_b_c.mp4", SanitizeOpenAIFileDownloadName("a\"b;c.mp4"))
	require.Equal(t, "file", SanitizeOpenAIFileDownloadName(".."))
	require.Equal(t, "file", SanitizeOpenAIFileDownloadName(""))
	require.NotContains(t, SanitizeOpenAIFileDownloadName("bad\r\nX-Injected: 1.mp4"), "\r")
	require.NotContains(t, SanitizeOpenAIFileDownloadName("bad\r\nX-Injected: 1.mp4"), "\n")
}

func TestSpoolOpenAIFileUploadSmallAndLargeDiskSpillAndCleanup(t *testing.T) {
	cfg := &config.Config{}
	cfg.Gateway.FilesMaxUploadBytes = 10 * 1024 * 1024
	cfg.Gateway.FilesSpoolBudgetBytes = 6 * 1024 * 1024
	svc := &OpenAIGatewayService{cfg: cfg}

	t.Run("small video upload stays in memory and replays cleanly", func(t *testing.T) {
		ct, raw := buildTestMultipartUpload(t, []struct {
			field, filename, contentType string
			content                      []byte
		}{
			{field: "purpose", content: []byte("user_data")},
			{field: "expires_after[anchor]", content: []byte("created_at")},
			{field: "expires_after[seconds]", content: []byte("3600")},
			{field: "file", filename: "clip.mp4", contentType: "video/mp4", content: []byte("ftypisom-small-video")},
		})
		spooled, err := svc.SpoolOpenAIFileUpload(ct, bytes.NewReader(raw))
		require.NoError(t, err)
		defer func() { require.NoError(t, spooled.Close()) }()

		require.Nil(t, spooled.tempFile)
		require.Equal(t, "user_data", spooled.Purpose)
		require.Equal(t, "clip.mp4", spooled.Filename)
		require.Equal(t, int64(len("ftypisom-small-video")), spooled.FileBytes)
		require.Equal(t, int64(3600), spooled.ExpiresAfterSeconds)
		require.True(t, spooled.IsVideo)
		require.Equal(t, int64(len(raw)), spooled.Size)

		for attempt := 0; attempt < 2; attempt++ {
			r, err := spooled.ResetForAttempt()
			require.NoError(t, err)
			got, err := io.ReadAll(r)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			require.Equal(t, raw, got)
		}
	})

	t.Run("large upload >4MiB spills to 0600 temp file, replays, and cleans up", func(t *testing.T) {
		payload := bytes.Repeat([]byte("V"), 4*1024*1024+128*1024)
		ct, raw := buildTestMultipartUpload(t, []struct {
			field, filename, contentType string
			content                      []byte
		}{
			{field: "purpose", content: []byte("user_data")},
			{field: "file", filename: "large.mp4", contentType: "video/mp4", content: payload},
		})
		spooled, err := svc.SpoolOpenAIFileUpload(ct, bytes.NewReader(raw))
		require.NoError(t, err)
		require.NotNil(t, spooled.tempFile)
		tempPath := spooled.tempPath
		require.NotEmpty(t, tempPath)
		_, statErr := os.Stat(tempPath)
		require.NoError(t, statErr)

		// Replay twice (simulating failover attempt #1 and #2).
		for attempt := 0; attempt < 2; attempt++ {
			r, err := spooled.ResetForAttempt()
			require.NoError(t, err)
			n, err := io.Copy(io.Discard, r)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			require.Equal(t, int64(len(raw)), n)
		}

		// Exceeding spool budget while first upload is held must fail cleanly.
		_, err = svc.SpoolOpenAIFileUpload(ct, bytes.NewReader(raw))
		require.ErrorIs(t, err, ErrOpenAIFileSpoolBudgetExceeded)

		// Closing removes temp file and releases budget so another upload succeeds.
		require.NoError(t, spooled.Close())
		_, statErr = os.Stat(tempPath)
		require.True(t, os.IsNotExist(statErr))
		require.Equal(t, int64(0), svc.getOpenAIFileSpoolBudget().usedBytes.Load())
	})

	t.Run("smuggling and validation rejections", func(t *testing.T) {
		_, err := svc.SpoolOpenAIFileUpload("application/json", strings.NewReader(`{}`))
		require.Error(t, err)

		// Duplicate purpose
		ct, raw := buildTestMultipartUpload(t, []struct {
			field, filename, contentType string
			content                      []byte
		}{
			{field: "purpose", content: []byte("user_data")},
			{field: "purpose", content: []byte("assistants")},
			{field: "file", filename: "clip.mp4", content: []byte("data")},
		})
		_, err = svc.SpoolOpenAIFileUpload(ct, bytes.NewReader(raw))
		require.ErrorContains(t, err, "duplicate purpose")

		// Duplicate file
		ct, raw = buildTestMultipartUpload(t, []struct {
			field, filename, contentType string
			content                      []byte
		}{
			{field: "purpose", content: []byte("user_data")},
			{field: "file", filename: "a.mp4", content: []byte("data")},
			{field: "file", filename: "b.mp4", content: []byte("data")},
		})
		_, err = svc.SpoolOpenAIFileUpload(ct, bytes.NewReader(raw))
		require.ErrorContains(t, err, "duplicate file")

		// Too many parts (>16)
		parts := make([]struct {
			field, filename, contentType string
			content                      []byte
		}, 0, 18)
		parts = append(parts, struct {
			field, filename, contentType string
			content                      []byte
		}{field: "purpose", content: []byte("user_data")})
		for i := 0; i < 16; i++ {
			parts = append(parts, struct {
				field, filename, contentType string
				content                      []byte
			}{field: "extra", content: []byte("x")})
		}
		parts = append(parts, struct {
			field, filename, contentType string
			content                      []byte
		}{field: "file", filename: "a.mp4", content: []byte("data")})
		ct, raw = buildTestMultipartUpload(t, parts)
		_, err = svc.SpoolOpenAIFileUpload(ct, bytes.NewReader(raw))
		require.ErrorContains(t, err, "too many parts")

		// Size limit enforcement
		smallCfg := &config.Config{}
		smallCfg.Gateway.FilesMaxUploadBytes = 64
		smallSvc := &OpenAIGatewayService{cfg: smallCfg}
		ct, raw = buildTestMultipartUpload(t, []struct {
			field, filename, contentType string
			content                      []byte
		}{
			{field: "purpose", content: []byte("user_data")},
			{field: "file", filename: "big.mp4", content: bytes.Repeat([]byte("A"), 200)},
		})
		_, err = smallSvc.SpoolOpenAIFileUpload(ct, bytes.NewReader(raw))
		var maxErr *http.MaxBytesError
		require.ErrorAs(t, err, &maxErr)
	})
}

func TestExtractOpenAIRequestFileIDsAndVideoReadDetection(t *testing.T) {
	// Plain text request fast path.
	ids, err := ExtractOpenAIRequestFileIDs([]byte(`{"model":"gpt-6.3-astra","input":"hello"}`), false)
	require.NoError(t, err)
	require.Empty(t, ids)

	// Server video_read with input_video_reference file_id.
	serverBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-vid1"},{"type":"input_file","file_id":"file-doc2"},{"type":"input_text","text":"analyze"}]}]}`)
	ids, err = ExtractOpenAIRequestFileIDs(serverBody, false)
	require.NoError(t, err)
	require.Equal(t, []string{"file-vid1", "file-doc2"}, ids)
	require.True(t, HasOpenAIServerVideoReadRequest(serverBody))
	require.True(t, HasOpenAIVideoReadOrVideoReferenceRequest(serverBody))

	// Client video_read uses video_id, NOT file_id.
	clientBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip"}]}]}`)
	ids, err = ExtractOpenAIRequestFileIDs(clientBody, false)
	require.NoError(t, err)
	require.Empty(t, ids)
	require.False(t, HasOpenAIServerVideoReadRequest(clientBody))
	require.True(t, HasOpenAIVideoReadOrVideoReferenceRequest(clientBody))

	// Server input_video_reference missing file_id -> error.
	missingBody := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server"}]}]}`)
	_, err = ExtractOpenAIRequestFileIDs(missingBody, false)
	require.ErrorIs(t, err, ErrOpenAIFileMissingServerFileID)

	// Chat Completions nested file.file_id extraction.
	chatBody := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"file-chat1"}}]}]}`)
	ids, err = ExtractOpenAIRequestFileIDs(chatBody, true)
	require.NoError(t, err)
	require.Equal(t, []string{"file-chat1"}, ids)

	// Invalid file_id rejected.
	badIDBody := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"../etc/passwd"}]}]}`)
	_, err = ExtractOpenAIRequestFileIDs(badIDBody, false)
	require.ErrorIs(t, err, ErrOpenAIFileInvalidID)

	// Unicode-escaped JSON keys & values must not bypass file_id extraction.
	escapedRespBody := []byte(`{"model":"gpt-6.3-astra","\u0069nput":[{"role":"user","content":[{"type":"input_file","file\u005fid":"file-escaped-1"}]}]}`)
	ids, err = ExtractOpenAIRequestFileIDs(escapedRespBody, false)
	require.NoError(t, err)
	require.Equal(t, []string{"file-escaped-1"}, ids)

	escapedChatBody := []byte(`{"model":"gpt-4o","\u006dessages":[{"role":"user","content":[{"type":"file","file":{"\u0066ile\u005fid":"file-escaped-chat"}}]}]}`)
	ids, err = ExtractOpenAIRequestFileIDs(escapedChatBody, true)
	require.NoError(t, err)
	require.Equal(t, []string{"file-escaped-chat"}, ids)

	// tools[].container.file_ids and attachments[].file_id must be extracted (even unicode-escaped).
	containerAndAttachments := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"code_interpreter","container":{"type":"auto","file\u005fids":["file-container-1","file-container-2"]}}],
		"input":[{"role":"user","content":[{"type":"input_text","text":"run"}],"attachments":[{"file_id":"file-attach-1"}]}],
		"metadata":{"file_id":"inert-user-tag"}
	}`)
	ids, err = ExtractOpenAIRequestFileIDs(containerAndAttachments, false)
	require.NoError(t, err)
	require.Equal(t, []string{"file-container-1", "file-container-2", "file-attach-1"}, ids)

	// Unicode-escaped server video_read must still be detected.
	escapedVideoRead := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video\u005fread","execution":"\u0073erver"}],"input":[]}`)
	require.True(t, HasOpenAIServerVideoReadRequest(escapedVideoRead))
	require.True(t, HasOpenAIVideoReadOrVideoReferenceRequest(escapedVideoRead))
}

func TestResolveOpenAIFilesUpstreamTargetProxyFailClosed(t *testing.T) {
	svc := &OpenAIGatewayService{}
	ctx := context.Background()
	proxyID := int64(42)
	sub1 := int64(1)
	sub2 := int64(2)

	// ProxyID != nil && Proxy == nil (no proxyRepo) -> must fail closed, never direct IP.
	accMissingProxy := &Account{
		ID:          1,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		ProxyID:     &proxyID,
		Credentials: map[string]any{"api_key": "k-1", "base_url": "https://api.openai.com"},
	}
	_, _, _, err := svc.resolveOpenAIFilesUpstreamTarget(ctx, accMissingProxy, "", false)
	require.ErrorIs(t, err, ErrProxyNotFound)

	// Cross-subsite proxy mismatch -> must fail closed with ErrProxyNotFound.
	accCrossSubsite := &Account{
		ID:        2,
		Platform:  PlatformOpenAI,
		Type:      AccountTypeAPIKey,
		SubsiteID: &sub1,
		ProxyID:   &proxyID,
		Proxy: &Proxy{
			ID:        proxyID,
			Protocol:  "http",
			Host:      "proxy.example",
			Port:      8080,
			SubsiteID: &sub2,
		},
		Credentials: map[string]any{"api_key": "k-2", "base_url": "https://api.openai.com"},
	}
	_, _, _, err = svc.resolveOpenAIFilesUpstreamTarget(ctx, accCrossSubsite, "", false)
	require.ErrorIs(t, err, ErrProxyNotFound)

	// Matching subsite proxy -> succeeds and returns proxy URL.
	accMatchedProxy := &Account{
		ID:        3,
		Platform:  PlatformOpenAI,
		Type:      AccountTypeAPIKey,
		SubsiteID: &sub1,
		ProxyID:   &proxyID,
		Proxy: &Proxy{
			ID:        proxyID,
			Protocol:  "http",
			Host:      "proxy.example",
			Port:      8080,
			SubsiteID: &sub1,
		},
		Credentials: map[string]any{"api_key": "k-3", "base_url": "https://api.openai.com"},
	}
	_, targetURL, proxyURL, err := svc.resolveOpenAIFilesUpstreamTarget(ctx, accMatchedProxy, "file-1", true)
	require.NoError(t, err)
	require.Equal(t, "https://api.openai.com/v1/files/file-1/content", targetURL)
	require.Equal(t, "http://proxy.example:8080", proxyURL)
}

func TestSpooledOpenAIFileUploadConcurrentResetForAttemptRaceFree(t *testing.T) {
	svc := &OpenAIGatewayService{}
	payload := bytes.Repeat([]byte("V"), int(openAIFileMemorySpoolThreshold)+32768)
	ct, raw := buildTestMultipartUpload(t, []struct {
		field, filename, contentType string
		content                      []byte
	}{
		{field: "purpose", content: []byte("user_data")},
		{field: "file", filename: "race.mp4", contentType: "video/mp4", content: payload},
	})
	spooled, err := svc.SpoolOpenAIFileUpload(ct, bytes.NewReader(raw))
	require.NoError(t, err)
	defer func() { _ = spooled.Close() }()
	require.NotNil(t, spooled.tempFile, "must spill to temp file to test concurrent SectionReader reads")

	const readers = 4
	var wg sync.WaitGroup
	errs := make(chan error, readers)
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, rErr := spooled.ResetForAttempt()
			if rErr != nil {
				errs <- rErr
				return
			}
			got, readErr := io.ReadAll(r)
			_ = r.Close()
			if readErr != nil {
				errs <- readErr
				return
			}
			if !bytes.Equal(raw, got) {
				errs <- io.ErrUnexpectedEOF
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		require.NoError(t, e)
	}
}

func TestSelectPinnedOpenAIFileAccountGroupIsolationAndChannelModelMapping(t *testing.T) {
	const groupID int64 = 10
	const otherGroupID int64 = 20

	acc := Account{
		ID:          7,
		Name:        "acc-mapped",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":       "k-7",
			"base_url":      "https://mapped.example",
			"model_mapping": map[string]any{"gpt-6.3-astra": "gpt-6.3-astra"},
		},
		Extra: map[string]any{},
	}

	ch := Channel{
		ID:       1,
		Status:   StatusActive,
		GroupIDs: []int64{groupID},
		ModelMapping: map[string]map[string]string{
			PlatformOpenAI: {
				"public-video-alias": "gpt-6.3-astra",
			},
		},
	}
	chSvc := newTestChannelService(makeStandardRepo(ch, map[int64]string{groupID: PlatformOpenAI}))

	accountRepo := &openAIGatewayAccountRepoStub{accounts: []Account{acc}}
	svc := &OpenAIGatewayService{
		accountRepo:    accountRepo,
		channelService: chSvc,
	}

	gid := groupID
	apiKey := &APIKey{
		ID:      101,
		UserID:  1,
		GroupID: &gid,
		Group: &Group{
			ID:       groupID,
			Platform: PlatformOpenAI,
			Status:   StatusActive,
			Hydrated: true,
		},
	}

	// 1. Channel maps "public-video-alias" -> "gpt-6.3-astra"; pinned account supporting
	// only "gpt-6.3-astra" must be admitted (not falsely rejected with 400).
	pinnedMapped := &OpenAIFilePinnedResolution{
		AccountID: 7,
		Account:   &acc,
		Record: &OpenAIFileRecord{
			FileID:        "file-mapped",
			AccountID:     7,
			UserID:        1,
			GroupID:       groupID,
			RoutedGroupID: groupID,
		},
	}
	sel, _, _, err := svc.SelectPinnedOpenAIFileAccount(
		context.Background(), apiKey, pinnedMapped, "public-video-alias",
		OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityFilesResponses, false,
	)
	require.NoError(t, err)
	require.NotNil(t, sel)
	require.Equal(t, int64(7), sel.Account.ID)

	// 2. Different RoutedGroupID that cannot be resolved must fail closed (never silently
	// fall back to apiKey's primary group).
	pinnedRevokedGroup := &OpenAIFilePinnedResolution{
		AccountID: 7,
		Account:   &acc,
		Record: &OpenAIFileRecord{
			FileID:        "file-other-group",
			AccountID:     7,
			UserID:        1,
			GroupID:       otherGroupID,
			RoutedGroupID: otherGroupID,
		},
	}
	_, _, _, err = svc.SelectPinnedOpenAIFileAccount(
		context.Background(), apiKey, pinnedRevokedGroup, "gpt-6.3-astra",
		OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityFilesResponses, false,
	)
	require.Error(t, err)
	var routeErr *OpenAIFileRoutingError
	require.ErrorAs(t, err, &routeErr)
	require.Equal(t, http.StatusServiceUnavailable, routeErr.Status)
}

type openAIGatewayAccountRepoStub struct {
	AccountRepository
	accounts []Account
}

func (r *openAIGatewayAccountRepoStub) GetByID(_ context.Context, id int64) (*Account, error) {
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			cp := r.accounts[i]
			return &cp, nil
		}
	}
	return nil, ErrAccountNotFound
}

func TestOpenAIFilesEndpointCapabilitiesAndErrorClassifier(t *testing.T) {
	apiKeyAcc := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	oauthAcc := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	apiKeyNoResp := &Account{
		ID: 3, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Extra: map[string]any{"openai_responses_supported": false},
	}
	anthropicAcc := &Account{ID: 4, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}

	require.True(t, apiKeyAcc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFiles))
	require.True(t, apiKeyAcc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFilesResponses))
	require.False(t, oauthAcc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFiles))
	require.False(t, oauthAcc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFilesResponses))
	require.True(t, apiKeyNoResp.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFiles))
	require.False(t, apiKeyNoResp.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFilesResponses))
	require.False(t, anthropicAcc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityFiles))

	// Capability bit isolation: Files unsupported must not poison Multimodal or VideoRead.
	svc := &OpenAIGatewayService{}
	ctx := context.Background()
	svc.RecordOpenAIFilesUnsupportedCapability(ctx, apiKeyAcc)
	require.Equal(t, OpenAISIWCCapabilityFiles, svc.lookupAccountSIWCUnsupportedMask(ctx, apiKeyAcc.ID))
	vetoedFiles, _ := svc.openAISIWCCapabilityVetoReason(WithOpenAISIWCRequiredCapabilityMask(ctx, OpenAISIWCCapabilityFiles), apiKeyAcc)
	require.True(t, vetoedFiles)
	vetoedMultimodal, _ := svc.openAISIWCCapabilityVetoReason(WithOpenAISIWCRequiredCapabilityMask(ctx, OpenAISIWCCapabilityMultimodal), apiKeyAcc)
	require.False(t, vetoedMultimodal)
	svc.ObserveOpenAIFilesCapabilitySuccess(ctx, apiKeyAcc)
	require.Equal(t, OpenAISIWCCapabilityMask(0), svc.lookupAccountSIWCUnsupportedMask(ctx, apiKeyAcc.ID))

	// Error classification precision: never treat client bad-input 400 as endpoint unsupported.
	require.True(t, isOpenAIFilesEndpointUnsupportedError(http.StatusNotFound, []byte(`{"error":{"message":"404 page not found"}}`)))
	require.True(t, isOpenAIFilesEndpointUnsupportedError(http.StatusMethodNotAllowed, nil))
	require.True(t, isOpenAIFilesEndpointUnsupportedError(http.StatusNotImplemented, nil))
	require.True(t, isOpenAIFilesEndpointUnsupportedError(http.StatusBadRequest, []byte(`{"error":{"message":"Files API is not supported on this channel"}}`)))
	require.False(t, isOpenAIFilesEndpointUnsupportedError(http.StatusBadRequest, []byte(`{"error":{"message":"Invalid purpose: foo"}}`)))
	require.False(t, isOpenAIFilesEndpointUnsupportedError(http.StatusBadRequest, []byte(`{"error":{"message":"Unsupported file format"}}`)))
	require.False(t, isOpenAIFilesEndpointUnsupportedError(http.StatusRequestEntityTooLarge, []byte(`{"error":{"message":"File too large"}}`)))
}

func TestGPT63AstraVideoReadUsageExtractionAndBillingAccuracy(t *testing.T) {
	// OpenAI GPT-6.3 Astra bills video frames and audio tokens inside usage.input_tokens
	// (with cached portions in input_tokens_details.cached_tokens) at standard rates:
	// $8/1M input, $0.40/1M cached input, $40/1M output, 2x priority, >272k long-context 2x/1.5x.
	rawUsage := gjson.Parse(`{
		"input_tokens": 150000,
		"output_tokens": 2000,
		"total_tokens": 152000,
		"input_tokens_details": {
			"cached_tokens": 50000,
			"audio_tokens": 12000,
			"image_tokens": 40000
		},
		"output_tokens_details": {
			"reasoning_tokens": 500
		}
	}`)
	parsed, ok := openAIUsageFromGJSON(rawUsage)
	require.True(t, ok)
	require.Equal(t, 150000, parsed.InputTokens)
	require.Equal(t, 50000, parsed.CacheReadInputTokens)
	require.Equal(t, 40000, parsed.ImageInputTokens)
	require.Equal(t, 2000, parsed.OutputTokens)

	billingSvc := NewBillingService(&config.Config{}, nil)
	actualInput := parsed.InputTokens - parsed.CacheReadInputTokens - parsed.CacheCreationInputTokens
	tokens := UsageTokens{
		InputTokens:      actualInput,
		ImageInputTokens: parsed.ImageInputTokens,
		CacheReadTokens:  parsed.CacheReadInputTokens,
		OutputTokens:     parsed.OutputTokens,
	}

	// Standard tier: 100k*$8/1M ($0.80) + 50k*$0.40/1M ($0.02) + 2k*$40/1M ($0.08) = $0.90.
	// ImageInputTokens must NOT be double-counted since gpt-6.3-astra has ImageInputPricePerToken == 0.
	bd, err := billingSvc.CalculateCost("gpt-6.3-astra", tokens, 1.0)
	require.NoError(t, err)
	require.InDelta(t, 0.80, bd.InputCost, 1e-9)
	require.InDelta(t, 0.0, bd.ImageInputCost, 1e-9)
	require.InDelta(t, 0.02, bd.CacheReadCost, 1e-9)
	require.InDelta(t, 0.08, bd.OutputCost, 1e-9)
	require.InDelta(t, 0.90, bd.TotalCost, 1e-9)

	// Priority tier: 2x across input, cached, and output -> $1.80.
	bdPrio, err := billingSvc.CalculateCostWithServiceTier("gpt-6.3-astra", tokens, 1.0, "priority")
	require.NoError(t, err)
	require.InDelta(t, 1.80, bdPrio.TotalCost, 1e-9)

	// Long-context (>272k total input tokens): 2x input & cached, 1.5x output.
	longTokens := UsageTokens{
		InputTokens:     200000,
		CacheReadTokens: 100000, // total input = 300k > 272k
		OutputTokens:    10000,
	}
	bdLong, err := billingSvc.CalculateCost("gpt-6.3-astra", longTokens, 1.0)
	require.NoError(t, err)
	// Input: 200k * $16/1M = $3.20; Cached: 100k * $0.80/1M = $0.08; Output: 10k * $60/1M = $0.60 -> $3.88.
	require.InDelta(t, 3.20, bdLong.InputCost, 1e-9)
	require.InDelta(t, 0.08, bdLong.CacheReadCost, 1e-9)
	require.InDelta(t, 0.60, bdLong.OutputCost, 1e-9)
	require.InDelta(t, 3.88, bdLong.TotalCost, 1e-9)
}

type mockServiceVideoStageStore struct {
	mu           sync.Mutex
	blobs        map[string][]byte
	deletedIDs   []string
	deleteCh     chan string
	rateLimitErr error
	putErr       error
}

func (m *mockServiceVideoStageStore) Put(_ context.Context, _ OpenAIFileTenant, fileID string, reader io.Reader, _ int64, _ time.Duration) (int, string, error) {
	if m.putErr != nil {
		return 0, "", m.putErr
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return 0, "", err
	}
	m.mu.Lock()
	if m.blobs == nil {
		m.blobs = make(map[string][]byte)
	}
	m.blobs[fileID] = data
	m.mu.Unlock()
	sum := sha256.Sum256(data)
	chunks := (len(data) + OpenAIVideoStageChunkSize - 1) / OpenAIVideoStageChunkSize
	if chunks == 0 {
		chunks = 1
	}
	return chunks, hex.EncodeToString(sum[:]), nil
}

func (m *mockServiceVideoStageStore) OpenToWriter(_ context.Context, fileID string, _ int, w io.Writer) error {
	m.mu.Lock()
	data, ok := m.blobs[fileID]
	m.mu.Unlock()
	if !ok {
		return ErrOpenAIFileNotFound
	}
	_, err := w.Write(data)
	return err
}

func (m *mockServiceVideoStageStore) Delete(_ context.Context, _ OpenAIFileTenant, fileID string, _ int) error {
	m.mu.Lock()
	delete(m.blobs, fileID)
	m.deletedIDs = append(m.deletedIDs, fileID)
	ch := m.deleteCh
	m.mu.Unlock()
	if ch != nil {
		select {
		case ch <- fileID:
		default:
		}
	}
	return nil
}

func (m *mockServiceVideoStageStore) CheckRateLimit(_ context.Context, _ OpenAIFileTenant) error {
	return m.rateLimitErr
}

type failingSaveOpenAIFilesCache struct {
	GatewayCache
}

func (f *failingSaveOpenAIFilesCache) PingOpenAIFilesStore(context.Context) error { return nil }
func (f *failingSaveOpenAIFilesCache) SaveOpenAIFile(context.Context, OpenAIFileTenant, *OpenAIFileRecord, time.Duration) error {
	return errors.New("simulated metadata write failure")
}
func (f *failingSaveOpenAIFilesCache) GetOpenAIFile(context.Context, OpenAIFileTenant, string) (*OpenAIFileRecord, error) {
	return nil, ErrOpenAIFileNotFound
}
func (f *failingSaveOpenAIFilesCache) DeleteOpenAIFile(context.Context, OpenAIFileTenant, string) error {
	return nil
}
func (f *failingSaveOpenAIFilesCache) ListOpenAIFiles(context.Context, OpenAIFileTenant) ([]*OpenAIFileRecord, error) {
	return nil, nil
}
func (f *failingSaveOpenAIFilesCache) CountActiveOpenAIFiles(context.Context, OpenAIFileTenant) (int, error) {
	return 0, nil
}

func buildMinimalValidTestMP4() []byte {
	mkBox := func(typ string, payload []byte) []byte {
		b := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(b[0:4], uint32(len(b)))
		copy(b[4:8], typ)
		copy(b[8:], payload)
		return b
	}
	mkFull := func(typ string, flags uint32, payload []byte) []byte {
		p := make([]byte, 4+len(payload))
		p[1] = byte((flags >> 16) & 0xff)
		p[2] = byte((flags >> 8) & 0xff)
		p[3] = byte(flags & 0xff)
		copy(p[4:], payload)
		return mkBox(typ, p)
	}
	ftypPayload := make([]byte, 12)
	copy(ftypPayload[0:4], "isom")
	copy(ftypPayload[8:12], "mp41")
	ftyp := mkBox("ftyp", ftypPayload)

	urlEntry := mkFull("url ", 0x000001, nil)
	drefPayload := make([]byte, 4+len(urlEntry))
	binary.BigEndian.PutUint32(drefPayload[0:4], 1)
	copy(drefPayload[4:], urlEntry)
	dref := mkFull("dref", 0, drefPayload)

	hdlrPayload := make([]byte, 12)
	copy(hdlrPayload[4:8], "vide")
	hdlr := mkFull("hdlr", 0, hdlrPayload)

	mdia := mkBox("mdia", append(hdlr, mkBox("minf", mkBox("dinf", dref))...))
	moov := mkBox("moov", mkBox("trak", mdia))
	mdat := mkBox("mdat", []byte("sample-mp4-video-frame"))
	return append(append(ftyp, moov...), mdat...)
}

func TestStageOpenAIVideoUploadFailClosedValidationAndOrphanCleanup(t *testing.T) {
	ctx := context.Background()
	gid := int64(10)
	apiKey := &APIKey{ID: 50, UserID: 7, GroupID: &gid}
	tenant := ResolveOpenAIFileTenant(apiKey, 7)

	validMP4 := buildMinimalValidTestMP4()
	ct, raw := buildTestMultipartUpload(t, []struct {
		field, filename, contentType string
		content                      []byte
	}{
		{field: "purpose", content: []byte("user_data")},
		{field: "file", filename: "clip.mp4", contentType: "video/mp4", content: validMP4},
	})

	// 1. Default disabled -> fail closed.
	cfgOff := &config.Config{}
	svcOff := &OpenAIGatewayService{cfg: cfgOff}
	spooledOff, err := svcOff.SpoolOpenAIFileUpload(ct, bytes.NewReader(raw))
	require.NoError(t, err)
	defer func() { _ = spooledOff.Close() }()
	_, err = svcOff.StageOpenAIVideoUpload(ctx, apiKey, tenant, gid, spooledOff)
	require.ErrorIs(t, err, ErrOpenAIVideoStageUnavailable)

	// 2. Enabled but nil dedicated stage store (Hard Gate A) -> fail closed.
	cfgNoStore := &config.Config{}
	cfgNoStore.Gateway.VideoBridgeEnabled = true
	svcNoStore := &OpenAIGatewayService{cfg: cfgNoStore}
	_, err = svcNoStore.StageOpenAIVideoUpload(ctx, apiKey, tenant, gid, spooledOff)
	require.ErrorIs(t, err, ErrOpenAIVideoStageUnavailable)

	// 3. OpenFilePart streams exact MP4 bytes cleanly.
	pr, err := spooledOff.OpenFilePart()
	require.NoError(t, err)
	extracted, err := io.ReadAll(pr)
	require.NoError(t, err)
	require.NoError(t, pr.Close())
	require.Equal(t, validMP4, extracted)

	// 4. Invalid M3U8 disguised as .mp4 -> ErrInvalidMP4 before touching stage store.
	store := &mockServiceVideoStageStore{deleteCh: make(chan string, 1)}
	svc := &OpenAIGatewayService{cfg: cfgNoStore}
	svc.SetVideoStageStore(store)
	badCT, badRaw := buildTestMultipartUpload(t, []struct {
		field, filename, contentType string
		content                      []byte
	}{
		{field: "purpose", content: []byte("user_data")},
		{field: "file", filename: "fake.mp4", contentType: "video/mp4", content: []byte("#EXTM3U\nhttp://169.254.169.254/latest\n")},
	})
	badSpooled, err := svc.SpoolOpenAIFileUpload(badCT, bytes.NewReader(badRaw))
	require.NoError(t, err)
	defer func() { _ = badSpooled.Close() }()
	_, err = svc.StageOpenAIVideoUpload(ctx, apiKey, tenant, gid, badSpooled)
	require.ErrorIs(t, err, openaivideo.ErrInvalidMP4)

	// 5. Valid MP4 succeeds and persists gateway_staged record with file-stg-* ID & AccountID=0.
	rec, err := svc.StageOpenAIVideoUpload(ctx, apiKey, tenant, gid, spooledOff)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(rec.FileID, OpenAIFileStagedIDPrefix))
	require.True(t, ValidateOpenAIFileID(rec.FileID))
	require.True(t, rec.IsGatewayStaged())
	require.Equal(t, int64(0), rec.AccountID)
	require.Equal(t, OpenAIFileStorageModeGatewayStaged, rec.StorageMode)
	require.Equal(t, OpenAIFileStagedKindVideoMP4, rec.StagedKind)
	require.Equal(t, 1, rec.ChunkCount)
	require.Equal(t, OpenAIVideoStageChunkSize, rec.ChunkSize)
	require.NotEmpty(t, rec.ContentSHA256)

	// 6. Metadata save failure triggers asynchronous staged chunk orphan cleanup.
	svcFailMeta := &OpenAIGatewayService{cfg: cfgNoStore, cache: &failingSaveOpenAIFilesCache{}}
	svcFailMeta.SetVideoStageStore(store)
	_, err = svcFailMeta.StageOpenAIVideoUpload(ctx, apiKey, tenant, gid, spooledOff)
	require.ErrorIs(t, err, ErrOpenAIFilesStoreUnavailable)
	select {
	case deletedID := <-store.deleteCh:
		require.True(t, strings.HasPrefix(deletedID, OpenAIFileStagedIDPrefix))
	case <-time.After(2 * time.Second):
		t.Fatal("expected async orphan staged video cleanup after metadata save failure")
	}
}

func TestResolveOpenAIRequestPinnedFileStagedAndMixedStorageConflict(t *testing.T) {
	ctx := context.Background()
	gid := int64(10)
	acc := Account{
		ID:          5,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{gid},
		Credentials: map[string]any{"api_key": "k-5"},
	}
	svc := &OpenAIGatewayService{
		accountRepo: &openAIGatewayAccountRepoStub{accounts: []Account{acc}},
	}
	apiKey := &APIKey{ID: 100, UserID: 1, GroupID: &gid}
	tenant := ResolveOpenAIFileTenant(apiKey, 1)

	require.NoError(t, svc.SaveOpenAIFileBinding(ctx, tenant, &OpenAIFileRecord{
		FileID: "file-upstream-1", AccountID: 5, UserID: 1, APIKeyID: 100, GroupID: gid, RoutedGroupID: gid,
		Filename: "doc.pdf", Bytes: 12, Purpose: "user_data", CreatedAt: time.Now().Unix(),
	}, time.Hour))
	require.NoError(t, svc.SaveOpenAIFileBinding(ctx, tenant, &OpenAIFileRecord{
		FileID: "file-stg-0123456789abcdef0123456789abcdef", AccountID: 0, UserID: 1, APIKeyID: 100, GroupID: gid, RoutedGroupID: gid,
		Filename: "clip.mp4", Bytes: 100, Purpose: "user_data", CreatedAt: time.Now().Unix(),
		StorageMode: OpenAIFileStorageModeGatewayStaged, StagedKind: OpenAIFileStagedKindVideoMP4, ChunkCount: 1, ChunkSize: OpenAIVideoStageChunkSize,
	}, 15*time.Minute))

	// Pure gateway_staged resolves with IsGatewayStaged=true and AccountID=0.
	stagedBody := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-stg-0123456789abcdef0123456789abcdef"}]}]}`)
	res, err := svc.ResolveOpenAIRequestPinnedFile(ctx, apiKey, 1, stagedBody, false, "")
	require.NoError(t, err)
	require.NotNil(t, res)
	require.True(t, res.IsGatewayStaged)
	require.Equal(t, int64(0), res.AccountID)
	require.Nil(t, res.Account)

	// SelectPinnedOpenAIFileAccount must deterministically reject IsGatewayStaged with 400 (never 503).
	_, _, _, selErr := svc.SelectPinnedOpenAIFileAccount(ctx, apiKey, res, "gpt-6.3-astra", OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, false)
	var routeErr *OpenAIFileRoutingError
	require.ErrorAs(t, selErr, &routeErr)
	require.Equal(t, http.StatusBadRequest, routeErr.Status)
	require.ErrorIs(t, selErr, ErrOpenAIStagedFileUnsupportedEndpoint)

	// Mixing upstream_passthrough + gateway_staged in one request -> deterministic 400.
	mixedBody := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_file","file_id":"file-upstream-1"},{"type":"input_video_reference","execution":"server","file_id":"file-stg-0123456789abcdef0123456789abcdef"}]}]}`)
	_, err = svc.ResolveOpenAIRequestPinnedFile(ctx, apiKey, 1, mixedBody, false, "")
	require.ErrorAs(t, err, &routeErr)
	require.Equal(t, http.StatusBadRequest, routeErr.Status)
	require.ErrorIs(t, err, ErrOpenAIFileMixedStorageConflict)
}

type failingPoolAccountRepo struct {
	openAIGatewayAccountRepoStub
	listErr error
}

func (r *failingPoolAccountRepo) ListModelAvailabilityCandidates(_ context.Context, _ *int64, _ []string, _ bool) ([]Account, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	return r.accounts, nil
}

func TestCanFallbackOpenAIVideoUploadToStagingFreshnessAndFailClosed(t *testing.T) {
	ctx := context.Background()
	gid := int64(10)
	acc := Account{
		ID:          77,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{gid},
		Credentials: map[string]any{"api_key": "k-77"},
	}
	apiKey := &APIKey{
		ID:      100,
		UserID:  1,
		GroupID: &gid,
		Group:   &Group{ID: gid, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true},
	}

	// 1. Query error (e.g. scheduler cache not ready / DB failure) -> fail closed (false).
	svcErr := &OpenAIGatewayService{
		accountRepo: &failingPoolAccountRepo{listErr: ErrSchedulerCacheNotReady},
	}
	require.False(t, svcErr.CanFallbackOpenAIVideoUploadToStaging(ctx, apiKey, nil))

	// 2. Unmarked active native API-key -> false.
	svc := &OpenAIGatewayService{
		accountRepo: &failingPoolAccountRepo{openAIGatewayAccountRepoStub: openAIGatewayAccountRepoStub{accounts: []Account{acc}}},
	}
	require.False(t, svc.CanFallbackOpenAIVideoUploadToStaging(ctx, apiKey, nil))

	// 3. Confirmed unsupported in this request -> true.
	require.True(t, svc.CanFallbackOpenAIVideoUploadToStaging(ctx, apiKey, map[int64]struct{}{acc.ID: {}}))

	// 4. Fresh local OpenAISIWCCapabilityFiles (<10m via filesRecordedAt) -> true;
	//    once aged past openAIFilesFastRejectWindow or cold-loaded without filesRecordedAt -> false.
	svc.RecordOpenAIFilesUnsupportedCapability(ctx, &acc)
	require.True(t, svc.CanFallbackOpenAIVideoUploadToStaging(ctx, apiKey, nil))

	cache := svc.getOpenAISIWCCapabilityCache()
	cache.mu.Lock()
	entry := cache.entries[acc.ID]
	entry.filesRecordedAt = time.Now().Add(-openAIFilesFastRejectWindow - time.Minute)
	cache.entries[acc.ID] = entry
	cache.mu.Unlock()
	require.False(t, svc.CanFallbackOpenAIVideoUploadToStaging(ctx, apiKey, nil), "stale (>10m) Files capability record must fail closed")

	cache.mu.Lock()
	entry = cache.entries[acc.ID]
	entry.filesRecordedAt = time.Time{}
	cache.entries[acc.ID] = entry
	cache.mu.Unlock()
	require.False(t, svc.CanFallbackOpenAIVideoUploadToStaging(ctx, apiKey, nil), "cold-loaded Files record without local filesRecordedAt must fail closed")
}

func TestIsOpenAIFilesEndpointUnsupportedError_NewAPIAndSub2APIRejections(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{
			name:   "newapi_model_name_not_specified",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Model name not specified, model name cannot be empty (request id: 20261230071649)","type":"api_error"}}`,
			want:   true,
		},
		{
			name:   "sub2api_files_not_enabled_400",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Files API is not enabled","type":"invalid_request_error"}}`,
			want:   true,
		},
		{
			name:   "sub2api_files_not_enabled_404",
			status: http.StatusNotFound,
			body:   `{"error":{"message":"Files API is not enabled","type":"not_found_error"}}`,
			want:   true,
		},
		{
			name:   "client_bad_purpose_not_endpoint_unsupported",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"invalid purpose: bogus","type":"invalid_request_error"}}`,
			want:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, IsOpenAIFilesEndpointUnsupportedError(tc.status, []byte(tc.body)))
		})
	}
}

func TestShouldStageOpenAIVideoDirectly(t *testing.T) {
	stageStore := &mockServiceVideoStageStore{}

	svcDefault := &OpenAIGatewayService{
		cfg:             &config.Config{Gateway: config.GatewayConfig{VideoBridgeEnabled: true, VideoBridgeMode: "auto"}},
		videoStageStore: stageStore,
	}
	require.False(t, svcDefault.ShouldStageOpenAIVideoDirectly())

	svcStageFirst := &OpenAIGatewayService{
		cfg:             &config.Config{Gateway: config.GatewayConfig{VideoBridgeEnabled: true, VideoBridgeMode: "auto", VideoBridgeStageFirst: true}},
		videoStageStore: stageStore,
	}
	require.True(t, svcStageFirst.ShouldStageOpenAIVideoDirectly())

	for _, mode := range []string{"local", "local_ffmpeg", "agentic_ffmpeg"} {
		svcLocal := &OpenAIGatewayService{
			cfg:             &config.Config{Gateway: config.GatewayConfig{VideoBridgeEnabled: true, VideoBridgeMode: mode}},
			videoStageStore: stageStore,
		}
		require.True(t, svcLocal.ShouldStageOpenAIVideoDirectly(), "mode=%s should stage MP4 directly", mode)
	}

	for _, mode := range []string{"disabled", "off"} {
		svcDisabled := &OpenAIGatewayService{
			cfg:             &config.Config{Gateway: config.GatewayConfig{VideoBridgeEnabled: true, VideoBridgeMode: mode, VideoBridgeStageFirst: true}},
			videoStageStore: stageStore,
		}
		require.False(t, svcDisabled.ShouldStageOpenAIVideoDirectly(), "mode=%s must disable direct staging even when stage_first=true", mode)
	}

	svcNoStore := &OpenAIGatewayService{
		cfg: &config.Config{Gateway: config.GatewayConfig{VideoBridgeEnabled: true, VideoBridgeStageFirst: true}},
	}
	require.False(t, svcNoStore.ShouldStageOpenAIVideoDirectly())

	// Verify MP4-only eligibility helper keeps non-MP4 video formats on upstream route.
	require.True(t, (&SpooledOpenAIFileUpload{IsVideo: true, Purpose: "user_data", Filename: "clip.mp4", FileContentType: "video/mp4"}).IsStageableMP4())
	require.True(t, (&SpooledOpenAIFileUpload{IsVideo: true, Purpose: "user_data", Filename: "clip.mp4", FileContentType: "application/octet-stream"}).IsStageableMP4())
	require.False(t, (&SpooledOpenAIFileUpload{IsVideo: true, Purpose: "user_data", Filename: "clip.webm", FileContentType: "video/webm"}).IsStageableMP4())
	require.False(t, (&SpooledOpenAIFileUpload{IsVideo: true, Purpose: "user_data", Filename: "clip.mkv", FileContentType: "video/x-matroska"}).IsStageableMP4())
	require.False(t, (&SpooledOpenAIFileUpload{IsVideo: true, Purpose: "user_data", Filename: "clip.webm", FileContentType: "application/octet-stream"}).IsStageableMP4())
}

func TestIsOpenAIUnsupportedVideoReadToolError_ClientServerOnlyIsolation(t *testing.T) {
	serverOnlyBody := []byte(`{"error":{"type":"invalid_request_error","message":"expected one server video_read tool and one uploaded video in a non-streaming user message with text"}}`)
	// Must NOT be treated as a generic server-mode video_read capability failure.
	require.False(t, IsOpenAIUnsupportedVideoReadToolError(http.StatusBadRequest, serverOnlyBody))
	require.True(t, IsOpenAIClientVideoReadServerOnlyError(http.StatusBadRequest, serverOnlyBody))

	// Capability recording must ignore serverOnlyBody on server-mode requests,
	// and mark ONLY VideoReadClient on execution:"client" requests.
	svc := &OpenAIGatewayService{}
	acc := &Account{ID: 901, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	serverCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityVideoRead)
	svc.RecordOpenAISIWCUnsupportedCapability(serverCtx, acc, http.StatusBadRequest, serverOnlyBody)
	mask, hit := svc.getOpenAISIWCCapabilityCache().get(acc.ID, time.Now())
	require.False(t, hit)
	require.Zero(t, mask)

	clientCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityVideoReadClient)
	svc.RecordOpenAISIWCUnsupportedCapability(clientCtx, acc, http.StatusBadRequest, serverOnlyBody)
	mask, hit = svc.getOpenAISIWCCapabilityCache().get(acc.ID, time.Now())
	require.True(t, hit)
	require.Equal(t, OpenAISIWCCapabilityVideoReadClient, mask)

	oauthOnly := []byte(`{"error":{"type":"invalid_request_error","message":"video_read requires an OpenAI OAuth or video_read-enabled API key model"}}`)
	require.True(t, IsOpenAIUnsupportedVideoReadToolError(http.StatusBadRequest, oauthOnly))

	unrelated := []byte(`{"error":{"type":"invalid_request_error","message":"Invalid value: 'input_video'."}}`)
	require.False(t, IsOpenAIUnsupportedVideoReadToolError(http.StatusBadRequest, unrelated))

	compactionErr := []byte(`{"error":{"type":"invalid_request_error","message":"video_read is not supported on compaction requests"}}`)
	require.False(t, IsOpenAIUnsupportedVideoReadToolError(http.StatusBadRequest, compactionErr))
}
