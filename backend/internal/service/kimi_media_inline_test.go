package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// Minimal structurally valid video container fixtures for magic-byte validation tests.
var (
	sampleMP4Bytes = func() []byte {
		// 24-byte ftyp box (isom + mp41) followed by 8-byte empty mdat box.
		buf := make([]byte, 32)
		binary.BigEndian.PutUint32(buf[0:4], 24)
		copy(buf[4:8], "ftyp")
		copy(buf[8:12], "isom")
		binary.BigEndian.PutUint32(buf[12:16], 0x200)
		copy(buf[16:20], "isom")
		copy(buf[20:24], "mp41")
		binary.BigEndian.PutUint32(buf[24:28], 8)
		copy(buf[28:32], "mdat")
		return buf
	}()

	sampleMOVBytes = func() []byte {
		buf := make([]byte, 20)
		binary.BigEndian.PutUint32(buf[0:4], 20)
		copy(buf[4:8], "ftyp")
		copy(buf[8:12], "qt  ")
		binary.BigEndian.PutUint32(buf[12:16], 0)
		copy(buf[16:20], "qt  ")
		return buf
	}()

	sampleMP4Extended64Bytes = func() []byte {
		buf := make([]byte, 32)
		binary.BigEndian.PutUint32(buf[0:4], 1) // 64-bit extended box size
		copy(buf[4:8], "ftyp")
		binary.BigEndian.PutUint64(buf[8:16], 32)
		copy(buf[16:20], "mp42")
		binary.BigEndian.PutUint32(buf[20:24], 0)
		copy(buf[24:28], "isom")
		copy(buf[28:32], "mp42")
		return buf
	}()

	sampleWebMBytes = func() []byte {
		// EBML header (0x1A45DFA3), size=12 (0x8C), EBMLVersion=1 (0x4286 0x81 0x01), DocType="webm" (0x4282 0x84 "webm")
		payload := []byte{
			0x42, 0x86, 0x81, 0x01,
			0x42, 0x82, 0x84, 'w', 'e', 'b', 'm',
		}
		header := []byte{0x1a, 0x45, 0xdf, 0xa3, byte(0x80 | len(payload))}
		return append(header, payload...)
	}()

	sampleMKVBytes = func() []byte {
		payload := []byte{
			0x42, 0x86, 0x81, 0x01,
			0x42, 0x82, 0x88, 'm', 'a', 't', 'r', 'o', 's', 'k', 'a',
		}
		header := []byte{0x1a, 0x45, 0xdf, 0xa3, byte(0x80 | len(payload))}
		return append(header, payload...)
	}()

	sampleAVIBytes = func() []byte {
		buf := make([]byte, 16)
		copy(buf[0:4], "RIFF")
		binary.LittleEndian.PutUint32(buf[4:8], 8)
		copy(buf[8:12], "AVI ")
		copy(buf[12:16], "LIST")
		return buf
	}()

	sampleOGGBytes = func() []byte {
		buf := make([]byte, 32)
		copy(buf[0:4], "OggS")
		buf[4] = 0x00 // version 0
		buf[5] = 0x02 // BOS
		buf[26] = 1   // 1 page segment
		buf[27] = 4   // 4 bytes in segment
		return buf
	}()

	sampleFLVBytes = func() []byte {
		buf := make([]byte, 13)
		copy(buf[0:3], "FLV")
		buf[3] = 0x01 // version 1
		buf[4] = 0x05 // video + audio
		binary.BigEndian.PutUint32(buf[5:9], 9)
		return buf
	}()
)

func withKimiMediaTestFetcher(ctx context.Context, fetcher *kimiMediaFetcher) context.Context {
	return context.WithValue(ctx, kimiMediaFetcherContextKey{}, fetcher)
}

func newKimiMediaTestFetcher(client *http.Client) *kimiMediaFetcher {
	f := newKimiMediaFetcher(client, true)
	return f
}

type kimiMediaMockUpstream struct {
	lastReq  *http.Request
	lastBody []byte
	calls    int
	respBody string
}

func (m *kimiMediaMockUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	m.calls++
	m.lastReq = req
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		m.lastBody = b
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(m.respBody)),
	}, nil
}

func (m *kimiMediaMockUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return m.Do(req, proxyURL, accountID, concurrency)
}

func TestKimiMediaScope(t *testing.T) {
	t.Parallel()

	kimiAcc := &Account{Platform: PlatformKimi}
	anthropicAcc := &Account{Platform: PlatformAnthropic}
	openAIAcc := &Account{Platform: PlatformOpenAI}

	require.True(t, shouldInlineKimiMediaURLs(kimiAcc, "custom-alias"))
	require.True(t, shouldInlineKimiMediaURLs(anthropicAcc, "moonshotai/Kimi-K2.5"))
	require.True(t, shouldInlineKimiMediaURLs(anthropicAcc, "moonshot/kimi-k3.1-pro"))
	require.True(t, shouldInlineKimiMediaURLs(openAIAcc, "kimi-k3.1-pro"))
	require.True(t, shouldInlineKimiMediaURLs(openAIAcc, "[量]kimi-k2.6"))
	require.True(t, shouldInlineKimiMediaURLs(openAIAcc, "k3.1-pro-highspeed"))
	require.True(t, shouldInlineKimiMediaURLs(openAIAcc, "moonshot-v1-128k"))

	require.False(t, shouldInlineKimiMediaURLs(openAIAcc, "gpt-5.2"))
	require.False(t, shouldInlineKimiMediaURLs(anthropicAcc, "claude-sonnet-4-5"))
	require.False(t, shouldInlineKimiMediaURLs(&Account{Platform: PlatformDeepseek}, "deepseek-reasoner"))
	require.False(t, shouldInlineKimiMediaURLs(&Account{Platform: PlatformZhipu}, "glm-5"))
	require.False(t, shouldInlineKimiMediaURLs(nil, "gemini-2.5-pro"))
}

