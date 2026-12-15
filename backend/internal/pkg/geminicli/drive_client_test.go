package geminicli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestDriveStorageInfo(t *testing.T) {
	// 测试 DriveStorageInfo 结构体
	info := &DriveStorageInfo{
		Limit: 100 * 1024 * 1024 * 1024, // 100GB
		Usage: 50 * 1024 * 1024 * 1024,  // 50GB
	}

	if info.Limit != 100*1024*1024*1024 {
		t.Errorf("Expected limit 100GB, got %d", info.Limit)
	}
	if info.Usage != 50*1024*1024*1024 {
		t.Errorf("Expected usage 50GB, got %d", info.Usage)
	}
}

func TestDriveClient_BlocksPrivateProxySSRF(t *testing.T) {
	hits := 0
	privateProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer privateProxy.Close()

	client := NewDriveClient()
	_, err := client.GetStorageQuota(context.Background(), "test-access-token", privateProxy.URL)
	require.Error(t, err)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Zero(t, hits, "drive client must never dial loopback/private proxy by default")
}

func TestDriveClient_AllowPrivateProxyAllowsHopButBlocksPrivateTargetAndRedirects(t *testing.T) {
	hits := 0
	privateProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"storageQuota":{"limit":"100","usage":"10"}}`))
	}))
	defer privateProxy.Close()

	dc := &driveClient{}

	// Main-site opt-in allows private proxy hop for public target...
	allowedClient, err := dc.newHTTPClient(WithDriveAllowPrivateProxy(context.Background(), true), privateProxy.URL)
	require.NoError(t, err)
	require.ErrorIs(t, allowedClient.CheckRedirect(nil, nil), http.ErrUseLastResponse)

	pubReq, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/drive/v3/about", nil)
	require.NoError(t, err)
	resp, err := allowedClient.Do(pubReq)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, 1, hits)

	// ...but MUST still block private/loopback target URLs before hitting the proxy.
	privReq, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:9999/internal", nil)
	require.NoError(t, err)
	_, err = allowedClient.Do(privReq)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, 1, hits)

	// Subsite / explicit false must still block the private proxy hop itself.
	blockedClient, err := dc.newHTTPClient(WithDriveAllowPrivateProxy(context.Background(), false), privateProxy.URL)
	require.NoError(t, err)
	pubReq2, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/drive/v3/about", nil)
	require.NoError(t, err)
	_, err = blockedClient.Do(pubReq2)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, 1, hits)
}
