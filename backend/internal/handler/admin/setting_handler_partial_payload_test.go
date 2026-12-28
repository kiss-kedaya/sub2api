//go:build unit

package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/stretchr/testify/require"
)

// Saving settings is a whole-document PUT. A client that sends only the field it
// cares about must not reset everything else: a payload as small as
// `{"risk_control_enabled":true}` used to clear site_name, after which
// getStringOrDefault rendered the empty value as the built-in default and the
// login page silently changed name.

func TestUpdateSettingsPartialPayloadKeepsUnsentKeys(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeySiteName:         "Example Gateway",
		service.SettingKeySiteSubtitle:     "Example Gateway Platform",
		service.SettingKeySMTPHost:         "smtp.example.com",
		service.SettingKeySMTPFrom:         "noreply@example.com",
		service.SettingKeyTurnstileEnabled: "true",
		// 已启用的人机验证必须有完整的 site/secret，否则整次保存会被参数校验拒绝，
		// 与本用例要验证的「未提交字段保持原值」无关。
		service.SettingKeyTurnstileSiteKey:   "site-key",
		service.SettingKeyTurnstileSecretKey: "turnstile-secret",
	})

	rec := doUpdateSettings(t, h, map[string]any{"risk_control_enabled": true}, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	require.Equal(t, "true", repo.values[service.SettingKeyRiskControlEnabled],
		"the field the caller actually sent must be written")

	require.Equal(t, "Example Gateway", repo.values[service.SettingKeySiteName])
	require.Equal(t, "Example Gateway Platform", repo.values[service.SettingKeySiteSubtitle])
	require.Equal(t, "smtp.example.com", repo.values[service.SettingKeySMTPHost])
	require.Equal(t, "noreply@example.com", repo.values[service.SettingKeySMTPFrom])
	require.Equal(t, "true", repo.values[service.SettingKeyTurnstileEnabled])
}

// A full payload keeps whole-document semantics: fields explicitly set to their
// zero value are still cleared.
func TestUpdateSettingsFullPayloadStillClearsSentEmptyFields(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeySiteName: "Example Gateway",
	})

	rec := doUpdateSettings(t, h, map[string]any{"site_name": ""}, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	require.Equal(t, "", repo.values[service.SettingKeySiteName],
		"an explicitly sent empty value is a deliberate clear, not an omission")
}

// smtp_from_email is the one request field whose JSON name differs from its
// setting key; the alias keeps it from being treated as always-omitted.
func TestUpdateSettingsSMTPFromAliasIsWritable(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeySMTPFrom: "old@example.com",
	})

	rec := doUpdateSettings(t, h, map[string]any{"smtp_from_email": "new@example.com"}, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	require.Equal(t, "new@example.com", repo.values[service.SettingKeySMTPFrom])
}

func TestUpdateSettingsGrokDefaultBaseURLModeIsWritable(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyGrokDefaultBaseURLMode: service.GrokDefaultBaseURLModeCLI,
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"grok_default_base_url_mode": service.GrokDefaultBaseURLModeEUWest1,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.GrokDefaultBaseURLModeEUWest1, repo.values[service.SettingKeyGrokDefaultBaseURLMode])
}

func TestUpdateSettingsRejectsTwoCaptchaProviders(t *testing.T) {
	h, _ := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyTurnstileEnabled:   "true",
		service.SettingKeyTurnstileSiteKey:   "site-key",
		service.SettingKeyTurnstileSecretKey: "turnstile-secret",
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"turnstile_enabled":                true,
		"turnstile_site_key":               "site-key",
		"turnstile_secret_key":             "turnstile-secret",
		"tencent_captcha_enabled":          true,
		"tencent_captcha_app_id":           "123456789",
		"tencent_captcha_app_secret_key":   "app-secret",
		"tencent_captcha_cloud_secret_id":  "cloud-secret-id",
		"tencent_captcha_cloud_secret_key": "cloud-secret-key",
	}, nil)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "cannot be enabled at the same time")
}

