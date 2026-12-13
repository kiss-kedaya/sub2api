//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	subticket "github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type memTicketAttachmentEntry struct {
	att        subticket.TicketAttachment
	uploaderID int64
	data       []byte
}

type memSubsiteTicketEntry struct {
	subsiteID int64
	ticket    subticket.Ticket
	messages  []service.SubsiteTicketMessageItem
}

type fakeTicketAttachmentSubsiteRepo struct {
	*fakeConsoleSubsiteRepo
	mu          sync.Mutex
	nextAttID   int64
	nextTkID    int64
	nextMsgID   int64
	attachments map[int64]*memTicketAttachmentEntry
	tickets     map[int64]*memSubsiteTicketEntry
}

func newFakeTicketAttachmentSubsiteRepo(subsites ...*service.Subsite) *fakeTicketAttachmentSubsiteRepo {
	base := &fakeConsoleSubsiteRepo{
		subsites: make(map[int64]*service.Subsite, len(subsites)),
	}
	for _, s := range subsites {
		base.subsites[s.ID] = s
	}
	return &fakeTicketAttachmentSubsiteRepo{
		fakeConsoleSubsiteRepo: base,
		attachments:            make(map[int64]*memTicketAttachmentEntry),
		tickets:                make(map[int64]*memSubsiteTicketEntry),
	}
}

func (r *fakeTicketAttachmentSubsiteRepo) UploadSubsiteTicketAttachment(_ context.Context, _, ownerUserID int64, record subticket.TicketAttachmentRecord) (*subticket.TicketAttachment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextAttID++
	att := subticket.TicketAttachment{
		ID:          r.nextAttID,
		FileName:    record.FileName,
		ContentType: record.ContentType,
		SizeBytes:   record.SizeBytes,
		Width:       record.Width,
		Height:      record.Height,
		CreatedAt:   time.Now().UTC(),
	}
	r.attachments[att.ID] = &memTicketAttachmentEntry{
		att:        att,
		uploaderID: ownerUserID,
		data:       append([]byte(nil), record.Data...),
	}
	cp := att
	return &cp, nil
}

func (r *fakeTicketAttachmentSubsiteRepo) DeletePendingSubsiteTicketAttachment(_ context.Context, _, ownerUserID, attachmentID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.attachments[attachmentID]
	if ok && entry.uploaderID == ownerUserID && entry.att.MessageID == nil && entry.att.TicketID == nil {
		delete(r.attachments, attachmentID)
	}
	return nil
}

func (r *fakeTicketAttachmentSubsiteRepo) GetSubsiteTicketAttachment(_ context.Context, subsiteID, _, ticketID, attachmentID int64) (*subticket.TicketAttachmentContent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tk, ok := r.tickets[ticketID]
	if !ok || tk.subsiteID != subsiteID {
		return nil, subticket.ErrTicketAttachmentNotFound
	}
	entry, ok := r.attachments[attachmentID]
	if !ok || entry.att.TicketID == nil || *entry.att.TicketID != ticketID || entry.att.MessageID == nil {
		return nil, subticket.ErrTicketAttachmentNotFound
	}
	return &subticket.TicketAttachmentContent{
		TicketAttachment: entry.att,
		Data:             append([]byte(nil), entry.data...),
	}, nil
}

func (r *fakeTicketAttachmentSubsiteRepo) bindAttachmentsLocked(ticketID, msgID, ownerUserID int64, ids []int64) ([]subticket.TicketAttachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	for _, id := range ids {
		entry, ok := r.attachments[id]
		if !ok || entry.uploaderID != ownerUserID || entry.att.TicketID != nil || entry.att.MessageID != nil {
			return nil, subticket.ErrTicketAttachmentInvalid
		}
	}
	out := make([]subticket.TicketAttachment, 0, len(ids))
	for _, id := range ids {
		entry := r.attachments[id]
		tid := ticketID
		mid := msgID
		entry.att.TicketID = &tid
		entry.att.MessageID = &mid
		out = append(out, entry.att)
	}
	return out, nil
}

func (r *fakeTicketAttachmentSubsiteRepo) CreateSubsiteOwnerTicket(ctx context.Context, subsiteID, ownerUserID int64, subject, content, priority string) (*service.SubsiteTicketDetail, error) {
	return r.CreateSubsiteOwnerTicketWithAttachments(ctx, subsiteID, ownerUserID, subject, content, priority, nil, false)
}

