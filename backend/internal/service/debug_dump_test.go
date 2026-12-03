//go:build unit

package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestWriteUpstreamFailureDumpCapturesBodiesAndHeaders(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(DebugDumpDirEnv, dir)
	require.True(t, DebugDumpEnabled())

	upstream := httptest.NewRequest(http.MethodPost, "https://relay.example/v1/responses", nil)
	upstream.Header.Set("Authorization", "Bearer sk-testplaceholder0123456789")
	upstream.Header.Set("Content-Type", "application/json")
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Request:    upstream,
		Header:     http.Header{"X-New-Api-Version": []string{"v1.0.0"}},
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	WriteUpstreamFailureDump(c, &Account{ID: 4242, Name: "relay", Platform: PlatformDeepseek},
		[]byte(`{"model":"deepseek-flash","input":[]}`), resp, []byte(`{"error":"boom"}`))

	files, err := ListDebugDumps()
	require.NoError(t, err)
	require.Len(t, files, 1)

	body, err := ReadDebugDump(files[0])
	require.NoError(t, err)
	text := string(body)
	require.Contains(t, text, "upstream_status: 400")
	require.Contains(t, text, "https://relay.example/v1/responses")
	require.Contains(t, text, `{"model":"deepseek-flash","input":[]}`)
	require.Contains(t, text, `{"error":"boom"}`)
	require.Contains(t, text, "X-New-Api-Version: v1.0.0")
	// A dump is meant to be shareable: the key must not survive in full.
	require.NotContains(t, text, "testplaceholder0123456789")
	require.Contains(t, text, "***")
}

func TestReadDebugDumpRejectsTraversal(t *testing.T) {
	t.Setenv(DebugDumpDirEnv, t.TempDir())
	_, err := ReadDebugDump("../../etc/passwd")
	require.Error(t, err)
	_, err = ReadDebugDump("passwd")
	require.Error(t, err, "only .txt files are served")
}

func TestListDebugDumpsReportsDisabled(t *testing.T) {
	t.Setenv(DebugDumpDirEnv, "")
	require.False(t, DebugDumpEnabled())
	_, err := ListDebugDumps()
	require.Error(t, err)
	require.Contains(t, err.Error(), DebugDumpDirEnv)
}

func TestWriteUpstreamFailureDumpIsBestEffortWhenDisabled(t *testing.T) {
	t.Setenv(DebugDumpDirEnv, "")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	// Must not panic or write anywhere.
	WriteUpstreamFailureDump(c, nil, nil, nil, nil)
}

func TestTruncateDumpBody(t *testing.T) {
	small := "hello"
	require.Equal(t, small, truncateDumpBody(small))

	big := make([]byte, debugDumpMaxBody+10)
	for i := range big {
		big[i] = 'x'
	}
	out := truncateDumpBody(string(big))
	require.LessOrEqual(t, len(out), debugDumpMaxBody+80)
	require.Contains(t, out, fmt.Sprintf("%d bytes total", len(big)))
}

func TestCountReasoningItemsSeparatesItemsFromText(t *testing.T) {
	body := []byte(`{"input":[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"q"}]},
		{"type":"reasoning","id":"r1","summary":[{"type":"summary_text","text":"s"}],"content":[{"type":"reasoning_text","text":"real"}]},
		{"type":"reasoning","id":"r2","summary":[],"content":[]},
		{"type":"reasoning","id":"r3","content":[{"type":"reasoning_text","text":"  "}]}
	]}`)
	items, withText := countReasoningItems(body)
	require.Equal(t, 3, items)
	require.Equal(t, 1, withText, "only the item with non-empty reasoning_text replays")
}

func TestRecordDebugStepAppearsInTheDump(t *testing.T) {
	t.Setenv(DebugDumpDirEnv, t.TempDir())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	RecordDebugStep(c, "normalize.out", "bytes=10 reasoning_items=0")

	resp := &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Request: c.Request}
	WriteUpstreamFailureDump(c, &Account{ID: 4242, Platform: PlatformDeepseek}, []byte(`{}`), resp, []byte(`{}`))

	files, err := ListDebugDumps()
	require.NoError(t, err)
	body, err := ReadDebugDump(files[0])
	require.NoError(t, err)
	require.Contains(t, string(body), "## request path")
	require.Contains(t, string(body), "normalize.out")
	require.Contains(t, string(body), "reasoning_items=0")
}

func TestIsDeepSeekDiagnosticErrorMatchesTheKnownRejections(t *testing.T) {
	cases := []string{
		`{"error":{"message":"The ` + "`reasoning_text`" + ` in the thinking mode must be passed back to the API."}}`,
		`{"error":{"message":"No tool output found for tool call call_00_UlpFvY8TpjzuH2dMc5UB2418."}}`,
		`{"error":{"message":"This response_format type is unavailable now"}}`,
	}
	for _, body := range cases {
		require.True(t, IsDeepSeekDiagnosticError([]byte(body)), body)
	}
	require.False(t, IsDeepSeekDiagnosticError(nil))
	require.False(t, IsDeepSeekDiagnosticError([]byte(`{"error":{"message":"rate limit"}}`)))
}

func TestStripUnsupportedDeepSeekResponseFormat(t *testing.T) {
	body := []byte(`{"model":"deepseek-flash","response_format":{"type":"json_schema","json_schema":{"name":"x"}},"input":[]}`)
	stripped := stripUnsupportedDeepSeekResponseFormat(body)
	require.False(t, gjson.GetBytes(stripped, "response_format").Exists())

	// json_object is supported and must survive.
	keep := []byte(`{"model":"deepseek-flash","response_format":{"type":"json_object"},"input":[]}`)
	require.True(t, gjson.GetBytes(stripUnsupportedDeepSeekResponseFormat(keep), "response_format").Exists())
}