func TestUpdateSettingsRequiresFourTencentCaptchaCredentialsWhenEnabled(t *testing.T) {
	h, _ := newStepUpSwitchTestHandler(t, map[string]string{})

	rec := doUpdateSettings(t, h, map[string]any{
		"tencent_captcha_enabled": true,
		"tencent_captcha_app_id":  "123456789",
	}, nil)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "AppSecretKey")
}

func TestUpdateSettingsRetainsStoredTencentCaptchaCredentialsWhenInputsEmpty(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyTencentCaptchaAppSecretKey:   "stored-app-secret",
		service.SettingKeyTencentCaptchaCloudSecretID:  "stored-cloud-secret-id",
		service.SettingKeyTencentCaptchaCloudSecretKey: "stored-cloud-secret-key",
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"tencent_captcha_enabled":          true,
		"tencent_captcha_app_id":           "123456789",
		"tencent_captcha_app_secret_key":   "",
		"tencent_captcha_cloud_secret_id":  "",
		"tencent_captcha_cloud_secret_key": "",
	}, nil)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "stored-app-secret", repo.values[service.SettingKeyTencentCaptchaAppSecretKey])
	require.Equal(t, "stored-cloud-secret-id", repo.values[service.SettingKeyTencentCaptchaCloudSecretID])
	require.Equal(t, "stored-cloud-secret-key", repo.values[service.SettingKeyTencentCaptchaCloudSecretKey])
}

// 天御站点决定前端加载哪个 SDK 与服务端打哪个接入点，两端必须一致。
// 部分载荷把它重置回中国站，会让已配国际站的部署在下一次任意保存后整体失效。
func TestUpdateSettingsPartialPayloadKeepsTencentCaptchaRegion(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyTencentCaptchaRegion: captcha.TencentCaptchaRegionINTL,
	})

	rec := doUpdateSettings(t, h, map[string]any{"risk_control_enabled": true}, nil)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, captcha.TencentCaptchaRegionINTL,
		repo.values[service.SettingKeyTencentCaptchaRegion])
}

func TestUpdateSettingsNormalizesUnknownTencentCaptchaRegion(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyTencentCaptchaRegion: captcha.TencentCaptchaRegionINTL,
	})

	rec := doUpdateSettings(t, h, map[string]any{"tencent_captcha_region": "sgp"}, nil)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, captcha.TencentCaptchaRegionCN,
		repo.values[service.SettingKeyTencentCaptchaRegion],
		"未知站点必须落回中国站，不能写入无法识别的值")
}

func TestUpdateSettingsWritesTencentCaptchaRegionWhenSent(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{})

	rec := doUpdateSettings(t, h, map[string]any{"tencent_captcha_region": "intl"}, nil)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, captcha.TencentCaptchaRegionINTL,
		repo.values[service.SettingKeyTencentCaptchaRegion])
}

func TestUpdateSettingsValidatesTencentCaptchaAppIDWhenEnabledFlagIsOmitted(t *testing.T) {
	h, _ := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyTencentCaptchaEnabled:        "true",
		service.SettingKeyTencentCaptchaAppID:          "123456789",
		service.SettingKeyTencentCaptchaAppSecretKey:   "stored-app-secret",
		service.SettingKeyTencentCaptchaCloudSecretID:  "stored-cloud-secret-id",
		service.SettingKeyTencentCaptchaCloudSecretKey: "stored-cloud-secret-key",
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"tencent_captcha_app_id": "not-a-number",
	}, nil)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "positive integer")
}

