package service

import (
	"bufio"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

func TestNotificationEmailPreviewEscapesHTMLAndSanitizesSubject(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	preview, err := svc.PreviewTemplate(ctx, NotificationEmailPreviewInput{
		Event:   NotificationEmailEventBalanceLow,
		Locale:  "en-US,en;q=0.9",
		Subject: "Low balance for {{recipient_name}}\r\nInjected",
		HTML:    `<p>{{recipient_name}}</p><a href="{{recharge_url}}">Recharge</a>`,
		Variables: map[string]string{
			"recipient_name": `<script>alert("x")</script>`,
			"recharge_url":   `javascript:alert(1)`,
		},
	})
	require.NoError(t, err)
	require.NotContains(t, preview.Subject, "\r")
	require.NotContains(t, preview.Subject, "\n")
	require.Contains(t, preview.Subject, `Low balance for <script>alert("x")</script>Injected`)
	require.Contains(t, preview.HTML, `&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`)
	require.NotContains(t, preview.HTML, `javascript:alert(1)`)
	require.Contains(t, preview.HTML, `href=""`)
}

func TestNotificationEmailTemplateOverrideAndRestore(t *testing.T) {
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	svc := NewNotificationEmailService(repo, nil)

	official, err := svc.GetTemplate(ctx, NotificationEmailEventBalanceRechargeSuccess, "en")
	require.NoError(t, err)
	require.False(t, official.IsCustom)

	updated, err := svc.UpdateTemplate(
		ctx,
		NotificationEmailEventBalanceRechargeSuccess,
		"zh-Hans",
		"充值完成：{{recharge_amount}}",
		"<p>{{recipient_name}} 已充值 {{recharge_amount}}</p>",
	)
	require.NoError(t, err)
	require.True(t, updated.IsCustom)
	require.Equal(t, "zh", updated.Locale)
	require.Equal(t, "充值完成：{{recharge_amount}}", updated.Subject)
	require.NotNil(t, updated.UpdatedAt)

	restored, err := svc.RestoreOfficialTemplate(ctx, NotificationEmailEventBalanceRechargeSuccess, "zh")
	require.NoError(t, err)
	require.False(t, restored.IsCustom)
	require.NotEqual(t, updated.Subject, restored.Subject)
	_, err = repo.GetValue(ctx, notificationEmailTemplateKey(NotificationEmailEventBalanceRechargeSuccess, "zh"))
	require.ErrorIs(t, err, ErrSettingNotFound)
}

func TestNotificationEmailTemplateRejectsUnsupportedPlaceholder(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	_, err := svc.UpdateTemplate(
		ctx,
		NotificationEmailEventSubscriptionPurchaseSuccess,
		"en",
		"Purchased {{not_allowed}}",
		"<p>{{subscription_group}}</p>",
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported placeholder")
}

func TestNotificationEmailAuthTemplatesAreListedAndPreviewable(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	infos := svc.ListEventInfos()
	events := make(map[string]NotificationEmailEventInfo, len(infos))
	for _, info := range infos {
		events[info.Event] = info
	}
	require.Contains(t, events, NotificationEmailEventAuthVerifyCode)
	require.Contains(t, events, NotificationEmailEventAuthPasswordReset)
	require.False(t, events[NotificationEmailEventAuthVerifyCode].Optional)
	require.False(t, events[NotificationEmailEventAuthPasswordReset].Optional)
	require.Contains(t, events[NotificationEmailEventAuthVerifyCode].Placeholders, "verification_code")
	require.Contains(t, events[NotificationEmailEventAuthPasswordReset].Placeholders, "reset_url")

	verifyPreview, err := svc.PreviewTemplate(ctx, NotificationEmailPreviewInput{
		Event:  NotificationEmailEventAuthVerifyCode,
		Locale: "zh-CN",
		Variables: map[string]string{
			"verification_code":  "654321",
			"expires_in_minutes": "15",
		},
	})
	require.NoError(t, err)
	require.Contains(t, verifyPreview.Subject, "邮箱验证码")
	require.Contains(t, verifyPreview.HTML, "654321")

	resetPreview, err := svc.PreviewTemplate(ctx, NotificationEmailPreviewInput{
		Event:  NotificationEmailEventAuthPasswordReset,
		Locale: "en",
		Variables: map[string]string{
			"reset_url":          "https://example.com/reset?token=abc",
			"expires_in_minutes": "30",
		},
	})
	require.NoError(t, err)
	require.Contains(t, resetPreview.Subject, "Password reset")
	require.Contains(t, resetPreview.HTML, "https://example.com/reset?token=abc")
}

func TestNotificationEmailAdditionalEventsAreListedAndPreviewable(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	infos := svc.ListEventInfos()
	events := make(map[string]NotificationEmailEventInfo, len(infos))
	for _, info := range infos {
		events[info.Event] = info
	}

	checks := []struct {
		event       string
		placeholder string
	}{
		{NotificationEmailEventNotificationEmailVerifyCode, "verification_code"},
		{NotificationEmailEventAccountQuotaAlert, "account_name"},
		{NotificationEmailEventContentModerationViolation, "moderation_category"},
		{NotificationEmailEventContentModerationDisabled, "violation_count"},
		{NotificationEmailEventCyberPolicyNotice, "upstream_message"},
		{NotificationEmailEventSubsiteApplicationApproved, "subsite_name"},
		{NotificationEmailEventOpsAlert, "rule_name"},
		{NotificationEmailEventOpsScheduledReport, "report_html"},
	}

	for _, check := range checks {
		info, ok := events[check.event]
		require.Truef(t, ok, "expected %s to be listed", check.event)
		require.False(t, info.Optional)
		require.Contains(t, info.Placeholders, check.placeholder)

		preview, err := svc.PreviewTemplate(ctx, NotificationEmailPreviewInput{Event: check.event, Locale: "zh"})
		require.NoError(t, err)
		require.NotEmpty(t, preview.Subject)
		require.NotEmpty(t, preview.HTML)
	}
}

func TestCyberPolicyNoticeTemplateWrapsLongUpstreamMessages(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)
	longMessage := strings.Repeat("0123456789abcdef", 256)

	for _, locale := range []string{"en", "zh"} {
		preview, err := svc.PreviewTemplate(ctx, NotificationEmailPreviewInput{
			Event:  NotificationEmailEventCyberPolicyNotice,
			Locale: locale,
			Variables: map[string]string{
				"upstream_message": longMessage,
			},
		})
		require.NoError(t, err)
		require.Contains(t, preview.HTML, "table-layout:fixed")
		require.Contains(t, preview.HTML, "overflow-wrap:anywhere")
		require.Contains(t, preview.HTML, "word-break:break-all")
		require.NotContains(t, preview.HTML, "{{upstream_message}}")
	}
}

func TestOpsScheduledReportTemplateExposesEditableSummaryMetrics(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	requiredPlaceholders := []string{
		"report_summary_display",
		"report_detail_display",
		"report_total_requests",
		"report_success_count",
		"report_sla_error_count",
		"report_business_limited_count",
		"report_sla",
		"report_error_rate",
		"report_upstream_error_rate",
		"report_upstream_error_count_excl_429_529",
		"report_upstream_429_count",
		"report_upstream_529_count",
		"report_latency_p50",
		"report_latency_p99",
		"report_ttft_p50",
		"report_ttft_p99",
		"report_tokens",
		"report_qps_current",
		"report_qps_peak",
		"report_qps_avg",
		"report_tps_current",
		"report_tps_peak",
		"report_tps_avg",
	}

	for _, locale := range []string{"en", "zh"} {
		tmpl, err := svc.GetTemplate(ctx, NotificationEmailEventOpsScheduledReport, locale)
		require.NoError(t, err)
		for _, placeholder := range requiredPlaceholders {
			require.Contains(t, tmpl.Placeholders, placeholder)
			require.Contains(t, tmpl.HTML, "{{"+placeholder+"}}")
		}

		preview, err := svc.PreviewTemplate(ctx, NotificationEmailPreviewInput{
			Event:  NotificationEmailEventOpsScheduledReport,
			Locale: locale,
		})
		require.NoError(t, err)
		require.Contains(t, preview.HTML, "2,374")
		require.Contains(t, preview.HTML, "99.86%")
		require.Contains(t, preview.HTML, "151,260 ms")
		require.Contains(t, preview.HTML, `style="display: none;"`)
		require.NotContains(t, preview.HTML, "{{report_total_requests}}")
	}
}

func TestOpsScheduledReportRuntimeVariablesDoNotLeakPreviewSamples(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	variables := svc.runtimeVariables(ctx, NotificationEmailEventOpsScheduledReport, "en", NotificationEmailSendInput{})
	require.Equal(t, "none", variables["report_summary_display"])
	require.Equal(t, "block", variables["report_detail_display"])
	require.Empty(t, variables["report_html"])
	for _, placeholder := range notificationEmailOpsSummaryPlaceholders {
		if placeholder == "report_summary_display" {
			continue
		}
		require.Equal(t, "-", variables[placeholder])
	}

	rendered, err := renderNotificationEmail(
		NotificationEmailEventOpsScheduledReport,
		"Report",
		`<div style="display: {{report_detail_display}};">{{report_html}}</div>`,
		variables,
		nil,
	)
	require.NoError(t, err)
	require.NotContains(t, rendered.HTML, "<h2>Daily summary</h2>")
}

func TestNotificationEmailRawHTMLVariablesAreTrustedOnlyForHTMLPlaceholders(t *testing.T) {
	require.True(t, notificationEmailRawHTMLAllowed(NotificationEmailEventOpsScheduledReport, "report_html"))
	require.False(t, notificationEmailRawHTMLAllowed(NotificationEmailEventOpsScheduledReport, "recipient_name"))
	require.False(t, notificationEmailRawHTMLAllowed(NotificationEmailEventOpsAlert, "report_html"))

	preview, err := renderNotificationEmail(
		NotificationEmailEventOpsScheduledReport,
		"Report for {{recipient_name}}",
		`<section>{{report_html}}</section><p>{{recipient_name}}</p>`,
		map[string]string{
			"recipient_name": `<script>alert("x")</script>`,
			"report_html":    `<p>escaped report</p>`,
		},
		map[string]string{
			"report_html": `<table><tr><td>trusted report</td></tr></table>`,
		},
	)
	require.NoError(t, err)
	require.Contains(t, preview.HTML, `<table><tr><td>trusted report</td></tr></table>`)
	require.NotContains(t, preview.HTML, `escaped report`)
	require.Contains(t, preview.HTML, `&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`)
	require.Contains(t, preview.Subject, `<script>alert("x")</script>`)

	preview, err = renderNotificationEmail(
		NotificationEmailEventOpsScheduledReport,
		"Recipient {{recipient_name}}",
		`<p>{{recipient_name}}</p>`,
		map[string]string{"recipient_name": `<em>escaped</em>`},
		map[string]string{"recipient_name": `<strong>raw</strong>`},
	)
	require.NoError(t, err)
	require.Contains(t, preview.HTML, `&lt;em&gt;escaped&lt;/em&gt;`)
	require.NotContains(t, preview.HTML, `<strong>raw</strong>`)
}

func TestNotificationEmailFallbackClassification(t *testing.T) {
	templateErr := notificationEmailTemplateErr(errors.New("bad template"))
	configErr := notificationEmailConfigErr(errors.New("missing email service"))
	deliveryErr := notificationEmailDeliveryErr(errors.New("smtp timeout"))

	require.True(t, shouldFallbackNotificationEmail(templateErr))
	require.True(t, shouldFallbackNotificationEmail(configErr))
	require.False(t, shouldFallbackNotificationEmail(deliveryErr))
	require.True(t, isNotificationEmailDeliveryError(deliveryErr))
	require.False(t, isNotificationEmailDeliveryError(templateErr))
	require.False(t, shouldFallbackNotificationEmail(nil))
}

func TestEmailQueueTasksPreserveLocaleHints(t *testing.T) {
	queue := email.NewEmailQueueServiceForTest(2)
	require.NoError(t, queue.EnqueueVerifyCode("user@example.com", "Sub2API", "zh-CN"))
	require.NoError(t, queue.EnqueuePasswordReset("user@example.com", "Sub2API", "https://example.com/reset", "en-US"))

	verifyTask := <-queue.TaskChan()
	require.Equal(t, email.TaskTypeVerifyCode, verifyTask.TaskType)
	require.Equal(t, "zh-CN", verifyTask.Locale)

	resetTask := <-queue.TaskChan()
	require.Equal(t, email.TaskTypePasswordReset, resetTask.TaskType)
	require.Equal(t, "en-US", resetTask.Locale)
}

func TestOpsScheduledReportDeliverySourceIDIncludesReportIdentity(t *testing.T) {
	report := &opsScheduledReport{Name: "日报", ReportType: "daily_summary", Schedule: "0 9 * * *"}
	sourceID := opsScheduledReportDeliverySourceID(report)
	require.Contains(t, sourceID, "daily_summary")
	require.Contains(t, sourceID, "日报")
	require.Contains(t, sourceID, "0 9 * * *")
	require.NotEqual(t, sourceID, opsScheduledReportDeliverySourceID(&opsScheduledReport{Name: "周报", ReportType: "weekly_summary", Schedule: "0 9 * * 1"}))
	require.Equal(t, "scheduled_report", opsScheduledReportDeliverySourceID(nil))
}

func TestNotificationEmailUnsubscribeOnlyAllowsOptionalEvents(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	token, err := svc.createUnsubscribeToken(ctx, "User@Example.com", NotificationEmailEventBalanceLow)
	require.NoError(t, err)
	result, err := svc.Unsubscribe(ctx, token)
	require.NoError(t, err)
	require.True(t, result.Done)
	require.Equal(t, NotificationEmailEventBalanceLow, result.Event)
	unsubscribed, err := svc.IsUnsubscribed(ctx, "user@example.com", NotificationEmailEventBalanceLow)
	require.NoError(t, err)
	require.True(t, unsubscribed)

	transactionalToken, err := svc.createUnsubscribeToken(ctx, "user@example.com", NotificationEmailEventBalanceRechargeSuccess)
	require.NoError(t, err)
	_, err = svc.Unsubscribe(ctx, transactionalToken)
	require.Error(t, err)
	require.Contains(t, err.Error(), "transactional")

	authToken, err := svc.createUnsubscribeToken(ctx, "user@example.com", NotificationEmailEventAuthVerifyCode)
	require.NoError(t, err)
	_, err = svc.Unsubscribe(ctx, authToken)
	require.Error(t, err)
	require.Contains(t, err.Error(), "transactional")
}

func TestNotificationEmailLocaleMemoryNormalizesAcceptLanguage(t *testing.T) {
	ctx := context.Background()
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)

	svc.RememberRecipientLocale(ctx, 42, "User@Example.com", "zh-CN,zh;q=0.9,en;q=0.8")
	require.Equal(t, "zh", svc.ResolveRecipientLocale(ctx, 42, "user@example.com"))
	require.Equal(t, "zh", svc.ResolveRecipientLocale(ctx, 0, "user@example.com"))
}