func TestKimiMediaFastSkip(t *testing.T) {
	t.Parallel()

	// Plain text with URL inside prose fast-skips across all endpoints.
	plainChat := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":"Check https://example.test/page"}]}`)
	require.False(t, kimiMediaBodyMayNeedProcessing(plainChat, kimiMediaEndpointChatCompletions))
	plainResp := []byte(`{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Check https://example.test/page"}]}]}`)
	require.False(t, kimiMediaBodyMayNeedProcessing(plainResp, kimiMediaEndpointResponses))

	// Messages base64-only image (has "source" without "url") fast-skips in zero allocs.
	b64PNG := base64.StdEncoding.EncodeToString(pngBytes)
	msgB64 := []byte(`{"model":"kimi-k3.1-pro","max_tokens":64,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + b64PNG + `"}}]}]}`)
	require.False(t, kimiMediaBodyMayNeedProcessing(msgB64, kimiMediaEndpointMessages))

	// Chat / Responses bodies carrying media keys enter classifyKimiMediaURI so
	// unenumerated schemes cannot bypass validation, while valid data URIs pass
	// through untouched with zero HTTP calls.
	called := false
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("must not fetch for base64 or non-kimi")
	})}
	ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(client))

	chatB64 := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64PNG + `"}}]}]}`)
	require.True(t, kimiMediaBodyMayNeedProcessing(chatB64, kimiMediaEndpointChatCompletions))
	outChatB64, changedChatB64, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", chatB64, kimiMediaEndpointChatCompletions, nil)
	require.NoError(t, err)
	require.False(t, changedChatB64)
	require.Equal(t, chatB64, outChatB64)
	require.False(t, called)

	respB64Str := []byte(`{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,` + b64PNG + `"}]}]}`)
	require.True(t, kimiMediaBodyMayNeedProcessing(respB64Str, kimiMediaEndpointResponses))
	outRespB64, changedRespB64, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", respB64Str, kimiMediaEndpointResponses, nil)
	require.NoError(t, err)
	require.False(t, changedRespB64)
	require.Equal(t, respB64Str, outRespB64)
	require.False(t, called)

	// Responses object-shaped image_url MUST NOT fast-skip (needs object->string normalization).
	respB64Obj := []byte(`{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":{"url":"data:image/png;base64,` + b64PNG + `"}}]}]}`)
	require.True(t, kimiMediaBodyMayNeedProcessing(respB64Obj, kimiMediaEndpointResponses))

	// Responses video_url/input_video MUST NOT fast-skip (needs actionable 400).
	respVideo := []byte(`{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"video_url","video_url":{"url":"data:video/mp4;base64,AAAA"}}]}]}`)
	require.True(t, kimiMediaBodyMayNeedProcessing(respVideo, kimiMediaEndpointResponses))

	// Unicode-escaped key/scheme MUST NOT fast-skip.
	unicodeEsc := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"\u0068ttps://example.test/a.png"}}]}]}`)
	require.True(t, kimiMediaBodyMayNeedProcessing(unicodeEsc, kimiMediaEndpointChatCompletions))

	// Non-Kimi accounts return exact original slice untouched even with HTTP URLs.
	chatHTTP := []byte(`{"model":"gpt-5.2","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.test/a.png"}}]}]}`)
	out, changed, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformOpenAI}, "gpt-5.2", chatHTTP, kimiMediaEndpointChatCompletions, nil)
	require.NoError(t, err)
	require.False(t, changed)
	require.False(t, called)
	require.Equal(t, chatHTTP, out)
}

func TestKimiMediaInline_ChatCompletions(t *testing.T) {
	t.Parallel()

	var seenPathQuery string
	var seenUA string
	var seenAuth string
	var seenCookie string
	var fetches atomic.Int32

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		seenUA = r.Header.Get("User-Agent")
		seenAuth = r.Header.Get("Authorization")
		seenCookie = r.Header.Get("Cookie")
		switch {
		case strings.HasPrefix(r.URL.Path, "/download/"):
			seenPathQuery = r.RequestURI
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(pngBytes)
		case r.URL.Path == "/photo.jpg":
			_, _ = w.Write(jpegBytes)
		case r.URL.Path == "/clip.mp4":
			_, _ = w.Write(sampleMP4Bytes)
		case r.URL.Path == "/clip.webm":
			_, _ = w.Write(sampleWebMBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mediaServer.Close()

	// Signed URL with trailing slash and percent-encoded query must be preserved byte-for-byte.
	signedURL := mediaServer.URL + "/download/?a=1&sig=ab%2Fcd%3D&b=2"
	origBody := []byte(`{
		"model": "kimi-k3.1-pro",
		"temperature": 0.6,
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "analyze media"},
					{"type": "image_url", "image_url": {"url": "` + signedURL + `", "detail": "high"}},
					{"type": "image_url", "image_url": "` + mediaServer.URL + `/photo.jpg"},
					{"type": "image_url", "image_url": {"url": "ms://file-abc-123"}},
					{"type": "image_url", "image_url": {"url": "data:image/gif;base64,` + base64.StdEncoding.EncodeToString(gifBytes) + `"}},
					{"type": "video_url", "video_url": {"url": "` + mediaServer.URL + `/clip.mp4"}},
					{"type": "video_url", "video_url": "` + mediaServer.URL + `/clip.webm"}
				]
			}
		]
	}`)
	origSnapshot := append([]byte(nil), origBody...)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.Header.Set("Authorization", "Bearer test-token-local")
	c.Request.Header.Set("Cookie", "session=must-not-leak")

	// Prime BodyTop slot on original body to confirm EvictStaleBodyTopSlots clears it.
	_ = RequestBodyTop(c, origBody).Get("model")

	ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))
	out, changed, err := inlineKimiMediaURLsForRequest(ctx, c, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", origBody, kimiMediaEndpointChatCompletions, nil)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, origSnapshot, origBody, "caller body slice must never be mutated in-place")
	require.Equal(t, int32(4), fetches.Load())

	require.Equal(t, "/download/?a=1&sig=ab%2Fcd%3D&b=2", seenPathQuery, "signed URL path/trailing slash/query must be preserved verbatim")
	require.Equal(t, kimiMediaUserAgent, seenUA)
	require.Empty(t, seenAuth, "client Authorization must never leak to media host")
	require.Empty(t, seenCookie, "client Cookie must never leak to media host")

	require.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(pngBytes), gjson.GetBytes(out, "messages.0.content.1.image_url.url").String())
	require.Equal(t, "high", gjson.GetBytes(out, "messages.0.content.1.image_url.detail").String())
	require.Equal(t, "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(jpegBytes), gjson.GetBytes(out, "messages.0.content.2.image_url").String())
	require.Equal(t, "ms://file-abc-123", gjson.GetBytes(out, "messages.0.content.3.image_url.url").String())
	require.Equal(t, "data:image/gif;base64,"+base64.StdEncoding.EncodeToString(gifBytes), gjson.GetBytes(out, "messages.0.content.4.image_url.url").String())
	require.Equal(t, "data:video/mp4;base64,"+base64.StdEncoding.EncodeToString(sampleMP4Bytes), gjson.GetBytes(out, "messages.0.content.5.video_url.url").String())
	require.Equal(t, "data:video/webm;base64,"+base64.StdEncoding.EncodeToString(sampleWebMBytes), gjson.GetBytes(out, "messages.0.content.6.video_url").String())
	require.Equal(t, int64(1024), gjson.GetBytes(out, "max_tokens").Int())
}

func TestKimiMediaInline_Responses(t *testing.T) {
	t.Parallel()

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.png":
			_, _ = w.Write(pngBytes)
		case "/b.webp":
			_, _ = w.Write(webpBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mediaServer.Close()

	ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))

	t.Run("inlines http urls and normalizes object image_url to string", func(t *testing.T) {
		b64GIF := "data:image/gif;base64," + base64.StdEncoding.EncodeToString(gifBytes)
		body := []byte(`{
			"model": "kimi-k3.1-pro",
			"input": [
				{
					"type": "message",
					"role": "user",
					"content": [
						{"type": "input_text", "text": "describe"},
						{"type": "input_image", "image_url": "` + mediaServer.URL + `/a.png"},
						{"type": "input_image", "image_url": {"url": "` + mediaServer.URL + `/b.webp"}},
						{"type": "input_image", "image_url": {"url": "` + b64GIF + `"}}
					]
				},
				{
					"type": "function_call_output",
					"call_id": "call_1",
					"output": [
						{"type": "input_image", "image_url": {"url": "` + mediaServer.URL + `/a.png"}}
					]
				}
			]
		}`)

		out, changed, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", body, kimiMediaEndpointResponses, nil)
		require.NoError(t, err)
		require.True(t, changed)

		require.Equal(t, gjson.String, gjson.GetBytes(out, "input.0.content.1.image_url").Type)
		require.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(pngBytes), gjson.GetBytes(out, "input.0.content.1.image_url").String())
		require.Equal(t, gjson.String, gjson.GetBytes(out, "input.0.content.2.image_url").Type)
		require.Equal(t, "data:image/webp;base64,"+base64.StdEncoding.EncodeToString(webpBytes), gjson.GetBytes(out, "input.0.content.2.image_url").String())
		require.Equal(t, gjson.String, gjson.GetBytes(out, "input.0.content.3.image_url").Type)
		require.Equal(t, b64GIF, gjson.GetBytes(out, "input.0.content.3.image_url").String())
		require.Equal(t, gjson.String, gjson.GetBytes(out, "input.1.output.0.image_url").Type)
		require.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(pngBytes), gjson.GetBytes(out, "input.1.output.0.image_url").String())
	})

	t.Run("rejects video_url and input_video with actionable 400", func(t *testing.T) {
		for _, partJSON := range []string{
			`{"type":"video_url","video_url":{"url":"data:video/mp4;base64,AAAA"}}`,
			`{"type":"input_video","video_url":"https://example.test/clip.mp4"}`,
		} {
			body := []byte(`{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[` + partJSON + `]}]}`)
			_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", body, kimiMediaEndpointResponses, nil)
			require.Error(t, err)
			require.Contains(t, err.Error(), "/v1/chat/completions")
			require.Contains(t, err.Error(), "/v1/messages")

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			writeKimiMediaValidationError(c, kimiMediaEndpointResponses, err)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
			require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "/v1/chat/completions")
			require.True(t, IsResponseCommitted(c))
		}
	})
}

func TestKimiMediaInline_Messages(t *testing.T) {
	t.Parallel()

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img.webp":
			_, _ = w.Write(webpBytes)
		case "/vid.mov":
			_, _ = w.Write(sampleMOVBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mediaServer.Close()

	body := []byte(`{
		"model": "kimi-k3.1-pro",
		"max_tokens": 256,
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "check both"},
					{"type": "image", "source": {"type": "url", "url": "` + mediaServer.URL + `/img.webp"}},
					{"type": "video", "source": {"type": "url", "url": "` + mediaServer.URL + `/vid.mov"}},
					{
						"type": "tool_result",
						"tool_use_id": "toolu_1",
						"content": [
							{"type": "image", "source": {"type": "url", "url": "` + mediaServer.URL + `/img.webp"}},
							{"type": "video", "source": {"type": "url", "url": "` + mediaServer.URL + `/vid.mov"}}
						]
					}
				]
			}
		]
	}`)

	ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))
	out, changed, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", body, kimiMediaEndpointMessages, nil)
	require.NoError(t, err)
	require.True(t, changed)

	require.Equal(t, "base64", gjson.GetBytes(out, "messages.0.content.1.source.type").String())
	require.Equal(t, "image/webp", gjson.GetBytes(out, "messages.0.content.1.source.media_type").String())
	require.Equal(t, base64.StdEncoding.EncodeToString(webpBytes), gjson.GetBytes(out, "messages.0.content.1.source.data").String())
	require.False(t, gjson.GetBytes(out, "messages.0.content.1.source.url").Exists())

	require.Equal(t, "base64", gjson.GetBytes(out, "messages.0.content.2.source.type").String())
	require.Equal(t, "video/quicktime", gjson.GetBytes(out, "messages.0.content.2.source.media_type").String())
	require.Equal(t, base64.StdEncoding.EncodeToString(sampleMOVBytes), gjson.GetBytes(out, "messages.0.content.2.source.data").String())
	require.False(t, gjson.GetBytes(out, "messages.0.content.2.source.url").Exists())

	require.Equal(t, "base64", gjson.GetBytes(out, "messages.0.content.3.content.0.source.type").String())
	require.Equal(t, "image/webp", gjson.GetBytes(out, "messages.0.content.3.content.0.source.media_type").String())
	require.Equal(t, "base64", gjson.GetBytes(out, "messages.0.content.3.content.1.source.type").String())
	require.Equal(t, "video/quicktime", gjson.GetBytes(out, "messages.0.content.3.content.1.source.media_type").String())

	// Verify Anthropic error envelope formatting.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writeKimiMediaValidationError(c, kimiMediaEndpointMessages, &kimiMediaValidationError{clientMessage: kimiMediaErrInvalidOrUnreachableURL})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "error", gjson.GetBytes(rec.Body.Bytes(), "type").String())
	require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Equal(t, kimiMediaErrInvalidOrUnreachableURL, gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
}

func TestKimiMediaSecurity_SchemesUserinfoControlAndSSRF(t *testing.T) {
	t.Parallel()

	// Verify default direct client NEVER uses proxy (Proxy == nil).
	defaultClient := newDefaultKimiMediaHTTPClient()
	tr, ok := defaultClient.Transport.(*http.Transport)
	require.True(t, ok)
	require.Nil(t, tr.Proxy, "default kimi media client must have Proxy: nil")

	// Reject dangerous URI schemes across endpoints without making any HTTP request.
	badSchemes := []string{
		"file:///etc/passwd",
		"ftp://example.test/pic.png",
		"gopher://127.0.0.1:6379/_INFO",
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"https://example.test/a.png\r\nX-Injected: 1",
		`https://example.test\a.png`,
		"https://example.test/a\x00.png",
		"https://example.test/a\x7f.png",
	}
	var httpCalls atomic.Int32
	noHTTPCalls := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		httpCalls.Add(1)
		return nil, errors.New("HTTP must never be invoked for blocked URLs")
	})}
	strictFetcher := newKimiMediaFetcher(noHTTPCalls, false)
	publicResolverCtx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "private.example":
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		case "metadata.example":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "cgnat.example":
			return []netip.Addr{netip.MustParseAddr("100.100.100.200")}, nil
		case "dnsfail.example":
			return nil, errors.New("no such host: internal.corp")
		default:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
	})
	ctx := withKimiMediaTestFetcher(publicResolverCtx, strictFetcher)

	for _, rawURL := range badSchemes {
		t.Run("scheme_or_ctrl/"+rawURL, func(t *testing.T) {
			payload, err := json.Marshal(map[string]any{
				"model": "kimi-k3.1-pro",
				"messages": []any{map[string]any{
					"role": "user",
					"content": []any{map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": rawURL},
					}},
				}},
			})
			require.NoError(t, err)
			_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", payload, kimiMediaEndpointChatCompletions, nil)
			require.Error(t, err)
			require.Equal(t, kimiMediaErrInvalidOrUnreachableURL, err.Error())
		})
	}
	require.Zero(t, httpCalls.Load(), "disallowed schemes or control chars must never trigger HTTP requests")

	// Reject SSRF targets, userinfo, non-canonical IPv4 literals, metadata hosts, and private DNS resolutions.
	blockedURLs := []string{
		"https://user:secret@example.test/a.png",
		"https://user@example.test/a.png",
		"http://127.0.0.1/a.png",
		"http://localhost/a.png",
		"http://sub.localhost/a.png",
		"http://10.0.0.1/a.png",
		"http://172.16.0.1/a.png",
		"http://192.168.1.1/a.png",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.64.0.1/a.png",
		"http://100.100.100.200/a.png",
		"http://[::1]/a.png",
		"http://metadata.google.internal/a.png",
		"http://2130706433/a.png",
		"http://0x7f000001/a.png",
		"http://0177.0.0.1/a.png",
		"http://127.1/a.png",
		"http://127.0.0.1./a.png",
		"https://private.example/a.png",
		"https://metadata.example/a.png",
		"https://cgnat.example/a.png",
		"https://dnsfail.example/a.png",
		"https://example.test:/a.png",
		"https://example.test:99999/a.png",
	}

	for _, blocked := range blockedURLs {
		t.Run("ssrf/"+blocked, func(t *testing.T) {
			payload, err := json.Marshal(map[string]any{
				"model": "kimi-k3.1-pro",
				"messages": []any{map[string]any{
					"role": "user",
					"content": []any{map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": blocked},
					}},
				}},
			})
			require.NoError(t, err)
			_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", payload, kimiMediaEndpointChatCompletions, nil)
			require.Error(t, err)
			// Fixed sanitized message: zero oracle leakage of IPs, hostnames, or DNS error details.
			require.Equal(t, kimiMediaErrInvalidOrUnreachableURL, err.Error())
			require.NotContains(t, err.Error(), "10.0.0")
			require.NotContains(t, err.Error(), "169.254")
			require.NotContains(t, err.Error(), "internal.corp")
			require.NotContains(t, err.Error(), "private.example")
		})
	}
	require.Zero(t, httpCalls.Load(), "SSRF/private/userinfo/DNS-blocked URLs must never trigger HTTP requests")
}

