package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
)

// ticketSubsiteMetaResolver resolves subsite names & primary domains for super-admin ticket views.
type ticketSubsiteMetaResolver interface {
	AdminResolveSubsiteDisplayMeta(ctx context.Context, subsiteIDs []int64) map[int64]service.AdminSubsiteDisplayMeta
}

type TicketHandler struct {
	tickets             *ticket.TicketService
	subsiteMetaResolver ticketSubsiteMetaResolver
}

func NewTicketHandler(tickets *ticket.TicketService) *TicketHandler {
	return &TicketHandler{tickets: tickets}
}

// SetSubsiteMetaResolver attaches an optional subsite metadata resolver for admin ticket views.
func (h *TicketHandler) SetSubsiteMetaResolver(resolver ticketSubsiteMetaResolver) {
	if h == nil {
		return
	}
	h.subsiteMetaResolver = resolver
}

func (h *TicketHandler) enrichAdminTickets(ctx context.Context, items []ticket.Ticket) {
	if h == nil || h.subsiteMetaResolver == nil || len(items) == 0 {
		return
	}
	subsiteIDs := make([]int64, 0, len(items))
	for i := range items {
		if items[i].SubsiteID != nil && *items[i].SubsiteID > 0 {
			subsiteIDs = append(subsiteIDs, *items[i].SubsiteID)
		}
	}
	if len(subsiteIDs) == 0 {
		return
	}
	meta := h.subsiteMetaResolver.AdminResolveSubsiteDisplayMeta(ctx, subsiteIDs)
	if len(meta) == 0 {
		return
	}
	for i := range items {
		if items[i].SubsiteID == nil {
			continue
		}
		if info, ok := meta[*items[i].SubsiteID]; ok {
			items[i].SubsiteName = info.Name
			items[i].SubsiteDomain = info.Domain
		}
	}
}

func (h *TicketHandler) enrichAdminTicketDetail(ctx context.Context, detail *ticket.TicketDetail) {
	if h == nil || h.subsiteMetaResolver == nil || detail == nil || detail.Ticket == nil {
		return
	}
	if detail.Ticket.SubsiteID == nil || *detail.Ticket.SubsiteID <= 0 {
		return
	}
	meta := h.subsiteMetaResolver.AdminResolveSubsiteDisplayMeta(ctx, []int64{*detail.Ticket.SubsiteID})
	if info, ok := meta[*detail.Ticket.SubsiteID]; ok {
		detail.Ticket.SubsiteName = info.Name
		detail.Ticket.SubsiteDomain = info.Domain
	}
}

func parseAdminTicketScope(c *gin.Context) (string, *int64, bool) {
	rawScope := strings.ToLower(strings.TrimSpace(c.Query("scope")))
	if rawScope == "" {
		rawScope = strings.ToLower(strings.TrimSpace(c.Query("source")))
	}
	var subsiteID *int64
	if rawSubsiteID := strings.TrimSpace(c.Query("subsite_id")); rawSubsiteID != "" {
		parsedID, err := strconv.ParseInt(rawSubsiteID, 10, 64)
		if err != nil || parsedID <= 0 {
			response.BadRequest(c, "invalid subsite_id parameter")
			return "", nil, false
		}
		subsiteID = &parsedID
	}
	switch rawScope {
	case "":
		if subsiteID != nil {
			return ticket.TicketScopeSubsite, subsiteID, true
		}
		return ticket.TicketScopeMain, nil, true
	case ticket.TicketScopeMain:
		if subsiteID != nil {
			response.BadRequest(c, "subsite_id cannot be combined with scope=main")
			return "", nil, false
		}
		return ticket.TicketScopeMain, nil, true
	case ticket.TicketScopeSubsite:
		return ticket.TicketScopeSubsite, subsiteID, true
	case ticket.TicketScopeAll:
		if subsiteID != nil {
			response.BadRequest(c, "subsite_id cannot be combined with scope=all")
			return "", nil, false
		}
		return ticket.TicketScopeAll, nil, true
	default:
		response.BadRequest(c, "invalid scope parameter")
		return "", nil, false
	}
}

