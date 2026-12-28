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
	out := outRaw.([]any)
	require.Len(t, out, 6, "must preserve all items without dropping history")

	// 1st occurrence stays untouched.
	require.Equal(t, "call_a", out[0].(map[string]any)["call_id"])
	require.Equal(t, "fc_1", out[0].(map[string]any)["id"])
	require.Equal(t, "call_a", out[1].(map[string]any)["call_id"])
	// 2nd occurrence gets _dup2, keeping distinct item id intact.
	require.Equal(t, "call_a_dup2", out[2].(map[string]any)["call_id"])
	require.Equal(t, "fc_2", out[2].(map[string]any)["id"])
	require.Equal(t, "call_a_dup2", out[3].(map[string]any)["call_id"])
	// 3rd occurrence gets _dup3, updating colliding id == call_id as well.
	require.Equal(t, "call_a_dup3", out[4].(map[string]any)["call_id"])
	require.Equal(t, "call_a_dup3", out[4].(map[string]any)["id"])
	require.Equal(t, "call_a_dup3", out[5].(map[string]any)["call_id"])

	// Caller's input slice/maps must not be mutated.
	require.Equal(t, "call_a", input[2].(map[string]any)["call_id"])
	require.Equal(t, "call_a", input[4].(map[string]any)["id"])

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
	out := outRaw.([]any)
	require.Len(t, out, 8)
	require.Equal(t, "call_x", out[0].(map[string]any)["call_id"])
	require.Equal(t, "call_x", out[1].(map[string]any)["call_id"])
	require.Equal(t, "call_x_dup2", out[2].(map[string]any)["call_id"])
	require.Equal(t, "call_x_dup2", out[3].(map[string]any)["call_id"])
	// Skips pre-existing call_x_dup2 -> assigns _dup3 and _dup4.
	require.Equal(t, "call_x_dup3", out[4].(map[string]any)["call_id"])
	require.Equal(t, "call_x_dup3", out[5].(map[string]any)["call_id"])
	require.Equal(t, "call_x_dup4", out[6].(map[string]any)["call_id"])
	require.Equal(t, "call_x_dup4", out[7].(map[string]any)["call_id"])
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
	out := outRaw.([]any)
	require.Len(t, out, 4)
	// Leading orphaned output keeps call_o (prefix untouched); subsequent valid
	// (call, output) pair stays paired on call_o_dup2; trailing orphan gets call_o_dup3.
	require.Equal(t, "call_o", out[0].(map[string]any)["call_id"])
	require.Equal(t, "call_o_dup2", out[1].(map[string]any)["call_id"])
	require.Equal(t, "call_o_dup2", out[2].(map[string]any)["call_id"])
	require.Equal(t, "call_o_dup3", out[3].(map[string]any)["call_id"])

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
	out := outRaw.([]any)
	require.Len(t, out, 3)
	require.Equal(t, "call_p", out[0].(map[string]any)["call_id"])
	require.Equal(t, "call_p_dup2", out[1].(map[string]any)["call_id"])
	require.Equal(t, "call_p_dup2", out[2].(map[string]any)["call_id"])
}
