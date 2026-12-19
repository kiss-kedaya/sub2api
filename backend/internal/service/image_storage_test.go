package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

// pngBytes is a real 1x1 PNG image so both http.DetectContentType and
// image.DecodeConfig validate it cleanly.
var pngBytes = func() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.NRGBA{R: 12, G: 34, B: 56, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}()

var jpegBytes = func() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 100, G: 150, B: 200, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		panic(err)
	}
	return buf.Bytes()
}()

var gifBytes = func() []byte {
	img := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black, color.White})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		panic(err)
	}
	return buf.Bytes()
}()

// webpBytes is a minimal valid lossless 1x1 WebP (VP8L) image.
var webpBytes = func() []byte {
	raw, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAAAAAAfQ//73v/+BiOh/AAA=")
	if err != nil {
		panic(err)
	}
	return raw
}()

type savedImage struct {
	key         string
	contentType string
	data        []byte
}

type fakeImageStorage struct {
	saved []savedImage
	url   string
	err   error
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func (f *fakeImageStorage) Save(_ context.Context, key, contentType string, data []byte) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.saved = append(f.saved, savedImage{key: key, contentType: contentType, data: append([]byte(nil), data...)})
	if f.url != "" {
		return f.url, nil
	}
	return "https://cdn.test/" + key, nil
}

func TestImageResultUploaderRewritesB64JSON(t *testing.T) {
	storage := &fakeImageStorage{}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)

	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	result := json.RawMessage(`{"created":1,"data":[{"b64_json":"` + b64 + `","revised_prompt":"a cat"}]}`)

	out, err := uploader.Rewrite(context.Background(), "imgtask_abc", result)
	require.NoError(t, err)

	require.Len(t, storage.saved, 1)
	require.Equal(t, "images/imgtask_abc-0.png", storage.saved[0].key)
	require.Equal(t, "image/png", storage.saved[0].contentType)
	require.Equal(t, pngBytes, storage.saved[0].data)

	var parsed struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(out, &parsed))
	require.Len(t, parsed.Data, 1)
	require.JSONEq(t, `"https://cdn.test/images/imgtask_abc-0.png"`, string(parsed.Data[0]["url"]))
	_, hasB64 := parsed.Data[0]["b64_json"]
	require.False(t, hasB64, "b64_json must be stripped after offload")
	require.JSONEq(t, `"a cat"`, string(parsed.Data[0]["revised_prompt"]), "unrelated fields preserved")
}

func TestImageResultUploaderRewritesURL(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	defer upstream.Close()

	storage := &fakeImageStorage{}
	uploader := NewImageResultUploader(storage, "images/", 0, upstream.Client())

	result := json.RawMessage(`{"created":1,"data":[{"url":"` + upstream.URL + `/pic.png"}]}`)
	out, err := uploader.Rewrite(context.Background(), "imgtask_xyz", result)
	require.NoError(t, err)

	require.Len(t, storage.saved, 1)
	require.Equal(t, pngBytes, storage.saved[0].data)
	require.Equal(t, "image/png", storage.saved[0].contentType)

	var parsed struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(out, &parsed))
	require.JSONEq(t, `"https://cdn.test/images/imgtask_xyz-0.png"`, string(parsed.Data[0]["url"]))
}

func TestImageResultUploaderRewritesImageDataURLWithoutHTTP(t *testing.T) {
	httpCalls := 0
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		httpCalls++
		return nil, errors.New("HTTP must not be called for data URLs")
	})}
	storage := &fakeImageStorage{}
	uploader := NewImageResultUploader(storage, "images/", 0, client)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	result := json.RawMessage(`{"data":[{"url":"DATA:image/jpeg;name=photo.jpg;BaSe64,` + b64 + `","revised_prompt":"kept"}]}`)

	out, err := uploader.Rewrite(context.Background(), "imgtask_data", result)
	require.NoError(t, err)
	require.Zero(t, httpCalls)
	require.Len(t, storage.saved, 1)
	require.Equal(t, pngBytes, storage.saved[0].data)
	require.Equal(t, "image/png", storage.saved[0].contentType, "detected bytes take precedence over a conflicting declaration")
	require.Equal(t, "images/imgtask_data-0.png", storage.saved[0].key)

	var parsed struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(out, &parsed))
	require.JSONEq(t, `"https://cdn.test/images/imgtask_data-0.png"`, string(parsed.Data[0]["url"]))
	require.JSONEq(t, `"kept"`, string(parsed.Data[0]["revised_prompt"]))
}

func TestImageResultUploaderDataURLValidation(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr string
	}{
		{name: "missing comma", url: "data:image/png;base64", wantErr: "missing comma"},
		{name: "non image", url: "data:text/plain;base64,aGVsbG8=", wantErr: "is not an image"},
		{name: "non base64", url: "data:image/png,raw", wantErr: "not base64"},
		{name: "invalid base64", url: "data:image/png;base64,%%%", wantErr: "base64 payload"},
		{name: "invalid media type", url: "data:image/png;bad parameter;base64,aGVsbG8=", wantErr: "invalid media type"},
		{name: "parameter after base64", url: "data:image/png;base64;name=photo.png,aGVsbG8=", wantErr: "base64 marker must be the final header token"},
		{name: "duplicate base64 marker", url: "data:image/png;base64;base64,aGVsbG8=", wantErr: "duplicate base64 marker"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			httpCalls := 0
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				httpCalls++
				return nil, errors.New("HTTP must not be called for data URLs")
			})}
			uploader := NewImageResultUploader(&fakeImageStorage{}, "images/", 0, client)
			result, err := json.Marshal(map[string]any{"data": []map[string]string{{"url": tt.url}}})
			require.NoError(t, err)

			_, err = uploader.Rewrite(context.Background(), "imgtask_bad", result)
			require.ErrorContains(t, err, tt.wantErr)
			require.Zero(t, httpCalls)
		})
	}
}

