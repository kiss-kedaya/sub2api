package admin

import (
	"html"
	"log/slog"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"

	"github.com/gin-gonic/gin"
)

// TestSMTPRequest 测试SMTP或Cloudflare邮件通道连接请求
type TestSMTPRequest struct {
	RelayID             string `json:"relay_id"`
	Provider            string `json:"provider"`
	CloudflareAccountID string `json:"cloudflare_account_id"`
	SMTPHost            string `json:"smtp_host"`
	SMTPPort            int    `json:"smtp_port"`
	SMTPUsername        string `json:"smtp_username"`
	SMTPPassword        string `json:"smtp_password"`
	SMTPFrom            string `json:"smtp_from_email"`
	SMTPUseTLS          *bool  `json:"smtp_use_tls"`
}

func resolveSMTPUseTLS(requested *bool, savedConfig *service.SMTPConfig) bool {
	if requested != nil {
		return *requested
	}
	return savedConfig != nil && savedConfig.UseTLS
}

func (h *SettingHandler) loadSavedSMTPConfigForTest(c *gin.Context, relayID string) *service.SMTPConfig {
	if h == nil || h.emailService == nil {
		return nil
	}
	id := strings.TrimSpace(relayID)
	if id != "" && !strings.EqualFold(id, service.SMTPPrimaryRelayID) {
		if cfg, err := h.emailService.GetSavedSMTPRelayByID(c.Request.Context(), id); err == nil && cfg != nil {
			return cfg
		}
		return nil
	}
	if cfg, err := h.emailService.GetPrimarySMTPConfig(c.Request.Context()); err == nil && cfg != nil {
		return cfg
	}
	return nil
}