func TestUpdateSettingsSavesSMTPWhileEmailVerifyDisabled(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyEmailVerifyEnabled: "false",
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"email_verify_enabled":       false,
		"smtp_host":                  "smtp.example.com",
		"smtp_port":                  465,
		"smtp_username":              "mailer@example.com",
		"smtp_password":              "app-pass",
		"smtp_from_email":            "noreply@example.com",
		"smtp_from_name":             "Alerts",
		"smtp_use_tls":               true,
		"ticket_admin_email":         "support@example.com",
		"balance_low_notify_enabled": true,
	}, nil)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "false", repo.values[service.SettingKeyEmailVerifyEnabled])
	require.Equal(t, "smtp.example.com", repo.values[service.SettingKeySMTPHost])
	require.Equal(t, "465", repo.values[service.SettingKeySMTPPort])
	require.Equal(t, "mailer@example.com", repo.values[service.SettingKeySMTPUsername])
	require.Equal(t, "app-pass", repo.values[service.SettingKeySMTPPassword])
	require.Equal(t, "noreply@example.com", repo.values[service.SettingKeySMTPFrom])
	require.Equal(t, "Alerts", repo.values[service.SettingKeySMTPFromName])
	require.Equal(t, "true", repo.values[service.SettingKeySMTPUseTLS])
	require.Equal(t, "support@example.com", repo.values[service.SettingKeyTicketAdminEmail])
	require.Equal(t, "true", repo.values[service.SettingKeyBalanceLowNotifyEnabled])
	require.Contains(t, rec.Body.String(), `"ticket_admin_email":"support@example.com"`)
}

func TestUpdateSettingsPartialSMTPUpdateDoesNotClobberEditedFields(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyEmailVerifyEnabled: "false",
		service.SettingKeySMTPHost:           "smtp.example.com",
		service.SettingKeySMTPPort:           "587",
		service.SettingKeySMTPUsername:       "old@example.com",
		service.SettingKeySMTPFrom:           "old-from@example.com",
		service.SettingKeySMTPFromName:       "Old Name",
		service.SettingKeySMTPUseTLS:         "true",
		service.SettingKeyTicketAdminEmail:   "support@example.com",
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"smtp_port":       465,
		"smtp_from_email": "alerts@example.com",
		"smtp_use_tls":    false,
	}, nil)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "smtp.example.com", repo.values[service.SettingKeySMTPHost])
	require.Equal(t, "465", repo.values[service.SettingKeySMTPPort])
	require.Equal(t, "old@example.com", repo.values[service.SettingKeySMTPUsername])
	require.Equal(t, "alerts@example.com", repo.values[service.SettingKeySMTPFrom])
	require.Equal(t, "Old Name", repo.values[service.SettingKeySMTPFromName])
	require.Equal(t, "false", repo.values[service.SettingKeySMTPUseTLS])
	require.Equal(t, "support@example.com", repo.values[service.SettingKeyTicketAdminEmail])
	require.Contains(t, rec.Body.String(), `"ticket_admin_email":"support@example.com"`)
}

func TestUpdateSettingsExplicitEmptySMTPHostRetainsExistingSMTPConfig(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeySMTPHost:     "smtp.example.com",
		service.SettingKeySMTPPort:     "465",
		service.SettingKeySMTPUsername: "mailer@example.com",
		service.SettingKeySMTPFrom:     "noreply@example.com",
		service.SettingKeySMTPFromName: "Alerts",
		service.SettingKeySMTPUseTLS:   "true",
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"smtp_host":       "",
		"smtp_port":       587,
		"smtp_username":   "",
		"smtp_from_email": "",
		"smtp_from_name":  "",
		"smtp_use_tls":    false,
	}, nil)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "smtp.example.com", repo.values[service.SettingKeySMTPHost])
	require.Equal(t, "465", repo.values[service.SettingKeySMTPPort])
	require.Equal(t, "mailer@example.com", repo.values[service.SettingKeySMTPUsername])
	require.Equal(t, "noreply@example.com", repo.values[service.SettingKeySMTPFrom])
	require.Equal(t, "Alerts", repo.values[service.SettingKeySMTPFromName])
	require.Equal(t, "true", repo.values[service.SettingKeySMTPUseTLS])
}

