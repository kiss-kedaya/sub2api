package securityaudit

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildEventWhereEscapesLikeWildcards(t *testing.T) {
	where, args := buildEventWhere(EventFilter{Keyword: `a_b%\`}, 1)
	require.Contains(t, where, "e.request_id ILIKE $1")
	require.Contains(t, where, "e.api_key_name_snapshot ILIKE $1")
	require.Equal(t, []any{`%a\_b\%\\%`}, args)
}
