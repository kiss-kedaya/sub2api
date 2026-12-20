package ticket

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/util/textsanitize"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	TicketMessagePageSize = 50
	// DefaultTicketMinCreateBalance is the default minimum RMB balance required
	// for non-admin users to create a new support ticket (anti-bot gate).
	// Can be overridden via SettingKeyTicketMinBalance ("ticket_min_balance"); <=0 disables.
	DefaultTicketMinCreateBalance = 20.0

	TicketScopeMain    = "main"
	TicketScopeSubsite = "subsite"
	TicketScopeAll     = "all"
)

var (
	ErrTicketNotFound        = infraerrors.NotFound("TICKET_NOT_FOUND", "ticket not found")
	ErrTicketClosed          = infraerrors.Conflict("TICKET_CLOSED", "reopen the ticket before replying")
	ErrTicketClientConflict  = infraerrors.Conflict("TICKET_CLIENT_ID_CONFLICT", "client_id was already used for a different request")
	ErrTicketDailyLimit      = infraerrors.Conflict("TICKET_DAILY_LIMIT", "今天已提交过工单，请在北京时间明天零点后再新建；已有工单可继续回复")
	ErrTicketRateLimit       = infraerrors.New(http.StatusTooManyRequests, "TICKET_RATE_LIMIT", "too many ticket changes; retry in one minute")
	ErrTicketReadCursor      = infraerrors.BadRequest("TICKET_READ_CURSOR_INVALID", "last_message_id must belong to a detail already fetched")
	ErrTicketMessageNotFound = infraerrors.NotFound("TICKET_MESSAGE_NOT_FOUND", "message not found")
)