func TestUpdateSettingsValidatesAPIBaseURL(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyAPIBaseURL: "https://app.example.com/v1",
	})

	for _, invalid := range []string{
		"javascript:alert(1)",
		"/relative/v1",
		"ftp://app.example.com/v1",
		"https://app.example.com/v1#frag",
		`https://app.example.com\@evil.example/v1`,
		"https://user:pass@app.example.com/v1",
		"https://evil.example,app.example.com/v1",
	} {
		rec := doUpdateSettings(t, h, map[string]any{"api_base_url": invalid}, nil)
		require.Equal(t, http.StatusBadRequest, rec.Code, "api_base_url=%q should fail", invalid)
		require.Contains(t, rec.Body.String(), "API Base URL")
	}

	// Valid absolute http(s) URL is accepted and trimmed.
	rec := doUpdateSettings(t, h, map[string]any{"api_base_url": "  https://api.example.com/v1  "}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "https://api.example.com/v1", repo.values[service.SettingKeyAPIBaseURL])

	// Explicit empty string clears api_base_url.
	rec = doUpdateSettings(t, h, map[string]any{"api_base_url": ""}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "", repo.values[service.SettingKeyAPIBaseURL])
}

func TestUpdateSettingsSubsiteEnabledDefaultToggleAndPartialOmit(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{})

	// 0. Unset default must be false (opt-in) when omitted on partial update.
	rec := doUpdateSettings(t, h, map[string]any{"site_name": "Fresh Site"}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "", repo.values[service.SettingKeySubsiteEnabled])
	require.Contains(t, rec.Body.String(), `"subsite_enabled":false`)

	// 1. Enabling subsite_enabled persists "true" and echoes true in response.
	rec = doUpdateSettings(t, h, map[string]any{"subsite_enabled": true}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "true", repo.values[service.SettingKeySubsiteEnabled])
	require.Contains(t, rec.Body.String(), `"subsite_enabled":true`)

	// 2. Partial update omitting subsite_enabled must preserve "true".
	rec = doUpdateSettings(t, h, map[string]any{"site_name": "Updated Site"}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "true", repo.values[service.SettingKeySubsiteEnabled])
	require.Contains(t, rec.Body.String(), `"subsite_enabled":true`)

	// 3. Disabling persists "false", partial update preserves "false", and audit diff tracks "subsite_enabled".
	rec = doUpdateSettings(t, h, map[string]any{"subsite_enabled": false}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "false", repo.values[service.SettingKeySubsiteEnabled])
	require.Contains(t, rec.Body.String(), `"subsite_enabled":false`)

	rec = doUpdateSettings(t, h, map[string]any{"site_name": "Updated Again"}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "false", repo.values[service.SettingKeySubsiteEnabled])
	require.Contains(t, rec.Body.String(), `"subsite_enabled":false`)

	changed := diffSettings(&service.SystemSettings{SubsiteEnabled: true}, &service.SystemSettings{SubsiteEnabled: false}, nil, nil, UpdateSettingsRequest{})
	require.Contains(t, changed, "subsite_enabled")
}

