//go:build unit

package service

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func newAuthIdentitySQLTestClient(t *testing.T) (*dbent.Client, *stdsql.DB) {
	t.Helper()
	dsn := fmt.Sprintf("file:auth_identity_sql_%s_%d?mode=memory&cache=shared&_fk=1", t.Name(), time.Now().UnixNano())
	db, err := stdsql.Open("sqlite", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	require.NoError(t, EnsureAuthIdentitySQLiteTables(context.Background(), db))
	return client, db
}

func TestAuthIdentitySQL_CRUDNullsJSONBAndUniqueConstraints(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client, _ := newAuthIdentitySQLTestClient(t)

	user, err := client.User.Create().
		SetEmail("auth-sql-crud@example.com").
		SetPasswordHash("hash").
		SetUsername("auth-sql-crud").
		Save(ctx)
	require.NoError(t, err)

	verifiedAt := time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC)
	subject := "oidc-sub-1"
	hash1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	prefix1 := "oidc***b-1"
	issuer := "https://issuer.example.com"

	// 1. AuthIdentity create/get/not-found/unique constraints (plaintext & hash).
	createdID, err := CreateAuthIdentity(ctx, client, &AuthIdentity{
		UserID:                user.ID,
		ProviderType:          "oidc",
		ProviderKey:           issuer,
		ProviderSubject:       &subject,
		ProviderSubjectHash:   &hash1,
		ProviderSubjectPrefix: &prefix1,
		VerifiedAt:            &verifiedAt,
		Issuer:                &issuer,
		Metadata:              map[string]any{"display_name": "Alice", "email_verified": true},
	})
	require.NoError(t, err)
	require.Positive(t, createdID.ID)

	loadedID, err := GetAuthIdentityByProviderSubject(ctx, client, "oidc", issuer, AuthSubjectMatch{Hash: hash1})
	require.NoError(t, err)
	require.Equal(t, createdID.ID, loadedID.ID)
	require.Equal(t, user.ID, loadedID.UserID)
	require.NotNil(t, loadedID.ProviderSubject)
	require.Equal(t, subject, *loadedID.ProviderSubject)
	require.NotNil(t, loadedID.ProviderSubjectHash)
	require.Equal(t, hash1, *loadedID.ProviderSubjectHash)
	require.NotNil(t, loadedID.Issuer)
	require.Equal(t, issuer, *loadedID.Issuer)
	require.NotNil(t, loadedID.VerifiedAt)
	require.True(t, loadedID.VerifiedAt.Equal(verifiedAt))
	require.Equal(t, "Alice", loadedID.Metadata["display_name"])

	_, err = GetAuthIdentityByID(ctx, client, 999999999)
	require.Error(t, err)
	require.True(t, IsAuthIdentitySQLNotFound(err))
	require.ErrorIs(t, err, stdsql.ErrNoRows)

	// Duplicate plaintext subject fails with constraint error.
	hashOther := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	_, err = CreateAuthIdentity(ctx, client, &AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "oidc",
		ProviderKey:         issuer,
		ProviderSubject:     &subject,
		ProviderSubjectHash: &hashOther,
	})
	require.Error(t, err)
	require.True(t, IsAuthIdentitySQLConstraintError(err))

	// Duplicate hash fails with constraint error (even with NULL plaintext subject).
	_, err = CreateAuthIdentity(ctx, client, &AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "oidc",
		ProviderKey:         issuer,
		ProviderSubjectHash: &hash1,
	})
	require.Error(t, err)
	require.True(t, IsAuthIdentitySQLConstraintError(err))

	// Multiple NULL plaintext subjects with distinct hashes are allowed.
	hash2 := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	hash3 := "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	idNull1, err := CreateAuthIdentity(ctx, client, &AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "oidc",
		ProviderKey:         issuer,
		ProviderSubjectHash: &hash2,
	})
	require.NoError(t, err)
	require.Nil(t, idNull1.ProviderSubject)

	idNull2, err := CreateAuthIdentity(ctx, client, &AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "oidc",
		ProviderKey:         issuer,
		ProviderSubjectHash: &hash3,
	})
	require.NoError(t, err)
	require.Nil(t, idNull2.ProviderSubject)

	// InsertAuthIdentityDoNothing reports inserted vs conflict accurately.
	hash4 := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	inserted, err := InsertAuthIdentityDoNothing(ctx, client, &AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "oidc",
		ProviderKey:         issuer,
		ProviderSubjectHash: &hash4,
	})
	require.NoError(t, err)
	require.True(t, inserted)

	insertedAgain, err := InsertAuthIdentityDoNothing(ctx, client, &AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "oidc",
		ProviderKey:         issuer,
		ProviderSubjectHash: &hash4,
	})
	require.NoError(t, err)
	require.False(t, insertedAgain)

	// Non-singular lookup fails closed with ErrAuthIdentityNotSingular.
	// Row 1 has hash2 (plain nil), Row 2 has plain="conflict-plain" and hash3; matching (hash2 OR plain="conflict-plain") hits 2 rows.
	plainConflict := "conflict-plain"
	_, err = UpdateAuthIdentity(ctx, client, idNull2.ID, AuthIdentityUpdate{
		SetSubject:          true,
		ProviderSubject:     &plainConflict,
		ProviderSubjectHash: &hash3,
	})
	require.NoError(t, err)
	_, err = GetAuthIdentityByProviderSubject(ctx, client, "oidc", issuer, AuthSubjectMatch{
		Hash:      hash2,
		Plaintext: plainConflict,
	})
	require.ErrorIs(t, err, ErrAuthIdentityNotSingular)

	// 2. AuthIdentityChannel CRUD + joined load + unique constraints.
	chSub := "openid-1"
	chHash := "1111111111111111111111111111111111111111111111111111111111111111"
	ch, err := CreateAuthIdentityChannel(ctx, client, &AuthIdentityChannel{
		IdentityID:         createdID.ID,
		ProviderType:       "wechat",
		ProviderKey:        "wechat-main",
		Channel:            "open",
		ChannelAppID:       "wx-app-1",
		ChannelSubject:     &chSub,
		ChannelSubjectHash: &chHash,
		Metadata:           map[string]any{"channel": "open"},
	})
	require.NoError(t, err)
	require.Positive(t, ch.ID)

	joinedChannels, err := ListAuthIdentityChannelsWithIdentity(ctx, client, "wechat", []string{"wechat-main"}, "open", "wx-app-1", AuthSubjectMatch{Hash: chHash})
	require.NoError(t, err)
	require.Len(t, joinedChannels, 1)
	require.NotNil(t, joinedChannels[0].Identity)
	require.Equal(t, createdID.ID, joinedChannels[0].Identity.ID)
	require.Equal(t, user.ID, joinedChannels[0].Identity.UserID)

	// Duplicate channel hash fails with constraint error.
	_, err = CreateAuthIdentityChannel(ctx, client, &AuthIdentityChannel{
		IdentityID:         createdID.ID,
		ProviderType:       "wechat",
		ProviderKey:        "wechat-main",
		Channel:            "open",
		ChannelAppID:       "wx-app-1",
		ChannelSubjectHash: &chHash,
	})
	require.Error(t, err)
	require.True(t, IsAuthIdentitySQLConstraintError(err))

	// 3. PendingAuthSession CRUD + 64-bit decimal-string JSONB preservation + atomic consume.
	expiresAt := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Second)
	session, err := CreatePendingAuthSession(ctx, client, &PendingAuthSession{
		SessionToken:      "tok-sql-crud-1",
		Intent:            "login",
		ProviderType:      "oidc",
		ProviderKey:       issuer,
		ProviderSubject:   &subject,
		TargetUserID:      &user.ID,
		ResolvedEmail:     user.Email,
		BrowserSessionKey: "browser-1",
		LocalFlowState: map[string]any{
			"token_version": "9007199254740993",
			"iat":           "9007199254740995",
			"subsite_id":    "42",
		},
		ExpiresAt: expiresAt,
	})
	require.NoError(t, err)
	require.Equal(t, "9007199254740993", session.LocalFlowState["token_version"])
	require.Equal(t, "9007199254740995", session.LocalFlowState["iat"])

	// Duplicate session_token fails with constraint error.
	_, err = CreatePendingAuthSession(ctx, client, &PendingAuthSession{
		SessionToken:      "tok-sql-crud-1",
		Intent:            "login",
		ProviderType:      "oidc",
		ProviderKey:       issuer,
		BrowserSessionKey: "browser-2",
		ExpiresAt:         expiresAt,
	})
	require.Error(t, err)
	require.True(t, IsAuthIdentitySQLConstraintError(err))

	// Atomic consume succeeds once and rejects second consume.
	consumedAt := time.Now().UTC()
	affected, err := ConsumePendingAuthSessionIfUnconsumed(ctx, client, session.ID, consumedAt, nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), affected)

	affectedSecond, err := ConsumePendingAuthSessionIfUnconsumed(ctx, client, session.ID, consumedAt.Add(time.Second), nil)
	require.NoError(t, err)
	require.Equal(t, int64(0), affectedSecond)

	// 4. IdentityAdoptionDecision upsert preserves existing identity_id & decided_at when nil passed.
	firstDecidedAt := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	dec1, err := UpsertIdentityAdoptionDecisionRow(ctx, client, session.ID, &createdID.ID, true, false, firstDecidedAt)
	require.NoError(t, err)
	require.NotNil(t, dec1.IdentityID)
	require.Equal(t, createdID.ID, *dec1.IdentityID)
	require.True(t, dec1.AdoptDisplayName)
	require.False(t, dec1.AdoptAvatar)

	dec2, err := UpsertIdentityAdoptionDecisionRow(ctx, client, session.ID, nil, false, true, firstDecidedAt.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, dec1.ID, dec2.ID)
	require.NotNil(t, dec2.IdentityID, "upsert with nil identityID must preserve existing identity_id")
	require.Equal(t, createdID.ID, *dec2.IdentityID)
	require.False(t, dec2.AdoptDisplayName)
	require.True(t, dec2.AdoptAvatar)
	require.True(t, dec2.DecidedAt.Equal(firstDecidedAt), "decided_at must remain immutable on conflict update")
}