// TestSMTPConnection 测试SMTP或Cloudflare邮件通道连接
// POST /api/v1/admin/settings/test-smtp
func (h *SettingHandler) TestSMTPConnection(c *gin.Context) {
	var req TestSMTPRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	req.RelayID = strings.TrimSpace(req.RelayID)
	req.Provider = strings.TrimSpace(req.Provider)
	req.CloudflareAccountID = strings.TrimSpace(req.CloudflareAccountID)
	req.SMTPHost = strings.TrimSpace(req.SMTPHost)
	req.SMTPUsername = strings.TrimSpace(req.SMTPUsername)
	req.SMTPFrom = strings.TrimSpace(req.SMTPFrom)

	if !service.IsValidEmailRelayProvider(req.Provider) {
		response.BadRequest(c, "Invalid email relay provider")
		return
	}

	savedConfig := h.loadSavedSMTPConfigForTest(c, req.RelayID)
	provider := service.NormalizeEmailRelayProvider(req.Provider)
	if req.Provider == "" && savedConfig != nil {
		provider = service.NormalizeEmailRelayProvider(savedConfig.Provider)
	}

	if provider == service.EmailRelayProviderCloudflare {
		accountID := req.CloudflareAccountID
		if accountID == "" && savedConfig != nil && service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderCloudflare {
			accountID = strings.TrimSpace(savedConfig.AccountID)
		}
		sameOrigin := savedConfig != nil &&
			service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderCloudflare &&
			accountID != "" && strings.EqualFold(accountID, strings.TrimSpace(savedConfig.AccountID))
		password := strings.TrimSpace(req.SMTPPassword)
		if password == "" && savedConfig != nil && savedConfig.Password != "" {
			if !sameOrigin {
				response.BadRequest(c, "Cloudflare API token is required when changing provider or account ID")
				return
			}
			password = savedConfig.Password
		}
		if !service.IsValidCloudflareAccountID(accountID) {
			response.BadRequest(c, "Valid Cloudflare account ID is required")
			return
		}
		if password == "" {
			response.BadRequest(c, "Cloudflare API token is required")
			return
		}
		from := req.SMTPFrom
		if from == "" && savedConfig != nil {
			from = savedConfig.From
		}
		if err := service.ValidateSMTPNoCRLF(accountID, "", from, "", "", ""); err != nil {
			response.BadRequest(c, "Invalid Cloudflare email configuration")
			return
		}
		if h.emailService == nil {
			response.InternalError(c, "email service is not configured")
			return
		}
		config := &service.SMTPConfig{
			Provider:  service.EmailRelayProviderCloudflare,
			AccountID: accountID,
			Password:  password,
			From:      from,
		}
		if err := h.emailService.TestSMTPConnectionWithConfigContext(c.Request.Context(), config); err != nil {
			slog.Warn("admin_cloudflare_email_test_failed", "relay_id", req.RelayID, "error", err)
			response.BadRequest(c, service.CloudflareEmailPublicTestMessage(err))
			return
		}
		response.Success(c, gin.H{"message": "Cloudflare Email Service connection successful"})
		return
	}

	if req.SMTPHost == "" && savedConfig != nil && service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderSMTP {
		req.SMTPHost = savedConfig.Host
	}
	if req.SMTPPort <= 0 {
		if savedConfig != nil && service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderSMTP && savedConfig.Port > 0 {
			req.SMTPPort = savedConfig.Port
		} else {
			req.SMTPPort = 587
		}
	}
	sameSMTPOrigin := savedConfig != nil &&
		service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderSMTP &&
		service.SameSMTPOrigin(req.SMTPHost, req.SMTPPort, savedConfig.Host, savedConfig.Port)
	if req.SMTPUsername == "" && sameSMTPOrigin {
		req.SMTPUsername = savedConfig.Username
	}
	password := strings.TrimSpace(req.SMTPPassword)
	if password == "" && savedConfig != nil && savedConfig.Password != "" {
		if !sameSMTPOrigin {
			response.BadRequest(c, "SMTP password is required when changing SMTP host or port")
			return
		}
		password = savedConfig.Password
	}
	if req.SMTPHost == "" {
		response.BadRequest(c, "SMTP host is required")
		return
	}
	if err := service.ValidateSMTPNoCRLF(req.SMTPHost, req.SMTPUsername, "", "", "", ""); err != nil {
		response.BadRequest(c, "Invalid SMTP configuration")
		return
	}

	// 私网/环回/云元数据等出站目标一律拒绝：SMTP 测试等于一个任意 host:port
	// 的 TCP 探测原语。字面量与域名解析结果都校验，DNS 失败/超时按拒绝处理。
	if err := urlvalidator.ValidateOutboundHost(c.Request.Context(), req.SMTPHost, false); err != nil {
		slog.Warn("admin_smtp_target_blocked", "host", req.SMTPHost, "port", req.SMTPPort, "relay_id", req.RelayID)
		response.BadRequest(c, smtpTestPublicMessage(err))
		return
	}

	config := &service.SMTPConfig{
		Provider: service.EmailRelayProviderSMTP,
		Host:     req.SMTPHost,
		Port:     req.SMTPPort,
		Username: req.SMTPUsername,
		Password: password,
		UseTLS:   resolveSMTPUseTLS(req.SMTPUseTLS, savedConfig),
	}

	if h.emailService == nil {
		response.InternalError(c, "email service is not configured")
		return
	}

	err := h.emailService.TestSMTPConnectionWithConfigContext(c.Request.Context(), config)
	if err != nil {
		// 不回显原始错误：net/smtp 的错误串含 "<临时源端口>-><目标 host:port>"
		// 与 refused/timeout 细节，等于把服务端变成一个任意 host:port 的
		// 端口状态预言机。对外只给分类信息，细节只进服务端日志。
		slog.Warn("admin_smtp_test_failed",
			"host", config.Host, "port", config.Port, "relay_id", req.RelayID, "error", err)
		response.BadRequest(c, smtpTestPublicMessage(err))
		return
	}

	response.Success(c, gin.H{"message": "SMTP connection successful"})
}

// smtpTestPublicMessage 把内部错误压成对外可说的**单一**分类。
// 刻意不含主机名、端口、源端口，也不区分「策略拒绝 / 解析失败 / 拒绝连接 /
// 鉴权失败」——这些差异合起来就是内网 host:port 是否存在、是否开放的预言机。
func smtpTestPublicMessage(err error) string {
	_ = err
	return "SMTP connection test failed: unable to connect or authenticate"
}

// SendTestEmailRequest 发送测试邮件请求
type SendTestEmailRequest struct {
	RelayID             string `json:"relay_id"`
	Provider            string `json:"provider"`
	CloudflareAccountID string `json:"cloudflare_account_id"`
	Email               string `json:"email" binding:"required,email"`
	SMTPHost            string `json:"smtp_host"`
	SMTPPort            int    `json:"smtp_port"`
	SMTPUsername        string `json:"smtp_username"`
	SMTPPassword        string `json:"smtp_password"`
	SMTPFrom            string `json:"smtp_from_email"`
	SMTPFromName        string `json:"smtp_from_name"`
	SMTPUseTLS          *bool  `json:"smtp_use_tls"`
}