func ticketActor(c *gin.Context, admin bool) (ticket.TicketActor, bool) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "authentication required")
		return ticket.TicketActor{}, false
	}
	if admin {
		role, ok := middleware.GetUserRoleFromContext(c)
		if !ok || role != service.RoleAdmin {
			response.Forbidden(c, "admin access required")
			return ticket.TicketActor{}, false
		}
	}
	return ticket.TicketActor{UserID: subject.UserID, Admin: admin}, true
}

func ticketID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid ticket ID")
		return 0, false
	}
	return id, true
}

func ticketBody(c *gin.Context, body any) bool {
	// 10,000 Unicode runes also fit when JSON encodes them as escape sequences.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128*1024)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(body); err != nil {
		response.BadRequest(c, "invalid ticket request body")
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		response.BadRequest(c, "invalid ticket request body")
		return false
	}
	return true
}

func (h *TicketHandler) ticketDetailResponse(c *gin.Context, detail *ticket.TicketDetail, err error, admin bool) {
	if response.ErrorFrom(c, err) {
		return
	}
	if admin {
		h.enrichAdminTicketDetail(c.Request.Context(), detail)
	} else {
		if detail != nil && detail.Ticket != nil {
			detail.Ticket.UserEmail = ""
			detail.Ticket.UserName = ""
			detail.Ticket.SubsiteID = nil
			detail.Ticket.SubsiteName = ""
			detail.Ticket.SubsiteDomain = ""
		}
		if detail != nil {
			detail.Requester = nil
		}
	}
	response.Success(c, detail)
}

func (h *TicketHandler) List(c *gin.Context)                    { h.list(c, false) }
func (h *TicketHandler) AdminList(c *gin.Context)               { h.list(c, true) }
func (h *TicketHandler) Stats(c *gin.Context)                   { h.stats(c, false) }
func (h *TicketHandler) AdminStats(c *gin.Context)              { h.stats(c, true) }
func (h *TicketHandler) Detail(c *gin.Context)                  { h.detail(c, false) }
func (h *TicketHandler) AdminDetail(c *gin.Context)             { h.detail(c, true) }
func (h *TicketHandler) Reply(c *gin.Context)                   { h.reply(c, false) }
func (h *TicketHandler) AdminReply(c *gin.Context)              { h.reply(c, true) }
func (h *TicketHandler) Update(c *gin.Context)                  { h.update(c, false) }
func (h *TicketHandler) AdminUpdate(c *gin.Context)             { h.update(c, true) }
func (h *TicketHandler) MarkRead(c *gin.Context)                { h.markRead(c, false) }
func (h *TicketHandler) AdminMarkRead(c *gin.Context)           { h.markRead(c, true) }
func (h *TicketHandler) UploadAttachment(c *gin.Context)        { h.uploadAttachment(c, false) }
func (h *TicketHandler) AdminUploadAttachment(c *gin.Context)   { h.uploadAttachment(c, true) }
func (h *TicketHandler) GetAttachment(c *gin.Context)           { h.getAttachment(c, false) }
func (h *TicketHandler) AdminGetAttachment(c *gin.Context)      { h.getAttachment(c, true) }
func (h *TicketHandler) DeletePendingAttachment(c *gin.Context) { h.deletePendingAttachment(c, false) }
func (h *TicketHandler) AdminDeletePendingAttachment(c *gin.Context) {
	h.deletePendingAttachment(c, true)
}

func (h *TicketHandler) AdminDeleteMessage(c *gin.Context) {
	actor, ok := ticketActor(c, true)
	if !ok {
		return
	}
	id, ok := ticketID(c)
	if !ok {
		return
	}
	messageID, err := strconv.ParseInt(c.Param("messageId"), 10, 64)
	if err != nil || messageID <= 0 {
		response.BadRequest(c, "invalid message id")
		return
	}
	res, err := h.tickets.DeleteAdminMessage(c.Request.Context(), actor, id, messageID)
	if response.ErrorFrom(c, err) {
		return
	}
	if res != nil && res.Detail != nil {
		h.enrichAdminTicketDetail(c.Request.Context(), res.Detail)
	}
	response.Success(c, res)
}

