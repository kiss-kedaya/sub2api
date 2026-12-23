package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildContentModerationEndpoint(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		baseURL string
		want    string
	}{
		{"bare_host", "https://api.openai.com", "https://api.openai.com/v1/moderations"},
		{"bare_host_trailing_slash", "https://api.openai.com/", "https://api.openai.com/v1/moderations"},
		{"with_v1", "https://api.openai.com/v1", "https://api.openai.com/v1/moderations"},
		{"with_v1_trailing_slash", "https://api.openai.com/v1/", "https://api.openai.com/v1/moderations"},
		{"with_v1_multi_slashes", "https://api.openai.com/v1///", "https://api.openai.com/v1/moderations"},
		{"custom_prefix_no_v1", "https://relay.example.com/openai", "https://relay.example.com/openai/v1/moderations"},
		{"custom_prefix_trailing_slash", "https://relay.example.com/openai/", "https://relay.example.com/openai/v1/moderations"},
		{"custom_prefix_with_v1", "https://relay.example.com/openai/v1", "https://relay.example.com/openai/v1/moderations"},
		{"custom_prefix_with_v1_slash", "https://relay.example.com/openai/v1/", "https://relay.example.com/openai/v1/moderations"},
		{"non_v1_suffix_myv1", "https://relay.example.com/myv1", "https://relay.example.com/myv1/v1/moderations"},
		{"already_full_endpoint", "https://relay.example.com/openai/v1/moderations/", "https://relay.example.com/openai/v1/moderations"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := buildContentModerationEndpoint(tc.baseURL)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestCallModerationOnceWithInput_BaseURLWithV1DoesNotDuplicatePath(t *testing.T) {
	prevAllowPrivate := adminOutboundAllowPrivateForTest.Swap(true)
	t.Cleanup(func() { adminOutboundAllowPrivateForTest.Store(prevAllowPrivate) })

	var seenPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"omni-moderation-latest","results":[{"flagged":false,"categories":{},"category_scores":{}}]}`))
	}))
	defer srv.Close()

	svc := NewContentModerationService(nil, nil, nil, nil, nil, nil, nil, nil)
	for _, baseURL := range []string{
		srv.URL,
		srv.URL + "/v1",
		srv.URL + "/v1/",
		srv.URL + "/proxy",
		srv.URL + "/proxy/v1/",
	} {
		cfg := &ContentModerationConfig{
			Engine:    ContentModerationEngineOpenAI,
			BaseURL:   baseURL,
			Model:     "omni-moderation-latest",
			TimeoutMS: 3000,
		}
		var status int
		res, err := svc.callModerationOnceWithInput(context.Background(), cfg, "synthetic-mod-key", "hello", &status)
		require.NoError(t, err, baseURL)
		require.NotNil(t, res)
		require.Equal(t, http.StatusOK, status)
	}
	require.Equal(t, []string{
		"/v1/moderations",
		"/v1/moderations",
		"/v1/moderations",
		"/proxy/v1/moderations",
		"/proxy/v1/moderations",
	}, seenPaths)
}
