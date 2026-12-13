//go:build unit

package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func authStrPtr(s string) *string { return &s }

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
	_, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "oidc",
		ProviderKey:         "https://issuer.example",
		ProviderSubject:     authStrPtr("subject-a-1234567890"),
		ProviderSubjectHash: &hash,
	})
	require.NoError(t, err)

	// 相同 (provider_type, provider_key, hash)、不同明文：模拟历史残留行。
	// 明文唯一索引挡不住它，必须由 hash 唯一索引挡住。
	_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "oidc",
		ProviderKey:         "https://issuer.example",
		ProviderSubject:     authStrPtr("legacy-row-with-same-hash"),
		ProviderSubjectHash: &hash,
	})
	require.Error(t, err, "duplicate provider_subject_hash must violate the unique index")
}

// 渠道盲索引列必须挡住重复哈希（即使明文不同/被清空）。
func TestChannelHashColumnHasUniqueConstraint(t *testing.T) {
	repo, client := newUserEntRepo(t)
	ctx := context.Background()
	user := newAuthSubjectTestUser(t, repo, "channel-unique@example.com")

	identRec := &service.AuthIdentity{
		UserID:       user.ID,
		ProviderType: "wechat",
		ProviderKey:  "wechat-main",
	}
	service.ApplyAuthIdentitySubject(identRec, "wechat", "union-channel-unique-123456")
	identity, err := service.CreateAuthIdentity(ctx, client, identRec)
	require.NoError(t, err)

	hashValue := service.HashAuthChannelSubject("wechat", "openid-unique-123456")
	_, err = service.CreateAuthIdentityChannel(ctx, client, &service.AuthIdentityChannel{
		IdentityID:         identity.ID,
		ProviderType:       "wechat",
		ProviderKey:        "wechat-main",
		Channel:            "open",
		ChannelAppID:       "wx-app",
		ChannelSubject:     authStrPtr("openid-unique-123456"),
		ChannelSubjectHash: &hashValue,
	})
	require.NoError(t, err)

	_, err = service.CreateAuthIdentityChannel(ctx, client, &service.AuthIdentityChannel{
		IdentityID:         identity.ID,
		ProviderType:       "wechat",
		ProviderKey:        "wechat-main",
		Channel:            "open",
		ChannelAppID:       "wx-app",
		ChannelSubject:     authStrPtr("legacy-row-with-same-hash"),
		ChannelSubjectHash: &hashValue,
	})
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
	rec := &service.AuthIdentity{
		UserID:       user.ID,
		ProviderType: "github",
		ProviderKey:  "github",
	}
	service.ApplyAuthIdentitySubject(rec, "github", oldSubject)
	created, err := service.CreateAuthIdentity(ctx, client, rec)
	require.NoError(t, err)
	require.NotNil(t, created.ProviderSubject, "precondition: legacy row keeps plaintext")

	// 模拟阶段 B 默认配置。
	service.ConfigureAuthSubjectPlaintextDualWrite(false)

	const newSubject = "github-subject-after-update"
	var patch service.AuthIdentityUpdate
	service.ApplyAuthIdentitySubjectToUpdate(&patch, "github", newSubject)
	updated, err := service.UpdateAuthIdentity(ctx, client, created.ID, patch)
	require.NoError(t, err)
	require.Nil(t, updated.ProviderSubject, "update must clear plaintext while dual write is disabled")
	require.NotNil(t, updated.ProviderSubjectHash)
	require.Equal(t, service.HashAuthIdentitySubject("github", newSubject), *updated.ProviderSubjectHash)

	loaded, err := service.GetAuthIdentityByProviderSubject(ctx, client, "github", "github", service.NewAuthIdentitySubjectMatch("github", newSubject))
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
	identRec := &service.AuthIdentity{
		UserID:       user.ID,
		ProviderType: "wechat",
		ProviderKey:  "wechat-main",
	}
	service.ApplyAuthIdentitySubject(identRec, "wechat", providerSubject)
	identity, err := service.CreateAuthIdentity(ctx, client, identRec)
	require.NoError(t, err)

	chRec := &service.AuthIdentityChannel{
		IdentityID:   identity.ID,
		ProviderType: "wechat",
		ProviderKey:  "wechat-main",
		Channel:      "open",
		ChannelAppID: "wx-app",
	}
	service.ApplyAuthChannelSubject(chRec, "wechat", oldChannel)
	createdChannel, err := service.CreateAuthIdentityChannel(ctx, client, chRec)
	require.NoError(t, err)
	require.NotNil(t, createdChannel.ChannelSubject, "precondition: legacy row keeps channel plaintext")

	service.ConfigureAuthSubjectPlaintextDualWrite(false)

	const newChannel = "openid-channel-after-update"
	var chPatch service.AuthIdentityChannelUpdate
	service.ApplyAuthChannelSubjectToUpdate(&chPatch, "wechat", newChannel)
	updated, err := service.UpdateAuthIdentityChannel(ctx, client, createdChannel.ID, chPatch)
	require.NoError(t, err)
	require.Nil(t, updated.ChannelSubject, "update must clear channel plaintext while dual write is disabled")
	require.NotNil(t, updated.ChannelSubjectHash)
	require.Equal(t, service.HashAuthChannelSubject("wechat", newChannel), *updated.ChannelSubjectHash)

	loaded, err := service.GetAuthIdentityChannelBySubject(ctx, client, "wechat", "wechat-main", "open", "wx-app", service.NewAuthChannelSubjectMatch("wechat", newChannel))
	require.NoError(t, err)
	require.Equal(t, identity.ID, loaded.IdentityID)
}

