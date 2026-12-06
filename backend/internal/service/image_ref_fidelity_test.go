package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Minimal valid 1x1 PNG header + bytes so http.DetectContentType sniffs image/png.
var testTinyPNGBytes = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
	0xde, 0x00, 0x00, 0x00, 0x0c, 0x49, 0x44, 0x41,
	0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
	0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d,
	0xb0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e,
	0x44, 0xae, 0x42, 0x60, 0x82,
}

func TestParseOpenAIImagesRequest_JSONRefImagesOnGenerationsAndEdits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &OpenAIGatewayService{}
	tinyPNGB64 := base64.StdEncoding.EncodeToString(testTinyPNGBytes)

	t.Run("generations endpoint preserves reference images across field shapes", func(t *testing.T) {
		body := []byte(`{
			"model":"gpt-image-2.6-sunburst",
			"prompt":"keep the original sticker design",
			"images":[
				{"image_url":"https://example.com/a.png"},
				"https://example.com/b.png",
				{"image_url":{"url":"https://example.com/c.webp"}},
				{"url":"https://example.com/d.jpg"},
				{"b64_json":"` + tinyPNGB64 + `"}
			],
			"reference_images":["https://example.com/ref.png"],
			"input_image":{"url":"https://example.com/in.png"}
		}`)
		c, _ := newOpenAIImagesTestContext(t, body)
		parsed, err := svc.ParseOpenAIImagesRequest(c, body)
		require.NoError(t, err)
		require.Equal(t, []string{
			"https://example.com/a.png",
			"https://example.com/b.png",
			"https://example.com/c.webp",
			"https://example.com/d.jpg",
			"data:image/png;base64," + tinyPNGB64,
			"https://example.com/ref.png",
			"https://example.com/in.png",
		}, parsed.InputImageURLs)
	})

	t.Run("edits endpoint accepts string array and nested image_url and mask aliases", func(t *testing.T) {
		body := []byte(`{
			"model":"gpt-image-2.6",
			"prompt":"keep sticker letters",
			"images":["https://example.com/sticker.png"],
			"mask":{"image_url":{"url":"https://example.com/mask.png"}}
		}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req

		parsed, err := svc.ParseOpenAIImagesRequest(c, body)
		require.NoError(t, err)
		require.Equal(t, []string{"https://example.com/sticker.png"}, parsed.InputImageURLs)
		require.Equal(t, "https://example.com/mask.png", parsed.MaskImageURL)
		require.True(t, parsed.HasMask)
	})

	t.Run("edits endpoint still rejects file_id and missing images", func(t *testing.T) {
		for _, tc := range []struct {
			body string
			want string
		}{
			{`{"model":"gpt-image-2","prompt":"edit","images":[{"file_id":"file_123"}]}`, "images[].file_id is not supported"},
			{`{"model":"gpt-image-2","prompt":"edit","images":["https://example.com/a.png"],"mask":{"file_id":"file_mask"}}`, "mask.file_id is not supported"},
			{`{"model":"gpt-image-2","prompt":"edit"}`, "images[].image_url is required"},
		} {
			req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader([]byte(tc.body)))
			req.Header.Set("Content-Type", "application/json")
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = req

			_, err := svc.ParseOpenAIImagesRequest(c, []byte(tc.body))
			require.ErrorContains(t, err, tc.want)
		}
	})
}

func TestParseOpenAIImagesRequest_MultipartAliasesFilenameLessAndOversize(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &OpenAIGatewayService{}

	t.Run("accepts images[] reference_images[] filename-less URL and raw binary image parts", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("model", "gpt-image-2.6-sunburst"))
		require.NoError(t, w.WriteField("prompt", "recolor sticker"))

		// File upload using alias field name images[]
		h1 := make(textproto.MIMEHeader)
		h1.Set("Content-Disposition", `form-data; name="images[]"; filename="ref1.png"`)
		h1.Set("Content-Type", "image/png")
		p1, err := w.CreatePart(h1)
		require.NoError(t, err)
		_, err = p1.Write(testTinyPNGBytes)
		require.NoError(t, err)

		// File upload using alias field name reference_images[0]
		h2 := make(textproto.MIMEHeader)
		h2.Set("Content-Disposition", `form-data; name="reference_images[0]"; filename="ref2.png"`)
		h2.Set("Content-Type", "image/png")
		p2, err := w.CreatePart(h2)
		require.NoError(t, err)
		_, err = p2.Write(testTinyPNGBytes)
		require.NoError(t, err)

		// Filename-less raw binary image part
		h3 := make(textproto.MIMEHeader)
		h3.Set("Content-Disposition", `form-data; name="input_image"`)
		p3, err := w.CreatePart(h3)
		require.NoError(t, err)
		_, err = p3.Write(testTinyPNGBytes)
		require.NoError(t, err)

		// Filename-less URL and mask fields
		require.NoError(t, w.WriteField("image", "https://example.com/url-ref.png"))
		require.NoError(t, w.WriteField("mask", "https://example.com/mask-ref.png"))
		require.NoError(t, w.Close())

		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(buf.Bytes()))
		req.Header.Set("Content-Type", w.FormDataContentType())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req

		parsed, err := svc.ParseOpenAIImagesRequest(c, buf.Bytes())
		require.NoError(t, err)
		require.Len(t, parsed.Uploads, 3)
		require.Equal(t, []string{"https://example.com/url-ref.png"}, parsed.InputImageURLs)
		require.Equal(t, "https://example.com/mask-ref.png", parsed.MaskImageURL)
		require.True(t, parsed.HasMask)
	})

	t.Run("rejects oversized multipart upload instead of silently truncating", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("model", "gpt-image-2.6"))
		require.NoError(t, w.WriteField("prompt", "edit huge image"))
		part, err := w.CreateFormFile("image", "huge.png")
		require.NoError(t, err)
		oversized := make([]byte, openAIImageMaxUploadPartSize+1)
		copy(oversized, testTinyPNGBytes)
		_, err = part.Write(oversized)
		require.NoError(t, err)
		require.NoError(t, w.Close())

		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(buf.Bytes()))
		req.Header.Set("Content-Type", w.FormDataContentType())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req

		_, err = svc.ParseOpenAIImagesRequest(c, buf.Bytes())
		require.ErrorContains(t, err, "exceeds maximum size")
	})
}

func TestBuildOpenAIImagesOAuthAndResponses_PreservesRefImagesFromGenerations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{
		"model":"gpt-image-2.6-sunburst",
		"prompt":"keep the original sticker artwork",
		"images":[{"image_url":"https://example.com/sticker.png"}],
		"response_format":"b64_json"
	}`)
	c, rec := newOpenAIImagesTestContext(t, body)

	bridgeSSE := "data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"ig_1\",\"type\":\"image_generation_call\",\"result\":\"aW1hZ2U=\",\"output_format\":\"png\"}}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000010,\"tool_usage\":{\"image_gen\":{\"images\":1}},\"output\":[]}}\n\n" +
		"data: [DONE]\n\n"
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"not found"}}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(bridgeSSE)),
		},
	}}
	svc := newOpenAIImagesTestService(upstream)
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	result, err := svc.ForwardImages(context.Background(), c, newDirectImagesOAuthAccount(), body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, upstream.requests, 2)

	// Attempt 1: Codex direct must switch to /images/edits and carry images[] instead of dropping them.
	require.Equal(t, "/backend-api/codex/images/edits", upstream.requests[0].URL.Path)
	require.Equal(t, "https://example.com/sticker.png", gjson.GetBytes(upstream.bodies[0], "images.0.image_url").String())

	// Attempt 2: 404 fallback to Responses bridge must preserve input_image and use action="edit".
	require.Equal(t, chatgptCodexURL, upstream.requests[1].URL.String())
	require.Equal(t, "edit", gjson.GetBytes(upstream.bodies[1], "tools.0.action").String())
	require.Equal(t, "input_image", gjson.GetBytes(upstream.bodies[1], "input.0.content.1.type").String())
	require.Equal(t, "https://example.com/sticker.png", gjson.GetBytes(upstream.bodies[1], "input.0.content.1.image_url").String())
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestForwardOpenAIImagesAPIKey_PassthroughUnchangedModelMultipart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var rawBuf bytes.Buffer
	w := multipart.NewWriter(&rawBuf)
	require.NoError(t, w.SetBoundary("custom-original-boundary-12345"))
	require.NoError(t, w.WriteField("model", "gpt-image-2.6"))
	require.NoError(t, w.WriteField("prompt", "keep original bytes"))
	p, err := w.CreateFormFile("image", "sticker.png")
	require.NoError(t, err)
	_, err = p.Write(testTinyPNGBytes)
	require.NoError(t, err)
	require.NoError(t, w.Close())

	rawBody := rawBuf.Bytes()
	rawCT := w.FormDataContentType()

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(rawBody))
	req.Header.Set("Content-Type", rawCT)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req
	c.Set("api_key", &APIKey{ID: 7})

	recorder := &httpUpstreamRecorder{resp: openAIImagesJSONResponse()}
	svc := newOpenAIImagesTestService(recorder)
	account := &Account{
		ID:          28,
		Name:        "relay-image",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key", "base_url": "https://api.openai.com/v1"},
	}

	parsed, err := svc.ParseOpenAIImagesRequest(c, rawBody)
	require.NoError(t, err)
	_, err = svc.ForwardImages(context.Background(), c, account, rawBody, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, recorder.lastReq)
	require.Equal(t, rawCT, recorder.lastReq.Header.Get("Content-Type"))
	require.Equal(t, rawBody, recorder.lastBody, "unchanged multipart model must pass through verbatim without re-serialization")
}

