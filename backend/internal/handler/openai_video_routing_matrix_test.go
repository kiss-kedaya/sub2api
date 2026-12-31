//go:build unit

package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type handlerTestStageStore struct {
	mu    sync.Mutex
	blobs map[string][]byte
}

func (s *handlerTestStageStore) Put(_ context.Context, _ service.OpenAIFileTenant, fileID string, reader io.Reader, _ int64, _ time.Duration) (int, string, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return 0, "", err
	}
	sum := sha256.Sum256(data)
	s.mu.Lock()
	if s.blobs == nil {
		s.blobs = make(map[string][]byte)
	}
	s.blobs[fileID] = data
	s.mu.Unlock()
	return 1, hex.EncodeToString(sum[:]), nil
}

func (s *handlerTestStageStore) OpenToWriter(_ context.Context, fileID string, _ int, w io.Writer) error {
	s.mu.Lock()
	data, ok := s.blobs[fileID]
	s.mu.Unlock()
	if !ok {
		return service.ErrOpenAIFileNotFound
	}
	_, err := w.Write(data)
	return err
}

func (s *handlerTestStageStore) Delete(_ context.Context, _ service.OpenAIFileTenant, fileID string, _ int) error {
	s.mu.Lock()
	delete(s.blobs, fileID)
	s.mu.Unlock()
	return nil
}

func (s *handlerTestStageStore) CheckRateLimit(_ context.Context, _ service.OpenAIFileTenant) error {
	return nil
}

func makeHandlerValidTestMP4() []byte {
	makeBox := func(t string, payload []byte) []byte {
		out := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
		copy(out[4:8], []byte(t))
		copy(out[8:], payload)
		return out
	}
	ftyp := makeBox("ftyp", append([]byte("isom\x00\x00\x02\x00"), []byte("isommp41")...))
	hdlrPayload := make([]byte, 24)
	copy(hdlrPayload[8:12], []byte("vide"))
	hdlr := makeBox("hdlr", hdlrPayload)
	urlEntry := makeBox("url ", []byte{0, 0, 0, 1})
	drefPayload := make([]byte, 8)
	binary.BigEndian.PutUint32(drefPayload[4:8], 1)
	drefPayload = append(drefPayload, urlEntry...)
	minf := makeBox("minf", makeBox("dinf", makeBox("dref", drefPayload)))
	moov := makeBox("moov", makeBox("trak", makeBox("mdia", append(hdlr, minf...))))
	mdat := makeBox("mdat", []byte("0123456789abcdef"))

	var buf bytes.Buffer
	_, _ = buf.Write(ftyp)
	_, _ = buf.Write(moov)
	_, _ = buf.Write(mdat)
	return buf.Bytes()
}

func newHandlerLocalFFmpegExpander(t *testing.T, store service.OpenAIVideoStageStore, durationSec float64, hasAudio bool) *service.LocalFFmpegVideoBridgeExpander {
	t.Helper()
	jpg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0x33}, 32)...)
	jpg = append(jpg, 0xFF, 0xD9)

	probeJSON := fmt.Sprintf(
		`{"format":{"duration":"%.2f","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1"}]}`,
		durationSec,
	)
	if hasAudio {
		probeJSON = fmt.Sprintf(
			`{"format":{"duration":"%.2f","nb_streams":2},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1"},{"index":1,"codec_type":"audio","codec_name":"aac","duration":"%.2f"}]}`,
			durationSec, durationSec,
		)
	}

	bridge := openaivideo.NewFFmpegBridge(openaivideo.FFmpegBridgeConfig{
		FFmpegPath:           "/usr/bin/ffmpeg",
		FFprobePath:          "/usr/bin/ffprobe",
		TempDir:              t.TempDir(),
		MaxConcurrency:       2,
		SkipStartupProbe:     true,
		DisableBwrap:         true,
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			joined := strings.Join(cmd.Args, " ")
			if strings.Contains(joined, "/usr/bin/ffprobe") {
				_, _ = cmd.Stdout.Write([]byte(probeJSON))
				return nil
			}
			var outDir string
			for _, a := range cmd.Args {
				if strings.HasSuffix(a, "frame_%02d.jpg") || strings.HasSuffix(a, "audio.mp3") {
					outDir = filepath.Dir(a)
					break
				}
			}
			if outDir == "" {
				outDir = cmd.Dir
			}
			for i := 1; i <= 2; i++ {
				if err := os.WriteFile(filepath.Join(outDir, fmt.Sprintf("frame_%02d.jpg", i)), jpg, 0o600); err != nil {
					return err
				}
			}
			if hasAudio {
				return os.WriteFile(filepath.Join(outDir, "audio.mp3"), []byte("ID3handler-audio"), 0o600)
			}
			return nil
		},
	})
	t.Cleanup(func() { _ = bridge.Close() })
	return service.NewLocalFFmpegVideoBridgeExpanderWithBridge(store, bridge, service.DefaultOpenAIVideoBridgeMaxExpandedBodyBytes)
}

func saveStagedVideoForTest(t *testing.T, h *OpenAIGatewayHandler, store *handlerTestStageStore, apiKey *service.APIKey, fileID string, mp4 []byte) {
	t.Helper()
	tenant := service.ResolveOpenAIFileTenant(apiKey, apiKey.UserID)
	chunkCount, sumHex, err := store.Put(context.Background(), tenant, fileID, bytes.NewReader(mp4), int64(len(mp4)), 15*time.Minute)
	require.NoError(t, err)
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID:        fileID,
		AccountID:     0,
		UserID:        apiKey.UserID,
		APIKeyID:      apiKey.ID,
		GroupID:       *apiKey.GroupID,
		RoutedGroupID: *apiKey.GroupID,
		Filename:      "demo.mp4",
		Bytes:         int64(len(mp4)),
		Purpose:       "user_data",
		CreatedAt:     time.Now().Unix(),
		StorageMode:   service.OpenAIFileStorageModeGatewayStaged,
		StagedKind:    service.OpenAIFileStagedKindVideoMP4,
		ChunkCount:    chunkCount,
		ChunkSize:     service.OpenAIVideoStageChunkSize,
		ContentSHA256: sumHex,
	}, 15*time.Minute))
}