func TestUpdateSettingsIssue953FeatureTogglesDefaultToggleAndPartialOmit(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{})

	// 1. Disabling all 6 toggles persists "false" and echoes false in response.
	rec := doUpdateSettings(t, h, map[string]any{
		"ai_tools_enabled":                    false,
		"personal_api_key_enabled":            false,
		"api_key_create_verification_enabled": false,
		"bark_notify_enabled":                 false,
		"feishu_notify_enabled":               false,
		"wecom_notify_enabled":                false,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "false", repo.values[service.SettingKeyAIToolsEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyPersonalAPIKeyEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyAPIKeyCreateVerificationEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyBarkNotifyEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyFeishuNotifyEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyWeComNotifyEnabled])
	require.Contains(t, rec.Body.String(), `"ai_tools_enabled":false`)
	require.Contains(t, rec.Body.String(), `"personal_api_key_enabled":false`)
	require.Contains(t, rec.Body.String(), `"api_key_create_verification_enabled":false`)
	require.Contains(t, rec.Body.String(), `"bark_notify_enabled":false`)
	require.Contains(t, rec.Body.String(), `"feishu_notify_enabled":false`)
	require.Contains(t, rec.Body.String(), `"wecom_notify_enabled":false`)

	// 2. Partial update omitting all 6 toggles must preserve "false".
	rec = doUpdateSettings(t, h, map[string]any{"site_name": "Updated Site"}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "false", repo.values[service.SettingKeyAIToolsEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyPersonalAPIKeyEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyAPIKeyCreateVerificationEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyBarkNotifyEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyFeishuNotifyEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyWeComNotifyEnabled])

	// 3. Re-enabling persists "true" and audit diff tracks each toggle.
	rec = doUpdateSettings(t, h, map[string]any{
		"ai_tools_enabled":                    true,
		"personal_api_key_enabled":            true,
		"api_key_create_verification_enabled": true,
		"bark_notify_enabled":                 true,
		"feishu_notify_enabled":               true,
		"wecom_notify_enabled":                true,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "true", repo.values[service.SettingKeyAIToolsEnabled])
	require.Equal(t, "true", repo.values[service.SettingKeyPersonalAPIKeyEnabled])
	require.Equal(t, "true", repo.values[service.SettingKeyAPIKeyCreateVerificationEnabled])
	require.Equal(t, "true", repo.values[service.SettingKeyBarkNotifyEnabled])
	require.Equal(t, "true", repo.values[service.SettingKeyFeishuNotifyEnabled])
	require.Equal(t, "true", repo.values[service.SettingKeyWeComNotifyEnabled])

	changed := diffSettings(
		&service.SystemSettings{
			AIToolsEnabled:                  true,
			PersonalAPIKeyEnabled:           true,
			APIKeyCreateVerificationEnabled: true,
			BarkNotifyEnabled:               true,
			FeishuNotifyEnabled:             true,
			WeComNotifyEnabled:              true,
		},
		&service.SystemSettings{
			AIToolsEnabled:                  false,
			PersonalAPIKeyEnabled:           false,
			APIKeyCreateVerificationEnabled: false,
			BarkNotifyEnabled:               false,
			FeishuNotifyEnabled:             false,
			WeComNotifyEnabled:              false,
		},
		nil,
		nil,
		UpdateSettingsRequest{},
	)
	require.Contains(t, changed, "ai_tools_enabled")
	require.Contains(t, changed, "personal_api_key_enabled")
	require.Contains(t, changed, "api_key_create_verification_enabled")
	require.Contains(t, changed, "bark_notify_enabled")
	require.Contains(t, changed, "feishu_notify_enabled")
	require.Contains(t, changed, "wecom_notify_enabled")
}

func TestUpdateSettingsWithdrawalSettingsPartialOmitAndExplicitWrite(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyAffiliateWithdrawalEnabled:   "true",
		service.SettingKeyAffiliateMinWithdrawalAmount: "25",
	})

	// An unrelated save that omits both withdrawal fields must not write back
	// the stale snapshot read at request start.
	rec := doUpdateSettings(t, h, map[string]any{"site_name": "Updated Site"}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "true", repo.values[service.SettingKeyAffiliateWithdrawalEnabled])
	require.Equal(t, "25", repo.values[service.SettingKeyAffiliateMinWithdrawalAmount])

	// Explicit values, including false, are still written.
	rec = doUpdateSettings(t, h, map[string]any{
		"affiliate_withdrawal_enabled":    false,
		"affiliate_min_withdrawal_amount": 12.5,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "false", repo.values[service.SettingKeyAffiliateWithdrawalEnabled])
	require.Equal(t, "12.5", repo.values[service.SettingKeyAffiliateMinWithdrawalAmount])
}

