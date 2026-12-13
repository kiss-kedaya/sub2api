//go:build unit

package backup

import (
	"context"
	"database/sql"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

type fakeLeaderLockCache struct {
	mu         sync.Mutex
	owners     map[string]string
	acquireErr error
}

func (f *fakeLeaderLockCache) TryAcquireLeaderLock(_ context.Context, key, owner string, _ time.Duration) (bool, error) {
	if f.acquireErr != nil {
		return false, f.acquireErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owners == nil {
		f.owners = map[string]string{}
	}
	if _, held := f.owners[key]; held {
		return false, nil
	}
	f.owners[key] = owner
	return true, nil
}

func (f *fakeLeaderLockCache) ReleaseLeaderLock(_ context.Context, key, owner string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owners[key] == owner {
		delete(f.owners, key)
	}
	return nil
}

func (f *fakeLeaderLockCache) heldBy(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owners[key]
}

func tryAcquireSingletonLeaderLock(ctx context.Context, cache LeaderLockCache, _ *sql.DB, key, owner string, ttl time.Duration) (func(), bool) {
	return defaultAcquireLeaderLock(ctx, cache, key, owner, ttl)
}

func stubOutboundResolver(t *testing.T, ips ...string) {
	t.Helper()
	addrs := make([]netip.Addr, 0, len(ips))
	for _, raw := range ips {
		addrs = append(addrs, netip.MustParseAddr(raw))
	}
	restore := urlvalidator.SetResolveOutboundHostForTest(func(context.Context, string) ([]netip.Addr, error) {
		return addrs, nil
	})
	t.Cleanup(restore)
}
