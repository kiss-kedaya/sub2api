package ticket

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

const ticketTestUUID = "6b7a9b04-1952-491c-ae6d-a2da990d8a8b"

type ticketUsersStub struct {
	user  *UserAccount
	admin *UserAccount
	err   error
}

func (s *ticketUsersStub) GetByID(context.Context, int64) (*UserAccount, error) {
	return s.user, s.err
}

func (s *ticketUsersStub) GetFirstAdmin(context.Context) (*UserAccount, error) {
	return s.admin, s.err
}

type ticketRepoStub struct {
	TicketRepository
	ticket               Ticket
	messages             []TicketMessage
	created              *CreateTicketInput
	hash                 string
	listed               bool
	lastFilter           TicketFilter
	mutated              bool
	proactiveUserID      int64
	proactiveSubject     string
	proactiveContent     string
	proactiveAttachments []int64
	proactiveImageOnly   bool
	uploadedRecord       *TicketAttachmentRecord
	attachmentContent    *TicketAttachmentContent
	attachmentErr        error
	deletedAttachmentID  int64
	stats                *TicketStats
	statsErr             error
}

func (r *ticketRepoStub) Create(_ context.Context, _ TicketActor, in CreateTicketInput, hash string) (int64, error) {
	r.created, r.hash = &in, hash
	return 10, nil
}
func (r *ticketRepoStub) CreateForUser(_ context.Context, _ TicketActor, in AdminCreateTicketInput) (int64, error) {
	r.proactiveUserID, r.proactiveSubject, r.proactiveContent = in.UserID, in.Subject, in.Content
	r.proactiveAttachments, r.proactiveImageOnly = in.AttachmentIDs, in.ImageOnly
	return 10, nil
}
func (r *ticketRepoStub) Detail(context.Context, TicketActor, int64, int64) (*TicketDetail, error) {
	ticket := r.ticket
	return &TicketDetail{Ticket: &ticket, Messages: r.messages}, nil
}
func (r *ticketRepoStub) Mutate(_ context.Context, _ TicketActor, _ int64, _, hash string, fn func(*Ticket) (*TicketChange, error)) error {
	ticket := r.ticket
	plan, err := fn(&ticket)
	if err != nil {
		return err
	}
	r.ticket, r.messages, r.hash, r.mutated = *plan.Ticket, plan.Messages, hash, true
	return nil
}
func (r *ticketRepoStub) List(_ context.Context, _ TicketActor, f TicketFilter) ([]Ticket, int64, error) {
	r.listed = true
	r.lastFilter = f
	return []Ticket{r.ticket}, 1, nil
}
func (r *ticketRepoStub) UploadAttachment(_ context.Context, _ TicketActor, rec TicketAttachmentRecord) (*TicketAttachment, error) {
	r.uploadedRecord = &rec
	return &TicketAttachment{
		ID:          55,
		FileName:    rec.FileName,
		ContentType: rec.ContentType,
		SizeBytes:   rec.SizeBytes,
		Width:       rec.Width,
		Height:      rec.Height,
	}, nil
}
func (r *ticketRepoStub) GetAttachment(_ context.Context, _ TicketActor, _, _ int64) (*TicketAttachmentContent, error) {
	if r.attachmentErr != nil {
		return nil, r.attachmentErr
	}
	return r.attachmentContent, nil
}
func (r *ticketRepoStub) DeletePendingAttachment(_ context.Context, _ TicketActor, attachmentID int64) error {
	r.deletedAttachmentID = attachmentID
	return nil
}
func (r *ticketRepoStub) DeleteAdminMessage(_ context.Context, actor TicketActor, _, _ int64) (bool, error) {
	if !actor.Admin {
		return false, ErrTicketNotFound
	}
	return true, nil
}
func (r *ticketRepoStub) Stats(_ context.Context, _ TicketActor) (*TicketStats, error) {
	if r.statsErr != nil {
		return nil, r.statsErr
	}
	if r.stats != nil {
		cp := *r.stats
		return &cp, nil
	}
	return &TicketStats{CanCreate: true}, nil
}

func supportTicketTestService(admin bool) (*TicketService, *ticketRepoStub, TicketActor) {
	repo := &ticketRepoStub{ticket: Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"}}
	s := NewTicketService(repo, &ticketUsersStub{user: &UserAccount{ID: 7, Active: true, Admin: admin, Balance: 100}})
	return s, repo, TicketActor{UserID: 7, Admin: admin}
}

func TestCreateForUserRequiresAdminAndDefaultsSubject(t *testing.T) {
	service, repo, actor := supportTicketTestService(true)
	detail, err := service.CreateForUser(context.Background(), actor, AdminCreateTicketInput{UserID: 7, Content: "我们检测到你的请求异常，请联系客服"})
	require.NoError(t, err)
	require.Equal(t, int64(10), detail.Ticket.ID)
	require.Equal(t, int64(7), repo.proactiveUserID)
	require.Equal(t, "客服消息", repo.proactiveSubject)
	require.Equal(t, "我们检测到你的请求异常，请联系客服", repo.proactiveContent)

	_, err = service.CreateForUser(context.Background(), TicketActor{UserID: 7}, AdminCreateTicketInput{UserID: 7, Content: "hello"})
	require.Error(t, err)
}

func TestTicketCreateValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*CreateTicketInput)
		valid  bool
	}{
		{"valid", func(*CreateTicketInput) {}, true},
		{"unicode boundaries", func(in *CreateTicketInput) {
			in.Subject = strings.Repeat("界", 160)
			in.Content = strings.Repeat("界", 10000)
			in.Contact = strings.Repeat("界", 200)
		}, true},
		{"blank subject", func(in *CreateTicketInput) { in.Subject = "  \n" }, false},
		{"long subject", func(in *CreateTicketInput) { in.Subject = strings.Repeat("界", 161) }, false},
		{"blank content", func(in *CreateTicketInput) { in.Content = " \n\t" }, false},
		{"long content", func(in *CreateTicketInput) { in.Content = strings.Repeat("界", 10001) }, false},
		{"long contact", func(in *CreateTicketInput) { in.Contact = strings.Repeat("界", 201) }, false},
		{"nul contact", func(in *CreateTicketInput) { in.Contact = "a\x00b" }, false},
		{"invalid utf8", func(in *CreateTicketInput) { in.Content = string([]byte{0xff}) }, false},
		{"invalid category", func(in *CreateTicketInput) { in.Category = "unknown" }, false},
		{"invalid priority", func(in *CreateTicketInput) { in.Priority = "low" }, false},
		{"missing UUID", func(in *CreateTicketInput) { in.ClientID = "" }, false},
		{"nil UUID", func(in *CreateTicketInput) { in.ClientID = "00000000-0000-0000-0000-000000000000" }, false},
		{"compact UUID", func(in *CreateTicketInput) { in.ClientID = strings.ReplaceAll(ticketTestUUID, "-", "") }, false},
		{"uppercase UUID", func(in *CreateTicketInput) { in.ClientID = strings.ToUpper(ticketTestUUID) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, actor := supportTicketTestService(false)
			in := CreateTicketInput{Subject: "help", Content: "request", Category: "api", Priority: "normal", ClientID: ticketTestUUID}
			tc.change(&in)
			_, err := s.Create(context.Background(), actor, in)
			if !tc.valid {
				require.Equal(t, 400, infraerrors.Code(err))
				require.Nil(t, repo.created)
				return
			}
			require.NoError(t, err)
			require.Equal(t, ticketTestUUID, repo.created.ClientID)
			require.Len(t, repo.hash, 64)
		})
	}
}

