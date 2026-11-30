package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupMapperRedactUpstreamErrorsIsAdminOnly(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		group := &service.Group{ID: 19, Name: "err-policy", RedactUpstreamErrors: enabled}
		adminPayload, err := json.Marshal(GroupFromServiceAdmin(group))
		require.NoError(t, err)
		var admin map[string]any
		require.NoError(t, json.Unmarshal(adminPayload, &admin))
		require.Contains(t, admin, "redact_upstream_errors")
		require.Equal(t, enabled, admin["redact_upstream_errors"])

		userPayload, err := json.Marshal(GroupFromService(group))
		require.NoError(t, err)
		require.NotContains(t, string(userPayload), "redact_upstream_errors")
	}
}