// SendTestEmail 发送测试邮件
// POST /api/v1/admin/settings/send-test-email
func (h *SettingHandler) SendTestEmail(c *gin.Context) {
	var req SendTestEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	req.RelayID = strings.TrimSpace(req.RelayID)
	req.Provider = strings.TrimSpace(req.Provider)
	req.CloudflareAccountID = strings.TrimSpace(req.CloudflareAccountID)
	req.SMTPHost = strings.TrimSpace(req.SMTPHost)
	req.SMTPUsername = strings.TrimSpace(req.SMTPUsername)
	req.SMTPFrom = strings.TrimSpace(req.SMTPFrom)
	req.SMTPFromName = strings.TrimSpace(req.SMTPFromName)

	if !service.IsValidEmailRelayProvider(req.Provider) {
		response.BadRequest(c, "Invalid email relay provider")
		return
	}

	savedConfig := h.loadSavedSMTPConfigForTest(c, req.RelayID)
	provider := service.NormalizeEmailRelayProvider(req.Provider)
	if req.Provider == "" && savedConfig != nil {
		provider = service.NormalizeEmailRelayProvider(savedConfig.Provider)
	}

	var config *service.SMTPConfig
	if provider == service.EmailRelayProviderCloudflare {
		accountID := req.CloudflareAccountID
		if accountID == "" && savedConfig != nil && service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderCloudflare {
			accountID = strings.TrimSpace(savedConfig.AccountID)
		}
		sameOrigin := savedConfig != nil &&
			service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderCloudflare &&
			accountID != "" && strings.EqualFold(accountID, strings.TrimSpace(savedConfig.AccountID))
		password := strings.TrimSpace(req.SMTPPassword)
		if password == "" && savedConfig != nil && savedConfig.Password != "" {
			if !sameOrigin {
				response.BadRequest(c, "Cloudflare API token is required when changing provider or account ID")
				return
			}
			password = savedConfig.Password
		}
		if req.SMTPFrom == "" && savedConfig != nil {
			req.SMTPFrom = savedConfig.From
		}
		if req.SMTPFromName == "" && savedConfig != nil {
			req.SMTPFromName = savedConfig.FromName
		}
		if (req.SMTPFrom == "" || req.SMTPFromName == "") && h.emailService != nil {
			if primary, err := h.emailService.GetPrimarySMTPConfig(c.Request.Context()); err == nil && primary != nil {
				if req.SMTPFrom == "" {
					req.SMTPFrom = primary.From
				}
				if req.SMTPFromName == "" {
					req.SMTPFromName = primary.FromName
				}
			}
		}
		if !service.IsValidCloudflareAccountID(accountID) {
			response.BadRequest(c, "Valid Cloudflare account ID is required")
			return
		}
		if password == "" {
			response.BadRequest(c, "Cloudflare API token is required")
			return
		}
		if req.SMTPFrom == "" {
			response.BadRequest(c, "From email address is required")
			return
		}
		if err := service.ValidateSMTPNoCRLF(accountID, "", req.SMTPFrom, req.SMTPFromName, req.Email, ""); err != nil {
			response.BadRequest(c, "Invalid Cloudflare email configuration")
			return
		}
		config = &service.SMTPConfig{
			Provider:  service.EmailRelayProviderCloudflare,
			AccountID: accountID,
			Password:  password,
			From:      req.SMTPFrom,
			FromName:  req.SMTPFromName,
		}
	} else {
		if req.SMTPHost == "" && savedConfig != nil && service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderSMTP {
			req.SMTPHost = savedConfig.Host
		}
		if req.SMTPPort <= 0 {
			if savedConfig != nil && service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderSMTP && savedConfig.Port > 0 {
				req.SMTPPort = savedConfig.Port
			} else {
				req.SMTPPort = 587
			}
		}
		sameOrigin := savedConfig != nil &&
			service.NormalizeEmailRelayProvider(savedConfig.Provider) == service.EmailRelayProviderSMTP &&
			service.SameSMTPOrigin(req.SMTPHost, req.SMTPPort, savedConfig.Host, savedConfig.Port)
		if req.SMTPUsername == "" && sameOrigin {
			req.SMTPUsername = savedConfig.Username
		}
		password := strings.TrimSpace(req.SMTPPassword)
		if password == "" && savedConfig != nil && savedConfig.Password != "" {
			if !sameOrigin {
				response.BadRequest(c, "SMTP password is required when changing SMTP host or port")
				return
			}
			password = savedConfig.Password
		}
		if req.SMTPFrom == "" && savedConfig != nil {
			req.SMTPFrom = savedConfig.From
		}
		if req.SMTPFromName == "" && savedConfig != nil {
			req.SMTPFromName = savedConfig.FromName
		}
		if req.SMTPHost == "" {
			response.BadRequest(c, "SMTP host is required")
			return
		}
		if err := service.ValidateSMTPNoCRLF(req.SMTPHost, req.SMTPUsername, req.SMTPFrom, req.SMTPFromName, req.Email, ""); err != nil {
			response.BadRequest(c, "Invalid SMTP configuration")
			return
		}

		// 私网/环回/云元数据等出站目标一律拒绝：SMTP 测试等于一个任意 host:port
		// 的 TCP 探测原语。字面量与域名解析结果都校验，DNS 失败/超时按拒绝处理。
		if err := urlvalidator.ValidateOutboundHost(c.Request.Context(), req.SMTPHost, false); err != nil {
			slog.Warn("admin_smtp_target_blocked", "host", req.SMTPHost, "port", req.SMTPPort, "relay_id", req.RelayID)
			response.BadRequest(c, smtpTestPublicMessage(err))
			return
		}

		config = &service.SMTPConfig{
			Provider: service.EmailRelayProviderSMTP,
			Host:     req.SMTPHost,
			Port:     req.SMTPPort,
			Username: req.SMTPUsername,
			Password: password,
			From:     req.SMTPFrom,
			FromName: req.SMTPFromName,
			UseTLS:   resolveSMTPUseTLS(req.SMTPUseTLS, savedConfig),
		}
	}

	siteName := h.settingService.GetSiteName(c.Request.Context())
	subject := "[" + siteName + "] Test Email"
	body := `
<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <style>
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; background-color: #f5f5f5; margin: 0; padding: 20px; }
        .container { max-width: 600px; margin: 0 auto; background-color: #ffffff; border-radius: 8px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.1); }
        .header { background: linear-gradient(135deg, #667eea 0%, #764ba2 100%); color: white; padding: 30px; text-align: center; }
        .content { padding: 40px 30px; text-align: center; }
        .success { color: #10b981; font-size: 48px; margin-bottom: 20px; }
        .footer { background-color: #f8f9fa; padding: 20px; text-align: center; color: #999; font-size: 12px; }
    </style>
</head>
<body>
    <div class="container">
        <div class="header">
            <h1>` + html.EscapeString(siteName) + `</h1>
        </div>
        <div class="content">
            <div class="success">✓</div>
            <h2>Email Configuration Successful!</h2>
            <p>This is a test email to verify your email delivery settings are working correctly.</p>
        </div>
        <div class="footer">
            <p>This is an automated test message.</p>
        </div>
    </div>
</body>
</html>
`

	if h.emailService == nil {
		response.InternalError(c, "email service is not configured")
		return
	}

	if err := h.emailService.SendEmailWithConfigContext(c.Request.Context(), config, req.Email, subject, body); err != nil {
		if config.Provider == service.EmailRelayProviderCloudflare {
			slog.Warn("admin_cloudflare_send_test_email_failed", "relay_id", req.RelayID, "error", err)
			response.BadRequest(c, service.CloudflareEmailPublicTestMessage(err))
			return
		}
		slog.Warn("admin_smtp_send_test_email_failed",
			"host", config.Host, "port", config.Port, "relay_id", req.RelayID, "error", err)
		response.BadRequest(c, smtpTestPublicMessage(err))
		return
	}

	response.Success(c, gin.H{"message": "Test email sent successfully"})
}

