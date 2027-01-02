//go:build unit

package service

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestBatchImageTruncationKeepsValidUTF8(t *testing.T) {
	longCJK := strings.Repeat("中", 400)   // 1200 bytes (3-byte runes)
	longEmoji := strings.Repeat("😀", 300) // 1200 bytes (4-byte runes)

	// 3-byte UTF-8 boundary (1000 bytes -> 333 * 3 = 999 bytes)
	msg := truncateBatchImageMessage(longCJK, batchImageMaxErrorMessageLength)
	require.Equal(t, strings.Repeat("中", 333), msg)
	require.True(t, utf8.ValidString(msg))
	require.LessOrEqual(t, len(msg), batchImageMaxErrorMessageLength)

	// 4-byte UTF-8 boundary (exact multiple & shifted by 1 ASCII byte)
	emojiMsg := truncateBatchImageMessage("a"+longEmoji, batchImageMaxErrorMessageLength)
	require.Equal(t, "a"+strings.Repeat("😀", 249), emojiMsg)
	require.True(t, utf8.ValidString(emojiMsg))
	require.LessOrEqual(t, len(emojiMsg), batchImageMaxErrorMessageLength)

	// ASCII, short, empty, and limit <= 0 preservation
	require.Equal(t, strings.Repeat("a", 1000), truncateBatchImageMessage(strings.Repeat("a", 1200), 1000))
	require.Equal(t, "short", truncateBatchImageMessage(" short ", 1000))
	require.Equal(t, "", truncateBatchImageMessage("   ", 10))
	require.Equal(t, "中文", truncateBatchImageMessage("  中文  ", 0))
	require.Equal(t, "中文", truncateBatchImageMessage("  中文  ", -5))

	// Public error message truncation (500-byte cap)
	pubCJK := sanitizeBatchImagePublicMessage("x" + longCJK)
	require.True(t, utf8.ValidString(pubCJK))
	require.LessOrEqual(t, len(pubCJK), maxBatchImagePublicErrorChars)
	require.Equal(t, "x"+strings.Repeat("中", 166), pubCJK)

	pubEmoji := sanitizeBatchImagePublicMessage("x" + longEmoji)
	require.True(t, utf8.ValidString(pubEmoji))
	require.LessOrEqual(t, len(pubEmoji), maxBatchImagePublicErrorChars)
	require.Equal(t, "x"+strings.Repeat("😀", 124), pubEmoji)

	// Metadata value truncation (256-byte cap)
	meta := sanitizeBatchImageMetadata(map[string]string{
		"cjk":   "  " + longCJK + "  ",
		"emoji": "a" + longEmoji,
	})
	require.Equal(t, strings.Repeat("中", 85), meta["cjk"])
	require.True(t, utf8.ValidString(meta["cjk"]))
	require.Equal(t, "a"+strings.Repeat("😀", 63), meta["emoji"])
	require.True(t, utf8.ValidString(meta["emoji"]))
}

func TestBatchImageProviderProcessor_FailedStatusStoresValidUTF8Message(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  string
	}{
		{name: "cjk_3byte", err: strings.Repeat("中", 400)},
		{name: "emoji_4byte", err: "x" + strings.Repeat("😀", 300)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accountID := int64(10)
			providerJob := "providers/job"
			repo := newFakeBatchImageRepository()
			repo.jobs["imgbatch_utf8"] = &BatchImageJob{
				BatchID:         "imgbatch_utf8",
				Status:          BatchImageJobStatusRunning,
				Provider:        "fake",
				AccountID:       &accountID,
				ProviderJobName: &providerJob,
			}
			provider := &fakeProcessorProvider{
				status: &BatchProviderStatus{
					InternalState: BatchProviderStateFailed,
					ErrorMessage:  tc.err,
				},
			}

			got, err := newTestBatchImageProcessor(repo, provider).Process(context.Background(), "imgbatch_utf8")
			require.NoError(t, err)
			require.True(t, got.Terminal)
			stored := batchImageDerefString(repo.jobs["imgbatch_utf8"].LastErrorMessage)
			require.NotEmpty(t, stored)
			require.True(t, utf8.ValidString(stored))
			require.LessOrEqual(t, len(stored), batchImageMaxErrorMessageLength)
		})
	}
}