func (r *fakeTicketAttachmentSubsiteRepo) CreateSubsiteOwnerTicketWithAttachments(_ context.Context, subsiteID, ownerUserID int64, subject, content, priority string, attachmentIDs []int64, imageOnly bool) (*service.SubsiteTicketDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	nextTk := r.nextTkID + 1
	nextMsg := r.nextMsgID + 1
	atts, err := r.bindAttachmentsLocked(nextTk, nextMsg, ownerUserID, attachmentIDs)
	if err != nil {
		return nil, err
	}
	r.nextTkID = nextTk
	r.nextMsgID = nextMsg
	sid := subsiteID
	now := time.Now().UTC()
	entry := &memSubsiteTicketEntry{
		subsiteID: subsiteID,
		ticket: subticket.Ticket{
			ID:        r.nextTkID,
			UserID:    ownerUserID,
			SubsiteID: &sid,
			Subject:   subject,
			Priority:  priority,
			Status:    "open",
			CreatedAt: now,
			UpdatedAt: now,
		},
		messages: []service.SubsiteTicketMessageItem{{
			ID:          r.nextMsgID,
			SenderID:    ownerUserID,
			SenderRole:  "subsite_owner",
			SenderName:  "owner",
			Content:     content,
			ImageOnly:   imageOnly,
			Attachments: atts,
			CreatedAt:   now,
		}},
	}
	r.tickets[entry.ticket.ID] = entry
	return &service.SubsiteTicketDetail{Ticket: entry.ticket, Messages: append([]service.SubsiteTicketMessageItem(nil), entry.messages...)}, nil
}

func (r *fakeTicketAttachmentSubsiteRepo) GetSubsiteTicketDetail(_ context.Context, subsiteID, _, ticketID int64) (*service.SubsiteTicketDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.tickets[ticketID]
	if !ok || entry.subsiteID != subsiteID {
		return nil, subticket.ErrTicketNotFound
	}
	return &service.SubsiteTicketDetail{
		Ticket:   entry.ticket,
		Messages: append([]service.SubsiteTicketMessageItem(nil), entry.messages...),
	}, nil
}

func (r *fakeTicketAttachmentSubsiteRepo) ReplySubsiteTicket(ctx context.Context, subsiteID, ownerUserID, ticketID int64, content string) (*service.SubsiteTicketMessageItem, error) {
	return r.ReplySubsiteTicketWithAttachments(ctx, subsiteID, ownerUserID, ticketID, content, nil, false)
}

func (r *fakeTicketAttachmentSubsiteRepo) ReplySubsiteTicketWithAttachments(_ context.Context, subsiteID, ownerUserID, ticketID int64, content string, attachmentIDs []int64, imageOnly bool) (*service.SubsiteTicketMessageItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.tickets[ticketID]
	if !ok || entry.subsiteID != subsiteID {
		return nil, subticket.ErrTicketNotFound
	}
	r.nextMsgID++
	atts, err := r.bindAttachmentsLocked(ticketID, r.nextMsgID, ownerUserID, attachmentIDs)
	if err != nil {
		return nil, err
	}
	msg := service.SubsiteTicketMessageItem{
		ID:          r.nextMsgID,
		SenderID:    ownerUserID,
		SenderRole:  "subsite_owner",
		SenderName:  "owner",
		Content:     content,
		ImageOnly:   imageOnly,
		Attachments: atts,
		CreatedAt:   time.Now().UTC(),
	}
	entry.messages = append(entry.messages, msg)
	return &msg, nil
}

func buildPNGForHandlerTest(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 10, 6))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func newMultipartUploadRequest(t *testing.T, url, fieldName, fileName string, payload []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile(fieldName, fileName)
	require.NoError(t, err)
	_, err = fw.Write(payload)
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	req := httptest.NewRequest(http.MethodPost, url, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func newSubsiteAdminTicketTestRouter(h *SubsiteAdminHandler, sub *service.Subsite) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/subsite-admin")
	g.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID, Concurrency: 1})
		c.Set(string(middleware2.ContextKeySubsiteOwnerSubsite), sub)
		c.Next()
	})
	g.POST("/tickets", h.CreateTicket)
	g.POST("/tickets/attachments", h.UploadTicketAttachment)
	g.DELETE("/tickets/attachments/:attachmentId", h.DeletePendingTicketAttachment)
	g.GET("/tickets/:id", h.GetTicket)
	g.GET("/tickets/:id/attachments/:attachmentId", h.GetTicketAttachment)
	g.POST("/tickets/:id/reply", h.ReplyTicket)
	return r
}

