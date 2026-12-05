//go:build unit

package service

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/stretchr/testify/require"
)

// #873: the operator-owned pause marker belongs to the source account's switch
// history and must never be cloned into a duplicate.
func TestDuplicateAccountExtraDropsManualOffMarker(t *testing.T) {
	extra, err := duplicateAccountExtra(map[string]any{
		accounttimer.ManualOffExtraKey: map[string]any{"source": "manual"},
		"model_mapping":                map[string]any{"a": "b"},
	})
	require.NoError(t, err)
	require.NotContains(t, extra, accounttimer.ManualOffExtraKey)
	require.Contains(t, extra, "model_mapping")
}