func TestTicketServiceRejectsAnonymousAndNonAdmin(t *testing.T) {
	for _, action := range []struct {
		name string
		run  func(*TicketService, TicketActor) error
	}{
		{"list", func(s *TicketService, a TicketActor) error {
			_, _, err := s.List(context.Background(), a, TicketFilter{})
			return err
		}},
		{"stats", func(s *TicketService, a TicketActor) error { _, err := s.Stats(context.Background(), a); return err }},
		{"detail", func(s *TicketService, a TicketActor) error {
			_, err := s.Detail(context.Background(), a, 10, 0)
			return err
		}},
		{"create", func(s *TicketService, a TicketActor) error {
			_, err := s.Create(context.Background(), a, CreateTicketInput{})
			return err
		}},
		{"reply", func(s *TicketService, a TicketActor) error {
			_, err := s.Reply(context.Background(), a, 10, ReplyTicketInput{})
			return err
		}},
		{"update", func(s *TicketService, a TicketActor) error {
			_, err := s.Update(context.Background(), a, 10, UpdateTicketInput{})
			return err
		}},
		{"read", func(s *TicketService, a TicketActor) error { return s.MarkRead(context.Background(), a, 10, 2) }},
	} {
		t.Run(action.name, func(t *testing.T) {
			s, _, _ := supportTicketTestService(false)
			require.Equal(t, 401, infraerrors.Code(action.run(s, TicketActor{})))
			require.Equal(t, 403, infraerrors.Code(action.run(s, TicketActor{UserID: 7, Admin: true})))
			s.users = &ticketUsersStub{user: &UserAccount{ID: 7, Active: false, Admin: true}}
			require.Equal(t, 401, infraerrors.Code(action.run(s, TicketActor{UserID: 7, Admin: true})))
		})
	}
}

func TestTicketReplyStateMachine(t *testing.T) {
	for _, admin := range []bool{false, true} {
		for _, status := range []string{"open", "in_progress", "waiting_user", "resolved", "closed"} {
			t.Run(TicketActor{Admin: admin}.Role()+"/"+status, func(t *testing.T) {
				s, repo, actor := supportTicketTestService(admin)
				repo.ticket.Status = status
				detail, err := s.Reply(context.Background(), actor, 10, ReplyTicketInput{Content: "reply", ClientID: ticketTestUUID})
				if status == "closed" {
					require.ErrorIs(t, err, ErrTicketClosed)
					require.False(t, repo.mutated)
					return
				}
				require.NoError(t, err)
				expected := "open"
				if admin {
					expected = "waiting_user"
				}
				require.Equal(t, expected, detail.Ticket.Status)
				require.Equal(t, "reply", detail.Messages[len(detail.Messages)-1].Kind)
				if status != expected {
					require.Equal(t, "status_changed", detail.Messages[0].EventType)
					require.Equal(t, status, detail.Messages[0].EventData["from"])
				}
			})
		}
	}
}

func TestTicketReplyPermissionsAndDefaults(t *testing.T) {
	s, repo, actor := supportTicketTestService(false)
	_, err := s.Reply(context.Background(), actor, 10, ReplyTicketInput{Content: "reply", ClientID: ticketTestUUID, Status: ticketTestString("resolved")})
	require.Equal(t, 400, infraerrors.Code(err))
	require.False(t, repo.mutated)
	repo.ticket.UserID = 8
	_, err = s.Reply(context.Background(), actor, 10, ReplyTicketInput{Content: "reply", ClientID: ticketTestUUID})
	require.ErrorIs(t, err, ErrTicketNotFound)
	s, repo, actor = supportTicketTestService(true)
	for _, status := range []string{"waiting_user", "in_progress", "resolved", "open", "closed", "bad"} {
		_, err = s.Reply(context.Background(), actor, 10, ReplyTicketInput{Content: "reply", ClientID: ticketTestUUID, Status: &status})
		if status == "open" || status == "closed" || status == "bad" {
			require.Equal(t, 400, infraerrors.Code(err))
		} else {
			require.NoError(t, err)
			require.Equal(t, status, repo.ticket.Status)
		}
	}
	_, err = s.Reply(context.Background(), actor, 10, ReplyTicketInput{Content: "reply", ClientID: ticketTestUUID})
	require.NoError(t, err)
	defaultHash := repo.hash
	_, err = s.Reply(context.Background(), actor, 10, ReplyTicketInput{Content: "reply", ClientID: ticketTestUUID, Status: ticketTestString("waiting_user")})
	require.NoError(t, err)
	require.Equal(t, defaultHash, repo.hash)
}

func TestTicketUpdatePermissionsAndEvents(t *testing.T) {
	for _, in := range []UpdateTicketInput{{}, {Status: ticketTestString("resolved")}, {Priority: ticketTestString("urgent")}, {AssignedTo: ticketTestString("me")}} {
		s, repo, a := supportTicketTestService(false)
		_, err := s.Update(context.Background(), a, 10, in)
		require.Equal(t, 400, infraerrors.Code(err))
		require.False(t, repo.mutated)
	}
	s, repo, a := supportTicketTestService(false)
	_, err := s.Update(context.Background(), a, 10, UpdateTicketInput{Status: ticketTestString("closed")})
	require.NoError(t, err)
	require.Equal(t, "closed", repo.ticket.Status)
	_, err = s.Update(context.Background(), a, 10, UpdateTicketInput{Status: ticketTestString("open")})
	require.NoError(t, err)
	require.Equal(t, "closed", repo.messages[0].EventData["from"])
	repo.ticket.UserID = 8
	_, err = s.Update(context.Background(), a, 10, UpdateTicketInput{Status: ticketTestString("closed")})
	require.ErrorIs(t, err, ErrTicketNotFound)
	s, repo, a = supportTicketTestService(true)
	_, err = s.Update(context.Background(), a, 10, UpdateTicketInput{Status: ticketTestString("closed"), Priority: ticketTestString("urgent"), AssignedTo: ticketTestString("me")})
	require.NoError(t, err)
	require.Equal(t, "closed", repo.ticket.Status)
	require.Equal(t, int64(7), *repo.ticket.AssigneeID)
	require.Len(t, repo.messages, 3)
	for _, m := range repo.messages {
		require.Equal(t, "event", m.Kind)
		require.NotEmpty(t, m.Content)
		require.Equal(t, "admin", m.AuthorRole)
	}
	_, err = s.Update(context.Background(), a, 10, UpdateTicketInput{AssignedTo: ticketTestString("unassigned")})
	require.NoError(t, err)
	require.Nil(t, repo.ticket.AssigneeID)
	_, err = s.Update(context.Background(), a, 10, UpdateTicketInput{AssignedTo: ticketTestString("123")})
	require.Equal(t, 400, infraerrors.Code(err))
}

