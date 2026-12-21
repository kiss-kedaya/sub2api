package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpstreamChannelDeleteAndUpdateCheckRowsAffected(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := NewUpstreamChannelRepository(db)

	mock.ExpectExec("DELETE FROM upstream_channels").WithArgs(int64(999)).WillReturnResult(sqlmock.NewResult(0, 0))
	err = repo.DeleteUpstreamChannel(context.Background(), 999)
	require.ErrorIs(t, err, service.ErrUpstreamChannelNotFound)

	mock.ExpectExec("UPDATE upstream_channels").WillReturnResult(sqlmock.NewResult(0, 0))
	err = repo.UpdateUpstreamChannel(context.Background(), &service.UpstreamChannel{ID: 999, Name: "missing"})
	require.ErrorIs(t, err, service.ErrUpstreamChannelNotFound)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpstreamChannelUpsertAnnouncementsUsesTransactionAndReturnsAddedKeys(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := NewUpstreamChannelRepository(db)
	now := time.Now().UTC()

	mock.ExpectBegin()
	mock.ExpectQuery("INSERT INTO upstream_channel_announcements").
		WillReturnRows(sqlmock.NewRows([]string{"inserted"}).AddRow(false))
	mock.ExpectQuery("INSERT INTO upstream_channel_announcements").
		WillReturnRows(sqlmock.NewRows([]string{"inserted"}).AddRow(true))
	mock.ExpectCommit()

	added, updated, keys, err := repo.UpsertUpstreamAnnouncements(context.Background(), 7, []service.UpstreamAnnouncement{
		{SourceKey: "old-1", Title: "old", Content: "body", PublishedAt: &now},
		{SourceKey: "new-2", Title: "new", Content: "body", PublishedAt: &now},
	})
	require.NoError(t, err)
	require.Equal(t, 1, added)
	require.Equal(t, 1, updated)
	require.Equal(t, []string{"new-2"}, keys)
	require.NoError(t, mock.ExpectationsWereMet())
}
