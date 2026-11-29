package service

import (
	"encoding/json"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
)

func TestDecodeOpenAIJSONUseNumberDifferential(t *testing.T) {
	validObjectCases := []string{
		`{}`,
		`null`,
		`  { "a" : 1 , "b" : 9007199254740993 , "c" : -0 , "d" : 1.25e-10 , "e" : 3.5E+20 }  `,
		`{"dup":"first","dup":"second","empty_arr":[],"empty_obj":{},"bools":[true,false,null]}`,
		`{"escaped":"line1\nline2\t\"quoted\"\\slash\/ctrl\b\f\r","uni":"\u0041\u4e2d","surrogate":"\uD83D\uDE00","lone":"\uD800\u0061"}`,
		"{\"utf8\":\"中文😀café\",\"del\":\"a\x7fb\"}",
		"{\"bad_utf8\":\"hi\xff\xfethere\"}",
		`{"nested":{"arr":[{"k":[1,2,3,{"deep":true}]}]}}`,
	}
	for _, raw := range validObjectCases {
		data := []byte(raw)
		var wantMap, gotMap map[string]any
		wantErr := decodeOpenAIJSONUseNumberStdlib(data, &wantMap)
		gotErr := decodeOpenAIJSONUseNumber(data, &gotMap)
		require.NoError(t, wantErr, "stdlib failed on %q", raw)
		require.NoError(t, gotErr, "fast failed on %q", raw)
		require.Equal(t, wantMap, gotMap, "map mismatch on %q", raw)

		var wantAny, gotAny any
		require.NoError(t, decodeOpenAIJSONUseNumberStdlib(data, &wantAny))
		require.NoError(t, decodeOpenAIJSONUseNumber(data, &gotAny))
		require.Equal(t, wantAny, gotAny, "any mismatch on %q", raw)
	}

	// Pre-allocated empty map must match stdlib behavior including JSON null.
	for _, raw := range []string{`{"x":42}`, `null`, `{}`} {
		want := make(map[string]any)
		got := make(map[string]any)
		require.NoError(t, decodeOpenAIJSONUseNumberStdlib([]byte(raw), &want))
		require.NoError(t, decodeOpenAIJSONUseNumber([]byte(raw), &got))
		require.Equal(t, want, got, "prealloc map mismatch on %q", raw)
	}

	// Pre-populated non-empty map merges keys via stdlib fallback.
	wantMerge := map[string]any{"keep": "yes", "over": "old"}
	gotMerge := map[string]any{"keep": "yes", "over": "old"}
	require.NoError(t, decodeOpenAIJSONUseNumberStdlib([]byte(`{"over":"new","add":1}`), &wantMerge))
	require.NoError(t, decodeOpenAIJSONUseNumber([]byte(`{"over":"new","add":1}`), &gotMerge))
	require.Equal(t, wantMerge, gotMerge)

	// Non-object roots into *any.
	for _, raw := range []string{`[]`, `[1,2,3]`, `"hello"`, `12345678901234567890`, `true`, `false`, `null`} {
		var wantAny, gotAny any
		require.NoError(t, decodeOpenAIJSONUseNumberStdlib([]byte(raw), &wantAny))
		require.NoError(t, decodeOpenAIJSONUseNumber([]byte(raw), &gotAny))
		require.Equal(t, wantAny, gotAny, "scalar/array mismatch on %q", raw)
	}

	// Struct destinations fall back cleanly.
	type sampleStruct struct {
		Model string      `json:"model"`
		Seq   json.Number `json:"seq"`
	}
	var gotStruct sampleStruct
	require.NoError(t, decodeOpenAIJSONUseNumber([]byte(`{"model":"gpt-5","seq":9007199254740993}`), &gotStruct))
	require.Equal(t, sampleStruct{Model: "gpt-5", Seq: json.Number("9007199254740993")}, gotStruct)
}

func TestDecodeOpenAIJSONUseNumberErrorParity(t *testing.T) {
	errorCases := []string{
		``,
		`   `,
		`{`,
		`{"a":1`,
		`{"a":1,}`,
		`[1,]`,
		`{"a":1}{"b":2}`,
		`{"a":1} trailing`,
		`{"a":01}`,
		`{"a":-}`,
		`{"a":.5}`,
		`{"a":1.}`,
		`{"a":1e}`,
		`{"a":1e+}`,
		`{"a":+1}`,
		`{"a":truefalse}`,
		"{\"a\":\"raw\x00ctrl\"}",
		"{\"a\":\"raw\nnewline\"}",
		"\xef\xbb\xbf{\"a\":1}",
		`[1,2,3]`, // type mismatch for *map[string]any
		strings.Repeat("[", 10005) + strings.Repeat("]", 10005),
	}
	for _, raw := range errorCases {
		data := []byte(raw)
		var wantMap, gotMap map[string]any
		wantErr := decodeOpenAIJSONUseNumberStdlib(data, &wantMap)
		gotErr := decodeOpenAIJSONUseNumber(data, &gotMap)
		require.Error(t, wantErr, "stdlib should fail on %q", raw)
		require.Error(t, gotErr, "fast should fail on %q", raw)
		require.Equal(t, wantErr.Error(), gotErr.Error(), "error mismatch on %q", raw)
	}

	// Nil / non-pointer destinations must match stdlib error.
	var nilMapPtr *map[string]any
	require.Equal(t,
		decodeOpenAIJSONUseNumberStdlib([]byte(`{}`), nilMapPtr).Error(),
		decodeOpenAIJSONUseNumber([]byte(`{}`), nilMapPtr).Error(),
	)
}

func TestDecodeOpenAIJSONUseNumberDetachesStringsFromInputSlice(t *testing.T) {
	body := []byte(`{"model":"gpt-5.5","seq":9007199254740993,"pad":"` + strings.Repeat("z", 64<<10) + `"}`)
	var decoded map[string]any
	require.NoError(t, decodeOpenAIJSONUseNumber(body, &decoded))

	base := uintptr(unsafe.Pointer(unsafe.SliceData(body)))
	end := base + uintptr(len(body))

	model, ok := decoded["model"].(string)
	require.True(t, ok)
	modelPtr := uintptr(unsafe.Pointer(unsafe.StringData(model)))
	require.False(t, modelPtr >= base && modelPtr < end, "decoded string must not pin input body backing array")

	seqNum, ok := decoded["seq"].(json.Number)
	require.True(t, ok)
	seq := string(seqNum)
	seqPtr := uintptr(unsafe.Pointer(unsafe.StringData(seq)))
	require.False(t, seqPtr >= base && seqPtr < end, "decoded json.Number must not pin input body backing array")
}

func TestDecodeOpenAIJSONUseNumberPreservesPreallocatedMapAlias(t *testing.T) {
	dst := make(map[string]any)
	alias := dst
	require.NoError(t, decodeOpenAIJSONUseNumber([]byte(`{"x":1,"model":"gpt-5.5"}`), &dst))
	require.Equal(t, json.Number("1"), alias["x"])
	require.Equal(t, "gpt-5.5", alias["model"])
}

func BenchmarkDecodeOpenAIJSONUseNumber(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"1KB", 1 << 10},
		{"64KB", 64 << 10},
		{"300KB", 300 << 10},
	} {
		body := syntheticResponsesBody(tc.size, false)
		b.Run("stdlib/"+tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for i := 0; i < b.N; i++ {
				var dst map[string]any
				if err := decodeOpenAIJSONUseNumberStdlib(body, &dst); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("fast/"+tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for i := 0; i < b.N; i++ {
				var dst map[string]any
				if err := decodeOpenAIJSONUseNumber(body, &dst); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
