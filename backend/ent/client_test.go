package ent_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func openSQLiteTestClient(t *testing.T) *ent.Client {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()))
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	client := enttest.NewClient(t, enttest.WithOptions(ent.Driver(ent.OpenDB(ent.DialectSQLite, db))))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestClientTxLifecycleAndHooks(t *testing.T) {
	ctx := context.Background()
	client := openSQLiteTestClient(t)

	require.Equal(t, ent.DialectSQLite, client.Dialect())
	require.False(t, client.IsTx())
	require.NotNil(t, client.DB())

	tx, err := client.Tx(ctx)
	require.NoError(t, err)

	txClient := tx.Client()
	require.True(t, txClient.IsTx())
	require.Nil(t, txClient.DB())
	require.Equal(t, ent.DialectSQLite, txClient.Dialect())

	_, nestedErr := txClient.Tx(ctx)
	require.ErrorIs(t, nestedErr, ent.ErrTxStarted)
	_, nestedBeginErr := txClient.BeginTx(ctx, nil)
	require.ErrorIs(t, nestedBeginErr, ent.ErrTxStarted)

	txCtx := ent.NewTxContext(ctx, tx)
	require.Equal(t, tx, ent.TxFromContext(txCtx))
	require.Nil(t, ent.TxFromContext(ent.WithoutTx(txCtx)))

	var order []string
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(c context.Context, committed *ent.Tx) error {
			order = append(order, "before-1")
			if err := next.Commit(c, committed); err != nil {
				return err
			}
			order = append(order, "after-1")
			return nil
		})
	})
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(c context.Context, committed *ent.Tx) error {
			order = append(order, "before-2")
			if err := next.Commit(c, committed); err != nil {
				return err
			}
			order = append(order, "after-2")
			return nil
		})
	})

	_, err = txClient.ExecContext(txCtx, `INSERT INTO users (email, password_hash) VALUES ($1, $2)`, "a@example.com", "hash")
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.Equal(t, []string{"before-1", "before-2", "after-2", "after-1"}, order)

	var count int
	rows, err := client.QueryContext(ctx, `SELECT COUNT(*) FROM users WHERE email = $1`, "a@example.com")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next())
	require.NoError(t, rows.Scan(&count))
	require.Equal(t, 1, count)
}

func TestClientRollbackHookAndErrors(t *testing.T) {
	ctx := context.Background()
	client := openSQLiteTestClient(t)

	tx, err := client.BeginTx(ctx, &sql.TxOptions{})
	require.NoError(t, err)

	rolledBack := false
	tx.OnRollback(func(next ent.Rollbacker) ent.Rollbacker {
		return ent.RollbackFunc(func(c context.Context, rtx *ent.Tx) error {
			err := next.Rollback(c, rtx)
			rolledBack = true
			return err
		})
	})

	_, err = tx.ExecContext(ctx, `INSERT INTO users (email, password_hash) VALUES ($1, $2)`, "rb@example.com", "hash")
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	require.True(t, rolledBack)

	var count int
	rows, err := client.QueryContext(ctx, `SELECT COUNT(*) FROM users WHERE email = $1`, "rb@example.com")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next())
	require.NoError(t, rows.Scan(&count))
	require.Equal(t, 0, count)

	nf := ent.NewNotFoundError("user")
	require.True(t, ent.IsNotFound(nf))
	require.Nil(t, ent.MaskNotFound(nf))
	ns := ent.NewNotSingularError("user")
	require.True(t, ent.IsNotSingular(ns))
	cause := errors.New("unique")
	ce := ent.NewConstraintError("dup", cause)
	require.True(t, ent.IsConstraintError(ce))
	require.ErrorIs(t, ce, cause)

	require.False(t, mixins.IsSkipSoftDelete(ctx))
	require.True(t, mixins.IsSkipSoftDelete(mixins.SkipSoftDelete(ctx)))
}
