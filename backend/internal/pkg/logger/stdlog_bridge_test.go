package logger

import (
	"io"
	"log"
	"os"
	"strings"
	"testing"
)

func TestInferStdLogLevel(t *testing.T) {
	cases := []struct {
		msg  string
		want Level
	}{
		{msg: "Warning: queue full", want: LevelWarn},
		{msg: "Forward request failed: timeout", want: LevelError},
		{msg: "[ERROR] upstream unavailable", want: LevelError},
		{msg: "[Forward] Upstream error (non-retryable): Status=400", want: LevelWarn},
		{msg: "Account 7: upstream error 429 after retries", want: LevelWarn},
		{msg: "Account 7: 400 error, attempting failover", want: LevelWarn},
		{msg: "OpenAI upstream error 404 (account=29151 platform=openai type=oauth): store is set to false", want: LevelWarn},
		{msg: "[ERROR] upstream error Status=429", want: LevelError},
		{msg: "database corruption error", want: LevelError},
		{msg: "[OpenAI WS Mode] reconnect_retry account_id=22 retry=1 max_retries=5", want: LevelInfo},
		{msg: "service started", want: LevelInfo},
		{msg: "debug: cache miss", want: LevelDebug},
	}

	for _, tc := range cases {
		got := inferStdLogLevel(tc.msg)
		if got != tc.want {
			t.Fatalf("inferStdLogLevel(%q)=%v want=%v", tc.msg, got, tc.want)
		}
	}
}

func TestNormalizeStdLogMessage(t *testing.T) {
	raw := "  [TokenRefresh]  cycle complete \n total=1   failed=0 \n"
	got := normalizeStdLogMessage(raw)
	want := "[TokenRefresh] cycle complete total=1 failed=0"
	if got != want {
		t.Fatalf("normalizeStdLogMessage()=%q want=%q", got, want)
	}
}

func TestStdLogBridgeRoutesLevels(t *testing.T) {
	origStdout := os.Stdout
	origStderr := os.Stderr
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stderr pipe: %v", err)
	}
	os.Stdout = stdoutW
	os.Stderr = stderrW
	t.Cleanup(func() {
		os.Stdout = origStdout
		os.Stderr = origStderr
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
	})

	if err := Init(InitOptions{
		Level:       "debug",
		Format:      "json",
		ServiceName: "sub2api",
		Environment: "test",
		Output: OutputOptions{
			ToStdout: true,
			ToFile:   false,
		},
		Sampling: SamplingOptions{Enabled: false},
	}); err != nil {
		t.Fatalf("Init() error: %v", err)
	}

	log.Printf("service started")
	log.Printf("Warning: queue full")
	log.Printf("Forward request failed: timeout")
	// Skip Sync() — on Windows, fsync on pipes deadlocks (FlushFileBuffers).

	_ = stdoutW.Close()
	_ = stderrW.Close()
	stdoutBytes, _ := io.ReadAll(stdoutR)
	stderrBytes, _ := io.ReadAll(stderrR)
	stdoutText := string(stdoutBytes)
	stderrText := string(stderrBytes)

	if !strings.Contains(stdoutText, "service started") {
		t.Fatalf("stdout missing info log: %s", stdoutText)
	}
	if !strings.Contains(stderrText, "Warning: queue full") {
		t.Fatalf("stderr missing warn log: %s", stderrText)
	}
	if !strings.Contains(stderrText, "Forward request failed: timeout") {
		t.Fatalf("stderr missing error log: %s", stderrText)
	}
	if !strings.Contains(stderrText, "\"legacy_stdlog\":true") {
		t.Fatalf("stderr missing legacy_stdlog marker: %s", stderrText)
	}
}

func TestLegacyPrintfRoutesLevels(t *testing.T) {
	origStdout := os.Stdout
	origStderr := os.Stderr
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stderr pipe: %v", err)
	}
	os.Stdout = stdoutW
	os.Stderr = stderrW
	t.Cleanup(func() {
		os.Stdout = origStdout
		os.Stderr = origStderr
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
	})

	if err := Init(InitOptions{
		Level:       "debug",
		Format:      "json",
		ServiceName: "sub2api",
		Environment: "test",
		Output: OutputOptions{
			ToStdout: true,
			ToFile:   false,
		},
		Sampling: SamplingOptions{Enabled: false},
	}); err != nil {
		t.Fatalf("Init() error: %v", err)
	}

	LegacyPrintf("service.test", "request started")
	LegacyPrintf("service.test", "Warning: queue full")
	LegacyPrintf("service.test", "forward failed: timeout")
	// Skip Sync() — on Windows, fsync on pipes deadlocks (FlushFileBuffers).

	_ = stdoutW.Close()
	_ = stderrW.Close()
	stdoutBytes, _ := io.ReadAll(stdoutR)
	stderrBytes, _ := io.ReadAll(stderrR)
	stdoutText := string(stdoutBytes)
	stderrText := string(stderrBytes)

	if !strings.Contains(stdoutText, "request started") {
		t.Fatalf("stdout missing info log: %s", stdoutText)
	}
	if !strings.Contains(stderrText, "Warning: queue full") {
		t.Fatalf("stderr missing warn log: %s", stderrText)
	}
	if !strings.Contains(stderrText, "forward failed: timeout") {
		t.Fatalf("stderr missing error log: %s", stderrText)
	}
	if !strings.Contains(stderrText, "\"legacy_printf\":true") {
		t.Fatalf("stderr missing legacy_printf marker: %s", stderrText)
	}
	if !strings.Contains(stderrText, "\"component\":\"service.test\"") {
		t.Fatalf("stderr missing component field: %s", stderrText)
	}
}