func TestImageResultUploaderRejectsOversizedImageDataURL(t *testing.T) {
	storage := &fakeImageStorage{}
	uploader := NewImageResultUploader(storage, "images/", 3, nil)
	payload := base64.StdEncoding.EncodeToString([]byte("four"))
	result := json.RawMessage(`{"data":[{"url":"data:image/png;base64,` + payload + `"}]}`)

	_, err := uploader.Rewrite(context.Background(), "imgtask_large", result)
	require.ErrorContains(t, err, "decoded image data URL exceeds 3 bytes")
	require.Empty(t, storage.saved)
}

func TestImageResultUploaderB64JSONTakesPrecedenceOverDataURL(t *testing.T) {
	storage := &fakeImageStorage{}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	result := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `","url":"data:text/plain,not-an-image"}]}`)

	_, err := uploader.Rewrite(context.Background(), "imgtask_precedence", result)
	require.NoError(t, err)
	require.Len(t, storage.saved, 1)
	require.Equal(t, pngBytes, storage.saved[0].data)
}

func TestImageResultUploaderPropagatesStorageError(t *testing.T) {
	storage := &fakeImageStorage{err: errors.New("bucket unreachable")}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)

	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	result := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `"}]}`)

	_, err := uploader.Rewrite(context.Background(), "imgtask_err", result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "bucket unreachable")
}

func TestImageResultUploaderNilStoragePassthrough(t *testing.T) {
	var uploader *ImageResultUploader
	result := json.RawMessage(`{"data":[{"url":"https://example.test/x.png"}]}`)
	out, err := uploader.Rewrite(context.Background(), "imgtask_nil", result)
	require.NoError(t, err)
	require.JSONEq(t, string(result), string(out))
}

func TestImageTaskServiceCompleteOffloadsToStorage(t *testing.T) {
	store := &imageTaskMemoryStore{}
	storage := &fakeImageStorage{}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)
	svc := NewImageTaskServiceWithUploader(store, uploader, time.Hour, time.Minute)
	require.True(t, svc.Enabled())

	owner := ImageTaskOwner{UserID: 1, APIKeyID: 2}
	created, err := svc.Create(context.Background(), owner)
	require.NoError(t, err)

	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	result := json.RawMessage(`{"created":1,"data":[{"b64_json":"` + b64 + `"}]}`)
	require.NoError(t, svc.Complete(context.Background(), created.ID, http.StatusOK, result))

	got, err := svc.Get(context.Background(), owner, created.ID)
	require.NoError(t, err)
	require.Equal(t, ImageTaskStatusCompleted, got.Status)
	require.Equal(t, "https://cdn.test/images/"+created.ID+"-0.png", got.ImageURL)
	require.NotContains(t, string(got.Result), "b64_json", "large base64 must not be persisted to Redis")
	require.Len(t, storage.saved, 1)
}

func TestImageTaskServiceStageBillingOffloadsBeforePrivateCache(t *testing.T) {
	store := &imageTaskMemoryStore{}
	storage := &fakeImageStorage{}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)
	svc := NewImageTaskServiceWithUploader(store, uploader, time.Hour, time.Minute)
	owner := ImageTaskOwner{UserID: 1, APIKeyID: 2}
	created, err := svc.Create(context.Background(), owner)
	require.NoError(t, err)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	result := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `"}]}`)

	require.NoError(t, svc.StageBilling(context.Background(), created.ID, http.StatusOK, result))

	require.Equal(t, ImageTaskStatusBilling, store.task.Status)
	require.Empty(t, store.task.Result)
	require.NotContains(t, string(store.task.PendingResult), "b64_json")
	require.Contains(t, string(store.task.PendingResult), "https://cdn.test/images/"+created.ID+"-0.png")
	public, err := svc.Get(context.Background(), owner, created.ID)
	require.NoError(t, err)
	require.Empty(t, public.Result)
	require.Empty(t, public.ImageURL)
	require.Len(t, storage.saved, 1)
}

func TestImageTaskServiceStageBillingOffloadFailureKeepsProcessing(t *testing.T) {
	store := &imageTaskMemoryStore{}
	storage := &fakeImageStorage{err: errors.New("bucket unreachable")}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)
	svc := NewImageTaskServiceWithUploader(store, uploader, time.Hour, time.Minute)
	owner := ImageTaskOwner{UserID: 1, APIKeyID: 2}
	created, err := svc.Create(context.Background(), owner)
	require.NoError(t, err)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)

	err = svc.StageBilling(context.Background(), created.ID, http.StatusOK,
		json.RawMessage(`{"data":[{"b64_json":"`+b64+`"}]}`))

	require.ErrorContains(t, err, "bucket unreachable")
	require.Equal(t, ImageTaskStatusProcessing, store.task.Status)
	require.Empty(t, store.task.Result, "failed offload must not cache the source result")
	require.Empty(t, storage.saved)
}

type hookImageTaskStore struct {
	*imageTaskMemoryStore
	onCAS func(ctx context.Context, call int, before, after *ImageTaskRecord, ttl time.Duration) (bool, error, bool)
	calls int
}

func (s *hookImageTaskStore) CompareAndSwap(ctx context.Context, before, after *ImageTaskRecord, ttl time.Duration) (bool, error) {
	s.calls++
	if s.onCAS != nil {
		if ok, err, handled := s.onCAS(ctx, s.calls, before, after, ttl); handled {
			return ok, err
		}
	}
	return s.imageTaskMemoryStore.CompareAndSwap(ctx, before, after, ttl)
}

type hookImageStorage struct {
	saveFn func(ctx context.Context, key, contentType string, data []byte) (string, error)
}

func (s *hookImageStorage) Save(ctx context.Context, key, contentType string, data []byte) (string, error) {
	return s.saveFn(ctx, key, contentType, data)
}