func TestOpenAIResponsesVideo4TierRoutingPriorityMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 209
	mp4 := makeHandlerValidTestMP4()

	// Tier L1: Official pinned API-key file (IsGatewayStaged == false) stays pinned even when VideoBridgeEnabled=true
	// and upstream relay / local FFmpeg are both present.
	t.Run("L1_native_pinned_apikey_passthrough_unchanged", func(t *testing.T) {
		accOfficial := makeOpenAIFilesTestAccount(11, service.AccountTypeAPIKey, groupID, 1, "https://official.example")
		accRelay := makeOpenAIFilesTestAccount(12, service.AccountTypeAPIKey, groupID, 2, "https://relay.example")
		accRelay.Extra[service.CodexVideoReadBridgeExtraKey] = "force_on"

		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				resp := fmt.Sprintf(`{"id":"resp_l1","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"native L1 on %d"}]}],"usage":{"input_tokens":50,"output_tokens":5}}`, call.AccountID)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accOfficial, accRelay}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "auto"
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		tenant := service.ResolveOpenAIFileTenant(userKey, 1)
		require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
			FileID:      "file-native-l1",
			AccountID:   11,
			UserID:      1,
			APIKeyID:    101,
			GroupID:     groupID,
			Filename:    "clip.mp4",
			Bytes:       128,
			Purpose:     "user_data",
			CreatedAt:   time.Now().Unix(),
			StorageMode: service.OpenAIFileStorageModeUpstreamPassthrough,
		}, time.Hour))

		reqBody := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"describe"},{"type":"input_video_reference","execution":"server","file_id":"file-native-l1"}]}]}`)
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		calls := upstream.snapshot()
		require.Len(t, calls, 1)
		require.Equal(t, int64(11), calls[0].AccountID, "L1 must remain pinned to original official API-key account")
		require.Contains(t, string(calls[0].Body), `"file-native-l1"`)
	})

	// Tier L3: gateway_staged + openaivideo.Reference + opted-in API-Key account (codex_video_read_bridge=force_on)
	// takes precedence over L2 local FFmpeg.
	t.Run("L3_upstream_apikey_relay_takes_priority_over_local_ffmpeg", func(t *testing.T) {
		accRelay := makeOpenAIFilesTestAccount(9529, service.AccountTypeAPIKey, groupID, 1, "https://relay9529.example")
		accRelay.Extra[service.CodexVideoReadBridgeExtraKey] = "force_on"

		deleteCh := make(chan filesTestUpstreamCall, 2)
		upstream := &filesTestUpstream{
			deleteCh: deleteCh,
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				switch {
				case call.Method == http.MethodPost && strings.HasSuffix(call.URL, "/v1/files"):
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"file-up-9529","object":"file","bytes":128}`))),
					}, nil
				case call.Method == http.MethodPost && strings.HasSuffix(call.URL, "/v1/responses"):
					require.Contains(t, string(call.Body), `"file-up-9529"`, "L3 relay must rewrite staged file_id to upstream file_id")
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"resp_l3","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"video_read_call","call_id":"c1","status":"completed"},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"L3 relay ok"}]}],"usage":{"input_tokens":800,"output_tokens":20}}`))),
					}, nil
				case call.Method == http.MethodDelete && strings.Contains(call.URL, "/v1/files/file-up-9529"):
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"deleted":true}`))),
					}, nil
				default:
					return nil, fmt.Errorf("unexpected upstream call: %s %s", call.Method, call.URL)
				}
			},
		}

		store := &handlerTestStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accRelay}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "auto"
			cfg.Security.URLAllowlist.Enabled = false
		})
		h.gatewayService.SetVideoStageStore(store)
		h.gatewayService.SetVideoBridgeExpander(newHandlerLocalFFmpegExpander(t, store, 60, false))

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-95290000111122223333444455556666"
		saveStagedVideoForTest(t, h, store, userKey, stagedID, mp4)

		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"what is in this video?"},{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "L3 relay ok")
		select {
		case del := <-deleteCh:
			require.Contains(t, del.URL, "/v1/files/file-up-9529")
		case <-time.After(2 * time.Second):
			t.Fatal("expected deferred DELETE /v1/files/file-up-9529 cleanup")
		}
	})

	// Tier L4: gateway_staged + openaivideo.Reference + direct OAuth account routes to OAuth MCP bridge
	// and propagates HTTP 422 when the upstream workspace lacks video_understanding (-32001).
	t.Run("L4_direct_oauth_mcp_bridge_and_422_propagation", func(t *testing.T) {
		accOAuth := makeOpenAIFilesTestAccount(9496, service.AccountTypeOAuth, groupID, 1, "")
		accOAuth.Credentials["chatgpt_account_id"] = "acct_team_test_9496"
		accOAuth.Credentials["plan_type"] = "team" // triggers MCP tools/list preflight before upload
		accOAuth.Extra[service.CodexVideoReadBridgeExtraKey] = "force_on"

		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				// Return MCP tools/list (matching JSON-RPC id=100) without video_understanding so OAuth bridge returns 422 failover.
				if strings.Contains(call.URL, "chatgpt.com") {
					reqID := gjson.GetBytes(call.Body, "id").Raw
					if reqID == "" {
						reqID = "100"
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"web_search"}]}}`, reqID)))),
					}, nil
				}
				return nil, fmt.Errorf("unexpected call: %s %s", call.Method, call.URL)
			},
		}

		store := &handlerTestStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accOAuth}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "auto"
		})
		h.gatewayService.SetVideoStageStore(store)
		h.gatewayService.SetVideoBridgeExpander(newHandlerLocalFFmpegExpander(t, store, 60, false))

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-94960000111122223333444455556666"
		saveStagedVideoForTest(t, h, store, userKey, stagedID, mp4)

		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"inspect"},{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)

		require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "video_understanding")
	})

	// Tier L2-Agentic: gateway_staged + no upstream bridge account + duration > 180s in auto mode
	// escalates to multi-turn Agentic FFmpeg bridge and records per-turn TurnUsages.
	t.Run("L2_agentic_long_video_over_180s_auto_mode", func(t *testing.T) {
		accStd := makeOpenAIFilesTestAccount(30772, service.AccountTypeAPIKey, groupID, 1, "https://acc30772.example")
		var roundCount int
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				cur := roundCount
				roundCount++
				if cur == 0 {
					// Round 0 must contain __sub2_video_read function tool + ffprobe duration metadata.
					require.Contains(t, string(call.Body), `"__sub2_video_read"`)
					require.Contains(t, string(call.Body), "duration=240.00s")
					resp := `{"id":"resp_ag_0","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"fc_ag_1","type":"function_call","call_id":"call_ag_1","name":"__sub2_video_read","arguments":"{\"start_seconds\":10,\"end_seconds\":40,\"modalities\":[\"frames\",\"audio\"]}"}],"usage":{"input_tokens":1000,"output_tokens":30}}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
					}, nil
				}
				// Round 1 must receive adjacent user message with input_image + input_audio.
				require.Contains(t, string(call.Body), `"type":"input_image"`)
				require.Contains(t, string(call.Body), `"type":"input_audio"`)
				resp := `{"id":"resp_ag_1","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"msg_ag_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Agentic long-video answer"}]}],"usage":{"input_tokens":4500,"output_tokens":45}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
				}, nil
			},
		}

		store := &handlerTestStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accStd}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "auto"
		})
		h.gatewayService.SetVideoStageStore(store)
		h.gatewayService.SetVideoBridgeExpander(newHandlerLocalFFmpegExpander(t, store, 240, true))

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-24000000111122223333444455556666"
		saveStagedVideoForTest(t, h, store, userKey, stagedID, mp4)

		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"analyze long clip"},{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, 2, roundCount, "long video (>180s) must run multi-turn Agentic FFmpeg bridge")
		require.NotContains(t, rec.Body.String(), "__sub2_video_read")
		require.Equal(t, "video_read_call", gjson.GetBytes(rec.Body.Bytes(), "output.0.type").String())
		require.Contains(t, rec.Body.String(), "Agentic long-video answer")
	})

	// Tier L2-SinglePass: gateway_staged + no upstream bridge account + duration <= 180s in auto mode
	// runs PR-3 single-pass sandbox FFmpeg extraction in a single upstream call.
	t.Run("L2_singlepass_short_video_le_180s_auto_mode", func(t *testing.T) {
		accStd := makeOpenAIFilesTestAccount(30772, service.AccountTypeAPIKey, groupID, 1, "https://acc30772.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.NotContains(t, string(call.Body), `"__sub2_video_read"`, "short video (<=180s) must stay on single-pass bridge")
				require.Contains(t, string(call.Body), `"type":"input_image"`)
				resp := `{"id":"resp_sp_1","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Single-pass short-video answer"}]}],"usage":{"input_tokens":2000,"output_tokens":25}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
				}, nil
			},
		}

		store := &handlerTestStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accStd}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "auto"
		})
		h.gatewayService.SetVideoStageStore(store)
		h.gatewayService.SetVideoBridgeExpander(newHandlerLocalFFmpegExpander(t, store, 60, false))

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-06000000111122223333444455556666"
		saveStagedVideoForTest(t, h, store, userKey, stagedID, mp4)

		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"analyze short clip"},{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, upstream.snapshot(), 1, "short video (<=180s) must finish in 1 upstream turn")
		require.Contains(t, rec.Body.String(), "Single-pass short-video answer")
	})

	// Explicit VideoBridgeMode="agentic_ffmpeg" forces Agentic multi-turn even for <=180s videos.
	t.Run("L2_agentic_forced_by_mode_even_for_short_video", func(t *testing.T) {
		accStd := makeOpenAIFilesTestAccount(30772, service.AccountTypeAPIKey, groupID, 1, "https://acc30772.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.Contains(t, string(call.Body), `"__sub2_video_read"`, "agentic_ffmpeg mode must route <=180s videos through Agentic bridge")
				resp := `{"id":"resp_ag_short","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Forced agentic ok"}]}],"usage":{"input_tokens":300,"output_tokens":10}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
				}, nil
			},
		}

		store := &handlerTestStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accStd}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "agentic_ffmpeg"
		})
		h.gatewayService.SetVideoStageStore(store)
		h.gatewayService.SetVideoBridgeExpander(newHandlerLocalFFmpegExpander(t, store, 45, false))

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-04500000111122223333444455556666"
		saveStagedVideoForTest(t, h, store, userKey, stagedID, mp4)

		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"inspect short"},{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "Forced agentic ok")
	})

	// Explicit VideoBridgeMode="upstream_relay" skips higher-priority OAuth and routes strictly to opted-in API-key relay.
	t.Run("L3_mode_upstream_relay_skips_oauth_and_picks_apikey_relay", func(t *testing.T) {
		accOAuth := makeOpenAIFilesTestAccount(9496, service.AccountTypeOAuth, groupID, 1, "")
		accOAuth.Credentials["chatgpt_account_id"] = "acct_oauth_skip"
		accOAuth.Extra[service.CodexVideoReadBridgeExtraKey] = "force_on"
		accRelay := makeOpenAIFilesTestAccount(9529, service.AccountTypeAPIKey, groupID, 2, "https://relay-only.example")
		accRelay.Extra[service.CodexVideoReadBridgeExtraKey] = "force_on"

		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.Equal(t, int64(9529), call.AccountID, "upstream_relay mode must skip OAuth and pick API-key relay")
				if call.Method == http.MethodPost && strings.HasSuffix(call.URL, "/v1/files") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"file-up-only","object":"file","bytes":128}`))),
					}, nil
				}
				if call.Method == http.MethodDelete {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"deleted":true}`))),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"resp_relay_only","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Relay-only ok"}]}],"usage":{"input_tokens":100,"output_tokens":10}}`))),
				}, nil
			},
		}

		store := &handlerTestStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accOAuth, accRelay}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "upstream_relay"
			cfg.Security.URLAllowlist.Enabled = false
		})
		h.gatewayService.SetVideoStageStore(store)

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-95291111222233334444555566667777"
		saveStagedVideoForTest(t, h, store, userKey, stagedID, mp4)

		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"relay only"},{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "Relay-only ok")
	})

	// Default disabled gate (VideoBridgeEnabled=false) keeps client video_read untouched (zero regression).
	t.Run("default_disabled_gate_never_activates_client_bridge", func(t *testing.T) {
		acc := makeOpenAIFilesTestAccount(1, service.AccountTypeAPIKey, groupID, 1, "https://acc1.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.NotContains(t, string(call.Body), "__sub2_", "disabled gate must never inject internal client bridge tools")
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported tool type: video_read"}}`))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = false
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		reqBody := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip"}]}]}`)
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	})
}

