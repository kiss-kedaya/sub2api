//go:build unit

package totp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// step-up 的免授权窗口必须保持 5 分钟，不允许回退到 15 分钟 sudo 窗口。
func TestStepUpGrantTTLIsFiveMinutes(t *testing.T) {
	require.Equal(t, 5*time.Minute, StepUpGrantTTL)
	require.Less(t, StepUpGrantTTL, 15*time.Minute,
		"不允许回退到 15 分钟 sudo 窗口")
}
