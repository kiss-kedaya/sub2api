package apicompat

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRenameDuplicateResponsesCallIDs_NoDuplicatesNoOp(t *testing.T) {
	input := []any{
		map[string]any{"type": "message", "role": "user", "content": "hi"},
		map[string]any{"type": "function_call", "id": "call_1", "call_id": "call_1", "name": "shell", "arguments": `{"cmd":"ls"}`},
		map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "ok"},
		map[string]any{"type": "function_call", "id": "fc_2", "call_id": "call_2", "name": "read", "arguments": `{}`},
		map[string]any{"type": "function_call_output", "call_id": "call_2", "output": "done"},
	}

	out, changed := RenameDuplicateResponsesCallIDs(input)
	require.False(t, changed)
	require.Equal(t, input, out)
}

func TestRenameDuplicateResponsesCallIDs_TwoAndThreeOccurrencesWithOutputs(t *testing.T) {
	input := []any{
		map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_a", "name": "shell", "arguments": `{"n":1}`},
		map[string]any{"type": "function_call_output", "call_id": "call_a", "output": "out1"},
		map[string]any{"type": "function_call", "id": "fc_2", "call_id": "call_a", "name": "shell", "arguments": `{"n":2}`},
		map[string]any{"type": "function_call_output", "call_id": "call_a", "output": "out2"},
		map[string]any{"type": "function_call", "id": "call_a", "call_id": "call_a", "name": "shell", "arguments": `{"n":3}`},
		map[string]any{"type": "function_call_output", "call_id": "call_a", "output": "out3"},
	}

	outRaw, changed := RenameDuplicateResponsesCallIDs(input)
	require.True(t, changed)
	out, ok := outRaw.([]any)
	require.True(t, ok)
	require.Len(t, out, 6, "must preserve all items without dropping history")

	itemMap := func(idx int) map[string]any {
		m, ok := out[idx].(map[string]any)
		require.True(t, ok)
		return m
	}

	// 1st occurrence stays untouched.
	require.Equal(t, "call_a", itemMap(0)["call_id"])
	require.Equal(t, "fc_1", itemMap(0)["id"])
	require.Equal(t, "call_a", itemMap(1)["call_id"])
	// 2nd occurrence gets _dup2, keeping distinct item id intact.
	require.Equal(t, "call_a_dup2", itemMap(2)["call_id"])
	require.Equal(t, "fc_2", itemMap(2)["id"])
	require.Equal(t, "call_a_dup2", itemMap(3)["call_id"])
	// 3rd occurrence gets _dup3, updating colliding id == call_id as well.
	require.Equal(t, "call_a_dup3", itemMap(4)["call_id"])
	require.Equal(t, "call_a_dup3", itemMap(4)["id"])
	require.Equal(t, "call_a_dup3", itemMap(5)["call_id"])

	// Caller's input slice/maps must not be mutated.
	in2, ok := input[2].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "call_a", in2["call_id"])
	in4, ok := input[4].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "call_a", in4["id"])

	// Strictly idempotent on second pass.
	again, changedAgain := RenameDuplicateResponsesCallIDs(out)
	require.False(t, changedAgain)
	require.Equal(t, out, again)
}

