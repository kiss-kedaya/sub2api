package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type pipeLeakTestStageStore struct {
	payload   []byte
	openCalls atomic.Int32
}

func (s *pipeLeakTestStageStore) Put(context.Context, OpenAIFileTenant, string, io.Reader, int64, time.Duration) (int, string, error) {
	return 1, "sha", nil
}

func (s *pipeLeakTestStageStore) OpenToWriter(_ context.Context, _ string, _ int, w io.Writer) error {
	s.openCalls.Add(1)
	_, err := w.Write(s.payload)
	return err
}

func (s *pipeLeakTestStageStore) Delete(context.Context, OpenAIFileTenant, string, int) error {
	return nil
}

func (s *pipeLeakTestStageStore) CheckRateLimit(context.Context, OpenAIFileTenant) error {
	return nil
}

type pipeLeakTestHTTPUpstream struct {
	doFn func(req *http.Request) (*http.Response, error)
}

func (u *pipeLeakTestHTTPUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.doFn(req)
}

func (u *pipeLeakTestHTTPUpstream) DoWithTLS(req *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.doFn(req)
}

func TestOpenAIAPIKeyVideoUpload_EarlyErrorDoesNotLeakPipeGoroutine(t *testing.T) {
	gin.SetMode(gin.TestMode)

	payload := []byte("staged-mp4-data-for-pipe-leak-regression-test")
	store := &pipeLeakTestStageStore{payload: payload}
	record := &OpenAIFileRecord{
		FileID:      "file-stg-00112233445566778899aabbccddeeff",
		Filename:    "clip.mp4",
		Bytes:       int64(len(payload)),
		Purpose:     "user_data",
		StorageMode: OpenAIFileStorageModeGatewayStaged,
		StagedKind:  OpenAIFileStagedKindVideoMP4,
		ChunkCount:  1,
	}

	assertNoGoroutineLeak := func(t *testing.T, baseline int) {
		t.Helper()
		require.Eventually(t, func() bool {
			runtime.Gosched()
			return runtime.NumGoroutine() <= baseline+4
		}, 2*time.Second, 10*time.Millisecond, "pipe writer goroutines leaked: baseline=%d current=%d", baseline, runtime.NumGoroutine())
	}

	t.Run("openBody unblocks writer goroutine when context cancels without reader", func(t *testing.T) {
		baseline := runtime.NumGoroutine()
		const iterations = 40
		readers := make([]io.ReadCloser, 0, iterations)
		for range iterations {
			ctx, cancel := context.WithCancel(context.Background())
			_, _, openBody := buildStreamingStageVideoMultipartBody(ctx, store, record)
			pr := openBody()
			readers = append(readers, pr)
			cancel()
		}
		// Without any reader consuming pr, AfterFunc must close pw and exit all writer goroutines.
		assertNoGoroutineLeak(t, baseline)
		for _, pr := range readers {
			_, err := pr.Read(make([]byte, 16))
			require.ErrorIs(t, err, context.Canceled)
		}
		require.Equal(t, int32(0), store.openCalls.Load(), "writer should exit on prefix write before opening stage store")
	})

	t.Run("openBody cleans up AfterFunc and exits when reader closes early", func(t *testing.T) {
		baseline := runtime.NumGoroutine()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		_, _, openBody := buildStreamingStageVideoMultipartBody(ctx, store, record)
		const iterations = 40
		for range iterations {
			pr := openBody()
			require.NoError(t, pr.Close())
		}
		assertNoGoroutineLeak(t, baseline)
	})

	t.Run("uploadOpenAIAPIKeyVideoFile closes pipe on NewRequestWithContext error", func(t *testing.T) {
		baseline := runtime.NumGoroutine()
		svc := &OpenAIGatewayService{videoStageStore: store}
		account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		const iterations = 40
		for range iterations {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			_, err := svc.uploadOpenAIAPIKeyVideoFile(
				context.Background(), c, account, "://bad-url", "token", "", record, "clip.mp4", nil, "gpt-5.4",
			)
			require.Error(t, err)
		}
		assertNoGoroutineLeak(t, baseline)
	})

	t.Run("uploadOpenAIAPIKeyVideoFile closes pipe on header build error", func(t *testing.T) {
		baseline := runtime.NumGoroutine()
		svc := &OpenAIGatewayService{videoStageStore: store}

		const iterations = 40
		for range iterations {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			// nil account causes applyOpenAIAPIKeyVideoFileHeaders -> buildOpenAIAuthenticationHeaders to fail early.
			_, err := svc.uploadOpenAIAPIKeyVideoFile(
				context.Background(), c, nil, "https://relay.example.com/v1/files", "token", "", record, "clip.mp4", nil, "gpt-5.4",
			)
			require.Error(t, err)
		}
		assertNoGoroutineLeak(t, baseline)
	})

	t.Run("uploadOpenAIAPIKeyVideoFile closes pipe when httpUpstream.Do fails early without closing req.Body", func(t *testing.T) {
		baseline := runtime.NumGoroutine()
		var lastReqBody io.ReadCloser
		svc := &OpenAIGatewayService{
			videoStageStore: store,
			httpUpstream: &pipeLeakTestHTTPUpstream{
				doFn: func(req *http.Request) (*http.Response, error) {
					// Simulate httpUpstreamService.Do returning an SSRF/proxy error
					// before entering http.Client.Do (intentionally not closing req.Body).
					lastReqBody = req.Body
					return nil, errors.New("upstream host blocked")
				},
			},
		}
		account := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		const iterations = 40
		for range iterations {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			_, err := svc.uploadOpenAIAPIKeyVideoFile(
				context.Background(), c, account, "https://relay.example.com/v1/files", "token", "", record, "clip.mp4", nil, "gpt-5.4",
			)
			require.Error(t, err)
			require.NotNil(t, lastReqBody)
			_, readErr := lastReqBody.Read(make([]byte, 8))
			require.Error(t, readErr, "pipe reader must already be closed after early Do failure")
		}
		assertNoGoroutineLeak(t, baseline)
	})
}
