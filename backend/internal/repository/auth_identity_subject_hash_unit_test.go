//go:build unit

package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/ent/authidentity"
	"github.com/Wei-Shaw/sub2api/ent/authidentitychannel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// newAuthSubjectTestUser 建一个可登录的 active 用户，仓储查询走 WithUser 时需要它存在。
func newAuthSubjectTestUser(t *testing.T, repo *userRepository, email string) *service.User {
	t.Helper()

	user := &service.User{
		Email:        email,
		Username:     email,
		PasswordHash: "hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
	}
	require.NoError(t, repo.Create(context.Background(), user))
	return user
}

// enableAuthSubjectPlaintextDualWriteForTest 打开过渡期明文双写（旧行为），
// 测试结束后恢复默认关闭。
func enableAuthSubjectPlaintextDualWriteForTest(t *testing.T) {
	t.Helper()
	service.ConfigureAuthSubjectPlaintextDualWrite(true)
	t.Cleanup(func() { service.ConfigureAuthSubjectPlaintextDualWrite(false) })
}

// disableAuthSubjectPlaintextDualWriteForTest 固定为默认行为：只写 keyed 盲索引。
func disableAuthSubjectPlaintextDualWriteForTest(t *testing.T) {
	t.Helper()
	service.ConfigureAuthSubjectPlaintextDualWrite(false)
	t.Cleanup(func() { service.ConfigureAuthSubjectPlaintextDualWrite(false) })
}

// 唯一约束：盲索引列本身必须挡住重复哈希（即使明文不同/被清空）。
func TestAuthIdentityHashColumnHasUniqueConstraint(t *testing.T) {
	repo, client := newUserEntRepo(t)
	ctx := context.Background()
	user := newAuthSubjectTestUser(t, repo, "unique-hash@example.com")

	hash := service.HashAuthIdentitySubject("oidc", "subject-a-1234567890")
	_, err := client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("oidc").
		SetProviderKey("https://issuer.example").
		SetProviderSubject("subject-a-1234567890").
		SetProviderSubjectHash(hash).
		Save(ctx)
	require.NoError(t, err)

	// 相同 (provider_type, provider_key, hash)、不同明文：模拟历史残留行。
	// 明文唯一索引挡不住它，必须由 hash 唯一索引挡住。
	_, err = client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("oidc").
		SetProviderKey("https://issuer.example").
		SetProviderSubject("legacy-row-with-same-hash").
		SetProviderSubjectHash(hash).
		Save(ctx)
	require.Error(t, err, "duplicate provider_subject_hash must violate the unique index")
}

// 渠道盲索引列必须挡住重复哈希（即使明文不同/被清空）。
func TestChannelHashColumnHasUniqueConstraint(t *testing.T) {
	repo, client := newUserEntRepo(t)
	ctx := context.Background()
	user := newAuthSubjectTestUser(t, repo, "channel-unique@example.com")

	identityCreate := client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("wechat").
		SetProviderKey("wechat-main")
	identityCreate = service.ApplyAuthIdentitySubjectCreate(identityCreate, "wechat", "union-channel-unique-123456")
	identity, err := identityCreate.Save(ctx)
	require.NoError(t, err)

	hashValue := service.HashAuthChannelSubject("wechat", "openid-unique-123456")
	_, err = client.AuthIdentityChannel.Create().
		SetIdentityID(identity.ID).
		SetProviderType("wechat").
		SetProviderKey("wechat-main").
		SetChannel("open").
		SetChannelAppID("wx-app").
		SetChannelSubject("openid-unique-123456").
		SetChannelSubjectHash(hashValue).
		Save(ctx)
	require.NoError(t, err)

	_, err = client.AuthIdentityChannel.Create().
		SetIdentityID(identity.ID).
		SetProviderType("wechat").
		SetProviderKey("wechat-main").
		SetChannel("open").
		SetChannelAppID("wx-app").
		SetChannelSubject("legacy-row-with-same-hash").
		SetChannelSubjectHash(hashValue).
		Save(ctx)
	require.Error(t, err, "duplicate channel_subject_hash must violate the unique index")
}

