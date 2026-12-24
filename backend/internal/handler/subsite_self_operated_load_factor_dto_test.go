package handler

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestToSubsiteSelfOperatedAccountDTO_NormalizesNonPositiveLoadFactor(t *testing.T) {
	zero := 0
	neg := -3
	pos := 18

	zeroDTO := toSubsiteSelfOperatedAccountDTO(&service.Account{
		ID:          1,
		Name:        "Legacy Zero",
		Concurrency: 5,
		LoadFactor:  &zero,
	}, nil, false)
	require.NotNil(t, zeroDTO.Account)
	require.Nil(t, zeroDTO.Account.LoadFactor)

	negDTO := toSubsiteSelfOperatedAccountDTO(&service.Account{
		ID:          2,
		Name:        "Legacy Negative",
		Concurrency: 5,
		LoadFactor:  &neg,
	}, nil, false)
	require.NotNil(t, negDTO.Account)
	require.Nil(t, negDTO.Account.LoadFactor)

	posDTO := toSubsiteSelfOperatedAccountDTO(&service.Account{
		ID:          3,
		Name:        "Positive",
		Concurrency: 5,
		LoadFactor:  &pos,
	}, nil, false)
	require.NotNil(t, posDTO.Account)
	require.NotNil(t, posDTO.Account.LoadFactor)
	require.Equal(t, 18, *posDTO.Account.LoadFactor)
}
