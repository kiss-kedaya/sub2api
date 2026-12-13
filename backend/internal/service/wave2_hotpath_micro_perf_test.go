package service

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNormalizeCacheControlTTLOrder_FastParityAndEscapes(t *testing.T) {
	t.Run("already ordered 1h body returns zero-alloc unchanged", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-4-6","system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral","ttl":"1h"}}],"messages":[{"role":"user","content":[{"type":"text","text":"hello"},{"type":"text","text":"world","cache_control":{"type":"ephemeral","ttl":"5m"}}]}]}`)
		got := normalizeCacheControlTTLOrder(body)
		require.Equal(t, string(body), string(got))
	})

	t.Run("promotes 5m before later 1h across tools system and messages", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-4-6","tools":[{"name":"t0","cache_control":{"type":"ephemeral","ttl":"5m"}}],"system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"a","cache_control":{"type":"ephemeral","ttl":"1h"}},{"type":"text","text":"b","cache_control":{"type":"ephemeral","ttl":"5m"}}]}]}`)
		got := normalizeCacheControlTTLOrder(body)
		require.Equal(t, "1h", gjson.GetBytes(got, "tools.0.cache_control.ttl").String())
		require.Equal(t, "1h", gjson.GetBytes(got, "system.0.cache_control.ttl").String())
		require.Equal(t, "1h", gjson.GetBytes(got, "messages.0.content.0.cache_control.ttl").String())
		require.Equal(t, "5m", gjson.GetBytes(got, "messages.0.content.1.cache_control.ttl").String())
	})

	t.Run("automatic top-level 5m with trailing 1h block promotes top-level to 1h", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-4-6","cache_control":{"type":"ephemeral","ttl":"5m"},"messages":[{"role":"user","content":[{"type":"text","text":"last","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`)
		got := normalizeCacheControlTTLOrder(body)
		require.Equal(t, "1h", gjson.GetBytes(got, "cache_control.ttl").String())
	})

	t.Run("unicode escaped cache_control falls back safely to gjson", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-4-6","system":[{"type":"text","text":"sys","\u0063ache_control":{"type":"ephemeral","ttl":"5m"}}],"messages":[{"role":"user","content":[{"type":"text","text":"a","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`)
		got := normalizeCacheControlTTLOrder(body)
		// gjson fallback resolves the escaped key and promotes it cleanly.
		require.Equal(t, "1h", gjson.GetBytes(got, "system.0.cache_control.ttl").String())
	})
}

func build250KBClaudeCode1hBody() []byte {
	var b strings.Builder
	b.Grow(260 * 1024)
	_, _ = b.WriteString(`{"model":"claude-opus-4-6","tools":[{"name":"bash","description":"run shell","cache_control":{"type":"ephemeral","ttl":"1h"}}],"system":[{"type":"text","text":"`)
	_, _ = b.WriteString(strings.Repeat("system instruction block ", 400))
	_, _ = b.WriteString(`","cache_control":{"type":"ephemeral","ttl":"1h"}}],"messages":[`)
	chunk := strings.Repeat("message content payload for benchmark ", 80)
	for i := 0; i < 80; i++ {
		if i > 0 {
			_ = b.WriteByte(',')
		}
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if i == 79 {
			_, _ = fmt.Fprintf(&b, `{"role":%q,"content":[{"type":"text","text":%q,"cache_control":{"type":"ephemeral","ttl":"5m"}}]}`, role, chunk)
		} else {
			_, _ = fmt.Fprintf(&b, `{"role":%q,"content":[{"type":"text","text":%q}]}`, role, chunk)
		}
	}
	_, _ = b.WriteString(`]}`)
	return []byte(b.String())
}

func BenchmarkNormalizeCacheControlTTLOrder_250KB(b *testing.B) {
	body := build250KBClaudeCode1hBody()
	b.Run("fast_already_ordered", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body)))
		for i := 0; i < b.N; i++ {
			out := normalizeCacheControlTTLOrder(body)
			if len(out) == 0 {
				b.Fatal("empty")
			}
		}
	})
	b.Run("gjson_fallback_baseline", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body)))
		for i := 0; i < b.N; i++ {
			out := normalizeCacheControlTTLOrderGJSON(body)
			if len(out) == 0 {
				b.Fatal("empty")
			}
		}
	})
}

func TestSnapshotToAPIKey_ReusesPrecompiledIPRulesRace(t *testing.T) {
	svc := &APIKeyService{}
	snap := &APIKeyAuthSnapshot{
		Version:     apiKeyAuthSnapshotVersion,
		APIKeyID:    77,
		UserID:      101,
		Status:      StatusActive,
		IPWhitelist: []string{"10.0.0.0/8", "192.168.1.10", "2001:db8::/32"},
		IPBlacklist: []string{"10.1.2.3", "172.16.0.0/12"},
		User:        APIKeyAuthUserSnapshot{ID: 101, Status: StatusActive},
	}
	entry := &APIKeyAuthCacheEntry{Snapshot: snap}
	prepareAuthCacheEntryForL1(entry)

	require.True(t, snap.ipRulesCompiled)
	require.NotNil(t, snap.compiledIPWhitelist)
	require.NotNil(t, snap.compiledIPBlacklist)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				key := svc.snapshotToAPIKey("test-key-short", snap)
				require.Same(t, snap.compiledIPWhitelist, key.CompiledIPWhitelist)
				require.Same(t, snap.compiledIPBlacklist, key.CompiledIPBlacklist)
			}
		}()
	}
	wg.Wait()
}