func TestNotificationEmailDeliveryKeyUsesShortStableHash(t *testing.T) {
	key := notificationEmailDeliveryKey(
		NotificationEmailEventSubscriptionExpiryReminder,
		"user_subscription",
		"1234567890",
		"User@Example.com",
		"7d",
	)
	require.NotEmpty(t, key)
	require.LessOrEqual(t, len(key), 100)
	require.True(t, strings.HasPrefix(key, notificationEmailDeliveryKeyPrefix+"v2:"))
	require.Equal(t, key, notificationEmailDeliveryKey(
		NotificationEmailEventSubscriptionExpiryReminder,
		"user_subscription",
		"1234567890",
		"user@example.com",
		"7d",
	))
	require.NotEqual(t, key, notificationEmailDeliveryKey(
		NotificationEmailEventSubscriptionExpiryReminder,
		"user_subscription",
		"1234567890",
		"user@example.com",
		"3d",
	))

	legacyKey := legacyNotificationEmailDeliveryKey(
		NotificationEmailEventSubscriptionExpiryReminder,
		"user_subscription",
		"1234567890",
		"user@example.com",
		"7d",
	)
	require.Greater(t, len(legacyKey), 100)
}

func TestNotificationEmailPreferenceKeyUsesShortStableHashAndReadsLegacyKey(t *testing.T) {
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	svc := NewNotificationEmailService(repo, nil)

	key := notificationEmailPreferenceKey(NotificationEmailEventSubscriptionExpiryReminder, "User@Example.com")
	require.NotEmpty(t, key)
	require.LessOrEqual(t, len(key), 100)
	require.True(t, strings.HasPrefix(key, notificationEmailPreferenceKeyPrefix+"v2:"))
	require.Equal(t, key, notificationEmailPreferenceKey(NotificationEmailEventSubscriptionExpiryReminder, "user@example.com"))

	legacyKey := legacyNotificationEmailPreferenceKey(NotificationEmailEventSubscriptionExpiryReminder, "user@example.com")
	require.Greater(t, len(legacyKey), 100)
	require.NoError(t, repo.Set(ctx, legacyKey, "unsubscribed"))

	unsubscribed, err := svc.IsUnsubscribed(ctx, "User@Example.com", NotificationEmailEventSubscriptionExpiryReminder)
	require.NoError(t, err)
	require.True(t, unsubscribed)
}