func TestImageTaskServiceStageBillingClaimReleaseFailureIsReturned(t *testing.T) {
	releaseErr := errors.New("redis blip")
	base := &imageTaskMemoryStore{}
	store := &hookImageTaskStore{
		imageTaskMemoryStore: base,
		onCAS: func(ctx context.Context, call int, _ *ImageTaskRecord, _ *ImageTaskRecord, _ time.Duration) (bool, error, bool) {
			if call >= 2 {
				require.NoError(t, ctx.Err(), "claim release must not inherit a cancelled caller context")
				return false, releaseErr, true
			}
			return false, nil, false
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	storage := &hookImageStorage{
		saveFn: func(context.Context, string, string, []byte) (string, error) {
			cancel()
			return "", errors.New("bucket unreachable")
		},
	}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)
	svc := NewImageTaskServiceWithUploader(store, uploader, time.Hour, time.Minute)
	created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
	require.NoError(t, err)

	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	err = svc.StageBilling(ctx, created.ID, http.StatusOK, json.RawMessage(`{"data":[{"b64_json":"`+b64+`"}]}`))

	require.ErrorContains(t, err, "bucket unreachable")
	require.ErrorIs(t, err, releaseErr)
	require.NotEmpty(t, base.task.UploadClaim)
	require.Equal(t, ImageTaskStatusProcessing, base.task.Status)
}

func TestImageTaskServiceStageBillingReleasesClaimWhenCallerContextCancelled(t *testing.T) {
	base := &imageTaskMemoryStore{}
	store := &hookImageTaskStore{
		imageTaskMemoryStore: base,
		onCAS: func(ctx context.Context, call int, _ *ImageTaskRecord, _ *ImageTaskRecord, _ time.Duration) (bool, error, bool) {
			if call == 2 {
				require.NoError(t, ctx.Err(), "claim release must use a detached context")
			}
			return false, nil, false
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	storage := &hookImageStorage{
		saveFn: func(context.Context, string, string, []byte) (string, error) {
			cancel()
			return "", errors.New("upload interrupted")
		},
	}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)
	svc := NewImageTaskServiceWithUploader(store, uploader, time.Hour, time.Minute)
	created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
	require.NoError(t, err)

	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	err = svc.StageBilling(ctx, created.ID, http.StatusOK, json.RawMessage(`{"data":[{"b64_json":"`+b64+`"}]}`))

	require.ErrorContains(t, err, "upload interrupted")
	require.Empty(t, base.task.UploadClaim, "claim must be cleared after detached release")
	require.Equal(t, ImageTaskStatusProcessing, base.task.Status)
}

func TestImageTaskServiceStageBillingCASLostReturnsError(t *testing.T) {
	base := &imageTaskMemoryStore{}
	storage := &hookImageStorage{
		saveFn: func(_ context.Context, key, _ string, _ []byte) (string, error) {
			// Simulate owner poll timing out the task after Rewrite succeeds and before StageBilling CAS.
			expired := *base.task
			expired.Status = ImageTaskStatusFailed
			expired.HTTPStatus = http.StatusGatewayTimeout
			expired.UploadClaim = ""
			expired.UploadUntil = 0
			expired.ExecutionUntil = 0
			expired.Error = imageTaskErrorJSON("timeout_error", "image task timed out")
			base.task = &expired
			return "https://cdn.test/" + key, nil
		},
	}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)
	svc := NewImageTaskServiceWithUploader(base, uploader, time.Hour, time.Minute)
	created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
	require.NoError(t, err)

	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	err = svc.StageBilling(context.Background(), created.ID, http.StatusOK, json.RawMessage(`{"data":[{"b64_json":"`+b64+`"}]}`))

	require.ErrorContains(t, err, "changed before billing could be staged")
	require.Equal(t, ImageTaskStatusFailed, base.task.Status)
	require.Equal(t, http.StatusGatewayTimeout, base.task.HTTPStatus)
}

func TestImageTaskServiceCompleteOffloadFailureMarksFailed(t *testing.T) {
	store := &imageTaskMemoryStore{}
	storage := &fakeImageStorage{err: errors.New("bucket unreachable")}
	uploader := NewImageResultUploader(storage, "images/", 0, nil)
	svc := NewImageTaskServiceWithUploader(store, uploader, time.Hour, time.Minute)

	owner := ImageTaskOwner{UserID: 1, APIKeyID: 2}
	created, err := svc.Create(context.Background(), owner)
	require.NoError(t, err)

	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	result := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `"}]}`)
	require.NoError(t, svc.Complete(context.Background(), created.ID, http.StatusOK, result))

	got, err := svc.Get(context.Background(), owner, created.ID)
	require.NoError(t, err)
	require.Equal(t, ImageTaskStatusFailed, got.Status)
	require.Equal(t, http.StatusBadGateway, got.HTTPStatus)
	require.Contains(t, string(got.Error), "object storage")
	require.NotContains(t, string(got.Result), "b64_json", "failed offload must not persist base64 to Redis")
}