// ListEmailTemplates returns all editable notification email templates.
// GET /api/v1/admin/settings/email-templates
func (h *SettingHandler) ListEmailTemplates(c *gin.Context) {
	if h.notificationEmailService == nil {
		response.InternalError(c, "notification email service is not configured")
		return
	}
	events := h.notificationEmailService.ListEventInfos()
	templates, err := h.notificationEmailService.ListTemplates(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.EmailTemplateListResponse{
		Events:       emailTemplateEventOptionsToDTO(events),
		Locales:      h.notificationEmailService.SupportedLocales(),
		Templates:    emailTemplateSummariesToDTO(templates),
		Placeholders: emailTemplatePlaceholderUnion(events),
	})
}

// GetEmailTemplate returns one editable notification email template.
// GET /api/v1/admin/settings/email-templates/:event/:locale
func (h *SettingHandler) GetEmailTemplate(c *gin.Context) {
	if h.notificationEmailService == nil {
		response.InternalError(c, "notification email service is not configured")
		return
	}
	tmpl, err := h.notificationEmailService.GetTemplate(c.Request.Context(), c.Param("event"), c.Param("locale"))
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	response.Success(c, emailTemplateDetailToDTO(tmpl))
}

// UpdateEmailTemplate saves an override for one event/locale template.
// PUT /api/v1/admin/settings/email-templates/:event/:locale
func (h *SettingHandler) UpdateEmailTemplate(c *gin.Context) {
	if h.notificationEmailService == nil {
		response.InternalError(c, "notification email service is not configured")
		return
	}
	var req dto.UpdateEmailTemplateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	tmpl, err := h.notificationEmailService.UpdateTemplate(c.Request.Context(), c.Param("event"), c.Param("locale"), req.Subject, req.HTML)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	response.Success(c, emailTemplateDetailToDTO(tmpl))
}