func TestKimiMediaSecurity_RedirectGuard(t *testing.T) {
	t.Parallel()

	guard := newKimiMediaRedirectGuard(false)
	publicCtx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "public.example", "cdn.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "internal.example":
			return []netip.Addr{netip.MustParseAddr("10.1.2.3")}, nil
		default:
			return nil, errors.New("dns fail")
		}
	})

	makeReq := func(raw string) *http.Request {
		r, err := http.NewRequestWithContext(publicCtx, http.MethodGet, raw, nil)
		require.NoError(t, err)
		return r
	}

	t.Run("allows safe https redirect and strips auth headers", func(t *testing.T) {
		prev := makeReq("https://public.example/1.png")
		next := makeReq("https://cdn.example/2.png")
		next.Header.Set("Authorization", "Bearer leaked")
		next.Header.Set("Cookie", "sid=leaked")
		next.Header.Set("Referer", "https://public.example/1.png")
		require.NoError(t, guard(next, []*http.Request{prev}))
		require.Empty(t, next.Header.Get("Authorization"))
		require.Empty(t, next.Header.Get("Cookie"))
		require.Empty(t, next.Header.Get("Referer"))
		require.Equal(t, kimiMediaUserAgent, next.Header.Get("User-Agent"))
	})

	t.Run("rejects https to http downgrade", func(t *testing.T) {
		prev := makeReq("https://public.example/1.png")
		next := makeReq("http://cdn.example/2.png")
		require.ErrorIs(t, guard(next, []*http.Request{prev}), errKimiMediaTargetNotAllowed)
	})

	t.Run("rejects more than 5 redirects", func(t *testing.T) {
		via := make([]*http.Request, kimiMediaMaxRedirects)
		for i := range via {
			via[i] = makeReq("https://public.example/" + strconv.Itoa(i))
		}
		next := makeReq("https://cdn.example/6.png")
		require.ErrorIs(t, guard(next, via), errKimiMediaTargetNotAllowed)
	})

	t.Run("rejects redirect to private host, userinfo, non-http scheme, or control Location", func(t *testing.T) {
		prev := makeReq("https://public.example/1.png")
		require.ErrorIs(t, guard(makeReq("https://internal.example/secret"), []*http.Request{prev}), errKimiMediaTargetNotAllowed)
		require.ErrorIs(t, guard(makeReq("https://169.254.169.254/latest"), []*http.Request{prev}), errKimiMediaTargetNotAllowed)
		require.ErrorIs(t, guard(makeReq("https://user:pass@cdn.example/a.png"), []*http.Request{prev}), errKimiMediaTargetNotAllowed)
		require.ErrorIs(t, guard(makeReq("file:///etc/passwd"), []*http.Request{prev}), errKimiMediaTargetNotAllowed)

		badLoc := makeReq("https://cdn.example/ok.png")
		badLoc.Response = &http.Response{Header: http.Header{"Location": []string{"https://cdn.example/a\\b.png"}}}
		require.ErrorIs(t, guard(badLoc, []*http.Request{prev}), errKimiMediaTargetNotAllowed)
	})
}