func TestImageResultUploaderBlocksSSRFAndLoopbackRedirects(t *testing.T) {
	loopbackHits := 0
	loopback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		loopbackHits++
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	defer loopback.Close()

	storage := &fakeImageStorage{}
	// nil httpClient selects the production outbound-safe default client.
	uploader := NewImageResultUploader(storage, "images/", 0, nil)

	for name, target := range map[string]string{
		"loopback httptest": loopback.URL + "/secret.png",
		"loopback literal":  "http://127.0.0.1:8080/pic.png",
		"aws metadata":      "http://169.254.169.254/latest/meta-data/",
		"cgnat metadata":    "http://100.100.100.200/latest/meta-data/",
		"rfc1918":           "http://10.0.0.1/pic.png",
		"ipv6 loopback":     "http://[::1]:8080/pic.png",
		"file scheme":       "file:///etc/passwd",
	} {
		t.Run(name, func(t *testing.T) {
			result, err := json.Marshal(map[string]any{"data": []map[string]string{{"url": target}}})
			require.NoError(t, err)
			_, err = uploader.Rewrite(context.Background(), "imgtask_ssrf", result)
			require.Error(t, err)
			require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
		})
	}
	require.Zero(t, loopbackHits, "blocked SSRF target must never receive an HTTP request")
	require.Empty(t, storage.saved)

	t.Run("dns resolving to private ip blocked", func(t *testing.T) {
		ctx := urlvalidator.WithResolver(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.20.30.40")}, nil
		})
		result := json.RawMessage(`{"data":[{"url":"https://rebind.example.test/a.png"}]}`)
		_, err := uploader.Rewrite(ctx, "imgtask_rebind", result)
		require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	})

	t.Run("302 redirect to loopback or non-http scheme blocked", func(t *testing.T) {
		defaultClient := defaultImageDownloadHTTPClient()
		require.NotNil(t, defaultClient.CheckRedirect)

		// End-to-end redirect test using defaultClient.CheckRedirect with a stub public transport.
		redirectClient := &http.Client{
			CheckRedirect: defaultClient.CheckRedirect,
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Hostname() == "public.example.test" {
					return &http.Response{
						StatusCode: http.StatusFound,
						Header:     http.Header{"Location": []string{loopback.URL + "/internal.png"}},
						Body:       http.NoBody,
						Request:    req,
					}, nil
				}
				return http.DefaultTransport.RoundTrip(req)
			}),
		}
		ctx := urlvalidator.WithResolver(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://public.example.test/start.png", nil)
		require.NoError(t, err)
		_, err = redirectClient.Do(req)
		require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
		require.Zero(t, loopbackHits, "redirect to loopback must be blocked before dialing")

		// Non-http(s) scheme on redirect hop is also rejected.
		badSchemeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "file:///etc/passwd", nil)
		require.NoError(t, err)
		require.ErrorIs(t, defaultClient.CheckRedirect(badSchemeReq, []*http.Request{req}), urlvalidator.ErrOutboundTargetNotAllowed)
	})
}

func TestImageResultUploaderRejectsSVGAndNonImagesAcrossAllPaths(t *testing.T) {
	svgPayload := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)
	htmlPayload := []byte(`<!DOCTYPE html><html><body><script>alert(1)</script></body></html>`)
	jsonPayload := []byte(`{"secret":"aws-metadata-token"}`)
	polyglotPNG := append([]byte("\x89PNG\r\n\x1a\n"), htmlPayload...)
	// Valid PNG signature + 1x1 IHDR chunk (passes DecodeConfig) followed by HTML, with no IDAT/IEND.
	headerOnlyPNGPolyglot := append(append([]byte(nil), pngBytes[:33]...), htmlPayload...)
	// Valid GIF89a 1x1 logical screen descriptor (passes DecodeConfig) followed by HTML, with no image data.
	headerOnlyGIFPolyglot := append([]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00"), htmlPayload...)
	// Valid PNG signature + IHDR declaring 65535x65535 pixels (4.29B pixel decompression bomb).
	bombPNG := append([]byte(nil), pngBytes[:33]...)
	bombPNG[16], bombPNG[17], bombPNG[18], bombPNG[19] = 0, 0, 0xff, 0xff
	bombPNG[20], bombPNG[21], bombPNG[22], bombPNG[23] = 0, 0, 0xff, 0xff

	t.Run("data URL rejects SVG and spoofed non-images", func(t *testing.T) {
		cases := []struct {
			name string
			url  string
		}{
			{"svg data url", "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(svgPayload)},
			{"svg disguised as png data url", "data:image/png;base64," + base64.StdEncoding.EncodeToString(svgPayload)},
			{"html disguised as png data url", "data:image/png;base64," + base64.StdEncoding.EncodeToString(htmlPayload)},
			{"json disguised as png data url", "data:image/png;base64," + base64.StdEncoding.EncodeToString(jsonPayload)},
			{"png magic prefix polyglot", "data:image/png;base64," + base64.StdEncoding.EncodeToString(polyglotPNG)},
			{"png header-only ihdr polyglot", "data:image/png;base64," + base64.StdEncoding.EncodeToString(headerOnlyPNGPolyglot)},
			{"gif header-only polyglot", "data:image/gif;base64," + base64.StdEncoding.EncodeToString(headerOnlyGIFPolyglot)},
			{"png 65535x65535 decompression bomb", "data:image/png;base64," + base64.StdEncoding.EncodeToString(bombPNG)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				storage := &fakeImageStorage{}
				uploader := NewImageResultUploader(storage, "images/", 0, nil)
				raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"url": tc.url}}})
				require.NoError(t, err)
				_, err = uploader.Rewrite(context.Background(), "imgtask_svg", raw)
				require.Error(t, err)
				require.Empty(t, storage.saved)
			})
		}
	})

	t.Run("b64_json rejects SVG, HTML, JSON, polyglot and oversized payloads", func(t *testing.T) {
		for name, payload := range map[string][]byte{
			"svg":                svgPayload,
			"html":               htmlPayload,
			"json":               jsonPayload,
			"polyglot":           polyglotPNG,
			"header-only png":    headerOnlyPNGPolyglot,
			"header-only gif":    headerOnlyGIFPolyglot,
			"decompression bomb": bombPNG,
		} {
			t.Run(name, func(t *testing.T) {
				storage := &fakeImageStorage{}
				uploader := NewImageResultUploader(storage, "images/", 0, nil)
				raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(payload)}}})
				require.NoError(t, err)
				_, err = uploader.Rewrite(context.Background(), "imgtask_b64_bad", raw)
				require.Error(t, err)
				require.Empty(t, storage.saved)
			})
		}

		// Oversized b64_json is rejected before saving.
		storage := &fakeImageStorage{}
		uploader := NewImageResultUploader(storage, "images/", 8, nil)
		raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(pngBytes)}}})
		require.NoError(t, err)
		_, err = uploader.Rewrite(context.Background(), "imgtask_b64_big", raw)
		require.ErrorContains(t, err, "exceeds 8 bytes")
		require.Empty(t, storage.saved)
	})

	t.Run("HTTP download rejects SVG, HTML, JSON even with spoofed image Content-Type", func(t *testing.T) {
		cases := []struct {
			name        string
			contentType string
			body        []byte
		}{
			{"svg header and body", "image/svg+xml", svgPayload},
			{"svg with spoofed png header", "image/png", svgPayload},
			{"html with spoofed png header", "image/png", htmlPayload},
			{"json with text/plain header", "application/json", jsonPayload},
			{"png magic polyglot", "image/png", polyglotPNG},
			{"png header-only polyglot", "image/png", headerOnlyPNGPolyglot},
			{"gif header-only polyglot", "image/gif", headerOnlyGIFPolyglot},
			{"png decompression bomb", "image/png", bombPNG},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", tc.contentType)
					_, _ = w.Write(tc.body)
				}))
				defer server.Close()

				storage := &fakeImageStorage{}
				uploader := NewImageResultUploader(storage, "images/", 0, server.Client())
				raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"url": server.URL + "/bad"}}})
				require.NoError(t, err)
				_, err = uploader.Rewrite(context.Background(), "imgtask_dl_bad", raw)
				require.Error(t, err)
				require.Empty(t, storage.saved)
			})
		}
	})
}