// 阶段 B：更新 subject 时关闭双写必须显式清空明文列，
// 否则改绑/合并后的旧 subject 会继续留在库里。
func TestApplyAuthIdentitySubjectUpdateClearsPlaintextWhenDualWriteDisabled(t *testing.T) {
	enableAuthSubjectPlaintextDualWriteForTest(t)
	repo, client := newUserEntRepo(t)
	ctx := context.Background()
	user := newAuthSubjectTestUser(t, repo, "update-clear@example.com")

	const oldSubject = "github-subject-before-update"
	create := client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("github").
		SetProviderKey("github")
	create = service.ApplyAuthIdentitySubjectCreate(create, "github", oldSubject)
	created, err := create.Save(ctx)
	require.NoError(t, err)
	require.NotNil(t, created.ProviderSubject, "precondition: legacy row keeps plaintext")

	// 模拟阶段 B 默认配置。
	service.ConfigureAuthSubjectPlaintextDualWrite(false)

	const newSubject = "github-subject-after-update"
	update := client.AuthIdentity.UpdateOneID(created.ID)
	update = service.ApplyAuthIdentitySubjectUpdate(update, "github", newSubject)
	updated, err := update.Save(ctx)
	require.NoError(t, err)
	require.Nil(t, updated.ProviderSubject, "update must clear plaintext while dual write is disabled")
	require.NotNil(t, updated.ProviderSubjectHash)
	require.Equal(t, service.HashAuthIdentitySubject("github", newSubject), *updated.ProviderSubjectHash)

	loaded, err := client.AuthIdentity.Query().
		Where(
			authidentity.ProviderTypeEQ("github"),
			authidentity.ProviderKeyEQ("github"),
			service.AuthIdentitySubjectLookupPredicate("github", newSubject),
		).
		Only(ctx)
	require.NoError(t, err)
	require.Equal(t, user.ID, loaded.UserID)
}

// 阶段 B：渠道 subject 更新同样要清空明文列。
func TestApplyAuthChannelSubjectUpdateClearsPlaintextWhenDualWriteDisabled(t *testing.T) {
	enableAuthSubjectPlaintextDualWriteForTest(t)
	repo, client := newUserEntRepo(t)
	ctx := context.Background()
	user := newAuthSubjectTestUser(t, repo, "channel-update-clear@example.com")

	const (
		providerSubject = "union-channel-update-123456"
		oldChannel      = "openid-channel-before-update"
	)
	identityCreate := client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("wechat").
		SetProviderKey("wechat-main")
	identityCreate = service.ApplyAuthIdentitySubjectCreate(identityCreate, "wechat", providerSubject)
	identity, err := identityCreate.Save(ctx)
	require.NoError(t, err)

	channelCreate := client.AuthIdentityChannel.Create().
		SetIdentityID(identity.ID).
		SetProviderType("wechat").
		SetProviderKey("wechat-main").
		SetChannel("open").
		SetChannelAppID("wx-app")
	channelCreate = service.ApplyAuthChannelSubjectCreate(channelCreate, "wechat", oldChannel)
	createdChannel, err := channelCreate.Save(ctx)
	require.NoError(t, err)
	require.NotNil(t, createdChannel.ChannelSubject, "precondition: legacy row keeps channel plaintext")

	service.ConfigureAuthSubjectPlaintextDualWrite(false)

	const newChannel = "openid-channel-after-update"
	update := client.AuthIdentityChannel.UpdateOneID(createdChannel.ID)
	update = service.ApplyAuthChannelSubjectUpdate(update, "wechat", newChannel)
	updated, err := update.Save(ctx)
	require.NoError(t, err)
	require.Nil(t, updated.ChannelSubject, "update must clear channel plaintext while dual write is disabled")
	require.NotNil(t, updated.ChannelSubjectHash)
	require.Equal(t, service.HashAuthChannelSubject("wechat", newChannel), *updated.ChannelSubjectHash)

	loaded, err := client.AuthIdentityChannel.Query().
		Where(
			authidentitychannel.ProviderTypeEQ("wechat"),
			authidentitychannel.ProviderKeyEQ("wechat-main"),
			authidentitychannel.ChannelEQ("open"),
			authidentitychannel.ChannelAppIDEQ("wx-app"),
			service.AuthChannelSubjectLookupPredicate("wechat", newChannel),
		).
		Only(ctx)
	require.NoError(t, err)
	require.Equal(t, identity.ID, loaded.IdentityID)
}