func TestNotificationEmailSendDeduplicatesSubscriptionExpiryReminder(t *testing.T) {
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	smtpServer := startNotificationEmailTestSMTPServer(t)
	require.NoError(t, repo.SetMultiple(ctx, smtpServer.settings()))

	emailSvc := NewEmailService(repo, nil)
	svc := NewNotificationEmailService(repo, emailSvc)
	input := NotificationEmailSendInput{
		Event:          NotificationEmailEventSubscriptionExpiryReminder,
		RecipientEmail: "User@Example.com",
		RecipientName:  "User",
		UserID:         42,
		SourceType:     "user_subscription",
		SourceID:       "1234567890",
		ReminderKey:    "7d",
		Variables: map[string]string{
			"subscription_group": "Codex",
			"expiry_time":        "2026-05-27 12:00",
			"days_remaining":     "7",
		},
	}

	require.NoError(t, svc.Send(ctx, input))
	require.Equal(t, int64(1), smtpServer.messageCount())

	key := notificationEmailDeliveryKey(input.Event, input.SourceType, input.SourceID, input.RecipientEmail, input.ReminderKey)
	require.LessOrEqual(t, len(key), 100)
	_, err := repo.GetValue(ctx, key)
	require.NoError(t, err)

	require.NoError(t, svc.Send(ctx, input))
	require.Equal(t, int64(1), smtpServer.messageCount())
}

