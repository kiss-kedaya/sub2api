package sliceutil

import (
	"reflect"
	"testing"
)

func TestSortedUniquePositiveInt64s(t *testing.T) {
	if got := SortedUniquePositiveInt64s(nil); got != nil {
		t.Fatalf("expected nil for nil input, got %#v", got)
	}
	if got := SortedUniquePositiveInt64s([]int64{}); got != nil {
		t.Fatalf("expected nil for empty input, got %#v", got)
	}
	if got := SortedUniquePositiveInt64s([]int64{0, -5, -1}); len(got) != 0 {
		t.Fatalf("expected empty for non-positive input, got %#v", got)
	}
	want := []int64{1, 3, 9}
	got := SortedUniquePositiveInt64s([]int64{9, 0, 3, -2, 1, 3, 9})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestSortedUniqueTrimmedStrings(t *testing.T) {
	if got := SortedUniqueTrimmedStrings(nil); got == nil || len(got) != 0 {
		t.Fatalf("expected non-nil empty slice for nil input, got %#v", got)
	}
	want := []string{"claude-sonnet-4", "gemini-2.5-pro", "gpt-5"}
	got := SortedUniqueTrimmedStrings([]string{" gpt-5", "gpt-5", "", "   ", "claude-sonnet-4", "gemini-2.5-pro"})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
