//go:build unit

package outbound

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHTTPClientContextRoundTrip(t *testing.T) {
	c := &http.Client{}
	ctx := WithHTTPClient(context.Background(), c)
	require.Same(t, c, HTTPClientFromContext(ctx))
	require.Nil(t, HTTPClientFromContext(context.Background()))
	require.Nil(t, HTTPClientFromContext(nil)) //nolint:staticcheck // explicitly testing nil-safe helper
}

func TestObjectStoreHTTPClientContextRoundTrip(t *testing.T) {
	c := &http.Client{}
	ctx := WithObjectStoreHTTPClient(context.Background(), c)
	require.Same(t, c, ObjectStoreHTTPClientFromContext(ctx))
	require.Nil(t, ObjectStoreHTTPClientFromContext(context.Background()))
	require.Nil(t, ObjectStoreHTTPClientFromContext(nil)) //nolint:staticcheck // explicitly testing nil-safe helper
}

func TestSetAllowPrivateForTestRestoresPreviousState(t *testing.T) {
	orig := AllowPrivateForTest()
	restore := SetAllowPrivateForTest(!orig)
	require.Equal(t, !orig, AllowPrivateForTest())
	restore()
	require.Equal(t, orig, AllowPrivateForTest())
}