// 回归 #682：历史明文 email 身份行（provider_subject_hash IS NULL）在明文双写关闭时，
// 更新资料 / 重置密码调用 repo.Update 不得再插入第二条 (NULL, hash) 行触发 ent not singular，
// 而是原地回填 hash/prefix（并按双写关闭语义清理明文列）。
func TestUpdateUserBackfillsLegacyPlaintextEmailIdentityWithoutDuplicate(t *testing.T) {
	disableAuthSubjectPlaintextDualWriteForTest(t)
	repo, client := newUserEntRepo(t)
	ctx := context.Background()

	const email = "legacy-profile@example.com"
	createdUser, err := client.User.Create().
		SetEmail(email).
		SetUsername("legacy-before").
		SetPasswordHash("old-hash").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		Save(ctx)
	require.NoError(t, err)

	legacyIdentity, err := client.AuthIdentity.Create().
		SetUserID(createdUser.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubject(email).
		SetMetadata(map[string]any{"source": "legacy_migration"}).
		Save(ctx)
	require.NoError(t, err)
	require.Nil(t, legacyIdentity.ProviderSubjectHash)

	// 1. 模拟更新资料（UpdateProfile -> repo.Update with Username）
	u := &service.User{
		ID:       createdUser.ID,
		Email:    email,
		Username: "legacy-after",
	}
	require.NoError(t, repo.Update(ctx, u, service.UserUpdateFields{Username: true}))

	identities, err := client.AuthIdentity.Query().
		Where(
			authidentity.ProviderTypeEQ("email"),
			authidentity.ProviderKeyEQ("email"),
			service.AuthIdentitySubjectLookupPredicate("email", email),
		).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, identities, 1, "历史明文行必须原地回填，不得产生重复行")
	require.Equal(t, legacyIdentity.ID, identities[0].ID)
	require.Equal(t, createdUser.ID, identities[0].UserID)
	require.NotNil(t, identities[0].ProviderSubjectHash)
	expectedHash := service.HashAuthIdentitySubject("email", email)
	require.Equal(t, expectedHash, *identities[0].ProviderSubjectHash)
	require.NotNil(t, identities[0].ProviderSubjectPrefix)
	require.Equal(t, service.AuthSubjectPrefixFromHash(expectedHash), *identities[0].ProviderSubjectPrefix)
	require.Nil(t, identities[0].ProviderSubject, "双写关闭时回填应按 helper 约定清空明文列")

	// 2. 模拟重置密码（ResetPassword -> repo.Update with PasswordHash），幂等再次更新不报错。
	u.PasswordHash = "new-hash"
	require.NoError(t, repo.Update(ctx, u, service.UserUpdateFields{PasswordHash: true}))

	count, err := client.AuthIdentity.Query().
		Where(
			authidentity.ProviderTypeEQ("email"),
			authidentity.ProviderKeyEQ("email"),
			service.AuthIdentitySubjectLookupPredicate("email", email),
		).
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestUpdateUserBackfillsLegacyPlaintextEmailIdentityPreservesPlaintextWhenDualWriteEnabled(t *testing.T) {
	enableAuthSubjectPlaintextDualWriteForTest(t)
	repo, client := newUserEntRepo(t)
	ctx := context.Background()

	const email = "legacy-dualwrite@example.com"
	createdUser, err := client.User.Create().
		SetEmail(email).
		SetUsername("legacy-dw-before").
		SetPasswordHash("old-hash").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		Save(ctx)
	require.NoError(t, err)

	legacyIdentity, err := client.AuthIdentity.Create().
		SetUserID(createdUser.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubject(email).
		SetMetadata(map[string]any{"source": "legacy_migration"}).
		Save(ctx)
	require.NoError(t, err)

	u := &service.User{
		ID:       createdUser.ID,
		Email:    email,
		Username: "legacy-dw-after",
	}
	require.NoError(t, repo.Update(ctx, u, service.UserUpdateFields{Username: true}))

	identities, err := client.AuthIdentity.Query().
		Where(
			authidentity.ProviderTypeEQ("email"),
			authidentity.ProviderKeyEQ("email"),
			service.AuthIdentitySubjectLookupPredicate("email", email),
		).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, identities, 1)
	require.Equal(t, legacyIdentity.ID, identities[0].ID)
	require.NotNil(t, identities[0].ProviderSubjectHash)
	require.Equal(t, service.HashAuthIdentitySubject("email", email), *identities[0].ProviderSubjectHash)
	require.NotNil(t, identities[0].ProviderSubject)
	require.Equal(t, email, *identities[0].ProviderSubject)
}

func TestEnsureEmailAuthIdentityRejectsOwnedByAnotherUserWithoutDuplicate(t *testing.T) {
	disableAuthSubjectPlaintextDualWriteForTest(t)
	repo, client := newUserEntRepo(t)
	ctx := context.Background()

	owner := newAuthSubjectTestUser(t, repo, "owner-placeholder@example.com")
	other := newAuthSubjectTestUser(t, repo, "other-placeholder@example.com")

	// 场景 1：他人的历史明文行（hash=NULL）
	const legacyEmail = "taken-legacy@example.com"
	legacyRow, err := client.AuthIdentity.Create().
		SetUserID(owner.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubject(legacyEmail).
		SetMetadata(map[string]any{"source": "legacy"}).
		Save(ctx)
	require.NoError(t, err)

	err = ensureEmailAuthIdentityWithClient(ctx, client, other.ID, legacyEmail, "user_repo_update")
	require.ErrorIs(t, err, service.ErrEmailExists)

	// 绝不能插入重复行，也不得修改原主人的记录。
	rows, err := client.AuthIdentity.Query().
		Where(
			authidentity.ProviderTypeEQ("email"),
			authidentity.ProviderKeyEQ("email"),
			service.AuthIdentitySubjectLookupPredicate("email", legacyEmail),
		).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, legacyRow.ID, rows[0].ID)
	require.Equal(t, owner.ID, rows[0].UserID)
	require.Nil(t, rows[0].ProviderSubjectHash)

	// 场景 2：他人的 hash-only 行
	const hashedEmail = "taken-hashed@example.com"
	require.NoError(t, ensureEmailAuthIdentityWithClient(ctx, client, owner.ID, hashedEmail, "user_repo_create"))
	err = ensureEmailAuthIdentityWithClient(ctx, client, other.ID, hashedEmail, "user_repo_update")
	require.ErrorIs(t, err, service.ErrEmailExists)
}

func TestEnsureEmailAuthIdentityHandlesEmptyHashAndPreexistingDuplicatesForSameUser(t *testing.T) {
	disableAuthSubjectPlaintextDualWriteForTest(t)
	repo, client := newUserEntRepo(t)
	ctx := context.Background()

	user := newAuthSubjectTestUser(t, repo, "edge-owner@example.com")

	// 场景 1：provider_subject_hash 为空串 "" 的历史行
	const emptyHashEmail = "empty-hash@example.com"
	emptyHashRow, err := client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubject(emptyHashEmail).
		SetProviderSubjectHash("").
		SetMetadata(map[string]any{"source": "legacy"}).
		Save(ctx)
	require.NoError(t, err)

	require.NoError(t, ensureEmailAuthIdentityWithClient(ctx, client, user.ID, emptyHashEmail, "user_repo_update"))
	reloaded, err := client.AuthIdentity.Get(ctx, emptyHashRow.ID)
	require.NoError(t, err)
	require.NotNil(t, reloaded.ProviderSubjectHash)
	require.Equal(t, service.HashAuthIdentitySubject("email", emptyHashEmail), *reloaded.ProviderSubjectHash)

	// 场景 2：历史异常已存在两条同用户行（一条明文 hash=NULL，一条 hash-only 且带错误 prefix），
	// 不得因 not singular 报错，且应自愈合并为 1 条规范行并修正 prefix，使后续 .Only(ctx) 恢复正常。
	const dupEmail = "preexisting-dup@example.com"
	expectedDupHash := service.HashAuthIdentitySubject("email", dupEmail)
	_, err = client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubject(dupEmail).
		SetMetadata(map[string]any{"source": "legacy"}).
		Save(ctx)
	require.NoError(t, err)
	canonicalRow, err := client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubjectHash(expectedDupHash).
		SetProviderSubjectPrefix("stale000").
		SetMetadata(map[string]any{"source": "new"}).
		Save(ctx)
	require.NoError(t, err)

	require.NoError(t, ensureEmailAuthIdentityWithClient(ctx, client, user.ID, dupEmail, "user_repo_update"))

	// 必须收敛回唯一一行，后续 .Only(ctx) 不再报 not singular。
	onlyRow, err := client.AuthIdentity.Query().
		Where(
			authidentity.ProviderTypeEQ("email"),
			authidentity.ProviderKeyEQ("email"),
			service.AuthIdentitySubjectLookupPredicate("email", dupEmail),
		).
		Only(ctx)
	require.NoError(t, err)
	require.Equal(t, canonicalRow.ID, onlyRow.ID)
	require.NotNil(t, onlyRow.ProviderSubjectHash)
	require.Equal(t, expectedDupHash, *onlyRow.ProviderSubjectHash)
	require.NotNil(t, onlyRow.ProviderSubjectPrefix)
	require.Equal(t, service.AuthSubjectPrefixFromHash(expectedDupHash), *onlyRow.ProviderSubjectPrefix)

	// 场景 3：双写开启时若存在同用户双行（旧明文行 + hash-only 行），先删旧明文行再补写明文，不得触发明文唯一约束冲突。
	service.ConfigureAuthSubjectPlaintextDualWrite(true)
	t.Cleanup(func() { service.ConfigureAuthSubjectPlaintextDualWrite(false) })
	const dualWriteDupEmail = "preexisting-dup-dualwrite@example.com"
	expectedDWDupHash := service.HashAuthIdentitySubject("email", dualWriteDupEmail)
	_, err = client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubject(dualWriteDupEmail).
		SetMetadata(map[string]any{"source": "legacy"}).
		Save(ctx)
	require.NoError(t, err)
	dwCanonical, err := client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubjectHash(expectedDWDupHash).
		SetMetadata(map[string]any{"source": "new"}).
		Save(ctx)
	require.NoError(t, err)

	require.NoError(t, ensureEmailAuthIdentityWithClient(ctx, client, user.ID, dualWriteDupEmail, "user_repo_update"))
	healedDW, err := client.AuthIdentity.Query().
		Where(
			authidentity.ProviderTypeEQ("email"),
			authidentity.ProviderKeyEQ("email"),
			service.AuthIdentitySubjectLookupPredicate("email", dualWriteDupEmail),
		).
		Only(ctx)
	require.NoError(t, err)
	require.Equal(t, dwCanonical.ID, healedDW.ID)
	require.NotNil(t, healedDW.ProviderSubject)
	require.Equal(t, dualWriteDupEmail, *healedDW.ProviderSubject)
	require.NotNil(t, healedDW.ProviderSubjectPrefix)
	require.Equal(t, service.AuthSubjectPrefixFromHash(expectedDWDupHash), *healedDW.ProviderSubjectPrefix)

	// 场景 4：双行分别归属不同用户时必须拒绝返回 ErrEmailExists，绝不删除任何一方的记录。
	other := newAuthSubjectTestUser(t, repo, "edge-other@example.com")
	const mixedEmail = "mixed-owner-dup@example.com"
	_, err = client.AuthIdentity.Create().
		SetUserID(user.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubjectHash(service.HashAuthIdentitySubject("email", mixedEmail)).
		SetMetadata(map[string]any{"source": "new"}).
		Save(ctx)
	require.NoError(t, err)
	_, err = client.AuthIdentity.Create().
		SetUserID(other.ID).
		SetProviderType("email").
		SetProviderKey("email").
		SetProviderSubject(mixedEmail).
		SetMetadata(map[string]any{"source": "legacy"}).
		Save(ctx)
	require.NoError(t, err)

	err = ensureEmailAuthIdentityWithClient(ctx, client, user.ID, mixedEmail, "user_repo_update")
	require.ErrorIs(t, err, service.ErrEmailExists)
	mixedCount, err := client.AuthIdentity.Query().
		Where(
			authidentity.ProviderTypeEQ("email"),
			authidentity.ProviderKeyEQ("email"),
			service.AuthIdentitySubjectLookupPredicate("email", mixedEmail),
		).
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, mixedCount, "跨用户冲突时不得误删任一方记录")
}