func TestImageResultUploaderAcceptsValidBitmapFormats(t *testing.T) {
	formats := []struct {
		name     string
		bytes    []byte
		wantMIME string
		wantExt  string
	}{
		{"png", pngBytes, "image/png", ".png"},
		{"jpeg", jpegBytes, "image/jpeg", ".jpg"},
		{"gif", gifBytes, "image/gif", ".gif"},
		{"webp", webpBytes, "image/webp", ".webp"},
	}

	for _, tc := range formats {
		t.Run("b64_json/"+tc.name, func(t *testing.T) {
			storage := &fakeImageStorage{}
			uploader := NewImageResultUploader(storage, "images/", 0, nil)
			raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(tc.bytes)}}})
			require.NoError(t, err)
			_, err = uploader.Rewrite(context.Background(), "imgtask_ok", raw)
			require.NoError(t, err)
			require.Len(t, storage.saved, 1)
			require.Equal(t, tc.wantMIME, storage.saved[0].contentType)
			require.Equal(t, "images/imgtask_ok-0"+tc.wantExt, storage.saved[0].key)
		})

		t.Run("download/"+tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				// Even when upstream sends generic octet-stream, valid bitmap bytes are accepted.
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write(tc.bytes)
			}))
			defer server.Close()

			storage := &fakeImageStorage{}
			uploader := NewImageResultUploader(storage, "images/", 0, server.Client())
			raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"url": server.URL + "/img"}}})
			require.NoError(t, err)
			_, err = uploader.Rewrite(context.Background(), "imgtask_dl_ok", raw)
			require.NoError(t, err)
			require.Len(t, storage.saved, 1)
			require.Equal(t, tc.wantMIME, storage.saved[0].contentType)
			require.Equal(t, "images/imgtask_dl_ok-0"+tc.wantExt, storage.saved[0].key)
		})
	}
}

func TestImageResultUploaderDownloadHardening(t *testing.T) {
	t.Run("rejects embedded userinfo before request", func(t *testing.T) {
		httpCalls := 0
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			httpCalls++
			return nil, errors.New("must not fetch userinfo url")
		})}
		uploader := NewImageResultUploader(&fakeImageStorage{}, "images/", 0, client)
		raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"url": "https://user:pass@example.test/pic.png"}}})
		require.NoError(t, err)
		_, err = uploader.Rewrite(context.Background(), "imgtask_userinfo", raw)
		require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
		require.Zero(t, httpCalls)
	})

	t.Run("rejects control chars and backslash", func(t *testing.T) {
		for _, bad := range []string{
			"https://example.test/pic.png\r\nX-Injected: 1",
			`https://example.test\pic.png`,
		} {
			httpCalls := 0
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				httpCalls++
				return nil, errors.New("must not fetch bad url")
			})}
			uploader := NewImageResultUploader(&fakeImageStorage{}, "images/", 0, client)
			raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"url": bad}}})
			require.NoError(t, err)
			_, err = uploader.Rewrite(context.Background(), "imgtask_ctrl", raw)
			require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
			require.Zero(t, httpCalls)
		}
	})

	t.Run("early rejects oversized content-length without reading body", func(t *testing.T) {
		bodyRead := false
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: 1024,
				Header:        http.Header{"Content-Type": []string{"image/png"}},
				Body: io.NopCloser(&readSentinelReader{
					onRead: func() { bodyRead = true },
				}),
			}, nil
		})}
		uploader := NewImageResultUploader(&fakeImageStorage{}, "images/", 128, client)
		raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"url": "https://example.test/huge.png"}}})
		require.NoError(t, err)
		_, err = uploader.Rewrite(context.Background(), "imgtask_cl", raw)
		require.ErrorContains(t, err, "exceeds 128 bytes")
		require.False(t, bodyRead, "response body must not be read when Content-Length exceeds limit")
	})

	t.Run("default redirect guard rejects userinfo in redirect target", func(t *testing.T) {
		client := defaultImageDownloadHTTPClient()
		prevReq, err := http.NewRequest(http.MethodGet, "https://public.example/a.png", nil)
		require.NoError(t, err)
		nextReq, err := http.NewRequest(http.MethodGet, "https://user:pass@public.example/b.png", nil)
		require.NoError(t, err)
		err = client.CheckRedirect(nextReq, []*http.Request{prevReq})
		require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	})
}

type readSentinelReader struct {
	onRead func()
}

func (r *readSentinelReader) Read([]byte) (int, error) {
	if r.onRead != nil {
		r.onRead()
	}
	return 0, io.EOF
}

