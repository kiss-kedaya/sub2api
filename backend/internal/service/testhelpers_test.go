//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// mustType asserts that v has type T, failing the test with a clear message otherwise.
func mustType[T any](t testing.TB, v any) T {
	t.Helper()
	out, ok := v.(T)
	require.True(t, ok, "expected %T, got %T", out, v)
	return out
}

// testPtrFloat64 returns a pointer to the given float64 value.
func testPtrFloat64(v float64) *float64 { return &v }

// testPtrInt returns a pointer to the given int value.
func testPtrInt(v int) *int { return &v }

// testPtrString returns a pointer to the given string value.
func testPtrString(v string) *string { return &v }