func TestNotificationEmailSendRespectsLegacyDeliveryKey(t *testing.T) {
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	svc := NewNotificationEmailService(repo, nil)
	input := NotificationEmailSendInput{
		Event:          NotificationEmailEventSubscriptionExpiryReminder,
		RecipientEmail: "user@example.com",
		SourceType:     "user_subscription",
		SourceID:       "1234567890",
		ReminderKey:    "7d",
	}
	legacyKey := legacyNotificationEmailDeliveryKey(input.Event, input.SourceType, input.SourceID, input.RecipientEmail, input.ReminderKey)
	require.NoError(t, repo.Set(ctx, legacyKey, "sent"))

	require.NoError(t, svc.Send(ctx, input))
}

func TestNotificationEmailSubsiteApplicationApproved_TemplatesAndIdempotency(t *testing.T) {
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	smtpServer := startNotificationEmailTestSMTPServer(t)
	require.NoError(t, repo.SetMultiple(ctx, smtpServer.settings()))
	require.NoError(t, repo.Set(ctx, SettingKeySiteName, "Kedaya Main"))
	require.NoError(t, repo.Set(ctx, SettingKeyFrontendURL, "https://main.example.com"))

	emailSvc := NewEmailService(repo, nil)
	svc := NewNotificationEmailService(repo, emailSvc)

	// 1. Registered as non-optional transactional event under "subsite" category
	var found *NotificationEmailEventInfo
	for _, info := range svc.ListEventInfos() {
		if info.Event == NotificationEmailEventSubsiteApplicationApproved {
			cp := info
			found = &cp
			break
		}
	}
	require.NotNil(t, found)
	require.False(t, found.Optional)
	require.Equal(t, "subsite", found.Category)
	for _, ph := range []string{"subsite_name", "approved_at", "review_note", "review_note_display", "console_url", "console_link_display"} {
		require.Contains(t, found.Placeholders, ph)
	}

	// 2. Transactional event cannot be unsubscribed
	token, err := svc.createUnsubscribeToken(ctx, "owner@example.com", NotificationEmailEventSubsiteApplicationApproved)
	require.NoError(t, err)
	_, err = svc.Unsubscribe(ctx, token)
	require.Error(t, err)
	require.Contains(t, err.Error(), "transactional")

	// 3. Official zh & en templates render cleanly without leftover placeholders and escape HTML
	for _, tc := range []struct {
		locale          string
		expectSubj      string
		expectAutoGuide string
	}{
		{"zh", "开通申请已通过", "无需二次人工审核"},
		{"en", "has been approved", "no additional manual approval"},
	} {
		preview, pErr := svc.PreviewTemplate(ctx, NotificationEmailPreviewInput{
			Event:  NotificationEmailEventSubsiteApplicationApproved,
			Locale: tc.locale,
			Variables: map[string]string{
				"subsite_name": `<script>alert(1)</script>猫盒ai`,
				"review_note":  `<b>欢迎</b>上线`,
				"console_url":  "javascript:alert(1)",
			},
		})
		require.NoError(t, pErr)
		require.Contains(t, preview.Subject, tc.expectSubj)
		require.Contains(t, preview.HTML, tc.expectAutoGuide)
		require.Contains(t, preview.HTML, `&lt;script&gt;alert(1)&lt;/script&gt;猫盒ai`)
		require.Contains(t, preview.HTML, `&lt;b&gt;欢迎&lt;/b&gt;上线`)
		require.NotContains(t, preview.HTML, `javascript:alert(1)`)
		require.NotContains(t, preview.HTML, "{{")
	}

	// 4. Runtime variables never leak preview sample values
	runtimeVars := svc.runtimeVariables(ctx, NotificationEmailEventSubsiteApplicationApproved, "zh", NotificationEmailSendInput{
		RecipientEmail: "owner@example.com",
		RecipientName:  "Alice",
	})
	require.Equal(t, "none", runtimeVars["review_note_display"])
	require.Equal(t, "none", runtimeVars["console_link_display"])
	require.Empty(t, runtimeVars["subsite_name"])
	require.Empty(t, runtimeVars["review_note"])
	require.Empty(t, runtimeVars["console_url"])

	// 5. Idempotent delivery ledger deduplicates duplicate sends for the same application ID
	svc.RememberRecipientLocale(ctx, 88, "owner@example.com", "zh-CN")
	ok1 := emailSvc.SendSubsiteApplicationApprovedNotice(ctx, email.SubsiteApplicationApprovedEmailInput{
		ApplicationID:  42,
		UserID:         88,
		RecipientEmail: "owner@example.com",
		RecipientName:  "Alice",
		SubsiteName:    "猫盒ai",
		ReviewNote:     "欢迎加入",
	})
	require.True(t, ok1)
	require.Equal(t, int64(1), smtpServer.messageCount())
	body := smtpServer.lastMessageBody(t)
	require.Contains(t, body, "猫盒ai")
	require.Contains(t, body, "欢迎加入")
	require.Contains(t, body, "https://main.example.com/subsite-admin")

	// Second send with same application ID is skipped by delivery ledger
	ok2 := emailSvc.SendSubsiteApplicationApprovedNotice(ctx, email.SubsiteApplicationApprovedEmailInput{
		ApplicationID:  42,
		UserID:         88,
		RecipientEmail: "owner@example.com",
		RecipientName:  "Alice",
		SubsiteName:    "猫盒ai",
	})
	require.True(t, ok2)
	require.Equal(t, int64(1), smtpServer.messageCount())
}