func TestConvertClaudeMessagesToGeminiGenerateContent_PreservesURLAndBase64Images(t *testing.T) {
	tinyPNGB64 := base64.StdEncoding.EncodeToString(testTinyPNGBytes)
	claudeReq := map[string]any{
		"model": "gemini-2.5-flash-image",
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "edit sticker"},
					map[string]any{"type": "image", "source": map[string]any{
						"type": "url",
						"url":  "https://example.com/sticker.png",
					}},
					map[string]any{"type": "image", "source": map[string]any{
						"type": "url",
						"url":  "data:image/png;base64," + tinyPNGB64,
					}},
					map[string]any{"type": "image", "source": map[string]any{
						"type": "base64",
						"data": tinyPNGB64, // omitted media_type must be sniffed, not dropped
					}},
				},
			},
		},
	}
	raw, err := json.Marshal(claudeReq)
	require.NoError(t, err)

	out, err := convertClaudeMessagesToGeminiGenerateContent(raw)
	require.NoError(t, err)

	require.Equal(t, int64(4), gjson.GetBytes(out, "contents.0.parts.#").Int())
	require.Equal(t, "https://example.com/sticker.png", gjson.GetBytes(out, "contents.0.parts.1.fileData.fileUri").String())
	require.Equal(t, "image/png", gjson.GetBytes(out, "contents.0.parts.1.fileData.mimeType").String())
	require.Equal(t, "image/png", gjson.GetBytes(out, "contents.0.parts.2.inlineData.mimeType").String())
	require.Equal(t, tinyPNGB64, gjson.GetBytes(out, "contents.0.parts.2.inlineData.data").String())
	require.Equal(t, "image/png", gjson.GetBytes(out, "contents.0.parts.3.inlineData.mimeType").String())
	require.Equal(t, tinyPNGB64, gjson.GetBytes(out, "contents.0.parts.3.inlineData.data").String())

	// Unsafe URL schemes and empty/malformed data URIs must be dropped, never written into fileData.fileUri.
	unsafeReq := map[string]any{
		"model": "gemini-2.5-flash-image",
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "only text survives"},
					map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": "file:///etc/passwd"}},
					map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": "javascript:alert(1)"}},
					map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": "data:image/png;base64,"}},
				},
			},
		},
	}
	unsafeRaw, err := json.Marshal(unsafeReq)
	require.NoError(t, err)
	unsafeOut, err := convertClaudeMessagesToGeminiGenerateContent(unsafeRaw)
	require.NoError(t, err)
	require.Equal(t, int64(1), gjson.GetBytes(unsafeOut, "contents.0.parts.#").Int())
	require.Equal(t, "only text survives", gjson.GetBytes(unsafeOut, "contents.0.parts.0.text").String())

	// tool_result containing an image block preserves both functionResponse text and the image part.
	toolReq := map[string]any{
		"model": "gemini-2.5-flash-image",
		"messages": []any{
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "tool_use", "id": "call_1", "name": "load_img", "input": map[string]any{}},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":        "tool_result",
						"tool_use_id": "call_1",
						"content": []any{
							map[string]any{"type": "text", "text": "loaded"},
							map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": "https://example.com/tool-ref.png"}},
						},
					},
				},
			},
		},
	}
	toolRaw, err := json.Marshal(toolReq)
	require.NoError(t, err)
	toolOut, err := convertClaudeMessagesToGeminiGenerateContent(toolRaw)
	require.NoError(t, err)
	require.Equal(t, int64(2), gjson.GetBytes(toolOut, "contents.1.parts.#").Int())
	require.Equal(t, "loaded", gjson.GetBytes(toolOut, "contents.1.parts.0.functionResponse.response.content").String())
	require.Equal(t, "https://example.com/tool-ref.png", gjson.GetBytes(toolOut, "contents.1.parts.1.fileData.fileUri").String())

	// Extensionless HTTP(S) URLs always get a valid mimeType (explicit media_type first, then image/jpeg default for Vertex),
	// and empty-MIME data:;base64,<payload> URIs strip the prefix and sniff real MIME in both base64 and url sources.
	edgeReq := map[string]any{
		"model": "gemini-2.5-flash-image",
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "image", "source": map[string]any{
						"type": "url",
						"url":  "https://example.com/render?id=123",
					}},
					map[string]any{"type": "image", "source": map[string]any{
						"type":       "url",
						"url":        "https://example.com/render?id=456",
						"media_type": "image/webp",
					}},
					map[string]any{"type": "image", "source": map[string]any{
						"type": "base64",
						"data": "data:;base64," + tinyPNGB64,
					}},
					map[string]any{"type": "image", "source": map[string]any{
						"type": "url",
						"url":  "data:;base64," + tinyPNGB64,
					}},
					map[string]any{"type": "image", "source": map[string]any{
						"type": "base64",
						"data": "data:;base64,",
					}},
				},
			},
		},
	}
	edgeRaw, err := json.Marshal(edgeReq)
	require.NoError(t, err)
	edgeOut, err := convertClaudeMessagesToGeminiGenerateContent(edgeRaw)
	require.NoError(t, err)
	require.Equal(t, int64(4), gjson.GetBytes(edgeOut, "contents.0.parts.#").Int())
	require.Equal(t, "https://example.com/render?id=123", gjson.GetBytes(edgeOut, "contents.0.parts.0.fileData.fileUri").String())
	require.Equal(t, "image/jpeg", gjson.GetBytes(edgeOut, "contents.0.parts.0.fileData.mimeType").String())
	require.Equal(t, "https://example.com/render?id=456", gjson.GetBytes(edgeOut, "contents.0.parts.1.fileData.fileUri").String())
	require.Equal(t, "image/webp", gjson.GetBytes(edgeOut, "contents.0.parts.1.fileData.mimeType").String())
	require.Equal(t, "image/png", gjson.GetBytes(edgeOut, "contents.0.parts.2.inlineData.mimeType").String())
	require.Equal(t, tinyPNGB64, gjson.GetBytes(edgeOut, "contents.0.parts.2.inlineData.data").String())
	require.Equal(t, "image/png", gjson.GetBytes(edgeOut, "contents.0.parts.3.inlineData.mimeType").String())
	require.Equal(t, tinyPNGB64, gjson.GetBytes(edgeOut, "contents.0.parts.3.inlineData.data").String())
}