func TestUpdateSettingsTicketMinBalanceAndDailyLimit(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{})

	// 1. Setting ticket_min_balance=0 and ticket_daily_limit=5 persists and echoes.
	rec := doUpdateSettings(t, h, map[string]any{
		"ticket_min_balance": 0,
		"ticket_daily_limit": 5,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "0", repo.values[service.SettingKeyTicketMinBalance])
	require.Equal(t, "5", repo.values[service.SettingKeyTicketDailyLimit])
	require.Contains(t, rec.Body.String(), `"ticket_min_balance":0`)
	require.Contains(t, rec.Body.String(), `"ticket_daily_limit":5`)

	// 2. Partial payload omitting both preserves 0 and 5 (must not reset to defaults 20 / 1).
	rec = doUpdateSettings(t, h, map[string]any{"site_name": "Updated Site"}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "0", repo.values[service.SettingKeyTicketMinBalance])
	require.Equal(t, "5", repo.values[service.SettingKeyTicketDailyLimit])

	// 3. Setting ticket_daily_limit=0 (unlimited) is accepted and preserved.
	rec = doUpdateSettings(t, h, map[string]any{"ticket_daily_limit": 0}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "0", repo.values[service.SettingKeyTicketDailyLimit])

	// 4. Out-of-bounds values are rejected with 400.
	for _, bad := range []map[string]any{
		{"ticket_min_balance": -1},
		{"ticket_min_balance": 100001},
		{"ticket_daily_limit": -1},
		{"ticket_daily_limit": 101},
	} {
		rec = doUpdateSettings(t, h, bad, nil)
		require.Equal(t, http.StatusBadRequest, rec.Code, "payload=%v body=%s", bad, rec.Body.String())
	}

	// 5. Audit diff tracks changes to both fields.
	changed := diffSettings(
		&service.SystemSettings{TicketMinBalance: 20, TicketDailyLimit: 1},
		&service.SystemSettings{TicketMinBalance: 0, TicketDailyLimit: 5},
		nil, nil, UpdateSettingsRequest{},
	)
	require.Contains(t, changed, "ticket_min_balance")
	require.Contains(t, changed, "ticket_daily_limit")
}

func TestUpdateSettingsAffiliateWithdrawalOmittedDoesNotClobberAndExplicitWrites(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyAffiliateWithdrawalEnabled:     "true",
		service.SettingKeyAffiliateWithdrawalAutoApprove: "true",
		service.SettingKeyAffiliateMinWithdrawalAmount:   "25",
	})

	// 1. Unrelated PUT /api/v1/admin/settings omitting all withdrawal pointer fields MUST NOT
	// include any of them in the persisted batch (never clobbers concurrent /admin/withdrawals/config writes).
	rec := doUpdateSettings(t, h, map[string]any{"site_name": "Updated"}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, repo.lastUpdates, service.SettingKeyAffiliateWithdrawalEnabled)
	require.NotContains(t, repo.lastUpdates, service.SettingKeyAffiliateWithdrawalAutoApprove)
	require.NotContains(t, repo.lastUpdates, service.SettingKeyAffiliateMinWithdrawalAmount)
	require.Equal(t, "true", repo.values[service.SettingKeyAffiliateWithdrawalEnabled])
	require.Equal(t, "true", repo.values[service.SettingKeyAffiliateWithdrawalAutoApprove])
	require.Equal(t, "25", repo.values[service.SettingKeyAffiliateMinWithdrawalAmount])

	// 2. Explicit false and valid min amount ARE written.
	rec = doUpdateSettings(t, h, map[string]any{
		"affiliate_withdrawal_enabled":      false,
		"affiliate_withdrawal_auto_approve": false,
		"affiliate_min_withdrawal_amount":   15.5,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "false", repo.lastUpdates[service.SettingKeyAffiliateWithdrawalEnabled])
	require.Equal(t, "false", repo.lastUpdates[service.SettingKeyAffiliateWithdrawalAutoApprove])
	require.Equal(t, "15.5", repo.lastUpdates[service.SettingKeyAffiliateMinWithdrawalAmount])
	require.Equal(t, "false", repo.values[service.SettingKeyAffiliateWithdrawalEnabled])
	require.Equal(t, "false", repo.values[service.SettingKeyAffiliateWithdrawalAutoApprove])
	require.Equal(t, "15.5", repo.values[service.SettingKeyAffiliateMinWithdrawalAmount])

	// 3. Audit diff tracks affiliate_withdrawal_auto_approve transitions.
	changed := diffSettings(
		&service.SystemSettings{AffiliateWithdrawalAutoApprove: false},
		&service.SystemSettings{AffiliateWithdrawalAutoApprove: true},
		nil, nil, UpdateSettingsRequest{},
	)
	require.Contains(t, changed, "affiliate_withdrawal_auto_approve")
}