func TestTicketFiltersAndCursorValidation(t *testing.T) {
	for _, admin := range []bool{false, true} {
		s, r, a := supportTicketTestService(admin)
		_, _, err := s.List(context.Background(), a, TicketFilter{PaginationParams: pagination.DefaultPagination(), Status: "active"})
		require.NoError(t, err)
		require.True(t, r.listed)
		_, err = s.Update(context.Background(), a, 10, UpdateTicketInput{Status: ticketTestString("active")})
		require.Equal(t, 400, infraerrors.Code(err))
	}
	for _, change := range []func(*TicketFilter){
		func(f *TicketFilter) { f.Page = 0 }, func(f *TicketFilter) { f.PageSize = 101 }, func(f *TicketFilter) { f.Page = int(^uint(0) >> 1) },
		func(f *TicketFilter) { f.Status = "bad" }, func(f *TicketFilter) { f.Priority = "bad" }, func(f *TicketFilter) { f.Category = "bad" },
		func(f *TicketFilter) { f.AssignedTo = "mine" }, func(f *TicketFilter) { f.Search = strings.Repeat("界", 161) },
		func(f *TicketFilter) { f.Search = string([]byte{0xff}) },
	} {
		s, r, a := supportTicketTestService(false)
		f := TicketFilter{PaginationParams: pagination.DefaultPagination()}
		change(&f)
		_, _, err := s.List(context.Background(), a, f)
		require.Equal(t, 400, infraerrors.Code(err))
		require.False(t, r.listed)
	}
	s, _, a := supportTicketTestService(false)
	_, err := s.Detail(context.Background(), a, 10, -1)
	require.Equal(t, 400, infraerrors.Code(err))
	require.ErrorIs(t, s.MarkRead(context.Background(), a, 10, 0), ErrTicketReadCursor)
	s.users = &ticketUsersStub{err: errors.New("lookup failed")}
	_, err = s.Detail(context.Background(), a, 10, 0)
	require.EqualError(t, err, "lookup failed")
}

func ticketTestString(value string) *string { return &value }

func ticketTestImageBytes(t *testing.T, format string, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 32, G: 112, B: 240, A: 255})
	var buf bytes.Buffer
	switch format {
	case "png":
		require.NoError(t, png.Encode(&buf, img))
	case "jpeg":
		require.NoError(t, jpeg.Encode(&buf, img, nil))
	case "gif":
		require.NoError(t, gif.Encode(&buf, img, nil))
	default:
		t.Fatalf("unsupported format %s", format)
	}
	return buf.Bytes()
}

func TestTicketUnreadFilterAcceptedInListAndRejectedInUpdate(t *testing.T) {
	for _, admin := range []bool{false, true} {
		s, r, a := supportTicketTestService(admin)
		_, _, err := s.List(context.Background(), a, TicketFilter{PaginationParams: pagination.DefaultPagination(), Status: "unread"})
		require.NoError(t, err)
		require.True(t, r.listed)
		require.Equal(t, "unread", r.lastFilter.Status)
		_, err = s.Update(context.Background(), a, 10, UpdateTicketInput{Status: ticketTestString("unread")})
		require.Equal(t, 400, infraerrors.Code(err))
	}
}

