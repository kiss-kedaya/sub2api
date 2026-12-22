package admin

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupRequestsDecodeStrictMessagesValidation(t *testing.T) {
	var create CreateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"minimax-strict","strict_messages_validation":true}`), &create))
	require.True(t, create.StrictMessagesValidation)
	var createDefault CreateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"minimax-strict"}`), &createDefault))
	require.False(t, createDefault.StrictMessagesValidation)

	var update UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"strict_messages_validation":false}`), &update))
	require.NotNil(t, update.StrictMessagesValidation)
	require.False(t, *update.StrictMessagesValidation)
	var omitted UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &omitted))
	require.Nil(t, omitted.StrictMessagesValidation)
}