// 回归 #682：历史明文 email 身份行（provider_subject_hash IS NULL）在明文双写关闭时，
// 更新资料 / 重置密码调用 repo.Update 不得再插入第二条 (NULL, hash) 行触发 not singular，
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

	legacyIdentity, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          createdUser.ID,
		ProviderType:    "email",
		ProviderKey:     "email",
		ProviderSubject: authStrPtr(email),
		Metadata:        map[string]any{"source": "legacy_migration"},
	})
	require.NoError(t, err)
	require.Nil(t, legacyIdentity.ProviderSubjectHash)

	// 1. 模拟更新资料（UpdateProfile -> repo.Update with Username）
	u := &service.User{
		ID:       createdUser.ID,
		Email:    email,
		Username: "legacy-after",
	}
	require.NoError(t, repo.Update(ctx, u, service.UserUpdateFields{Username: true}))

	identities, err := service.ListAuthIdentitiesByProviderKeysAndSubject(ctx, client, "email", []string{"email"}, service.NewAuthIdentitySubjectMatch("email", email))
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

	identitiesAfter, err := service.ListAuthIdentitiesByProviderKeysAndSubject(ctx, client, "email", []string{"email"}, service.NewAuthIdentitySubjectMatch("email", email))
	require.NoError(t, err)
	require.Len(t, identitiesAfter, 1)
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

	legacyIdentity, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          createdUser.ID,
		ProviderType:    "email",
		ProviderKey:     "email",
		ProviderSubject: authStrPtr(email),
		Metadata:        map[string]any{"source": "legacy_migration"},
	})
	require.NoError(t, err)

	u := &service.User{
		ID:       createdUser.ID,
		Email:    email,
		Username: "legacy-dw-after",
	}
	require.NoError(t, repo.Update(ctx, u, service.UserUpdateFields{Username: true}))

	identities, err := service.ListAuthIdentitiesByProviderKeysAndSubject(ctx, client, "email", []string{"email"}, service.NewAuthIdentitySubjectMatch("email", email))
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
	legacyRow, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          owner.ID,
		ProviderType:    "email",
		ProviderKey:     "email",
		ProviderSubject: authStrPtr(legacyEmail),
		Metadata:        map[string]any{"source": "legacy"},
	})
	require.NoError(t, err)

	err = ensureEmailAuthIdentityWithClient(ctx, client, other.ID, legacyEmail, "user_repo_update")
	require.ErrorIs(t, err, service.ErrEmailExists)

	// 绝不能插入重复行，也不得修改原主人的记录。
	rows, err := service.ListAuthIdentitiesByProviderKeysAndSubject(ctx, client, "email", []string{"email"}, service.NewAuthIdentitySubjectMatch("email", legacyEmail))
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
	emptyHashRow, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "email",
		ProviderKey:         "email",
		ProviderSubject:     authStrPtr(emptyHashEmail),
		ProviderSubjectHash: authStrPtr(""),
		Metadata:            map[string]any{"source": "legacy"},
	})
	require.NoError(t, err)

	require.NoError(t, ensureEmailAuthIdentityWithClient(ctx, client, user.ID, emptyHashEmail, "user_repo_update"))
	reloaded, err := service.GetAuthIdentityByID(ctx, client, emptyHashRow.ID)
	require.NoError(t, err)
	require.NotNil(t, reloaded.ProviderSubjectHash)
	require.Equal(t, service.HashAuthIdentitySubject("email", emptyHashEmail), *reloaded.ProviderSubjectHash)

	// 场景 2：历史异常已存在两条同用户行（一条明文 hash=NULL，一条 hash-only 且带错误 prefix），
	// 不得因 not singular 报错，且应自愈合并为 1 条规范行并修正 prefix，使后续查询恢复正常。
	const dupEmail = "preexisting-dup@example.com"
	expectedDupHash := service.HashAuthIdentitySubject("email", dupEmail)
	_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          user.ID,
		ProviderType:    "email",
		ProviderKey:     "email",
		ProviderSubject: authStrPtr(dupEmail),
		Metadata:        map[string]any{"source": "legacy"},
	})
	require.NoError(t, err)
	canonicalRow, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:                user.ID,
		ProviderType:          "email",
		ProviderKey:           "email",
		ProviderSubjectHash:   &expectedDupHash,
		ProviderSubjectPrefix: authStrPtr("stale000"),
		Metadata:              map[string]any{"source": "new"},
	})
	require.NoError(t, err)

	require.NoError(t, ensureEmailAuthIdentityWithClient(ctx, client, user.ID, dupEmail, "user_repo_update"))

	// 必须收敛回唯一一行，后续查询不再报 not singular。
	onlyRow, err := service.GetAuthIdentityByProviderSubject(ctx, client, "email", "email", service.NewAuthIdentitySubjectMatch("email", dupEmail))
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
	_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          user.ID,
		ProviderType:    "email",
		ProviderKey:     "email",
		ProviderSubject: authStrPtr(dualWriteDupEmail),
		Metadata:        map[string]any{"source": "legacy"},
	})
	require.NoError(t, err)
	dwCanonical, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "email",
		ProviderKey:         "email",
		ProviderSubjectHash: &expectedDWDupHash,
		Metadata:            map[string]any{"source": "new"},
	})
	require.NoError(t, err)

	require.NoError(t, ensureEmailAuthIdentityWithClient(ctx, client, user.ID, dualWriteDupEmail, "user_repo_update"))
	healedDW, err := service.GetAuthIdentityByProviderSubject(ctx, client, "email", "email", service.NewAuthIdentitySubjectMatch("email", dualWriteDupEmail))
	require.NoError(t, err)
	require.Equal(t, dwCanonical.ID, healedDW.ID)
	require.NotNil(t, healedDW.ProviderSubject)
	require.Equal(t, dualWriteDupEmail, *healedDW.ProviderSubject)
	require.NotNil(t, healedDW.ProviderSubjectPrefix)
	require.Equal(t, service.AuthSubjectPrefixFromHash(expectedDWDupHash), *healedDW.ProviderSubjectPrefix)

	// 场景 4：双行分别归属不同用户时必须拒绝返回 ErrEmailExists，绝不删除任何一方的记录。
	other := newAuthSubjectTestUser(t, repo, "edge-other@example.com")
	const mixedEmail = "mixed-owner-dup@example.com"
	mixedHash := service.HashAuthIdentitySubject("email", mixedEmail)
	_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:              user.ID,
		ProviderType:        "email",
		ProviderKey:         "email",
		ProviderSubjectHash: &mixedHash,
		Metadata:            map[string]any{"source": "new"},
	})
	require.NoError(t, err)
	_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          other.ID,
		ProviderType:    "email",
		ProviderKey:     "email",
		ProviderSubject: authStrPtr(mixedEmail),
		Metadata:        map[string]any{"source": "legacy"},
	})
	require.NoError(t, err)

	err = ensureEmailAuthIdentityWithClient(ctx, client, user.ID, mixedEmail, "user_repo_update")
	require.ErrorIs(t, err, service.ErrEmailExists)
	mixedRows, err := service.ListAuthIdentitiesByProviderKeysAndSubject(ctx, client, "email", []string{"email"}, service.NewAuthIdentitySubjectMatch("email", mixedEmail))
	require.NoError(t, err)
	require.Len(t, mixedRows, 2, "跨用户冲突时不得误删任一方记录")
}