func TestKimiMediaValidation_VideoAndImageFormats(t *testing.T) {
	t.Parallel()

	validVideos := []struct {
		name     string
		data     []byte
		wantMIME string
	}{
		{"mp4_isom", sampleMP4Bytes, "video/mp4"},
		{"mp4_extended64", sampleMP4Extended64Bytes, "video/mp4"},
		{"mov_qt", sampleMOVBytes, "video/quicktime"},
		{"webm", sampleWebMBytes, "video/webm"},
		{"mkv", sampleMKVBytes, "video/x-matroska"},
		{"avi", sampleAVIBytes, "video/x-msvideo"},
		{"ogg", sampleOGGBytes, "video/ogg"},
		{"flv", sampleFLVBytes, "video/x-flv"},
	}
	for _, tc := range validVideos {
		t.Run("video_ok/"+tc.name, func(t *testing.T) {
			got, err := ValidateVideoContainerBytes(tc.data)
			require.NoError(t, err)
			require.Equal(t, tc.wantMIME, got)
		})
	}

	// Build fake AVIF/HEIC/M4A ftyp boxes that also list isom as a compatible brand.
	makeBlockedFTYP := func(major string) []byte {
		buf := make([]byte, 24)
		binary.BigEndian.PutUint32(buf[0:4], 24)
		copy(buf[4:8], "ftyp")
		copy(buf[8:12], major)
		copy(buf[16:20], "isom")
		return buf
	}
	bogusFTYPSize := append([]byte(nil), sampleMP4Bytes...)
	binary.BigEndian.PutUint32(bogusFTYPSize[0:4], 9999)

	invalidVideos := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"html", []byte("<!DOCTYPE html><html><body>not a video</body></html>")},
		{"json", []byte(`{"error":"access denied"}`)},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
		{"png_as_video", pngBytes},
		{"jpeg_as_video", jpegBytes},
		{"webp_as_video", webpBytes},
		{"wav_riff", []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00")},
		{"avif_ftyp", makeBlockedFTYP("avif")},
		{"heic_ftyp", makeBlockedFTYP("heic")},
		{"m4a_ftyp", makeBlockedFTYP("M4A ")},
		{"bogus_ftyp_size", bogusFTYPSize},
		{"ebml_bad_doctype", []byte{0x1a, 0x45, 0xdf, 0xa3, 0x87, 0x42, 0x82, 0x84, 'e', 'v', 'i', 'l', 0, 0, 0, 0}},
		{"ogg_text_spoof", []byte("OggS plain text not a real ogg page header")},
		{"flv_audio_only", []byte{'F', 'L', 'V', 0x01, 0x04, 0, 0, 0, 9, 0, 0, 0, 0}},
	}
	for _, tc := range invalidVideos {
		t.Run("video_reject/"+tc.name, func(t *testing.T) {
			_, err := ValidateVideoContainerBytes(tc.data)
			require.Error(t, err)
		})
	}

	// End-to-end reject SVG/HTML/MP4 masquerading as image, and PNG masquerading as video.
	badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/svg":
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`))
		case "/mp4":
			_, _ = w.Write(sampleMP4Bytes)
		case "/png":
			_, _ = w.Write(pngBytes)
		}
	}))
	defer badServer.Close()
	ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(badServer.Client()))

	svgAsImg := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + badServer.URL + `/svg"}}]}]}`)
	_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", svgAsImg, kimiMediaEndpointChatCompletions, nil)
	require.Error(t, err)
	require.Equal(t, kimiMediaErrInvalidImageFormat, err.Error())

	mp4AsImg := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + badServer.URL + `/mp4"}}]}]}`)
	_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", mp4AsImg, kimiMediaEndpointChatCompletions, nil)
	require.Error(t, err)
	require.Equal(t, kimiMediaErrInvalidImageFormat, err.Error())

	pngAsVid := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[{"type":"video_url","video_url":{"url":"` + badServer.URL + `/png"}}]}]}`)
	_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", pngAsVid, kimiMediaEndpointChatCompletions, nil)
	require.Error(t, err)
	require.Equal(t, kimiMediaErrInvalidVideoFormat, err.Error())
}

func TestKimiMediaLimits_SizeCountsDedupCacheAndTimeout(t *testing.T) {
	t.Parallel()

	t.Run("early rejects oversized Content-Length without reading body", func(t *testing.T) {
		bodyRead := false
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: kimiMediaMaxImageBytes + 1,
				Body: io.NopCloser(&readSentinelReader{
					onRead: func() { bodyRead = true },
				}),
			}, nil
		})}
		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(client))
		body := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.test/huge.png"}}]}]}`)
		_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", body, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrImageTooLarge, err.Error())
		require.False(t, bodyRead)
	})

	t.Run("enforces io.LimitReader when Content-Length is chunked/unknown", func(t *testing.T) {
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: -1,
				Body:          io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("A"), 256))),
			}, nil
		})}
		f := newKimiMediaTestFetcher(client)
		f.maxImageBytes = 64
		ctx := withKimiMediaTestFetcher(context.Background(), f)
		body := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.test/chunked.png"}}]}]}`)
		_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", body, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrImageTooLarge, err.Error())
	})

	t.Run("enforces total raw bytes cap and final maxBodySize", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(pngBytes)
		}))
		defer srv.Close()

		// Total raw bytes cap smaller than 2 * len(pngBytes).
		f := newKimiMediaTestFetcher(srv.Client())
		f.maxTotalRawBytes = int64(len(pngBytes) + 1)
		ctx := withKimiMediaTestFetcher(context.Background(), f)
		body := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + srv.URL + `/1.png"}},{"type":"image_url","image_url":{"url":"` + srv.URL + `/2.png"}}]}]}`)
		_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", body, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrTotalTooLarge, err.Error())

		// Final MaxBodySize cap rejects even a single valid image when cfg.Gateway.MaxBodySize is tight.
		f2 := newKimiMediaTestFetcher(srv.Client())
		ctx2 := withKimiMediaTestFetcher(context.Background(), f2)
		tinyCfg := &config.Config{Gateway: config.GatewayConfig{MaxBodySize: 120}}
		bodyOne := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + srv.URL + `/1.png"}}]}]}`)
		_, _, err = inlineKimiMediaURLsForRequest(ctx2, nil, &Account{Platform: PlatformKimi}, "kimi-k3", bodyOne, kimiMediaEndpointChatCompletions, tinyCfg)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrBodyTooLarge, err.Error())
	})

	t.Run("enforces max 8 images / 2 videos / 8 total before any network IO", func(t *testing.T) {
		var calls atomic.Int32
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, errors.New("must fail before network IO")
		})}
		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(client))

		// 3 unique videos -> rejected before any HTTP call.
		body3Vid := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[
			{"type":"video_url","video_url":{"url":"https://example.test/1.mp4"}},
			{"type":"video_url","video_url":{"url":"https://example.test/2.mp4"}},
			{"type":"video_url","video_url":{"url":"https://example.test/3.mp4"}}
		]}]}`)
		_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", body3Vid, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrTooManyURLs, err.Error())
		require.Zero(t, calls.Load())

		// 9 unique images -> rejected before any HTTP call.
		parts := make([]map[string]any, 0, 9)
		for i := 0; i < 9; i++ {
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": "https://example.test/" + strconv.Itoa(i) + ".png"},
			})
		}
		body9Img, err := json.Marshal(map[string]any{
			"model":    "kimi-k3",
			"messages": []any{map[string]any{"role": "user", "content": parts}},
		})
		require.NoError(t, err)
		_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", body9Img, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrTooManyURLs, err.Error())
		require.Zero(t, calls.Load())
	})

	t.Run("deduplicates within request and caches across failover until ReleaseRequestBodyReferences", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			_, _ = w.Write(pngBytes)
		}))
		defer srv.Close()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		body := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[
			{"type":"image_url","image_url":{"url":"` + srv.URL + `/dup.png"}},
			{"type":"image_url","image_url":{"url":"` + srv.URL + `/dup.png"}},
			{"type":"image_url","image_url":{"url":"` + srv.URL + `/dup.png"}}
		]}]}`)
		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(srv.Client()))

		// First account attempt: 3 occurrences -> only 1 HTTP fetch!
		out1, changed1, err := inlineKimiMediaURLsForRequest(ctx, c, &Account{ID: 1, Platform: PlatformKimi}, "kimi-k3", body, kimiMediaEndpointChatCompletions, nil)
		require.NoError(t, err)
		require.True(t, changed1)
		require.Equal(t, int32(1), calls.Load())
		require.Equal(t, gjson.GetBytes(out1, "messages.0.content.0.image_url.url").String(), gjson.GetBytes(out1, "messages.0.content.2.image_url.url").String())

		// Second account failover attempt on same gin.Context -> 0 additional HTTP fetches!
		out2, changed2, err := inlineKimiMediaURLsForRequest(ctx, c, &Account{ID: 2, Platform: PlatformKimi}, "kimi-k3", body, kimiMediaEndpointChatCompletions, nil)
		require.NoError(t, err)
		require.True(t, changed2)
		require.Equal(t, int32(1), calls.Load())
		require.Equal(t, out1, out2)

		// TriggerRequestBodyRelease clears the cached media so gin.Context does not pin base64 strings.
		TriggerRequestBodyRelease(ctx, c, &Account{ID: 2, Platform: PlatformKimi})
		rawCache, _ := c.Get(kimiMediaInlineCacheGinKey)
		typedCache, _ := rawCache.(*kimiMediaRequestCache)
		require.Nil(t, typedCache)

		// A call after release would re-fetch.
		_, _, err = inlineKimiMediaURLsForRequest(ctx, c, &Account{ID: 2, Platform: PlatformKimi}, "kimi-k3", body, kimiMediaEndpointChatCompletions, nil)
		require.NoError(t, err)
		require.Equal(t, int32(2), calls.Load())
	})

	t.Run("enforces per-URL timeout and semaphore respects ctx.Done", func(t *testing.T) {
		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(2 * time.Second):
				_, _ = w.Write(pngBytes)
			case <-r.Context().Done():
			}
		}))
		defer slowSrv.Close()

		f := newKimiMediaTestFetcher(slowSrv.Client())
		f.imageTimeout = 60 * time.Millisecond
		ctx := withKimiMediaTestFetcher(context.Background(), f)
		body := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + slowSrv.URL + `/slow.png"}}]}]}`)
		_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", body, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrTimeout, err.Error())

		// Fill semaphore completely and verify ctx cancellation unblocks promptly.
		semFetcher := newKimiMediaTestFetcher(slowSrv.Client())
		semFetcher.sem = make(chan struct{}, 1)
		semFetcher.sem <- struct{}{}
		semFetcher.imageTimeout = 50 * time.Millisecond
		semCtx := withKimiMediaTestFetcher(context.Background(), semFetcher)
		_, _, err = inlineKimiMediaURLsForRequest(semCtx, nil, &Account{Platform: PlatformKimi}, "kimi-k3", body, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrTimeout, err.Error())
	})
}

