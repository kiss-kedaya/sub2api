package repository

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUserRepositoryRegistrationIPLimitWindowAndPermanent(t *testing.T) {
	repo, client := newUserEntRepo(t)
	ctx := context.Background()

	guard := &service.RegistrationIPGuard{
		IPKey:       "203.0.113.10",
		RawIP:       "203.0.113.10",
		MaxCount:    2,
		WindowHours: 24,
	}

	u1 := &service.User{Email: "ip1@example.com", Username: "ip1", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive}
	u2 := &service.User{Email: "ip2@example.com", Username: "ip2", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive}
	u3 := &service.User{Email: "ip3@example.com", Username: "ip3", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive}

	require.NoError(t, repo.CreateWithRegistrationGuards(ctx, u1, service.RegistrationGuardOptions{GuardEmailAlias: true, IPLimit: guard}))
	require.NoError(t, repo.CreateWithRegistrationGuards(ctx, u2, service.RegistrationGuardOptions{GuardEmailAlias: true, IPLimit: guard}))

	// Third registration from same IP within window must be rejected.
	err := repo.CreateWithRegistrationGuards(ctx, u3, service.RegistrationGuardOptions{GuardEmailAlias: true, IPLimit: guard})
	require.ErrorIs(t, err, service.ErrRegistrationIPLimitExceeded)

	// Another IP is unaffected.
	otherGuard := &service.RegistrationIPGuard{
		IPKey:       "203.0.113.11",
		RawIP:       "203.0.113.11",
		MaxCount:    2,
		WindowHours: 24,
	}
	uOther := &service.User{Email: "otherip@example.com", Username: "otherip", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive}
	require.NoError(t, repo.CreateWithRegistrationGuards(ctx, uOther, service.RegistrationGuardOptions{GuardEmailAlias: true, IPLimit: otherGuard}))

	// Backdate u1's registration record to 25 hours ago (outside 24h rolling window).
	expiredAt := time.Now().UTC().Add(-25 * time.Hour)
	_, err = client.ExecContext(ctx, `UPDATE user_registration_ips SET created_at = $1 WHERE user_id = $2`, expiredAt, u1.ID)
	require.NoError(t, err)

	// Under permanent cap (WindowHours == 0), expiredAt still counts -> still blocked.
	permanentGuard := &service.RegistrationIPGuard{
		IPKey:       "203.0.113.10",
		RawIP:       "203.0.113.10",
		MaxCount:    2,
		WindowHours: 0,
	}
	err = repo.CreateWithRegistrationGuards(ctx, u3, service.RegistrationGuardOptions{GuardEmailAlias: true, IPLimit: permanentGuard})
	require.ErrorIs(t, err, service.ErrRegistrationIPLimitExceeded)

	// Under 24h rolling window, only u2 is within the window -> u3 succeeds.
	require.NoError(t, repo.CreateWithRegistrationGuards(ctx, u3, service.RegistrationGuardOptions{GuardEmailAlias: true, IPLimit: guard}))

	// Total all-time count for this IP is now 3, rolling 24h count is 2.
	allTime, err := repo.CountRegistrationsByIP(ctx, "203.0.113.10", nil)
	require.NoError(t, err)
	require.Equal(t, 3, allTime)

	cutoff := time.Now().UTC().Add(-24 * time.Hour)
	inWindow, err := repo.CountRegistrationsByIP(ctx, "203.0.113.10", &cutoff)
	require.NoError(t, err)
	require.Equal(t, 2, inWindow)
}

func TestUserRepositoryRegistrationIPRollbackDoesNotBurnQuota(t *testing.T) {
	repo, client := newUserEntRepo(t)
	ctx := context.Background()

	guard := &service.RegistrationIPGuard{
		IPKey:       "198.51.100.42",
		RawIP:       "198.51.100.42",
		MaxCount:    1,
		WindowHours: 24,
	}

	// Simulate an outer registration transaction (e.g. create user + claim invitation) that rolls back.
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)

	uRolledBack := &service.User{Email: "rollback@example.com", Username: "rb", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive}
	require.NoError(t, repo.CreateWithRegistrationGuards(txCtx, uRolledBack, service.RegistrationGuardOptions{
		GuardEmailAlias: true,
		IPLimit:         guard,
	}))
	require.NoError(t, tx.Rollback())

	count, err := repo.CountRegistrationsByIP(ctx, guard.IPKey, nil)
	require.NoError(t, err)
	require.Equal(t, 0, count, "rolled-back registration must not burn IP quota")

	// Next real registration from the same IP succeeds.
	uReal := &service.User{Email: "real@example.com", Username: "real", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive}
	require.NoError(t, repo.CreateWithRegistrationGuards(ctx, uReal, service.RegistrationGuardOptions{
		GuardEmailAlias: true,
		IPLimit:         guard,
	}))

	// DeleteRegistrationIPByUserID (OAuth rollback cleanup) restores quota cleanly.
	require.NoError(t, repo.DeleteRegistrationIPByUserID(ctx, uReal.ID))
	count, err = repo.CountRegistrationsByIP(ctx, guard.IPKey, nil)
	require.NoError(t, err)
	require.Equal(t, 0, count)
}

func TestUserRepositoryRegistrationIPConcurrentSafety(t *testing.T) {
	repo, _ := newUserEntRepo(t)
	ctx := context.Background()

	guard := &service.RegistrationIPGuard{
		IPKey:       "2001:db8:abcd:1234::/64",
		RawIP:       "2001:db8:abcd:1234::1",
		MaxCount:    2,
		WindowHours: 24,
	}

	const workers = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			u := &service.User{
				Email:        fmt.Sprintf("concurrent-%d@example.com", idx),
				Username:     fmt.Sprintf("concurrent-%d", idx),
				PasswordHash: "hash",
				Role:         service.RoleUser,
				Status:       service.StatusActive,
			}
			errs <- repo.CreateWithRegistrationGuards(ctx, u, service.RegistrationGuardOptions{
				GuardEmailAlias: true,
				IPLimit:         guard,
			})
		}(i)
	}

	close(start)
	wg.Wait()
	close(errs)

	successes := 0
	exceeded := 0
	for err := range errs {
		switch {
		case err == nil:
			successes++
		case err == service.ErrRegistrationIPLimitExceeded:
			exceeded++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}

	require.Equal(t, 2, successes, "at most MaxCount concurrent registrations may succeed")
	require.Equal(t, workers-2, exceeded)

	count, err := repo.CountRegistrationsByIP(ctx, guard.IPKey, nil)
	require.NoError(t, err)
	require.Equal(t, 2, count)
}

func TestUserRepositoryManualCreateBypassesIPLimit(t *testing.T) {
	repo, _ := newUserEntRepo(t)
	ctx := context.Background()

	guard := &service.RegistrationIPGuard{
		IPKey:       "203.0.113.77",
		RawIP:       "203.0.113.77",
		MaxCount:    1,
		WindowHours: 24,
	}
	u1 := &service.User{Email: "self@example.com", Username: "self", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive}
	require.NoError(t, repo.CreateWithRegistrationGuards(ctx, u1, service.RegistrationGuardOptions{GuardEmailAlias: true, IPLimit: guard}))

	// Admin manual Create and subsite-owner CreateWithEmailAliasGuard never enforce IP cap.
	adminUser := &service.User{Email: "admin-created@example.com", Username: "adm", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive}
	require.NoError(t, repo.Create(ctx, adminUser))

	subsiteUser := &service.User{Email: "subsite-created@example.com", Username: "sub", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive}
	require.NoError(t, repo.CreateWithEmailAliasGuard(ctx, subsiteUser))
}
