package middleware

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type wave5FastAuthUserReader struct {
	getByIDCalls        int
	getByIDForAuthCalls int
}

func (r *wave5FastAuthUserReader) GetByID(_ context.Context, id int64) (*service.User, error) {
	r.getByIDCalls++
	return &service.User{ID: id}, nil
}

func (r *wave5FastAuthUserReader) GetByIDForAuth(_ context.Context, id int64) (*service.User, error) {
	r.getByIDForAuthCalls++
	return &service.User{ID: id}, nil
}

type wave5LegacyAuthUserReader struct {
	getByIDCalls int
}

func (r *wave5LegacyAuthUserReader) GetByID(_ context.Context, id int64) (*service.User, error) {
	r.getByIDCalls++
	return &service.User{ID: id}, nil
}

func TestLoadUserForAuth_PrefersFastAuthReader(t *testing.T) {
	t.Parallel()

	fast := &wave5FastAuthUserReader{}
	u, err := loadUserForAuth(context.Background(), fast, 7)
	require.NoError(t, err)
	require.Equal(t, int64(7), u.ID)
	require.Equal(t, 1, fast.getByIDForAuthCalls)
	require.Equal(t, 0, fast.getByIDCalls)

	legacy := &wave5LegacyAuthUserReader{}
	u, err = loadUserForAuth(context.Background(), legacy, 9)
	require.NoError(t, err)
	require.Equal(t, int64(9), u.ID)
	require.Equal(t, 1, legacy.getByIDCalls)
}