func TestNotificationEmailSubsiteApplicationApproved_FallbackLocaleAndLedgerDeduplication(t *testing.T) {
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	smtpServer := startNotificationEmailTestSMTPServer(t)
	require.NoError(t, repo.SetMultiple(ctx, smtpServer.settings()))
	require.NoError(t, repo.Set(ctx, SettingKeySiteName, "Kedaya Main"))
	require.NoError(t, repo.Set(ctx, SettingKeyFrontendURL, "https://main.example.com"))

	// Poison the stored English template so NotificationEmailService.Send fails during rendering
	// before its ledger check and falls back to the built-in template.
	require.NoError(t, repo.Set(ctx,
		notificationEmailTemplateKey(NotificationEmailEventSubsiteApplicationApproved, "en"),
		`{"subject":"Broken {{unsupported_key}}","html":"<p>{{unsupported_key}}</p>"}`,
	))

	emailSvc := NewEmailService(repo, nil)
	svc := NewNotificationEmailService(repo, emailSvc)
	svc.RememberRecipientLocale(ctx, 99, "en-owner@example.com", "en-US")

	// 1. Empty input.Locale preserves remembered English locale in fallback and records delivery key
	ok1 := emailSvc.SendSubsiteApplicationApprovedNotice(ctx, email.SubsiteApplicationApprovedEmailInput{
		ApplicationID:  501,
		UserID:         99,
		RecipientEmail: "en-owner@example.com",
		RecipientName:  "Bob",
		SubsiteName:    "Alpha Partner",
		ReviewNote:     "Welcome aboard",
	})
	require.True(t, ok1)
	require.Equal(t, int64(1), smtpServer.messageCount())
	body := smtpServer.lastMessageBody(t)
	require.Contains(t, body, "has been approved")
	require.NotContains(t, body, "开通申请已通过")

	// 2. Retrying the same application ID while template stays invalid is deduplicated by the ledger
	ok2 := emailSvc.SendSubsiteApplicationApprovedNotice(ctx, email.SubsiteApplicationApprovedEmailInput{
		ApplicationID:  501,
		UserID:         99,
		RecipientEmail: "en-owner@example.com",
		RecipientName:  "Bob",
		SubsiteName:    "Alpha Partner",
	})
	require.True(t, ok2)
	require.Equal(t, int64(1), smtpServer.messageCount())

	// 3. Legacy delivery key also prevents duplicate fallback sends
	legacyKey := legacyNotificationEmailDeliveryKey(
		NotificationEmailEventSubsiteApplicationApproved,
		"subsite_application_approved",
		"502",
		"en-owner@example.com",
		"",
	)
	require.NoError(t, repo.Set(ctx, legacyKey, "sent"))
	ok3 := emailSvc.SendSubsiteApplicationApprovedNotice(ctx, email.SubsiteApplicationApprovedEmailInput{
		ApplicationID:  502,
		UserID:         99,
		RecipientEmail: "en-owner@example.com",
		RecipientName:  "Bob",
		SubsiteName:    "Legacy Partner",
	})
	require.True(t, ok3)
	require.Equal(t, int64(1), smtpServer.messageCount())

	// 4. Receipt recording failure after SMTP succeeds still returns true without failing delivery
	failWriteRepo := &failReceiptSettingRepo{SettingRepository: repo, failPrefix: notificationEmailDeliveryKeyPrefix}
	failEmailSvc := NewEmailService(failWriteRepo, nil)
	_ = NewNotificationEmailService(failWriteRepo, failEmailSvc)
	ok4 := failEmailSvc.SendSubsiteApplicationApprovedNotice(ctx, email.SubsiteApplicationApprovedEmailInput{
		ApplicationID:  503,
		UserID:         99,
		RecipientEmail: "en-owner@example.com",
		RecipientName:  "Bob",
		SubsiteName:    "ReceiptFail Partner",
	})
	require.True(t, ok4)
	require.Equal(t, int64(2), smtpServer.messageCount())
}

