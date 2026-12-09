package ent_test

import (
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/ent/group"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
)

func TestGroupNameValidator_RuneLengthAllowsChineseNames(t *testing.T) {
	if group.NameValidator == nil {
		t.Fatal("expected ent/runtime init to register group.NameValidator")
	}

	// 50 Chinese characters = 150 UTF-8 bytes (previously rejected by Ent's byte-based MaxLen(100))
	fiftyChinese := strings.Repeat("中", 50)
	if err := group.NameValidator(fiftyChinese); err != nil {
		t.Fatalf("expected 50-rune Chinese group name (150 bytes) to pass, got: %v", err)
	}

	// Exact 100 Chinese characters = 300 UTF-8 bytes
	hundredChinese := strings.Repeat("文", 100)
	if err := group.NameValidator(hundredChinese); err != nil {
		t.Fatalf("expected 100-rune Chinese group name (300 bytes) to pass, got: %v", err)
	}

	// Chinese with CJK punctuation, spaces, and mixed ASCII
	mixed := "「主力生图」【高优通道】测试分组（正式版 2026）"
	if err := group.NameValidator(mixed); err != nil {
		t.Fatalf("expected mixed Chinese group name to pass, got: %v", err)
	}

	// 101 Chinese characters must be rejected
	overLimit := strings.Repeat("字", 101)
	if err := group.NameValidator(overLimit); err == nil {
		t.Fatal("expected 101-rune Chinese group name to fail validation")
	}

	// Empty string must be rejected
	if err := group.NameValidator(""); err == nil {
		t.Fatal("expected empty group name to fail validation")
	}
}