func TestTicketUploadAttachmentValidationAndSanitization(t *testing.T) {
	for _, format := range []struct {
		name, mime, ext string
	}{
		{"png", "image/png", "png"},
		{"jpeg", "image/jpeg", "jpg"},
		{"gif", "image/gif", "gif"},
	} {
		t.Run(format.name, func(t *testing.T) {
			s, repo, actor := supportTicketTestService(false)
			raw := ticketTestImageBytes(t, format.name, 16, 12)
			att, err := s.UploadAttachment(context.Background(), actor, UploadTicketAttachmentInput{
				FileName: `..\..\<b>shot</b>.` + format.ext,
				Data:     raw,
			})
			require.NoError(t, err)
			require.Equal(t, int64(55), att.ID)
			require.Equal(t, format.mime, att.ContentType)
			require.Equal(t, 16, att.Width)
			require.Equal(t, 12, att.Height)
			require.Equal(t, "shot."+format.ext, att.FileName)
			require.Equal(t, len(raw), repo.uploadedRecord.SizeBytes)
			require.Len(t, repo.uploadedRecord.SHA256, 64)
		})
	}

	s, _, actor := supportTicketTestService(false)
	// Rejects empty, SVG, HTML spoof, truncated PNG, GIF+HTML polyglot, pixel bomb, oversized, and unauthorized callers.
	_, err := s.UploadAttachment(context.Background(), actor, UploadTicketAttachmentInput{FileName: "empty.png", Data: nil})
	require.ErrorIs(t, err, ErrTicketAttachmentInvalid)

	_, err = s.UploadAttachment(context.Background(), actor, UploadTicketAttachmentInput{
		FileName: "xss.svg",
		Data:     []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`),
	})
	require.ErrorIs(t, err, ErrTicketAttachmentUnsupported)

	_, err = s.UploadAttachment(context.Background(), actor, UploadTicketAttachmentInput{
		FileName: "fake.png",
		Data:     []byte("<html><script>alert(1)</script></html>"),
	})
	require.ErrorIs(t, err, ErrTicketAttachmentUnsupported)

	// Truncated PNG (IHDR header only + HTML payload, no IDAT/IEND) must be rejected.
	truncatedPNG := append([]byte{}, ticketTestImageBytes(t, "png", 8, 8)[:33]...)
	truncatedPNG = append(truncatedPNG, []byte("<script>alert(1)</script>")...)
	_, err = s.UploadAttachment(context.Background(), actor, UploadTicketAttachmentInput{
		FileName: "truncated.png",
		Data:     truncatedPNG,
	})
	require.ErrorIs(t, err, ErrTicketAttachmentInvalid)

	// Header-only GIF89a + HTML polyglot must be rejected by full decode.
	gifPolyglot := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00<script>alert(1)</script>")
	_, err = s.UploadAttachment(context.Background(), actor, UploadTicketAttachmentInput{
		FileName: "polyglot.gif",
		Data:     gifPolyglot,
	})
	require.ErrorIs(t, err, ErrTicketAttachmentInvalid)

	// Valid minimal 1x1 lossless WebP succeeds and sanitizes dot-traversal filename edge cases.
	webp1x1 := []byte{
		'R', 'I', 'F', 'F', 0x1a, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P',
		'V', 'P', '8', 'L', 0x0e, 0x00, 0x00, 0x00, 0x2f, 0x00, 0x00, 0x00,
		0x10, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe, 0x07, 0x00,
	}
	sWebp, _, webpActor := supportTicketTestService(false)
	attWebp, err := sWebp.UploadAttachment(context.Background(), webpActor, UploadTicketAttachmentInput{
		FileName: `.."`,
		Data:     webp1x1,
	})
	require.NoError(t, err)
	require.Equal(t, "image/webp", attWebp.ContentType)
	require.Equal(t, 1, attWebp.Width)
	require.Equal(t, 1, attWebp.Height)
	require.Equal(t, "image.webp", attWebp.FileName)

	// GIF claiming 8000x8000 (64M pixels > TicketMaxImagePixels) is rejected before pixel decode.
	gifPixelBomb := []byte{'G', 'I', 'F', '8', '9', 'a', 0x40, 0x1f, 0x40, 0x1f, 0x00, 0x00, 0x00}
	_, err = s.UploadAttachment(context.Background(), actor, UploadTicketAttachmentInput{
		FileName: "bomb.gif",
		Data:     gifPixelBomb,
	})
	require.ErrorIs(t, err, ErrTicketAttachmentInvalid)

	_, err = s.UploadAttachment(context.Background(), actor, UploadTicketAttachmentInput{
		FileName: "huge.png",
		Data:     make([]byte, TicketMaxAttachmentBytes+1),
	})
	require.ErrorIs(t, err, ErrTicketAttachmentTooLarge)

	_, err = s.UploadAttachment(context.Background(), TicketActor{}, UploadTicketAttachmentInput{
		FileName: "a.png",
		Data:     ticketTestImageBytes(t, "png", 4, 4),
	})
	require.Equal(t, 401, infraerrors.Code(err))

	// DeletePendingAttachment validates auth and ID before calling repository.
	sDel, repoDel, actorDel := supportTicketTestService(false)
	require.Equal(t, 401, infraerrors.Code(sDel.DeletePendingAttachment(context.Background(), TicketActor{}, 55)))
	require.Equal(t, 400, infraerrors.Code(sDel.DeletePendingAttachment(context.Background(), actorDel, 0)))
	require.NoError(t, sDel.DeletePendingAttachment(context.Background(), actorDel, 55))
	require.Equal(t, int64(55), repoDel.deletedAttachmentID)
}

func TestTicketAttachmentsCreateReplyAndProactive(t *testing.T) {
	// Image-only ticket creation works and marks ImageOnly=true.
	s, repo, actor := supportTicketTestService(false)
	_, err := s.Create(context.Background(), actor, CreateTicketInput{
		Subject:       "Screenshot issue",
		Content:       "   ",
		Category:      "api",
		Priority:      "normal",
		ClientID:      ticketTestUUID,
		AttachmentIDs: []int64{11, 12},
	})
	require.NoError(t, err)
	require.Equal(t, TicketImageOnlyContent, repo.created.Content)
	require.True(t, repo.created.ImageOnly)
	require.Equal(t, []int64{11, 12}, repo.created.AttachmentIDs)

	// Payload-only XSS text with attachments is still rejected.
	s, repo, actor = supportTicketTestService(false)
	_, err = s.Create(context.Background(), actor, CreateTicketInput{
		Subject:       "XSS attempt",
		Content:       `<img src=x onerror=alert(1)>`,
		Category:      "api",
		Priority:      "normal",
		ClientID:      ticketTestUUID,
		AttachmentIDs: []int64{11},
	})
	require.Equal(t, 400, infraerrors.Code(err))
	require.Nil(t, repo.created)

	// Image-only reply works and sets has_attachments + image_only in event_data.
	s, repo, actor = supportTicketTestService(false)
	_, err = s.Reply(context.Background(), actor, 10, ReplyTicketInput{
		Content:       "",
		ClientID:      ticketTestUUID,
		AttachmentIDs: []int64{21},
	})
	require.NoError(t, err)
	require.True(t, repo.mutated)
	require.Len(t, repo.messages, 1)
	require.Equal(t, TicketImageOnlyContent, repo.messages[0].Content)
	require.Equal(t, []int64{21}, repo.messages[0].AttachmentIDs)
	require.Equal(t, true, repo.messages[0].EventData["has_attachments"])
	require.Equal(t, true, repo.messages[0].EventData["image_only"])

	// Text + image reply preserves literal text without image_only.
	s, repo, actor = supportTicketTestService(false)
	_, err = s.Reply(context.Background(), actor, 10, ReplyTicketInput{
		Content:       TicketImageOnlyContent,
		ClientID:      ticketTestUUID,
		AttachmentIDs: []int64{22},
	})
	require.NoError(t, err)
	require.Equal(t, true, repo.messages[0].EventData["has_attachments"])
	require.Nil(t, repo.messages[0].EventData["image_only"])

	// Rejects >4 images, duplicate IDs, and non-positive IDs.
	for _, ids := range [][]int64{{1, 2, 3, 4, 5}, {7, 7}, {0}, {-1}} {
		s, repo, actor = supportTicketTestService(false)
		_, err = s.Reply(context.Background(), actor, 10, ReplyTicketInput{
			Content:       "check",
			ClientID:      ticketTestUUID,
			AttachmentIDs: ids,
		})
		require.Equal(t, 400, infraerrors.Code(err), "ids=%v", ids)
		require.False(t, repo.mutated)
	}

	// Admin proactive image-only message works.
	s, repo, actor = supportTicketTestService(true)
	_, err = s.CreateForUser(context.Background(), actor, AdminCreateTicketInput{
		UserID:        7,
		Content:       "",
		AttachmentIDs: []int64{31},
	})
	require.NoError(t, err)
	require.Equal(t, TicketImageOnlyContent, repo.proactiveContent)
	require.Equal(t, []int64{31}, repo.proactiveAttachments)
	require.True(t, repo.proactiveImageOnly)

	// GetAttachment rejects invalid IDs and unsafe stored MIME types.
	s, repo, actor = supportTicketTestService(false)
	_, err = s.GetAttachment(context.Background(), actor, 0, 1)
	require.Equal(t, 400, infraerrors.Code(err))
	repo.attachmentContent = &TicketAttachmentContent{
		TicketAttachment: TicketAttachment{ID: 1, ContentType: "image/svg+xml"},
		Data:             []byte("<svg/>"),
	}
	_, err = s.GetAttachment(context.Background(), actor, 10, 1)
	require.ErrorIs(t, err, ErrTicketAttachmentNotFound)
}