func TestImageTaskServiceClaimUploadRejectsExpiredAfterStorageResolve(t *testing.T) {
	for _, stageBilling := range []bool{false, true} {
		name := "complete"
		if stageBilling {
			name = "stage_billing"
		}
		t.Run(name, func(t *testing.T) {
			store := &hookImageTaskStore{imageTaskMemoryStore: &imageTaskMemoryStore{}}
			storage := &fakeImageStorage{}
			uploader := NewImageResultUploader(storage, "images/", 0, nil)
			var svc *ImageTaskService
			svc = NewImageTaskServiceWithResolver(store, func() (*ImageResultUploader, bool) {
				// Simulate storage resolution crossing ExecutionUntil with no poll mutating Redis.
				time.Sleep(50 * time.Millisecond)
				return uploader, true
			}, time.Hour, 25*time.Millisecond)
			owner := ImageTaskOwner{UserID: 1, APIKeyID: 2}
			created, err := svc.Create(context.Background(), owner)
			require.NoError(t, err)
			b64 := base64.StdEncoding.EncodeToString(pngBytes)
			payload := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `"}]}`)

			if stageBilling {
				err = svc.StageBilling(context.Background(), created.ID, http.StatusOK, payload)
				require.ErrorContains(t, err, "timed out")
			} else {
				require.NoError(t, svc.Complete(context.Background(), created.ID, http.StatusOK, payload))
			}
			require.Empty(t, storage.saved, "expired task must never upload")
			got, err := svc.Get(context.Background(), owner, created.ID)
			require.NoError(t, err)
			require.Equal(t, ImageTaskStatusFailed, got.Status)
			require.Equal(t, http.StatusGatewayTimeout, got.HTTPStatus)
		})
	}
}

func TestImageTaskServiceClaimUploadReconcilesLostReply(t *testing.T) {
	for _, stageBilling := range []bool{false, true} {
		name := "complete"
		if stageBilling {
			name = "stage_billing"
		}
		t.Run(name+"_own_claim_proceeds", func(t *testing.T) {
			base := &imageTaskMemoryStore{}
			store := &hookImageTaskStore{
				imageTaskMemoryStore: base,
				onCAS: func(ctx context.Context, call int, before, after *ImageTaskRecord, ttl time.Duration) (bool, error, bool) {
					if call == 1 {
						_, err := base.CompareAndSwap(ctx, before, after, ttl)
						require.NoError(t, err)
						return false, errors.New("lost reply"), true
					}
					return false, nil, false
				},
			}
			storage := &fakeImageStorage{}
			svc := NewImageTaskServiceWithUploader(store, NewImageResultUploader(storage, "images/", 0, nil), time.Hour, time.Minute)
			owner := ImageTaskOwner{UserID: 1, APIKeyID: 2}
			created, err := svc.Create(context.Background(), owner)
			require.NoError(t, err)
			b64 := base64.StdEncoding.EncodeToString(pngBytes)
			payload := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `"}]}`)

			if stageBilling {
				require.NoError(t, svc.StageBilling(context.Background(), created.ID, http.StatusOK, payload))
				require.Equal(t, ImageTaskStatusBilling, base.task.Status)
			} else {
				require.NoError(t, svc.Complete(context.Background(), created.ID, http.StatusOK, payload))
				require.Equal(t, ImageTaskStatusCompleted, base.task.Status)
			}
			require.Len(t, storage.saved, 1)
		})
	}

	t.Run("foreign_claim_rejected", func(t *testing.T) {
		base := &imageTaskMemoryStore{}
		store := &hookImageTaskStore{
			imageTaskMemoryStore: base,
			onCAS: func(_ context.Context, call int, _, _ *ImageTaskRecord, _ time.Duration) (bool, error, bool) {
				if call == 1 {
					other := *base.task
					other.UploadClaim = "other-worker-claim"
					other.UploadUntil = time.Now().Add(time.Minute).UnixMilli()
					base.task = &other
					return false, errors.New("lost reply"), true
				}
				return false, nil, false
			},
		}
		storage := &fakeImageStorage{}
		svc := NewImageTaskServiceWithUploader(store, NewImageResultUploader(storage, "images/", 0, nil), time.Hour, time.Minute)
		created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
		require.NoError(t, err)
		b64 := base64.StdEncoding.EncodeToString(pngBytes)
		err = svc.Complete(context.Background(), created.ID, http.StatusOK, json.RawMessage(`{"data":[{"b64_json":"`+b64+`"}]}`))
		require.ErrorIs(t, err, ErrImageTaskUnavailable)
		require.Empty(t, storage.saved)
		require.Equal(t, "other-worker-claim", base.task.UploadClaim)
	})
}

