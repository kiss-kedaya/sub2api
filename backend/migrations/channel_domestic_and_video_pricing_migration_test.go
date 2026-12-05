package migrations

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChannelDomesticAndVideoPricingMigrations(t *testing.T) {
	tablePattern := regexp.MustCompile(`(?i)\b(?:ALTER|CREATE|DROP|TRUNCATE|UPDATE|DELETE\s+FROM|INSERT\s+INTO)\s+(?:TABLE\s+)?(?:IF\s+(?:NOT\s+)?EXISTS\s+)?([a-zA-Z_][a-zA-Z0-9_]*)`)

	tests := []struct {
		file          string
		expectedTable string
		mustContain   []string
	}{
		{
			file:          "410_channel_model_pricing_currency_and_video.sql",
			expectedTable: "channel_model_pricing",
			mustContain: []string{
				"SET LOCAL lock_timeout = '5s';",
				"ALTER TABLE channel_model_pricing",
				"ADD COLUMN IF NOT EXISTS pricing_currency VARCHAR(8) NOT NULL DEFAULT 'USD' CHECK (pricing_currency IN ('USD', 'CNY'))",
				"ADD COLUMN IF NOT EXISTS cny_exchange_rate NUMERIC(12,6) NULL CHECK (cny_exchange_rate IS NULL OR cny_exchange_rate > 0)",
				"ADD COLUMN IF NOT EXISTS video_pricing JSONB NULL",
			},
		},
		{
			file:          "411_channels_domestic_pricing_defaults.sql",
			expectedTable: "channels",
			mustContain: []string{
				"SET LOCAL lock_timeout = '5s';",
				"ALTER TABLE channels",
				"ADD COLUMN IF NOT EXISTS domestic_default_pricing_enabled BOOLEAN NOT NULL DEFAULT FALSE",
				"ADD COLUMN IF NOT EXISTS domestic_cny_exchange_rate NUMERIC(12,6) NULL CHECK (domestic_cny_exchange_rate IS NULL OR domestic_cny_exchange_rate > 0)",
				"ADD COLUMN IF NOT EXISTS domestic_official_peak_enabled BOOLEAN NOT NULL DEFAULT FALSE",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			content, err := FS.ReadFile(tc.file)
			require.NoError(t, err)

			lines := strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
			require.NotEmpty(t, lines)
			require.Equal(t, "SET LOCAL lock_timeout = '5s';", strings.TrimSpace(lines[0]),
				"first line must enforce 5s lock_timeout")

			var nonCommentLines []string
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || strings.HasPrefix(trimmed, "--") {
					continue
				}
				nonCommentLines = append(nonCommentLines, trimmed)
			}
			sql := strings.Join(strings.Fields(strings.Join(nonCommentLines, " ")), " ")

			for _, snippet := range tc.mustContain {
				require.Contains(t, sql, snippet)
			}

			matches := tablePattern.FindAllStringSubmatch(sql, -1)
			require.Len(t, matches, 1, "migration must alter only one table")
			require.Equal(t, tc.expectedTable, strings.ToLower(matches[0][1]))
		})
	}
}
