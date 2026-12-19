package clientprivacy

import (
	"strings"
	"testing"
)

func TestSSEStandaloneFrameCapFailClosed(t *testing.T) {
	line := `{"message":"https://private-upstream.example failed"}`
	frames256 := make([]string, maxStandaloneSSEDataFrames)
	for i := range frames256 {
		frames256[i] = line
	}
	if !allSSEDataLinesStandaloneJSONOrDone(frames256) {
		t.Fatalf("expected %d standalone frames to be accepted", maxStandaloneSSEDataFrames)
	}

	frames257 := make([]string, maxStandaloneSSEDataFrames+1)
	for i := range frames257 {
		frames257[i] = line
	}
	if allSSEDataLinesStandaloneJSONOrDone(frames257) {
		t.Fatalf("expected %d standalone frames to exceed cap", maxStandaloneSSEDataFrames+1)
	}

	var b strings.Builder
	for range frames257 {
		b.WriteString("data: ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	output := ErrorSSE(b.String())
	if strings.Contains(output, "private-upstream") {
		t.Fatalf("oversized SSE frame burst leaked private content: %q", output)
	}
}