func TestKimiMediaChokepoints_EndToEnd(t *testing.T) {
	t.Parallel()

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pic.png":
			_, _ = w.Write(pngBytes)
		case "/clip.mp4":
			_, _ = w.Write(sampleMP4Bytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mediaServer.Close()

	wantImgDataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	wantVidDataURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(sampleMP4Bytes)
	baseCfg := &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true, Enabled: false},
		},
	}

	t.Run("raw chat completions Kimi inlines image_url and video_url", func(t *testing.T) {
		upstream := &kimiMediaMockUpstream{
			respBody: `{"id":"chatcmpl_1","object":"chat.completion","model":"kimi-k3.1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
		}
		svc := &OpenAIGatewayService{cfg: baseCfg, httpUpstream: upstream}
		account := &Account{
			ID:       101,
			Name:     "kimi-official",
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "test-key-local",
				"base_url":     "https://api.moonshot.cn",
				"api_protocol": APIProtocolChatCompletions,
			},
		}

		body := []byte(`{"model":"kimi-k3.1-pro","stream":false,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + mediaServer.URL + `/pic.png"}},{"type":"video_url","video_url":{"url":"` + mediaServer.URL + `/clip.mp4"}}]}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")

		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))
		res, err := svc.forwardAsRawChatCompletions(ctx, c, account, body, "")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1, upstream.calls)
		require.Equal(t, wantImgDataURI, gjson.GetBytes(upstream.lastBody, "messages.0.content.0.image_url.url").String())
		require.Equal(t, wantVidDataURI, gjson.GetBytes(upstream.lastBody, "messages.0.content.1.video_url.url").String())
	})

	t.Run("native anthropic Kimi inlines image and video blocks", func(t *testing.T) {
		upstream := &kimiMediaMockUpstream{
			respBody: `{"id":"msg_1","type":"message","role":"assistant","model":"kimi-k3.1-pro","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`,
		}
		svc := &OpenAIGatewayService{cfg: baseCfg, httpUpstream: upstream}
		account := &Account{
			ID:       102,
			Name:     "kimi-adaptive",
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "test-key-local",
				"base_url":     "https://api.moonshot.cn/anthropic",
				"api_protocol": APIProtocolAnthropic,
			},
		}

		body := []byte(`{"model":"kimi-k3.1-pro","max_tokens":64,"stream":false,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"` + mediaServer.URL + `/pic.png"}},{"type":"video","source":{"type":"url","url":"` + mediaServer.URL + `/clip.mp4"}}]}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")

		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))
		res, err := svc.forwardAnthropicViaNativeAnthropicEndpoint(ctx, c, account, body, "")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1, upstream.calls)
		require.Equal(t, "base64", gjson.GetBytes(upstream.lastBody, "messages.0.content.0.source.type").String())
		require.Equal(t, "image/png", gjson.GetBytes(upstream.lastBody, "messages.0.content.0.source.media_type").String())
		require.Equal(t, "base64", gjson.GetBytes(upstream.lastBody, "messages.0.content.1.source.type").String())
		require.Equal(t, "video/mp4", gjson.GetBytes(upstream.lastBody, "messages.0.content.1.source.media_type").String())
	})

	t.Run("messages chat fallback preserves and inlines Anthropic video block", func(t *testing.T) {
		upstream := &kimiMediaMockUpstream{
			respBody: `{"id":"chatcmpl_2","object":"chat.completion","model":"kimi-k3.1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"saw blue"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`,
		}
		svc := &OpenAIGatewayService{cfg: baseCfg, httpUpstream: upstream}
		account := &Account{
			ID:       103,
			Name:     "kimi-cc",
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "test-key-local",
				"base_url":     "https://api.moonshot.cn",
				"api_protocol": APIProtocolChatCompletions,
			},
		}

		body := []byte(`{"model":"kimi-k3.1-pro","max_tokens":64,"stream":false,"messages":[{"role":"user","content":[{"type":"text","text":"watch"},{"type":"video","source":{"type":"url","url":"` + mediaServer.URL + `/clip.mp4"}}]}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")

		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))
		res, err := svc.forwardAnthropicViaRawChatCompletions(ctx, c, account, body, "")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1, upstream.calls)
		require.Equal(t, "video_url", gjson.GetBytes(upstream.lastBody, "messages.0.content.1.type").String())
		require.Equal(t, wantVidDataURI, gjson.GetBytes(upstream.lastBody, "messages.0.content.1.video_url.url").String())
	})

	t.Run("anthropic-platform relay serving moonshotai/Kimi-* inlines media URLs", func(t *testing.T) {
		upstream := &kimiMediaMockUpstream{
			respBody: `{"id":"msg_2","type":"message","role":"assistant","model":"moonshotai/Kimi-K2.5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`,
		}
		svc := &GatewayService{cfg: baseCfg, httpUpstream: upstream}
		account := &Account{
			ID:       104,
			Name:     "anthropic-relay-kimi",
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":       "test-key-local",
				"base_url":      "https://relay.example.test",
				"model_mapping": map[string]any{"kimi-k2.5": "moonshotai/Kimi-K2.5"},
			},
		}

		body := []byte(`{"model":"kimi-k2.5","max_tokens":64,"stream":false,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"` + mediaServer.URL + `/pic.png"}}]}]}`)
		parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
		require.NoError(t, err)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")

		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))
		res, err := svc.Forward(ctx, c, account, parsed)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1, upstream.calls)
		require.Equal(t, "moonshotai/Kimi-K2.5", gjson.GetBytes(upstream.lastBody, "model").String())
		require.Equal(t, "base64", gjson.GetBytes(upstream.lastBody, "messages.0.content.0.source.type").String())
		require.Equal(t, "image/png", gjson.GetBytes(upstream.lastBody, "messages.0.content.0.source.media_type").String())
	})

	t.Run("anthropic-platform passthrough relay serving moonshotai/Kimi-* inlines media URLs", func(t *testing.T) {
		upstream := &kimiMediaMockUpstream{
			respBody: `{"id":"msg_pt","type":"message","role":"assistant","model":"moonshotai/Kimi-K2.5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`,
		}
		svc := &GatewayService{cfg: baseCfg, httpUpstream: upstream}
		account := &Account{
			ID:       105,
			Name:     "anthropic-passthrough-kimi",
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":       "test-key-local",
				"base_url":      "https://relay.example.test",
				"model_mapping": map[string]any{"kimi-k2.5": "moonshotai/Kimi-K2.5"},
			},
			Extra: map[string]any{
				"anthropic_passthrough": true,
			},
		}

		body := []byte(`{"model":"kimi-k2.5","max_tokens":64,"stream":false,"messages":[{"role":"user","content":[{"type":"video","source":{"type":"url","url":"` + mediaServer.URL + `/clip.mp4"}}]}]}`)
		parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
		require.NoError(t, err)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")

		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))
		res, err := svc.Forward(ctx, c, account, parsed)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1, upstream.calls)
		require.Equal(t, "moonshotai/Kimi-K2.5", gjson.GetBytes(upstream.lastBody, "model").String())
		require.Equal(t, "base64", gjson.GetBytes(upstream.lastBody, "messages.0.content.0.source.type").String())
		require.Equal(t, "video/mp4", gjson.GetBytes(upstream.lastBody, "messages.0.content.0.source.media_type").String())
	})

	t.Run("native responses Kimi inlines and normalizes input_image and rejects video_url with 400", func(t *testing.T) {
		upstream := &kimiMediaMockUpstream{
			respBody: `{"id":"resp_1","object":"response","created_at":1700000000,"model":"kimi-k3.1-pro","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"red"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`,
		}
		svc := &OpenAIGatewayService{cfg: baseCfg, httpUpstream: upstream}
		account := &Account{
			ID:       106,
			Name:     "kimi-responses",
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "test-key-local",
				"base_url":     "https://api.moonshot.cn",
				"api_protocol": APIProtocolResponses,
			},
		}

		body := []byte(`{"model":"kimi-k3.1-pro","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":{"url":"` + mediaServer.URL + `/pic.png"}}]}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")

		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))
		res, err := svc.Forward(ctx, c, account, body)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1, upstream.calls)
		require.Equal(t, gjson.String, gjson.GetBytes(upstream.lastBody, "input.0.content.0.image_url").Type)
		require.Equal(t, wantImgDataURI, gjson.GetBytes(upstream.lastBody, "input.0.content.0.image_url").String())

		// Sending video_url to Kimi /v1/responses fails locally with 400 before hitting upstream.
		vidBody := []byte(`{"model":"kimi-k3.1-pro","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"video_url","video_url":{"url":"` + mediaServer.URL + `/clip.mp4"}}]}]}`)
		rec2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(rec2)
		c2.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(vidBody))
		c2.Request.Header.Set("Content-Type", "application/json")
		_, err = svc.Forward(ctx, c2, account, vidBody)
		require.Error(t, err)
		require.Equal(t, http.StatusBadRequest, rec2.Code)
		require.Equal(t, 1, upstream.calls, "upstream must not be called for unsupported Kimi /v1/responses video input")
		require.Contains(t, gjson.GetBytes(rec2.Body.Bytes(), "error.message").String(), "/v1/chat/completions")
	})

	t.Run("non-Kimi raw chat completions passes HTTP URL straight through untouched", func(t *testing.T) {
		upstream := &kimiMediaMockUpstream{
			respBody: `{"id":"chatcmpl_3","object":"chat.completion","model":"gpt-5.2","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
		}
		svc := &OpenAIGatewayService{cfg: baseCfg, httpUpstream: upstream}
		account := &Account{
			ID:       107,
			Name:     "openai-cc",
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-local",
				"base_url": "https://api.openai.com",
			},
		}

		origURL := "https://cdn.example.test/not-touched.png"
		body := []byte(`{"model":"gpt-5.2","stream":false,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + origURL + `"}}]}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")

		noFetch := newKimiMediaTestFetcher(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("must not fetch media for non-kimi models")
		})})
		ctx := withKimiMediaTestFetcher(context.Background(), noFetch)
		res, err := svc.forwardAsRawChatCompletions(ctx, c, account, body, "")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 1, upstream.calls)
		require.Equal(t, origURL, gjson.GetBytes(upstream.lastBody, "messages.0.content.0.image_url.url").String())
	})
}

func TestKimiMediaValidateRawURLPreservesSignedQueryVerbatim(t *testing.T) {
	t.Parallel()

	ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	raw := "https://multimedia.nt.qq.com.cn/download/?appid=1407&fileid=EhQ%2Babc%2Fdef==&rkey=CAESK#frag"
	got, err := validateKimiMediaRawURL(ctx, raw, false)
	require.NoError(t, err)
	require.Equal(t, raw, got)

	// Double-check url.Parse alone preserves host without altering our returned string.
	parsed, parseErr := url.Parse(got)
	require.NoError(t, parseErr)
	require.Equal(t, "multimedia.nt.qq.com.cn", parsed.Hostname())
}

func TestKimiMediaReviewRegressions(t *testing.T) {
	t.Parallel()

	// Minor #2: default client disables transparent gzip compression.
	defaultClient := newDefaultKimiMediaHTTPClient()
	tr, ok := defaultClient.Transport.(*http.Transport)
	require.True(t, ok)
	require.True(t, tr.DisableCompression, "default kimi media client must set DisableCompression: true")

	// Major #1: JSON escaped slashes (\/), single-slash schemes, backslashes, and uppercase INPUT_VIDEO.
	t.Run("fast-skip catches JSON escaped slashes, single-slash schemes, and uppercase INPUT_VIDEO", func(t *testing.T) {
		mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/a.png" {
				_, _ = w.Write(pngBytes)
				return
			}
			http.NotFound(w, r)
		}))
		defer mediaServer.Close()

		escapedURL := strings.ReplaceAll(mediaServer.URL+"/a.png", "/", `\/`)
		wantDataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))

		// PHP json_encode() style escaped slashes in Chat Completions & Responses.
		chatEscaped := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + escapedURL + `"}}]}]}`)
		require.True(t, kimiMediaBodyMayNeedProcessing(chatEscaped, kimiMediaEndpointChatCompletions))
		outChat, changed, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", chatEscaped, kimiMediaEndpointChatCompletions, nil)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, wantDataURI, gjson.GetBytes(outChat, "messages.0.content.0.image_url.url").String())

		respEscaped := []byte(`{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"` + escapedURL + `"}]}]}`)
		require.True(t, kimiMediaBodyMayNeedProcessing(respEscaped, kimiMediaEndpointResponses))
		outResp, changed, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", respEscaped, kimiMediaEndpointResponses, nil)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, wantDataURI, gjson.GetBytes(outResp, "input.0.content.0.image_url").String())

		// Escaped/single-slash/backslash disallowed schemes must NOT bypass 400 validation.
		bypassPayloads := []string{
			`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"file:\/\/\/etc\/passwd"}}]}]}`,
			`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"gopher:\/\/127.0.0.1:6379\/_INFO"}}]}]}`,
			`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"file:/etc/passwd"}}]}]}`,
			`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https:\\\\example.test\\\\a.png"}}]}]}`,
		}
		for _, raw := range bypassPayloads {
			require.True(t, kimiMediaBodyMayNeedProcessing([]byte(raw), kimiMediaEndpointChatCompletions), raw)
			_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", []byte(raw), kimiMediaEndpointChatCompletions, nil)
			require.Error(t, err, raw)
			require.True(t, IsKimiMediaValidationError(err))
		}

		// Uppercase INPUT_VIDEO without lowercase video_url key must NOT bypass /v1/responses 400.
		upperVideo := []byte(`{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"INPUT_VIDEO","url":"data:video/mp4;base64,AAAA"}]}]}`)
		require.True(t, kimiMediaBodyMayNeedProcessing(upperVideo, kimiMediaEndpointResponses))
		_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", upperVideo, kimiMediaEndpointResponses, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrResponsesVideoUnsupported, err.Error())
		require.Error(t, prevalidateKimiResponsesMediaBeforeConversion(&Account{Platform: PlatformKimi}, "kimi-k3.1-pro", upperVideo))
	})

	// Major #2: duplicate URL references count toward 40 MiB expanded raw budget & total remote slot cap.
	t.Run("repeated references to same URL cannot amplify past 40 MiB expanded budget or slot cap", func(t *testing.T) {
		bodyRead := false
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: 200, // single item <= maxVideoBytes (500) and <= maxTotalRawBytes (400), but 6*200=1200 > 400!
				Body: io.NopCloser(&readSentinelReader{
					onRead: func() { bodyRead = true },
				}),
			}, nil
		})}
		f := newKimiMediaTestFetcher(client)
		f.maxVideoBytes = 500
		f.maxTotalRawBytes = 400
		ctx := withKimiMediaTestFetcher(context.Background(), f)

		parts := make([]map[string]any, 0, 6)
		for i := 0; i < 6; i++ {
			parts = append(parts, map[string]any{
				"type":      "video_url",
				"video_url": map[string]any{"url": "https://example.test/big.mp4"},
			})
		}
		payload, err := json.Marshal(map[string]any{
			"model":    "kimi-k3.1-pro",
			"messages": []any{map[string]any{"role": "user", "content": parts}},
		})
		require.NoError(t, err)

		_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", payload, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrTotalTooLarge, err.Error())
		require.False(t, bodyRead, "Content-Length exceeding expanded per-ref budget must reject without reading body")

		// Too many total remote slots (even pointing to 1 unique URL) rejected before any network IO.
		slotParts := make([]map[string]any, 0, kimiMediaMaxRemoteSlots+1)
		for i := 0; i < kimiMediaMaxRemoteSlots+1; i++ {
			slotParts = append(slotParts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": "https://example.test/one.png"},
			})
		}
		slotPayload, err := json.Marshal(map[string]any{
			"model":    "kimi-k3.1-pro",
			"messages": []any{map[string]any{"role": "user", "content": slotParts}},
		})
		require.NoError(t, err)
		_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", slotPayload, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.Equal(t, kimiMediaErrTooManyURLs, err.Error())
	})

	// Major #3: consistent /v1/responses pre-validation & non-contradictory CC/Messages handling on Responses accounts.
	t.Run("responses anthropic-native and relay reject video and file scheme before conversion", func(t *testing.T) {
		baseCfg := &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true},
			},
		}
		upstream := &kimiMediaMockUpstream{respBody: `{}`}
		oaiSvc := &OpenAIGatewayService{cfg: baseCfg, httpUpstream: upstream}
		kimiAnthropicAcc := &Account{
			ID:       201,
			Name:     "kimi-anthropic",
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "test-key-local",
				"base_url":     "https://api.moonshot.cn/anthropic",
				"api_protocol": APIProtocolAnthropic,
			},
		}

		for _, tc := range []struct {
			name    string
			body    string
			wantMsg string
		}{
			{
				name:    "video_url rejected",
				body:    `{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"video_url","video_url":{"url":"https://example.test/a.mp4"}}]}]}`,
				wantMsg: kimiMediaErrResponsesVideoUnsupported,
			},
			{
				name:    "file scheme rejected before apicompat drops it",
				body:    `{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"file:///etc/passwd"}]}]}`,
				wantMsg: kimiMediaErrInvalidOrUnreachableURL,
			},
		} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tc.body))
			_, err := oaiSvc.forwardResponsesViaNativeAnthropic(context.Background(), c, kimiAnthropicAcc, []byte(tc.body), "")
			require.Error(t, err, tc.name)
			require.True(t, IsKimiMediaValidationError(err), tc.name)
			require.Equal(t, http.StatusBadRequest, rec.Code, tc.name)
			require.Equal(t, tc.wantMsg, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), tc.name)
			require.Zero(t, upstream.calls, tc.name)
		}

		// Anthropic-platform relay serving moonshotai/Kimi-* via ForwardAsResponses.
		gwSvc := &GatewayService{cfg: baseCfg, httpUpstream: upstream}
		relayAcc := &Account{
			ID:       202,
			Name:     "anthropic-relay-kimi",
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":       "test-key-local",
				"base_url":      "https://relay.example.test",
				"model_mapping": map[string]any{"kimi-k2.5": "moonshotai/Kimi-K2.5"},
			},
		}
		vidRespBody := []byte(`{"model":"kimi-k2.5","input":[{"type":"message","role":"user","content":[{"type":"input_video","video_url":"https://example.test/a.mp4"}]}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(vidRespBody))
		c.Set("api_key", &APIKey{Group: &Group{CrossProtocolConversionEnabled: true}})
		_, err := gwSvc.ForwardAsResponses(context.Background(), c, relayAcc, vidRespBody, nil)
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, kimiMediaErrResponsesVideoUnsupported, gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
		require.Zero(t, upstream.calls)
	})

	t.Run("chat completions and messages with Kimi video return accurate non-contradictory 400 on fixed Responses account", func(t *testing.T) {
		baseCfg := &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true},
			},
		}
		upstream := &kimiMediaMockUpstream{respBody: `{}`}
		oaiSvc := &OpenAIGatewayService{cfg: baseCfg, httpUpstream: upstream}
		fixedRespAcc := &Account{
			ID:       203,
			Name:     "kimi-fixed-responses",
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "test-key-local",
				"base_url":     "https://api.moonshot.cn",
				"api_protocol": APIProtocolResponses,
			},
		}

		// /v1/chat/completions -> must NOT say "use /v1/chat/completions" to a /v1/chat/completions client!
		ccBody := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"video_url","video_url":{"url":"https://example.test/a.mp4"}}]}]}`)
		recCC := httptest.NewRecorder()
		cCC, _ := gin.CreateTestContext(recCC)
		cCC.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(ccBody))
		_, err := oaiSvc.ForwardAsChatCompletions(context.Background(), cCC, fixedRespAcc, ccBody, "", "")
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))
		require.Equal(t, http.StatusBadRequest, recCC.Code)
		require.Equal(t, kimiMediaErrUpstreamResponsesVideoUnsupported, gjson.GetBytes(recCC.Body.Bytes(), "error.message").String())
		require.Zero(t, upstream.calls)

		// /v1/messages -> Anthropic 400 with accurate message!
		msgBody := []byte(`{"model":"kimi-k3.1-pro","max_tokens":64,"messages":[{"role":"user","content":[{"type":"video","source":{"type":"url","url":"https://example.test/a.mp4"}}]}]}`)
		recMsg := httptest.NewRecorder()
		cMsg, _ := gin.CreateTestContext(recMsg)
		cMsg.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(msgBody))
		cMsg.Set("api_key", &APIKey{Group: &Group{CrossProtocolConversionEnabled: true}})
		_, err = oaiSvc.ForwardAsAnthropic(context.Background(), cMsg, fixedRespAcc, msgBody, "", "")
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))
		require.Equal(t, http.StatusBadRequest, recMsg.Code)
		require.Equal(t, "error", gjson.GetBytes(recMsg.Body.Bytes(), "type").String())
		require.Equal(t, kimiMediaErrUpstreamResponsesVideoUnsupported, gjson.GetBytes(recMsg.Body.Bytes(), "error.message").String())
		require.Zero(t, upstream.calls)

		// ResponsesSupportUnknown APIKey account serving Kimi model via /v1/chat/completions
		// proactively falls back to raw Chat Completions and succeeds with inlined video.
		mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(sampleMP4Bytes)
		}))
		defer mediaServer.Close()
		ccUpstream := &kimiMediaMockUpstream{
			respBody: `{"id":"chatcmpl_fb","object":"chat.completion","model":"kimi-k3.1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"saw video"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
		}
		oaiSvcFB := &OpenAIGatewayService{cfg: baseCfg, httpUpstream: ccUpstream}
		unknownAcc := &Account{
			ID:       204,
			Name:     "openai-relay-kimi-unknown",
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-local",
				"base_url": "https://relay.example.test",
			},
		}
		ccVidBody := []byte(`{"model":"kimi-k3.1-pro","stream":false,"messages":[{"role":"user","content":[{"type":"video_url","video_url":{"url":"` + mediaServer.URL + `/clip.mp4"}}]}]}`)
		recFB := httptest.NewRecorder()
		cFB, _ := gin.CreateTestContext(recFB)
		cFB.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(ccVidBody))
		fbCtx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(mediaServer.Client()))
		resFB, err := oaiSvcFB.ForwardAsChatCompletions(fbCtx, cFB, unknownAcc, ccVidBody, "", "")
		require.NoError(t, err)
		require.NotNil(t, resFB)
		require.Equal(t, 1, ccUpstream.calls)
		require.Contains(t, ccUpstream.lastReq.URL.Path, "/chat/completions")
		require.Equal(t, "data:video/mp4;base64,"+base64.StdEncoding.EncodeToString(sampleMP4Bytes), gjson.GetBytes(ccUpstream.lastBody, "messages.0.content.0.video_url.url").String())
	})

	// Minor #1: caller ctx cancellation propagates context.Canceled rather than wrapping as 400.
	t.Run("caller ctx.Canceled propagates without wrapping as 400", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		f := newKimiMediaTestFetcher(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("must not fetch after ctx canceled")
		})})
		ctx = withKimiMediaTestFetcher(ctx, f)
		body := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.test/a.png"}}]}]}`)
		_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", body, kimiMediaEndpointChatCompletions, nil)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, IsKimiMediaValidationError(err))
	})

	// CR Major #4: earlier malformed input_image must not mask video rejection on /v1/responses.
	t.Run("responses video detection is not masked by earlier malformed input_image", func(t *testing.T) {
		body := []byte(`{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":{}},{"type":"input_video","video_url":"https://example.test/clip.mp4"}]}]}`)
		err := prevalidateKimiResponsesMediaBeforeConversion(&Account{Platform: PlatformKimi}, "kimi-k3.1-pro", body)
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))
		require.Equal(t, kimiMediaErrResponsesVideoUnsupported, err.Error())

		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("must not fetch media")
		})}))
		_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", body, kimiMediaEndpointResponses, nil)
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))
		require.Equal(t, kimiMediaErrResponsesVideoUnsupported, err.Error())
	})

	// CR Major #5: bounded JSON encoding preserves HTML characters unescaped and enforces exact MaxBodySize.
	t.Run("bounded json encoding disables HTML escaping and enforces exact MaxBodySize", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(pngBytes)
		}))
		defer srv.Close()

		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(srv.Client()))
		body := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"text","text":"compare a < b && c > d"},{"type":"image_url","image_url":{"url":"` + srv.URL + `/a.png"}}]}]}`)

		out, changed, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", body, kimiMediaEndpointChatCompletions, nil)
		require.NoError(t, err)
		require.True(t, changed)
		require.Contains(t, string(out), "compare a < b && c > d")
		require.NotContains(t, string(out), `\u003c`)
		require.NotContains(t, string(out), `\u003e`)
		require.NotContains(t, string(out), `\u0026`)
		require.False(t, bytes.HasSuffix(out, []byte("\n")))

		// Exact length succeeds; 1 byte tighter fails cleanly with kimiMediaErrBodyTooLarge.
		exactCfg := &config.Config{Gateway: config.GatewayConfig{MaxBodySize: int64(len(out))}}
		outExact, changedExact, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", body, kimiMediaEndpointChatCompletions, exactCfg)
		require.NoError(t, err)
		require.True(t, changedExact)
		require.Equal(t, out, outExact)

		tightCfg := &config.Config{Gateway: config.GatewayConfig{MaxBodySize: int64(len(out) - 1)}}
		_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", body, kimiMediaEndpointChatCompletions, tightCfg)
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))
		require.Equal(t, kimiMediaErrBodyTooLarge, err.Error())
	})

	// CR #176 Major #2 + #3: unenumerated schemes (e.g. urn:, tel:) never bypass
	// fast-skip or Messages->Responses / Messages->Chat pre-conversion validation.
	t.Run("unenumerated schemes like urn are rejected across all Kimi endpoints and conversion paths", func(t *testing.T) {
		ctx := withKimiMediaTestFetcher(context.Background(), newKimiMediaTestFetcher(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("must not fetch urn scheme")
		})}))

		chatURN := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"urn:example:picture"}}]}]}`)
		_, _, err := inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", chatURN, kimiMediaEndpointChatCompletions, nil)
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))
		require.Equal(t, kimiMediaErrInvalidOrUnreachableURL, err.Error())

		respURN := []byte(`{"model":"kimi-k3.1-pro","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"urn:example:picture"}]}]}`)
		require.Error(t, prevalidateKimiResponsesMediaBeforeConversion(&Account{Platform: PlatformKimi}, "kimi-k3.1-pro", respURN))
		_, _, err = inlineKimiMediaURLsForRequest(ctx, nil, &Account{Platform: PlatformKimi}, "kimi-k3.1-pro", respURN, kimiMediaEndpointResponses, nil)
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))

		// Fixed Responses Kimi account receiving /v1/messages with urn: image rejects with 400 before AnthropicToResponses drops it.
		upstream := &kimiMediaMockUpstream{respBody: `{}`}
		oaiSvc := &OpenAIGatewayService{
			cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
			httpUpstream: upstream,
		}
		fixedRespAcc := &Account{
			ID:       205,
			Name:     "kimi-fixed-resp-urn",
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "test-key-local",
				"base_url":     "https://api.moonshot.cn",
				"api_protocol": APIProtocolResponses,
			},
		}
		msgURN := []byte(`{"model":"kimi-k3.1-pro","max_tokens":64,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"urn:example:picture"}}]}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(msgURN))
		c.Set("api_key", &APIKey{Group: &Group{CrossProtocolConversionEnabled: true}})
		_, err = oaiSvc.ForwardAsAnthropic(ctx, c, fixedRespAcc, msgURN, "", "")
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, kimiMediaErrInvalidOrUnreachableURL, gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
		require.Zero(t, upstream.calls)

		// Chat-fallback Messages path also rejects urn: before AnthropicToChatCompletions drops it.
		recCC := httptest.NewRecorder()
		cCC, _ := gin.CreateTestContext(recCC)
		cCC.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(msgURN))
		_, err = oaiSvc.forwardAnthropicViaRawChatCompletions(ctx, cCC, fixedRespAcc, msgURN, "")
		require.Error(t, err)
		require.True(t, IsKimiMediaValidationError(err))
		require.Equal(t, http.StatusBadRequest, recCC.Code)
		require.Zero(t, upstream.calls)
	})

	// CR #176 Major #1: Kimi /v1/messages video fallback enforces fast-mode Block policy.
	t.Run("messages video CC fallback enforces fast-mode Block policy", func(t *testing.T) {
		fastSettings := &OpenAIFastPolicySettings{
			Rules: []OpenAIFastPolicyRule{{
				ServiceTier:    OpenAIFastTierPriority,
				Action:         BetaPolicyActionBlock,
				Scope:          BetaPolicyScopeAll,
				ErrorMessage:   "priority tier blocked for kimi",
				FallbackAction: BetaPolicyActionPass,
			}},
		}
		svc := newOpenAIGatewayServiceWithSettings(t, fastSettings)
		upstream := &kimiMediaMockUpstream{respBody: `{}`}
		svc.httpUpstream = upstream
		unknownAcc := &Account{
			ID:       206,
			Name:     "openai-relay-kimi-fast-block",
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-local",
				"base_url": "https://relay.example.test",
			},
		}

		msgVidBody := []byte(`{"model":"kimi-k3.1-pro","max_tokens":64,"messages":[{"role":"user","content":[{"type":"video","source":{"type":"url","url":"https://example.test/clip.mp4"}}]}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(msgVidBody))
		c.Request.Header.Set("anthropic-beta", "fast-mode-2026-02-01")
		c.Set("api_key", &APIKey{Group: &Group{CrossProtocolConversionEnabled: true}})

		_, err := svc.ForwardAsAnthropic(context.Background(), c, unknownAcc, msgVidBody, "", "")
		require.Error(t, err)
		var blocked *OpenAIFastBlockedError
		require.True(t, errors.As(err, &blocked))
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.Equal(t, "forbidden_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
		require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "priority tier blocked")
		require.Zero(t, upstream.calls)
	})
}