type ticketSettingRepoStub struct {
	values map[string]string
}

func (r *ticketSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

type stubEmailSender struct {
	settings SettingReader
	sent     []EmailSendInput
	sendErr  error
	locale   string
}

func (s *stubEmailSender) ResolveRecipientLocale(context.Context, int64, string) string {
	if s.locale != "" {
		return s.locale
	}
	return EmailLocaleChinese
}
func (*stubEmailSender) HasSubsiteResolver() bool { return false }
func (*stubEmailSender) ResolveSubsiteOriginByUserID(context.Context, int64) (string, bool) {
	return "", false
}
func (s *stubEmailSender) SettingReader() SettingReader { return s.settings }
func (s *stubEmailSender) Send(_ context.Context, input EmailSendInput) error {
	s.sent = append(s.sent, input)
	return s.sendErr
}
func (*stubEmailSender) IsReceiptError(error) bool { return false }

func TestTicketMinBalanceGate_CreateReplyAttachmentAndStats(t *testing.T) {
	ctx := context.Background()
	validInput := CreateTicketInput{
		Subject:  "Need billing help",
		Content:  "Please check my invoice",
		Category: "billing",
		Priority: "normal",
		ClientID: ticketTestUUID,
	}
	validPNG := ticketTestImageBytes(t, "png", 8, 8)

	t.Run("balance_below_20_blocks_create_with_metadata_and_truncates_subcent", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			balance     float64
			wantCurrent string
		}{
			{"zero", 0, "0.00"},
			{"negative", -5.259, "-5.25"},
			{"just_below", 19.99, "19.99"},
			{"subcent_below_20_never_rounds_up", 19.999, "19.99"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				repo := &ticketRepoStub{
					ticket: Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"},
					stats:  &TicketStats{Total: 0, CanCreate: true},
				}
				svc := NewTicketService(repo, &ticketUsersStub{
					user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: tc.balance},
				})
				actor := TicketActor{UserID: 7}

				_, err := svc.Create(ctx, actor, validInput)
				require.Error(t, err)
				require.Equal(t, 403, infraerrors.Code(err))
				require.Equal(t, "TICKET_MIN_BALANCE_REQUIRED", infraerrors.Reason(err))
				var appErr *infraerrors.ApplicationError
				require.ErrorAs(t, err, &appErr)
				require.Equal(t, "20", appErr.Metadata["min_balance"])
				require.Equal(t, tc.wantCurrent, appErr.Metadata["current_balance"])
				require.Nil(t, repo.created, "repo.Create must not be invoked when balance is below minimum")

				// Stats reports balance_insufficient=true, can_create=false, and explicitly serializes current_balance (even 0).
				stats, err := svc.Stats(ctx, actor)
				require.NoError(t, err)
				require.True(t, stats.BalanceInsufficient)
				require.False(t, stats.CanCreate)
				require.InDelta(t, 20.0, stats.MinCreateBalance, 1e-9)
				require.NotNil(t, stats.CurrentBalance)
				require.InDelta(t, tc.balance, *stats.CurrentBalance, 1e-9)

				rawJSON, err := json.Marshal(stats)
				require.NoError(t, err)
				var decoded map[string]any
				require.NoError(t, json.Unmarshal(rawJSON, &decoded))
				require.Equal(t, true, decoded["balance_insufficient"])
				require.Equal(t, false, decoded["can_create"])
				require.Equal(t, float64(20), decoded["min_create_balance"])
				_, hasCurrent := decoded["current_balance"]
				require.True(t, hasCurrent, "current_balance must be present in JSON even when balance is 0")
			})
		}
	})

	t.Run("balance_exactly_20_allows_create_and_clears_balance_insufficient", func(t *testing.T) {
		repo := &ticketRepoStub{
			ticket: Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"},
			stats:  &TicketStats{Total: 0, CanCreate: true},
		}
		svc := NewTicketService(repo, &ticketUsersStub{
			user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: 20.0},
		})
		actor := TicketActor{UserID: 7}

		detail, err := svc.Create(ctx, actor, validInput)
		require.NoError(t, err)
		require.NotNil(t, detail)
		require.NotNil(t, repo.created)

		stats, err := svc.Stats(ctx, actor)
		require.NoError(t, err)
		require.False(t, stats.BalanceInsufficient)
		require.True(t, stats.CanCreate)
		require.InDelta(t, 20.0, stats.MinCreateBalance, 1e-9)
		require.NotNil(t, stats.CurrentBalance)
		require.InDelta(t, 20.0, *stats.CurrentBalance, 1e-9)
	})

	t.Run("admin_exempt_on_user_create_stats_and_create_for_user", func(t *testing.T) {
		repo := &ticketRepoStub{
			ticket: Ticket{ID: 10, UserID: 1, Status: "open", Priority: "normal"},
			stats:  &TicketStats{Total: 0, CanCreate: true},
		}
		svc := NewTicketService(repo, &ticketUsersStub{
			user: &UserAccount{ID: 1, Active: true, Admin: true, Balance: 0},
		})
		// Admin using user route is exempt even with 0 balance.
		_, err := svc.Create(ctx, TicketActor{UserID: 1, Admin: false}, validInput)
		require.NoError(t, err)
		require.NotNil(t, repo.created)

		userRouteStats, err := svc.Stats(ctx, TicketActor{UserID: 1, Admin: false})
		require.NoError(t, err)
		require.False(t, userRouteStats.BalanceInsufficient)
		require.True(t, userRouteStats.CanCreate)

		// Admin stats route omits user balance gate fields completely.
		adminRouteStats, err := svc.Stats(ctx, TicketActor{UserID: 1, Admin: true})
		require.NoError(t, err)
		require.Zero(t, adminRouteStats.MinCreateBalance)
		require.Nil(t, adminRouteStats.CurrentBalance)
		require.False(t, adminRouteStats.BalanceInsufficient)

		// Admin CreateForUser works for a 0-balance target user.
		_, err = svc.CreateForUser(ctx, TicketActor{UserID: 1, Admin: true}, AdminCreateTicketInput{
			UserID:  7,
			Subject: "Support outreach",
			Content: "We noticed an issue",
		})
		require.NoError(t, err)
	})

	t.Run("reply_and_attachment_rules_for_low_balance_users", func(t *testing.T) {
		// Low-balance user with existing ticket (Total > 0): Reply AND UploadAttachment both succeed!
		repoWithExisting := &ticketRepoStub{
			ticket: Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"},
			stats:  &TicketStats{Total: 1, Open: 1, CanCreate: true},
		}
		svcWithExisting := NewTicketService(repoWithExisting, &ticketUsersStub{
			user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: 0},
		})
		actor := TicketActor{UserID: 7}

		_, err := svcWithExisting.Reply(ctx, actor, 10, ReplyTicketInput{Content: "follow-up", ClientID: ticketTestUUID})
		require.NoError(t, err)
		require.True(t, repoWithExisting.mutated)

		att, err := svcWithExisting.UploadAttachment(ctx, actor, UploadTicketAttachmentInput{FileName: "proof.png", Data: validPNG})
		require.NoError(t, err)
		require.NotNil(t, att)

		// Low-balance bot with 0 existing tickets (Total == 0): UploadAttachment blocked BEFORE image decode.
		repoZeroTickets := &ticketRepoStub{
			ticket: Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"},
			stats:  &TicketStats{Total: 0, CanCreate: true},
		}
		svcZeroTickets := NewTicketService(repoZeroTickets, &ticketUsersStub{
			user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: 5.5},
		})
		_, err = svcZeroTickets.UploadAttachment(ctx, actor, UploadTicketAttachmentInput{FileName: "spam.png", Data: []byte("not-even-decoded")})
		require.Error(t, err)
		require.Equal(t, 403, infraerrors.Code(err))
		require.Equal(t, "TICKET_MIN_BALANCE_REQUIRED", infraerrors.Reason(err))
		require.Nil(t, repoZeroTickets.uploadedRecord)

		// Admin with 0 balance and 0 tickets can still upload attachments.
		svcAdminZero := NewTicketService(repoZeroTickets, &ticketUsersStub{
			user: &UserAccount{ID: 1, Active: true, Admin: true, Balance: 0},
		})
		attAdmin, err := svcAdminZero.UploadAttachment(ctx, TicketActor{UserID: 1, Admin: true}, UploadTicketAttachmentInput{FileName: "admin.png", Data: validPNG})
		require.NoError(t, err)
		require.NotNil(t, attAdmin)

		// Stats lookup error fails closed (does not bypass attachment gate).
		repoStatsErr := &ticketRepoStub{
			ticket:   Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"},
			statsErr: errors.New("stats db error"),
		}
		svcStatsErr := NewTicketService(repoStatsErr, &ticketUsersStub{
			user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: 0},
		})
		_, err = svcStatsErr.UploadAttachment(ctx, actor, UploadTicketAttachmentInput{FileName: "a.png", Data: validPNG})
		require.EqualError(t, err, "stats db error")
		require.Nil(t, repoStatsErr.uploadedRecord)
	})

	t.Run("setting_override_disables_or_adjusts_threshold", func(t *testing.T) {
		repo := &ticketRepoStub{
			ticket: Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"},
			stats:  &TicketStats{Total: 0, CanCreate: true},
		}
		svc := NewTicketService(repo, &ticketUsersStub{
			user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: 0},
		})
		settings := &ticketSettingRepoStub{values: map[string]string{SettingKeyTicketMinBalance: "0"}}
		svc.SetSettingRepository(settings)

		_, err := svc.Create(ctx, TicketActor{UserID: 7}, validInput)
		require.NoError(t, err, "ticket_min_balance=0 must disable the balance gate")

		// Negative threshold also disables the balance gate.
		settings.values[SettingKeyTicketMinBalance] = "-5"
		_, err = svc.Create(ctx, TicketActor{UserID: 7}, validInput)
		require.NoError(t, err, "negative ticket_min_balance must disable the balance gate")

		// Invalid / NaN / Inf values fall back safely to DefaultTicketMinCreateBalance (20).
		for _, bad := range []string{"abc", "NaN", "Inf", "-Inf", "   "} {
			settings.values[SettingKeyTicketMinBalance] = bad
			svc.users = &ticketUsersStub{user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: 19}}
			_, err = svc.Create(ctx, TicketActor{UserID: 7}, validInput)
			require.Equal(t, 403, infraerrors.Code(err), "raw=%q", bad)
			var appErr *infraerrors.ApplicationError
			require.ErrorAs(t, err, &appErr)
			require.Equal(t, "20", appErr.Metadata["min_balance"], "raw=%q", bad)
		}

		// Fractional setting value formats cleanly without rounding down to 20.
		settings.values[SettingKeyTicketMinBalance] = " 20.5 "
		svc.users = &ticketUsersStub{user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: 20.25}}
		_, err = svc.Create(ctx, TicketActor{UserID: 7}, validInput)
		require.Equal(t, 403, infraerrors.Code(err))
		var fracErr *infraerrors.ApplicationError
		require.ErrorAs(t, err, &fracErr)
		require.Equal(t, "20.5", fracErr.Metadata["min_balance"])
		require.Equal(t, "20.25", fracErr.Metadata["current_balance"])

		// SetEmailSender inherits settingReader when SetSettingRepository was not called.
		settings.values[SettingKeyTicketMinBalance] = "50"
		wired := NewTicketService(repo, &ticketUsersStub{
			user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: 30},
		})
		wired.SetEmailSender(&stubEmailSender{settings: settings})
		_, err = wired.Create(ctx, TicketActor{UserID: 7}, validInput)
		require.Equal(t, 403, infraerrors.Code(err))
		require.Equal(t, "TICKET_MIN_BALANCE_REQUIRED", infraerrors.Reason(err))
		var appErr *infraerrors.ApplicationError
		require.ErrorAs(t, err, &appErr)
		require.Equal(t, "50", appErr.Metadata["min_balance"])
	})
}

