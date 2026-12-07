//go:build unit && !race

package ipnotice

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeReplayNoOpMarkerZeroAllocs(t *testing.T) {
	base := perf18Body(200<<10, "code")
	userNeedle := `{"role":"user","content":[{"type":"text","text":"`
	idx := strings.Index(string(base), userNeedle)
	require.GreaterOrEqual(t, idx, 0)
	insertAt := idx + len(userNeedle)
	marker := []byte(RenderNotice("user quoted notice"))
	body := make([]byte, 0, len(base)+len(marker))
	body = append(body, base[:insertAt]...)
	body = append(body, marker...)
	body = append(body, base[insertAt:]...)
	require.True(t, hasReplayMarker(body))

	allocs := testing.AllocsPerRun(50, func() {
		out := NormalizeReplay(body, Anthropic)
		if len(out) != len(body) || &out[0] != &body[0] {
			t.Fatal("expected original slice without sjson rewrite")
		}
	})
	require.Zero(t, allocs, "no-op marker NormalizeReplay must perform zero allocations")
}
