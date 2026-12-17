//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClassifyChannelMonitorV2Error_InsufficientAccountBalance(t *testing.T) {
	got := ClassifyChannelMonitorV2Error(ChannelMonitorV2ErrorInput{
		ErrorType:  "request_error",
		StatusCode: 403,
		Message:    "Insufficient account balance",
	})
	require.Equal(t, "quota_or_balance", got)
}