func TestWriteUpstreamFailureDump_StrictOptInAndFullRedactionAndQuota(t *testing.T) {
	// 1. Even with a DeepSeek diagnostic marker, unset SUB2API_DEBUG_DUMP_DIR must not write anywhere.
	t.Setenv(DebugDumpDirEnv, "")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	WriteUpstreamFailureDump(c, &Account{ID: 1, Platform: PlatformDeepseek}, []byte(`{}`), &http.Response{
		StatusCode: http.StatusBadRequest,
		Request:    httptest.NewRequest(http.MethodPost, "https://relay.example/v1/responses", nil),
	}, []byte(`{"error":{"message":"reasoning_text must be passed back"}}`))

	// 2. When enabled, mask x-goog-api-key & other auth headers plus URL userinfo & query secrets.
	dir := t.TempDir()
	t.Setenv(DebugDumpDirEnv, dir)
	upstream := httptest.NewRequest(http.MethodPost, "https://user:pass@generativelanguage.googleapis.com/v1beta/models/gemini:generateContent?key=AIzaSecretValue123456&token=tok_secret_999&safe=ok", nil)
	upstream.Header.Set("x-goog-api-key", "AIzaGoogHeaderSecret12345")
	upstream.Header.Set("proxy-authorization", "Basic c2VjcmV0OnBhc3M=")
	upstream.Header.Set("x-api-token", "tok_api_secret_12345")
	upstream.Header.Set("x-access-token", "tok_access_secret_12345")
	upstream.Header.Set("x-session-token", "tok_session_secret_12345")
	upstream.Header.Set("x-auth-token", "tok_auth_secret_12345")
	upstream.Header.Set("x-amz-security-token", "aws_session_secret_12345")
	upstream.Header.Set("ocp-apim-subscription-key", "apim_secret_key_12345")
	upstream.Header.Set("set-cookie", "session=supersecretcookie12345")

	acc := &Account{
		ID:       99,
		Name:     "gemini-acc",
		Platform: PlatformGemini,
		Credentials: map[string]any{
			"base_url": "https://relay.example.com/v1?api_key=base_url_secret_999",
		},
	}
	WriteUpstreamFailureDump(c, acc, []byte(`{}`), &http.Response{
		StatusCode: http.StatusBadRequest,
		Request:    upstream,
		Header:     http.Header{"Set-Cookie": []string{"sid=respsecretcookie12345"}},
	}, []byte(`{"error":"bad"}`))

	files, err := ListDebugDumps()
	require.NoError(t, err)
	require.Len(t, files, 1)
	raw, err := ReadDebugDump(files[0])
	require.NoError(t, err)
	text := string(raw)

	for _, leaked := range []string{
		"user:pass",
		"AIzaSecretValue123456",
		"tok_secret_999",
		"base_url_secret_999",
		"AIzaGoogHeaderSecret12345",
		"c2VjcmV0OnBhc3M=",
		"tok_api_secret_12345",
		"tok_access_secret_12345",
		"tok_session_secret_12345",
		"tok_auth_secret_12345",
		"aws_session_secret_12345",
		"apim_secret_key_12345",
		"supersecretcookie12345",
		"respsecretcookie12345",
	} {
		require.NotContains(t, text, leaked)
	}
	require.Contains(t, text, "safe=ok")

	// 3. Directory quota pruning removes expired & excess oldest files.
	quotaDir := t.TempDir()
	now := time.Now()
	oldFile := filepath.Join(quotaDir, "old.txt")
	newerFile1 := filepath.Join(quotaDir, "newer1.txt")
	newerFile2 := filepath.Join(quotaDir, "newer2.txt")
	require.NoError(t, os.WriteFile(oldFile, []byte("old"), 0o600))
	require.NoError(t, os.WriteFile(newerFile1, make([]byte, 50), 0o600))
	require.NoError(t, os.WriteFile(newerFile2, make([]byte, 50), 0o600))
	require.NoError(t, os.Chtimes(oldFile, now.Add(-48*time.Hour), now.Add(-48*time.Hour)))
	require.NoError(t, os.Chtimes(newerFile1, now.Add(-2*time.Minute), now.Add(-2*time.Minute)))
	require.NoError(t, os.Chtimes(newerFile2, now.Add(-1*time.Minute), now.Add(-1*time.Minute)))

	pruneDebugDumpDirWithLimits(quotaDir, now, 30, 2, 90, 24*time.Hour)
	_, errOld := os.Stat(oldFile)
	require.True(t, os.IsNotExist(errOld), "expired dump file should be removed")
	_, errNew1 := os.Stat(newerFile1)
	require.True(t, os.IsNotExist(errNew1), "oldest file exceeding quota should be evicted")
	_, errNew2 := os.Stat(newerFile2)
	require.NoError(t, errNew2, "newest file within quota should remain")

	// 4. Malformed query string (e.g. unescaped ';') must fail closed instead of leaking credentials.
	sanitized := sanitizeDumpURL("https://relay.example/v1?key=live-secret-999;safe=ok")
	require.NotContains(t, sanitized, "live-secret-999")
	require.Contains(t, sanitized, "redacted=invalid_query")
}
