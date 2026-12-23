//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAPIKeyVideoReadRelay_UploadRewriteForwardAndDeferDelete(t *testing.T) {
	gin.SetMode(gin.TestMode)

	localFileID := "file-stg-aabbccddeeff00112233445566778899"
	upstreamFileID := "file-upstream-9529-ok"
	mp4Bytes := []byte("streamed-mp4-content-from-cross-node-stage-store")

	stageStore := newMockVideoStageStore()
	tenant := OpenAIFileTenant{UserID: 55}
	chunks, shaHex, err := stageStore.Put(context.Background(), tenant, localFileID, bytes.NewReader(mp4Bytes), int64(len(mp4Bytes)), 15*time.Minute)
	require.NoError(t, err)
	record := &OpenAIFileRecord{
		FileID:        localFileID,
		Filename:      "demo.mp4",
		Bytes:         int64(len(mp4Bytes)),
		Purpose:       "user_data",
		StorageMode:   OpenAIFileStorageModeGatewayStaged,
		StagedKind:    OpenAIFileStagedKindVideoMP4,
		ChunkCount:    chunks,
		ChunkSize:     OpenAIVideoStageChunkSize,
		ContentSHA256: shaHex,
	}

	var (
		uploadedBytes    []byte
		uploadedFilename string
		uploadedPurpose  string
		forwardedFileID  string
		deletedURL       atomic.Value
	)

	cfg := &config.Config{}
	cfg.Gateway.VideoBridgeEnabled = true
	cfg.Gateway.VideoBridgeMode = "auto"

	svc := &OpenAIGatewayService{
		cfg:             cfg,
		videoStageStore: stageStore,
		httpUpstream: &videoBridgeMockHTTPUpstream{
			doFn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost && req.URL.String() == "https://relay.example.com/v1/files":
					mediaType, params, parseErr := mime.ParseMediaType(req.Header.Get("Content-Type"))
					require.NoError(t, parseErr)
					require.Equal(t, "multipart/form-data", mediaType)
					mr := multipart.NewReader(req.Body, params["boundary"])
					for {
						part, nextErr := mr.NextPart()
						if nextErr == io.EOF {
							break
						}
						require.NoError(t, nextErr)
						b, _ := io.ReadAll(part)
						switch part.FormName() {
						case "purpose":
							uploadedPurpose = string(b)
						case "file":
							uploadedFilename = part.FileName()
							uploadedBytes = b
						}
						_ = part.Close()
					}
					return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"id":"`+upstreamFileID+`","object":"file"}`), nil

				case req.Method == http.MethodPost && req.URL.String() == "https://relay.example.com/v1/responses":
					body, _ := io.ReadAll(req.Body)
					forwardedFileID = gjson.GetBytes(body, "input.0.content.1.file_id").String()
					return videoBridgeHTTPResp(http.StatusOK, "application/json", `{
						"id": "resp_relay_1",
						"status": "completed",
						"model": "gpt-5.4",
						"output": [
							{"type": "video_read_call", "call_id": "c1", "status": "completed"},
							{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Relay summary"}]}
						],
						"usage": {"input_tokens": 900, "output_tokens": 45}
					}`, "x-request-id", "req-relay-1"), nil

				case req.Method == http.MethodDelete && req.URL.String() == "https://relay.example.com/v1/files/"+upstreamFileID:
					deletedURL.Store(req.URL.String())
					return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"id":"`+upstreamFileID+`","deleted":true}`), nil

				default:
					t.Fatalf("unexpected relay request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			},
		},
	}

	account := &Account{
		ID:       501,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"api_key":  "test-relay-token",
			"base_url": "https://relay.example.com",
		},
		Extra: map[string]any{
			CodexVideoReadBridgeExtraKey: "force_on",
		},
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	res, handled, err := svc.TryExecuteUpstreamVideoReadBridge(context.Background(), UpstreamVideoReadBridgeInput{
		GinContext:  c,
		Tenant:      tenant,
		Account:     account,
		PinnedFile:  record,
		Body:        sampleHostedVideoBody(localFileID),
		ClientModel: "gpt-5.4",
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.NotNil(t, res)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "user_data", uploadedPurpose)
	require.Equal(t, "demo.mp4", uploadedFilename)
	require.Equal(t, mp4Bytes, uploadedBytes)
	require.Equal(t, upstreamFileID, forwardedFileID, "file_id must be rewritten before forwarding to /v1/responses")
	require.Equal(t, "https://relay.example.com/v1/files/"+upstreamFileID, deletedURL.Load(), "defer DELETE must release upstream file")
	require.Equal(t, 900, res.Usage.InputTokens)
	require.Equal(t, 45, res.Usage.OutputTokens)
	require.Equal(t, int32(1), stageStore.openCalls.Load(), "must stream from cross-node stage store")
}

