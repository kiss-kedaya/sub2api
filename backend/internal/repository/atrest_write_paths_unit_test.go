package repository

import (
	"context"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// 默认（无 env）：账号凭据写入走明文 SQL，并把 credentials_cipher 清成 NULL。
// 这是「上游凭据不再加密、代码层默认关闭」的核心写路径断言。
func TestUpdateCredentialsWritesPlaintextAndClearsCipherByDefault(t *testing.T) {
	atrest.Reset()
	t.Cleanup(atrest.Reset)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts.*credentials_cipher = NULL.*WHERE id = \$2 AND deleted_at IS NULL AND NOT \(COALESCE\(credentials, '\{\}'::jsonb\) \? '_sealed'\)`).
		WithArgs(`{"api_key":"sk-new"}`, int64(27)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	err = repo.UpdateCredentials(context.Background(), 27, map[string]any{"api_key": "sk-new"})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// BulkUpdate 的凭据补丁同样默认只写明文，并清掉旧密文列。
func TestBulkUpdateCredentialsClearsCipherByDefault(t *testing.T) {
	atrest.Reset()
	t.Cleanup(atrest.Reset)

	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	_, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{
		Credentials: map[string]any{"api_key": "sk-new"},
	})
	require.NoError(t, err)
	require.NotEmpty(t, exec.execQueries)
	query := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, query, "credentials_cipher = NULL",
		"sealing disabled must clear the stale cipher column")
	require.Contains(t, query, "AND NOT (COALESCE(credentials, '{}'::jsonb) ? '_sealed')",
		"sealing disabled must exclude sealed rows before partial JSONB merge + cipher wipe")
	require.NotContains(t, query, "credentials_cipher = COALESCE",
		"sealing disabled must not refresh ciphertext")
	payload, ok := exec.execArgs[0][0].([]byte)
	require.True(t, ok)
	require.JSONEq(t, `{"api_key":"sk-new"}`, string(payload))
}

func TestUpdateCredentialsRefusesSealedProjectionWhenSealingDisabled(t *testing.T) {
	atrest.Reset()
	t.Cleanup(atrest.Reset)

	repo := newAccountRepositoryWithSQL(nil, nil, nil)
	err := repo.UpdateCredentials(context.Background(), 27, map[string]any{
		"_sealed":      true,
		"_sealed_keys": []string{"api_key"},
	})
	require.ErrorIs(t, err, atrest.ErrSealingDisabled)
}

// H6 回归：at-rest 回滚窗口（SUB2API_ATREST_ENABLED=false 但仍保留解密密钥）下，
// 读路径自动解密出明文 map；UpdateCredentials 绝不能对已封存行执行明文 SQL + 清空
// credentials_cipher（否则唯一一份 custom_usage_secrets 永久丢失且整行明文降级）。
func TestUpdateCredentialsRefusesSealedRowWhenSealingDisabled(t *testing.T) {
	configureRepositoryAtRestSealing(t, false)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts.*WHERE id = \$2 AND deleted_at IS NULL AND NOT \(COALESCE\(credentials, '\{\}'::jsonb\) \? '_sealed'\)`).
		WithArgs(`{"access_token":"refreshed-tok"}`, int64(88)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)SELECT \(COALESCE\(credentials, '\{\}'::jsonb\) \? '_sealed'\).*FROM accounts.*WHERE id = \$1 AND deleted_at IS NULL`).
		WithArgs(int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"sealed"}).AddRow(true))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	err = repo.UpdateCredentials(context.Background(), 88, map[string]any{"access_token": "refreshed-tok"})
	require.ErrorIs(t, err, atrest.ErrSealingDisabled)
	require.Contains(t, err.Error(), "custom_usage_secrets")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateCredentialsReturnsNotFoundWhenRowMissingAndSealingDisabled(t *testing.T) {
	atrest.Reset()
	t.Cleanup(atrest.Reset)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts.*WHERE id = \$2 AND deleted_at IS NULL AND NOT \(COALESCE\(credentials, '\{\}'::jsonb\) \? '_sealed'\)`).
		WithArgs(`{"access_token":"refreshed-tok"}`, int64(99)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)SELECT \(COALESCE\(credentials, '\{\}'::jsonb\) \? '_sealed'\).*FROM accounts.*WHERE id = \$1 AND deleted_at IS NULL`).
		WithArgs(int64(99)).
		WillReturnRows(sqlmock.NewRows([]string{"sealed"}))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	err = repo.UpdateCredentials(context.Background(), 99, map[string]any{"access_token": "refreshed-tok"})
	require.ErrorIs(t, err, service.ErrAccountNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkUpdateRefusesSealedProjectionPatchWhenSealingDisabled(t *testing.T) {
	atrest.Reset()
	t.Cleanup(atrest.Reset)

	repo := newAccountRepositoryWithSQL(nil, nil, nil)
	_, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{
		Credentials: map[string]any{"_sealed": true},
	})
	require.ErrorIs(t, err, atrest.ErrSealingDisabled)
}

// When sealing is disabled and a BulkUpdate batch mixes credentials with
// schedulable/timer mutations on any sealed account, BulkUpdate must fail
// closed and roll back BEFORE cancelling timers or executing UPDATE (so no
// skipped sealed account can ever lose timers or be reported as successful).
func TestBulkUpdateCredentialsRejectsSealedAccountsBeforeCancellingTimers(t *testing.T) {
	configureRepositoryAtRestSealing(t, false)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT id, ` + regexp.QuoteMeta("(COALESCE(credentials, '{}'::jsonb) ? '_sealed')") + ` FROM accounts WHERE id = ANY\(\$1\) AND deleted_at IS NULL ORDER BY id FOR UPDATE`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sealed"}).
			AddRow(int64(27), false).
			AddRow(int64(34910), true))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	schedulable := false
	ctx := accounttimer.WithManualIntent(context.Background(), 1)
	affected, err := repo.BulkUpdate(ctx, []int64{27, 34910}, service.AccountBulkUpdate{
		Credentials: map[string]any{"model_mapping": map[string]string{"gpt-5": "gpt-5"}},
		Schedulable: &schedulable,
	})
	require.ErrorIs(t, err, atrest.ErrSealingDisabled)
	require.Zero(t, affected)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRefreshAccountCredentialsCipherRefusesEmptyCipherOnSealedRow(t *testing.T) {
	configureRepositoryAtRest(t)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery(regexp.QuoteMeta("SELECT credentials, COALESCE(credentials_cipher, '')")).
		WithArgs(int64(34910)).
		WillReturnRows(sqlmock.NewRows([]string{"credentials", "credentials_cipher"}).
			AddRow([]byte(`{"_sealed":true,"_sealed_keys":["api_key"]}`), ""))

	err = refreshAccountCredentialsCipher(context.Background(), db, 34910, func(creds map[string]any) {
		creds["model_mapping"] = map[string]string{"a": "a"}
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "credentials_cipher is empty")
	require.NoError(t, mock.ExpectationsWereMet())
}

// 显式开启 sealing 后仍走原加密路径：明文列双写、封存投影去掉敏感值、
// 密文列是可解密的 enc:v2:。
func TestCredentialsStorageParamsKeepEncryptionWhenSealingEnabled(t *testing.T) {
	configureRepositoryAtRest(t)
	plain, sealed, cipher, err := credentialsStorageParams(map[string]any{"api_key": "sk-new", "base_url": "https://api.example.com"})
	require.NoError(t, err)
	require.Contains(t, plain, `"api_key":"sk-new"`, "unsealed row keeps plaintext for rollback")
	require.NotContains(t, sealed, "sk-new", "sealed projection drops sensitive values")
	ciphertext, ok := cipher.(string)
	require.True(t, ok)
	require.True(t, atrest.IsEncrypted(ciphertext), "sealing enabled must produce enc:v2: ciphertext")
	decrypted, err := atrest.DecryptString(ciphertext)
	require.NoError(t, err)
	require.JSONEq(t, plain, decrypted)
}

// OAuth CAS 写路径在静态加密关闭（即便仍保留解密密钥）时必须落明文并清空 credentials_cipher，
// 避免封存行留着旧密文导致 GetByID 读回轮换前的旧 token。
func TestUpdateOpenAIOAuthCredentialsIfUnchanged_ClearsCipherWhenSealingDisabled(t *testing.T) {
	configureRepositoryAtRestSealing(t, false)
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)

	applied, err := repo.UpdateOpenAIOAuthCredentialsIfUnchanged(
		context.Background(),
		42,
		map[string]any{"access_token": "old-at", "refresh_token": "old-rt"},
		nil,
		map[string]any{"access_token": "new-at", "refresh_token": "new-rt"},
	)
	require.NoError(t, err)
	require.True(t, applied)
	require.Len(t, exec.execQueries, 1)
	query := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, query, "AND $8::text IS NOT NULL")
	require.Contains(t, query, "credentials_cipher = $8")
	require.NotContains(t, query, "COALESCE($8, credentials_cipher)")
	require.Nil(t, exec.execArgs[0][7], "sealing disabled must pass NULL credentials_cipher so stale cipher is cleared")
}

func TestUpdateOpenAIOAuthCredentialsIfUnchanged_WritesCipherWhenSealingEnabled(t *testing.T) {
	configureRepositoryAtRest(t)
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)

	applied, err := repo.UpdateOpenAIOAuthCredentialsIfUnchanged(
		context.Background(),
		42,
		map[string]any{"access_token": "old-at", "refresh_token": "old-rt"},
		nil,
		map[string]any{"access_token": "new-at", "refresh_token": "new-rt"},
	)
	require.NoError(t, err)
	require.True(t, applied)
	require.Len(t, exec.execQueries, 1)
	ciphertext, ok := exec.execArgs[0][7].(string)
	require.True(t, ok)
	require.True(t, atrest.IsEncrypted(ciphertext))
	decrypted, err := atrest.DecryptString(ciphertext)
	require.NoError(t, err)
	require.Contains(t, decrypted, `"refresh_token":"new-rt"`)
}