func (h *TicketHandler) list(c *gin.Context, admin bool) {
	actor, ok := ticketActor(c, admin)
	if !ok {
		return
	}
	page, size := response.ParsePagination(c)
	size = min(size, 100)
	for _, parameter := range []struct {
		name   string
		target *int
	}{{"page", &page}, {"page_size", &size}} {
		if raw, exists := c.GetQuery(parameter.name); exists {
			value, err := strconv.Atoi(raw)
			if err != nil || value < 1 || (parameter.name == "page_size" && value > 100) {
				response.BadRequest(c, "invalid pagination")
				return
			}
			*parameter.target = value
		}
	}
	size = response.ClampPageSize(c, size)
	filter := ticket.TicketFilter{PaginationParams: pagination.PaginationParams{Page: page, PageSize: size},
		Search: c.Query("search"), Status: c.Query("status"), Priority: c.Query("priority"), Category: c.Query("category"), AssignedTo: c.Query("assigned_to")}
	if admin {
		scope, subsiteID, valid := parseAdminTicketScope(c)
		if !valid {
			return
		}
		filter.Scope = scope
		filter.SubsiteID = subsiteID
	}
	items, total, err := h.tickets.List(c.Request.Context(), actor, filter)
	if response.ErrorFrom(c, err) {
		return
	}
	if admin {
		h.enrichAdminTickets(c.Request.Context(), items)
	} else {
		for i := range items {
			items[i].UserEmail = ""
			items[i].UserName = ""
			items[i].SubsiteID = nil
			items[i].SubsiteName = ""
			items[i].SubsiteDomain = ""
		}
	}
	response.Paginated(c, items, total, page, size)
}

func (h *TicketHandler) stats(c *gin.Context, admin bool) {
	actor, ok := ticketActor(c, admin)
	if !ok {
		return
	}
	var statsFilter ticket.TicketStatsFilter
	if admin {
		scope, subsiteID, valid := parseAdminTicketScope(c)
		if !valid {
			return
		}
		statsFilter.Scope = scope
		statsFilter.SubsiteID = subsiteID
	}
	stats, err := h.tickets.StatsWithFilter(c.Request.Context(), actor, statsFilter)
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, stats)
}

func (h *TicketHandler) detail(c *gin.Context, admin bool) {
	actor, ok := ticketActor(c, admin)
	if !ok {
		return
	}
	id, ok := ticketID(c)
	if !ok {
		return
	}
	var before int64
	if raw, exists := c.GetQuery("before_id"); exists {
		var err error
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before <= 0 {
			response.BadRequest(c, "invalid before_id")
			return
		}
	}
	detail, err := h.tickets.Detail(c.Request.Context(), actor, id, before)
	h.ticketDetailResponse(c, detail, err, admin)
}

func (h *TicketHandler) Create(c *gin.Context) {
	actor, ok := ticketActor(c, false)
	if !ok {
		return
	}
	var in ticket.CreateTicketInput
	if !ticketBody(c, &in) {
		return
	}
	detail, err := h.tickets.Create(c.Request.Context(), actor, in)
	h.ticketDetailResponse(c, detail, err, false)
}

func (h *TicketHandler) AdminCreate(c *gin.Context) {
	actor, ok := ticketActor(c, true)
	if !ok {
		return
	}
	var in ticket.AdminCreateTicketInput
	if !ticketBody(c, &in) {
		return
	}
	detail, err := h.tickets.CreateForUser(c.Request.Context(), actor, in)
	h.ticketDetailResponse(c, detail, err, true)
}

func (h *TicketHandler) reply(c *gin.Context, admin bool) {
	actor, ok := ticketActor(c, admin)
	if !ok {
		return
	}
	id, ok := ticketID(c)
	if !ok {
		return
	}
	var in ticket.ReplyTicketInput
	if !ticketBody(c, &in) {
		return
	}
	detail, err := h.tickets.Reply(c.Request.Context(), actor, id, in)
	h.ticketDetailResponse(c, detail, err, admin)
}

