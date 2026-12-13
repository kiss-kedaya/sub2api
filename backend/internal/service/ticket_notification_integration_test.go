package service

import (
	"context"
	"fmt"
	"mime"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/stretchr/testify/require"
)

type ticketIntegrationUsersStub struct {
	UserRepository
	user *User
	err  error
}

func (s *ticketIntegrationUsersStub) GetByID(context.Context, int64) (*User, error) {
	return s.user, s.err
}

type ticketIntegrationRepoStub struct {
	ticket.TicketRepository
	conversation *ticket.TicketDetail
}

func (r *ticketIntegrationRepoStub) EmailConversation(context.Context, int64, int64) (*ticket.TicketDetail, error) {
	return r.conversation, nil
}

func (r *ticketIntegrationRepoStub) Create(context.Context, ticket.TicketActor, ticket.CreateTicketInput, string) (int64, error) {
	return 10, nil
}

func (r *ticketIntegrationRepoStub) Detail(context.Context, ticket.TicketActor, int64, int64) (*ticket.TicketDetail, error) {
	return &ticket.TicketDetail{Ticket: &ticket.Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"}}, nil
}

type ticketIntegrationSettingRepoStub struct {
	SettingRepository
	values map[string]string
}

func (r *ticketIntegrationSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

func TestTicketReplyEmailDeliversFullEscapedConversation(t *testing.T) {
	ctx := context.Background()
	settings := newNotificationEmailMemorySettingRepo()
	smtp := startNotificationEmailTestSMTPServer(t)
	require.NoError(t, settings.SetMultiple(ctx, smtp.settings()))
	require.NoError(t, settings.Set(ctx, SettingKeyFrontendURL, "https://support.example.com/"))
	require.NoError(t, settings.Set(ctx, SettingKeySiteName, "可达鸭"))
	notifications := NewNotificationEmailService(settings, NewEmailService(settings, nil))
	notifications.RememberRecipientLocale(ctx, 7, "owner@example.com", "zh-CN")
	tk := &ticket.Ticket{ID: 10, UserID: 7, Subject: "API 请求排查 <script>bad()</script>", Contact: "attacker@example.com", UserEmail: "stale@example.com"}
	detail := &ticket.TicketDetail{Ticket: tk}
	for index := int64(1); index <= 60; index++ {
		role := "user"
		if index%2 == 0 {
			role = "admin"
		}
		detail.Messages = append(detail.Messages, ticket.TicketMessage{ID: index, TicketID: 10, AuthorRole: role, AuthorName: "演示成员", Kind: "reply", Content: fmt.Sprintf("完整对话第 %d 条\n第二行 <img src=x onerror=alert(1)> {{site_name}}", index), CreatedAt: time.Date(2026, 9, 25, 8, int(index), 0, 0, time.UTC)})
	}
	repo := &ticketIntegrationRepoStub{conversation: detail}
	svc := ProvideTicketService(repo, &ticketIntegrationUsersStub{user: &User{ID: 7, Email: "owner@example.com", Username: "小鸭"}}, nil, notifications)
	require.NoError(t, svc.SendTicketEmail(ctx, 10, 60))
	require.Equal(t, int64(1), smtp.messageCount())
	message, err := mail.ReadMessage(strings.NewReader(smtp.lastMessage()))
	require.NoError(t, err)
	require.Equal(t, "<owner@example.com>", message.Header.Get("To"))
	subject, err := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
	require.NoError(t, err)
	require.Contains(t, subject, "您的工单已有新的回复")
	body := smtp.lastMessageBody(t)
	require.Contains(t, body, "完整对话第 1 条")
	require.Contains(t, body, "完整对话第 60 条")
	require.Contains(t, body, "最新回复")
	require.Contains(t, body, "https://support.example.com/tickets/10")
	require.Contains(t, body, "&lt;img src=x onerror=alert(1)&gt;")
	require.Contains(t, body, "{{site_name}}")
	require.NotContains(t, body, "<script>")
	require.NotContains(t, body, "<img src=x")
	require.NotContains(t, body, "attacker@example.com")
	require.NotContains(t, body, "stale@example.com")
	require.NoError(t, svc.SendTicketEmail(ctx, 10, 60))
	require.Equal(t, int64(1), smtp.messageCount())
	if output := os.Getenv("TICKET_EMAIL_PREVIEW_DIR"); output != "" {
		require.NoError(t, os.MkdirAll(output, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(output, "ticket-reply-email.html"), []byte(body), 0o600))
	}
}

func TestTicketReplyEmailDoesNotNotifyDeletedOrWrongOwner(t *testing.T) {
	now := time.Now()
	for _, owner := range []*User{nil, {ID: 8, Email: "other@example.com"}, {ID: 7, Email: "owner@example.com", DeletedAt: &now}, {ID: 7, Email: "invalid\r\nBcc: injected@example.com"}} {
		repo := &ticketIntegrationRepoStub{conversation: &ticket.TicketDetail{Ticket: &ticket.Ticket{ID: 10, UserID: 7}}}
		svc := ProvideTicketService(repo, &ticketIntegrationUsersStub{user: owner}, nil, NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil))
		require.Error(t, svc.SendTicketEmail(context.Background(), 10, 60))
	}
}

func TestTicketAdminNotifyEmailRoutesUserMessagesToSupportInbox(t *testing.T) {
	ctx := context.Background()
	settings := newNotificationEmailMemorySettingRepo()
	smtp := startNotificationEmailTestSMTPServer(t)
	require.NoError(t, settings.SetMultiple(ctx, smtp.settings()))
	require.NoError(t, settings.Set(ctx, SettingKeyFrontendURL, "https://support.example.com/"))
	require.NoError(t, settings.Set(ctx, SettingKeySiteName, "可达鸭"))
	require.NoError(t, settings.Set(ctx, SettingKeyTicketAdminEmail, "support@example.com"))
	notifications := NewNotificationEmailService(settings, NewEmailService(settings, nil))
	owner := &User{ID: 7, Email: "owner@example.com", Username: "小鸭"}
	detail := &ticket.TicketDetail{
		Ticket: &ticket.Ticket{ID: 10, UserID: 7, Subject: "无法调用 API"},
		Messages: []ticket.TicketMessage{
			{ID: 1, TicketID: 10, AuthorRole: "user", AuthorName: "小鸭", Kind: "reply", Content: "请求一直返回 500", CreatedAt: time.Now()},
		},
	}
	repo := &ticketIntegrationRepoStub{conversation: detail}
	svc := ProvideTicketService(repo, &ticketIntegrationUsersStub{user: owner}, nil, notifications)

	require.NoError(t, svc.SendTicketEmail(ctx, 10, 1))
	require.Equal(t, int64(1), smtp.messageCount())
	message, err := mail.ReadMessage(strings.NewReader(smtp.lastMessage()))
	require.NoError(t, err)
	require.Equal(t, "<support@example.com>", message.Header.Get("To"))
	subject, err := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
	require.NoError(t, err)
	require.Contains(t, subject, "工单有新消息")
	body := smtp.lastMessageBody(t)
	require.Contains(t, body, "无法调用 API")
	require.Contains(t, body, "请求一直返回 500")
	require.Contains(t, body, "https://support.example.com/admin/tickets/10")
	require.Contains(t, body, "小鸭")
}

func TestTicketEmailTemplatePreviewAndCustomValues(t *testing.T) {
	svc := NewNotificationEmailService(newNotificationEmailMemorySettingRepo(), nil)
	for _, locale := range []string{"zh", "en"} {
		preview, err := svc.PreviewTemplate(context.Background(), NotificationEmailPreviewInput{Event: NotificationEmailEventTicketReply, Locale: locale})
		require.NoError(t, err)
		require.Contains(t, preview.HTML, "https://example.com/tickets/1024")
		require.Contains(t, preview.HTML, "UTC+8")
		require.NotContains(t, preview.Subject, "{{")
	}
	preview, err := svc.PreviewTemplate(context.Background(), NotificationEmailPreviewInput{Event: NotificationEmailEventTicketReply, Locale: "zh", Variables: map[string]string{"conversation_html": "<script>alert(1)</script>", "ticket_url": "javascript:alert(1)"}})
	require.NoError(t, err)
	require.Contains(t, preview.HTML, "&lt;script&gt;")
	require.NotContains(t, preview.HTML, "<script>")
	require.NotContains(t, preview.HTML, "javascript:")
	variables := svc.runtimeVariables(context.Background(), NotificationEmailEventTicketReply, "zh", NotificationEmailSendInput{})
	require.Empty(t, variables["conversation_html"])
	require.Empty(t, variables["ticket_url"])
	require.Equal(t, "none", variables["ticket_link_display"])
}

func TestProvideTicketServiceInheritsNotificationSettingRepoForMinBalance(t *testing.T) {
	settings := &ticketIntegrationSettingRepoStub{values: map[string]string{SettingKeyTicketMinBalance: "50"}}
	wired := ProvideTicketService(
		&ticketIntegrationRepoStub{},
		&ticketIntegrationUsersStub{user: &User{ID: 7, Status: StatusActive, Role: RoleUser, Balance: 30}},
		nil,
		NewNotificationEmailService(settings, nil),
	)
	_, err := wired.Create(context.Background(), ticket.TicketActor{UserID: 7}, ticket.CreateTicketInput{
		Subject:  "Need billing help",
		Content:  "Please check my invoice",
		Category: "billing",
		Priority: "normal",
		ClientID: "6b7a9b04-1952-491c-ae6d-a2da990d8a8b",
	})
	require.Equal(t, 403, infraerrors.Code(err))
	require.Equal(t, "TICKET_MIN_BALANCE_REQUIRED", infraerrors.Reason(err))
	var appErr *infraerrors.ApplicationError
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, "50", appErr.Metadata["min_balance"])
}