func TestRenameDuplicateResponsesCallIDs_CollisionAvoidanceWithExistingDup2(t *testing.T) {
	input := []any{
		map[string]any{"type": "function_call", "call_id": "call_x", "name": "f", "arguments": `{"i":1}`},
		map[string]any{"type": "function_call_output", "call_id": "call_x", "output": "r1"},
		map[string]any{"type": "function_call", "call_id": "call_x_dup2", "name": "f", "arguments": `{"i":2}`},
		map[string]any{"type": "function_call_output", "call_id": "call_x_dup2", "output": "r2"},
		map[string]any{"type": "function_call", "call_id": "call_x", "name": "f", "arguments": `{"i":3}`},
		map[string]any{"type": "function_call_output", "call_id": "call_x", "output": "r3"},
		map[string]any{"type": "function_call", "call_id": "call_x", "name": "f", "arguments": `{"i":4}`},
		map[string]any{"type": "function_call_output", "call_id": "call_x", "output": "r4"},
	}

	outRaw, changed := RenameDuplicateResponsesCallIDs(input)
	require.True(t, changed)
	out, ok := outRaw.([]any)
	require.True(t, ok)
	require.Len(t, out, 8)
	itemMap := func(idx int) map[string]any {
		m, ok := out[idx].(map[string]any)
		require.True(t, ok)
		return m
	}
	require.Equal(t, "call_x", itemMap(0)["call_id"])
	require.Equal(t, "call_x", itemMap(1)["call_id"])
	require.Equal(t, "call_x_dup2", itemMap(2)["call_id"])
	require.Equal(t, "call_x_dup2", itemMap(3)["call_id"])
	// Skips pre-existing call_x_dup2 -> assigns _dup3 and _dup4.
	require.Equal(t, "call_x_dup3", itemMap(4)["call_id"])
	require.Equal(t, "call_x_dup3", itemMap(5)["call_id"])
	require.Equal(t, "call_x_dup4", itemMap(6)["call_id"])
	require.Equal(t, "call_x_dup4", itemMap(7)["call_id"])
}

func TestRenameDuplicateResponsesCallIDs_OutOfOrderAndUnmatchedOutputs(t *testing.T) {
	input := []any{
		map[string]any{"type": "function_call_output", "call_id": "call_o", "output": "early"},
		map[string]any{"type": "function_call", "call_id": "call_o", "name": "f", "arguments": `{}`},
		map[string]any{"type": "function_call_output", "call_id": "call_o", "output": "extra1"},
		map[string]any{"type": "function_call_output", "call_id": "call_o", "output": "extra2"},
	}

	outRaw, changed := RenameDuplicateResponsesCallIDs(input)
	require.True(t, changed)
	out, ok := outRaw.([]any)
	require.True(t, ok)
	require.Len(t, out, 4)
	itemMap := func(idx int) map[string]any {
		m, ok := out[idx].(map[string]any)
		require.True(t, ok)
		return m
	}
	// Leading orphaned output keeps call_o (prefix untouched); subsequent valid
	// (call, output) pair stays paired on call_o_dup2; trailing orphan gets call_o_dup3.
	require.Equal(t, "call_o", itemMap(0)["call_id"])
	require.Equal(t, "call_o_dup2", itemMap(1)["call_id"])
	require.Equal(t, "call_o_dup2", itemMap(2)["call_id"])
	require.Equal(t, "call_o_dup3", itemMap(3)["call_id"])

	_, changedAgain := RenameDuplicateResponsesCallIDs(out)
	require.False(t, changedAgain)
}

func TestRenameDuplicateResponsesCallIDs_OrphanLeadingOutputPreservesSubsequentPair(t *testing.T) {
	input := []any{
		map[string]any{"type": "function_call_output", "call_id": "call_p", "output": "orphan"},
		map[string]any{"type": "function_call", "call_id": "call_p", "name": "shell", "arguments": `{"cmd":"pwd"}`},
		map[string]any{"type": "function_call_output", "call_id": "call_p", "output": "/workspace"},
	}

	outRaw, changed := RenameDuplicateResponsesCallIDs(input)
	require.True(t, changed)
	out, ok := outRaw.([]any)
	require.True(t, ok)
	require.Len(t, out, 3)
	itemMap := func(idx int) map[string]any {
		m, ok := out[idx].(map[string]any)
		require.True(t, ok)
		return m
	}
	require.Equal(t, "call_p", itemMap(0)["call_id"])
	require.Equal(t, "call_p_dup2", itemMap(1)["call_id"])
	require.Equal(t, "call_p_dup2", itemMap(2)["call_id"])
}