func TestTicketSubsiteOverridesAndDailyLimit(t *testing.T) {
	ctx := context.Background()
	subA := int64(101)
	subB := int64(202)
	validPNG := ticketTestImageBytes(t, "png", 4, 4)
	validInput := CreateTicketInput{
		Subject:  "Subsite ticket",
		Content:  "Need help",
		Category: "api",
		Priority: "normal",
		ClientID: ticketTestUUID,
	}

	settings := &ticketSettingRepoStub{
		values: map[string]string{
			SettingKeyTicketMinBalance:     "20",
			SettingKeyTicketDailyLimit:     "1",
			SubsiteTicketSettingsKey(subA): `{"min_balance":0,"daily_limit":3}`,
			SubsiteTicketSettingsKey(subB): `{"daily_limit":0}`,
		},
	}

	t.Run("subsite_A_overrides_min_balance_0_and_daily_limit_3", func(t *testing.T) {
		repo := &ticketRepoStub{
			ticket: Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"},
			stats:  &TicketStats{Total: 0, TodayCreated: 2, CanCreate: false},
		}
		svc := NewTicketService(repo, &ticketUsersStub{
			user: &UserAccount{ID: 7, Active: true, Admin: false, Balance: 0, SubsiteID: &subA},
		})
		svc.SetSettingRepository(settings)

		stats, err := svc.Stats(ctx, TicketActor{UserID: 7})
		require.NoError(t, err)
		require.Equal(t, float64(0), stats.MinCreateBalance)
		require.Equal(t, 3, stats.DailyLimit)
		require.Equal(t, 2, stats.TodayCreated)
		require.False(t, stats.BalanceInsufficient)
		require.True(t, stats.CanCreate, "2 < 3 must remain creatable")
		require.Nil(t, stats.NextCreateAt)

		// UploadAttachment for 0-ticket user honors subsite A min_balance=0
		att, err := svc.UploadAttachment(ctx, TicketActor{UserID: 7}, UploadTicketAttachmentInput{
			FileName: "shot.png",
			Data:     validPNG,
		})
		require.NoError(t, err)
		require.NotNil(t, att)

		// Create passes DailyLimit=3 down to repository
		_, err = svc.Create(ctx, TicketActor{UserID: 7}, validInput)
		require.NoError(t, err)
		require.NotNil(t, repo.created)
		require.NotNil(t, repo.created.DailyLimit)
		require.Equal(t, 3, *repo.created.DailyLimit)

		// When TodayCreated == 3, Stats marks CanCreate=false
		nextAt := time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC)
		repo.stats = &TicketStats{Total: 3, TodayCreated: 3, CanCreate: false, NextCreateAt: &nextAt}
		stats, err = svc.Stats(ctx, TicketActor{UserID: 7})
		require.NoError(t, err)
		require.False(t, stats.CanCreate)
		require.NotNil(t, stats.NextCreateAt)
	})

	t.Run("subsite_B_inherits_global_min_balance_and_disables_daily_limit", func(t *testing.T) {
		nextAt := time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC)
		repo := &ticketRepoStub{
			ticket: Ticket{ID: 10, UserID: 8, Status: "open", Priority: "normal"},
			stats:  &TicketStats{Total: 0, TodayCreated: 5, CanCreate: false, NextCreateAt: &nextAt},
		}
		// Balance 10 < global 20 -> blocked for Create and 0-ticket UploadAttachment
		svcLow := NewTicketService(repo, &ticketUsersStub{
			user: &UserAccount{ID: 8, Active: true, Admin: false, Balance: 10, SubsiteID: &subB},
		})
		svcLow.SetSettingRepository(settings)

		_, err := svcLow.Create(ctx, TicketActor{UserID: 8}, validInput)
		require.Equal(t, 403, infraerrors.Code(err))
		require.Equal(t, "TICKET_MIN_BALANCE_REQUIRED", infraerrors.Reason(err))

		_, err = svcLow.UploadAttachment(ctx, TicketActor{UserID: 8}, UploadTicketAttachmentInput{
			FileName: "shot.png",
			Data:     validPNG,
		})
		require.Equal(t, 403, infraerrors.Code(err))
		require.Equal(t, "TICKET_MIN_BALANCE_REQUIRED", infraerrors.Reason(err))

		// Balance 25 >= global 20 + daily_limit=0 -> Stats CanCreate=true, NextCreateAt=nil, Create passes DailyLimit=0
		svcOK := NewTicketService(repo, &ticketUsersStub{
			user: &UserAccount{ID: 8, Active: true, Admin: false, Balance: 25, SubsiteID: &subB},
		})
		svcOK.SetSettingRepository(settings)
		stats, err := svcOK.Stats(ctx, TicketActor{UserID: 8})
		require.NoError(t, err)
		require.Equal(t, float64(20), stats.MinCreateBalance)
		require.Equal(t, 0, stats.DailyLimit)
		require.True(t, stats.CanCreate)
		require.Nil(t, stats.NextCreateAt)

		_, err = svcOK.Create(ctx, TicketActor{UserID: 8}, validInput)
		require.NoError(t, err)
		require.NotNil(t, repo.created.DailyLimit)
		require.Equal(t, 0, *repo.created.DailyLimit)
	})

	t.Run("main_site_user_is_isolated_from_subsite_overrides", func(t *testing.T) {
		repo := &ticketRepoStub{
			ticket: Ticket{ID: 10, UserID: 9, Status: "open", Priority: "normal"},
			stats:  &TicketStats{Total: 0, TodayCreated: 0, CanCreate: true},
		}
		svc := NewTicketService(repo, &ticketUsersStub{
			user: &UserAccount{ID: 9, Active: true, Admin: false, Balance: 5, SubsiteID: nil},
		})
		svc.SetSettingRepository(settings)

		_, err := svc.Create(ctx, TicketActor{UserID: 9}, validInput)
		require.Equal(t, 403, infraerrors.Code(err))
		require.Equal(t, "TICKET_MIN_BALANCE_REQUIRED", infraerrors.Reason(err))
	})
}