func TestGeminiNativeOpenAICompat_PreservesMissingMimeInlineDataAndResponseImages(t *testing.T) {
	tinyPNGB64 := base64.StdEncoding.EncodeToString(testTinyPNGBytes)

	t.Run("request preserves inlineData with omitted mimeType and fileData with image URL", func(t *testing.T) {
		body := []byte(`{
			"contents": [{
				"role": "user",
				"parts": [
					{"text": "edit this"},
					{"inlineData": {"data": "` + tinyPNGB64 + `"}},
					{"inline_data": {"data": "data:image/png;base64,` + tinyPNGB64 + `"}},
					{"fileData": {"fileUri": "https://example.com/ref.webp"}}
				]
			}]
		}`)
		got, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash-image", body, false)
		require.NoError(t, err)
		require.Equal(t, int64(4), gjson.GetBytes(got, "messages.0.content.#").Int())
		require.Equal(t, "data:image/png;base64,"+tinyPNGB64, gjson.GetBytes(got, "messages.0.content.1.image_url.url").String())
		require.Equal(t, "data:image/png;base64,"+tinyPNGB64, gjson.GetBytes(got, "messages.0.content.2.image_url.url").String())
		require.Equal(t, "https://example.com/ref.webp", gjson.GetBytes(got, "messages.0.content.3.image_url.url").String())
	})

	t.Run("response extracts string image_url and message.images array", func(t *testing.T) {
		raw := []byte(`{
			"choices":[{
				"message":{
					"role":"assistant",
					"content":[
						{"type":"text","text":"done"},
						{"type":"image_url","image_url":"data:image/png;base64,` + tinyPNGB64 + `"},
						{"type":"image_url","image_url":{"url":"https://example.com/out.png"}}
					],
					"images":[
						{"type":"image_url","image_url":{"url":"data:image/png;base64,` + tinyPNGB64 + `"}}
					]
				},
				"finish_reason":"stop"
			}]
		}`)
		got, _ := chatCompletionsToGeminiNative(raw, "gemini-2.5-flash-image")
		require.Equal(t, int64(4), gjson.GetBytes(got, "candidates.0.content.parts.#").Int())
		require.Equal(t, "image/png", gjson.GetBytes(got, "candidates.0.content.parts.1.inlineData.mimeType").String())
		require.Equal(t, "https://example.com/out.png", gjson.GetBytes(got, "candidates.0.content.parts.2.fileData.fileUri").String())
		require.Equal(t, "image/png", gjson.GetBytes(got, "candidates.0.content.parts.3.inlineData.mimeType").String())
	})

	t.Run("extensionless HTTPS image URL round-trips through response fileData back to request", func(t *testing.T) {
		respRaw := []byte(`{
			"choices":[{
				"message":{
					"role":"assistant",
					"images":["https://example.com/render?id=123"]
				},
				"finish_reason":"stop"
			}]
		}`)
		geminiResp, _ := chatCompletionsToGeminiNative(respRaw, "gemini-2.5-flash-image")
		fileURI := gjson.GetBytes(geminiResp, "candidates.0.content.parts.0.fileData.fileUri").String()
		require.Equal(t, "https://example.com/render?id=123", fileURI)

		// Client replays that exact model part back in next request without mimeType.
		nextReq := []byte(`{
			"contents": [{
				"role": "model",
				"parts": [{"fileData": {"fileUri": "` + fileURI + `"}}]
			}]
		}`)
		chatReq, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash-image", nextReq, false)
		require.NoError(t, err)
		require.Equal(t, "image_url", gjson.GetBytes(chatReq, "messages.0.content.0.type").String())
		require.Equal(t, "https://example.com/render?id=123", gjson.GetBytes(chatReq, "messages.0.content.0.image_url.url").String())

		// Explicitly non-image MIME type on an HTTP(S) URL remains rejected.
		pdfReq := []byte(`{
			"contents": [{
				"role": "user",
				"parts": [{"fileData": {"mimeType": "application/pdf", "fileUri": "https://example.com/doc?id=1"}}]
			}]
		}`)
		_, err = geminiNativeRequestToChatCompletions("gemini-2.5-flash-image", pdfReq, false)
		require.ErrorContains(t, err, "unsupported Gemini fileData reference")
	})

	t.Run("request rejects empty or malformed data URI in fileData even when mimeType is image", func(t *testing.T) {
		for _, badURI := range []string{
			"data:image/png;base64,",
			"data:image/png;base64,   ",
			"data:image/png,not-base64",
			"file:///etc/passwd",
		} {
			body := []byte(`{
				"contents": [{
					"role": "user",
					"parts": [
						{"fileData": {"mimeType": "image/png", "fileUri": "` + badURI + `"}}
					]
				}]
			}`)
			_, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash-image", body, false)
			require.ErrorContains(t, err, "unsupported Gemini fileData reference", "uri=%s", badURI)
		}
	})
}

