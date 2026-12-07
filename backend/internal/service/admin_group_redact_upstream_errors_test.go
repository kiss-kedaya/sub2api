//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func TestAdminCreateGroupRedactUpstreamErrorsDefaultsOpenAIOnly(t *testing.T) {
	platforms := []struct {
		platform    string
		wantDefault bool
	}{
		{PlatformOpenAI, true},
		{PlatformAnthropic, false},
		{PlatformGemini, false},
		{PlatformAntigravity, false},
		{PlatformGrok, false},
		{PlatformDeepseek, false},
		{PlatformComposite, false},
	}
	for _, tc := range platforms {
		t.Run(tc.platform+"_default", func(t *testing.T) {
			repo := &groupRepoStubForAdmin{}
			svc := &adminServiceImpl{groupRepo: repo}
			created, err := svc.CreateGroup(t.Context(), &CreateGroupInput{
				Name: "err-redact-" + tc.platform, Platform: tc.platform, RateMultiplier: 1,
			})
			require.NoError(t, err)
			require.NotNil(t, repo.created)
			require.Equal(t, tc.wantDefault, created.RedactUpstreamErrors)
			require.Equal(t, tc.wantDefault, repo.created.RedactUpstreamErrors)
		})
	}

	explicitFalse := false
	repoOpenAI := &groupRepoStubForAdmin{}
	svcOpenAI := &adminServiceImpl{groupRepo: repoOpenAI}
	createdOpenAI, err := svcOpenAI.CreateGroup(t.Context(), &CreateGroupInput{
		Name: "openai-opt-out", Platform: PlatformOpenAI, RateMultiplier: 1,
		RedactUpstreamErrors: &explicitFalse,
	})
	require.NoError(t, err)
	require.False(t, createdOpenAI.RedactUpstreamErrors)

	explicitTrue := true
	repoAnthropic := &groupRepoStubForAdmin{}
	svcAnthropic := &adminServiceImpl{groupRepo: repoAnthropic}
	createdAnthropic, err := svcAnthropic.CreateGroup(t.Context(), &CreateGroupInput{
		Name: "anthropic-opt-in", Platform: PlatformAnthropic, RateMultiplier: 1,
		RedactUpstreamErrors: &explicitTrue,
	})
	require.NoError(t, err)
	require.True(t, createdAnthropic.RedactUpstreamErrors)
}

func TestAdminUpdateGroupRedactUpstreamErrorsPreservesOmittedAndInvalidatesCache(t *testing.T) {
	enabled, disabled := true, false
	for _, tc := range []struct {
		name     string
		previous bool
		input    *bool
		want     bool
	}{
		{name: "enable", previous: false, input: &enabled, want: true},
		{name: "disable", previous: true, input: &disabled, want: false},
		{name: "omitted keeps enabled", previous: true, input: nil, want: true},
		{name: "omitted keeps disabled", previous: false, input: nil, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &groupRepoStubForAdmin{getByID: &Group{
				ID: 23, Name: "policy", Platform: PlatformAnthropic, Status: StatusActive,
				RedactUpstreamErrors: tc.previous,
			}}
			invalidator := &authCacheInvalidatorStub{}
			svc := &adminServiceImpl{groupRepo: repo, authCacheInvalidator: invalidator}
			updated, err := svc.UpdateGroup(context.Background(), 23, &UpdateGroupInput{
				RedactUpstreamErrors: tc.input,
			})
			require.NoError(t, err)
			require.NotNil(t, repo.updated)
			require.Equal(t, tc.want, updated.RedactUpstreamErrors)
			require.Equal(t, tc.want, repo.updated.RedactUpstreamErrors)
			require.Equal(t, []int64{23}, invalidator.groupIDs)
		})
	}
}

type groupRepoWithFilterStub struct {
	groupRepoStubForAdmin
	capturedFilters GroupListFilters
	groups          []Group
}

func (r *groupRepoWithFilterStub) ListWithGroupFilters(_ context.Context, _ pagination.PaginationParams, filters GroupListFilters) ([]Group, *pagination.PaginationResult, error) {
	r.capturedFilters = filters
	return r.groups, &pagination.PaginationResult{Total: int64(len(r.groups))}, nil
}

func TestAdminListGroupsWithFiltersForwardsRedactFilter(t *testing.T) {
	want := true
	repo := &groupRepoWithFilterStub{groups: []Group{{ID: 1, Platform: PlatformOpenAI, RedactUpstreamErrors: true}}}
	svc := &adminServiceImpl{groupRepo: repo}
	groups, total, err := svc.ListGroupsWithFilters(context.Background(), 1, 20, GroupListFilters{
		Platform:             PlatformOpenAI,
		RedactUpstreamErrors: &want,
	}, "sort_order", "asc")
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, groups, 1)
	require.NotNil(t, repo.capturedFilters.RedactUpstreamErrors)
	require.True(t, *repo.capturedFilters.RedactUpstreamErrors)
}

func TestAdminGroupSearchProviderBaseURLValidationAndOriginKeyBinding(t *testing.T) {
	repo := &groupRepoStubForAdmin{}
	svc := &adminServiceImpl{groupRepo: repo}

	// Private/non-https search_provider_base_url rejected on create.
	for _, bad := range []string{"http://127.0.0.1:8080", "https://169.254.169.254/latest", "file:///etc/passwd", "https://user:pass@search.example.com"} {
		badURL := bad
		_, err := svc.CreateGroup(context.Background(), &CreateGroupInput{
			Name: "ds-bad", Platform: PlatformDeepseek, RateMultiplier: 1,
			SearchProviderBaseURL: &badURL,
		})
		require.Error(t, err, "expected invalid search_provider_base_url %q to be rejected", bad)
	}

	// Changing search_provider_base_url origin without clearing/replacing stored key must fail.
	oldBase := "https://search-a.example.com/v1"
	oldKey := "test-search-provider-secret"
	repoUpdate := &groupRepoStubForAdmin{getByID: &Group{
		ID: 44, Name: "ds-group", Platform: PlatformDeepseek, Status: StatusActive,
		SearchProviderBaseURL: &oldBase,
		SearchProviderAPIKey:  &oldKey,
	}}
	svcUpdate := &adminServiceImpl{groupRepo: repoUpdate}

	newOrigin := "https://search-b.example.com/v1"
	_, err := svcUpdate.UpdateGroup(context.Background(), 44, &UpdateGroupInput{
		SearchProviderBaseURL: &newOrigin,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "search_provider_api_key")

	// Same-origin path update may keep stored key.
	sameOriginNewPath := "https://search-a.example.com/v2"
	updated, err := svcUpdate.UpdateGroup(context.Background(), 44, &UpdateGroupInput{
		SearchProviderBaseURL: &sameOriginNewPath,
	})
	require.NoError(t, err)
	require.NotNil(t, updated.SearchProviderAPIKey)
	require.Equal(t, oldKey, *updated.SearchProviderAPIKey)

	// Origin change with explicit new key succeeds.
	newKey := "test-search-provider-secret-v2"
	updated2, err := svcUpdate.UpdateGroup(context.Background(), 44, &UpdateGroupInput{
		SearchProviderBaseURL: &newOrigin,
		SearchProviderAPIKey:  &newKey,
	})
	require.NoError(t, err)
	require.Equal(t, newKey, *updated2.SearchProviderAPIKey)
}