func TestLegacyPrintfEmitsWarnAndErrorWhenConfiguredLevelIsWarnOrError(t *testing.T) {
	cases := []struct {
		name           string
		level          string
		wantWarn       bool
		wantError      bool
		wantNoCompWarn bool
	}{
		{
			name:           "warn level emits inferred warn and error but suppresses info",
			level:          "warn",
			wantWarn:       true,
			wantError:      true,
			wantNoCompWarn: true,
		},
		{
			name:           "error level emits inferred error but suppresses info and warn",
			level:          "error",
			wantWarn:       false,
			wantError:      true,
			wantNoCompWarn: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			origStdout := os.Stdout
			origStderr := os.Stderr
			stdoutR, stdoutW, err := os.Pipe()
			if err != nil {
				t.Fatalf("create stdout pipe: %v", err)
			}
			stderrR, stderrW, err := os.Pipe()
			if err != nil {
				t.Fatalf("create stderr pipe: %v", err)
			}
			os.Stdout = stdoutW
			os.Stderr = stderrW
			t.Cleanup(func() {
				os.Stdout = origStdout
				os.Stderr = origStderr
				_ = stdoutR.Close()
				_ = stdoutW.Close()
				_ = stderrR.Close()
				_ = stderrW.Close()
			})

			if err := Init(InitOptions{
				Level:       tc.level,
				Format:      "json",
				ServiceName: "sub2api",
				Environment: "test",
				Caller:      true,
				Output: OutputOptions{
					ToStdout: true,
					ToFile:   false,
				},
				Sampling: SamplingOptions{Enabled: false},
			}); err != nil {
				t.Fatalf("Init(%q) error: %v", tc.level, err)
			}

			LegacyPrintf("service.test", "request started %d", 1)
			LegacyPrintf("service.test", "Warning: queue full %d", 2)
			LegacyPrintf("", "Warning: componentless warn %d", 3)
			LegacyPrintf("service.test", "forward failed: timeout %d", 4)

			os.Stdout = origStdout
			os.Stderr = origStderr
			_ = stdoutW.Close()
			_ = stderrW.Close()
			stdoutBytes, _ := io.ReadAll(stdoutR)
			stderrBytes, _ := io.ReadAll(stderrR)
			stdoutText := string(stdoutBytes)
			stderrText := string(stderrBytes)

			if strings.Contains(stdoutText, "request started") {
				t.Fatalf("info log should be suppressed at level=%s, got stdout=%s", tc.level, stdoutText)
			}
			if got := strings.Contains(stderrText, "Warning: queue full 2"); got != tc.wantWarn {
				t.Fatalf("warn log emitted=%v, want %v (level=%s, stderr=%s)", got, tc.wantWarn, tc.level, stderrText)
			}
			if got := strings.Contains(stderrText, "Warning: componentless warn 3"); got != tc.wantNoCompWarn {
				t.Fatalf("componentless warn emitted=%v, want %v (level=%s, stderr=%s)", got, tc.wantNoCompWarn, tc.level, stderrText)
			}
			if got := strings.Contains(stderrText, "forward failed: timeout 4"); got != tc.wantError {
				t.Fatalf("error log emitted=%v, want %v (level=%s, stderr=%s)", got, tc.wantError, tc.level, stderrText)
			}
			if !strings.Contains(stderrText, `"component":"service.test"`) {
				t.Fatalf("stderr missing component field: %s", stderrText)
			}
			if !strings.Contains(stderrText, `"legacy_printf":true`) {
				t.Fatalf("stderr missing legacy_printf marker: %s", stderrText)
			}
			if !strings.Contains(stderrText, "stdlog_bridge_test.go:") {
				t.Fatalf("stderr caller should point to test callsite (AddCallerSkip(1)), got: %s", stderrText)
			}
		})
	}
}

func TestInferStdLogLevel_DowngradesExpectedOperationalFailures(t *testing.T) {
	for _, message := range []string{
		"Create usage log failed: context deadline exceeded",
		"stream disconnected before completion: read tcp: i/o timeout",
		"forward failed: connection reset by peer",
		"upstream status=429 error: rate limited",
		"upstream 400 error: invalid request",
	} {
		if got := inferStdLogLevel(message); got != LevelWarn {
			t.Fatalf("inferStdLogLevel(%q) = %s, want warn", message, got)
		}
	}
}

func TestInferStdLogLevel_PreservesExplicitSevereFailures(t *testing.T) {
	for _, message := range []string{
		"panic: context deadline exceeded while recovering",
		"fatal: database corruption detected",
		"error: billing ledger invariant violated",
	} {
		if got := inferStdLogLevel(message); got != LevelError {
			t.Fatalf("inferStdLogLevel(%q) = %s, want error", message, got)
		}
	}
}
