//go:build unit

package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// settings 表可能包含大量邮件投递台账，
// 而 GetAll 是「读出全部配置」的语义。这份前缀清单是 repository.GetAll
// 排除它们的唯一依据，所以它的形状必须被锁住。
func TestNotificationEmailRecordKeyPrefixes(t *testing.T) {
	t.Parallel()

	prefixes := NotificationEmailRecordKeyPrefixes()
	require.NotEmpty(t, prefixes, "the exclusion list must not be empty, or GetAll loads the whole table again")

	for _, prefix := range prefixes {
		require.NotEmpty(t, strings.TrimSpace(prefix))

		// 关键不变量：必须以分隔符结尾。否则 `notification_email_locale`
		// 这类前缀会连真正的配置键一起吞掉；带冒号才能精确匹配台账键。
		require.True(t, strings.HasSuffix(prefix, ":"),
			"prefix %q must end with ':' so it cannot swallow a sibling config key", prefix)

		// 台账键确实以这些前缀开头。
		require.True(t, strings.HasPrefix(prefix+"abc", prefix))
	}

	// 投递台账与收件人语言台账都是按记录存的，必须都在排除列表里。
	joined := strings.Join(prefixes, "|")
	require.Contains(t, joined, notificationEmailDeliveryKeyPrefix)
	require.Contains(t, joined, notificationEmailLocaleEmailKeyPrefix)
	require.Contains(t, joined, notificationEmailLocaleUserKeyPrefix)

	// 真正的配置键不能被误伤：它们是前缀的子串关系之外的东西。
	for _, cfgKey := range []string{
		"notification_email_unsubscribe_secret",
		"email_verify_enabled",
		"smtp_host",
	} {
		for _, prefix := range prefixes {
			require.False(t, strings.HasPrefix(cfgKey, prefix),
				"config key %q must not match record prefix %q", cfgKey, prefix)
		}
	}
}

func TestNonConfigSettingKeyPrefixes(t *testing.T) {
	t.Parallel()

	prefixes := NonConfigSettingKeyPrefixes()
	require.NotEmpty(t, prefixes)

	for _, prefix := range prefixes {
		require.NotEmpty(t, strings.TrimSpace(prefix))
		require.True(t, strings.HasSuffix(prefix, ":") || strings.HasSuffix(prefix, "."),
			"non-config prefix %q must end with a namespace separator", prefix)
		require.True(t, IsNonConfigSettingKey(prefix+"sample"))
	}

	joined := strings.Join(prefixes, "|")
	require.Contains(t, joined, notificationEmailDeliveryKeyPrefix)
	require.Contains(t, joined, notificationEmailLocaleUserKeyPrefix)
	require.Contains(t, joined, notificationEmailLocaleEmailKeyPrefix)
	require.Contains(t, joined, notificationEmailPreferenceKeyPrefix)
	require.Contains(t, joined, cryptoSweepAlertKeyPrefix)
	require.Contains(t, joined, ticketReplyEmailKeyPrefix)

	for _, cfgKey := range []string{
		"site_name",
		"smtp_host",
		"notification_email_unsubscribe_secret",
		"notification_email_template:balance.low:zh",
		"crypto.signer.vault",
		"crypto.sweep.enabled",
		"ticket_min_balance",
		"ticket_daily_limit",
		"subsite:1:ticket_settings",
	} {
		require.False(t, IsNonConfigSettingKey(cfgKey),
			"config key %q must not be classified as non-config runtime record", cfgKey)
	}
}