type failReceiptSettingRepo struct {
	SettingRepository
	failPrefix string
}

func (r *failReceiptSettingRepo) Set(ctx context.Context, key, value string) error {
	if strings.HasPrefix(key, r.failPrefix) {
		return errors.New("simulated receipt write failure")
	}
	return r.SettingRepository.Set(ctx, key, value)
}

type notificationEmailMemorySettingRepo struct {
	mu     sync.RWMutex
	values map[string]string
}

func newNotificationEmailMemorySettingRepo() *notificationEmailMemorySettingRepo {
	return &notificationEmailMemorySettingRepo{values: make(map[string]string)}
}

func (r *notificationEmailMemorySettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	value, ok := r.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: value}, nil
}

func (r *notificationEmailMemorySettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	setting, err := r.Get(ctx, key)
	if err != nil {
		return "", err
	}
	return setting.Value, nil
}

func (r *notificationEmailMemorySettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = value
	return nil
}

func (r *notificationEmailMemorySettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (r *notificationEmailMemorySettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, value := range settings {
		r.values[key] = value
	}
	return nil
}

func (r *notificationEmailMemorySettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.values))
	for key, value := range r.values {
		out[key] = value
	}
	return out, nil
}

func (r *notificationEmailMemorySettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.values[key]; !ok {
		return ErrSettingNotFound
	}
	delete(r.values, key)
	return nil
}

func TestNotificationEmailMemorySettingRepoSatisfiesInterface(t *testing.T) {
	var _ SettingRepository = (*notificationEmailMemorySettingRepo)(nil)
	require.False(t, strings.Contains(notificationEmailPreferenceKey(NotificationEmailEventBalanceLow, "User@Example.com"), "User@Example.com"))
}

type prunableNotificationEmailSettingRepo struct {
	*notificationEmailMemorySettingRepo
	mu         sync.Mutex
	setCalls   int
	updatedAt  map[string]time.Time
	pruneCalls []struct {
		prefix    string
		olderThan time.Time
		limit     int
	}
}

func newPrunableNotificationEmailSettingRepo() *prunableNotificationEmailSettingRepo {
	return &prunableNotificationEmailSettingRepo{
		notificationEmailMemorySettingRepo: newNotificationEmailMemorySettingRepo(),
		updatedAt:                          make(map[string]time.Time),
	}
}

func (r *prunableNotificationEmailSettingRepo) Set(ctx context.Context, key, value string) error {
	r.mu.Lock()
	r.setCalls++
	r.updatedAt[key] = time.Now().UTC()
	r.mu.Unlock()
	return r.notificationEmailMemorySettingRepo.Set(ctx, key, value)
}

func (r *prunableNotificationEmailSettingRepo) PruneExpiredByKeyPrefix(_ context.Context, prefix string, olderThan time.Time, limit int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneCalls = append(r.pruneCalls, struct {
		prefix    string
		olderThan time.Time
		limit     int
	}{prefix: prefix, olderThan: olderThan, limit: limit})

	r.notificationEmailMemorySettingRepo.mu.Lock()
	defer r.notificationEmailMemorySettingRepo.mu.Unlock()
	var deleted int64
	for key := range r.values {
		if int(deleted) >= limit {
			break
		}
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if ts, ok := r.updatedAt[key]; ok && ts.Before(olderThan) {
			delete(r.values, key)
			delete(r.updatedAt, key)
			deleted++
		}
	}
	return deleted, nil
}

