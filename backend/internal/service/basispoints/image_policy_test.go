package basispoints

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func policyImageMessage(n int) object {
	parts := []any{}
	for i := 0; i < n; i++ {
		parts = append(parts, object{"type": "input_image", "image_url": "data:image/png;base64,synthetic"})
	}
	return object{"role": "user", "content": parts}
}
func policyHistory(t *testing.T, items ...any) *ImageHistory {
	t.Helper()
	raw, e := json.Marshal(object{"model": "test-model", "input": items})
	require.NoError(t, e)
	h, e := InspectImageHistory(raw)
	require.NoError(t, e)
	return h
}
func TestImagePolicyHistorySplit(t *testing.T) {
	old := policyHistory(t, policyImageMessage(19))
	snapshot := old.Progress()
	h := policyHistory(t, old.Input[0], message("assistant", "seen"), policyImageMessage(2))
	require.Equal(t, 21, h.Count)
	split, e := h.Split(&snapshot)
	require.NoError(t, e)
	require.Equal(t, 1, split)
	require.Equal(t, 2, CountInlineImages(h.Input[split:]))
	split, e = h.Split(nil)
	require.NoError(t, e)
	require.Equal(t, 2, split)
	unrelated := ImageProgress{Count: 1, Digest: "other"}
	split, e = h.Split(&unrelated)
	require.NoError(t, e)
	require.Equal(t, 2, split)
	raw, e := h.WithInput(h.Input[:split], true)
	require.NoError(t, e)
	require.Contains(t, string(raw), "compaction_trigger")
	require.Contains(t, string(raw), "none")
}
func TestImagePolicyToolTail(t *testing.T) {
	for _, kind := range []string{"function", "custom_tool"} {
		t.Run(kind, func(t *testing.T) {
			call := object{"type": kind + "_call", "call_id": "call-a"}
			out := object{"type": kind + "_call_output", "call_id": "call-a", "output": policyImageMessage(2)["content"]}
			h := policyHistory(t, policyImageMessage(19), message("assistant", "history"), call, out)
			split, e := h.Split(nil)
			require.NoError(t, e)
			require.Equal(t, 2, split)
			require.Equal(t, 2, CountInlineImages(h.Input[split:]))
			_, e = policyHistory(t, policyImageMessage(19), out).Split(nil)
			require.Error(t, e)
		})
	}
}
func TestImagePolicyCountsOnlyTypedInlineContent(t *testing.T) {
	h := policyHistory(t, object{"type": "agent_message", "content": policyImageMessage(2)["content"]}, object{"type": "function_call", "arguments": policyImageMessage(5)}, object{"role": "user", "content": []any{object{"type": "input_image", "image_url": "https://example.com/image.png"}, object{"type": "input_image", "file_id": "file-existing"}}})
	require.Equal(t, 2, h.Count)
}

func TestImagePolicyReconcilePreservesNewInputsAndMultipleCycles(t *testing.T) {
	h := policyHistory(t, policyImageMessage(19), message("assistant", "seen"), policyImageMessage(2))
	marker := object{"type": "compaction", "encrypted_content": "state-one"}
	cp, e := h.Checkpoint(2, []any{marker})
	require.NoError(t, e)
	original := append([]any{}, h.Input...)
	h.Input = append(h.Input, marker, message("assistant", "continued"), policyImageMessage(1))
	changed, e := h.Reconcile([]ImageCheckpoint{cp})
	require.NoError(t, e)
	require.True(t, changed)
	require.Equal(t, 3, h.Count)
	require.Equal(t, original[2], h.Input[1])
	canonical := append([]any{}, h.Input...)
	marker2 := object{"type": "compaction", "encrypted_content": "state-two"}
	cp2, e := h.Checkpoint(3, []any{marker2})
	require.NoError(t, e)
	raw := policyHistory(t, append(append(append([]any{}, original...), marker, message("assistant", "continued"), policyImageMessage(1)), marker2, message("assistant", "again"))...)
	changed, e = raw.Reconcile([]ImageCheckpoint{cp, cp2})
	require.NoError(t, e)
	require.True(t, changed)
	require.Equal(t, 1, raw.Count)
	require.Equal(t, canonical[3], raw.Input[1])
	encoded, _ := json.Marshal([]ImageCheckpoint{cp, cp2})
	require.NotContains(t, string(encoded), "state-one")
	require.NotContains(t, string(encoded), "base64")
}
func TestImagePolicyReconcileRejectsChangedWindowAndHandlesRetries(t *testing.T) {
	h := policyHistory(t, policyImageMessage(19), message("assistant", "seen"), policyImageMessage(2))
	marker := object{"type": "compaction", "encrypted_content": "authentic"}
	cp, e := h.Checkpoint(2, []any{marker})
	require.NoError(t, e)
	changed, e := h.Reconcile([]ImageCheckpoint{cp})
	require.NoError(t, e)
	require.False(t, changed)
	h.Input = append(h.Input, object{"type": "compaction", "encrypted_content": "tampered"})
	_, e = h.Reconcile([]ImageCheckpoint{cp})
	require.Error(t, e)
	// A client that has already replaced its history is left untouched.
	normalized := policyHistory(t, marker, policyImageMessage(2))
	changed, e = normalized.Reconcile([]ImageCheckpoint{cp})
	require.NoError(t, e)
	require.False(t, changed)
	require.Equal(t, 2, normalized.Count)
}
