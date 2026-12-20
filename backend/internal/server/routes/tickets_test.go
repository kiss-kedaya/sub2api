package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type ticketRouteUsers struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *ticketRouteUsers) GetByID(_ context.Context, id int64) (*service.User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	return u, nil
}
func (r *ticketRouteUsers) GetUserAvatar(context.Context, int64) (*service.UserAvatar, error) {
	return nil, nil
}
func (r *ticketRouteUsers) UpdateUserLastActiveAt(context.Context, int64, time.Time) error {
	return nil
}

type ticketRouteRepo struct {
	ticket.TicketRepository
	filter      ticket.TicketFilter
	statsFilter ticket.TicketStatsFilter
	subsiteID   *int64
	created     *ticket.CreateTicketInput
	lastRead    int64
	uploaded    *ticket.TicketAttachmentRecord
	deletedID   int64
	stats       *ticket.TicketStats
}

func (r *ticketRouteRepo) List(_ context.Context, a ticket.TicketActor, f ticket.TicketFilter) ([]ticket.Ticket, int64, error) {
	r.filter = f
	return []ticket.Ticket{{ID: 10, UserID: 7, SubsiteID: r.subsiteID, Contact: "contact", UserName: "requester", UserEmail: "requester@example.test"}}, 1, nil
}
func (r *ticketRouteRepo) Stats(context.Context, ticket.TicketActor) (*ticket.TicketStats, error) {
	if r.stats != nil {
		cp := *r.stats
		return &cp, nil
	}
	return &ticket.TicketStats{Total: 1, Open: 1, Unread: 1, CanCreate: false}, nil
}
func (r *ticketRouteRepo) StatsWithFilter(ctx context.Context, actor ticket.TicketActor, filter ticket.TicketStatsFilter) (*ticket.TicketStats, error) {
	r.statsFilter = filter
	return r.Stats(ctx, actor)
}
func (r *ticketRouteRepo) Detail(_ context.Context, a ticket.TicketActor, id, before int64) (*ticket.TicketDetail, error) {
	if id != 10 || (!a.Admin && a.UserID != 7) {
		return nil, ticket.ErrTicketNotFound
	}
	return &ticket.TicketDetail{Ticket: &ticket.Ticket{ID: 10, UserID: 7, SubsiteID: r.subsiteID, Contact: "contact", UserName: "requester", UserEmail: "requester@example.test"}, Messages: []ticket.TicketMessage{}, Requester: &ticket.TicketRequester{ID: 7, Username: "requester", Email: "requester@example.test", Balance: 12.5}}, nil
}
func (r *ticketRouteRepo) Create(_ context.Context, _ ticket.TicketActor, in ticket.CreateTicketInput, _ string) (int64, error) {
	r.created = &in
	return 10, nil
}
func (r *ticketRouteRepo) Mutate(_ context.Context, a ticket.TicketActor, id int64, _, _ string, fn func(*ticket.Ticket) (*ticket.TicketChange, error)) error {
	if id != 10 || (!a.Admin && a.UserID != 7) {
		return ticket.ErrTicketNotFound
	}
	_, err := fn(&ticket.Ticket{ID: 10, UserID: 7, Status: "open", Priority: "normal"})
	return err
}
func (r *ticketRouteRepo) MarkRead(_ context.Context, a ticket.TicketActor, id, last int64) error {
	if id != 10 || (!a.Admin && a.UserID != 7) {
		return ticket.ErrTicketNotFound
	}
	r.lastRead = last
	return nil
}
func (r *ticketRouteRepo) UploadAttachment(_ context.Context, _ ticket.TicketActor, rec ticket.TicketAttachmentRecord) (*ticket.TicketAttachment, error) {
	r.uploaded = &rec
	return &ticket.TicketAttachment{
		ID:          55,
		FileName:    rec.FileName,
		ContentType: rec.ContentType,
		SizeBytes:   rec.SizeBytes,
		Width:       rec.Width,
		Height:      rec.Height,
		CreatedAt:   time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC),
	}, nil
}
func (r *ticketRouteRepo) GetAttachment(_ context.Context, a ticket.TicketActor, ticketID, attachmentID int64) (*ticket.TicketAttachmentContent, error) {
	if ticketID != 10 || attachmentID != 55 || (!a.Admin && a.UserID != 7) {
		return nil, ticket.ErrTicketAttachmentNotFound
	}
	return &ticket.TicketAttachmentContent{
		TicketAttachment: ticket.TicketAttachment{
			ID:          55,
			FileName:    "shot.png",
			ContentType: "image/png",
			SizeBytes:   4,
			Width:       1,
			Height:      1,
		},
		Data: []byte{0x89, 0x50, 0x4e, 0x47},
	}, nil
}
func (r *ticketRouteRepo) DeletePendingAttachment(_ context.Context, _ ticket.TicketActor, attachmentID int64) error {
	r.deletedID = attachmentID
	return nil
}
func (r *ticketRouteRepo) DeleteAdminMessage(_ context.Context, actor ticket.TicketActor, ticketID, messageID int64) (bool, error) {
	if !actor.Admin || ticketID != 10 || messageID <= 0 {
		return false, ticket.ErrTicketMessageNotFound
	}
	return true, nil
}

