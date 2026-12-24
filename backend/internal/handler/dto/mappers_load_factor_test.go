package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountFromService_NormalizesNonPositiveLoadFactor(t *testing.T) {
	zero := 0
	neg := -4
	pos := 24

	for _, tc := range []struct {
		name      string
		in        *int
		wantNil   bool
		wantValue int
	}{
		{name: "nil", in: nil, wantNil: true},
		{name: "legacy zero", in: &zero, wantNil: true},
		{name: "legacy negative", in: &neg, wantNil: true},
		{name: "positive", in: &pos, wantNil: false, wantValue: 24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := AccountFromService(&service.Account{
				ID:          1,
				Name:        "acc",
				Concurrency: 5,
				LoadFactor:  tc.in,
			})
			require.NotNil(t, out)
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			var decoded map[string]any
			require.NoError(t, json.Unmarshal(raw, &decoded))

			if tc.wantNil {
				require.Nil(t, out.LoadFactor)
				_, hasKey := decoded["load_factor"]
				require.False(t, hasKey, "non-positive load_factor should be omitted from JSON")
				return
			}
			require.NotNil(t, out.LoadFactor)
			require.Equal(t, tc.wantValue, *out.LoadFactor)
			require.Equal(t, float64(tc.wantValue), decoded["load_factor"])
		})
	}
}