func TestImageTaskServiceStageBillingClaimReleaseTransientFailureRetries(t *testing.T) {
	t.Run("retries_and_releases_own_claim", func(t *testing.T) {
		base := &imageTaskMemoryStore{}
		releaseAttempts := 0
		store := &hookImageTaskStore{
			imageTaskMemoryStore: base,
			onCAS: func(_ context.Context, call int, _, _ *ImageTaskRecord, _ time.Duration) (bool, error, bool) {
				if call == 2 {
					releaseAttempts++
					return false, errors.New("transient redis error"), true
				}
				if call == 3 {
					releaseAttempts++
				}
				return false, nil, false
			},
		}
		storage := &fakeImageStorage{err: errors.New("bucket unreachable")}
		svc := NewImageTaskServiceWithUploader(store, NewImageResultUploader(storage, "images/", 0, nil), time.Hour, time.Minute)
		created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
		require.NoError(t, err)
		b64 := base64.StdEncoding.EncodeToString(pngBytes)
		err = svc.StageBilling(context.Background(), created.ID, http.StatusOK, json.RawMessage(`{"data":[{"b64_json":"`+b64+`"}]}`))
		require.ErrorContains(t, err, "bucket unreachable")
		require.NotContains(t, err.Error(), "release upload claim")
		require.Equal(t, 2, releaseAttempts)
		require.Empty(t, base.task.UploadClaim)
		require.Equal(t, ImageTaskStatusProcessing, base.task.Status)
	})

	t.Run("lost_reply_already_released_succeeds", func(t *testing.T) {
		base := &imageTaskMemoryStore{}
		store := &hookImageTaskStore{
			imageTaskMemoryStore: base,
			onCAS: func(ctx context.Context, call int, before, after *ImageTaskRecord, ttl time.Duration) (bool, error, bool) {
				if call == 2 {
					_, err := base.CompareAndSwap(ctx, before, after, ttl)
					require.NoError(t, err)
					return false, errors.New("lost reply"), true
				}
				return false, nil, false
			},
		}
		storage := &fakeImageStorage{err: errors.New("bucket unreachable")}
		svc := NewImageTaskServiceWithUploader(store, NewImageResultUploader(storage, "images/", 0, nil), time.Hour, time.Minute)
		created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
		require.NoError(t, err)
		b64 := base64.StdEncoding.EncodeToString(pngBytes)
		err = svc.StageBilling(context.Background(), created.ID, http.StatusOK, json.RawMessage(`{"data":[{"b64_json":"`+b64+`"}]}`))
		require.ErrorContains(t, err, "bucket unreachable")
		require.NotContains(t, err.Error(), "release upload claim")
		require.Empty(t, base.task.UploadClaim)
	})
}

func TestImageTaskServiceStageBillingClaimReleaseCrossAttemptRetry(t *testing.T) {
	t.Run("releases_own_token_then_stages", func(t *testing.T) {
		base := &imageTaskMemoryStore{}
		failRelease := true
		store := &hookImageTaskStore{
			imageTaskMemoryStore: base,
			onCAS: func(_ context.Context, call int, before, after *ImageTaskRecord, _ time.Duration) (bool, error, bool) {
				if failRelease && before.UploadClaim != "" && after.UploadClaim == "" && after.Status == ImageTaskStatusProcessing {
					return false, errors.New("redis down"), true
				}
				return false, nil, false
			},
		}
		uploads := 0
		storage := &hookImageStorage{
			saveFn: func(_ context.Context, key, _ string, _ []byte) (string, error) {
				uploads++
				if uploads == 1 {
					return "", errors.New("bucket timeout")
				}
				return "https://cdn.test/" + key, nil
			},
		}
		svc := NewImageTaskServiceWithUploader(store, NewImageResultUploader(storage, "images/", 0, nil), time.Hour, time.Minute)
		created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
		require.NoError(t, err)
		b64 := base64.StdEncoding.EncodeToString(pngBytes)
		payload := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `"}]}`)
		ctx := ContextWithImageTaskRetryState(context.Background())

		err = svc.StageBilling(ctx, created.ID, http.StatusOK, payload)
		require.ErrorContains(t, err, "bucket timeout")
		require.ErrorContains(t, err, "redis down")
		require.NotEmpty(t, base.task.UploadClaim)

		failRelease = false
		require.NoError(t, svc.StageBilling(ctx, created.ID, http.StatusOK, payload))
		require.Equal(t, ImageTaskStatusBilling, base.task.Status)
		require.Empty(t, base.task.UploadClaim)
		require.Equal(t, 2, uploads)
	})

	t.Run("does_not_clear_another_workers_claim", func(t *testing.T) {
		base := &imageTaskMemoryStore{}
		store := &hookImageTaskStore{
			imageTaskMemoryStore: base,
			onCAS: func(_ context.Context, _ int, before, after *ImageTaskRecord, _ time.Duration) (bool, error, bool) {
				if before.UploadClaim != "" && after.UploadClaim == "" && after.Status == ImageTaskStatusProcessing {
					return false, errors.New("redis down"), true
				}
				return false, nil, false
			},
		}
		storage := &fakeImageStorage{err: errors.New("bucket timeout")}
		svc := NewImageTaskServiceWithUploader(store, NewImageResultUploader(storage, "images/", 0, nil), time.Hour, time.Minute)
		created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
		require.NoError(t, err)
		b64 := base64.StdEncoding.EncodeToString(pngBytes)
		payload := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `"}]}`)
		ctx := ContextWithImageTaskRetryState(context.Background())

		err = svc.StageBilling(ctx, created.ID, http.StatusOK, payload)
		require.ErrorContains(t, err, "release upload claim")
		// Simulate another worker owning a different claim token on retry.
		other := *base.task
		other.UploadClaim = "another-worker-token"
		base.task = &other

		require.NoError(t, svc.StageBilling(ctx, created.ID, http.StatusOK, payload))
		require.Equal(t, "another-worker-token", base.task.UploadClaim)
		require.Equal(t, ImageTaskStatusProcessing, base.task.Status)
	})
}