func ticketRouteEnvironment(t *testing.T) (*gin.Engine, map[int64]string, *ticketRouteRepo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	users := &ticketRouteUsers{users: map[int64]*service.User{
		1: {ID: 1, Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
		7: {ID: 7, Role: service.RoleUser, Status: service.StatusActive, Balance: 100, TokenVersion: 1},
		8: {ID: 8, Role: service.RoleUser, Status: service.StatusActive, Balance: 100, TokenVersion: 1},
		9: {ID: 9, Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
	}}
	cfg := &config.Config{}
	cfg.JWT.Secret = "ticket-tests-only-local-signing-key"
	cfg.JWT.AccessTokenExpireMinutes = 60
	auth := service.NewAuthService(nil, users, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userService := service.NewUserService(users, nil, nil, nil)
	repo := &ticketRouteRepo{}
	h := &handler.Handlers{Admin: &handler.AdminHandlers{}, Ticket: handler.NewTicketHandler(service.NewTicketService(repo, users))}
	r := gin.New()
	v1 := r.Group("/api/v1")
	audit := middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	RegisterUserRoutes(v1, h, middleware.NewJWTAuthMiddleware(auth, userService, nil, nil), audit, nil, nil, nil)
	RegisterAdminRoutes(v1, h, middleware.NewAdminAuthMiddleware(auth, userService, nil, nil, cfg), audit, middleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() }), nil, nil)
	tokens := map[int64]string{}
	for id, u := range users.users {
		token, err := auth.GenerateToken(context.Background(), u)
		require.NoError(t, err)
		tokens[id] = token
	}
	return r, tokens, repo
}

func ticketRouteRequest(r *gin.Engine, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestTicketRoutesRequireJWTAndAdminRole(t *testing.T) {
	r, tokens, _ := ticketRouteEnvironment(t)
	for _, prefix := range []string{"/api/v1/tickets", "/api/v1/admin/tickets"} {
		for _, route := range []struct{ method, path string }{{"GET", ""}, {"GET", "/stats"}, {"GET", "/10"}, {"POST", "/10/read"}, {"POST", "/10/replies"}, {"PATCH", "/10"}} {
			w := ticketRouteRequest(r, route.method, prefix+route.path, "", "{}")
			require.Equal(t, 401, w.Code, prefix+route.path)
			if strings.Contains(prefix, "/admin/") {
				w = ticketRouteRequest(r, route.method, prefix+route.path, tokens[7], "{}")
				require.Equal(t, 403, w.Code, prefix+route.path)
			}
		}
	}
	require.Equal(t, 401, ticketRouteRequest(r, "POST", "/api/v1/tickets", "", "{}").Code)
	require.Equal(t, 401, ticketRouteRequest(r, "GET", "/api/v1/tickets", "invalid.jwt", "").Code)
}

func TestTicketRoutesRejectOwnershipViolations(t *testing.T) {
	r, tokens, _ := ticketRouteEnvironment(t)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/10", ""}, {"GET", "/10?before_id=3", ""}, {"POST", "/10/read", `{"last_message_id":3}`},
		{"POST", "/10/replies", `{"content":"reply","client_id":"6b7a9b04-1952-491c-ae6d-a2da990d8a8b"}`}, {"PATCH", "/10", `{"status":"closed"}`},
	} {
		w := ticketRouteRequest(r, tc.method, "/api/v1/tickets"+tc.path, tokens[8], tc.body)
		require.Equal(t, 404, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "requester@example.test")
	}
}

func TestTicketRoutesEnvelopesAndRequesterPrivacy(t *testing.T) {
	r, tokens, repo := ticketRouteEnvironment(t)
	for _, tc := range []struct {
		path  string
		user  int64
		admin bool
	}{
		{"/api/v1/tickets", 7, false}, {"/api/v1/tickets/10", 7, false}, {"/api/v1/admin/tickets", 1, true}, {"/api/v1/admin/tickets/10", 1, true},
	} {
		w := ticketRouteRequest(r, "GET", tc.path, tokens[tc.user], "")
		require.Equal(t, 200, w.Code, w.Body.String())
		var envelope struct {
			Code int                        `json:"code"`
			Data map[string]json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
		require.Equal(t, 0, envelope.Code)
		if !tc.admin {
			require.NotContains(t, w.Body.String(), "user_email")
			require.NotContains(t, w.Body.String(), "requester")
			require.NotContains(t, w.Body.String(), "balance")
		}
		if strings.HasSuffix(tc.path, "/10") {
			require.Contains(t, envelope.Data, "messages")
			require.Contains(t, envelope.Data, "has_more")
			if tc.admin {
				require.Contains(t, envelope.Data, "requester")
			}
		}
		if strings.HasSuffix(tc.path, "tickets") {
			for _, key := range []string{"items", "total", "page", "page_size", "pages"} {
				require.Contains(t, envelope.Data, key)
			}
			require.NotContains(t, w.Body.String(), "balance")
		}
	}
	w := ticketRouteRequest(r, "GET", "/api/v1/tickets/stats", tokens[7], "")
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"can_create":false`)
	require.Contains(t, w.Body.String(), `"next_create_at":null`)
	w = ticketRouteRequest(r, "GET", "/api/v1/admin/tickets?page=2&page_size=100&search=help&status=open&priority=urgent&category=billing&assigned_to=mine", tokens[1], "")
	require.Equal(t, 200, w.Code)
	require.Equal(t, 100, repo.filter.PageSize)
	require.Equal(t, "mine", repo.filter.AssignedTo)
}

func TestTicketRoutesRequestValidation(t *testing.T) {
	r, tokens, _ := ticketRouteEnvironment(t)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "?page=-1", ""}, {"GET", "?page=x", ""}, {"GET", "?page_size=101", ""}, {"GET", "?page=999999999999999999999999", ""},
		{"GET", "?assigned_to=mine", ""}, {"GET", "/no", ""}, {"GET", "/10?before_id=-1", ""}, {"GET", "/10?before_id=x", ""},
		{"POST", "", `{"subject":"help","content":"body","category":"api","priority":"normal","client_id":"6b7a9b04-1952-491c-ae6d-a2da990d8a8b","creation_day":"2000-01-01"}`},
		{"POST", "", `{}`}, {"POST", "", `null`}, {"POST", "", `{} {}`}, {"POST", "/10/replies", `{"content":"reply","client_id":"invalid"}`},
		{"POST", "/10/read", `{"last_message_id":0}`}, {"POST", "/10/read", `{"last_message_id":1.5}`},
		{"PATCH", "/10", `{"priority":"urgent"}`}, {"PATCH", "/10", `{"assigned_to":"me"}`}, {"PATCH", "/10", `{"status":"resolved"}`},
	} {
		w := ticketRouteRequest(r, tc.method, "/api/v1/tickets"+tc.path, tokens[7], tc.body)
		require.Equal(t, 400, w.Code, tc.path+" "+tc.body)
	}
	body := `{"subject":"help","content":"` + strings.Repeat("x", 140000) + `"}`
	require.Equal(t, 400, ticketRouteRequest(r, "POST", "/api/v1/tickets", tokens[7], body).Code)
}

func TestTicketRoutesContactAndExplicitRead(t *testing.T) {
	r, tokens, repo := ticketRouteEnvironment(t)
	body := `{"subject":"help","content":"body","contact":"tg:contact","category":"api","priority":"normal","client_id":"6b7a9b04-1952-491c-ae6d-a2da990d8a8b"}`
	w := ticketRouteRequest(r, "POST", "/api/v1/tickets", tokens[7], body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, "tg:contact", repo.created.Contact)
	require.Zero(t, repo.lastRead)
	w = ticketRouteRequest(r, "GET", "/api/v1/tickets/10", tokens[7], "")
	require.Equal(t, 200, w.Code)
	require.Zero(t, repo.lastRead)
	w = ticketRouteRequest(r, "POST", "/api/v1/tickets/10/read", tokens[7], `{"last_message_id":3}`)
	require.Equal(t, 200, w.Code)
	require.Equal(t, int64(3), repo.lastRead)
	w = ticketRouteRequest(r, "PATCH", "/api/v1/admin/tickets/10", tokens[1], `{"status":"closed"}`)
	require.Equal(t, 200, w.Code, w.Body.String())
}

func TestObserverCannotReadRequesterDetailsOrReplyThroughAdminTickets(t *testing.T) {
	r, tokens, _ := ticketRouteEnvironment(t)
	for _, test := range []struct{ method, path string }{
		{"GET", "/api/v1/admin/tickets"}, {"GET", "/api/v1/admin/tickets/10"}, {"PATCH", "/api/v1/admin/tickets/10"},
		{"POST", "/api/v1/admin/tickets/attachments"}, {"GET", "/api/v1/admin/tickets/10/attachments/55"},
		{"DELETE", "/api/v1/admin/tickets/attachments/55"},
	} {
		w := ticketRouteRequest(r, test.method, test.path, tokens[9], `{"status":"closed"}`)
		require.Equal(t, 403, w.Code)
		require.NotContains(t, w.Body.String(), "requester@example.test")
	}
}

func ticketMultipartUpload(t *testing.T, r *gin.Engine, path, token, field, fileName string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if field != "" {
		part, err := writer.CreateFormFile(field, fileName)
		require.NoError(t, err)
		_, err = part.Write(content)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	req := httptest.NewRequest("POST", path, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestTicketRoutesAttachmentsAndUnreadFilter(t *testing.T) {
	r, tokens, repo := ticketRouteEnvironment(t)

	// Unread tab filter passes through both user and admin routes.
	w := ticketRouteRequest(r, "GET", "/api/v1/tickets?status=unread", tokens[7], "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, "unread", repo.filter.Status)
	w = ticketRouteRequest(r, "GET", "/api/v1/admin/tickets?status=unread", tokens[1], "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, "unread", repo.filter.Status)

	// Valid PNG upload works on both user and admin attachment routes.
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, img))

	w = ticketMultipartUpload(t, r, "/api/v1/tickets/attachments", tokens[7], "file", "error.png", pngBuf.Bytes())
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"id":55`)
	require.Contains(t, w.Body.String(), `"content_type":"image/png"`)
	require.Equal(t, 8, repo.uploaded.Width)
	require.Equal(t, 6, repo.uploaded.Height)

	w = ticketMultipartUpload(t, r, "/api/v1/admin/tickets/attachments", tokens[1], "file", "admin.png", pngBuf.Bytes())
	require.Equal(t, 200, w.Code, w.Body.String())

	// Rejects unauthorized, non-admin on admin route, SVG payload, and missing file.
	w = ticketMultipartUpload(t, r, "/api/v1/tickets/attachments", "", "file", "error.png", pngBuf.Bytes())
	require.Equal(t, 401, w.Code)
	w = ticketMultipartUpload(t, r, "/api/v1/admin/tickets/attachments", tokens[7], "file", "error.png", pngBuf.Bytes())
	require.Equal(t, 403, w.Code)
	w = ticketMultipartUpload(t, r, "/api/v1/tickets/attachments", tokens[7], "file", "xss.svg", []byte(`<svg onload="alert(1)"/>`))
	require.Equal(t, 400, w.Code)
	w = ticketMultipartUpload(t, r, "/api/v1/tickets/attachments", tokens[7], "", "", nil)
	require.Equal(t, 400, w.Code)

	// Image-only create and reply work via JSON attachment_ids.
	w = ticketRouteRequest(r, "POST", "/api/v1/tickets", tokens[7], `{"subject":"Screen","content":"","category":"api","priority":"normal","client_id":"6b7a9b04-1952-491c-ae6d-a2da990d8a8b","attachment_ids":[55]}`)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, []int64{55}, repo.created.AttachmentIDs)
	w = ticketRouteRequest(r, "POST", "/api/v1/tickets/10/replies", tokens[7], `{"content":"","client_id":"6b7a9b04-1952-491c-ae6d-a2da990d8a8b","attachment_ids":[55]}`)
	require.Equal(t, 200, w.Code, w.Body.String())

	// GetAttachment enforces auth, ownership isolation, ID validation, and sets hardening headers.
	w = ticketRouteRequest(r, "GET", "/api/v1/tickets/10/attachments/55", "", "")
	require.Equal(t, 401, w.Code)
	w = ticketRouteRequest(r, "GET", "/api/v1/tickets/10/attachments/55", tokens[8], "")
	require.Equal(t, 404, w.Code)
	w = ticketRouteRequest(r, "GET", "/api/v1/tickets/10/attachments/bad", tokens[7], "")
	require.Equal(t, 400, w.Code)
	w = ticketRouteRequest(r, "GET", "/api/v1/tickets/10/attachments/55", tokens[7], "")
	require.Equal(t, 200, w.Code)
	require.Equal(t, "image/png", w.Header().Get("Content-Type"))
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "default-src 'none'; sandbox", w.Header().Get("Content-Security-Policy"))
	require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, "Authorization, Cookie", w.Header().Get("Vary"))
	require.Equal(t, []byte{0x89, 0x50, 0x4e, 0x47}, w.Body.Bytes())
	w = ticketRouteRequest(r, "GET", "/api/v1/admin/tickets/10/attachments/55", tokens[1], "")
	require.Equal(t, 200, w.Code)
	w = ticketRouteRequest(r, "GET", "/api/v1/admin/tickets/10/attachments/55", tokens[7], "")
	require.Equal(t, 403, w.Code)

	// DeletePendingAttachment enforces auth, admin role, and ID validation.
	require.Equal(t, 401, ticketRouteRequest(r, "DELETE", "/api/v1/tickets/attachments/55", "", "").Code)
	require.Equal(t, 400, ticketRouteRequest(r, "DELETE", "/api/v1/tickets/attachments/bad", tokens[7], "").Code)
	require.Equal(t, 403, ticketRouteRequest(r, "DELETE", "/api/v1/admin/tickets/attachments/55", tokens[7], "").Code)
	w = ticketRouteRequest(r, "DELETE", "/api/v1/tickets/attachments/55", tokens[7], "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, int64(55), repo.deletedID)
	w = ticketRouteRequest(r, "DELETE", "/api/v1/admin/tickets/attachments/88", tokens[1], "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, int64(88), repo.deletedID)
}

func TestTicketRoutesAuditMiddlewareRestoresLargeMultipartUpload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	users := &ticketRouteUsers{users: map[int64]*service.User{
		7: {ID: 7, Role: service.RoleUser, Status: service.StatusActive, Balance: 100, TokenVersion: 1},
	}}
	cfg := &config.Config{}
	cfg.JWT.Secret = "ticket-tests-only-local-signing-key"
	cfg.JWT.AccessTokenExpireMinutes = 60
	auth := service.NewAuthService(nil, users, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userService := service.NewUserService(users, nil, nil, nil)
	repo := &ticketRouteRepo{}
	h := &handler.Handlers{Admin: &handler.AdminHandlers{}, Ticket: handler.NewTicketHandler(service.NewTicketService(repo, users))}
	auditSvc := service.NewAuditLogService(nil, nil)
	r := gin.New()
	v1 := r.Group("/api/v1")
	RegisterUserRoutes(v1, h, middleware.NewJWTAuthMiddleware(auth, userService, nil, nil), middleware.NewAuditLogMiddleware(auditSvc), nil, nil, nil)
	token, err := auth.GenerateToken(context.Background(), users.users[7])
	require.NoError(t, err)

	// Build a valid PNG larger than AuditRequestBodyCaptureLimit so audit
	// middleware reads a prefix and restores the remainder via io.MultiReader.
	img := image.NewRGBA(image.Rect(0, 0, 300, 300))
	img.SetRGBA(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	var pngBuf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	require.NoError(t, enc.Encode(&pngBuf, img))
	require.Greater(t, pngBuf.Len(), service.AuditRequestBodyCaptureLimit)

	w := ticketMultipartUpload(t, r, "/api/v1/tickets/attachments", token, "file", "large.png", pngBuf.Bytes())
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NotNil(t, repo.uploaded)
	require.Equal(t, pngBuf.Len(), repo.uploaded.SizeBytes)
	require.Equal(t, 300, repo.uploaded.Width)
	require.Equal(t, 300, repo.uploaded.Height)
}

func TestTicketRoutesMinBalanceGateHTTPContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	users := &ticketRouteUsers{users: map[int64]*service.User{
		7: {ID: 7, Role: service.RoleUser, Status: service.StatusActive, Balance: 5.5, TokenVersion: 1},
	}}
	cfg := &config.Config{}
	cfg.JWT.Secret = "ticket-tests-only-local-signing-key"
	cfg.JWT.AccessTokenExpireMinutes = 60
	auth := service.NewAuthService(nil, users, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userService := service.NewUserService(users, nil, nil, nil)
	repo := &ticketRouteRepo{stats: &ticket.TicketStats{Total: 0, CanCreate: true}}
	h := &handler.Handlers{Admin: &handler.AdminHandlers{}, Ticket: handler.NewTicketHandler(service.NewTicketService(repo, users))}
	r := gin.New()
	v1 := r.Group("/api/v1")
	audit := middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	RegisterUserRoutes(v1, h, middleware.NewJWTAuthMiddleware(auth, userService, nil, nil), audit, nil, nil, nil)
	token, err := auth.GenerateToken(context.Background(), users.users[7])
	require.NoError(t, err)

	// 1. GET /api/v1/tickets/stats surfaces min_create_balance, current_balance, balance_insufficient, and can_create=false.
	w := ticketRouteRequest(r, "GET", "/api/v1/tickets/stats", token, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"can_create":false`)
	require.Contains(t, w.Body.String(), `"min_create_balance":20`)
	require.Contains(t, w.Body.String(), `"current_balance":5.5`)
	require.Contains(t, w.Body.String(), `"balance_insufficient":true`)

	// 2. POST /api/v1/tickets returns 403 TICKET_MIN_BALANCE_REQUIRED with structured metadata.
	body := `{"subject":"help","content":"body","category":"api","priority":"normal","client_id":"6b7a9b04-1952-491c-ae6d-a2da990d8a8b"}`
	w = ticketRouteRequest(r, "POST", "/api/v1/tickets", token, body)
	require.Equal(t, 403, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"reason":"TICKET_MIN_BALANCE_REQUIRED"`)
	require.Contains(t, w.Body.String(), `"min_balance":"20"`)
	require.Contains(t, w.Body.String(), `"current_balance":"5.50"`)
	require.Nil(t, repo.created)

	// 3. POST /api/v1/tickets/attachments blocked when Total == 0, allowed when Total > 0.
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, img))
	w = ticketMultipartUpload(t, r, "/api/v1/tickets/attachments", token, "file", "bot.png", pngBuf.Bytes())
	require.Equal(t, 403, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"reason":"TICKET_MIN_BALANCE_REQUIRED"`)

	repo.stats = &ticket.TicketStats{Total: 1, Open: 1, CanCreate: true}
	w = ticketMultipartUpload(t, r, "/api/v1/tickets/attachments", token, "file", "reply.png", pngBuf.Bytes())
	require.Equal(t, 200, w.Code, w.Body.String())

	// 4. POST /api/v1/tickets/10/replies remains allowed for low-balance users with existing tickets.
	w = ticketRouteRequest(r, "POST", "/api/v1/tickets/10/replies", token, `{"content":"reply","client_id":"6b7a9b04-1952-491c-ae6d-a2da990d8a8b"}`)
	require.Equal(t, 200, w.Code, w.Body.String())
}

type stubTicketRouteSubsiteMetaResolver struct {
	calls int
	meta  map[int64]service.AdminSubsiteDisplayMeta
}

func (s *stubTicketRouteSubsiteMetaResolver) AdminResolveSubsiteDisplayMeta(_ context.Context, _ []int64) map[int64]service.AdminSubsiteDisplayMeta {
	s.calls++
	return s.meta
}

func TestTicketRoutesAdminScopeIsolationAndSubsiteMeta(t *testing.T) {
	gin.SetMode(gin.TestMode)
	users := &ticketRouteUsers{users: map[int64]*service.User{
		1: {ID: 1, Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
		7: {ID: 7, Role: service.RoleUser, Status: service.StatusActive, Balance: 100, TokenVersion: 1},
	}}
	cfg := &config.Config{}
	cfg.JWT.Secret = "ticket-tests-only-local-signing-key"
	cfg.JWT.AccessTokenExpireMinutes = 60
	auth := service.NewAuthService(nil, users, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userService := service.NewUserService(users, nil, nil, nil)
	repo := &ticketRouteRepo{}
	tkHandler := handler.NewTicketHandler(service.NewTicketService(repo, users))
	metaResolver := &stubTicketRouteSubsiteMetaResolver{
		meta: map[int64]service.AdminSubsiteDisplayMeta{
			42: {Name: "Alpha Station", Domain: "alpha.example.test"},
		},
	}
	tkHandler.SetSubsiteMetaResolver(metaResolver)
	h := &handler.Handlers{Admin: &handler.AdminHandlers{}, Ticket: tkHandler}
	r := gin.New()
	v1 := r.Group("/api/v1")
	audit := middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	RegisterUserRoutes(v1, h, middleware.NewJWTAuthMiddleware(auth, userService, nil, nil), audit, nil, nil, nil)
	RegisterAdminRoutes(v1, h, middleware.NewAdminAuthMiddleware(auth, userService, nil, nil, cfg), audit, middleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() }), nil, nil)
	adminToken, err := auth.GenerateToken(context.Background(), users.users[1])
	require.NoError(t, err)
	userToken, err := auth.GenerateToken(context.Background(), users.users[7])
	require.NoError(t, err)

	// 1. Default admin list & stats strictly default to scope=main and skip subsite meta lookup when no subsite_id is present.
	w := ticketRouteRequest(r, "GET", "/api/v1/admin/tickets", adminToken, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, ticket.TicketScopeMain, repo.filter.Scope)
	require.Nil(t, repo.filter.SubsiteID)
	require.Equal(t, 0, metaResolver.calls)

	w = ticketRouteRequest(r, "GET", "/api/v1/admin/tickets/stats", adminToken, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, ticket.TicketScopeMain, repo.statsFilter.Scope)
	require.Nil(t, repo.statsFilter.SubsiteID)

	// 2. scope=subsite + optional subsite_id enriches subsite_id/subsite_name/subsite_domain on list & detail.
	subID := int64(42)
	repo.subsiteID = &subID
	w = ticketRouteRequest(r, "GET", "/api/v1/admin/tickets?scope=subsite&subsite_id=42", adminToken, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, ticket.TicketScopeSubsite, repo.filter.Scope)
	require.NotNil(t, repo.filter.SubsiteID)
	require.Equal(t, int64(42), *repo.filter.SubsiteID)
	require.Contains(t, w.Body.String(), `"subsite_id":42`)
	require.Contains(t, w.Body.String(), `"subsite_name":"Alpha Station"`)
	require.Contains(t, w.Body.String(), `"subsite_domain":"alpha.example.test"`)
	require.Equal(t, 1, metaResolver.calls)

	w = ticketRouteRequest(r, "GET", "/api/v1/admin/tickets/10", adminToken, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"subsite_name":"Alpha Station"`)
	require.Contains(t, w.Body.String(), `"subsite_domain":"alpha.example.test"`)

	// 3. Stats with scope=subsite&subsite_id=42 and source=subsite alias.
	w = ticketRouteRequest(r, "GET", "/api/v1/admin/tickets/stats?source=subsite&subsite_id=42", adminToken, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, ticket.TicketScopeSubsite, repo.statsFilter.Scope)
	require.NotNil(t, repo.statsFilter.SubsiteID)
	require.Equal(t, int64(42), *repo.statsFilter.SubsiteID)

	// 4. Invalid scope / subsite_id / conflicting scope=main&subsite_id=42 -> 400.
	for _, badPath := range []string{
		"/api/v1/admin/tickets?scope=bogus",
		"/api/v1/admin/tickets?scope=main&subsite_id=42",
		"/api/v1/admin/tickets?subsite_id=0",
		"/api/v1/admin/tickets?subsite_id=abc",
		"/api/v1/admin/tickets/stats?scope=main&subsite_id=42",
		"/api/v1/admin/tickets/stats?scope=invalid",
	} {
		w = ticketRouteRequest(r, "GET", badPath, adminToken, "")
		require.Equal(t, 400, w.Code, badPath+" -> "+w.Body.String())
	}

	// 5. End-user routes strictly strip subsite_id/subsite_name/subsite_domain (zero-trace white-label).
	for _, userPath := range []string{"/api/v1/tickets", "/api/v1/tickets/10"} {
		w = ticketRouteRequest(r, "GET", userPath, userToken, "")
		require.Equal(t, 200, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "subsite_id")
		require.NotContains(t, w.Body.String(), "subsite_name")
		require.NotContains(t, w.Body.String(), "subsite_domain")
		require.NotContains(t, w.Body.String(), "Alpha Station")
	}

	// 6. Admin message recall endpoint rejects non-admin and invalid messageId, succeeds for admin.
	w = ticketRouteRequest(r, "DELETE", "/api/v1/admin/tickets/10/messages/22", userToken, "")
	require.Equal(t, 403, w.Code, w.Body.String())

	w = ticketRouteRequest(r, "DELETE", "/api/v1/admin/tickets/10/messages/abc", adminToken, "")
	require.Equal(t, 400, w.Code, w.Body.String())

	w = ticketRouteRequest(r, "DELETE", "/api/v1/admin/tickets/10/messages/22", adminToken, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"deleted_message_id":22`)
	require.Contains(t, w.Body.String(), `"email_cancelled":true`)
}