func TestOpenAIResponsesClientVideoReadBidirectionalBridgeEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 309

	// Account #34939 rejects AudioVideo + VideoReadClient; #30772 rejects VideoReadClient but supports AudioVideo.
	accNoAudio := makeOpenAIFilesTestAccount(34939, service.AccountTypeAPIKey, groupID, 1, "https://acc34939.example")
	accWithAudio := makeOpenAIFilesTestAccount(30772, service.AccountTypeAPIKey, groupID, 2, "https://acc30772.example")

	turnIdx := 0
	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			// Simulate both accounts rejecting native video_read(execution:"client").
			if strings.Contains(string(call.Body), `"type":"video_read"`) {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported tool type: video_read"}}`))),
				}, nil
			}
			cur := turnIdx
			turnIdx++
			switch cur {
			case 0:
				// Turn 1 (non-streaming JSON): upstream calls __sub2_video_metadata.
				resp := `{"id":"resp_c1","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"fc_meta","type":"function_call","call_id":"call_m1","name":"__sub2_video_metadata","arguments":"{\"video_id\":\"doro_clip\"}"}],"usage":{"input_tokens":100,"output_tokens":15}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
				}, nil
			case 1:
				// Turn 2 (streaming SSE): upstream calls __sub2_video_read.
				sse := "event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_c2\",\"status\":\"in_progress\"}}\n\n" +
					"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"sequence_number\":1,\"output_index\":0,\"item\":{\"id\":\"fc_read\",\"type\":\"function_call\",\"call_id\":\"call_r1\",\"name\":\"__sub2_video_read\",\"arguments\":\"\"}}\n\n" +
					"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"sequence_number\":2,\"output_index\":0,\"item_id\":\"fc_read\",\"delta\":\"{\\\"video_id\\\":\\\"doro_clip\\\",\\\"start_seconds\\\":0,\\\"end_seconds\\\":10,\\\"modalities\\\":[\\\"frames\\\",\\\"audio\\\"],\\\"frames\\\":{\\\"fps\\\":1}}\"}\n\n" +
					"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"sequence_number\":3,\"output_index\":0,\"item\":{\"id\":\"fc_read\",\"type\":\"function_call\",\"call_id\":\"call_r1\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"video_id\\\":\\\"doro_clip\\\",\\\"start_seconds\\\":0,\\\"end_seconds\\\":10,\\\"modalities\\\":[\\\"frames\\\",\\\"audio\\\"],\\\"frames\\\":{\\\"fps\\\":1}}\"}}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":4,\"response\":{\"id\":\"resp_c2\",\"status\":\"completed\",\"output\":[{\"id\":\"fc_read\",\"type\":\"function_call\",\"call_id\":\"call_r1\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"video_id\\\":\\\"doro_clip\\\",\\\"start_seconds\\\":0,\\\"end_seconds\\\":10,\\\"modalities\\\":[\\\"frames\\\",\\\"audio\\\"],\\\"frames\\\":{\\\"fps\\\":1}}\"}],\"usage\":{\"input_tokens\":200,\"output_tokens\":25}}}\n\n" +
					"data: [DONE]\n\n"
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sse)),
				}, nil
			default:
				// Turn 3 (audio + frames returned): verify audio routed to #30772 (skipping #34939).
				require.Equal(t, int64(30772), call.AccountID, "audio continuation must route to AudioVideo-capable account #30772")
				require.Contains(t, string(call.Body), `"type":"input_image"`)
				require.Contains(t, string(call.Body), `"type":"input_audio"`)
				resp := `{"id":"resp_c3","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"msg_c3","type":"message","role":"assistant","content":[{"type":"output_text","text":"The clip shows a sunrise with piano music."}]}],"usage":{"input_tokens":1500,"output_tokens":30}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
				}, nil
			}
		},
	}

	h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accNoAudio, accWithAudio}, upstream, nil, func(cfg *config.Config) {
		cfg.Gateway.VideoBridgeEnabled = true
		cfg.Gateway.VideoBridgeMode = "auto"
	})

	// Mark #34939 as AudioVideo unsupported (matching production G#109), but leave
	// VideoReadClient cold on Turn 1 to prove dynamic fallback activation works!
	audioErr := []byte(`{"error":{"code":"codex_unsupported_capability","message":"Audio input is not supported"}}`)
	audioCtx := service.WithOpenAISIWCRequiredCapabilityMask(context.Background(), service.OpenAISIWCCapabilityAudioVideo)
	h.gatewayService.RecordOpenAISIWCUnsupportedCapability(audioCtx, &accNoAudio, http.StatusBadRequest, audioErr)

	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)

	// Turn 1: cold cache -> upstream rejects native video_read -> dynamic fallback activates -> returns official video_metadata_call!
	req1 := []byte(`{
		"model":"gpt-6.3-astra",
		"stream":false,
		"tools":[{"type":"video_read","execution":"client"},{"type":"function","name":"save_note","parameters":{"type":"object"}}],
		"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Describe the clip"},{"type":"input_video_reference","execution":"client","video_id":"doro_clip"}]}]
	}`)
	c1, rec1 := newFilesGinContext(http.MethodPost, "/v1/responses", req1, "application/json", userKey, nil)
	h.Responses(c1)
	require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
	require.NotContains(t, rec1.Body.String(), "__sub2_")
	require.Equal(t, "video_metadata_call", gjson.GetBytes(rec1.Body.Bytes(), "output.0.type").String())
	require.Equal(t, "client", gjson.GetBytes(rec1.Body.Bytes(), "output.0.execution").String())
	require.Equal(t, "doro_clip", gjson.GetBytes(rec1.Body.Bytes(), "output.0.video_id").String())
	require.Equal(t, "call_m1", gjson.GetBytes(rec1.Body.Bytes(), "output.0.call_id").String())

	// Turn 2: now both accounts are freshly marked VideoReadClient unsupported -> preemptive 0-RTT activation!
	// Streaming SSE returns official video_read_call.
	req2 := []byte(`{
		"model":"gpt-6.3-astra",
		"stream":true,
		"tools":[{"type":"video_read","execution":"client"}],
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"doro_clip"}]},
			{"type":"video_metadata_call","id":"vmc_meta","call_id":"call_m1","execution":"client","video_id":"doro_clip"},
			{"type":"video_metadata_call_output","call_id":"call_m1","execution":"client","output":{"width":1280,"height":720,"duration_seconds":30,"source_fps":30,"has_audio":true}}
		]
	}`)
	c2, rec2 := newFilesGinContext(http.MethodPost, "/v1/responses", req2, "application/json", userKey, nil)
	h.Responses(c2)
	require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())
	require.NotContains(t, rec2.Body.String(), "__sub2_")
	require.Contains(t, rec2.Body.String(), `"type":"video_read_call"`)
	require.Contains(t, rec2.Body.String(), `"start_seconds":0`)
	require.Contains(t, rec2.Body.String(), `"end_seconds":10`)

	// Turn 3: client returns frames + MP3 audio -> SIWC adds AudioVideo -> routes straight to #30772 + sets MediaInputTokenFloor!
	tinyPNG := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	tinyMP3 := base64.StdEncoding.EncodeToString([]byte("ID3fake-client-mp3-audio-payload"))
	req3 := []byte(`{
		"model":"gpt-6.3-astra",
		"stream":false,
		"tools":[{"type":"video_read","execution":"client"}],
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"doro_clip"}]},
			{"type":"video_metadata_call","id":"vmc_meta","call_id":"call_m1","execution":"client","video_id":"doro_clip"},
			{"type":"video_metadata_call_output","call_id":"call_m1","execution":"client","output":{"width":1280,"height":720,"duration_seconds":30,"source_fps":30,"has_audio":true}},
			{"type":"video_read_call","id":"vrc_read","call_id":"call_r1","execution":"client","video_id":"doro_clip","start_seconds":0,"end_seconds":10,"modalities":["frames","audio"],"frames":{"fps":1}},
			{"type":"video_read_call_output","call_id":"call_r1","execution":"client","status":"completed","output":{
				"frames":[{"timestamp_seconds":1,"image_url":"data:image/png;base64,` + tinyPNG + `"}],
				"audio":{"audio_url":"data:audio/mpeg;base64,` + tinyMP3 + `","duration_seconds":10}
			}}
		]
	}`)
	c3, rec3 := newFilesGinContext(http.MethodPost, "/v1/responses", req3, "application/json", userKey, nil)
	h.Responses(c3)
	require.Equal(t, http.StatusOK, rec3.Code, rec3.Body.String())
	require.Contains(t, rec3.Body.String(), "sunrise with piano music")
	expectedFloor := 1*service.OpenAIVideoBridgeTokensPerFrame + 10*service.OpenAIVideoBridgeAudioTokensPerSecond
	require.Equal(t, expectedFloor, service.MediaInputTokenFloorFromContext(c3.Request.Context()))
	require.NotZero(t, service.OpenAISIWCRequiredCapabilitiesFromContext(c3.Request.Context())&service.OpenAISIWCCapabilityAudioVideo)
	require.Zero(t, service.OpenAISIWCRequiredCapabilitiesFromContext(c3.Request.Context())&service.OpenAISIWCCapabilityVideoReadClient)
}

