//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAdminCreateGroupStrictMessagesValidationIsOptInForEveryPlatform(t *testing.T) {
	for _, platform := range []string{PlatformMiniMax, PlatformAnthropic, PlatformOpenAI, PlatformDeepseek, PlatformKimi, PlatformZhipu, PlatformComposite} {
		t.Run(platform, func(t *testing.T) {
			for _, enabled := range []bool{false, true} {
				repo := &groupRepoStubForAdmin{}
				svc := &adminServiceImpl{groupRepo: repo}
				created, err := svc.CreateGroup(t.Context(), &CreateGroupInput{
					Name: "strict-messages-policy", Platform: platform, RateMultiplier: 1,
					StrictMessagesValidation: enabled,
				})
				require.NoError(t, err)
				require.NotNil(t, repo.created)
				require.Equal(t, enabled, created.StrictMessagesValidation)
				require.Equal(t, enabled, repo.created.StrictMessagesValidation)
			}
		})
	}
}

func TestAdminUpdateGroupStrictMessagesValidationPreservesOmittedAndExplicitFalse(t *testing.T) {
	enabled, disabled := true, false
	for _, test := range []struct {
		name     string
		previous bool
		input    *bool
		want     bool
	}{
		{name: "enable", input: &enabled, want: true},
		{name: "explicitly disable", previous: true, input: &disabled},
		{name: "omitted stays enabled", previous: true, want: true},
		{name: "omitted stays disabled"},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := &groupRepoStubForAdmin{getByID: &Group{
				ID: 42, Name: "minimax-strict", Platform: PlatformMiniMax, Status: StatusActive,
				StrictMessagesValidation: test.previous,
			}}
			invalidator := &authCacheInvalidatorStub{}
			svc := &adminServiceImpl{groupRepo: repo, authCacheInvalidator: invalidator}
			updated, err := svc.UpdateGroup(context.Background(), 42, &UpdateGroupInput{StrictMessagesValidation: test.input})
			require.NoError(t, err)
			require.NotNil(t, repo.updated)
			require.Equal(t, test.want, updated.StrictMessagesValidation)
			require.Equal(t, test.want, repo.updated.StrictMessagesValidation)
			require.Equal(t, []int64{42}, invalidator.groupIDs)
		})
	}
}