func TestGrokMedia_MultipartAliasesOversizeAndReferenceImages(t *testing.T) {
	t.Run("multipart image edit keeps uploaded source ahead of reference_images URL", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("model", "grok-imagine-image"))
		require.NoError(t, w.WriteField("prompt", "recolor sticker"))

		h1 := make(textproto.MIMEHeader)
		h1.Set("Content-Disposition", `form-data; name="images[]"; filename="a.png"`)
		h1.Set("Content-Type", "image/png")
		p1, err := w.CreatePart(h1)
		require.NoError(t, err)
		_, err = p1.Write(testTinyPNGBytes)
		require.NoError(t, err)

		require.NoError(t, w.WriteField("reference_images", "https://example.com/ref.png"))
		require.NoError(t, w.Close())

		out, ct, err := prepareGrokMediaForwardBody(GrokMediaEndpointImagesEdits, buf.Bytes(), w.FormDataContentType())
		require.NoError(t, err)
		require.Equal(t, "application/json", ct)
		require.Equal(t, int64(2), gjson.GetBytes(out, "images.#").Int())
		require.True(t, strings.HasPrefix(gjson.GetBytes(out, "image.url").String(), "data:image/png;base64,"))
		require.True(t, strings.HasPrefix(gjson.GetBytes(out, "images.0.url").String(), "data:image/png;base64,"))
		require.Equal(t, "https://example.com/ref.png", gjson.GetBytes(out, "images.1.url").String())
	})

	t.Run("multipart video keeps primary upload ahead of reference_images URL even when URL arrives first", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("model", "grok-imagine-video"))
		require.NoError(t, w.WriteField("prompt", "animate primary frame"))
		// Send reference_images BEFORE primary image upload to verify role precedence.
		require.NoError(t, w.WriteField("reference_images", `"https://example.com/ref-b.png"`))
		h1 := make(textproto.MIMEHeader)
		h1.Set("Content-Disposition", `form-data; name="image"; filename="primary-a.png"`)
		h1.Set("Content-Type", "image/png")
		p1, err := w.CreatePart(h1)
		require.NoError(t, err)
		_, err = p1.Write(testTinyPNGBytes)
		require.NoError(t, err)
		require.NoError(t, w.Close())

		out, ct, err := prepareGrokVideoForwardBody(buf.Bytes(), w.FormDataContentType())
		require.NoError(t, err)
		require.Equal(t, "application/json", ct)
		require.True(t, strings.HasPrefix(gjson.GetBytes(out, "image.url").String(), "data:image/png;base64,"))
		require.Equal(t, "https://example.com/ref-b.png", gjson.GetBytes(out, "reference_images.0.url").String())
	})

	t.Run("multipart video supports URL-only reference_images", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("model", "grok-imagine-video"))
		require.NoError(t, w.WriteField("reference_images", "https://example.com/only-ref.png"))
		require.NoError(t, w.Close())

		out, ct, err := prepareGrokVideoForwardBody(buf.Bytes(), w.FormDataContentType())
		require.NoError(t, err)
		require.Equal(t, "application/json", ct)
		require.Equal(t, "https://example.com/only-ref.png", gjson.GetBytes(out, "image.url").String())
	})

	t.Run("json image edit normalizes reference_images", func(t *testing.T) {
		body := []byte(`{"model":"grok-imagine-image","prompt":"edit","reference_images":["https://example.com/ref1.png"]}`)
		out, ct, err := prepareGrokMediaForwardBody(GrokMediaEndpointImagesEdits, body, "application/json")
		require.NoError(t, err)
		require.Equal(t, "application/json", ct)
		require.Equal(t, "https://example.com/ref1.png", gjson.GetBytes(out, "reference_images.0.url").String())
		require.Equal(t, "image_url", gjson.GetBytes(out, "reference_images.0.type").String())
	})

	t.Run("multipart oversize returns error instead of truncating", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("model", "grok-imagine-image"))
		part, err := w.CreateFormFile("image", "huge.png")
		require.NoError(t, err)
		oversized := make([]byte, openAIImageMaxUploadPartSize+1)
		copy(oversized, testTinyPNGBytes)
		_, err = part.Write(oversized)
		require.NoError(t, err)
		require.NoError(t, w.Close())

		_, _, err = prepareGrokMediaForwardBody(GrokMediaEndpointImagesEdits, buf.Bytes(), w.FormDataContentType())
		require.ErrorContains(t, err, "exceeds maximum size")
	})
}

