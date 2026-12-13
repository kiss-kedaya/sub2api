//go:build unit

package ipnotice

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// legacyHasReplayMarker is the precheck NormalizeReplay used before hasReplayMarker: three
// independent searches, any hit lets the body through to the full pass.
func legacyHasReplayMarker(body []byte) bool {
	return bytes.Contains(body, []byte(noticeFence)) ||
		bytes.Contains(body, []byte(strings.ReplaceAll("§u2063§u2063", "§", `\`))) ||
		bytes.Contains(body, []byte("msg_gateway_notice_"))
}

// Fragments that sit next to the three markers, so the random bodies hit every near miss: the id
// tail without its head, the id without the trailing underscore, one half of a fence, one escape.
var replayMarkerFragments = []string{
	noticeFence, noticeFence[:3], noticeFence[3:], "\xe2\x81\xa3", "\xe2\x81\xa2\xe2\x81\xa3",
	strings.ReplaceAll("§u2063§u2063", "§", `\`), strings.ReplaceAll("§u2063", "§", `\`), strings.ReplaceAll("§u2063§u2062", "§", `\`),
	strings.ReplaceAll("§§u2063§u2063", "§", `\`), "u2063u2063", "2063",
	"msg_gateway_notice_", "msg_gateway_notice", "_gateway_notice_", "gateway_notice_", "xmsg_gateway_notice_1",
	"msg_gateway_notices", "msg_gateway_notic_", "msg_Gateway_notice_", "msg-gateway-notice-",
	"sg_gateway_notice_", "xsg_gateway_notice_", "g_gateway_notice_", "_msg_gateway_notice", "mmsg_gateway_notice_",
	"msg_", "_notice_", "gateway", "notice",
}

func TestHasReplayMarkerMatchesThreeSearches(t *testing.T) {
	rng := rand.New(rand.NewSource(20261126))
	filler := []string{"a", "bc", "the value", "\\n", `\"`, "é", "—", "😀", "_", "m", "msg", " ", "{\"a\":1}", "AAAA", "9"}
	hit, miss := 0, 0
	for iter := 0; iter < 60000; iter++ {
		var sb strings.Builder
		for i, n := 0, rng.Intn(14); i < n; i++ {
			if rng.Intn(4) == 0 {
				_, _ = sb.WriteString(replayMarkerFragments[rng.Intn(len(replayMarkerFragments))])
			} else {
				_, _ = sb.WriteString(filler[rng.Intn(len(filler))])
			}
		}
		body := []byte(sb.String())
		want := legacyHasReplayMarker(body)
		require.Equal(t, want, hasReplayMarker(body), "body %q", body)
		if want {
			hit++
		} else {
			miss++
		}
	}
	require.Greater(t, hit, 3000)
	require.Greater(t, miss, 3000)
	for _, body := range [][]byte{nil, {}, []byte("_gateway_notice_"), []byte("msg_gateway_notice_"), []byte(noticeFence)} {
		require.Equal(t, legacyHasReplayMarker(body), hasReplayMarker(body), "body %q", body)
	}
}

// Bodies without any marker go back untouched, as the very same slice.
func TestNormalizeReplayPrecheckKeepsBodiesWithoutMarkersUntouched(t *testing.T) {
	// no marker: the very same slice comes back, whatever the protocol and however odd the JSON
	for _, protocol := range []Protocol{Anthropic, Chat, Responses, Gemini, ""} {
		for _, body := range []string{
			`{"messages":[{"role":"assistant","content":[{"type":"text","text":"plain"}]}]}`,
			`{"input":[{"type":"item_reference","id":"msg_gateway"}]}`,
			`{"messages":[{"role":"assistant","content":"_gateway_notice_ is only a tail"}]}`,
			`not json at all`, ``,
		} {
			in := []byte(body)
			out := NormalizeReplay(in, protocol)
			require.Equal(t, len(in), len(out))
			if len(in) > 0 {
				require.Same(t, &in[0], &out[0], "protocol %q body %q must come back as the same slice", protocol, body)
			}
		}
	}
	// a body that does carry an id is processed (a Responses item reference with the id is dropped)
	body := []byte(`{"input":[{"type":"item_reference","id":"msg_gateway_notice_1"},{"role":"user","content":"hi"}]}`)
	out := NormalizeReplay(body, Responses)
	require.NotContains(t, string(out), "msg_gateway_notice_")
	require.Contains(t, string(out), `"content":"hi"`)
}

// TestHasReplayMarkerAdaptiveSwapAndBoundaries exercises dense anchor regions
// that trigger anchor swapping in containsAdaptive (dense CJK 0xA3 bytes,
// dense escaped backslashes, dense underscores, dense 'w'/'6' bytes) with
// markers placed before, at, and after the swap boundary and at every alignment.
func TestHasReplayMarkerAdaptiveSwapAndBoundaries(t *testing.T) {
	markers := [][]byte{
		[]byte(noticeFence),
		[]byte(`\u2063\u2063`),
		[]byte("msg_gateway_notice_"),
	}
	densePrefixes := [][]byte{
		bytes.Repeat([]byte{0xE4, 0xB8, 0xA3}, 16), // dense 0xA3 CJK bytes
		bytes.Repeat([]byte{0xE2, 0x80, 0x94}, 16), // dense 0xE2 em-dash bytes
		bytes.Repeat([]byte(`\n`), 32),             // dense '\\' escapes
		bytes.Repeat([]byte("666666"), 16),         // dense '6' digits
		bytes.Repeat([]byte("a_b_"), 24),           // dense '_' identifiers
		bytes.Repeat([]byte("wwww"), 24),           // dense 'w' chars
	}
	for _, prefix := range densePrefixes {
		require.False(t, hasReplayMarker(prefix), "prefix alone must not match")
		for _, marker := range markers {
			for pad := 0; pad < 16; pad++ {
				p := append(append([]byte(nil), prefix...), bytes.Repeat([]byte("x"), pad)...)
				withMarker := append(append([]byte(nil), p...), marker...)
				require.True(t, hasReplayMarker(withMarker), "missed marker %q after prefix pad=%d", marker, pad)
				withTail := append(append([]byte(nil), withMarker...), prefix...)
				require.True(t, hasReplayMarker(withTail), "missed marker %q in middle pad=%d", marker, pad)
				// Truncated by 1 byte at start or end must not match.
				require.False(t, hasReplayMarker(append(append([]byte(nil), p...), marker[:len(marker)-1]...)))
				require.False(t, hasReplayMarker(append(append([]byte(nil), p...), marker[1:]...)))
			}
		}
	}
	// Lengths shorter than the shortest marker must return false cleanly.
	for l := 0; l < len(replayFence); l++ {
		require.False(t, hasReplayMarker(replayFence[:l]))
	}
}
