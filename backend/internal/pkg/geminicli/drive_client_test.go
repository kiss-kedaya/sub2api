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
	require.Zero(t, hits, "drive client must never dial loopback/private proxy")
}