func TestOpenAIResponsesVideoAuditRegressionsM2AndM3(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 409

	// M3: L2-Agentic silent long video injects OpenAISIWCCapabilityMultimodal up front,
	// skipping a higher-priority multimodal_mode:force_off text-only account.
	t.Run("M3_agentic_long_video_skips_text_only_multimodal_force_off_account", func(t *testing.T) {
		accTextOnly := makeOpenAIFilesTestAccount(401, service.AccountTypeAPIKey, groupID, 1, "https://textonly.example")
		accTextOnly.Extra[service.OpenAIMultimodalModeExtraKey] = service.OpenAIMultimodalModeForceOff
		accVision := makeOpenAIFilesTestAccount(402, service.AccountTypeAPIKey, groupID, 2, "https://vision.example")

		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.Equal(t, int64(402), call.AccountID, "L2-Agentic must skip multimodal force_off account #401")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"resp_m3","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Vision account served"}]}],"usage":{"input_tokens":100,"output_tokens":10}}`))),
				}, nil
			},
		}
		store := &handlerTestStageStore{}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accTextOnly, accVision}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "auto"
		})
		h.gatewayService.SetVideoStageStore(store)
		h.gatewayService.SetVideoBridgeExpander(newHandlerLocalFFmpegExpander(t, store, 240, false))

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-40200000111122223333444455556666"
		saveStagedVideoForTest(t, h, store, userKey, stagedID, makeHandlerValidTestMP4())

		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"describe"},{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotZero(t, service.OpenAISIWCRequiredCapabilitiesFromContext(c.Request.Context())&service.OpenAISIWCCapabilityMultimodal)
	})

	// M2: Cold-start streaming execution:"client" fallback still activates when SSE
	// keepalive comments were already written before semantic bytes.
	t.Run("M2_streaming_cold_start_fallback_succeeds_after_sse_keepalive_comment", func(t *testing.T) {
		acc := makeOpenAIFilesTestAccount(501, service.AccountTypeAPIKey, groupID, 1, "https://acc501.example")
		keepaliveFired := make(chan struct{})
		var fireOnce sync.Once
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if strings.Contains(string(call.Body), `"type":"video_read"`) {
					// Synchronize deterministically on the first keepalive write before returning 400.
					select {
					case <-keepaliveFired:
					case <-time.After(2 * time.Second):
						t.Errorf("timed out waiting for SSE keepalive comment")
					}
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"type":"invalid_request_error","message":"Unsupported tool type: video_read"}}`))),
					}, nil
				}
				sse := "event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_m2\",\"status\":\"in_progress\"}}\n\n" +
					"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"sequence_number\":1,\"output_index\":0,\"item\":{\"id\":\"fc_m2\",\"type\":\"function_call\",\"call_id\":\"call_m2\",\"name\":\"__sub2_video_metadata\",\"arguments\":\"{\\\"video_id\\\":\\\"clip_m2\\\"}\"}}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":2,\"response\":{\"id\":\"resp_m2\",\"status\":\"completed\",\"output\":[{\"id\":\"fc_m2\",\"type\":\"function_call\",\"call_id\":\"call_m2\",\"name\":\"__sub2_video_metadata\",\"arguments\":\"{\\\"video_id\\\":\\\"clip_m2\\\"}\"}],\"usage\":{\"input_tokens\":50,\"output_tokens\":10}}}\n\n" +
					"data: [DONE]\n\n"
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sse)),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "auto"
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		reqBody := []byte(`{"model":"gpt-6.3-astra","stream":true,"tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip_m2"}]}]}`)
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		c.Writer = &keepaliveSignalGinWriter{
			ResponseWriter: c.Writer,
			onWrite: func(p []byte) {
				if bytes.Contains(p, []byte(": keepalive")) {
					fireOnce.Do(func() { close(keepaliveFired) })
				}
			},
		}
		// Arm a 5ms keepalive comment heartbeat so c.Writer.Written() becomes true
		// with zero semantic bytes BEFORE the first 400 returns.
		stopKA := service.StartStreamSSEKeepalive(c, service.StreamSSEKeepaliveOptions{
			Interval:     5 * time.Millisecond,
			InitialDelay: 5 * time.Millisecond,
			Payload:      service.SSEKeepalivePayloadComment,
		})
		defer stopKA()

		h.Responses(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), ": keepalive")
		require.Contains(t, rec.Body.String(), `"type":"video_metadata_call"`)
		require.NotContains(t, rec.Body.String(), "__sub2_")
	})
}