func BenchmarkSnapshotToAPIKey_10CIDRs(b *testing.B) {
	svc := &APIKeyService{}
	wl := []string{
		"10.0.0.0/8", "10.1.0.0/16", "10.2.0.0/16", "192.168.1.0/24", "192.168.2.0/24",
		"172.16.0.0/16", "172.17.0.0/16", "198.51.100.0/24", "203.0.113.0/24", "2001:db8::/32",
	}
	bl := []string{"10.9.9.9", "192.168.1.99", "172.16.0.55"}

	prepared := &APIKeyAuthSnapshot{
		Version:     apiKeyAuthSnapshotVersion,
		APIKeyID:    77,
		UserID:      101,
		Status:      StatusActive,
		IPWhitelist: wl,
		IPBlacklist: bl,
		User:        APIKeyAuthUserSnapshot{ID: 101, Status: StatusActive},
	}
	prepareAuthCacheEntryForL1(&APIKeyAuthCacheEntry{Snapshot: prepared})

	unprepared := &APIKeyAuthSnapshot{
		Version:     apiKeyAuthSnapshotVersion,
		APIKeyID:    77,
		UserID:      101,
		Status:      StatusActive,
		IPWhitelist: wl,
		IPBlacklist: bl,
		User:        APIKeyAuthUserSnapshot{ID: 101, Status: StatusActive},
	}

	b.Run("precompiled_L1", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			k := svc.snapshotToAPIKey("test-key-short", prepared)
			if k.CompiledIPWhitelist == nil {
				b.Fatal("nil")
			}
		}
	})
	b.Run("recompile_every_hit_baseline", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			k := svc.snapshotToAPIKey("test-key-short", unprepared)
			if k.CompiledIPWhitelist == nil {
				b.Fatal("nil")
			}
		}
	})
}

// TestRequestStringDetach_CoversAllExportedStringFields uses reflection in test
// time so adding a new exported string/*string/[]string field to ForwardResult,
// OpenAIForwardResult, or ChannelUsageFields without updating
// request_string_detach.go fails CI immediately.
func TestRequestStringDetach_CoversAllExportedStringFields(t *testing.T) {
	populateAllStringFields := func(dst any, backing []byte) {
		rv := reflect.ValueOf(dst).Elem()
		for i := 0; i < rv.NumField(); i++ {
			f := rv.Field(i)
			if !f.CanSet() {
				continue
			}
			aliased := unsafe.String(&backing[0], 16)
			switch f.Kind() {
			case reflect.String:
				f.SetString(aliased)
			case reflect.Pointer:
				if f.Type().Elem().Kind() == reflect.String {
					p := reflect.New(f.Type().Elem())
					p.Elem().SetString(aliased)
					f.Set(p)
				}
			case reflect.Slice:
				if f.Type().Elem().Kind() == reflect.String {
					sl := reflect.MakeSlice(f.Type(), 1, 1)
					sl.Index(0).SetString(aliased)
					f.Set(sl)
				}
			}
		}
	}

	assertNoneAliasBacking := func(t *testing.T, v any, backing []byte) {
		t.Helper()
		lo := uintptr(unsafe.Pointer(&backing[0]))
		hi := lo + uintptr(len(backing))
		inBacking := func(s string) bool {
			if len(s) == 0 {
				return false
			}
			p := uintptr(unsafe.Pointer(unsafe.StringData(s)))
			return p >= lo && p < hi
		}
		rv := reflect.ValueOf(v)
		if rv.Kind() == reflect.Pointer {
			rv = rv.Elem()
		}
		rt := rv.Type()
		for i := 0; i < rv.NumField(); i++ {
			f := rv.Field(i)
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			switch f.Kind() {
			case reflect.String:
				require.False(t, inBacking(f.String()), "%s.%s still aliases request backing buffer", rt.Name(), sf.Name)
			case reflect.Pointer:
				if !f.IsNil() && f.Type().Elem().Kind() == reflect.String {
					require.False(t, inBacking(f.Elem().String()), "%s.%s still aliases request backing buffer", rt.Name(), sf.Name)
				}
			case reflect.Slice:
				if !f.IsNil() && f.Type().Elem().Kind() == reflect.String {
					for j := 0; j < f.Len(); j++ {
						require.False(t, inBacking(f.Index(j).String()), "%s.%s[%d] still aliases request backing buffer", rt.Name(), sf.Name, j)
					}
				}
			}
		}
	}

	backing := []byte(strings.Repeat("abcdefghijklmnop", 64))

	fr := &ForwardResult{}
	populateAllStringFields(fr, backing)
	fr.DetachRequestStrings()
	assertNoneAliasBacking(t, fr, backing)

	ofr := &OpenAIForwardResult{}
	populateAllStringFields(ofr, backing)
	ofr.DetachRequestStrings()
	assertNoneAliasBacking(t, ofr, backing)

	cuf := ChannelUsageFields{}
	populateAllStringFields(&cuf, backing)
	detachedCUF := cuf.Detached()
	assertNoneAliasBacking(t, detachedCUF, backing)
}

func BenchmarkRequestStringDetach(b *testing.B) {
	effort := "high"
	tier := "priority"
	base := OpenAIForwardResult{
		RequestID:                "req_123456789",
		ResponseID:               "resp_123456789",
		Model:                    "gpt-5.4",
		BillingModel:             "gpt-5.4",
		UpstreamModel:            "gpt-5.4",
		UpstreamResponseModel:    "gpt-5.4-2026-03-01",
		UpstreamEndpoint:         "/v1/responses",
		ServiceTier:              &tier,
		ReasoningEffort:          &effort,
		RequestedReasoningEffort: &effort,
		UpstreamTerminalEvent:    "response.completed",
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		cp := base
		cp.DetachRequestStrings()
	}
}