func (h *TicketHandler) update(c *gin.Context, admin bool) {
	actor, ok := ticketActor(c, admin)
	if !ok {
		return
	}
	id, ok := ticketID(c)
	if !ok {
		return
	}
	var in ticket.UpdateTicketInput
	if !ticketBody(c, &in) {
		return
	}
	detail, err := h.tickets.Update(c.Request.Context(), actor, id, in)
	h.ticketDetailResponse(c, detail, err, admin)
}

func (h *TicketHandler) markRead(c *gin.Context, admin bool) {
	actor, ok := ticketActor(c, admin)
	if !ok {
		return
	}
	id, ok := ticketID(c)
	if !ok {
		return
	}
	var in struct {
		LastMessageID int64 `json:"last_message_id"`
	}
	if !ticketBody(c, &in) {
		return
	}
	if response.ErrorFrom(c, h.tickets.MarkRead(c.Request.Context(), actor, id, in.LastMessageID)) {
		return
	}
	response.Success(c, gin.H{"message": "ok"})
}

func (h *TicketHandler) uploadAttachment(c *gin.Context, admin bool) {
	actor, ok := ticketActor(c, admin)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, ticket.TicketMaxAttachmentBytes+(1<<20))
	if err := c.Request.ParseMultipartForm(ticket.TicketMaxAttachmentBytes + (256 << 10)); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			_ = response.ErrorFrom(c, ticket.ErrTicketAttachmentTooLarge)
			return
		}
		response.BadRequest(c, "invalid multipart image upload")
		return
	}
	if c.Request.MultipartForm != nil {
		defer func() { _ = c.Request.MultipartForm.RemoveAll() }()
	}
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		response.BadRequest(c, "missing image file")
		return
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, ticket.TicketMaxAttachmentBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			_ = response.ErrorFrom(c, ticket.ErrTicketAttachmentTooLarge)
			return
		}
		response.BadRequest(c, "failed to read image file")
		return
	}
	if len(data) > ticket.TicketMaxAttachmentBytes {
		_ = response.ErrorFrom(c, ticket.ErrTicketAttachmentTooLarge)
		return
	}
	att, err := h.tickets.UploadAttachment(c.Request.Context(), actor, ticket.UploadTicketAttachmentInput{
		FileName: header.Filename,
		Data:     data,
	})
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, att)
}

func (h *TicketHandler) getAttachment(c *gin.Context, admin bool) {
	actor, ok := ticketActor(c, admin)
	if !ok {
		return
	}
	id, ok := ticketID(c)
	if !ok {
		return
	}
	attachmentID, err := strconv.ParseInt(c.Param("attachmentId"), 10, 64)
	if err != nil || attachmentID <= 0 {
		response.BadRequest(c, "invalid attachment ID")
		return
	}
	att, err := h.tickets.GetAttachment(c.Request.Context(), actor, id, attachmentID)
	if response.ErrorFrom(c, err) {
		return
	}
	if !ticket.IsAllowedTicketImageContentType(att.ContentType) {
		_ = response.ErrorFrom(c, ticket.ErrTicketAttachmentNotFound)
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization, Cookie")
	c.Header("Content-Disposition", "inline")
	c.Data(http.StatusOK, att.ContentType, att.Data)
}

func (h *TicketHandler) deletePendingAttachment(c *gin.Context, admin bool) {
	actor, ok := ticketActor(c, admin)
	if !ok {
		return
	}
	attachmentID, err := strconv.ParseInt(c.Param("attachmentId"), 10, 64)
	if err != nil || attachmentID <= 0 {
		response.BadRequest(c, "invalid attachment ID")
		return
	}
	if response.ErrorFrom(c, h.tickets.DeletePendingAttachment(c.Request.Context(), actor, attachmentID)) {
		return
	}
	response.Success(c, gin.H{"message": "ok"})
}