func TestUpdateSettingsDefaultConcurrencyZeroPartialAndValidation(t *testing.T) {
	// newStepUpSwitchTestHandler uses config default UserConcurrency = 5.
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{})

	readDefaultConcurrency := func(t *testing.T) int {
		t.Helper()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil)
		h.GetSettings(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Data struct {
				DefaultConcurrency int `json:"default_concurrency"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body.Data.DefaultConcurrency
	}

	// 1. Unset DB key falls back to config default 5; unrelated partial PUT keeps key unset.
	require.Equal(t, 5, readDefaultConcurrency(t))
	rec := doUpdateSettings(t, h, map[string]any{"site_name": "Site A"}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, repo.lastUpdates, service.SettingKeyDefaultConcurrency)
	require.NotContains(t, repo.values, service.SettingKeyDefaultConcurrency)
	require.Equal(t, 5, readDefaultConcurrency(t))

	// 2. Explicit {"default_concurrency": 0} persists "0" and reads back 0 (not clamped to 1 or fallback 5).
	rec = doUpdateSettings(t, h, map[string]any{"default_concurrency": 0}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "0", repo.lastUpdates[service.SettingKeyDefaultConcurrency])
	require.Equal(t, "0", repo.values[service.SettingKeyDefaultConcurrency])
	require.Contains(t, rec.Body.String(), `"default_concurrency":0`)
	require.Equal(t, 0, readDefaultConcurrency(t))

	// 3. Unrelated partial PUT while stored as "0" preserves "0" without rewriting the key.
	rec = doUpdateSettings(t, h, map[string]any{"site_name": "Site B"}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, repo.lastUpdates, service.SettingKeyDefaultConcurrency)
	require.Equal(t, "0", repo.values[service.SettingKeyDefaultConcurrency])
	require.Equal(t, 0, readDefaultConcurrency(t))

	// 4. Explicit positive value updates to 3 and subsequent partial PUT preserves 3.
	rec = doUpdateSettings(t, h, map[string]any{"default_concurrency": 3}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "3", repo.values[service.SettingKeyDefaultConcurrency])
	require.Equal(t, 3, readDefaultConcurrency(t))

	rec = doUpdateSettings(t, h, map[string]any{"site_name": "Site C"}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, repo.lastUpdates, service.SettingKeyDefaultConcurrency)
	require.Equal(t, "3", repo.values[service.SettingKeyDefaultConcurrency])

	// 5. Negative and explicit null are rejected with 400 and leave stored value untouched.
	for _, bad := range []map[string]any{
		{"default_concurrency": -1},
		{"default_concurrency": -100},
		{"default_concurrency": nil},
	} {
		rec = doUpdateSettings(t, h, bad, nil)
		require.Equal(t, http.StatusBadRequest, rec.Code, "payload=%v body=%s", bad, rec.Body.String())
		require.Equal(t, "3", repo.values[service.SettingKeyDefaultConcurrency])
	}

	// 6. Audit diff tracks changes involving 0.
	changed := diffSettings(
		&service.SystemSettings{DefaultConcurrency: 5},
		&service.SystemSettings{DefaultConcurrency: 0},
		nil, nil, UpdateSettingsRequest{},
	)
	require.Contains(t, changed, "default_concurrency")
}
