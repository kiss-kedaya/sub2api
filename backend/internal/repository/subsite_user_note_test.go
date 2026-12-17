//go:build unit

package repository

import (
	"context"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_UpdateSubsiteUserNote(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()

	mock.ExpectExec(`(?s)INSERT INTO subsite_user_notes \(subsite_id, user_id, note, updated_by\).*ON CONFLICT \(subsite_id, user_id\) DO UPDATE`).
		WithArgs(int64(7), int64(101), "VIP customer", int64(900)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	writer, ok := repo.(service.SubsiteUserNoteWriter)
	require.True(t, ok)
	require.NoError(t, writer.UpdateSubsiteUserNote(ctx, 7, 101, "VIP customer", 900))

	mock.ExpectExec(`(?s)INSERT INTO subsite_user_notes \(subsite_id, user_id, note, updated_by\).*ON CONFLICT \(subsite_id, user_id\) DO UPDATE`).
		WithArgs(int64(7), int64(999), "x", int64(900)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	err = writer.UpdateSubsiteUserNote(ctx, 7, 999, "x", 900)
	require.ErrorIs(t, err, service.ErrSubsiteUserNotMember)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ListSubsiteUserNotes(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()

	mock.ExpectQuery(`(?s)SELECT user_id, note\s+FROM subsite_user_notes\s+WHERE subsite_id = \$1\s+AND user_id = ANY\(\$2\)\s+AND note <> ''`).
		WithArgs(int64(7), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "note"}).
			AddRow(int64(101), "VIP customer").
			AddRow(int64(102), "Second note"))

	reader, ok := repo.(service.SubsiteUserNoteReader)
	require.True(t, ok)
	notes, err := reader.ListSubsiteUserNotes(ctx, 7, []int64{101, 102, 103})
	require.NoError(t, err)
	require.Equal(t, map[int64]string{101: "VIP customer", 102: "Second note"}, notes)
	require.NoError(t, mock.ExpectationsWereMet())

	empty, err := reader.ListSubsiteUserNotes(ctx, 7, nil)
	require.NoError(t, err)
	require.Empty(t, empty)
}
