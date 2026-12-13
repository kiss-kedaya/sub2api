//go:build integration

package repository

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (s *UserRepoSuite) TestCreate_CreatesEmailAuthIdentityForNormalEmail() {
	user := &service.User{
		Email:        "repo-create@example.com",
		PasswordHash: "test-password-hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
		Concurrency:  2,
	}

	s.Require().NoError(s.repo.Create(s.ctx, user))

	identity, err := service.GetAuthIdentityByProviderSubject(s.ctx, s.client, "email", "email", service.AuthSubjectMatch{Plaintext: "repo-create@example.com"})
	s.Require().NoError(err)
	s.Require().Equal(user.ID, identity.UserID)
}

func (s *UserRepoSuite) TestCreate_SkipsEmailAuthIdentityForSyntheticLinuxDoEmail() {
	user := &service.User{
		Email:        "linuxdo-legacy-user@linuxdo-connect.invalid",
		PasswordHash: "test-password-hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
		Concurrency:  2,
	}

	s.Require().NoError(s.repo.Create(s.ctx, user))

	count, err := service.CountAuthIdentitiesByUserID(s.ctx, s.client, user.ID, "email")
	s.Require().NoError(err)
	s.Require().Zero(count)
}

func (s *UserRepoSuite) TestUpdate_ReplacesEmailAuthIdentityWhenEmailChanges() {
	user := s.mustCreateUser(&service.User{
		Email: "before-update@example.com",
	})

	user.Email = "after-update@example.com"
	s.Require().NoError(s.repo.Update(s.ctx, user, service.UserUpdateFields{Email: true}))

	newIdentity, err := service.GetAuthIdentityByProviderSubject(s.ctx, s.client, "email", "email", service.AuthSubjectMatch{Plaintext: "after-update@example.com"})
	s.Require().NoError(err)
	s.Require().Equal(user.ID, newIdentity.UserID)

	oldCount, err := service.CountAuthIdentitiesForUser(context.Background(), s.client, user.ID, "email", []string{"email"}, service.AuthSubjectMatch{Plaintext: "before-update@example.com"})
	s.Require().NoError(err)
	s.Require().Zero(oldCount)
}