func TestSubsiteAdminHandler_TicketAttachmentsLifecycleAndCrossSubsiteIDOR(t *testing.T) {
	subA := &service.Subsite{ID: 101, OwnerUserID: 1001, Status: service.SubsiteStatusActive, SiteName: "SubA"}
	subB := &service.Subsite{ID: 202, OwnerUserID: 2002, Status: service.SubsiteStatusActive, SiteName: "SubB"}
	repo := newFakeTicketAttachmentSubsiteRepo(subA, subB)
	subSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)

	routerA := newSubsiteAdminTicketTestRouter(h, subA)
	routerB := newSubsiteAdminTicketTestRouter(h, subB)
	pngData := buildPNGForHandlerTest(t)

	// 1) Owner A uploads valid PNG attachment -> 200
	w := httptest.NewRecorder()
	routerA.ServeHTTP(w, newMultipartUploadRequest(t, "/api/v1/subsite-admin/tickets/attachments", "file", "shot.png", pngData))
	require.Equal(t, http.StatusOK, w.Code)
	var upResp struct {
		Code int                        `json:"code"`
		Data subticket.TicketAttachment `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &upResp))
	require.Equal(t, int64(1), upResp.Data.ID)
	require.Equal(t, "image/png", upResp.Data.ContentType)
	att1ID := upResp.Data.ID

	// 2) Owner A uploads SVG -> rejected 400
	wSVG := httptest.NewRecorder()
	routerA.ServeHTTP(wSVG, newMultipartUploadRequest(t, "/api/v1/subsite-admin/tickets/attachments", "file", "bad.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)))
	require.Equal(t, http.StatusBadRequest, wSVG.Code)

	// 3) Owner A uploads plain text -> rejected 400
	wTxt := httptest.NewRecorder()
	routerA.ServeHTTP(wTxt, newMultipartUploadRequest(t, "/api/v1/subsite-admin/tickets/attachments", "file", "bad.txt", []byte("hello")))
	require.Equal(t, http.StatusBadRequest, wTxt.Code)

	// 4) Owner B tries to steal Owner A's pending attachment on create -> rejected 400
	wStealCreate := httptest.NewRecorder()
	reqStealCreate := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/tickets", bytes.NewBufferString(`{"subject":"steal","content":"","attachment_ids":[1]}`))
	reqStealCreate.Header.Set("Content-Type", "application/json")
	routerB.ServeHTTP(wStealCreate, reqStealCreate)
	require.Equal(t, http.StatusBadRequest, wStealCreate.Code)

	// 5) Owner A creates image-only ticket binding att1 -> 200 with attachments
	wCreate := httptest.NewRecorder()
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/tickets", bytes.NewBufferString(`{"subject":"图片工单","content":"","attachment_ids":[1]}`))
	reqCreate.Header.Set("Content-Type", "application/json")
	routerA.ServeHTTP(wCreate, reqCreate)
	require.Equal(t, http.StatusOK, wCreate.Code)
	var createResp struct {
		Data subsiteTicketDetailDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCreate.Body.Bytes(), &createResp))
	require.Equal(t, int64(1), createResp.Data.ID)
	require.Len(t, createResp.Data.Messages, 1)
	require.True(t, createResp.Data.Messages[0].ImageOnly)
	require.Len(t, createResp.Data.Messages[0].Attachments, 1)
	require.Equal(t, att1ID, createResp.Data.Messages[0].Attachments[0].ID)

	// 6) Owner A uploads second image and replies with text + image -> 200 with attachments
	wUp2 := httptest.NewRecorder()
	routerA.ServeHTTP(wUp2, newMultipartUploadRequest(t, "/api/v1/subsite-admin/tickets/attachments", "file", "reply.png", pngData))
	require.Equal(t, http.StatusOK, wUp2.Code)

	wReply := httptest.NewRecorder()
	reqReply := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/tickets/1/reply", bytes.NewBufferString(`{"content":"请看截图","attachment_ids":[2]}`))
	reqReply.Header.Set("Content-Type", "application/json")
	routerA.ServeHTTP(wReply, reqReply)
	require.Equal(t, http.StatusOK, wReply.Code)
	var replyResp struct {
		Data subsiteTicketMessageDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wReply.Body.Bytes(), &replyResp))
	require.Equal(t, "请看截图", replyResp.Data.Content)
	require.False(t, replyResp.Data.ImageOnly)
	require.Len(t, replyResp.Data.Attachments, 1)
	require.Equal(t, int64(2), replyResp.Data.Attachments[0].ID)

	// 7) Owner A reads own ticket attachment -> 200 with private cache & security headers
	wGet := httptest.NewRecorder()
	routerA.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/tickets/1/attachments/1", nil))
	require.Equal(t, http.StatusOK, wGet.Code)
	require.Equal(t, "image/png", wGet.Header().Get("Content-Type"))
	require.Equal(t, "private, no-store", wGet.Header().Get("Cache-Control"))
	require.Equal(t, "Authorization, Cookie", wGet.Header().Get("Vary"))
	require.Equal(t, "nosniff", wGet.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "default-src 'none'; sandbox", wGet.Header().Get("Content-Security-Policy"))
	require.Equal(t, pngData, wGet.Body.Bytes())

	// 8) Cross-subsite IDOR: Owner B reads Owner A's ticket attachment -> 404
	wCrossGet := httptest.NewRecorder()
	routerB.ServeHTTP(wCrossGet, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/tickets/1/attachments/1", nil))
	require.Equal(t, http.StatusNotFound, wCrossGet.Code)

	// 9) Cross-subsite IDOR: Owner B uploads own image then tries to reply to Owner A's ticket -> 404
	wUpB := httptest.NewRecorder()
	routerB.ServeHTTP(wUpB, newMultipartUploadRequest(t, "/api/v1/subsite-admin/tickets/attachments", "file", "b.png", pngData))
	require.Equal(t, http.StatusOK, wUpB.Code)
	wCrossReply := httptest.NewRecorder()
	reqCrossReply := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/tickets/1/reply", bytes.NewBufferString(`{"content":"hijack","attachment_ids":[3]}`))
	reqCrossReply.Header.Set("Content-Type", "application/json")
	routerB.ServeHTTP(wCrossReply, reqCrossReply)
	require.Equal(t, http.StatusNotFound, wCrossReply.Code)

	// 10) Owner A tries to bind Owner B's pending attachment #3 on Owner A's own ticket -> 400
	wStealReply := httptest.NewRecorder()
	reqStealReply := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/tickets/1/reply", bytes.NewBufferString(`{"content":"steal","attachment_ids":[3]}`))
	reqStealReply.Header.Set("Content-Type", "application/json")
	routerA.ServeHTTP(wStealReply, reqStealReply)
	require.Equal(t, http.StatusBadRequest, wStealReply.Code)

	// 11) Foreign owner A cannot delete Owner B's pending attachment #3; Owner B can delete #3
	wForeignDel := httptest.NewRecorder()
	routerA.ServeHTTP(wForeignDel, httptest.NewRequest(http.MethodDelete, "/api/v1/subsite-admin/tickets/attachments/3", nil))
	require.Equal(t, http.StatusOK, wForeignDel.Code)
	repo.mu.Lock()
	_, stillExists := repo.attachments[3]
	repo.mu.Unlock()
	require.True(t, stillExists, "foreign owner DELETE must not remove another owner's pending attachment")

	wDel := httptest.NewRecorder()
	routerB.ServeHTTP(wDel, httptest.NewRequest(http.MethodDelete, "/api/v1/subsite-admin/tickets/attachments/3", nil))
	require.Equal(t, http.StatusOK, wDel.Code)
	repo.mu.Lock()
	_, afterOwnDelete := repo.attachments[3]
	repo.mu.Unlock()
	require.False(t, afterOwnDelete, "owner DELETE must remove their own pending attachment")
}
