package service

// 国产供应商 Anthropic 协议转换路径的上游 SSE 行泵。
//
// 这两条转换链（CC×anthropic / Responses×anthropic）的上游 ctx 是
// WithoutCancel（detachStreamUpstreamContext）、http.Client 无整体 Timeout，
// 客户端断开后的排水阶段若上游挂住 SSE（不发数据也不断连），
// scanner.Scan() 将永久阻塞：goroutine 钉死、resp.Body 不归还、连接池位
// 被占用、usage 永不落库。
//
// 与 handleAnthropicStreamingResponse / readOpenAICompatBufferedTerminal 的
// 同类排水一致，本泵用 gateway.stream_data_interval_timeout（默认 180s）作为
// 逐行读间隔上限，超时即向调用方返回 errAnthropicNativeStreamIdle，由调用方
// 关闭 resp.Body 解除阻塞的读并结束排水。

import (
	"bufio"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/gin-gonic/gin"
)

// errAnthropicNativeStreamIdle 表示上游流读间隔超时（见上方文件注释）。
var errAnthropicNativeStreamIdle = streamengine.ErrStreamIntervalTimeout

// anthropicNativeLinePump 以独立 goroutine 泵送 scanner 的行，并对逐行到达
// 间隔施加 interval 上限（<=0 表示禁用，保持无界读的旧行为）。
type anthropicNativeLinePump struct {
	pull *streamengine.PullPump
}

// newAnthropicNativeLinePump 启动泵 goroutine；调用方 defer pump.stop()。
func newAnthropicNativeLinePump(scanner *bufio.Scanner, interval time.Duration) *anthropicNativeLinePump {
	return &anthropicNativeLinePump{
		pull: streamengine.StartPullPump(streamengine.LinePumpConfig{
			Source:     scanner,
			PanicError: errOpenAISSEPanic,
			OnPanic: func(recovered any) {
				logOpenAISSEReaderPanic("anthropic_native_pump", 0, "", recovered)
			},
		}, interval),
	}
}

// next 阻塞返回下一行。返回 io.EOF 表示上游正常收流；errAnthropicNativeStreamIdle
// 表示 interval 内无任何数据到达（计时从收到上一行时起算，事件处理耗时不算入，
// 与 readOpenAICompatBufferedTerminal 的 resetTimeout 语义一致）。
func (p *anthropicNativeLinePump) next() (string, error) {
	return p.pull.Next()
}

// stop 终止泵 goroutine。注意：goroutine 若正阻塞在 scanner.Read 上，需由
// 调用方关闭 resp.Body（间隔超时分支已做）才能真正退出。
func (p *anthropicNativeLinePump) stop() {
	p.pull.Stop()
}

// anthropicNativeStreamInterval 返回本组转换路径适用的读间隔上限；
// gateway.stream_data_interval_timeout <= 0 时视为禁用。
func (s *OpenAIGatewayService) anthropicNativeStreamInterval() time.Duration {
	if s.cfg == nil {
		return 0
	}
	return streamengine.ResolveDataIntervalTimeout(s.cfg.Gateway.StreamDataIntervalTimeout, false)
}

func applyAnthropicNativeIncompleteUsage(
	c *gin.Context,
	res *OpenAIForwardResult,
	tally *compatAnthropicTally,
	path, model, requestID string,
	clientGone bool,
	cause error,
) {
	replaceUpTo := 0
	if !tally.sawFinalOutput {
		replaceUpTo = res.Usage.OutputTokens
	}
	applyCompatIncompleteUsage(c, &res.Usage, compatIncompleteUsage{
		Path: path, Model: model, RequestID: requestID,
		ClientGone: clientGone, Cause: cause, OutputEstimate: tally.EstimateTokens(),
		ReplaceOutputUpTo: replaceUpTo,
	})
}
