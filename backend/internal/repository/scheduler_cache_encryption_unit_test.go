//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSchedulerCacheCredentialEncryptionTwoPhaseAndFailClosed(t *testing.T) {
	const (
		keyA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		keyB = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	)

	newTestAccount := func(id int64) service.Account {
		return service.Account{
			ID:          id,
			Name:        "enc-test-account",
			Platform:    service.PlatformAnthropic,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 4,
			Credentials: map[string]any{
				"api_key":       "fixture-upstream-cred-secret",
				"refresh_token": "fixture-refresh-secret",
				"base_url":      "https://api.anthropic.com",
				"model_mapping": map[string]any{"claude-a": "claude-b"},
			},
			GroupIDs: []int64{10},
		}
	}

	t.Run("phase1_default_writes_plaintext_and_dual_reads_encrypted", func(t *testing.T) {
		ctx := context.Background()
		cache := newSchedulerCacheUnit(t)
		acc := newTestAccount(5101)

		// Default: SCHEDULER_CACHE_ENCRYPT_CREDENTIALS unset/false -> plaintext write.
		t.Setenv(SchedulerCacheEncryptCredentialsEnv, "")
		t.Setenv(SchedulerCacheKeyEnv, keyA)
		t.Setenv(atrest.KeyEnv, "")

		require.NoError(t, cache.SetAccount(ctx, &acc))
		rawPlain, err := cache.rdb.Get(ctx, schedulerAccountKey("5101")).Result()
		require.NoError(t, err)
		require.Contains(t, rawPlain, "fixture-upstream-cred-secret")
		require.NotContains(t, rawPlain, schedulerCacheCredsEncPrefix)

		// Phase 2 instance writes an encrypted record to another account key.
		accEnc := newTestAccount(5102)
		t.Setenv(SchedulerCacheEncryptCredentialsEnv, "true")
		require.NoError(t, cache.SetAccount(ctx, &accEnc))
		rawEnc, err := cache.rdb.Get(ctx, schedulerAccountKey("5102")).Result()
		require.NoError(t, err)
		require.NotContains(t, rawEnc, "fixture-upstream-cred-secret")
		require.NotContains(t, rawEnc, "fixture-refresh-secret")
		require.Contains(t, rawEnc, schedulerCacheCredsEncPrefix)

		// Also verify sched:meta does not leak api_key in plaintext.
		rawMetaEnc, err := cache.rdb.Get(ctx, schedulerAccountMetaKey("5102")).Result()
		require.NoError(t, err)
		require.NotContains(t, rawMetaEnc, "fixture-upstream-cred-secret")
		require.Contains(t, rawMetaEnc, schedulerCacheCredsEncPrefix)

		// Phase 1 / rolled-back reader (flag=false, key present) transparently reads BOTH.
		t.Setenv(SchedulerCacheEncryptCredentialsEnv, "false")
		gotPlain, err := cache.GetAccount(ctx, 5101)
		require.NoError(t, err)
		require.Equal(t, "fixture-upstream-cred-secret", gotPlain.GetCredential("api_key"))

		gotEnc, err := cache.GetAccount(ctx, 5102)
		require.NoError(t, err)
		require.Equal(t, "fixture-upstream-cred-secret", gotEnc.GetCredential("api_key"))
		require.Equal(t, "fixture-refresh-secret", gotEnc.GetCredential("refresh_token"))
		require.Equal(t, map[string]any{"claude-a": "claude-b"}, gotEnc.Credentials["model_mapping"])
	})

	t.Run("phase2_upgrades_plaintext_dedups_unchanged_and_uses_atrest_fallback", func(t *testing.T) {
		ctx := context.Background()
		cache, recorder := newSchedulerCacheWriteUnit(t, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize)
		acc := newTestAccount(5201)

		// Seed legacy plaintext while flag is off.
		t.Setenv(SchedulerCacheEncryptCredentialsEnv, "false")
		t.Setenv(SchedulerCacheKeyEnv, "")
		t.Setenv(atrest.KeyEnv, keyA)
		require.NoError(t, cache.SetAccount(ctx, &acc))

		// Flip flag on: first write MUST upgrade legacy plaintext in Redis to enc:v1:.
		t.Setenv(SchedulerCacheEncryptCredentialsEnv, "true")
		recorder.reset()
		_, err := cache.writeAccountIDs(ctx, []service.Account{acc})
		require.NoError(t, err)
		require.Equal(t, []string{
			"mget " + schedulerAccountKey("5201"),
			"set " + schedulerAccountKey("5201"),
			"set " + schedulerAccountMetaKey("5201"),
		}, recorder.recorded(), "enabling encryption must upgrade legacy plaintext payloads")

		rawAfterUpgrade, err := cache.rdb.Get(ctx, schedulerAccountKey("5201")).Result()
		require.NoError(t, err)
		require.Contains(t, rawAfterUpgrade, schedulerCacheCredsEncPrefix)
		require.NotContains(t, rawAfterUpgrade, "fixture-upstream-cred-secret")

		// Second identical write MUST skip Redis SET so ciphertext & decoded cache stay warm.
		recorder.reset()
		_, err = cache.writeAccountIDs(ctx, []service.Account{acc})
		require.NoError(t, err)
		require.Equal(t, []string{"mget " + schedulerAccountKey("5201")}, recorder.recorded(),
			"unchanged encrypted account must not be rewritten with a new nonce")

		rawAfterNoop, err := cache.rdb.Get(ctx, schedulerAccountKey("5201")).Result()
		require.NoError(t, err)
		require.Equal(t, rawAfterUpgrade, rawAfterNoop, "ciphertext in Redis must stay byte-identical for decodedAccountSnapshotCache hits")

		// Snapshot read (sched:meta) decrypts cleanly and preserves credentials & hot-path cache compatibility.
		bucket := service.SchedulerBucket{GroupID: 10, Platform: acc.Platform, Mode: service.SchedulerModeSingle}
		token, err := cache.CaptureBucketWriteToken(ctx, bucket)
		require.NoError(t, err)
		require.NoError(t, cache.SetSnapshot(ctx, bucket, token, []service.Account{acc}))

		snap1, hit, err := cache.GetSnapshot(ctx, bucket)
		require.NoError(t, err)
		require.True(t, hit)
		require.Len(t, snap1, 1)
		require.Equal(t, "fixture-upstream-cred-secret", snap1[0].GetCredential("api_key"))

		// Mutate first returned copy and confirm second cached copy is isolated and still decrypted.
		snap1[0].Credentials["api_key"] = "mutated-by-caller"
		snap2, hit, err := cache.GetSnapshot(ctx, bucket)
		require.NoError(t, err)
		require.True(t, hit)
		require.Equal(t, "fixture-upstream-cred-secret", snap2[0].GetCredential("api_key"))
	})

	t.Run("fail_closed_on_missing_key_wrong_key_tampering_and_cross_account_swap", func(t *testing.T) {
		ctx := context.Background()
		cache := newSchedulerCacheUnit(t)
		acc := newTestAccount(5301)

		// Missing key with encrypt flag enabled MUST fail closed on write (never write plaintext).
		t.Setenv(SchedulerCacheEncryptCredentialsEnv, "true")
		t.Setenv(SchedulerCacheKeyEnv, "")
		t.Setenv(atrest.KeyEnv, "")
		err := cache.SetAccount(ctx, &acc)
		require.Error(t, err)
		exists, existsErr := cache.rdb.Exists(ctx, schedulerAccountKey("5301")).Result()
		require.NoError(t, existsErr)
		require.Zero(t, exists, "failed encrypted write must never persist plaintext")

		// Write encrypted with keyA and warm globalDecodedAccountCache.
		t.Setenv(SchedulerCacheKeyEnv, keyA)
		require.NoError(t, cache.SetAccount(ctx, &acc))
		warmed, err := cache.GetAccount(ctx, 5301)
		require.NoError(t, err)
		require.Equal(t, "fixture-upstream-cred-secret", warmed.GetCredential("api_key"))

		rawEnc, err := cache.rdb.Get(ctx, schedulerAccountKey("5301")).Result()
		require.NoError(t, err)

		// 1. Remove key -> MUST fail closed (not even hitting stale decodedAccountSnapshotCache!).
		t.Setenv(SchedulerCacheKeyEnv, "")
		t.Setenv(atrest.KeyEnv, "")
		gotNoKey, err := cache.GetAccount(ctx, 5301)
		require.Error(t, err)
		require.Nil(t, gotNoKey)

		// 2. Wrong key -> MUST fail closed (no stale decoded cache hit, no ciphertext exposed).
		t.Setenv(SchedulerCacheKeyEnv, keyB)
		gotWrongKey, err := cache.GetAccount(ctx, 5301)
		require.Error(t, err)
		require.Nil(t, gotWrongKey)

		// 3. Restore keyA and tamper ciphertext -> MUST fail closed.
		t.Setenv(SchedulerCacheKeyEnv, keyA)
		var rawObj map[string]any
		require.NoError(t, json.Unmarshal([]byte(rawEnc), &rawObj))
		credsMap, ok := rawObj["Credentials"].(map[string]any)
		require.True(t, ok)
		encVal, ok := credsMap[schedulerCacheCredsEncFieldKey].(string)
		require.True(t, ok)
		flipped := encVal[:len(encVal)-2] + "AA"
		if flipped == encVal {
			flipped = encVal[:len(encVal)-2] + "BB"
		}
		credsMap[schedulerCacheCredsEncFieldKey] = flipped
		tamperedBytes, err := json.Marshal(rawObj)
		require.NoError(t, err)
		require.NoError(t, cache.rdb.Set(ctx, schedulerAccountKey("5302"), tamperedBytes, 0).Err())
		gotTampered, err := cache.GetAccount(ctx, 5302)
		require.Error(t, err)
		require.Nil(t, gotTampered)

		// 4. Copy account 5301's encrypted credentials onto account 5303 -> AAD mismatch MUST fail closed.
		var swappedObj map[string]any
		require.NoError(t, json.Unmarshal([]byte(rawEnc), &swappedObj))
		swappedObj["ID"] = float64(5303)
		swappedBytes, err := json.Marshal(swappedObj)
		require.NoError(t, err)
		require.NoError(t, cache.rdb.Set(ctx, schedulerAccountKey("5303"), swappedBytes, 0).Err())
		gotSwapped, err := cache.GetAccount(ctx, 5303)
		require.Error(t, err)
		require.Nil(t, gotSwapped)

		// 5. Raw enc:v1: planted directly inside api_key field -> MUST fail closed (never returned as raw api_key).
		planted := newTestAccount(5304)
		planted.Credentials = map[string]any{"api_key": schedulerCacheCredsEncPrefix + "ZmFrZQ=="}
		plantedBytes, err := json.Marshal(planted)
		require.NoError(t, err)
		require.NoError(t, cache.rdb.Set(ctx, schedulerAccountKey("5304"), plantedBytes, 0).Err())
		gotPlanted, err := cache.GetAccount(ctx, 5304)
		require.Error(t, err)
		require.Nil(t, gotPlanted)

		// Confirm caller's original account Credentials map was never mutated during encryption.
		require.Equal(t, "fixture-upstream-cred-secret", acc.Credentials["api_key"])
		require.False(t, strings.HasPrefix(acc.GetCredential("api_key"), schedulerCacheCredsEncPrefix))
	})
}
