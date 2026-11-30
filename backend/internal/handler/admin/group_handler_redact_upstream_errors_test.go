package admin

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupRequestsDecodeRedactUpstreamErrors(t *testing.T) {
	var createExplicitFalse CreateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"g","platform":"openai","redact_upstream_errors":false}`), &createExplicitFalse))
	require.NotNil(t, createExplicitFalse.RedactUpstreamErrors)
	require.False(t, *createExplicitFalse.RedactUpstreamErrors)

	var createOmitted CreateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"g","platform":"openai"}`), &createOmitted))
	require.Nil(t, createOmitted.RedactUpstreamErrors)

	var updateExplicitTrue UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"redact_upstream_errors":true}`), &updateExplicitTrue))
	require.NotNil(t, updateExplicitTrue.RedactUpstreamErrors)
	require.True(t, *updateExplicitTrue.RedactUpstreamErrors)

	var updateOmitted UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"renamed"}`), &updateOmitted))
	require.Nil(t, updateOmitted.RedactUpstreamErrors)
}