func TestAuthIdentitySQL_ForeignKeyOnDeleteBehaviors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client, db := newAuthIdentitySQLTestClient(t)

	user1, err := client.User.Create().
		SetEmail("fk-user-1@example.com").
		SetPasswordHash("hash").
		SetUsername("fk-user-1").
		Save(ctx)
	require.NoError(t, err)

	user2, err := client.User.Create().
		SetEmail("fk-user-2@example.com").
		SetPasswordHash("hash").
		SetUsername("fk-user-2").
		Save(ctx)
	require.NoError(t, err)

	sub1 := "fk-sub-1"
	id1, err := CreateAuthIdentity(ctx, client, &AuthIdentity{
		UserID:          user1.ID,
		ProviderType:    "wechat",
		ProviderKey:     "wechat-main",
		ProviderSubject: &sub1,
	})
	require.NoError(t, err)

	chSub1 := "fk-ch-1"
	ch1, err := CreateAuthIdentityChannel(ctx, client, &AuthIdentityChannel{
		IdentityID:     id1.ID,
		ProviderType:   "wechat",
		ProviderKey:    "wechat-main",
		Channel:        "open",
		ChannelAppID:   "wx-fk-app",
		ChannelSubject: &chSub1,
	})
	require.NoError(t, err)

	sessForUser1, err := CreatePendingAuthSession(ctx, client, &PendingAuthSession{
		SessionToken:      "fk-sess-user1",
		Intent:            "login",
		ProviderType:      "wechat",
		ProviderKey:       "wechat-main",
		TargetUserID:      &user1.ID,
		BrowserSessionKey: "fk-browser-1",
		ExpiresAt:         time.Now().UTC().Add(10 * time.Minute),
	})
	require.NoError(t, err)

	decForUser1, err := UpsertIdentityAdoptionDecisionRow(ctx, client, sessForUser1.ID, &id1.ID, true, false, time.Time{})
	require.NoError(t, err)

	// Physically delete user1 to verify DB-level FK ON DELETE actions:
	// - auth_identities.user_id -> ON DELETE CASCADE
	// - auth_identity_channels.identity_id -> ON DELETE CASCADE (transitively)
	// - pending_auth_sessions.target_user_id -> ON DELETE SET NULL
	// - identity_adoption_decisions.identity_id -> ON DELETE SET NULL
	_, err = db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, user1.ID)
	require.NoError(t, err)

	_, err = GetAuthIdentityByID(ctx, client, id1.ID)
	require.True(t, IsAuthIdentitySQLNotFound(err), "auth_identities.user_id must CASCADE delete")

	_, err = GetAuthIdentityChannelByID(ctx, client, ch1.ID)
	require.True(t, IsAuthIdentitySQLNotFound(err), "auth_identity_channels.identity_id must CASCADE delete")

	reloadedSess, err := GetPendingAuthSessionByID(ctx, client, sessForUser1.ID)
	require.NoError(t, err)
	require.Nil(t, reloadedSess.TargetUserID, "pending_auth_sessions.target_user_id must SET NULL on user delete")

	reloadedDec, err := GetIdentityAdoptionDecisionByID(ctx, client, decForUser1.ID)
	require.NoError(t, err)
	require.Nil(t, reloadedDec.IdentityID, "identity_adoption_decisions.identity_id must SET NULL on identity delete")

	// Physically delete pending_auth_session to verify:
	// - identity_adoption_decisions.pending_auth_session_id -> ON DELETE CASCADE
	_, err = db.ExecContext(ctx, `DELETE FROM pending_auth_sessions WHERE id = $1`, sessForUser1.ID)
	require.NoError(t, err)

	_, err = GetIdentityAdoptionDecisionByID(ctx, client, decForUser1.ID)
	require.True(t, IsAuthIdentitySQLNotFound(err), "identity_adoption_decisions.pending_auth_session_id must CASCADE delete")

	// Sanity: user2 remains untouched.
	_, err = client.User.Get(ctx, user2.ID)
	require.NoError(t, err)
}

func TestAuthIdentitySQL_TxPropagationAndRollback(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client, _ := newAuthIdentitySQLTestClient(t)

	user, err := client.User.Create().
		SetEmail("tx-rollback@example.com").
		SetPasswordHash("hash").
		SetUsername("tx-rollback").
		Save(ctx)
	require.NoError(t, err)

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)
	txClient := clientFromContext(txCtx, client)

	sub := "tx-only-subject"
	created, err := CreateAuthIdentity(txCtx, txClient, &AuthIdentity{
		UserID:          user.ID,
		ProviderType:    "linuxdo",
		ProviderKey:     "linuxdo",
		ProviderSubject: &sub,
	})
	require.NoError(t, err)

	// Visible inside tx.
	inTx, err := GetAuthIdentityByID(txCtx, txClient, created.ID)
	require.NoError(t, err)
	require.Equal(t, created.ID, inTx.ID)

	// Vanishes after rollback.
	require.NoError(t, tx.Rollback())
	_, err = GetAuthIdentityByID(ctx, client, created.ID)
	require.True(t, IsAuthIdentitySQLNotFound(err))
}