// Major #4: client media validation 400 does NOT poison account scheduler EWMA.
// Non-parallel because it resets the package-level scheduler setting cache.
func TestKimiMediaValidationErrorDoesNotPenalizeAccountEWMA(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	stats := newOpenAIAccountRuntimeStats()
	svc := &OpenAIGatewayService{
		openaiAccountStats: stats,
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
	}
	acc := &Account{ID: 301, Platform: PlatformKimi, Type: AccountTypeAPIKey}

	valErr := &kimiMediaValidationError{clientMessage: kimiMediaErrInvalidOrUnreachableURL}
	require.True(t, IsKimiMediaValidationError(valErr))
	require.True(t, errors.Is(valErr, ErrKimiMediaValidation))
	require.False(t, IsKimiMediaValidationError(errors.New("upstream 502")))

	svc.ReportOpenAIAccountScheduleResult(acc, "kimi-k3.1-pro", false, nil, valErr)
	errRateAfterVal, _, _ := stats.snapshot(acc.ID)
	require.Zero(t, errRateAfterVal, "client-side media validation 400 must never poison account EWMA")

	// Confirm a real upstream failure DOES move EWMA so this assertion is non-vacuous.
	svc.ReportOpenAIAccountScheduleResult(acc, "kimi-k3.1-pro", false, nil, errors.New("upstream 502"))
	errRateAfterReal, _, _ := stats.snapshot(acc.ID)
	require.Greater(t, errRateAfterReal, 0.0)
}
