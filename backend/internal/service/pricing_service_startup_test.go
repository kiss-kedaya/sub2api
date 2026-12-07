package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type blockingHashRemoteClient struct {
	started chan struct{}
	once    sync.Once
}

func (c *blockingHashRemoteClient) FetchPricingJSON(ctx context.Context, _ string) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (c *blockingHashRemoteClient) FetchHashText(ctx context.Context, _ string) (string, error) {
	c.once.Do(func() { close(c.started) })
	<-ctx.Done()
	return "", ctx.Err()
}

type failingHashRemoteClient struct {
	mu        sync.Mutex
	hashCalls int
	downloads int
}

func (c *failingHashRemoteClient) FetchPricingJSON(context.Context, string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.downloads++
	return nil, errors.New("unexpected download")
}

func (c *failingHashRemoteClient) FetchHashText(context.Context, string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hashCalls++
	return "", errors.New("hash endpoint unreachable")
}

func (c *failingHashRemoteClient) counts() (hashCalls, downloads int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hashCalls, c.downloads
}

func newStartupPricingService(t *testing.T, remote PricingRemoteClient) *PricingService {
	t.Helper()
	svc := NewPricingService(&config.Config{Pricing: config.PricingConfig{
		DataDir:   t.TempDir(),
		RemoteURL: "https://example.com/pricing.json",
		HashURL:   "https://example.com/pricing.sha256",
	}}, remote)
	t.Cleanup(svc.Stop)
	require.NoError(t, os.WriteFile(svc.getPricingFilePath(), []byte(hotReloadCatalogJSON), 0644))
	return svc
}

// 本地价格文件已在时，启动检查不得等远端哈希，且 Stop 能立即取消在途后台校验并优雅退出。
func TestPricingStartupDoesNotWaitForRemoteHashAndStopsGracefully(t *testing.T) {
	remote := &blockingHashRemoteClient{started: make(chan struct{})}
	svc := newStartupPricingService(t, remote)

	done := make(chan error, 1)
	go func() { done <- svc.checkAndUpdatePricing() }()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("startup must not block on the remote hash fetch")
	}
	require.NotNil(t, svc.GetModelPricing("remote-model"), "本地价格表启动即可用")
	select {
	case <-remote.started:
	case <-time.After(2 * time.Second):
		t.Fatal("remote hash check must still run in the background")
	}

	stopDone := make(chan struct{})
	go func() {
		svc.Stop()
		svc.Stop() // idempotent
		close(stopDone)
	}()
	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop must cancel in-flight startup hash check and return promptly")
	}
}

func TestPricingStartupBackgroundCheckDownloadsWhenHashDiffers(t *testing.T) {
	newBody := `{` + hotReloadModelJSON("remote-model", 3e-6, 6e-6) + `}`
	newHash := fmt.Sprintf("%x", sha256.Sum256([]byte(newBody)))
	remote := &stubPricingRemoteClient{body: newBody, hash: newHash}
	svc := newStartupPricingService(t, remote)

	require.NoError(t, svc.checkAndUpdatePricing())

	require.Eventually(t, func() bool {
		p := svc.GetModelPricing("remote-model")
		return p != nil && p.InputCostPerToken == 3e-6
	}, 2*time.Second, 10*time.Millisecond, "后台校验应下载并替换价格表")
	svc.mu.RLock()
	require.Equal(t, newHash, svc.localHash)
	svc.mu.RUnlock()
	saved, err := os.ReadFile(svc.getPricingFilePath())
	require.NoError(t, err)
	require.Equal(t, newBody, string(saved))
}

func TestPricingStartupBackgroundCheckKeepsLocalDataWhenHashFetchFails(t *testing.T) {
	remote := &failingHashRemoteClient{}
	svc := newStartupPricingService(t, remote)

	require.NoError(t, svc.checkAndUpdatePricing())

	require.Eventually(t, func() bool {
		hashCalls, _ := remote.counts()
		return hashCalls == 1
	}, 2*time.Second, 10*time.Millisecond)
	svc.Stop()
	hashCalls, downloads := remote.counts()
	require.Equal(t, 1, hashCalls)
	require.Zero(t, downloads)
	p := svc.GetModelPricing("remote-model")
	require.NotNil(t, p)
	require.InDelta(t, 1e-6, p.InputCostPerToken, 1e-12)
}
