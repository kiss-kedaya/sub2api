package usagestats

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUsageLogCursorRoundTrip(t *testing.T) {
	tz := time.FixedZone("CST", 8*3600)
	ts := time.Date(2026, 12, 1, 19, 5, 27, 123456000, tz)

	t.Run("created_at desc normalizes timestamp to UTC with microsecond precision", func(t *testing.T) {
		raw := EncodeUsageLogCursor(UsageLogCursor{
			SortBy:    "created_at",
			SortOrder: "desc",
			ID:        901,
			CreatedAt: &ts,
			MaxID:     1000,
		})
		require.NotEmpty(t, raw)

		got, err := ParseUsageLogCursor(raw, "created_at", "desc")
		require.NoError(t, err)
		require.Equal(t, "created_at", got.SortBy)
		require.Equal(t, "desc", got.SortOrder)
		require.Equal(t, int64(901), got.ID)
		require.Equal(t, int64(1000), got.MaxID)
		require.NotNil(t, got.CreatedAt)
		require.Equal(t, time.UTC, got.CreatedAt.Location())
		require.True(t, got.CreatedAt.Equal(ts))
		require.Equal(t, ts.UTC().Nanosecond(), got.CreatedAt.Nanosecond())
		require.Nil(t, got.Model)
	})

	t.Run("model asc preserves model string including empty string and max-width UTF-8/escaped names", func(t *testing.T) {
		longCJK := strings.Repeat("模", 100)     // 100 runes = 300 UTF-8 bytes (valid VARCHAR(100))
		longEmoji := strings.Repeat("🚀", 100)   // 100 runes = 400 UTF-8 bytes (valid VARCHAR(100))
		longEscaped := strings.Repeat("<", 100) // 100 runes -> 600 JSON bytes (\u003c) -> >800 base64 bytes
		for _, model := range []string{"claude-sonnet-4-5", "", "gpt-5.4 (preview)", longCJK, longEmoji, longEscaped} {
			m := model
			raw := EncodeUsageLogCursor(UsageLogCursor{
				SortBy:    "model",
				SortOrder: "asc",
				ID:        42,
				Model:     &m,
				MaxID:     42,
			})
			got, err := ParseUsageLogCursor(raw, "model", "asc")
			require.NoError(t, err)
			require.NotNil(t, got.Model)
			require.Equal(t, model, *got.Model)
			require.Nil(t, got.CreatedAt)
			require.Equal(t, int64(42), got.MaxID)
		}
	})

	t.Run("id desc round-trips without created_at or model", func(t *testing.T) {
		raw := EncodeUsageLogCursor(UsageLogCursor{
			SortBy:    "id",
			SortOrder: "desc",
			ID:        50,
			MaxID:     99,
		})
		got, err := ParseUsageLogCursor(raw, "id", "desc")
		require.NoError(t, err)
		require.Equal(t, int64(50), got.ID)
		require.Equal(t, int64(99), got.MaxID)
		require.Nil(t, got.CreatedAt)
		require.Nil(t, got.Model)
	})
}

func TestParseUsageLogCursorRejectsMalformedAndMismatched(t *testing.T) {
	ts := time.Date(2026, 12, 1, 11, 5, 27, 0, time.UTC)
	model := "gpt-5.4"
	validCreatedDesc := EncodeUsageLogCursor(UsageLogCursor{
		SortBy:    "created_at",
		SortOrder: "desc",
		ID:        10,
		CreatedAt: &ts,
		MaxID:     20,
	})
	encodeRaw := func(s string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(s))
	}

	cases := []struct {
		name      string
		raw       string
		sortBy    string
		sortOrder string
	}{
		{"empty", "", "created_at", "desc"},
		{"oversized", strings.Repeat("a", maxUsageLogCursorEncodedLen+1), "created_at", "desc"},
		{"invalid base64", "!!!not-base64!!!", "created_at", "desc"},
		{"invalid json", encodeRaw("{bad"), "created_at", "desc"},
		{"unknown field", encodeRaw(`{"sb":"created_at","so":"desc","id":10,"t":"2026-12-01T11:05:27Z","mx":20,"extra":1}`), "created_at", "desc"},
		{"trailing json", encodeRaw(`{"sb":"created_at","so":"desc","id":10,"t":"2026-12-01T11:05:27Z","mx":20}{}`), "created_at", "desc"},
		{"sort_by mismatch", validCreatedDesc, "model", "desc"},
		{"sort_order mismatch", validCreatedDesc, "created_at", "asc"},
		{"invalid sort_by", encodeRaw(`{"sb":"actual_cost","so":"desc","id":10,"mx":20}`), "actual_cost", "desc"},
		{"invalid sort_order", encodeRaw(`{"sb":"created_at","so":"sideways","id":10,"t":"2026-12-01T11:05:27Z","mx":20}`), "created_at", "sideways"},
		{"non-positive id", EncodeUsageLogCursor(UsageLogCursor{SortBy: "created_at", SortOrder: "desc", ID: 0, CreatedAt: &ts, MaxID: 20}), "created_at", "desc"},
		{"max_id below id", EncodeUsageLogCursor(UsageLogCursor{SortBy: "created_at", SortOrder: "desc", ID: 21, CreatedAt: &ts, MaxID: 20}), "created_at", "desc"},
		{"created_at missing timestamp", EncodeUsageLogCursor(UsageLogCursor{SortBy: "created_at", SortOrder: "desc", ID: 10, MaxID: 20}), "created_at", "desc"},
		{"created_at zero timestamp", encodeRaw(`{"sb":"created_at","so":"desc","id":10,"t":"0001-01-01T00:00:00Z","mx":20}`), "created_at", "desc"},
		{"created_at with unexpected model", EncodeUsageLogCursor(UsageLogCursor{SortBy: "created_at", SortOrder: "desc", ID: 10, CreatedAt: &ts, Model: &model, MaxID: 20}), "created_at", "desc"},
		{"model missing value", EncodeUsageLogCursor(UsageLogCursor{SortBy: "model", SortOrder: "asc", ID: 10, MaxID: 20}), "model", "asc"},
		{"model too long", func() string {
			tooLong := strings.Repeat("m", maxUsageLogCursorModelLen+1)
			return EncodeUsageLogCursor(UsageLogCursor{SortBy: "model", SortOrder: "asc", ID: 10, Model: &tooLong, MaxID: 20})
		}(), "model", "asc"},
		{"model with unexpected timestamp", EncodeUsageLogCursor(UsageLogCursor{SortBy: "model", SortOrder: "asc", ID: 10, CreatedAt: &ts, Model: &model, MaxID: 20}), "model", "asc"},
		{"id sort with unexpected timestamp", EncodeUsageLogCursor(UsageLogCursor{SortBy: "id", SortOrder: "desc", ID: 10, CreatedAt: &ts, MaxID: 20}), "id", "desc"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseUsageLogCursor(tc.raw, tc.sortBy, tc.sortOrder)
			require.ErrorIs(t, err, ErrInvalidUsageLogCursor)
			require.Nil(t, got)
		})
	}
}