type Ticket struct {
	ID                 int64     `json:"id"`
	UserID             int64     `json:"user_id"`
	SubsiteID          *int64    `json:"subsite_id,omitempty"`
	SubsiteName        string    `json:"subsite_name,omitempty"`
	SubsiteDomain      string    `json:"subsite_domain,omitempty"`
	Subject            string    `json:"subject"`
	Contact            string    `json:"contact"`
	Category           string    `json:"category"`
	Priority           string    `json:"priority"`
	Status             string    `json:"status"`
	AssigneeID         *int64    `json:"assignee_id"`
	AssigneeName       string    `json:"assignee_name"`
	UserName           string    `json:"user_name,omitempty"`
	UserEmail          string    `json:"user_email,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
	LastMessageAt      time.Time `json:"last_message_at"`
	LastMessagePreview string    `json:"last_message_preview"`
	UnreadCount        int64     `json:"unread_count"`
	LastMessageID      int64     `json:"last_message_id"`
}

type TicketMessage struct {
	ID            int64              `json:"id"`
	TicketID      int64              `json:"ticket_id"`
	AuthorID      *int64             `json:"author_id"`
	AuthorRole    string             `json:"author_role"`
	AuthorName    string             `json:"author_name"`
	Content       string             `json:"content"`
	Kind          string             `json:"kind"`
	EventType     string             `json:"event_type,omitempty"`
	EventData     map[string]any     `json:"event_data,omitempty"`
	Attachments   []TicketAttachment `json:"attachments,omitempty"`
	AttachmentIDs []int64            `json:"-"`
	CreatedAt     time.Time          `json:"created_at"`
}

type TicketDetail struct {
	Ticket    *Ticket          `json:"ticket"`
	Messages  []TicketMessage  `json:"messages"`
	HasMore   bool             `json:"has_more"`
	Requester *TicketRequester `json:"requester,omitempty"`
}

type TicketRequester struct {
	ID                     int64     `json:"id"`
	Username               string    `json:"username"`
	Email                  string    `json:"email"`
	Balance                float64   `json:"balance"`
	Status                 string    `json:"status"`
	CreatedAt              time.Time `json:"created_at"`
	TodayTokens            int64     `json:"today_tokens"`
	TodayCost              float64   `json:"today_cost"`
	Recharged14d           float64   `json:"recharged_14d"`
	UsageStatsAvailable    bool      `json:"usage_stats_available"`
	RechargeStatsAvailable bool      `json:"recharge_stats_available"`
}

type TicketStats struct {
	Total               int64      `json:"total"`
	Open                int64      `json:"open"`
	InProgress          int64      `json:"in_progress"`
	WaitingUser         int64      `json:"waiting_user"`
	Resolved            int64      `json:"resolved"`
	Closed              int64      `json:"closed"`
	Unread              int64      `json:"unread"`
	CanCreate           bool       `json:"can_create"`
	NextCreateAt        *time.Time `json:"next_create_at"`
	DailyLimit          int        `json:"daily_limit"`
	TodayCreated        int        `json:"today_created"`
	MinCreateBalance    float64    `json:"min_create_balance,omitempty"`
	CurrentBalance      *float64   `json:"current_balance,omitempty"`
	BalanceInsufficient bool       `json:"balance_insufficient,omitempty"`
}

type TicketActor struct {
	UserID int64
	Admin  bool
}

func (a TicketActor) Role() string {
	if a.Admin {
		return "admin"
	}
	return "user"
}

type TicketFilter struct {
	pagination.PaginationParams
	Search     string
	Status     string
	Priority   string
	Category   string
	AssignedTo string
	// Scope controls tenant isolation on admin routes: "main" (default), "subsite", or "all".
	// Ignored/rejected on non-admin routes.
	Scope     string
	SubsiteID *int64
}

type TicketStatsFilter struct {
	Scope     string
	SubsiteID *int64
}

// ScopedTicketStatsRepository is an optional extension of TicketRepository that
// applies admin main-site vs subsite scope filtering to stats queries.
type ScopedTicketStatsRepository interface {
	StatsWithFilter(context.Context, TicketActor, TicketStatsFilter) (*TicketStats, error)
}

type CreateTicketInput struct {
	Subject       string  `json:"subject"`
	Contact       string  `json:"contact"`
	Content       string  `json:"content"`
	Category      string  `json:"category"`
	Priority      string  `json:"priority"`
	ClientID      string  `json:"client_id"`
	AttachmentIDs []int64 `json:"attachment_ids,omitempty"`
	ImageOnly     bool    `json:"-"`
	DailyLimit    *int    `json:"-"`
}

type AdminCreateTicketInput struct {
	UserID        int64   `json:"user_id"`
	Subject       string  `json:"subject"`
	Content       string  `json:"content"`
	AttachmentIDs []int64 `json:"attachment_ids,omitempty"`
	ImageOnly     bool    `json:"-"`
}

type ReplyTicketInput struct {
	Content       string  `json:"content"`
	ClientID      string  `json:"client_id"`
	Status        *string `json:"status"`
	AttachmentIDs []int64 `json:"attachment_ids,omitempty"`
}

type UpdateTicketInput struct {
	Status     *string `json:"status"`
	Priority   *string `json:"priority"`
	AssignedTo *string `json:"assigned_to"`
}

// TicketChange is computed from the locked row, so concurrent replies cannot
// overwrite an intervening close or assignment with a stale snapshot.
type TicketChange struct {
	Ticket   *Ticket
	Messages []TicketMessage
}

type TicketRecallResult struct {
	Detail           *TicketDetail `json:"detail"`
	DeletedMessageID int64         `json:"deleted_message_id"`
	EmailCancelled   bool          `json:"email_cancelled"`
}

type TicketRepository interface {
	List(context.Context, TicketActor, TicketFilter) ([]Ticket, int64, error)
	Stats(context.Context, TicketActor) (*TicketStats, error)
	Detail(context.Context, TicketActor, int64, int64) (*TicketDetail, error)
	EmailConversation(context.Context, int64, int64) (*TicketDetail, error)
	ProcessPendingEmail(context.Context, func(context.Context, int64, int64) error) (bool, error)
	Create(context.Context, TicketActor, CreateTicketInput, string) (int64, error)
	CreateForUser(context.Context, TicketActor, AdminCreateTicketInput) (int64, error)
	Mutate(context.Context, TicketActor, int64, string, string, func(*Ticket) (*TicketChange, error)) error
	DeleteAdminMessage(context.Context, TicketActor, int64, int64) (bool, error)
	MarkRead(context.Context, TicketActor, int64, int64) error
	UploadAttachment(context.Context, TicketActor, TicketAttachmentRecord) (*TicketAttachment, error)
	GetAttachment(context.Context, TicketActor, int64, int64) (*TicketAttachmentContent, error)
	DeletePendingAttachment(context.Context, TicketActor, int64) error
}

type TicketService struct {
	repo        TicketRepository
	users       UserReader
	settings    SettingReader
	emailWake   chan struct{}
	emailSender EmailSender
	hooks       RuntimeHooks
}

func NewTicketService(repo TicketRepository, users UserReader) *TicketService {
	return &TicketService{repo: repo, users: users}
}

// SetSettingRepository attaches an optional settings store so ticket_min_balance
// can override DefaultTicketMinCreateBalance without requiring a schema change.
func (s *TicketService) SetSettingRepository(settings SettingReader) {
	if s == nil {
		return
	}
	s.settings = settings
}

// SetEmailSender attaches the notification email delivery port and inherits its setting reader when unset.
func (s *TicketService) SetEmailSender(sender EmailSender) {
	if s == nil {
		return
	}
	s.emailSender = sender
	if s.settings == nil && sender != nil {
		if sr := sender.SettingReader(); sr != nil {
			s.settings = sr
		}
	}
}

// EnableEmailWake initializes the buffered email worker wakeup channel.
func (s *TicketService) EnableEmailWake() {
	if s == nil {
		return
	}
	if s.emailWake == nil {
		s.emailWake = make(chan struct{}, 1)
	}
}

func (s *TicketService) settingReader() SettingReader {
	if s == nil {
		return nil
	}
	if s.settings != nil {
		return s.settings
	}
	if s.emailSender != nil {
		return s.emailSender.SettingReader()
	}
	return nil
}

func (s *TicketService) resolveSubsiteTicketSettings(ctx context.Context, subsiteID *int64) SubsiteTicketSettings {
	if subsiteID == nil || *subsiteID <= 0 {
		return SubsiteTicketSettings{}
	}
	repo := s.settingReader()
	if repo == nil {
		return SubsiteTicketSettings{}
	}
	raw, err := repo.GetValue(ctx, SubsiteTicketSettingsKey(*subsiteID))
	if err != nil {
		return SubsiteTicketSettings{}
	}
	return ParseSubsiteTicketSettings(raw)
}

func (s *TicketService) minCreateBalance(ctx context.Context, subsiteID *int64) float64 {
	if override := s.resolveSubsiteTicketSettings(ctx, subsiteID); override.MinBalance != nil {
		if *override.MinBalance <= 0 {
			return 0
		}
		return *override.MinBalance
	}
	repo := s.settingReader()
	if repo == nil {
		return DefaultTicketMinCreateBalance
	}
	raw, err := repo.GetValue(ctx, SettingKeyTicketMinBalance)
	if err != nil {
		return DefaultTicketMinCreateBalance
	}
	return ParseTicketMinBalance(raw)
}

func (s *TicketService) dailyCreateLimit(ctx context.Context, subsiteID *int64) int {
	if override := s.resolveSubsiteTicketSettings(ctx, subsiteID); override.DailyLimit != nil {
		if *override.DailyLimit <= 0 {
			return 0
		}
		return *override.DailyLimit
	}
	repo := s.settingReader()
	if repo == nil {
		return DefaultTicketDailyLimit
	}
	raw, err := repo.GetValue(ctx, SettingKeyTicketDailyLimit)
	if err != nil {
		return DefaultTicketDailyLimit
	}
	return ParseTicketDailyLimit(raw)
}

// DailyLimitError builds a TICKET_DAILY_LIMIT 409 error carrying metadata for UI localization.
func DailyLimitError(dailyLimit, todayCreated int) error {
	if dailyLimit <= 1 {
		return ErrTicketDailyLimit.WithMetadata(map[string]string{
			"daily_limit":   "1",
			"today_created": strconv.Itoa(max(todayCreated, 1)),
		})
	}
	return infraerrors.Conflict(
		"TICKET_DAILY_LIMIT",
		fmt.Sprintf("今日已达工单新建上限（%d 条），请在北京时间明天零点后再新建；已有工单可继续回复", dailyLimit),
	).WithMetadata(map[string]string{
		"daily_limit":   strconv.Itoa(dailyLimit),
		"today_created": strconv.Itoa(todayCreated),
	})
}

func ticketBalanceBelowMin(balance, minBal float64) bool {
	if minBal <= 0 {
		return false
	}
	if math.IsNaN(balance) {
		return true
	}
	return balance < minBal
}

func formatTicketBalanceMetadata(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0.00"
	}
	// Truncate toward zero at 2 decimals so sub-cent balances like 19.999
	// never round up to "20.00" and contradict a "< 20" balance gate.
	return decimal.NewFromFloat(v).Truncate(2).StringFixed(2)
}

func ticketMinBalanceError(minBal, currentBal float64) error {
	minBalStr := strconv.FormatFloat(minBal, 'f', -1, 64)
	return infraerrors.Forbidden(
		"TICKET_MIN_BALANCE_REQUIRED",
		fmt.Sprintf("账户余额不足 %s 元，暂无法发起工单，请先充值", minBalStr),
	).WithMetadata(map[string]string{
		"min_balance":     minBalStr,
		"current_balance": formatTicketBalanceMetadata(currentBal),
	})
}

func (s *TicketService) authorize(ctx context.Context, actor TicketActor) (*UserAccount, error) {
	if actor.UserID <= 0 {
		return nil, infraerrors.Unauthorized("UNAUTHORIZED", "authentication required")
	}
	u, err := s.users.GetByID(ctx, actor.UserID)
	if err != nil {
		return nil, err
	}
	if u == nil || !u.Active || u.Deleted {
		return nil, infraerrors.Unauthorized("UNAUTHORIZED", "active user required")
	}
	if actor.Admin && !u.Admin {
		return nil, infraerrors.Forbidden("FORBIDDEN", "admin access required")
	}
	return u, nil
}

// InvalidRequest constructs a standard TICKET_INVALID_REQUEST 400 error.
func InvalidRequest(message string) error {
	return infraerrors.BadRequest("TICKET_INVALID_REQUEST", message)
}

func ticketInvalid(message string) error {
	return InvalidRequest(message)
}

func ticketText(value string, max int) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0) && strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) <= max
}

func ticketCategory(v string) bool {
	return v == "billing" || v == "api" || v == "account" || v == "other"
}
func ticketPriority(v string) bool { return v == "normal" || v == "high" || v == "urgent" }
func TicketActive(status string) bool {
	return status == "open" || status == "in_progress" || status == "waiting_user"
}
func ticketStatus(v string) bool { return TicketActive(v) || v == "resolved" || v == "closed" }

func ticketClientID(raw string) (string, error) {
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 || id == uuid.Nil {
		return "", ticketInvalid("client_id must be a nonzero UUID")
	}
	return id.String(), nil
}

func ticketHash(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode ticket request: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func normalizeTicketScope(actor TicketActor, rawScope string, subsiteID *int64) (string, *int64, error) {
	scope := strings.ToLower(strings.TrimSpace(rawScope))
	if !actor.Admin {
		if scope != "" || subsiteID != nil {
			return "", nil, ticketInvalid("scope and subsite_id are only allowed on admin routes")
		}
		return "", nil, nil
	}
	if subsiteID != nil && *subsiteID <= 0 {
		return "", nil, ticketInvalid("invalid subsite_id parameter")
	}
	switch scope {
	case "":
		if subsiteID != nil {
			return TicketScopeSubsite, subsiteID, nil
		}
		return TicketScopeMain, nil, nil
	case TicketScopeMain:
		if subsiteID != nil {
			return "", nil, ticketInvalid("subsite_id cannot be combined with scope=main")
		}
		return TicketScopeMain, nil, nil
	case TicketScopeSubsite:
		return TicketScopeSubsite, subsiteID, nil
	case TicketScopeAll:
		if subsiteID != nil {
			return "", nil, ticketInvalid("subsite_id cannot be combined with scope=all")
		}
		return TicketScopeAll, nil, nil
	default:
		return "", nil, ticketInvalid("invalid scope parameter")
	}
}

func (s *TicketService) List(ctx context.Context, actor TicketActor, filter TicketFilter) ([]Ticket, int64, error) {
	if _, err := s.authorize(ctx, actor); err != nil {
		return nil, 0, err
	}
	if filter.Page < 1 || filter.PageSize < 1 || filter.PageSize > 100 || filter.Page > math.MaxInt/filter.PageSize ||
		(filter.Status != "" && filter.Status != "active" && filter.Status != "unread" && !ticketStatus(filter.Status)) || (filter.Priority != "" && !ticketPriority(filter.Priority)) ||
		(filter.Category != "" && !ticketCategory(filter.Category)) || !utf8.ValidString(filter.Search) || utf8.RuneCountInString(filter.Search) > 160 || strings.ContainsRune(filter.Search, 0) {
		return nil, 0, ticketInvalid("invalid ticket filters or pagination")
	}
	if filter.AssignedTo != "" && (!actor.Admin || (filter.AssignedTo != "mine" && filter.AssignedTo != "unassigned" && filter.AssignedTo != "all")) {
		return nil, 0, ticketInvalid("assigned_to must be mine, unassigned or all on admin routes")
	}
	scope, subsiteID, err := normalizeTicketScope(actor, filter.Scope, filter.SubsiteID)
	if err != nil {
		return nil, 0, err
	}
	filter.Scope = scope
	filter.SubsiteID = subsiteID
	return s.repo.List(ctx, actor, filter)
}

func (s *TicketService) Stats(ctx context.Context, actor TicketActor) (*TicketStats, error) {
	return s.StatsWithFilter(ctx, actor, TicketStatsFilter{})
}

func (s *TicketService) StatsWithFilter(ctx context.Context, actor TicketActor, filter TicketStatsFilter) (*TicketStats, error) {
	u, err := s.authorize(ctx, actor)
	if err != nil {
		return nil, err
	}
	scope, subsiteID, err := normalizeTicketScope(actor, filter.Scope, filter.SubsiteID)
	if err != nil {
		return nil, err
	}
	filter.Scope = scope
	filter.SubsiteID = subsiteID
	var stats *TicketStats
	if scopedRepo, ok := s.repo.(ScopedTicketStatsRepository); ok {
		stats, err = scopedRepo.StatsWithFilter(ctx, actor, filter)
	} else {
		stats, err = s.repo.Stats(ctx, actor)
	}
	if err != nil || stats == nil {
		return stats, err
	}
	if !actor.Admin {
		dailyLimit := s.dailyCreateLimit(ctx, u.SubsiteID)
		stats.DailyLimit = dailyLimit
		// Backward-compatible fallback for repository stubs that only set CanCreate=false without TodayCreated.
		if stats.TodayCreated == 0 && !stats.CanCreate {
			stats.TodayCreated = 1
		}
		dailyReached := dailyLimit > 0 && stats.TodayCreated >= dailyLimit
		if dailyReached {
			stats.CanCreate = false
		} else {
			stats.CanCreate = true
			stats.NextCreateAt = nil
		}

		minBal := s.minCreateBalance(ctx, u.SubsiteID)
		stats.MinCreateBalance = minBal
		bal := u.Balance
		stats.CurrentBalance = &bal
		if !u.Admin && ticketBalanceBelowMin(u.Balance, minBal) {
			stats.BalanceInsufficient = true
			stats.CanCreate = false
		}
	}
	return stats, nil
}

func (s *TicketService) Detail(ctx context.Context, actor TicketActor, id, before int64) (*TicketDetail, error) {
	if _, err := s.authorize(ctx, actor); err != nil {
		return nil, err
	}
	if id <= 0 || before < 0 {
		return nil, ticketInvalid("invalid ticket or message ID")
	}
	return s.repo.Detail(ctx, actor, id, before)
}

func (s *TicketService) Create(ctx context.Context, actor TicketActor, in CreateTicketInput) (*TicketDetail, error) {
	u, err := s.authorize(ctx, actor)
	if err != nil {
		return nil, err
	}
	if actor.Admin {
		return nil, ticketInvalid("create tickets through the user route")
	}
	if !u.Admin {
		if minBal := s.minCreateBalance(ctx, u.SubsiteID); ticketBalanceBelowMin(u.Balance, minBal) {
			return nil, ticketMinBalanceError(minBal, u.Balance)
		}
	}
	attachmentIDs, err := NormalizeAttachmentIDs(in.AttachmentIDs)
	if err != nil {
		return nil, err
	}
	in.AttachmentIDs = attachmentIDs
	// 工单标题/正文入库前统一清洗成纯文本：存量的 <img onerror> / <svg onload>
	// payload 就是从这里写进去的，前端一旦改成 Markdown/v-html 立刻变存储型 XSS。
	// 清洗必须发生在 request_hash 之前，保证同一份请求的幂等哈希稳定。
	in.Subject = textsanitize.PlainText(in.Subject)
	content, imageOnly, err := ticketNormalizeMessageContent(in.Content, len(in.AttachmentIDs) > 0)
	if err != nil {
		return nil, err
	}
	in.Content = content
	in.ImageOnly = imageOnly
	if !ticketText(in.Subject, 160) || !ticketCategory(in.Category) || !ticketPriority(in.Priority) ||
		!utf8.ValidString(in.Contact) || utf8.RuneCountInString(in.Contact) > 200 || strings.ContainsRune(in.Contact, 0) {
		return nil, ticketInvalid("subject/content or category/priority is invalid")
	}
	in.ClientID, err = ticketClientID(in.ClientID)
	if err != nil {
		return nil, err
	}
	hash, err := ticketHash(struct {
		CreateTicketInput
		ImageOnly bool `json:"image_only,omitempty"`
	}{CreateTicketInput: in, ImageOnly: in.ImageOnly})
	if err != nil {
		return nil, err
	}
	dailyLimit := s.dailyCreateLimit(ctx, u.SubsiteID)
	in.DailyLimit = &dailyLimit
	id, err := s.repo.Create(ctx, actor, in, hash)
	if err != nil {
		return nil, err
	}
	s.notifyTicketReply()
	return s.repo.Detail(ctx, actor, id, 0)
}

// CreateForUser lets an admin start a conversation with a user without waiting
// for the user to open a ticket first. When the user already has a ticket from
// today, the message is appended to that ticket so the daily uniqueness rule is
// preserved and the conversation stays in one place.
func (s *TicketService) CreateForUser(ctx context.Context, actor TicketActor, in AdminCreateTicketInput) (*TicketDetail, error) {
	if _, err := s.authorize(ctx, actor); err != nil {
		return nil, err
	}
	if !actor.Admin {
		return nil, infraerrors.Forbidden("FORBIDDEN", "admin access required")
	}
	attachmentIDs, err := NormalizeAttachmentIDs(in.AttachmentIDs)
	if err != nil {
		return nil, err
	}
	subject := textsanitize.PlainText(in.Subject)
	if subject == "" {
		subject = "客服消息"
	}
	content, imageOnly, err := ticketNormalizeMessageContent(in.Content, len(attachmentIDs) > 0)
	if err != nil {
		return nil, err
	}
	if in.UserID <= 0 || !ticketText(subject, 160) {
		return nil, ticketInvalid("user, subject or content is invalid")
	}
	target, err := s.users.GetByID(ctx, in.UserID)
	if err != nil {
		return nil, err
	}
	if target == nil || target.Deleted || !target.Active {
		return nil, ticketInvalid("target user is not active")
	}
	id, err := s.repo.CreateForUser(ctx, actor, AdminCreateTicketInput{
		UserID:        target.ID,
		Subject:       subject,
		Content:       content,
		AttachmentIDs: attachmentIDs,
		ImageOnly:     imageOnly,
	})
	if err != nil {
		return nil, err
	}
	s.notifyTicketReply()
	return s.repo.Detail(ctx, actor, id, 0)
}

func (s *TicketService) Reply(ctx context.Context, actor TicketActor, id int64, in ReplyTicketInput) (*TicketDetail, error) {
	if _, err := s.authorize(ctx, actor); err != nil {
		return nil, err
	}
	attachmentIDs, err := NormalizeAttachmentIDs(in.AttachmentIDs)
	if err != nil {
		return nil, err
	}
	in.AttachmentIDs = attachmentIDs
	// 回复与新建走同一套入库清洗，管理员和用户回复都不能带标记进库。
	content, imageOnly, err := ticketNormalizeMessageContent(in.Content, len(in.AttachmentIDs) > 0)
	if err != nil {
		return nil, err
	}
	in.Content = content
	if id <= 0 {
		return nil, ticketInvalid("invalid ticket ID")
	}
	status := "open"
	if actor.Admin {
		status = "waiting_user"
		if in.Status != nil {
			status = *in.Status
		}
		if status != "waiting_user" && status != "resolved" && status != "in_progress" {
			return nil, ticketInvalid("invalid admin reply status")
		}
	} else if in.Status != nil {
		return nil, ticketInvalid("users cannot set reply status")
	}
	in.ClientID, err = ticketClientID(in.ClientID)
	if err != nil {
		return nil, err
	}
	// Explicit and implicit defaults have identical idempotency semantics.
	in.Status = &status
	hash, err := ticketHash(struct {
		ReplyTicketInput
		ImageOnly bool `json:"image_only,omitempty"`
	}{ReplyTicketInput: in, ImageOnly: imageOnly})
	if err != nil {
		return nil, err
	}
	var committedChange *TicketChange
	err = s.repo.Mutate(ctx, actor, id, in.ClientID, hash, func(t *Ticket) (*TicketChange, error) {
		if !actor.Admin && t.UserID != actor.UserID {
			return nil, ErrTicketNotFound
		}
		if t.Status == "closed" {
			return nil, ErrTicketClosed
		}
		change := &TicketChange{Ticket: t}
		ticketSetStatus(change, actor, status)
		change.Messages = append(change.Messages, TicketMessage{
			AuthorID:      &actor.UserID,
			AuthorRole:    actor.Role(),
			Kind:          "reply",
			Content:       in.Content,
			EventData:     ticketAttachmentEventData(len(in.AttachmentIDs) > 0, imageOnly),
			AttachmentIDs: in.AttachmentIDs,
		})
		committedChange = change
		return change, nil
	})
	if err != nil {
		return nil, err
	}
	if committedChange != nil {
		for _, message := range committedChange.Messages {
			if message.Kind == "reply" && message.ID > 0 {
				s.notifyTicketReply()
			}
		}
	}
	return s.repo.Detail(ctx, actor, id, 0)
}

func (s *TicketService) Update(ctx context.Context, actor TicketActor, id int64, in UpdateTicketInput) (*TicketDetail, error) {
	if _, err := s.authorize(ctx, actor); err != nil {
		return nil, err
	}
	if id <= 0 || (in.Status == nil && in.Priority == nil && in.AssignedTo == nil) {
		return nil, ticketInvalid("no ticket changes specified")
	}
	if !actor.Admin && (in.Priority != nil || in.AssignedTo != nil || in.Status == nil || (*in.Status != "open" && *in.Status != "closed")) {
		return nil, ticketInvalid("users may only close or reopen tickets")
	}
	if (in.Status != nil && !ticketStatus(*in.Status)) || (in.Priority != nil && !ticketPriority(*in.Priority)) ||
		(in.AssignedTo != nil && *in.AssignedTo != "me" && *in.AssignedTo != "unassigned") {
		return nil, ticketInvalid("invalid ticket update")
	}
	err := s.repo.Mutate(ctx, actor, id, "", "", func(t *Ticket) (*TicketChange, error) {
		if !actor.Admin && t.UserID != actor.UserID {
			return nil, ErrTicketNotFound
		}
		change := &TicketChange{Ticket: t}
		if in.Status != nil {
			ticketSetStatus(change, actor, *in.Status)
		}
		if in.Priority != nil && *in.Priority != t.Priority {
			change.Messages = append(change.Messages, ticketEvent(actor, "priority_changed", "优先级："+ticketPriorityName(t.Priority)+" → "+ticketPriorityName(*in.Priority), t.Priority, *in.Priority))
			t.Priority = *in.Priority
		}
		if in.AssignedTo != nil {
			var next *int64
			if *in.AssignedTo == "me" {
				next = &actor.UserID
			}
			if !ticketSameID(t.AssigneeID, next) {
				content := "已释放工单"
				if next != nil {
					content = "管理员已接单"
				}
				change.Messages = append(change.Messages, ticketEvent(actor, "assignment_changed", content, t.AssigneeID, next))
				t.AssigneeID = next
			}
		}
		return change, nil
	})
	if err != nil {
		return nil, err
	}
	return s.repo.Detail(ctx, actor, id, 0)
}

func (s *TicketService) DeleteAdminMessage(ctx context.Context, actor TicketActor, ticketID, messageID int64) (*TicketRecallResult, error) {
	if _, err := s.authorize(ctx, actor); err != nil {
		return nil, err
	}
	if !actor.Admin {
		return nil, ErrTicketNotFound
	}
	if ticketID <= 0 || messageID <= 0 {
		return nil, ticketInvalid("invalid ticket or message id")
	}
	emailCancelled, err := s.repo.DeleteAdminMessage(ctx, actor, ticketID, messageID)
	if err != nil {
		return nil, err
	}
	detail, err := s.repo.Detail(ctx, actor, ticketID, 0)
	if err != nil {
		return nil, err
	}
	return &TicketRecallResult{
		Detail:           detail,
		DeletedMessageID: messageID,
		EmailCancelled:   emailCancelled,
	}, nil
}

func (s *TicketService) MarkRead(ctx context.Context, actor TicketActor, id, lastID int64) error {
	if _, err := s.authorize(ctx, actor); err != nil {
		return err
	}
	if id <= 0 || lastID <= 0 {
		return ErrTicketReadCursor
	}
	return s.repo.MarkRead(ctx, actor, id, lastID)
}

func ticketSameID(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func ticketEvent(actor TicketActor, kind, content string, from, to any) TicketMessage {
	return TicketMessage{AuthorID: &actor.UserID, AuthorRole: actor.Role(), Kind: "event", Content: content, EventType: kind, EventData: map[string]any{"from": from, "to": to}}
}

func ticketSetStatus(change *TicketChange, actor TicketActor, status string) {
	if change.Ticket.Status == status {
		return
	}
	change.Messages = append(change.Messages, ticketEvent(actor, "status_changed", "状态："+ticketStatusName(change.Ticket.Status)+" → "+ticketStatusName(status), change.Ticket.Status, status))
	change.Ticket.Status = status
}

func ticketStatusName(status string) string {
	return map[string]string{"open": "待处理", "in_progress": "处理中", "waiting_user": "等待用户", "resolved": "已解决", "closed": "已关闭"}[status]
}

func ticketPriorityName(priority string) string {
	return map[string]string{"normal": "普通", "high": "高", "urgent": "紧急"}[priority]
}