// RestoreOfficialEmailTemplate removes an override and returns the built-in template.
// POST /api/v1/admin/settings/email-templates/:event/:locale/restore-official
func (h *SettingHandler) RestoreOfficialEmailTemplate(c *gin.Context) {
	if h.notificationEmailService == nil {
		response.InternalError(c, "notification email service is not configured")
		return
	}
	tmpl, err := h.notificationEmailService.RestoreOfficialTemplate(c.Request.Context(), c.Param("event"), c.Param("locale"))
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	response.Success(c, emailTemplateDetailToDTO(tmpl))
}

// PreviewEmailTemplate renders a template with safe sample variables without saving it.
// POST /api/v1/admin/settings/email-templates/preview
func (h *SettingHandler) PreviewEmailTemplate(c *gin.Context) {
	if h.notificationEmailService == nil {
		response.InternalError(c, "notification email service is not configured")
		return
	}
	var req dto.PreviewEmailTemplateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	preview, err := h.notificationEmailService.PreviewTemplate(c.Request.Context(), service.NotificationEmailPreviewInput{
		Event:     req.Event,
		Locale:    req.Locale,
		Subject:   req.Subject,
		HTML:      req.HTML,
		Variables: req.Variables,
	})
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	response.Success(c, dto.EmailTemplatePreviewResponse{Subject: preview.Subject, HTML: preview.HTML})
}

func emailTemplateEventOptionsToDTO(events []service.NotificationEmailEventInfo) []dto.EmailTemplateEventOption {
	items := make([]dto.EmailTemplateEventOption, 0, len(events))
	for _, event := range events {
		items = append(items, dto.EmailTemplateEventOption{
			Value:       event.Event,
			Label:       event.Label,
			Description: event.Description,
			Category:    event.Category,
			Optional:    event.Optional,
		})
	}
	return items
}

func emailTemplateSummariesToDTO(templates []service.NotificationEmailTemplate) []dto.EmailTemplateSummary {
	items := make([]dto.EmailTemplateSummary, 0, len(templates))
	for _, tmpl := range templates {
		items = append(items, dto.EmailTemplateSummary{
			Event:     tmpl.Event,
			Locale:    tmpl.Locale,
			Subject:   tmpl.Subject,
			IsCustom:  tmpl.IsCustom,
			UpdatedAt: emailTemplateUpdatedAt(tmpl),
		})
	}
	return items
}

func emailTemplateDetailToDTO(tmpl service.NotificationEmailTemplate) dto.EmailTemplateDetail {
	return dto.EmailTemplateDetail{
		Event:        tmpl.Event,
		Locale:       tmpl.Locale,
		Subject:      tmpl.Subject,
		HTML:         tmpl.HTML,
		IsCustom:     tmpl.IsCustom,
		UpdatedAt:    emailTemplateUpdatedAt(tmpl),
		Placeholders: tmpl.Placeholders,
	}
}

func emailTemplateUpdatedAt(tmpl service.NotificationEmailTemplate) string {
	if tmpl.UpdatedAt == nil {
		return ""
	}
	return tmpl.UpdatedAt.Format("2006-01-02T15:04:05Z07:00")
}

func emailTemplatePlaceholderUnion(events []service.NotificationEmailEventInfo) []string {
	seen := make(map[string]struct{})
	placeholders := make([]string, 0)
	for _, event := range events {
		for _, placeholder := range event.Placeholders {
			if _, ok := seen[placeholder]; ok {
				continue
			}
			seen[placeholder] = struct{}{}
			placeholders = append(placeholders, placeholder)
		}
	}
	return placeholders
}