type keepaliveSignalGinWriter struct {
	gin.ResponseWriter
	onWrite func([]byte)
}

func (w *keepaliveSignalGinWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if w.onWrite != nil && n > 0 {
		w.onWrite(p[:n])
	}
	return n, err
}

// TestOpenAIResponsesClientVideoReadFailoverAndStickyAvoidanceTicket570 reproduces
// Ticket #570 end-to-end: two equal-priority active accounts in the same group
// where Account A supports native client video_read (even if A previously
// rejected raw input_audio) and Account B rejects video_read with HTTP 400
// unsupported_tool_type (relay-wrapped, generic code, or passthrough) or returns
// a plain-text HTTP 200 without any video tool call.
func TestOpenAIResponsesClientVideoReadFailoverAndStickyAvoidanceTicket570(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 570

	t.Run("failover_from_B_to_A_and_14_subsequent_turns_avoid_B", func(t *testing.T) {
		now := time.Now()
		older := now.Add(-15 * time.Minute)
		accA := makeOpenAIFilesTestAccount(5701, service.AccountTypeAPIKey, groupID, 10, "https://acc-a.example")
		accA.LastUsedAt = &now // fresher than B so LRU prefers B first before capability learning
		accB := makeOpenAIFilesTestAccount(5702, service.AccountTypeAPIKey, groupID, 10, "https://acc-b.example")
		accB.LastUsedAt = &older
		accB.Extra["openai_passthrough"] = true

		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if call.AccountID == accB.ID {
					// Relay-wrapped unsupported_tool_type 400 that previously bypassed the narrow classifier.
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"type":"upstream_error","code":"unsupported_tool_type","message":"Tool type 'video_read' is not supported"}}`))),
					}, nil
				}
				// Account A returns official video_metadata_call on Round 1, video_read_call on Round 2.
				if strings.Contains(string(call.Body), `"video_metadata_call_output"`) {
					resp := `{"id":"resp_a_r2","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"vrc_a1","type":"video_read_call","call_id":"call_r1","execution":"client","video_id":"clip_570","start_seconds":0,"end_seconds":2,"modalities":["frames"],"frames":{"fps":1}}],"usage":{"input_tokens":120,"output_tokens":20}}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
					}, nil
				}
				resp := `{"id":"resp_a_r1","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"vmc_a1","type":"video_metadata_call","call_id":"call_m1","execution":"client","video_id":"clip_570"}],"usage":{"input_tokens":80,"output_tokens":15}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
				}, nil
			},
		}

		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accA, accB}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "auto"
		})
		// Account A also rejected raw input_audio earlier — must NOT veto Round 1 client video_read!
		audioErr := []byte(`{"error":{"type":"invalid_request_error","message":"Audio input is not supported by this model."}}`)
		audioCtx := service.WithOpenAISIWCRequiredCapabilityMask(context.Background(), service.OpenAISIWCCapabilityAudioVideo)
		h.gatewayService.RecordOpenAISIWCUnsupportedCapability(audioCtx, &accA, http.StatusBadRequest, audioErr)

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		round1Body := func(cacheKey string) []byte {
			if cacheKey != "" {
				return []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"prompt_cache_key":%q,"tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_text","text":"inspect"},{"type":"input_video_reference","execution":"client","video_id":"clip_570"}]}]}`, cacheKey))
			}
			return []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_text","text":"inspect"},{"type":"input_video_reference","execution":"client","video_id":"clip_570"}]}]}`)
		}

		// Cold request: LRU picks B -> B returns 400 unsupported_tool_type -> immediately fails over to A -> HTTP 200!
		c0, rec0 := newFilesGinContext(http.MethodPost, "/v1/responses", round1Body("sess-cold"), "application/json", userKey, nil)
		h.Responses(c0)
		require.Equal(t, http.StatusOK, rec0.Code, rec0.Body.String())
		require.Equal(t, "video_metadata_call", gjson.GetBytes(rec0.Body.Bytes(), "output.0.type").String())
		coldCalls := upstream.snapshot()
		require.Len(t, coldCalls, 2)
		require.Equal(t, accB.ID, coldCalls[0].AccountID)
		require.Equal(t, accA.ID, coldCalls[1].AccountID)

		// Next 14 requests (5 with cache key + 6 without cache key + 3 concurrent) must ALL hit A with 0 hits on B!
		for i := range 5 {
			c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", round1Body(fmt.Sprintf("cache-key-%d", i)), "application/json", userKey, nil)
			h.Responses(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, "video_metadata_call", gjson.GetBytes(rec.Body.Bytes(), "output.0.type").String())
		}
		for range 6 {
			c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", round1Body(""), "application/json", userKey, nil)
			h.Responses(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, "video_metadata_call", gjson.GetBytes(rec.Body.Bytes(), "output.0.type").String())
		}
		var wg sync.WaitGroup
		for i := range 3 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", round1Body(fmt.Sprintf("conc-%d", idx)), "application/json", userKey, nil)
				h.Responses(c)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			}(i)
		}
		wg.Wait()

		// Round-2 continuation without repeating tools[] must also route straight to A with 0 hits on B.
		round2NoTools := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"video_metadata_call","id":"vmc_a1","call_id":"call_m1","execution":"client","video_id":"clip_570"},{"type":"video_metadata_call_output","call_id":"call_m1","execution":"client","output":{"width":1280,"height":720,"duration_seconds":10,"source_fps":30,"has_audio":false}}]}`)
		cR2, recR2 := newFilesGinContext(http.MethodPost, "/v1/responses", round2NoTools, "application/json", userKey, nil)
		h.Responses(cR2)
		require.Equal(t, http.StatusOK, recR2.Code, recR2.Body.String())
		require.Equal(t, "video_read_call", gjson.GetBytes(recR2.Body.Bytes(), "output.0.type").String())

		allCalls := upstream.snapshot()
		bHits := 0
		aHits := 0
		for _, call := range allCalls {
			if call.AccountID == accB.ID {
				bHits++
			} else if call.AccountID == accA.ID {
				aHits++
			}
		}
		require.Equal(t, 1, bHits, "Account B must only be probed once on cold start")
		require.Equal(t, 16, aHits, "All 16 successful turns (cold failover + 14 round1 + 1 round2) must land on Account A")
	})

	t.Run("plain_text_http_200_does_not_clear_learned_video_read_client_veto", func(t *testing.T) {
		future := time.Now().Add(5 * time.Minute)
		accB := makeOpenAIFilesTestAccount(5711, service.AccountTypeAPIKey, groupID, 1, "https://acc-b-plain.example")
		accA := makeOpenAIFilesTestAccount(5712, service.AccountTypeAPIKey, groupID, 20, "https://acc-a-ok.example")
		accA.RateLimitResetAt = &future

		var emitRealVideoCall bool
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if call.AccountID == accB.ID && !emitRealVideoCall {
					resp := `{"id":"resp_plain","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Plain text without video call"}]}],"usage":{"input_tokens":50,"output_tokens":10}}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
					}, nil
				}
				resp := `{"id":"resp_video_ok","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"vmc_ok","type":"video_metadata_call","call_id":"call_m1","execution":"client","video_id":"clip_plain"}],"usage":{"input_tokens":50,"output_tokens":15}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
				}, nil
			},
		}
		h, repo, _ := newOpenAIFilesTestHandler(t, []service.Account{accB, accA}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = false
		})
		videoClientCtx := service.WithOpenAISIWCRequiredCapabilityMask(context.Background(), service.OpenAISIWCCapabilityVideoReadClient)
		h.gatewayService.RecordOpenAISIWCUnsupportedCapability(videoClientCtx, &accB, http.StatusBadRequest, []byte(`{"error":{"type":"upstream_error","code":"unsupported_tool_type","message":"Unsupported tool type: video_read"}}`))

		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		reqBody := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_text","text":"describe"},{"type":"input_video_reference","execution":"client","video_id":"clip_plain"}]}]}`)

		// Request 1: accA is transiently rate-limited -> scheduler fails open onto accB,
		// which returns HTTP 200 plain text (no video_metadata_call).
		c1, rec1 := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c1)
		require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
		require.Equal(t, accB.ID, upstream.snapshot()[0].AccountID)

		// Now accA recovers: because accB's plain-text HTTP 200 MUST NOT clear its
		// VideoReadClient veto, Request 2 MUST route to lower-priority accA (not prio-1 accB).
		repo.accounts[1].RateLimitResetAt = nil
		c2, rec2 := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c2)
		require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())
		require.Equal(t, accA.ID, upstream.snapshot()[1].AccountID, "plain-text HTTP 200 on B must NOT clear VideoReadClient veto")

		// Conversely, when accB genuinely returns a video_metadata_call on fail-open,
		// ObservedVideoReadToolCall heals VideoReadClient and subsequent traffic uses prio-1 accB.
		repo.accounts[1].RateLimitResetAt = &future
		emitRealVideoCall = true
		c3, rec3 := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c3)
		require.Equal(t, http.StatusOK, rec3.Code, rec3.Body.String())
		require.Equal(t, accB.ID, upstream.snapshot()[2].AccountID)

		repo.accounts[1].RateLimitResetAt = nil
		c4, rec4 := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c4)
		require.Equal(t, http.StatusOK, rec4.Code, rec4.Body.String())
		require.Equal(t, accB.ID, upstream.snapshot()[3].AccountID, "real video_metadata_call on B must heal VideoReadClient veto")
	})

	t.Run("all_accounts_reject_relay_wrapped_400_activates_client_video_bridge_and_unrelated_tool_stays_400", func(t *testing.T) {
		acc1 := makeOpenAIFilesTestAccount(5721, service.AccountTypeAPIKey, groupID, 1, "https://acc5721.example")
		acc2 := makeOpenAIFilesTestAccount(5722, service.AccountTypeAPIKey, groupID, 2, "https://acc5722.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if strings.Contains(string(call.Body), `"type":"clock"`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"type":"invalid_request_error","code":"unsupported_tool_type","message":"Unsupported tool type: clock"}}`))),
					}, nil
				}
				if strings.Contains(string(call.Body), `"type":"video_read"`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"type":"upstream_error","code":"unsupported_tool_type","message":"Unsupported tool type"}}`))),
					}, nil
				}
				resp := `{"id":"resp_br","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"fc_m1","type":"function_call","call_id":"call_m1","name":"__sub2_video_metadata","arguments":"{\"video_id\":\"clip_br\"}"}],"usage":{"input_tokens":80,"output_tokens":15}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(resp))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc1, acc2}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeMode = "auto"
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)

		// 1. Generic unsupported_tool_type on video_read-only request fails over across both accounts and activates ClientVideoBridge!
		videoReq := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_text","text":"describe"},{"type":"input_video_reference","execution":"client","video_id":"clip_br"}]}]}`)
		c1, rec1 := newFilesGinContext(http.MethodPost, "/v1/responses", videoReq, "application/json", userKey, nil)
		h.Responses(c1)
		require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
		require.Equal(t, "video_metadata_call", gjson.GetBytes(rec1.Body.Bytes(), "output.0.type").String())
		require.NotContains(t, rec1.Body.String(), "__sub2_")

		// 2. Unrelated "Unsupported tool type: clock" returns HTTP 400 directly after 1 attempt (no failover, no bridge).
		beforeClock := len(upstream.snapshot())
		clockReq := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"clock"}],"input":"what time is it?"}`)
		c2, rec2 := newFilesGinContext(http.MethodPost, "/v1/responses", clockReq, "application/json", userKey, nil)
		h.Responses(c2)
		require.Equal(t, http.StatusBadRequest, rec2.Code, rec2.Body.String())
		require.Equal(t, beforeClock+1, len(upstream.snapshot()), "unrelated tool error must not fail over across accounts")
	})
}