func TestAPIKeyVideoReadRelay_Passthrough422And400WithCleanupAndRedirectBlock(t *testing.T) {
	gin.SetMode(gin.TestMode)
	localFileID := "file-stg-11223344556677889900aabbccddeeff"
	upstreamFileID := "file-upstream-err"
	mp4Bytes := []byte("mp4-bytes")

	stageStore := newMockVideoStageStore()
	tenant := OpenAIFileTenant{UserID: 56}
	chunks, shaHex, err := stageStore.Put(context.Background(), tenant, localFileID, bytes.NewReader(mp4Bytes), int64(len(mp4Bytes)), 15*time.Minute)
	require.NoError(t, err)
	record := &OpenAIFileRecord{
		FileID:        localFileID,
		Filename:      "clip.mp4",
		Bytes:         int64(len(mp4Bytes)),
		Purpose:       "user_data",
		StorageMode:   OpenAIFileStorageModeGatewayStaged,
		StagedKind:    OpenAIFileStagedKindVideoMP4,
		ChunkCount:    chunks,
		ChunkSize:     OpenAIVideoStageChunkSize,
		ContentSHA256: shaHex,
	}

	account := &Account{
		ID:       502,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"api_key":  "test-relay-token",
			"base_url": "https://relay.example.com",
		},
		Extra: map[string]any{
			CodexVideoReadBridgeExtraKey: true,
		},
	}

	for _, tc := range []struct {
		name           string
		upstreamStatus int
		upstreamMsg    string
	}{
		{"422 passthrough", http.StatusUnprocessableEntity, "video_understanding tool is not enabled on upstream"},
		{"400 passthrough", http.StatusBadRequest, "unsupported video resolution requested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deleted atomic.Bool
			cfg := &config.Config{}
			cfg.Gateway.VideoBridgeEnabled = true
			svc := &OpenAIGatewayService{
				cfg:             cfg,
				videoStageStore: stageStore,
				httpUpstream: &videoBridgeMockHTTPUpstream{
					doFn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						switch {
						case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/files"):
							_, _ = io.Copy(io.Discard, req.Body)
							return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"id":"`+upstreamFileID+`"}`), nil
						case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/responses"):
							return videoBridgeHTTPResp(tc.upstreamStatus, "application/json", `{"error":{"type":"invalid_request_error","message":"`+tc.upstreamMsg+`"}}`), nil
						case req.Method == http.MethodDelete && strings.HasSuffix(req.URL.Path, "/files/"+upstreamFileID):
							deleted.Store(true)
							return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"deleted":true}`), nil
						default:
							t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
							return nil, nil
						}
					},
				},
			}

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

			_, handled, err := svc.TryExecuteUpstreamVideoReadBridge(context.Background(), UpstreamVideoReadBridgeInput{
				GinContext: c,
				Tenant:     tenant,
				Account:    account,
				PinnedFile: record,
				Body:       sampleHostedVideoBody(localFileID),
			})
			require.Error(t, err)
			require.True(t, handled)
			require.Equal(t, tc.upstreamStatus, w.Code)
			require.Contains(t, w.Body.String(), tc.upstreamMsg)
			require.True(t, deleted.Load(), "defer DELETE must still clean up upstream file on error")
		})
	}

	t.Run("302 redirect during upload is blocked fail-closed", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Gateway.VideoBridgeEnabled = true
		svc := &OpenAIGatewayService{
			cfg:             cfg,
			videoStageStore: stageStore,
			httpUpstream: &videoBridgeMockHTTPUpstream{
				doFn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					_, _ = io.Copy(io.Discard, req.Body)
					return videoBridgeHTTPResp(http.StatusFound, "", "", "Location", "http://127.0.0.1/ssrf"), nil
				},
			},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		_, handled, err := svc.TryExecuteUpstreamVideoReadBridge(context.Background(), UpstreamVideoReadBridgeInput{
			GinContext: c,
			Tenant:     tenant,
			Account:    account,
			PinnedFile: record,
			Body:       sampleHostedVideoBody(localFileID),
		})
		require.Error(t, err)
		require.True(t, handled)
		require.Equal(t, http.StatusBadGateway, w.Code)
	})

	t.Run("client disconnect after /v1/responses leaves gateway returns client_gone billable fallback and cleans up upstream file", func(t *testing.T) {
		var deleted atomic.Bool
		reqCtx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cfg := &config.Config{}
		cfg.Gateway.VideoBridgeEnabled = true
		svc := &OpenAIGatewayService{
			cfg:             cfg,
			videoStageStore: stageStore,
			httpUpstream: &videoBridgeMockHTTPUpstream{
				doFn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					switch {
					case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/files"):
						_, _ = io.Copy(io.Discard, req.Body)
						return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"id":"`+upstreamFileID+`"}`), nil
					case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/responses"):
						// Simulate client canceling mid-flight after request was sent upstream.
						cancel()
						return nil, context.Canceled
					case req.Method == http.MethodDelete && strings.HasSuffix(req.URL.Path, "/files/"+upstreamFileID):
						deleted.Store(true)
						return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"deleted":true}`), nil
					default:
						t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
						return nil, nil
					}
				},
			},
		}

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(reqCtx)

		res, handled, err := svc.TryExecuteUpstreamVideoReadBridge(reqCtx, UpstreamVideoReadBridgeInput{
			GinContext:  c,
			Tenant:      tenant,
			Account:     account,
			PinnedFile:  record,
			Body:        sampleHostedVideoBody(localFileID),
			ClientModel: "gpt-5.4",
		})
		require.ErrorIs(t, err, context.Canceled)
		require.True(t, handled)
		require.NotNil(t, res, "mid-flight client disconnect must return client_gone fallback result to prevent zero-bill leak")
		require.True(t, res.ClientDisconnect)
		require.Greater(t, res.Usage.InputTokens, 0)
		require.True(t, deleted.Load(), "defer DELETE must still run via context.WithoutCancel after client disconnect")
	})

	t.Run("client_gone helper returns nil cleanly without panic when zero tokens can be estimated", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		res := buildOpenAIVideoRelayClientGoneResult(
			c, account, []byte(`{}`), "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, time.Now(), nil,
		)
		require.Nil(t, res)
	})
}