func TestNotificationEmailService_RememberRecipientLocaleSkipsRedundantWrites(t *testing.T) {
	ctx := context.Background()
	repo := newPrunableNotificationEmailSettingRepo()
	svc := NewNotificationEmailService(repo, nil)

	// First call writes both user and email locale keys.
	svc.RememberRecipientLocale(ctx, 42, "User@Example.com", "zh-CN,zh;q=0.9")
	require.Equal(t, 2, repo.setCalls)
	require.Equal(t, "zh", svc.ResolveRecipientLocale(ctx, 42, "user@example.com"))

	// Repeating the same normalized locale produces zero redundant writes.
	svc.RememberRecipientLocale(ctx, 42, "user@example.com", "zh-Hans")
	require.Equal(t, 2, repo.setCalls)

	// Switching locale updates both keys cleanly.
	svc.RememberRecipientLocale(ctx, 42, "user@example.com", "en-US")
	require.Equal(t, 4, repo.setCalls)
	require.Equal(t, "en", svc.ResolveRecipientLocale(ctx, 42, "user@example.com"))
}

func TestNotificationEmailService_PruneExpiredDeliveryRecordsPreservesActiveAndLocales(t *testing.T) {
	ctx := context.Background()
	repo := newPrunableNotificationEmailSettingRepo()
	svc := NewNotificationEmailService(repo, nil)

	require.Equal(t, 14*24*time.Hour, notificationEmailDeliveryRetention)

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	expiredAt := now.Add(-notificationEmailDeliveryRetention - time.Hour)
	stale30dAt := now.Add(-30 * 24 * time.Hour)
	recentAt := now.Add(-10 * 24 * time.Hour)

	expiredDeliveryKey := notificationEmailDeliveryKey(NotificationEmailEventBalanceLow, "user", "1", "a@example.com", "old")
	stale30dDeliveryKey := notificationEmailDeliveryKey(NotificationEmailEventSubscriptionExpiryReminder, "sub", "99", "a@example.com", "7d")
	recentDeliveryKey := notificationEmailDeliveryKey(NotificationEmailEventBalanceLow, "user", "1", "a@example.com", "recent")
	localeUserKey := notificationEmailLocaleUserKeyPrefix + "1"
	localeEmailKey := notificationEmailLocaleEmailKeyPrefix + notificationEmailHash("a@example.com")
	prefKey := notificationEmailPreferenceKey(NotificationEmailEventBalanceLow, "a@example.com")

	repo.values[expiredDeliveryKey] = expiredAt.Format(time.RFC3339Nano)
	repo.updatedAt[expiredDeliveryKey] = expiredAt
	repo.values[stale30dDeliveryKey] = stale30dAt.Format(time.RFC3339Nano)
	repo.updatedAt[stale30dDeliveryKey] = stale30dAt
	repo.values[recentDeliveryKey] = recentAt.Format(time.RFC3339Nano)
	repo.updatedAt[recentDeliveryKey] = recentAt
	repo.values[localeUserKey] = "zh"
	repo.updatedAt[localeUserKey] = expiredAt
	repo.values[localeEmailKey] = "zh"
	repo.updatedAt[localeEmailKey] = expiredAt
	repo.values[prefKey] = "unsubscribed"
	repo.updatedAt[prefKey] = expiredAt

	pruned, err := svc.PruneExpiredDeliveryRecords(ctx, now)
	require.NoError(t, err)
	require.Equal(t, int64(2), pruned)
	require.Len(t, repo.pruneCalls, 1)
	require.Equal(t, notificationEmailDeliveryKeyPrefix, repo.pruneCalls[0].prefix)
	require.Equal(t, now.Add(-14*24*time.Hour), repo.pruneCalls[0].olderThan)

	// Expired (>14d) delivery receipts removed (including 30d renewal cycle); recent dedup receipt, user locales, and unsubscribe preference preserved.
	require.NotContains(t, repo.values, expiredDeliveryKey)
	require.NotContains(t, repo.values, stale30dDeliveryKey)
	require.Contains(t, repo.values, recentDeliveryKey)
	require.Contains(t, repo.values, localeUserKey)
	require.Contains(t, repo.values, localeEmailKey)
	require.Contains(t, repo.values, prefKey)
}

func TestNotificationEmailService_SubsiteBlankNameAndExternalRechargeURL(t *testing.T) {
	repo := newNotificationEmailMemorySettingRepo()
	repo.values[SettingKeySiteName] = "Main Secret Brand"
	repo.values[SettingKeyFrontendURL] = "https://main.example.com"
	repo.values[SettingKeyAPIBaseURL] = "https://api.main.example.com"

	svc := NewNotificationEmailService(repo, nil)
	subCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
		ID:           77,
		Status:       SubsiteStatusActive,
		Domain:       "brand.partner.test",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "",
	})

	vars := svc.runtimeVariables(subCtx, NotificationEmailEventBalanceLow, notificationEmailLocaleChinese, NotificationEmailSendInput{
		Event:          NotificationEmailEventBalanceLow,
		RecipientEmail: "u@partner.test",
		Variables: map[string]string{
			"current_balance": "1.00",
			"threshold":       "5.00",
			"recharge_url":    "https://shop.main.example.com/pay",
		},
	})
	require.Equal(t, "brand.partner.test", vars["site_name"], "blank subsite site_name must fall back to subsite host, not main brand")
	require.Equal(t, "https://brand.partner.test/purchase", vars["recharge_url"], "external main-site recharge URL must not leak to subsite users")
}