func TestImageTaskServiceFinalCASRetriesWithoutReupload(t *testing.T) {
	for _, stageBilling := range []bool{false, true} {
		name := "complete"
		if stageBilling {
			name = "stage_billing"
		}
		t.Run(name+"_cross_attempt_retry", func(t *testing.T) {
			base := &imageTaskMemoryStore{}
			failFinal := true
			store := &hookImageTaskStore{
				imageTaskMemoryStore: base,
				onCAS: func(_ context.Context, _ int, _, after *ImageTaskRecord, _ time.Duration) (bool, error, bool) {
					if failFinal && (after.Status == ImageTaskStatusCompleted || after.Status == ImageTaskStatusBilling) {
						return false, errors.New("redis down"), true
					}
					return false, nil, false
				},
			}
			uploads := 0
			storage := &hookImageStorage{
				saveFn: func(_ context.Context, key, _ string, _ []byte) (string, error) {
					uploads++
					return "https://cdn.test/" + key, nil
				},
			}
			svc := NewImageTaskServiceWithUploader(store, NewImageResultUploader(storage, "images/", 0, nil), time.Hour, time.Minute)
			created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
			require.NoError(t, err)
			b64 := base64.StdEncoding.EncodeToString(pngBytes)
			payload := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `"}]}`)
			ctx := ContextWithImageTaskRetryState(context.Background())

			if stageBilling {
				err = svc.StageBilling(ctx, created.ID, http.StatusOK, payload)
			} else {
				err = svc.Complete(ctx, created.ID, http.StatusOK, payload)
			}
			require.ErrorIs(t, err, ErrImageTaskUnavailable)
			require.Equal(t, ImageTaskStatusProcessing, base.task.Status)
			require.NotEmpty(t, base.task.UploadClaim)
			require.Equal(t, 1, uploads)

			failFinal = false
			if stageBilling {
				require.NoError(t, svc.StageBilling(ctx, created.ID, http.StatusOK, payload))
				require.Equal(t, ImageTaskStatusBilling, base.task.Status)
				require.Contains(t, string(base.task.PendingResult), "https://cdn.test/images/"+created.ID+"-0.png")
			} else {
				require.NoError(t, svc.Complete(ctx, created.ID, http.StatusOK, payload))
				require.Equal(t, ImageTaskStatusCompleted, base.task.Status)
				require.Contains(t, string(base.task.Result), "https://cdn.test/images/"+created.ID+"-0.png")
			}
			require.Empty(t, base.task.UploadClaim)
			require.Equal(t, 1, uploads, "persistence retry must reuse uploaded result without re-uploading")
		})

		t.Run(name+"_lost_reply_reconciles", func(t *testing.T) {
			base := &imageTaskMemoryStore{}
			store := &hookImageTaskStore{
				imageTaskMemoryStore: base,
				onCAS: func(ctx context.Context, _ int, before, after *ImageTaskRecord, ttl time.Duration) (bool, error, bool) {
					if after.Status == ImageTaskStatusCompleted || after.Status == ImageTaskStatusBilling {
						_, err := base.CompareAndSwap(ctx, before, after, ttl)
						require.NoError(t, err)
						return false, errors.New("lost reply"), true
					}
					return false, nil, false
				},
			}
			uploads := 0
			storage := &hookImageStorage{
				saveFn: func(_ context.Context, key, _ string, _ []byte) (string, error) {
					uploads++
					return "https://cdn.test/" + key, nil
				},
			}
			svc := NewImageTaskServiceWithUploader(store, NewImageResultUploader(storage, "images/", 0, nil), time.Hour, time.Minute)
			created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
			require.NoError(t, err)
			b64 := base64.StdEncoding.EncodeToString(pngBytes)
			payload := json.RawMessage(`{"data":[{"b64_json":"` + b64 + `"}]}`)

			if stageBilling {
				require.NoError(t, svc.StageBilling(context.Background(), created.ID, http.StatusOK, payload))
				require.Equal(t, ImageTaskStatusBilling, base.task.Status)
			} else {
				require.NoError(t, svc.Complete(context.Background(), created.ID, http.StatusOK, payload))
				require.Equal(t, ImageTaskStatusCompleted, base.task.Status)
			}
			require.Equal(t, 1, uploads)
		})
	}
}

func TestImageTaskServiceStageBillingUpdatesExpiresAt(t *testing.T) {
	store := &imageTaskMemoryStore{}
	svc := NewImageTaskServiceWithOptions(store, 2*time.Hour, time.Minute)
	created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
	require.NoError(t, err)
	stale := *store.task
	stale.ExpiresAt = time.Now().UTC().Add(10 * time.Minute).Unix()
	store.task = &stale

	before := time.Now().UTC().Add(2 * time.Hour).Unix()
	require.NoError(t, svc.StageBilling(context.Background(), created.ID, http.StatusOK, json.RawMessage(`{"data":[{"url":"https://example.test/a.png"}]}`)))
	require.GreaterOrEqual(t, store.task.ExpiresAt, before-1)
	require.LessOrEqual(t, store.task.ExpiresAt, before+2)
}

func TestImageTaskServicePrepareSettlementExtendsDeadlineAndChecksStorage(t *testing.T) {
	t.Run("extends_near_deadline", func(t *testing.T) {
		store := &imageTaskMemoryStore{}
		svc := NewImageTaskServiceWithUploader(store, nil, time.Hour, 5*time.Second)
		created, err := svc.Create(context.Background(), ImageTaskOwner{UserID: 1, APIKeyID: 2})
		require.NoError(t, err)
		oldDeadline := store.task.ExecutionUntil

		require.NoError(t, svc.PrepareSettlement(context.Background(), created.ID, 30*time.Second))
		require.Greater(t, store.task.ExecutionUntil, oldDeadline)
		require.Equal(t, ImageTaskStatusProcessing, store.task.Status)
	})

	t.Run("disabled_storage_fails_with_503", func(t *testing.T) {
		store := &imageTaskMemoryStore{}
		enabled := true
		uploader := NewImageResultUploader(&fakeImageStorage{}, "images/", 0, nil)
		svc := NewImageTaskServiceWithResolver(store, func() (*ImageResultUploader, bool) {
			if !enabled {
				return nil, false
			}
			return uploader, true
		}, time.Hour, time.Minute)
		owner := ImageTaskOwner{UserID: 1, APIKeyID: 2}
		created, err := svc.Create(context.Background(), owner)
		require.NoError(t, err)
		enabled = false

		err = svc.PrepareSettlement(context.Background(), created.ID, 30*time.Second)
		require.ErrorIs(t, err, ErrImageStorageUnavailable)
		got, getErr := svc.Get(context.Background(), owner, created.ID)
		require.NoError(t, getErr)
		require.Equal(t, ImageTaskStatusFailed, got.Status)
		require.Equal(t, http.StatusServiceUnavailable, got.HTTPStatus)
	})
}
