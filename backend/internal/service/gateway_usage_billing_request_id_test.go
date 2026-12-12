//go:build unit

package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestResolveUsageBillingRequestID_ForcedWebSearchBeatsClientID(t *testing.T) {
	t.Parallel()
	ctx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "client-shared-id")
	got := resolveUsageBillingRequestID(ctx, "web_search:uuid-1")
	require.Equal(t, "web_search:uuid-1", got)
}

func TestResolveUsageBillingRequestID_IgnoresClientRequestID(t *testing.T) {
	t.Parallel()

	// When a server-generated local RequestID is present, it wins over plain upstreamRequestID
	// and never uses the client-controlled ClientRequestID as the billing dedup key.
	ctxWithLocal := context.WithValue(context.Background(), ctxkey.ClientRequestID, "client-shared-id")
	ctxWithLocal = context.WithValue(ctxWithLocal, ctxkey.RequestID, "srv-req-1")
	require.Equal(t, "local:srv-req-1", resolveUsageBillingRequestID(ctxWithLocal, "resp_abc"))

	// Without a local RequestID, plain upstreamRequestID wins over ClientRequestID.
	ctxClientOnly := context.WithValue(context.Background(), ctxkey.ClientRequestID, "client-shared-id")
	require.Equal(t, "resp_abc", resolveUsageBillingRequestID(ctxClientOnly, "resp_abc"))

	// With only ClientRequestID and no local/upstream ID, a fresh generated ID is used.
	generated := resolveUsageBillingRequestID(ctxClientOnly, "")
	require.True(t, strings.HasPrefix(generated, "generated:"))
	require.NotEqual(t, "client:client-shared-id", generated)

	// usage_logs.client_request_id is still preserved separately for traceability.
	preserved := resolveUsageClientRequestID(ctxWithLocal)
	require.NotNil(t, preserved)
	require.Equal(t, "client-shared-id", *preserved)
}

func TestResolveUsageBillingPayloadFingerprint_IgnoresClientRequestID(t *testing.T) {
	t.Parallel()

	ctxClientOnly := context.WithValue(context.Background(), ctxkey.ClientRequestID, "client-shared-id")
	require.Equal(t, "", resolveUsageBillingPayloadFingerprint(ctxClientOnly, ""))
	require.Equal(t, "sha256:payload", resolveUsageBillingPayloadFingerprint(ctxClientOnly, "sha256:payload"))

	ctxWithLocal := context.WithValue(ctxClientOnly, ctxkey.RequestID, "srv-req-2")
	require.Equal(t, "local:srv-req-2", resolveUsageBillingPayloadFingerprint(ctxWithLocal, ""))
	require.Equal(t, "sha256:payload", resolveUsageBillingPayloadFingerprint(ctxWithLocal, "sha256:payload"))
}

func TestIsForcedUsageBillingRequestID(t *testing.T) {
	t.Parallel()
	require.True(t, isForcedUsageBillingRequestID("web_search:x"))
	require.True(t, isForcedUsageBillingRequestID("grok-video:task-1"))
	require.True(t, isForcedUsageBillingRequestID("grok_audio:up-1"))
	require.True(t, isForcedUsageBillingRequestID("grok_realtime:sess-1"))
	require.False(t, isForcedUsageBillingRequestID("resp_abc"))
}

func TestStableGrokAudioBillingRequestID(t *testing.T) {
	t.Parallel()
	require.Equal(t, "grok_audio:up-1", StableGrokAudioBillingRequestID("up-1"))
	require.Equal(t, "grok_audio:up-1", StableGrokAudioBillingRequestID("grok_audio:up-1"))
	got := StableGrokAudioBillingRequestID("")
	require.True(t, strings.HasPrefix(got, "grok_audio:"))
	require.Greater(t, len(got), len("grok_audio:"))
}

func TestStableGrokRealtimeBillingRequestID(t *testing.T) {
	t.Parallel()
	require.Equal(t, "grok_realtime:s1", StableGrokRealtimeBillingRequestID("s1"))
	require.Equal(t, "grok_realtime:s1", StableGrokRealtimeBillingRequestID("grok_realtime:s1"))
	got := StableGrokRealtimeBillingRequestID("")
	require.True(t, strings.HasPrefix(got, "grok_realtime:"))
}

func TestResolveUsageBillingRequestID_ForcedGrokAudioBeatsClientID(t *testing.T) {
	t.Parallel()
	ctx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "client-shared-id")
	got := resolveUsageBillingRequestID(ctx, StableGrokAudioBillingRequestID("up-9"))
	require.Equal(t, "grok_audio:up-9", got)
}