type notificationEmailTestSMTPServer struct {
	listener      net.Listener
	wg            sync.WaitGroup
	conns         atomic.Int64
	messages      atomic.Int64
	messageMu     sync.Mutex
	messageBodies []string
}

func startNotificationEmailTestSMTPServer(t *testing.T) *notificationEmailTestSMTPServer {
	t.Helper()
	// 生产默认拒绝回环目标；这里放行是为了让测试能连本机的假 SMTP，结束后恢复原值避免污染同包后续用例。
	prev := email.SMTPAllowPrivateTargetsFlag.Load()
	email.SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { email.SetSMTPAllowPrivateTargetsForTest(prev) })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &notificationEmailTestSMTPServer{listener: listener}
	server.wg.Add(1)
	go server.serve()
	t.Cleanup(server.close)
	return server
}

func (s *notificationEmailTestSMTPServer) port() int {
	_, portStr, _ := net.SplitHostPort(s.listener.Addr().String())
	p, _ := strconv.Atoi(portStr)
	return p
}

func (s *notificationEmailTestSMTPServer) settings() map[string]string {
	host, port, _ := net.SplitHostPort(s.listener.Addr().String())
	return map[string]string{
		SettingKeySMTPHost:     host,
		SettingKeySMTPPort:     port,
		SettingKeySMTPUsername: "user",
		SettingKeySMTPPassword: "password",
		SettingKeySMTPFrom:     "noreply@example.com",
		SettingKeySMTPFromName: "Sub2API",
		SettingKeySMTPUseTLS:   "false",
	}
}

func (s *notificationEmailTestSMTPServer) messageCount() int64 {
	return s.messages.Load()
}

func (s *notificationEmailTestSMTPServer) lastMessage() string {
	s.messageMu.Lock()
	defer s.messageMu.Unlock()
	if len(s.messageBodies) == 0 {
		return ""
	}
	return s.messageBodies[len(s.messageBodies)-1]
}

func (s *notificationEmailTestSMTPServer) lastMessageBody(t *testing.T) string {
	t.Helper()

	message, err := mail.ReadMessage(strings.NewReader(s.lastMessage()))
	require.NoError(t, err)

	if mediaType, params, err := mime.ParseMediaType(message.Header.Get("Content-Type")); err == nil &&
		strings.HasPrefix(strings.ToLower(mediaType), "multipart/") && params["boundary"] != "" {
		mr := multipart.NewReader(message.Body, params["boundary"])
		var fallback string
		for {
			part, nextErr := mr.NextPart()
			if errors.Is(nextErr, io.EOF) {
				break
			}
			require.NoError(t, nextErr)
			partBytes, readErr := io.ReadAll(part)
			require.NoError(t, readErr)
			partType, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
			if strings.EqualFold(partType, "text/html") {
				return string(partBytes)
			}
			if fallback == "" {
				fallback = string(partBytes)
			}
		}
		return fallback
	}

	bodyReader := io.Reader(message.Body)
	if strings.EqualFold(message.Header.Get("Content-Transfer-Encoding"), "quoted-printable") {
		bodyReader = quotedprintable.NewReader(message.Body)
	}
	body, err := io.ReadAll(bodyReader)
	require.NoError(t, err)
	return string(body)
}

func (s *notificationEmailTestSMTPServer) close() {
	_ = s.listener.Close()
	s.wg.Wait()
}

func (s *notificationEmailTestSMTPServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.handleConn(conn)
	}
}

func (s *notificationEmailTestSMTPServer) handleConn(conn net.Conn) {
	s.conns.Add(1)
	defer func() { _ = conn.Close() }()
	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	writeLine := func(line string) bool {
		if _, err := rw.WriteString(line + "\r\n"); err != nil {
			return false
		}
		return rw.Flush() == nil
	}
	if !writeLine("220 localhost ESMTP") {
		return
	}
	for {
		line, err := rw.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimRight(line, "\r\n"))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			if _, err := rw.WriteString("250-localhost\r\n250 AUTH PLAIN\r\n"); err != nil {
				return
			}
			if err := rw.Flush(); err != nil {
				return
			}
		case strings.HasPrefix(cmd, "AUTH"):
			if !writeLine("235 2.7.0 Authentication successful") {
				return
			}
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			if !writeLine("250 2.1.0 OK") {
				return
			}
		case strings.HasPrefix(cmd, "RCPT TO:"):
			if !writeLine("250 2.1.5 OK") {
				return
			}
		case strings.HasPrefix(cmd, "DATA"):
			if !writeLine("354 End data with <CR><LF>.<CR><LF>") {
				return
			}
			var message strings.Builder
			for {
				dataLine, err := rw.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dataLine, "\r\n") == "." {
					break
				}
				_, _ = message.WriteString(dataLine)
			}
			s.messageMu.Lock()
			s.messageBodies = append(s.messageBodies, message.String())
			s.messageMu.Unlock()
			s.messages.Add(1)
			if !writeLine("250 2.0.0 OK") {
				return
			}
		case strings.HasPrefix(cmd, "QUIT"):
			_ = writeLine("221 2.0.0 Bye")
			return
		default:
			if !writeLine("250 OK") {
				return
			}
		}
	}
}
