package ticket

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type ticketEmailRepoStub struct {
	*ticketRepoStub
	replayed          bool
	commitErr         error
	detailErr         error
	conversation      *TicketDetail
	conversationCalls int
}

func (repo *ticketEmailRepoStub) Mutate(_ context.Context, _ TicketActor, _ int64, _, _ string, change func(*Ticket) (*TicketChange, error)) error {
	if repo.replayed {
		return nil
	}
	plan, err := change(&repo.ticket)
	if err != nil {
		return err
	}
	for index := range plan.Messages {
		plan.Messages[index].ID = int64(index + 100)
	}
	return repo.commitErr
}

func (repo *ticketEmailRepoStub) Detail(ctx context.Context, actor TicketActor, id, before int64) (*TicketDetail, error) {
	if repo.detailErr != nil {
		return nil, repo.detailErr
	}
	return repo.ticketRepoStub.Detail(ctx, actor, id, before)
}

func (repo *ticketEmailRepoStub) EmailConversation(context.Context, int64, int64) (*TicketDetail, error) {
	repo.conversationCalls++
	return repo.conversation, nil
}

func TestTicketReplyWakesOnlyCommittedAdminReply(t *testing.T) {
	for _, test := range []struct {
		name                                      string
		admin, replay, failedCommit, failedDetail bool
		queued                                    int
	}{
		{"admin reply", true, false, false, false, 1},
		{"user follow up", false, false, false, false, 1},
		{"idempotent replay", true, true, false, false, 0},
		{"rolled back reply", true, false, true, false, 0},
		{"detail read fails after commit", true, false, false, true, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, original, actor := supportTicketTestService(test.admin)
			repo := &ticketEmailRepoStub{ticketRepoStub: original, replayed: test.replay}
			if test.failedCommit {
				repo.commitErr = errors.New("commit failed")
			}
			if test.failedDetail {
				repo.detailErr = errors.New("detail failed")
			}
			svc.repo = repo
			svc.emailWake = make(chan struct{}, 1)
			svc.emailSender = &stubEmailSender{}
			_, err := svc.Reply(context.Background(), actor, 10, ReplyTicketInput{Content: "客服回复", ClientID: ticketTestUUID})
			if test.failedCommit || test.failedDetail {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if test.queued > 0 {
				require.Len(t, svc.emailWake, 1)
			} else {
				require.Len(t, svc.emailWake, 0)
			}
			require.Zero(t, repo.conversationCalls)
		})
	}
}

func TestTicketEmailURLPrefersFrontendAndRejectsUnsafeURL(t *testing.T) {
	ctx := context.Background()
	settings := &ticketSettingRepoStub{values: map[string]string{
		SettingKeyFrontendURL: "https://frontend.example.com/console/?tracking=1#old",
		SettingKeyAPIBaseURL:  "https://api.example.com",
	}}
	require.Equal(t, "https://frontend.example.com/console/tickets/10", EmailURL(ctx, settings, 10))
	require.Equal(t, "https://frontend.example.com/console/admin/tickets/10", AdminEmailURL(ctx, settings, 10))
	settings.values[SettingKeyFrontendURL] = "javascript:alert(1)"
	require.Equal(t, "https://api.example.com/tickets/10", EmailURL(ctx, settings, 10))
	settings.values[SettingKeyAPIBaseURL] = "https://user:password@example.com"
	require.Empty(t, EmailURL(ctx, settings, 10))
}

func TestTicketEmailConversationKeepsBoundaryAndEscapesNames(t *testing.T) {
	body := EmailConversation([]TicketMessage{
		{ID: 1, AuthorName: "<svg/onload=alert(1)>", Content: "第一行\n第二行", Kind: "reply"},
		{ID: 2, Content: "newest", AuthorRole: "admin", Kind: "reply"},
		{ID: 3, Content: "future reply", Kind: "reply"},
	}, 2, true)
	require.Contains(t, body, "第一行<br>第二行")
	require.Contains(t, body, "&lt;svg/onload=alert(1)&gt;")
	require.Contains(t, body, "最新回复")
	require.NotContains(t, body, "future reply")
	require.NotContains(t, body, "<svg")
}

func TestTicketEmailConversationRendersAttachmentSummary(t *testing.T) {
	messages := []TicketMessage{
		{
			ID: 1, AuthorRole: "user", Kind: "reply", Content: TicketImageOnlyContent,
			EventData:   map[string]any{"has_attachments": true, "image_only": true},
			Attachments: []TicketAttachment{{ID: 10}, {ID: 11}},
		},
		{
			ID: 2, AuthorRole: "admin", Kind: "reply", Content: "请看这张截图",
			EventData:   map[string]any{"has_attachments": true},
			Attachments: []TicketAttachment{{ID: 12}},
		},
	}
	zhBody := EmailConversation(messages, 2, true)
	require.Contains(t, zhBody, "发送了 2 张图片")
	require.Contains(t, zhBody, "请看这张截图")
	require.Contains(t, zhBody, "附带 1 张图片")

	enBody := EmailConversation(messages, 2, false)
	require.Contains(t, enBody, "Sent 2 image(s)")
	require.NotContains(t, enBody, TicketImageOnlyContent)
	require.Contains(t, enBody, "1 image attachment(s)")
}

func TestTicketReplyEmailDoesNotNotifyDeletedOrWrongOwnerUnit(t *testing.T) {
	for _, owner := range []*UserAccount{
		nil,
		{ID: 8, Email: "other@example.com"},
		{ID: 7, Email: "owner@example.com", Deleted: true},
		{ID: 7, Email: "invalid\r\nBcc: injected@example.com"},
	} {
		repo := &ticketEmailRepoStub{conversation: &TicketDetail{
			Ticket:   &Ticket{ID: 10, UserID: 7},
			Messages: []TicketMessage{{ID: 60, TicketID: 10, AuthorRole: "admin", Kind: "reply", Content: "reply", CreatedAt: time.Now()}},
		}}
		svc := NewTicketService(repo, &ticketUsersStub{user: owner})
		svc.SetEmailSender(&stubEmailSender{settings: &ticketSettingRepoStub{values: map[string]string{}}})
		require.Error(t, svc.SendTicketEmail(context.Background(), 10, 60))
	}
}
