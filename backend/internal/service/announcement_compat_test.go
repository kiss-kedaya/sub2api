package service

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

type announcementRepoStub struct {
	item         *Announcement
	activeItems  []Announcement
	lastScope    AnnouncementActiveScope
	scopedCalled bool
}

func (s *announcementRepoStub) Create(_ context.Context, a *Announcement) error {
	s.item = a
	return nil
}

func (s *announcementRepoStub) GetByID(_ context.Context, _ int64) (*Announcement, error) {
	if s.item == nil {
		return nil, ErrAnnouncementNotFound
	}
	return s.item, nil
}

func (s *announcementRepoStub) Update(_ context.Context, a *Announcement) error {
	s.item = a
	return nil
}

func (*announcementRepoStub) Delete(context.Context, int64) error {
	return nil
}

func (*announcementRepoStub) List(context.Context, pagination.PaginationParams, AnnouncementListFilters) ([]Announcement, *pagination.PaginationResult, error) {
	return nil, nil, nil
}

func (s *announcementRepoStub) ListActive(context.Context, time.Time) ([]Announcement, error) {
	return s.activeItems, nil
}

func (s *announcementRepoStub) ListActiveForScope(_ context.Context, _ time.Time, scope AnnouncementActiveScope) ([]Announcement, error) {
	s.scopedCalled = true
	s.lastScope = scope
	var out []Announcement
	for _, a := range s.activeItems {
		if announcementMatchesScope(scope, a) {
			out = append(out, a)
		}
	}
	return out, nil
}

type annStubUserRepo struct {
	UserRepository
	users []User
}

func (r *annStubUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	for i := range r.users {
		if r.users[i].ID == id {
			cp := r.users[i]
			return &cp, nil
		}
	}
	return nil, ErrUserNotFound
}

func (r *annStubUserRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, _ UserListFilters) ([]User, *pagination.PaginationResult, error) {
	return r.users, &pagination.PaginationResult{Total: int64(len(r.users)), Page: params.Page, PageSize: params.PageSize}, nil
}

type annStubReadRepo struct {
	AnnouncementReadRepository
}

func (*annStubReadRepo) GetReadMapByUser(context.Context, int64, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

func (*annStubReadRepo) GetReadMapByUsers(context.Context, int64, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}
