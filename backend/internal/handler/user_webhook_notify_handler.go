package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/notify"
	"github.com/Wei-Shaw/sub2api/internal/notify/webhook"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// UserWebhookNotifyHandler exposes per-user Feishu & WeCom robot notification settings.
// Webhook URLs and signing secrets are write-only from the client's perspective:
// reads return only boolean configuration flags, never plaintext or ciphertext.
type UserWebhookNotifyHandler struct {
	service        *notify.UserWebhookService
	config         *config.Config
	settingService *service.SettingService
}

// NewUserWebhookNotifyHandler constructs the personal webhook channel handler.
func NewUserWebhookNotifyHandler(webhookService *notify.UserWebhookService, cfg *config.Config) *UserWebhookNotifyHandler {
	return &UserWebhookNotifyHandler{
		service: webhookService,
		config:  cfg,
	}
}

// SetSettingService wires the admin feature toggles for both HTTP gating and runtime hub delivery.
func (h *UserWebhookNotifyHandler) SetSettingService(settingService *service.SettingService) {
	if h == nil {
		return
	}
	h.settingService = settingService
	if h.service != nil && settingService != nil {
		h.service.SetChannelEnabledChecker(webhook.ProviderFeishu, settingService.IsFeishuNotifyEnabled)
		h.service.SetChannelEnabledChecker(webhook.ProviderWeCom, settingService.IsWeComNotifyEnabled)
	}
}

func (h *UserWebhookNotifyHandler) isChannelFeatureEnabled(c *gin.Context, channelType string) (bool, error) {
	if h == nil || h.settingService == nil {
		return true, nil
	}
	switch channelType {
	case webhook.ProviderFeishu:
		return h.settingService.IsFeishuNotifyEnabled(c.Request.Context())
	case webhook.ProviderWeCom:
		return h.settingService.IsWeComNotifyEnabled(c.Request.Context())
	default:
		return false, nil
	}
}

func (h *UserWebhookNotifyHandler) ensureChannelEnabled(c *gin.Context, channelType string) bool {
	enabled, err := h.isChannelFeatureEnabled(c, channelType)
	if err != nil {
		response.ErrorFrom(c, err)
		return false
	}
	if !enabled {
		switch channelType {
		case webhook.ProviderFeishu:
			response.ErrorWithDetails(c, http.StatusForbidden, "Feishu bot notifications are disabled", "FEISHU_NOTIFY_DISABLED", nil)
		case webhook.ProviderWeCom:
			response.ErrorWithDetails(c, http.StatusForbidden, "WeCom bot notifications are disabled", "WECOM_NOTIFY_DISABLED", nil)
		default:
			response.ErrorWithDetails(c, http.StatusForbidden, "Notification channel is disabled", "NOTIFY_CHANNEL_DISABLED", nil)
		}
		return false
	}
	return true
}

func parseChannelParam(c *gin.Context) (string, bool) {
	ch := strings.ToLower(strings.TrimSpace(c.Param("channel")))
	if !webhook.IsSupportedProvider(ch) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Unsupported notification channel", "INVALID_NOTIFY_CHANNEL", nil)
		return "", false
	}
	return ch, true
}

// ListChannels returns configuration statuses for all globally enabled personal webhook channels.
// GET /api/v1/user/notify-channels
func (h *UserWebhookNotifyHandler) ListChannels(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	feishuEnabled, err := h.isChannelFeatureEnabled(c, webhook.ProviderFeishu)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	wecomEnabled, err := h.isChannelFeatureEnabled(c, webhook.ProviderWeCom)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if !feishuEnabled && !wecomEnabled {
		response.ErrorWithDetails(c, http.StatusForbidden, "Webhook bot notifications are disabled", "NOTIFY_CHANNELS_DISABLED", nil)
		return
	}

	statuses, err := h.service.ListStatuses(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	filtered := make([]notify.UserWebhookChannelStatus, 0, len(statuses))
	for _, st := range statuses {
		if st.ChannelType == webhook.ProviderFeishu && !feishuEnabled {
			continue
		}
		if st.ChannelType == webhook.ProviderWeCom && !wecomEnabled {
			continue
		}
		filtered = append(filtered, st)
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"channels": filtered}})
}