func TestOpenAIImages_PreservesMultipartMixedOrderUnquotesJSONStringAndNormalizesAPIKeyAliases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &OpenAIGatewayService{}

	t.Run("mixed multipart upload A followed by quoted URL B preserves [A, B] in OAuth direct and Responses bridge", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("model", "gpt-image-2.6-sunburst"))
		require.NoError(t, w.WriteField("prompt", "first image is A, second is B"))
		h1 := make(textproto.MIMEHeader)
		h1.Set("Content-Disposition", `form-data; name="image[]"; filename="first-a.png"`)
		h1.Set("Content-Type", "image/png")
		p1, err := w.CreatePart(h1)
		require.NoError(t, err)
		_, err = p1.Write(testTinyPNGBytes)
		require.NoError(t, err)
		// Quoted JSON string in filename-less image[] and mask parts must be unquoted cleanly.
		require.NoError(t, w.WriteField("image[]", `"https://example.com/second-b.png"`))
		require.NoError(t, w.WriteField("mask", `"https://example.com/mask-quoted.png"`))
		require.NoError(t, w.Close())

		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(buf.Bytes()))
		req.Header.Set("Content-Type", w.FormDataContentType())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req

		parsed, err := svc.ParseOpenAIImagesRequest(c, buf.Bytes())
		require.NoError(t, err)
		require.Equal(t, "https://example.com/mask-quoted.png", parsed.MaskImageURL)

		directBody, targetURL, err := buildOpenAIImagesOAuthPayload(parsed, "gpt-image-2.6-sunburst")
		require.NoError(t, err)
		require.Equal(t, "https://chatgpt.com/backend-api/codex/images/edits", targetURL)
		require.True(t, strings.HasPrefix(gjson.GetBytes(directBody, "images.0.image_url").String(), "data:image/png;base64,"))
		require.Equal(t, "https://example.com/second-b.png", gjson.GetBytes(directBody, "images.1.image_url").String())
		require.Equal(t, "https://example.com/mask-quoted.png", gjson.GetBytes(directBody, "mask.image_url").String())

		bridgeBody, err := buildOpenAIImagesResponsesRequest(parsed, "gpt-image-2.6-sunburst")
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(gjson.GetBytes(bridgeBody, "input.0.content.1.image_url").String(), "data:image/png;base64,"))
		require.Equal(t, "https://example.com/second-b.png", gjson.GetBytes(bridgeBody, "input.0.content.2.image_url").String())
		require.Equal(t, "https://example.com/mask-quoted.png", gjson.GetBytes(bridgeBody, "tools.0.input_image_mask.image_url").String())
	})

	t.Run("API-key JSON edit normalizes reference_images and string mask on both official and custom relay", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			baseURL string
			wantURL string
		}{
			{name: "official openai", baseURL: "https://api.openai.com/v1", wantURL: "https://api.openai.com/v1/images/edits"},
			{name: "custom relay", baseURL: "https://relay.example.test/v1", wantURL: "https://relay.example.test/v1/images/edits"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				body := []byte(`{"model":"gpt-image-2.6","prompt":"edit sticker","reference_images":["https://example.com/ref.png"],"mask":"https://example.com/mask.png"}`)
				req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = req
				c.Set("api_key", &APIKey{ID: 9})

				recorder := &httpUpstreamRecorder{resp: openAIImagesJSONResponse()}
				apiSvc := newOpenAIImagesTestService(recorder)
				account := &Account{
					ID:          29,
					Name:        "relay-image",
					Platform:    PlatformOpenAI,
					Type:        AccountTypeAPIKey,
					Credentials: map[string]any{"api_key": "test-key", "base_url": tc.baseURL},
				}
				parsed, err := apiSvc.ParseOpenAIImagesRequest(c, body)
				require.NoError(t, err)
				_, err = apiSvc.ForwardImages(context.Background(), c, account, body, parsed, "")
				require.NoError(t, err)
				require.NotNil(t, recorder.lastReq)
				require.Equal(t, tc.wantURL, recorder.lastReq.URL.String())
				require.Equal(t, "https://example.com/ref.png", gjson.GetBytes(recorder.lastBody, "images.0.image_url").String())
				require.Equal(t, "https://example.com/mask.png", gjson.GetBytes(recorder.lastBody, "mask.image_url").String())
				require.False(t, gjson.GetBytes(recorder.lastBody, "reference_images").Exists())
			})
		}
	})

	t.Run("API-key generations with reference images routes to edits on official OpenAI and preserves verbatim body on custom relay", func(t *testing.T) {
		body := []byte(`{"model":"gpt-image-2.6","prompt":"keep sticker","reference_images":["https://example.com/ref.png"]}`)

		// 1. Official OpenAI: switch to /v1/images/edits and normalize reference_images -> images[].image_url.
		reqOfficial := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
		reqOfficial.Header.Set("Content-Type", "application/json")
		cOfficial, _ := gin.CreateTestContext(httptest.NewRecorder())
		cOfficial.Request = reqOfficial
		cOfficial.Set("api_key", &APIKey{ID: 10})

		recOfficial := &httpUpstreamRecorder{resp: openAIImagesJSONResponse()}
		svcOfficial := newOpenAIImagesTestService(recOfficial)
		accOfficial := &Account{
			ID:          30,
			Name:        "official-openai",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key", "base_url": "https://api.openai.com/v1"},
		}
		parsedOfficial, err := svcOfficial.ParseOpenAIImagesRequest(cOfficial, body)
		require.NoError(t, err)
		_, err = svcOfficial.ForwardImages(context.Background(), cOfficial, accOfficial, body, parsedOfficial, "")
		require.NoError(t, err)
		require.NotNil(t, recOfficial.lastReq)
		require.Equal(t, "https://api.openai.com/v1/images/edits", recOfficial.lastReq.URL.String())
		require.Equal(t, "https://example.com/ref.png", gjson.GetBytes(recOfficial.lastBody, "images.0.image_url").String())
		require.False(t, gjson.GetBytes(recOfficial.lastBody, "reference_images").Exists())

		// 2. Custom relay: keep /v1/images/generations and forward client's JSON body untouched.
		reqRelay := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
		reqRelay.Header.Set("Content-Type", "application/json")
		cRelay, _ := gin.CreateTestContext(httptest.NewRecorder())
		cRelay.Request = reqRelay
		cRelay.Set("api_key", &APIKey{ID: 11})

		recRelay := &httpUpstreamRecorder{resp: openAIImagesJSONResponse()}
		svcRelay := newOpenAIImagesTestService(recRelay)
		accRelay := &Account{
			ID:          31,
			Name:        "custom-relay",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key", "base_url": "https://relay.example.test/v1"},
		}
		parsedRelay, err := svcRelay.ParseOpenAIImagesRequest(cRelay, body)
		require.NoError(t, err)
		_, err = svcRelay.ForwardImages(context.Background(), cRelay, accRelay, body, parsedRelay, "")
		require.NoError(t, err)
		require.NotNil(t, recRelay.lastReq)
		require.Equal(t, "https://relay.example.test/v1/images/generations", recRelay.lastReq.URL.String())
		require.Equal(t, string(body), string(recRelay.lastBody))
	})

	t.Run("API-key canonical JSON edit passes through byte for byte", func(t *testing.T) {
		body := []byte(`{"model":"gpt-image-2.6",  "prompt":"keep raw", "images":[{"image_url":"https://example.com/a.png"}]}`)
		parsed := &OpenAIImagesRequest{
			Endpoint:       openAIImagesEditsEndpoint,
			Model:          "gpt-image-2.6",
			ExplicitModel:  true,
			InputImageURLs: []string{"https://example.com/a.png"},
		}
		out, err := normalizeOpenAIImagesAPIKeyJSONImageRefs(body, parsed)
		require.NoError(t, err)
		require.Equal(t, string(body), string(out))
	})

	t.Run("official OpenAI multipart generations rejects URL text fields before upstream and forwards file uploads to edits", func(t *testing.T) {
		accOfficial := &Account{
			ID:          32,
			Name:        "official-openai",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key", "base_url": "https://api.openai.com/v1"},
		}

		// 1. Multipart URL text field on /v1/images/generations -> 400 before upstream.
		var urlBuf bytes.Buffer
		wURL := multipart.NewWriter(&urlBuf)
		require.NoError(t, wURL.WriteField("model", "gpt-image-2.6"))
		require.NoError(t, wURL.WriteField("prompt", "keep sticker"))
		require.NoError(t, wURL.WriteField("reference_images", "https://example.com/ref.png"))
		require.NoError(t, wURL.Close())

		reqURL := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(urlBuf.Bytes()))
		reqURL.Header.Set("Content-Type", wURL.FormDataContentType())
		recURL := httptest.NewRecorder()
		cURL, _ := gin.CreateTestContext(recURL)
		cURL.Request = reqURL
		cURL.Set("api_key", &APIKey{ID: 12})

		upstreamURL := &httpUpstreamRecorder{resp: openAIImagesJSONResponse()}
		svcURL := newOpenAIImagesTestService(upstreamURL)
		parsedURL, err := svcURL.ParseOpenAIImagesRequest(cURL, urlBuf.Bytes())
		require.NoError(t, err)
		res, err := svcURL.ForwardImages(context.Background(), cURL, accOfficial, urlBuf.Bytes(), parsedURL, "")
		require.Nil(t, res)
		var upErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &upErr)
		require.Equal(t, http.StatusBadRequest, upErr.StatusCode)
		require.Equal(t, http.StatusBadRequest, recURL.Code)
		require.Nil(t, upstreamURL.lastReq, "must fail closed before calling official OpenAI upstream")

		// 2. Multipart URL text field directly on /v1/images/edits -> 400 before upstream as well.
		reqEditURL := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(urlBuf.Bytes()))
		reqEditURL.Header.Set("Content-Type", wURL.FormDataContentType())
		recEditURL := httptest.NewRecorder()
		cEditURL, _ := gin.CreateTestContext(recEditURL)
		cEditURL.Request = reqEditURL
		cEditURL.Set("api_key", &APIKey{ID: 13})

		upstreamEditURL := &httpUpstreamRecorder{resp: openAIImagesJSONResponse()}
		svcEditURL := newOpenAIImagesTestService(upstreamEditURL)
		parsedEditURL, err := svcEditURL.ParseOpenAIImagesRequest(cEditURL, urlBuf.Bytes())
		require.NoError(t, err)
		res, err = svcEditURL.ForwardImages(context.Background(), cEditURL, accOfficial, urlBuf.Bytes(), parsedEditURL, "")
		require.Nil(t, res)
		var editUpErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &editUpErr)
		require.Equal(t, http.StatusBadRequest, editUpErr.StatusCode)
		require.Equal(t, http.StatusBadRequest, recEditURL.Code)
		require.Nil(t, upstreamEditURL.lastReq)

		// 3. Multipart real file upload on /v1/images/generations -> forwards normally to /v1/images/edits.
		var fileBuf bytes.Buffer
		wFile := multipart.NewWriter(&fileBuf)
		require.NoError(t, wFile.WriteField("model", "gpt-image-2.6"))
		require.NoError(t, wFile.WriteField("prompt", "edit uploaded sticker"))
		part, err := wFile.CreateFormFile("image", "sticker.png")
		require.NoError(t, err)
		_, err = part.Write(testTinyPNGBytes)
		require.NoError(t, err)
		require.NoError(t, wFile.Close())

		reqFile := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(fileBuf.Bytes()))
		reqFile.Header.Set("Content-Type", wFile.FormDataContentType())
		cFile, _ := gin.CreateTestContext(httptest.NewRecorder())
		cFile.Request = reqFile
		cFile.Set("api_key", &APIKey{ID: 14})

		upstreamFile := &httpUpstreamRecorder{resp: openAIImagesJSONResponse()}
		svcFile := newOpenAIImagesTestService(upstreamFile)
		parsedFile, err := svcFile.ParseOpenAIImagesRequest(cFile, fileBuf.Bytes())
		require.NoError(t, err)
		res, err = svcFile.ForwardImages(context.Background(), cFile, accOfficial, fileBuf.Bytes(), parsedFile, "")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, upstreamFile.lastReq)
		require.Equal(t, "https://api.openai.com/v1/images/edits", upstreamFile.lastReq.URL.String())
	})

	t.Run("official OpenAI streaming generations->edits translates image_edit.* events to image_generation.* while real edits keeps image_edit.*", func(t *testing.T) {
		accOfficial := &Account{
			ID:          33,
			Name:        "official-openai",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key", "base_url": "https://api.openai.com/v1"},
		}
		upstreamSSE := ": keepalive\n" +
			"event: image_edit.partial_image\n" +
			"data: {\"type\":\"image_edit.partial_image\",\n" +
			"data: \"partial_image_index\":0,\"b64_json\":\"cGFydA==\"}\n\n" +
			"event: image_edit.completed\n" +
			"data: {\"type\":\"image_edit.completed\",\"b64_json\":\"aW1hZ2U=\",\"usage\":{\"input_tokens\":101,\"output_tokens\":202,\"output_tokens_details\":{\"image_tokens\":202}}}\n\n" +
			"data: [DONE]\n\n"

		// 1. /v1/images/generations + reference_images + stream=true -> routes to /v1/images/edits and translates events back to image_generation.*
		genBody := []byte(`{"model":"gpt-image-2.6","prompt":"keep sticker","stream":true,"reference_images":["https://example.com/ref.png"]}`)
		reqGen := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(genBody))
		reqGen.Header.Set("Content-Type", "application/json")
		recGen := httptest.NewRecorder()
		cGen, _ := gin.CreateTestContext(recGen)
		cGen.Request = reqGen
		cGen.Set("api_key", &APIKey{ID: 15})

		upstreamGen := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(upstreamSSE)),
		}}
		svcGen := newOpenAIImagesTestService(upstreamGen)
		parsedGen, err := svcGen.ParseOpenAIImagesRequest(cGen, genBody)
		require.NoError(t, err)
		resGen, err := svcGen.ForwardImages(context.Background(), cGen, accOfficial, genBody, parsedGen, "")
		require.NoError(t, err)
		require.NotNil(t, resGen)
		require.Equal(t, "https://api.openai.com/v1/images/edits", upstreamGen.lastReq.URL.String())
		require.Equal(t, 1, resGen.ImageCount)
		require.Equal(t, 101, resGen.Usage.InputTokens)
		require.Equal(t, 202, resGen.Usage.ImageOutputTokens)

		genOut := recGen.Body.String()
		require.Contains(t, genOut, ": keepalive\n")
		require.Contains(t, genOut, "event: image_generation.partial_image\n")
		require.Contains(t, genOut, "data: {\"type\":\"image_generation.partial_image\",\"partial_image_index\":0,\"b64_json\":\"cGFydA==\"}\n\n")
		require.Contains(t, genOut, "event: image_generation.completed\n")
		require.Contains(t, genOut, `"type":"image_generation.completed"`)
		require.Contains(t, genOut, "data: [DONE]\n\n")
		require.NotContains(t, genOut, "image_edit.")

		// 2. Real /v1/images/edits + stream=true keeps image_edit.* untouched.
		editBody := []byte(`{"model":"gpt-image-2.6","prompt":"edit sticker","stream":true,"images":[{"image_url":"https://example.com/ref.png"}]}`)
		reqEdit := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(editBody))
		reqEdit.Header.Set("Content-Type", "application/json")
		recEdit := httptest.NewRecorder()
		cEdit, _ := gin.CreateTestContext(recEdit)
		cEdit.Request = reqEdit
		cEdit.Set("api_key", &APIKey{ID: 16})

		upstreamEdit := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(upstreamSSE)),
		}}
		svcEdit := newOpenAIImagesTestService(upstreamEdit)
		parsedEdit, err := svcEdit.ParseOpenAIImagesRequest(cEdit, editBody)
		require.NoError(t, err)
		resEdit, err := svcEdit.ForwardImages(context.Background(), cEdit, accOfficial, editBody, parsedEdit, "")
		require.NoError(t, err)
		require.NotNil(t, resEdit)
		require.Equal(t, 1, resEdit.ImageCount)
		editOut := recEdit.Body.String()
		require.Contains(t, editOut, "event: image_edit.partial_image\n")
		require.Contains(t, editOut, "event: image_edit.completed\n")
		require.NotContains(t, editOut, "image_generation.")
	})
}