type scopedStatsTicketRepoStub struct {
	*ticketRepoStub
	lastStatsFilter TicketStatsFilter
}

func (r *scopedStatsTicketRepoStub) StatsWithFilter(ctx context.Context, actor TicketActor, filter TicketStatsFilter) (*TicketStats, error) {
	r.lastStatsFilter = filter
	return r.Stats(ctx, actor)
}

func TestTicketServiceAdminScopeNormalizationAndValidation(t *testing.T) {
	ctx := context.Background()
	subID := int64(42)
	zeroID := int64(0)

	t.Run("admin_list_and_stats_default_to_main_and_reject_invalid_combinations", func(t *testing.T) {
		baseRepo := &ticketRepoStub{
			ticket: Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"},
			stats:  &TicketStats{Total: 3, Open: 2, Unread: 1},
		}
		repo := &scopedStatsTicketRepoStub{ticketRepoStub: baseRepo}
		svc := NewTicketService(repo, &ticketUsersStub{
			user: &UserAccount{ID: 1, Active: true, Admin: true},
		})
		adminActor := TicketActor{UserID: 1, Admin: true}

		// Default List -> scope=main
		_, _, err := svc.List(ctx, adminActor, TicketFilter{PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20}})
		require.NoError(t, err)
		require.Equal(t, TicketScopeMain, baseRepo.lastFilter.Scope)
		require.Nil(t, baseRepo.lastFilter.SubsiteID)

		// Default Stats -> scope=main
		_, err = svc.Stats(ctx, adminActor)
		require.NoError(t, err)
		require.Equal(t, TicketScopeMain, repo.lastStatsFilter.Scope)
		require.Nil(t, repo.lastStatsFilter.SubsiteID)

		// Explicit subsite_id without scope infers scope=subsite
		_, _, err = svc.List(ctx, adminActor, TicketFilter{PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20}, SubsiteID: &subID})
		require.NoError(t, err)
		require.Equal(t, TicketScopeSubsite, baseRepo.lastFilter.Scope)
		require.Equal(t, &subID, baseRepo.lastFilter.SubsiteID)

		// Explicit scope=subsite + subsite_id on StatsWithFilter
		_, err = svc.StatsWithFilter(ctx, adminActor, TicketStatsFilter{Scope: TicketScopeSubsite, SubsiteID: &subID})
		require.NoError(t, err)
		require.Equal(t, TicketScopeSubsite, repo.lastStatsFilter.Scope)
		require.Equal(t, &subID, repo.lastStatsFilter.SubsiteID)

		// Conflicting scope=main + subsite_id -> 400
		_, _, err = svc.List(ctx, adminActor, TicketFilter{PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20}, Scope: TicketScopeMain, SubsiteID: &subID})
		require.Equal(t, 400, infraerrors.Code(err))

		// Invalid scope -> 400
		_, err = svc.StatsWithFilter(ctx, adminActor, TicketStatsFilter{Scope: "bogus"})
		require.Equal(t, 400, infraerrors.Code(err))

		// Non-positive subsite_id -> 400
		_, err = svc.StatsWithFilter(ctx, adminActor, TicketStatsFilter{Scope: TicketScopeSubsite, SubsiteID: &zeroID})
		require.Equal(t, 400, infraerrors.Code(err))
	})

	t.Run("non_admin_cannot_pass_scope_or_subsite_id", func(t *testing.T) {
		svc, _, actor := supportTicketTestService(false)
		_, _, err := svc.List(ctx, actor, TicketFilter{PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20}, Scope: TicketScopeSubsite})
		require.Equal(t, 400, infraerrors.Code(err))
		_, err = svc.StatsWithFilter(ctx, actor, TicketStatsFilter{SubsiteID: &subID})
		require.Equal(t, 400, infraerrors.Code(err))
	})

	t.Run("send_admin_notify_email_skips_subsite_customers_but_notifies_for_subsite_owners", func(t *testing.T) {
		// Subsite end-customer (requester.SubsiteID > 0): skipped BEFORE resolving admin recipient.
		repo := &ticketRepoStub{ticket: Ticket{ID: 10, UserID: 7, SubsiteID: &subID, Status: "open"}}
		sender := &ticketEmailSenderSpy{settings: &ticketSettingRepoStub{values: map[string]string{}}}
		svc := NewTicketService(repo, &ticketUsersStub{
			user:  &UserAccount{ID: 7, Active: true, Email: "subuser@example.test", SubsiteID: &subID},
			admin: nil, // intentionally unset to verify skip precedes admin recipient lookup
		})
		svc.SetEmailSender(sender)
		err := svc.SendAdminNotifyEmail(ctx, &TicketDetail{
			Ticket:   &Ticket{ID: 10, UserID: 7, SubsiteID: &subID, Subject: "Subsite help"},
			Messages: []TicketMessage{{ID: 1, AuthorRole: "user", Kind: "reply", Content: "hi"}},
		}, 1)
		require.NoError(t, err)
		require.Equal(t, 0, sender.sendCount)

		// Subsite owner (requester.SubsiteID == nil) submitting a platform ticket: still notifies main-site admin.
		ownerSender := &ticketEmailSenderSpy{settings: &ticketSettingRepoStub{values: map[string]string{}}}
		ownerSvc := NewTicketService(repo, &ticketUsersStub{
			user:  &UserAccount{ID: 8, Active: true, Email: "owner@example.test", SubsiteID: nil},
			admin: &UserAccount{ID: 1, Active: true, Admin: true, Email: "boss@example.test"},
		})
		ownerSvc.SetEmailSender(ownerSender)
		err = ownerSvc.SendAdminNotifyEmail(ctx, &TicketDetail{
			Ticket:   &Ticket{ID: 11, UserID: 8, SubsiteID: &subID, Subject: "Platform support"},
			Messages: []TicketMessage{{ID: 2, AuthorRole: "user", Kind: "reply", Content: "need help"}},
		}, 2)
		require.NoError(t, err)
		require.Equal(t, 1, ownerSender.sendCount)
	})
}

