package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAdminGroupStrictMessagesValidationIsExplicitAndNotExposedToUsers(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		group := &service.Group{ID: 42, Name: "minimax-strict", StrictMessagesValidation: enabled}
		payload, err := json.Marshal(GroupFromServiceAdmin(group))
		require.NoError(t, err)
		var admin map[string]any
		require.NoError(t, json.Unmarshal(payload, &admin))
		require.Contains(t, admin, "strict_messages_validation")
		require.Equal(t, enabled, admin["strict_messages_validation"])

		userPayload, err := json.Marshal(GroupFromService(group))
		require.NoError(t, err)
		require.NotContains(t, string(userPayload), "strict_messages_validation")
	}
}