// UpdateChannel creates, updates, or clears one personal webhook channel.
// PUT /api/v1/user/notify-channels/:channel
func (h *UserWebhookNotifyHandler) UpdateChannel(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	channelType, ok := parseChannelParam(c)
	if !ok {
		return
	}
	if !h.ensureChannelEnabled(c, channelType) {
		return
	}

	var req struct {
		WebhookURL  *string `json:"webhook_url"`
		Secret      *string `json:"secret"`
		ClearSecret bool    `json:"clear_secret"`
		Enabled     *bool   `json:"enabled"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF || req.Enabled == nil {
		response.BadRequest(c, "Invalid request payload")
		return
	}
	if !service.CryptoAdminAllowHTTP() && !cryptoSecureTransport(c.Request, h.config) {
		response.ErrorWithDetails(c, http.StatusForbidden, "HTTPS is required to change notification settings", "NOTIFY_CHANNEL_HTTPS_REQUIRED", nil)
		return
	}

	status, err := h.service.UpdateSettings(
		c.Request.Context(),
		subject.UserID,
		channelType,
		req.WebhookURL,
		req.Secret,
		req.ClearSecret,
		*req.Enabled,
	)
	if err != nil {
		switch {
		case errors.Is(err, notify.ErrWebhookInvalidChannel):
			response.ErrorWithDetails(c, http.StatusBadRequest, "Unsupported notification channel", "INVALID_NOTIFY_CHANNEL", nil)
		case errors.Is(err, notify.ErrWebhookInvalidURL):
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid official webhook HTTPS URL", "WEBHOOK_INVALID_URL", nil)
		case errors.Is(err, notify.ErrWebhookInvalidSecret), errors.Is(err, notify.ErrWebhookSecretConflict):
			response.ErrorWithDetails(c, http.StatusBadRequest, err.Error(), "WEBHOOK_INVALID_SECRET", nil)
		case errors.Is(err, notify.ErrWebhookURLRequired):
			response.ErrorWithDetails(c, http.StatusBadRequest, err.Error(), "WEBHOOK_URL_REQUIRED", nil)
		case errors.Is(err, notify.ErrWebhookEncryptionUnavailable):
			response.ErrorWithDetails(c, http.StatusServiceUnavailable, "Notification credential encryption unavailable", "WEBHOOK_ENCRYPTION_UNAVAILABLE", nil)
		default:
			response.ErrorFrom(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": status})
}

// DeleteChannel clears the saved configuration for one personal webhook channel.
// DELETE /api/v1/user/notify-channels/:channel
func (h *UserWebhookNotifyHandler) DeleteChannel(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	channelType, ok := parseChannelParam(c)
	if !ok {
		return
	}
	if !h.ensureChannelEnabled(c, channelType) {
		return
	}
	if !service.CryptoAdminAllowHTTP() && !cryptoSecureTransport(c.Request, h.config) {
		response.ErrorWithDetails(c, http.StatusForbidden, "HTTPS is required to change notification settings", "NOTIFY_CHANNEL_HTTPS_REQUIRED", nil)
		return
	}
	if err := h.service.DeleteChannel(c.Request.Context(), subject.UserID, channelType); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": notify.UserWebhookChannelStatus{ChannelType: channelType}})
}

// TestChannel sends a test notification to the user's saved webhook channel.
// POST /api/v1/user/notify-channels/:channel/test
func (h *UserWebhookNotifyHandler) TestChannel(c *gin.Context) {
	cryptoNoStore(c)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	channelType, ok := parseChannelParam(c)
	if !ok {
		return
	}
	if !h.ensureChannelEnabled(c, channelType) {
		return
	}
	if !service.CryptoAdminAllowHTTP() && !cryptoSecureTransport(c.Request, h.config) {
		response.ErrorWithDetails(c, http.StatusForbidden, "HTTPS is required to test notification settings", "NOTIFY_CHANNEL_HTTPS_REQUIRED", nil)
		return
	}

	if err := h.service.TestSend(c.Request.Context(), subject.UserID, channelType); err != nil {
		switch {
		case errors.Is(err, notify.ErrWebhookNotConfigured):
			response.ErrorWithDetails(c, http.StatusBadRequest, "Configure and save a webhook URL before sending a test notification", "WEBHOOK_NOT_CONFIGURED", nil)
		case errors.Is(err, notify.ErrWebhookInvalidURL):
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid official webhook HTTPS URL", "WEBHOOK_INVALID_URL", nil)
		case errors.Is(err, notify.ErrWebhookEncryptionUnavailable):
			response.ErrorWithDetails(c, http.StatusServiceUnavailable, "Notification credential encryption unavailable", "WEBHOOK_ENCRYPTION_UNAVAILABLE", nil)
		default:
			response.ErrorWithDetails(c, http.StatusBadGateway, "Test notification failed; verify webhook URL and signing secret", "WEBHOOK_TEST_FAILED", nil)
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"sent": true}})
}