type ticketEmailSenderSpy struct {
	settings  SettingReader
	sendCount int
}

func (s *ticketEmailSenderSpy) SettingReader() SettingReader { return s.settings }
func (s *ticketEmailSenderSpy) ResolveRecipientLocale(context.Context, int64, string) string {
	return EmailLocaleChinese
}
func (s *ticketEmailSenderSpy) HasSubsiteResolver() bool { return false }
func (s *ticketEmailSenderSpy) ResolveSubsiteOriginByUserID(context.Context, int64) (string, bool) {
	return "", false
}
func (s *ticketEmailSenderSpy) Send(context.Context, EmailSendInput) error {
	s.sendCount++
	return nil
}
func (s *ticketEmailSenderSpy) IsReceiptError(error) bool { return false }

func TestNormalizeTicketScope_RejectsScopeAllWithSubsiteID(t *testing.T) {
	admin := TicketActor{UserID: 1, Admin: true}
	subID := int64(12)

	_, _, err := normalizeTicketScope(admin, TicketScopeAll, &subID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "scope=all")

	scope, gotSub, err := normalizeTicketScope(admin, TicketScopeAll, nil)
	require.NoError(t, err)
	require.Equal(t, TicketScopeAll, scope)
	require.Nil(t, gotSub)

	scope, gotSub, err = normalizeTicketScope(admin, TicketScopeSubsite, &subID)
	require.NoError(t, err)
	require.Equal(t, TicketScopeSubsite, scope)
	require.NotNil(t, gotSub)
	require.Equal(t, subID, *gotSub)
}

func TestDeleteAdminMessage_GuardsAndResult(t *testing.T) {
	s, _, _ := supportTicketTestService(true)
	_, err := s.DeleteAdminMessage(context.Background(), TicketActor{UserID: 7, Admin: false}, 10, 22)
	require.ErrorIs(t, err, ErrTicketNotFound)

	_, err = s.DeleteAdminMessage(context.Background(), TicketActor{UserID: 1, Admin: true}, 0, 22)
	require.Error(t, err)

	_, err = s.DeleteAdminMessage(context.Background(), TicketActor{UserID: 1, Admin: true}, 10, 0)
	require.Error(t, err)

	res, err := s.DeleteAdminMessage(context.Background(), TicketActor{UserID: 1, Admin: true}, 10, 22)
	require.NoError(t, err)
	require.Equal(t, int64(22), res.DeletedMessageID)
	require.True(t, res.EmailCancelled)
}
