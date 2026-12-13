package service

import (
	"fmt"
	"runtime/debug"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
)

// Sentinel errors delivered through async SSE reader error channels when a
// scanner goroutine panics. They stay plain errors (wrapping streamengine.ErrStreamPanic)
// so callers do not book an upstream account failure or trigger failover on a local reader panic.
var (
	errGatewaySSEPanic     = fmt.Errorf("gateway SSE reader panicked: %w", streamengine.ErrStreamPanic)
	errAntigravitySSEPanic = fmt.Errorf("antigravity SSE reader panicked: %w", streamengine.ErrStreamPanic)
)

func logSSEReaderPanic(component, label string, recovered any) {
	logger.LegacyPrintf(component, "%s SSE reader panic: error=%v\n%s", label, recovered, debug.Stack())
}
