package service

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

// 非流式请求在客户端断开后的上游续跑（后台等待）。
//
// New API 这类上游不绑定下游连接：非流式请求一旦发出，即使网关取消请求，上游仍会
// 跑完并计费。若客户端断开时连带取消上游请求，网关拿不到用量，这次请求就不会
// 计入用量记录。开启后，非流式上游请求与客户端 context 解绑，客户端断开后最多再等
// Timeout，拿到响应即照常解析用量并计费（响应写不回客户端无妨）。
//
// 只有显式调用 WithNonStreamDisconnectDrain 的入口（Anthropic 网关 handler）才会开启；
// 开启方同时负责在后台等待期间持有并发名额。未开启的路径行为不变。
//
// 本仓（fork）额外保持 apiKeyAdmissionOwner 租约取消语义：即使已与客户端取消解绑，
// 只要 API Key 并发槽租约丢失（ErrAPIKeySlotLeaseLost），上游请求仍会立即取消。

type nonStreamDisconnectDrainKey struct{}

// NonStreamDisconnectDrain 记录一次非流式请求的后台等待策略、客户端断开时刻与超时生命周期。
type NonStreamDisconnectDrain struct {
	// Timeout 客户端断开后继续等待上游的总时长上限。
	Timeout time.Duration

	disconnectedAtUnixNano atomic.Int64
	timedOut               atomic.Bool

	expiredCtx    context.Context
	cancelExpired context.CancelCauseFunc
	stopClient    func() bool

	mu      sync.Mutex
	timer   *time.Timer
	stopped bool
}

// WithNonStreamDisconnectDrain 为非流式请求开启客户端断开后的上游续跑。timeout<=0 时
// 不开启并返回 (ctx, nil)。返回的 ctx 保留原有取消语义，仅附带策略；调用方须在请求
// 结束时调用 Stop 回收断开监听与定时器。
func WithNonStreamDisconnectDrain(ctx context.Context, timeout time.Duration) (context.Context, *NonStreamDisconnectDrain) {
	if ctx == nil || timeout <= 0 {
		return ctx, nil
	}
	expiredCtx, cancelExpired := context.WithCancelCause(context.Background())
	drain := &NonStreamDisconnectDrain{
		Timeout:       timeout,
		expiredCtx:    expiredCtx,
		cancelExpired: cancelExpired,
	}
	drain.stopClient = context.AfterFunc(ctx, drain.onClientDisconnect)
	return context.WithValue(ctx, nonStreamDisconnectDrainKey{}, drain), drain
}

func (d *NonStreamDisconnectDrain) onClientDisconnect() {
	d.disconnectedAtUnixNano.CompareAndSwap(0, time.Now().UnixNano())
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped || d.timer != nil {
		return
	}
	d.timer = time.AfterFunc(d.Timeout, func() {
		d.timedOut.Store(true)
		d.cancelExpired(context.DeadlineExceeded)
	})
}

// NonStreamDisconnectDrainFromContext 取出请求开启的非流式续跑策略；未开启返回 nil。
func NonStreamDisconnectDrainFromContext(ctx context.Context) *NonStreamDisconnectDrain {
	if ctx == nil {
		return nil
	}
	drain, _ := ctx.Value(nonStreamDisconnectDrainKey{}).(*NonStreamDisconnectDrain)
	return drain
}

func nonStreamDisconnectDrainFromContexts(ctx context.Context, c *gin.Context) *NonStreamDisconnectDrain {
	if drain := NonStreamDisconnectDrainFromContext(ctx); drain != nil {
		return drain
	}
	if c != nil && c.Request != nil {
		return NonStreamDisconnectDrainFromContext(c.Request.Context())
	}
	return nil
}

// DisconnectedAt 返回客户端断开的时刻；尚未断开返回 false。
func (d *NonStreamDisconnectDrain) DisconnectedAt() (time.Time, bool) {
	if d == nil {
		return time.Time{}, false
	}
	nanos := d.disconnectedAtUnixNano.Load()
	if nanos == 0 {
		return time.Time{}, false
	}
	return time.Unix(0, nanos), true
}

// TimedOut 返回是否已因超过客户端断开后的后台等待上限而触发取消。
func (d *NonStreamDisconnectDrain) TimedOut() bool {
	return d != nil && d.timedOut.Load()
}

// Stop 回收断开监听与后台等待定时器，并结束派生自该策略的过期上下文（幂等）。
func (d *NonStreamDisconnectDrain) Stop() {
	if d == nil {
		return
	}
	if d.stopClient != nil {
		d.stopClient()
	}
	d.mu.Lock()
	d.stopped = true
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.mu.Unlock()
	if d.cancelExpired != nil {
		d.cancelExpired(context.Canceled)
	}
}

// detachUpstreamContext 基于 detachAPIKeyUpstreamContext 派生上游请求 context：
//   - 保留 apiKeyAdmissionOwner 租约取消语义（ErrAPIKeySlotLeaseLost 仍立刻取消上游）；
//   - 与客户端取消解绑，客户端断开后最多继续等待 d.Timeout；
//   - 遵循本仓 detachAPIKeyUpstreamContext 的 no-op release 契约（部分调用方会在构建
//     *http.Request 后、Do() 前立刻调用 release），统一由 d.Stop() 与 base 生命周期回收，
//     不产生 timer/goroutine 泄漏。
func (d *NonStreamDisconnectDrain) detachUpstreamContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base, baseRelease := detachAPIKeyUpstreamContext(ctx)
	if d == nil || d.expiredCtx == nil || d.Timeout <= 0 {
		return base, baseRelease
	}
	out, cancel := context.WithCancelCause(base)
	stopExpire := context.AfterFunc(d.expiredCtx, func() {
		cancel(context.Cause(d.expiredCtx))
	})
	if base.Done() != nil {
		context.AfterFunc(base, func() {
			stopExpire()
		})
	}
	return out, baseRelease
}
