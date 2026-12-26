//go:build unit

package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	subticket "github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// --- Red-Team isolated in-memory test harnesses ---

type rtTicketRecord struct {
	ticket    subticket.Ticket
	ownerUser int64
	messages  []service.SubsiteTicketMessageItem
}

type rtRedeemRecord struct {
	id            int64
	subsiteID     *int64
	fundingSource string
	value         decimal.Decimal
	status        string
}

type rtSubsiteRepo struct {
	service.SubsiteRepository
	mu           sync.Mutex
	subsites     map[int64]*service.Subsite
	domains      map[int64]*service.SubsiteDomain
	distGroups   []service.SubsiteDistributableGroup
	groupConfigs map[int64]map[int64]service.SubsiteGroupConfig
	userRates    map[string]service.SubsiteUserGroupRate
	users        map[int64]*service.User
	wallets      map[int64]*service.SubsiteWallet
	redeems      map[int64]*rtRedeemRecord
	issuedCodes  []service.RedeemCode
	tickets      map[int64]*rtTicketRecord
	auditLogs    []service.SubsiteAuditLog
	transfers    []service.SubsiteOwnerTransferInput
}

func (r *rtSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *rtSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerID int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *rtSubsiteRepo) UpdateSubsiteBranding(_ context.Context, id int64, input service.SubsiteBrandUpdateInput) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.subsites[id]
	if !ok {
		return nil, service.ErrSubsiteNotFound
	}
	if input.SiteName != nil {
		s.SiteName = *input.SiteName
	}
	if input.SiteSubtitle != nil {
		s.SiteSubtitle = *input.SiteSubtitle
	}
	if input.LogoURL != nil {
		s.LogoURL = *input.LogoURL
	}
	if input.ContactURL != nil {
		s.ContactURL = *input.ContactURL
	}
	if input.FooterText != nil {
		s.FooterText = *input.FooterText
	}
	if input.ModelPlazaDescription != nil {
		s.ModelPlazaDescription = *input.ModelPlazaDescription
	}
	if input.ShowMainAnnouncements != nil {
		s.ShowMainAnnouncements = *input.ShowMainAnnouncements
	}
	if input.ShowSelfOperatedMonitor != nil {
		s.ShowSelfOperatedMonitor = *input.ShowSelfOperatedMonitor
	}
	if input.ShowRateChangeHints != nil {
		v := *input.ShowRateChangeHints
		s.ShowRateChangeHints = &v
	}
	if input.UsageRankingPublicEnabled != nil {
		s.UsageRankingPublicEnabled = *input.UsageRankingPublicEnabled
	}
	cp := *s
	return &cp, nil
}

func (r *rtSubsiteRepo) GetDomainByID(_ context.Context, id int64) (*service.SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.domains[id]; ok {
		cp := *d
		return &cp, nil
	}
	return nil, service.ErrSubsiteDomainNotFound
}

func (r *rtSubsiteRepo) GetDomainByName(_ context.Context, domain string) (*service.SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.Domain == domain {
			cp := *d
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteDomainNotFound
}

func (r *rtSubsiteRepo) ListDomainsBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.SubsiteDomain
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID {
			out = append(out, *d)
		}
	}
	return out, nil
}

func (r *rtSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID && d.Status == service.SubsiteDomainStatusActive {
			return d.Domain, nil
		}
	}
	return "", service.ErrSubsiteDomainNotFound
}

func (r *rtSubsiteRepo) GetTenantByDomain(_ context.Context, domain string) (*service.SubsiteTenant, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.Domain == domain {
			s, ok := r.subsites[d.SubsiteID]
			if !ok {
				return nil, service.ErrSubsiteNotFound
			}
			return s.ToTenant(d.Domain, d.Status), nil
		}
	}
	return nil, service.ErrSubsiteDomainNotFound
}

func (r *rtSubsiteRepo) UpdateDomainDNSVerified(_ context.Context, domainID int64, verifiedAt time.Time, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.domains[domainID]
	if !ok {
		return service.ErrSubsiteDomainNotFound
	}
	t := verifiedAt
	d.DNSVerifiedAt = &t
	d.Status = status
	return nil
}

func (r *rtSubsiteRepo) UpdateDomainCertStatus(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.domains[domainID]
	if !ok {
		return service.ErrSubsiteDomainNotFound
	}
	t := checkedAt
	d.CertStatus = certStatus
	d.CertLastError = lastError
	d.CertCheckedAt = &t
	d.Status = status
	return nil
}

func (r *rtSubsiteRepo) UpdateDomainCertStatusIfActive(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.domains[domainID]
	if !ok || d.Status != service.SubsiteDomainStatusActive {
		return false, nil
	}
	t := checkedAt
	d.CertStatus = certStatus
	d.CertLastError = lastError
	d.CertCheckedAt = &t
	return true, nil
}

func (r *rtSubsiteRepo) CountDomainsByStatus(_ context.Context, status string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int64
	for _, d := range r.domains {
		if d.Status == status {
			count++
		}
	}
	return count, nil
}

func (r *rtSubsiteRepo) SetPrimaryDomain(_ context.Context, subsiteID, domainID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID {
			d.IsPrimary = d.ID == domainID
		}
	}
	return nil
}

func (r *rtSubsiteRepo) DeleteDomain(_ context.Context, subsiteID, domainID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.domains[domainID]
	if !ok || d.SubsiteID != subsiteID {
		return service.ErrSubsiteDomainNotFound
	}
	delete(r.domains, domainID)
	return nil
}

func (r *rtSubsiteRepo) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.SubsiteDistributableGroup, 0, len(r.distGroups))
	for _, g := range r.distGroups {
		if g.SubsiteDistributable {
			out = append(out, g)
		}
	}
	return out, nil
}

func (r *rtSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.SubsiteGroupConfig
	for _, cfg := range r.groupConfigs[subsiteID] {
		out = append(out, cfg)
	}
	return out, nil
}

func (r *rtSubsiteRepo) ListEnabledGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.SubsiteGroupConfig
	for _, cfg := range r.groupConfigs[subsiteID] {
		if cfg.Enabled {
			out = append(out, cfg)
		}
	}
	return out, nil
}

func (r *rtSubsiteRepo) UpsertGroupConfig(_ context.Context, cfg *service.SubsiteGroupConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.groupConfigs == nil {
		r.groupConfigs = map[int64]map[int64]service.SubsiteGroupConfig{}
	}
	if r.groupConfigs[cfg.SubsiteID] == nil {
		r.groupConfigs[cfg.SubsiteID] = map[int64]service.SubsiteGroupConfig{}
	}
	cfg.UpdatedAt = time.Now().UTC()
	r.groupConfigs[cfg.SubsiteID][cfg.GroupID] = *cfg
	return nil
}

func (r *rtSubsiteRepo) UpsertUserGroupRate(_ context.Context, rate *service.SubsiteUserGroupRate) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.userRates == nil {
		r.userRates = map[string]service.SubsiteUserGroupRate{}
	}
	r.userRates[fmt.Sprintf("%d:%d:%d", rate.SubsiteID, rate.UserID, rate.GroupID)] = *rate
	return nil
}

func (r *rtSubsiteRepo) DeleteUserGroupRate(_ context.Context, subsiteID, userID, groupID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.userRates, fmt.Sprintf("%d:%d:%d", subsiteID, userID, groupID))
	return nil
}

func (r *rtSubsiteRepo) EnsureWallet(_ context.Context, subsiteID int64) (*service.SubsiteWallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.wallets[subsiteID]; ok {
		cp := *w
		return &cp, nil
	}
	w := &service.SubsiteWallet{SubsiteID: subsiteID}
	r.wallets[subsiteID] = w
	cp := *w
	return &cp, nil
}

func (r *rtSubsiteRepo) GetWalletBySubsiteID(ctx context.Context, subsiteID int64) (*service.SubsiteWallet, error) {
	return r.EnsureWallet(ctx, subsiteID)
}

func (r *rtSubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*service.SubsiteUserSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[userID]
	if !ok || u.SubsiteID == nil || *u.SubsiteID != subsiteID {
		return nil, service.ErrSubsiteUserNotMember
	}
	return &service.SubsiteUserSummary{
		ID:                   u.ID,
		Email:                u.Email,
		Username:             u.Username,
		Status:               u.Status,
		Balance:              u.Balance,
		SubsiteID:            *u.SubsiteID,
		RestrictPublicGroups: u.RestrictPublicGroups,
		AllowedGroups:        append([]int64(nil), u.AllowedGroups...),
	}, nil
}

func (r *rtSubsiteRepo) GetSubsiteUserByEmail(_ context.Context, subsiteID int64, email string) (*service.SubsiteUserSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	trimmed := strings.TrimSpace(email)
	for _, u := range r.users {
		if u == nil || u.SubsiteID == nil || *u.SubsiteID != subsiteID {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(u.Email), trimmed) {
			return &service.SubsiteUserSummary{
				ID:                   u.ID,
				Email:                u.Email,
				Username:             u.Username,
				Status:               u.Status,
				Balance:              u.Balance,
				SubsiteID:            *u.SubsiteID,
				RestrictPublicGroups: u.RestrictPublicGroups,
				AllowedGroups:        append([]int64(nil), u.AllowedGroups...),
			}, nil
		}
	}
	return nil, service.ErrSubsiteUserNotMember
}

// Mirrors SQL in repository/subsite_repo.go:2127-2140 verbatim:
// UPDATE users SET status = $1, updated_at = NOW() WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL
func (r *rtSubsiteRepo) UpdateSubsiteUserStatus(_ context.Context, subsiteID, userID int64, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[userID]
	if !ok || u.SubsiteID == nil || *u.SubsiteID != subsiteID {
		return service.ErrSubsiteUserNotMember
	}
	u.Status = status
	return nil
}

// Mirrors SQL in repository/subsite_repo.go:2142-2180 verbatim.
func (r *rtSubsiteRepo) SetSubsiteUserAllowedGroups(_ context.Context, subsiteID, userID int64, groupIDs []int64, restrictPublicGroups bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[userID]
	if !ok || u.SubsiteID == nil || *u.SubsiteID != subsiteID {
		return service.ErrSubsiteUserNotMember
	}
	u.RestrictPublicGroups = restrictPublicGroups
	u.AllowedGroups = append([]int64(nil), groupIDs...)
	return nil
}

func (r *rtSubsiteRepo) TransferFromOwnerToSubUserAtomic(_ context.Context, input service.SubsiteOwnerTransferInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[input.TargetUserID]
	if !ok || u.SubsiteID == nil || *u.SubsiteID != input.SubsiteID {
		return service.ErrSubsiteUserNotMember
	}
	amt, _ := input.Amount.Float64()
	u.Balance += amt
	r.transfers = append(r.transfers, input)
	return nil
}

func (r *rtSubsiteRepo) TransferCommissionToOwnerBalanceAtomic(_ context.Context, subsiteID, _ int64, amount decimal.Decimal, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.wallets[subsiteID]
	if !ok {
		return service.ErrSubsiteInsufficientBalance
	}
	amt, _ := amount.Float64()
	if amt <= 0 || w.AvailableCommission < amt {
		return service.ErrSubsiteInsufficientBalance
	}
	w.AvailableCommission -= amt
	return nil
}

func (r *rtSubsiteRepo) IssueSubsiteRedeemCodesAtomic(_ context.Context, input service.SubsiteIssueRedeemCodesInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range input.Codes {
		input.Codes[i].ID = int64(8000 + i)
		input.Codes[i].CreatedAt = time.Now().UTC()
		r.issuedCodes = append(r.issuedCodes, input.Codes[i])
	}
	return nil
}

func (r *rtSubsiteRepo) GetSubsiteRedeemCodeFundingSource(_ context.Context, subsiteID, codeID int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.redeems[codeID]
	if !ok || rec.subsiteID == nil || *rec.subsiteID != subsiteID {
		return "", service.ErrRedeemCodeNotFound
	}
	return rec.fundingSource, nil
}

func (r *rtSubsiteRepo) RevokeUnusedSubsiteRedeemCodeAtomic(_ context.Context, subsiteID, _, codeID int64, _, _ string) (decimal.Decimal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.redeems[codeID]
	if !ok || rec.subsiteID == nil || *rec.subsiteID != subsiteID || rec.status != service.StatusUnused {
		return decimal.Zero, service.ErrRedeemCodeNotFound
	}
	delete(r.redeems, codeID)
	return rec.value, nil
}

func (r *rtSubsiteRepo) GetSubsiteTicketDetail(_ context.Context, subsiteID, ownerUserID, ticketID int64) (*service.SubsiteTicketDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.tickets[ticketID]
	if !ok || rec.ticket.SubsiteID == nil || *rec.ticket.SubsiteID != subsiteID {
		return nil, subticket.ErrTicketNotFound
	}
	if rec.ownerUser != ownerUserID {
		u := r.users[rec.ticket.UserID]
		if u == nil || u.SubsiteID == nil || *u.SubsiteID != subsiteID {
			return nil, subticket.ErrTicketNotFound
		}
	}
	return &service.SubsiteTicketDetail{
		Ticket:   rec.ticket,
		Messages: append([]service.SubsiteTicketMessageItem(nil), rec.messages...),
	}, nil
}

func (r *rtSubsiteRepo) ReplySubsiteTicket(_ context.Context, subsiteID, ownerUserID, ticketID int64, content string) (*service.SubsiteTicketMessageItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.tickets[ticketID]
	if !ok || rec.ticket.SubsiteID == nil || *rec.ticket.SubsiteID != subsiteID {
		return nil, subticket.ErrTicketNotFound
	}
	msg := service.SubsiteTicketMessageItem{
		ID:         int64(len(rec.messages) + 1),
		SenderID:   ownerUserID,
		SenderRole: "subsite_owner",
		Content:    content,
		CreatedAt:  time.Now().UTC(),
	}
	rec.messages = append(rec.messages, msg)
	return &msg, nil
}

func (r *rtSubsiteRepo) UpdateSubsiteTicketStatus(_ context.Context, subsiteID, _, ticketID int64, status string) (*subticket.Ticket, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.tickets[ticketID]
	if !ok || rec.ticket.SubsiteID == nil || *rec.ticket.SubsiteID != subsiteID {
		return nil, subticket.ErrTicketNotFound
	}
	rec.ticket.Status = status
	cp := rec.ticket
	return &cp, nil
}

func (r *rtSubsiteRepo) CreateAuditLog(_ context.Context, entry *service.SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditLogs = append(r.auditLogs, *entry)
	return nil
}

type rtUserRepo struct {
	service.UserRepository
	mu    sync.Mutex
	users map[int64]*service.User
}

func (r *rtUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

func (r *rtUserRepo) Update(_ context.Context, user *service.User, fields service.UserUpdateFields) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, ok := r.users[user.ID]
	if !ok {
		return service.ErrUserNotFound
	}
	if fields.PasswordHash {
		existing.PasswordHash = user.PasswordHash
	}
	return nil
}

func (r *rtUserRepo) UpdateLastLoginAt(_ context.Context, _ int64, _ time.Time) error { return nil }
func (r *rtUserRepo) GetUserAvatar(_ context.Context, _ int64) (*service.UserAvatar, error) {
	return nil, nil
}

type rtAPIKeyRepo struct {
	service.APIKeyRepository
	mu   sync.Mutex
	keys map[int64]*service.APIKey
}

func (r *rtAPIKeyRepo) ListByUserID(_ context.Context, userID int64, params pagination.PaginationParams, _ service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.APIKey
	for _, k := range r.keys {
		if k.UserID == userID {
			out = append(out, *k)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func (r *rtAPIKeyRepo) GetByID(_ context.Context, id int64) (*service.APIKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if k, ok := r.keys[id]; ok {
		cp := *k
		return &cp, nil
	}
	return nil, service.ErrAPIKeyNotFound
}

func (r *rtAPIKeyRepo) Update(_ context.Context, key *service.APIKey, fields service.APIKeyUpdateFields) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, ok := r.keys[key.ID]
	if !ok {
		return service.ErrAPIKeyNotFound
	}
	if fields.Status {
		existing.Status = key.Status
	}
	return nil
}

type rtAnnouncementRepo struct {
	announcement.AnnouncementRepository
	mu     sync.Mutex
	nextID int64
	items  map[int64]*announcement.Announcement
}

func (r *rtAnnouncementRepo) Create(_ context.Context, a *announcement.Announcement) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.nextID == 0 {
		r.nextID = 1000
	}
	r.nextID++
	a.ID = r.nextID
	cp := *a
	r.items[a.ID] = &cp
	return nil
}

func (r *rtAnnouncementRepo) GetByID(_ context.Context, id int64) (*announcement.Announcement, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.items[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, announcement.ErrAnnouncementNotFound
}

func (r *rtAnnouncementRepo) Update(_ context.Context, a *announcement.Announcement) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *a
	r.items[a.ID] = &cp
	return nil
}

func (r *rtAnnouncementRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.items, id)
	return nil
}

type rtRefreshTokenCache struct {
	service.RefreshTokenCache
	mu                    sync.Mutex
	deletedUsers          []int64
	deletedTokenHashes    []string
	revokedAccessBeforeBy map[int64]time.Time
}

func (c *rtRefreshTokenCache) StoreRefreshToken(_ context.Context, _ string, _ *service.RefreshTokenData, _ time.Duration) error {
	return nil
}
func (c *rtRefreshTokenCache) GetRefreshToken(_ context.Context, _ string) (*service.RefreshTokenData, error) {
	return nil, service.ErrRefreshTokenNotFound
}
func (c *rtRefreshTokenCache) DeleteRefreshToken(_ context.Context, tokenHash string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deletedTokenHashes = append(c.deletedTokenHashes, tokenHash)
	return nil
}
func (c *rtRefreshTokenCache) AddToUserTokenSet(_ context.Context, _ int64, _ string, _ time.Duration) error {
	return nil
}
func (c *rtRefreshTokenCache) AddToFamilyTokenSet(_ context.Context, _, _ string, _ time.Duration) error {
	return nil
}
func (c *rtRefreshTokenCache) DeleteUserRefreshTokens(_ context.Context, userID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deletedUsers = append(c.deletedUsers, userID)
	return nil
}
func (c *rtRefreshTokenCache) RevokeAccessTokensBefore(_ context.Context, userID int64, before time.Time, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revokedAccessBeforeBy == nil {
		c.revokedAccessBeforeBy = map[int64]time.Time{}
	}
	c.revokedAccessBeforeBy[userID] = before
	return nil
}
func (c *rtRefreshTokenCache) AccessTokensRevokedBefore(_ context.Context, userID int64) (time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revokedAccessBeforeBy[userID], nil
}

type rtPersonalKeyRevoker struct {
	mu           sync.Mutex
	revokedUsers []int64
}

func (r *rtPersonalKeyRevoker) Delete(_ context.Context, userID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revokedUsers = append(r.revokedUsers, userID)
	return true, nil
}

type rtDNSResolver struct {
	txt   map[string][]string
	cname map[string]string
}

func (d *rtDNSResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	return d.txt[strings.ToLower(strings.TrimSuffix(name, "."))], nil
}
func (d *rtDNSResolver) LookupCNAME(_ context.Context, host string) (string, error) {
	return d.cname[strings.ToLower(strings.TrimSuffix(host, "."))], nil
}

type rtTLSRateLimiter struct {
	allowed bool
	err     error
}

func (l *rtTLSRateLimiter) AllowTLSAsk(_ context.Context, _ string, _, _ int) (bool, error) {
	if l.err != nil {
		return false, l.err
	}
	return l.allowed, nil
}

func mountFullSubsiteAdminRouter(h *SubsiteAdminHandler, subsite *service.Subsite) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/subsite-admin", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subsite.OwnerUserID})
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, subsite)
		c.Next()
	})
	g.PUT("/brand", h.UpdateBrand)
	g.POST("/domains/:id/verify-dns", h.VerifyDomainDNS)
	g.DELETE("/domains/:id", h.DeleteDomain)
	g.PUT("/groups/:group_id", h.UpdateGroup)
	g.POST("/announcements", h.CreateAnnouncement)
	g.PUT("/announcements/:id", h.UpdateAnnouncement)
	g.DELETE("/announcements/:id", h.DeleteAnnouncement)
	g.GET("/users/:id", h.GetUser)
	g.PUT("/users/:id/status", h.UpdateUserStatus)
	g.PUT("/users/:id/allowed-groups", h.UpdateUserAllowedGroups)
	g.PUT("/users/:id/group-rates/:group_id", h.SetUserGroupRate)
	g.DELETE("/users/:id/group-rates/:group_id", h.DeleteUserGroupRate)
	g.POST("/users/:id/reset-password", h.ResetUserPassword)
	g.GET("/users/:id/api-keys", h.ListUserAPIKeys)
	g.POST("/users/:id/api-keys/:key_id/disable", h.DisableUserAPIKey)
	g.POST("/redeem-codes", h.CreateRedeemCodes)
	g.POST("/redeem-codes/:id/revoke", h.RevokeRedeemCode)
	g.POST("/commission/transfer-to-balance", h.TransferCommissionToBalance)
	g.POST("/balance-transfers", h.CreateBalanceTransfer)
	g.GET("/tickets/:id", h.GetTicket)
	g.POST("/tickets/:id/reply", h.ReplyTicket)
	g.PUT("/tickets/:id/status", h.UpdateTicketStatus)
	return r
}

func newRedTeamSubsiteAdminFixtureWithEmail(emailSvc *email.EmailService) (
	*gin.Engine,
	*rtSubsiteRepo,
	*rtUserRepo,
	*rtAPIKeyRepo,
	*rtAnnouncementRepo,
	*rtRefreshTokenCache,
	*rtPersonalKeyRevoker,
	*service.SubsiteConsoleService,
) {
	subAID := int64(10)
	subBID := int64(20)
	ownerAID := int64(100)
	ownerBID := int64(200)
	memberAID := int64(101)
	adminInSubAID := int64(102)
	memberBID := int64(201)
	mainUserID := int64(301)

	subA := &service.Subsite{
		ID:                   subAID,
		OwnerUserID:          ownerAID,
		Status:               service.SubsiteStatusActive,
		SiteName:             "Subsite Alpha",
		RebateMode:           service.SubsiteRebateModeSpreadOnly,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
		DailyTransferLimit:   1000,
	}
	subB := &service.Subsite{
		ID:                   subBID,
		OwnerUserID:          ownerBID,
		Status:               service.SubsiteStatusActive,
		SiteName:             "Subsite Beta",
		RebateMode:           service.SubsiteRebateModeSpreadOnly,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
		DailyTransferLimit:   1000,
	}
	users := map[int64]*service.User{
		ownerAID:      {ID: ownerAID, Email: "owner-a@example.test", Username: "ownera", Role: service.RoleUser, Status: service.StatusActive, Balance: 500},
		ownerBID:      {ID: ownerBID, Email: "owner-b@example.test", Username: "ownerb", Role: service.RoleUser, Status: service.StatusActive, Balance: 500},
		memberAID:     {ID: memberAID, Email: "member-a@example.test", Username: "membera", Role: service.RoleUser, Status: service.StatusActive, Balance: 10, SubsiteID: &subAID},
		adminInSubAID: {ID: adminInSubAID, Email: "platform-admin@example.test", Username: "superadmin", Role: service.RoleAdmin, Status: service.StatusActive, Balance: 999, SubsiteID: &subAID},
		memberBID:     {ID: memberBID, Email: "b-secret-pii@example.test", Username: "secretb", Role: service.RoleUser, Status: service.StatusActive, Balance: 999.99, SubsiteID: &subBID},
		mainUserID:    {ID: mainUserID, Email: "main-secret-pii@example.test", Username: "secretmain", Role: service.RoleUser, Status: service.StatusActive, Balance: 8888.88, SubsiteID: nil},
	}

	floorMin := 1.2
	repo := &rtSubsiteRepo{
		subsites: map[int64]*service.Subsite{subAID: subA, subBID: subB},
		domains: map[int64]*service.SubsiteDomain{
			1001: {ID: 1001, SubsiteID: subAID, Domain: "sub-a.example.test", VerifyToken: "kv-aaa", Status: service.SubsiteDomainStatusActive},
			1002: {ID: 1002, SubsiteID: subBID, Domain: "sub-b.example.test", VerifyToken: "kv-bbb", Status: service.SubsiteDomainStatusPendingDNS},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 5, Name: "Dist Group", Platform: "anthropic", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floorMin},
			{ID: 99, Name: "Internal Non-Dist", Platform: "anthropic", RateMultiplier: 1.0, SubsiteDistributable: false},
		},
		users: users,
		wallets: map[int64]*service.SubsiteWallet{
			subAID: {SubsiteID: subAID, AvailableCommission: 100},
			subBID: {SubsiteID: subBID, AvailableCommission: 100},
		},
		redeems: map[int64]*rtRedeemRecord{
			701: {id: 701, subsiteID: &subAID, fundingSource: "balance", value: decimal.NewFromInt(10), status: service.StatusUnused},
			702: {id: 702, subsiteID: &subBID, fundingSource: "balance", value: decimal.NewFromInt(20), status: service.StatusUnused},
			703: {id: 703, subsiteID: nil, fundingSource: "balance", value: decimal.NewFromInt(30), status: service.StatusUnused},
		},
		tickets: map[int64]*rtTicketRecord{
			801: {
				ticket:    subticket.Ticket{ID: 801, UserID: memberAID, SubsiteID: &subAID, Subject: "A Ticket", Status: "open"},
				ownerUser: ownerAID,
				messages:  []service.SubsiteTicketMessageItem{{ID: 1, SenderID: memberAID, SenderRole: "user", Content: "hello A"}},
			},
			802: {
				ticket:    subticket.Ticket{ID: 802, UserID: memberBID, SubsiteID: &subBID, Subject: "B Confidential Ticket", Status: "open"},
				ownerUser: ownerBID,
				messages:  []service.SubsiteTicketMessageItem{{ID: 2, SenderID: memberBID, SenderRole: "user", Content: "B Private Secret Message"}},
			},
			803: {
				ticket:    subticket.Ticket{ID: 803, UserID: mainUserID, SubsiteID: nil, Subject: "Main Confidential Ticket", Status: "open"},
				ownerUser: 0,
				messages:  []service.SubsiteTicketMessageItem{{ID: 3, SenderID: mainUserID, SenderRole: "user", Content: "Main Private Secret Message"}},
			},
		},
	}
	userRepo := &rtUserRepo{users: users}
	apiKeyRepo := &rtAPIKeyRepo{
		keys: map[int64]*service.APIKey{
			501: {ID: 501, UserID: memberAID, Name: "MemberA-Key", Key: "test-live-key-never-expose-999", KeyPrefix: "tk-99999", KeyHash: "hash-member-a-secret", Status: service.StatusAPIKeyActive},
			502: {ID: 502, UserID: memberBID, Name: "MemberB-Key", Key: "test-subsite-b-secret-val", KeyPrefix: "tk-bbbb1", KeyHash: "hash-member-b-secret", Status: service.StatusAPIKeyActive},
			503: {ID: 503, UserID: mainUserID, Name: "Main-Key", Key: "test-main-secret-val", KeyPrefix: "tk-main1", KeyHash: "hash-main-secret", Status: service.StatusAPIKeyActive},
			504: {ID: 504, UserID: adminInSubAID, Name: "Admin-Key", Key: "test-admin-secret-val", KeyPrefix: "tk-adm01", KeyHash: "hash-admin-secret", Status: service.StatusAPIKeyActive},
		},
	}
	annRepo := &rtAnnouncementRepo{
		items: map[int64]*announcement.Announcement{
			901: {ID: 901, SubsiteID: &subAID, Title: "A Own Notice", Content: "A Body", Status: announcement.AnnouncementStatusActive},
			902: {ID: 902, SubsiteID: &subBID, Title: "B Secret Notice", Content: "B Body", Status: announcement.AnnouncementStatusActive},
			903: {ID: 903, SubsiteID: nil, Title: "Main Admin Notice", Content: "Main Body", Status: announcement.AnnouncementStatusActive},
		},
	}
	annSvc := service.NewAnnouncementService(annRepo, nil, nil, nil)
	refreshCache := &rtRefreshTokenCache{}
	keyRevoker := &rtPersonalKeyRevoker{}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "redteam-unit-jwt-secret-0123456789", ExpireHour: 1},
		Subsite: config.SubsiteConfig{
			CnameTarget: "edge.cname.example.test",
			EdgeSecret:  "redteam-edge-secret-0123456789",
		},
	}
	authSvc := service.NewAuthService(nil, userRepo, nil, refreshCache, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	authSvc.SetPersonalAPIKeyRevoker(keyRevoker)
	subSvc := service.NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	subSvc.SetDNSResolver(&rtDNSResolver{
		txt: map[string][]string{
			"_kedaya-verify.sub-b.example.test": {"kv-bbb"},
		},
	})
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, apiKeyRepo, annSvc, authSvc, emailSvc, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountFullSubsiteAdminRouter(h, subA)
	return r, repo, userRepo, apiKeyRepo, annRepo, refreshCache, keyRevoker, consoleSvc
}

func newRedTeamSubsiteAdminFixture() (*gin.Engine, *rtSubsiteRepo, *rtUserRepo, *rtAPIKeyRepo, *rtAnnouncementRepo, *rtRefreshTokenCache, *rtPersonalKeyRevoker, *service.SubsiteConsoleService) {
	return newRedTeamSubsiteAdminFixtureWithEmail(nil)
}

// 1. Cross-Tenant IDOR Matrix
func TestRedTeamSubsite_CrossTenantIDORMatrix(t *testing.T) {
	r, repo, userRepo, apiKeyRepo, annRepo, _, _, _ := newRedTeamSubsiteAdminFixture()

	forbiddenLeaks := []string{
		"b-secret-pii@example.test",
		"main-secret-pii@example.test",
		"test-subsite-b-secret-val",
		"test-main-secret-val",
		"tk-bbbb1",
		"tk-main1",
		"B Confidential Ticket",
		"Main Confidential Ticket",
		"B Private Secret Message",
		"Main Private Secret Message",
		"B Secret Notice",
		"Main Admin Notice",
	}

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		// Subsite B user (201) & Main-site user (301) across every downstream user operation
		{"GET Subsite B user detail", http.MethodGet, "/api/v1/subsite-admin/users/201", ""},
		{"GET Main user detail", http.MethodGet, "/api/v1/subsite-admin/users/301", ""},
		{"PUT Subsite B user status", http.MethodPut, "/api/v1/subsite-admin/users/201/status", `{"status":"disabled","reason":"idor"}`},
		{"PUT Main user status", http.MethodPut, "/api/v1/subsite-admin/users/301/status", `{"status":"disabled","reason":"idor"}`},
		{"PUT Subsite B allowed-groups", http.MethodPut, "/api/v1/subsite-admin/users/201/allowed-groups", `{"allowed_groups":[5]}`},
		{"PUT Main allowed-groups", http.MethodPut, "/api/v1/subsite-admin/users/301/allowed-groups", `{"allowed_groups":[5]}`},
		{"PUT Subsite B group-rate", http.MethodPut, "/api/v1/subsite-admin/users/201/group-rates/5", `{"rate_multiplier":2.0}`},
		{"PUT Main group-rate", http.MethodPut, "/api/v1/subsite-admin/users/301/group-rates/5", `{"rate_multiplier":2.0}`},
		{"DELETE Subsite B group-rate", http.MethodDelete, "/api/v1/subsite-admin/users/201/group-rates/5", ""},
		{"DELETE Main group-rate", http.MethodDelete, "/api/v1/subsite-admin/users/301/group-rates/5", ""},
		{"POST Subsite B reset-password", http.MethodPost, "/api/v1/subsite-admin/users/201/reset-password", `{"mode":"reset_link","reason":"idor"}`},
		{"POST Main reset-password", http.MethodPost, "/api/v1/subsite-admin/users/301/reset-password", `{"mode":"reset_link","reason":"idor"}`},
		{"GET Subsite B api-keys", http.MethodGet, "/api/v1/subsite-admin/users/201/api-keys", ""},
		{"GET Main api-keys", http.MethodGet, "/api/v1/subsite-admin/users/301/api-keys", ""},
		{"POST disable Subsite B api-key directly", http.MethodPost, "/api/v1/subsite-admin/users/201/api-keys/502/disable", `{"reason":"idor"}`},
		{"POST disable Main api-key directly", http.MethodPost, "/api/v1/subsite-admin/users/301/api-keys/503/disable", `{"reason":"idor"}`},
		{"POST disable Subsite B key via Subsite A user path", http.MethodPost, "/api/v1/subsite-admin/users/101/api-keys/502/disable", `{"reason":"idor"}`},
		{"POST disable Main key via Subsite A user path", http.MethodPost, "/api/v1/subsite-admin/users/101/api-keys/503/disable", `{"reason":"idor"}`},
		{"POST balance transfer to Subsite B user", http.MethodPost, "/api/v1/subsite-admin/balance-transfers", `{"user_id":201,"amount":5,"funding_source":"balance","notes":"idor"}`},
		{"POST balance transfer to Main user", http.MethodPost, "/api/v1/subsite-admin/balance-transfers", `{"user_id":301,"amount":5,"funding_source":"balance","notes":"idor"}`},
		// Redeem code revocation IDOR
		{"POST revoke Subsite B redeem code", http.MethodPost, "/api/v1/subsite-admin/redeem-codes/702/revoke", ""},
		{"POST revoke Main redeem code", http.MethodPost, "/api/v1/subsite-admin/redeem-codes/703/revoke", ""},
		// Announcement IDOR
		{"PUT Subsite B announcement", http.MethodPut, "/api/v1/subsite-admin/announcements/902", `{"title":"hijacked"}`},
		{"PUT Main announcement", http.MethodPut, "/api/v1/subsite-admin/announcements/903", `{"title":"hijacked"}`},
		{"DELETE Subsite B announcement", http.MethodDelete, "/api/v1/subsite-admin/announcements/902", ""},
		{"DELETE Main announcement", http.MethodDelete, "/api/v1/subsite-admin/announcements/903", ""},
		// Domain IDOR
		{"POST verify Subsite B domain DNS", http.MethodPost, "/api/v1/subsite-admin/domains/1002/verify-dns", ""},
		{"DELETE Subsite B domain", http.MethodDelete, "/api/v1/subsite-admin/domains/1002", ""},
		// Ticket IDOR
		{"GET Subsite B ticket", http.MethodGet, "/api/v1/subsite-admin/tickets/802", ""},
		{"GET Main ticket", http.MethodGet, "/api/v1/subsite-admin/tickets/803", ""},
		{"POST reply Subsite B ticket", http.MethodPost, "/api/v1/subsite-admin/tickets/802/reply", `{"content":"idor reply"}`},
		{"POST reply Main ticket", http.MethodPost, "/api/v1/subsite-admin/tickets/803/reply", `{"content":"idor reply"}`},
		{"PUT status Subsite B ticket", http.MethodPut, "/api/v1/subsite-admin/tickets/802/status", `{"status":"closed"}`},
		{"PUT status Main ticket", http.MethodPut, "/api/v1/subsite-admin/tickets/803/status", `{"status":"closed"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bodyReader *bytes.Buffer
			if tc.body != "" {
				bodyReader = bytes.NewBufferString(tc.body)
			} else {
				bodyReader = bytes.NewBuffer(nil)
			}
			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.True(t, w.Code == http.StatusForbidden || w.Code == http.StatusNotFound,
				"expected 403/404 for %s, got %d body=%s", tc.name, w.Code, w.Body.String())
			respBody := w.Body.String()
			for _, leak := range forbiddenLeaks {
				require.NotContains(t, respBody, leak, "cross-tenant PII/secret leaked in %s", tc.name)
			}
		})
	}

	// Verify victim state remained 100% intact after entire IDOR barrage
	require.Equal(t, service.StatusActive, userRepo.users[201].Status)
	require.Equal(t, service.StatusActive, userRepo.users[301].Status)
	require.Equal(t, service.StatusAPIKeyActive, apiKeyRepo.keys[502].Status)
	require.Equal(t, service.StatusAPIKeyActive, apiKeyRepo.keys[503].Status)
	require.NotNil(t, repo.redeems[702])
	require.NotNil(t, repo.redeems[703])
	require.NotNil(t, annRepo.items[902])
	require.Equal(t, "B Secret Notice", annRepo.items[902].Title)
	require.NotNil(t, annRepo.items[903])
	require.Equal(t, "Main Admin Notice", annRepo.items[903].Title)
	require.NotNil(t, repo.domains[1002])
	require.Equal(t, service.SubsiteDomainStatusPendingDNS, repo.domains[1002].Status)
	require.Equal(t, "open", repo.tickets[802].ticket.Status)
	require.Equal(t, "open", repo.tickets[803].ticket.Status)
	require.Empty(t, repo.transfers)
}

// 2. Privilege Escalation Matrix
func TestRedTeamSubsite_PrivilegeEscalation(t *testing.T) {
	r, _, userRepo, apiKeyRepo, _, refreshCache, keyRevoker, _ := newRedTeamSubsiteAdminFixture()

	t.Run("owner cannot disable self", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/users/100/status", bytes.NewBufferString(`{"status":"disabled","reason":"self"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.True(t, w.Code == http.StatusForbidden || w.Code == http.StatusNotFound, "got %d %s", w.Code, w.Body.String())
		require.Equal(t, service.StatusActive, userRepo.users[100].Status)
	})

	t.Run("owner cannot reset own password", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/100/reset-password", bytes.NewBufferString(`{"mode":"reset_link","reason":"self"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.True(t, w.Code == http.StatusForbidden || w.Code == http.StatusNotFound, "got %d %s", w.Code, w.Body.String())
	})

	t.Run("owner cannot reset password of platform admin even if admin has subsite_id", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/102/reset-password", bytes.NewBufferString(`{"mode":"reset_link","reason":"escalate"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.True(t, w.Code == http.StatusForbidden || w.Code == http.StatusNotFound, "got %d %s", w.Code, w.Body.String())
		require.Empty(t, userRepo.users[102].PasswordHash)
	})

	t.Run("owner cannot disable platform admin user even if admin has subsite_id", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/users/102/status", bytes.NewBufferString(`{"status":"disabled","reason":"dos platform admin"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.True(t, w.Code == http.StatusForbidden || w.Code == http.StatusNotFound,
			"PRIVILEGE ESCALATION: subsite owner disabled platform admin! status=%d body=%s", w.Code, w.Body.String())
		require.Equal(t, service.StatusActive, userRepo.users[102].Status, "platform admin status MUST NOT be modified by subsite owner")
		require.NotContains(t, refreshCache.deletedUsers, int64(102), "platform admin sessions MUST NOT be revoked by subsite owner")
		require.NotContains(t, keyRevoker.revokedUsers, int64(102), "platform admin personal API keys MUST NOT be revoked by subsite owner")
	})

	t.Run("owner cannot disable platform admin API key even if admin has subsite_id", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/102/api-keys/504/disable", bytes.NewBufferString(`{"reason":"dos admin key"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.True(t, w.Code == http.StatusForbidden || w.Code == http.StatusNotFound,
			"PRIVILEGE ESCALATION: subsite owner disabled platform admin API key! status=%d body=%s", w.Code, w.Body.String())
		require.Equal(t, service.StatusAPIKeyActive, apiKeyRepo.keys[504].Status, "platform admin API key MUST remain active")
	})

	t.Run("owner cannot grant non-distributable group in allowed-groups or set pricing on it", func(t *testing.T) {
		// allowed-groups with non-distributable group 99
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/users/101/allowed-groups", bytes.NewBufferString(`{"allowed_groups":[5,99]}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "SUBSITE_GROUP_NOT_DISTRIBUTABLE")

		// L1 group update on non-distributable group 99
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/99", bytes.NewBufferString(`{"enabled":true,"rate_multiplier":1.5}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)

		// L2 per-user group rate on non-distributable group 99
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/users/101/group-rates/99", bytes.NewBufferString(`{"rate_multiplier":1.5}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
	})
}

// 3. API Key & Password Hygiene
func TestRedTeamSubsite_APIKeyAndPasswordHygiene(t *testing.T) {
	email.SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { email.SetSMTPAllowPrivateTargetsForTest(false) })
	smtpPort, smtpConns := startHandlerFakeSMTPServer(t)
	emailSettingRepo := &oauthPendingFlowSettingRepoStub{
		values: map[string]string{
			service.SettingKeySMTPHost:     "127.0.0.1",
			service.SettingKeySMTPPort:     strconv.Itoa(smtpPort),
			service.SettingKeySMTPUsername: "rt-smtp-user",
			service.SettingKeySMTPPassword: "rt-smtp-pass",
			service.SettingKeySMTPFrom:     "noreply@sub-a.example.test",
			service.SettingKeySMTPUseTLS:   "false",
		},
	}
	emailSvc := service.NewEmailService(emailSettingRepo, &waveAEmailCache{})
	r, repo, _, _, _, refreshCache, keyRevoker, consoleSvc := newRedTeamSubsiteAdminFixtureWithEmail(emailSvc)

	// 1. GET /users/:id/api-keys NEVER exposes plaintext key or KeyHash
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users/101/api-keys", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"key_masked":"tk-99999****"`)
	require.NotContains(t, w.Body.String(), "test-live-key-never-expose-999")
	require.NotContains(t, w.Body.String(), "hash-member-a-secret")

	// 2a. POST /users/:id/reset-password MUST reject temp_password mode (account-takeover hardening)
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/101/reset-password",
		bytes.NewBufferString(`{"mode":"temp_password","reason":"account recovery"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_RESET_MODE")
	require.Equal(t, int32(0), smtpConns.Load())

	// 2b. POST /users/:id/reset-password with reset_link revokes refresh sessions, access tokens, AND uak_,
	// sends Cache-Control: no-store, NEVER returns temp_password/reset_url, and writes ZERO secrets to audit logs.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/101/reset-password",
		bytes.NewBufferString(`{"mode":"reset_link","reason":"account recovery"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.NotContains(t, w.Body.String(), `"temp_password"`)
	require.NotContains(t, w.Body.String(), `"reset_url"`)

	var resetResp struct {
		Data struct {
			EmailSent       bool `json:"email_sent"`
			SessionsRevoked bool `json:"sessions_revoked"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resetResp))
	require.True(t, resetResp.Data.EmailSent)
	require.True(t, resetResp.Data.SessionsRevoked)
	require.GreaterOrEqual(t, smtpConns.Load(), int32(1))
	require.Contains(t, refreshCache.deletedUsers, int64(101), "refresh sessions MUST be revoked")
	require.False(t, refreshCache.revokedAccessBeforeBy[101].IsZero(), "stateless access tokens MUST be revoked")
	require.Contains(t, keyRevoker.revokedUsers, int64(101), "personal uak_ API key MUST be revoked")

	// 3. POST /redeem-codes returns no-store and writes ZERO plaintext redeem codes to audit logs
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/redeem-codes",
		bytes.NewBufferString(`{"value":5,"count":2,"funding_source":"balance","notes":"hygiene-check"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Len(t, repo.issuedCodes, 2)

	// 4. Direct scrubber test: forbidden keys (including nested) MUST never survive into audit_logs
	consoleSvc.RecordAuditLog(context.Background(), 10, 100, "test.scrub", "user", "101", map[string]any{
		"safe_note":     "visible",
		"password":      "raw-pw-leak",
		"temp_password": "temp-pw-leak",
		"reset_url":     "https://sub-a.example.test/reset?token=secret-tok",
		"access_token":  "jwt-secret-leak",
		"redeem_code":   "SUB-LEAK-1111-2222",
		"nested": map[string]any{
			"api_key":     "nested-key-leak",
			"totp_secret": "JBSWY3DPEHPK3PXP",
			"ok_field":    "kept",
		},
	}, "198.51.100.10")

	auditJSON, err := json.Marshal(repo.auditLogs)
	require.NoError(t, err)
	auditStr := string(auditJSON)
	for _, secret := range []string{
		repo.issuedCodes[0].Code,
		repo.issuedCodes[1].Code,
		"raw-pw-leak",
		"temp-pw-leak",
		"secret-tok",
		"jwt-secret-leak",
		"SUB-LEAK-1111-2222",
		"nested-key-leak",
		"JBSWY3DPEHPK3PXP",
	} {
		require.NotContains(t, auditStr, secret, "audit log leaked sensitive secret %q", secret)
	}
	require.Contains(t, auditStr, "visible")
	require.Contains(t, auditStr, "kept")
}

// 4. /internal/subsites/tls-ask Abuse Matrix
func TestRedTeamSubsite_TLSAskAbuse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	verifiedAt := time.Now().UTC()

	repo := &rtSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Active"},
			2: {ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusPending, SiteName: "Pending"},
			3: {ID: 3, OwnerUserID: 30, Status: service.SubsiteStatusSuspended, SiteName: "Suspended"},
			4: {ID: 4, OwnerUserID: 40, Status: service.SubsiteStatusClosed, SiteName: "Closed"},
		},
		domains: map[int64]*service.SubsiteDomain{
			1: {ID: 1, SubsiteID: 1, Domain: "valid.example.test", VerifyToken: "tok-valid", DNSVerifiedAt: &verifiedAt, Status: service.SubsiteDomainStatusDNSVerified},
			2: {ID: 2, SubsiteID: 1, Domain: "unverified.example.test", VerifyToken: "tok-unv", DNSVerifiedAt: nil, Status: service.SubsiteDomainStatusPendingDNS},
			3: {ID: 3, SubsiteID: 1, Domain: "mismatch-dns.example.test", VerifyToken: "tok-mis", DNSVerifiedAt: &verifiedAt, Status: service.SubsiteDomainStatusDNSVerified},
			4: {ID: 4, SubsiteID: 2, Domain: "pending-sub.example.test", VerifyToken: "tok-pend", DNSVerifiedAt: &verifiedAt, Status: service.SubsiteDomainStatusDNSVerified},
			5: {ID: 5, SubsiteID: 3, Domain: "suspended-sub.example.test", VerifyToken: "tok-susp", DNSVerifiedAt: &verifiedAt, Status: service.SubsiteDomainStatusActive},
			6: {ID: 6, SubsiteID: 4, Domain: "closed-sub.example.test", VerifyToken: "tok-clos", DNSVerifiedAt: &verifiedAt, Status: service.SubsiteDomainStatusActive},
		},
	}
	dns := &rtDNSResolver{
		txt: map[string][]string{
			"_kedaya-verify.valid.example.test":         {"tok-valid"},
			"_kedaya-verify.unverified.example.test":    {"tok-unv"},
			"_kedaya-verify.mismatch-dns.example.test":  {"wrong-token"},
			"_kedaya-verify.pending-sub.example.test":   {"tok-pend"},
			"_kedaya-verify.suspended-sub.example.test": {"tok-susp"},
			"_kedaya-verify.closed-sub.example.test":    {"tok-clos"},
		},
	}
	limiter := &rtTLSRateLimiter{allowed: true}
	cfg := &config.Config{
		Server: config.ServerConfig{FrontendURL: "https://portal.example.test"},
		Subsite: config.SubsiteConfig{
			EdgeSecret:                 "prod-edge-secret-9f8e7d",
			CnameTarget:                "edge.cname.example.test",
			ReservedDomains:            []string{"main.example.test"},
			TLSCertRatePerDomainPerDay: 5,
			TLSCertGlobalPerMinute:     10,
		},
	}
	subSvc := service.NewSubsiteService(repo, cfg, nil, nil, limiter, nil)
	subSvc.SetDNSResolver(dns)
	h := NewSubsiteHandler(subSvc, cfg)
	r := gin.New()
	r.GET("/internal/subsites/tls-ask", h.TLSAsk)

	callAsk := func(rawQueryDomain, remoteAddr, secret string, extraHeaders map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain="+url.QueryEscape(rawQueryDomain), nil)
		req.RemoteAddr = remoteAddr
		if secret != "" {
			req.Header.Set(middleware2.SubsiteEdgeSecretHeader, secret)
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		return w
	}

	// Positive baseline: valid secret + active subsite + verified DNS + allowed rate-limit -> 200
	w := callAsk("valid.example.test", "198.51.100.1:40000", "prod-edge-secret-9f8e7d", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// P0-2: Public edge traffic forwarded by Caddy :10443 attaches X-Subsite-Host alongside
	// the valid edge secret. TLSAsk MUST reject ANY request carrying X-Subsite-Host or
	// X-Forwarded-Host even when X-Subsite-Edge-Secret matches!
	w = callAsk("valid.example.test", "127.0.0.1:44444", "prod-edge-secret-9f8e7d", map[string]string{
		middleware2.SubsiteHostHeader: "valid.example.test",
	})
	require.Equal(t, http.StatusForbidden, w.Code, "tls-ask MUST reject public edge traffic with X-Subsite-Host")

	w = callAsk("valid.example.test", "127.0.0.1:44444", "prod-edge-secret-9f8e7d", map[string]string{
		"X-Forwarded-Host": "valid.example.test",
	})
	require.Equal(t, http.StatusForbidden, w.Code, "tls-ask MUST reject request carrying X-Forwarded-Host")

	// Missing secret even from 127.0.0.1 loopback MUST 403 when EdgeSecret != ""
	w = callAsk("valid.example.test", "127.0.0.1:44444", "", nil)
	require.Equal(t, http.StatusForbidden, w.Code)

	// Wrong secret from 127.0.0.1 loopback MUST 403
	w = callAsk("valid.example.test", "127.0.0.1:44444", "wrong-secret", nil)
	require.Equal(t, http.StatusForbidden, w.Code)

	// Spoofed X-Forwarded-For from remote IP without secret MUST 403
	w = callAsk("valid.example.test", "203.0.113.5:50000", "", map[string]string{"X-Forwarded-For": "127.0.0.1"})
	require.Equal(t, http.StatusForbidden, w.Code)

	// Denied domain vectors even WITH valid edge secret
	deniedDomains := []string{
		"",
		"unverified.example.test",
		"mismatch-dns.example.test",
		"pending-sub.example.test",
		"suspended-sub.example.test",
		"closed-sub.example.test",
		"main.example.test",
		"sub.main.example.test",
		"portal.example.test",
		"edge.cname.example.test",
		"evil.edge.cname.example.test",
		"127.0.0.1",
		"127.1",
		"2130706433",
		"0x7f000001",
		"0177.0.0.1",
		"::1",
		"[::1]",
		"*.evil.test",
		"*.valid.example.test",
		"valid.example.test\r\n",
		"valid.example.test\x00",
		"localhost",
		"evil.localhost",
	}
	for _, dom := range deniedDomains {
		t.Run("denied_domain_"+fmt.Sprintf("%q", dom), func(t *testing.T) {
			w = callAsk(dom, "127.0.0.1:44444", "prod-edge-secret-9f8e7d", nil)
			require.Equal(t, http.StatusForbidden, w.Code, "tls-ask MUST reject domain %q", dom)
		})
	}

	// Rate-limit exhaustion -> 403
	limiter.allowed = false
	w = callAsk("valid.example.test", "127.0.0.1:44444", "prod-edge-secret-9f8e7d", nil)
	require.Equal(t, http.StatusForbidden, w.Code)

	// Rate-limiter Redis error -> fail-closed 403
	limiter.allowed = true
	limiter.err = errors.New("redis unavailable")
	w = callAsk("valid.example.test", "127.0.0.1:44444", "prod-edge-secret-9f8e7d", nil)
	require.Equal(t, http.StatusForbidden, w.Code)
	limiter.err = nil

	// Nil rate-limiter -> fail-closed 403
	nilLimiterSvc := service.NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	nilLimiterSvc.SetDNSResolver(dns)
	hNil := NewSubsiteHandler(nilLimiterSvc, cfg)
	rNil := gin.New()
	rNil.GET("/internal/subsites/tls-ask", hNil.TLSAsk)
	req := httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=valid.example.test", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set(middleware2.SubsiteEdgeSecretHeader, "prod-edge-secret-9f8e7d")
	wNil := httptest.NewRecorder()
	rNil.ServeHTTP(wNil, req)
	require.Equal(t, http.StatusForbidden, wNil.Code)
}

// 5. OAuth Broker Attacks
func TestRedTeamSubsite_OAuthBrokerAttacks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	totpSecret := "JBSWY3DPEHPK3PXP"
	repo := &rtSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubA"},
			2: {ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusActive, SiteName: "SubB"},
			3: {ID: 3, OwnerUserID: 30, Status: service.SubsiteStatusSuspended, SiteName: "SubSusp"},
		},
		domains: map[int64]*service.SubsiteDomain{
			1: {ID: 1, SubsiteID: 1, Domain: "sub-a.example.test", Status: service.SubsiteDomainStatusActive},
			2: {ID: 2, SubsiteID: 2, Domain: "sub-b.example.test", Status: service.SubsiteDomainStatusActive},
			3: {ID: 3, SubsiteID: 1, Domain: "unverified-a.example.test", Status: service.SubsiteDomainStatusPendingDNS},
			4: {ID: 4, SubsiteID: 3, Domain: "susp.example.test", Status: service.SubsiteDomainStatusActive},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "broker-redteam-secret-1234567890", ExpireHour: 1},
	}
	subSvc := service.NewSubsiteService(repo, cfg, nil, nil, &rtTLSRateLimiter{allowed: true}, nil)
	ticketStore := &stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}
	broker := service.NewSubsiteOAuthBrokerService(ticketStore, subSvc)

	sub1ID := int64(1)
	userRepo := &rtUserRepo{
		users: map[int64]*service.User{
			88: {
				ID:                  88,
				Email:               "victim@example.test",
				Role:                service.RoleUser,
				Status:              service.StatusActive,
				SubsiteID:           &sub1ID,
				TotpEnabled:         true,
				TotpSecretEncrypted: &totpSecret,
			},
		},
	}
	totpCache := &stubHandlerTotpCache{
		sessions: map[string]*service.TotpLoginSession{},
		used:     map[string]bool{},
	}
	totpSvc := service.NewTotpService(userRepo, &stubHandlerEncryptor{}, totpCache, nil, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	authSvc := service.NewAuthService(nil, userRepo, nil, &rtRefreshTokenCache{}, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	authHandler := NewAuthHandler(cfg, authSvc, userSvc, nil, nil, nil, totpSvc, nil)
	authHandler.SetSubsiteServices(subSvc, broker)

	t.Run("open redirect & control-char payloads MUST fall back to /dashboard", func(t *testing.T) {
		hostileRedirects := []string{
			"https://evil.test",
			"http://evil.test/steal",
			"//evil.test",
			"/\\evil.test",
			"/keys\r\nSet-Cookie: a=b",
			"\r\n/keys",
			"\t/keys",
		}
		for _, badRedirect := range hostileRedirects {
			t.Run(fmt.Sprintf("%q", badRedirect), func(t *testing.T) {
				payload, _ := json.Marshal(map[string]string{
					"subsite_domain": "sub-a.example.test",
					"redirect":       badRedirect,
				})
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket", bytes.NewReader(payload))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 88})
				authHandler.IssueSubsiteOAuthTicket(c)
				require.Equal(t, http.StatusOK, w.Code)

				var env struct {
					Data SubsiteOAuthTicketResponse `json:"data"`
				}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
				require.Equal(t, "/dashboard", env.Data.Redirect,
					"hostile redirect %q MUST sanitize to /dashboard, got %q", badRedirect, env.Data.Redirect)
				require.True(t, strings.HasPrefix(env.Data.CallbackURL, "https://sub-a.example.test/auth/handoff-callback#"))
				require.NotContains(t, env.Data.CallbackURL, "evil.test")
				require.NotContains(t, env.Data.CallbackURL, "\r")
				require.NotContains(t, env.Data.CallbackURL, "\n")
			})
		}
	})

	t.Run("unverified, suspended, and unknown subsite domains rejected", func(t *testing.T) {
		for _, dom := range []string{"unverified-a.example.test", "susp.example.test", "unknown.evil.test", "127.0.0.1"} {
			payload, _ := json.Marshal(map[string]string{"subsite_domain": dom, "redirect": "/keys"})
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket", bytes.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 88})
			authHandler.IssueSubsiteOAuthTicket(c)
			require.Equal(t, http.StatusBadRequest, w.Code, "domain %q MUST be rejected", dom)
		}
	})

	t.Run("ticket replay and cross-domain redemption fail closed", func(t *testing.T) {
		issue := func() string {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket",
				bytes.NewBufferString(`{"subsite_domain":"sub-a.example.test","redirect":"/keys"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 88})
			authHandler.IssueSubsiteOAuthTicket(c)
			require.Equal(t, http.StatusOK, w.Code)
			var env struct {
				Data SubsiteOAuthTicketResponse `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
			return env.Data.Ticket
		}
		exchange := func(ticket string, tenant *service.SubsiteTenant) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-exchange",
				bytes.NewBufferString(`{"ticket":"`+ticket+`"}`))
			req.Header.Set("Content-Type", "application/json")
			if tenant != nil {
				req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
			}
			c.Request = req
			authHandler.ExchangeSubsiteOAuthTicket(c)
			return w
		}
		tenantA := &service.SubsiteTenant{ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub-a.example.test", DomainStatus: service.SubsiteDomainStatusActive}
		tenantB := &service.SubsiteTenant{ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusActive, Domain: "sub-b.example.test", DomainStatus: service.SubsiteDomainStatusActive}

		// Replay: 1st succeeds, 2nd fails 401
		t1 := issue()
		require.Equal(t, http.StatusOK, exchange(t1, tenantA).Code)
		require.Equal(t, http.StatusUnauthorized, exchange(t1, tenantA).Code)

		// Cross-domain redemption: redeeming Subsite A ticket on Subsite B MUST fail AND burn the ticket
		t2 := issue()
		require.Equal(t, http.StatusUnauthorized, exchange(t2, tenantB).Code)
		require.Equal(t, http.StatusUnauthorized, exchange(t2, tenantA).Code, "ticket burned after cross-domain attempt")

		// Main-site redemption (nil tenant) fails 401
		t3 := issue()
		require.Equal(t, http.StatusUnauthorized, exchange(t3, nil).Code)
	})

	t.Run("empty JWT secret cookie forgery fails closed", func(t *testing.T) {
		emptyCfg := &config.Config{JWT: config.JWTConfig{Secret: ""}}
		emptyHandler := NewAuthHandler(emptyCfg, authSvc, userSvc, nil, nil, nil, totpSvc, nil)
		emptyHandler.SetSubsiteServices(subSvc, broker)

		// Cannot mint cookie with empty secret -> 503
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/start?subsite_domain=sub-a.example.test", nil)
		require.False(t, emptyHandler.captureOAuthSubsiteOriginForProvider(c, "github", true))
		require.Equal(t, http.StatusServiceUnavailable, w.Code)

		// Forged cookie signed with empty HMAC key MUST be rejected
		payload := "1:sub-a.example.test"
		mac := hmac.New(sha256.New, []byte(""))
		_, _ = mac.Write([]byte(payload))
		forged := payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		_, _, ok := parseSubsiteOriginCookieValue(forged, "")
		require.False(t, ok)

		// Forged cookie on request context with empty secret yields nil tenant
		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil)
		c2.Request.AddCookie(&http.Cookie{Name: oauthSubsiteOriginCookieName, Value: encodeCookieValue(forged)})
		require.Nil(t, emptyHandler.readValidatedOAuthSubsiteOrigin(c2))
	})

	t.Run("partial 2FA MUST NOT issue subsite ticket until ALL required factors pass", func(t *testing.T) {
		tenantA := &service.SubsiteTenant{ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub-a.example.test", DomainStatus: service.SubsiteDomainStatusActive}
		dualToken, err := totpSvc.CreateLoginSessionForFactors(ctx, 88, "victim@example.test", []service.Factor{service.FactorTOTP, service.FactorPasskey}, nil)
		require.NoError(t, err)
		authHandler.attachTotpLoginSubsiteHandoff(ctx, dualToken, tenantA, "/billing", "oidc")

		code, err := totp.GenerateCode(totpSecret, time.Now())
		require.NoError(t, err)

		beforeTickets := len(ticketStore.tickets)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa",
			bytes.NewBufferString(`{"temp_token":"`+dualToken+`","totp_code":"`+code+`"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		authHandler.Login2FA(c)

		require.NotEqual(t, http.StatusOK, w.Code)
		require.NotContains(t, w.Body.String(), `"subsite_ticket"`)
		require.NotContains(t, w.Body.String(), `"access_token"`)
		require.Equal(t, beforeTickets, len(ticketStore.tickets), "partial 2FA MUST NOT mint any broker ticket")
	})
}

// 6. XSS / SVG / URL Injection Matrix
func TestRedTeamSubsite_XSS_SVG_URLInjection(t *testing.T) {
	r, repo, _, _, annRepo, _, _, _ := newRedTeamSubsiteAdminFixture()

	t.Run("brand logo_url rejects SVG, encoded SVG, HTTP, javascript, data, credentials, and SSRF", func(t *testing.T) {
		badLogoURLs := []string{
			"https://cdn.example.test/logo.svg",
			"https://cdn.example.test/logo.svgz",
			"https://cdn.example.test/logo.%73vg",
			"https://cdn.example.test/logo.svg/",
			"https://cdn.example.test/logo.svg;v=1",
			"https://cdn.example.test/logo.svg%00.png",
			"https://cdn.example.test/asset?format=svg",
			"http://cdn.example.test/logo.png",
			"javascript:alert(1)",
			"data:image/svg+xml;base64,PHN2Zz48c2NyaXB0PmFsZXJ0KDEpPC9zY3JpcHQ+PC9zdmc+",
			"https://user:pass@cdn.example.test/logo.png",
			"https://127.0.0.1/logo.png",
			"https://127.1/logo.png",
			"https://cdn.example.test/logo.png\r\nX-Header: 1",
		}
		for _, logo := range badLogoURLs {
			t.Run(fmt.Sprintf("%q", logo), func(t *testing.T) {
				payload, _ := json.Marshal(map[string]string{"logo_url": logo})
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/brand", bytes.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				r.ServeHTTP(w, req)
				require.Equal(t, http.StatusBadRequest, w.Code,
					"hostile logo_url %q MUST be rejected with 400, got %d body=%s", logo, w.Code, w.Body.String())
			})
		}
	})

	t.Run("brand contact_url rejects javascript, control chars, HTTP, and userinfo", func(t *testing.T) {
		badContactURLs := []string{
			"javascript:alert(1)",
			"vbscript:msgbox(1)",
			"http://support.example.test",
			"https://support.example.test/\r\nSet-Cookie: pwn=1",
			"https://support.example.test/\x00evil",
			"https://user:pass@support.example.test/help",
			"data:text/html,<script>alert(1)</script>",
		}
		for _, contact := range badContactURLs {
			payload, _ := json.Marshal(map[string]string{"contact_url": contact})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/brand", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusBadRequest, w.Code,
				"hostile contact_url %q MUST be rejected with 400, got %d body=%s", contact, w.Code, w.Body.String())
		}
	})

	t.Run("brand site_name and footer_text strip script tags and javascript schemes", func(t *testing.T) {
		payload, _ := json.Marshal(map[string]string{
			"site_name":   `<script>alert(1)</script>SafeBrand`,
			"footer_text": `<img src=x onerror=alert(1)>Contact javascript:alert(1)`,
		})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/brand", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.NotContains(t, strings.ToLower(repo.subsites[10].SiteName), "<script")
		require.NotContains(t, strings.ToLower(repo.subsites[10].FooterText), "<img")
		require.NotContains(t, strings.ToLower(repo.subsites[10].FooterText), "javascript:")
	})

	t.Run("subsite announcements MUST reject or strip script tags and event handlers on create and update", func(t *testing.T) {
		t.Run("create", func(t *testing.T) {
			createPayload, _ := json.Marshal(map[string]string{
				"title":   `<script>alert(1)</script>Notice`,
				"content": `<img src=x onerror=alert(1)>Body javascript:alert(1)`,
				"status":  announcement.AnnouncementStatusActive,
			})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/announcements", bytes.NewReader(createPayload))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			if w.Code == http.StatusOK {
				var env struct {
					Data subsiteAnnouncementDTO `json:"data"`
				}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
				stored := annRepo.items[env.Data.ID]
				require.NotNil(t, stored)
				require.NotContains(t, strings.ToLower(stored.Title), "<script", "STORED XSS: announcement create stored raw <script> tag! title=%q", stored.Title)
				require.NotContains(t, strings.ToLower(stored.Content), "<img", "STORED XSS: announcement create stored raw <img> tag! content=%q", stored.Content)
				require.NotContains(t, strings.ToLower(stored.Content), "javascript:", "STORED XSS: announcement create stored raw javascript: scheme! content=%q", stored.Content)
			} else {
				require.Equal(t, http.StatusBadRequest, w.Code)
			}
		})

		t.Run("update", func(t *testing.T) {
			updatePayload, _ := json.Marshal(map[string]string{
				"title":   `<script>alert(2)</script>Updated`,
				"content": `<svg onload=alert(2)>Updated Body`,
			})
			w2 := httptest.NewRecorder()
			req2 := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/announcements/901", bytes.NewReader(updatePayload))
			req2.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w2, req2)
			if w2.Code == http.StatusOK {
				stored := annRepo.items[901]
				require.NotContains(t, strings.ToLower(stored.Title), "<script", "STORED XSS: announcement update stored raw <script> tag! title=%q", stored.Title)
				require.NotContains(t, strings.ToLower(stored.Content), "<svg", "STORED XSS: announcement update stored raw <svg> tag! content=%q", stored.Content)
			} else {
				require.Equal(t, http.StatusBadRequest, w2.Code)
			}
		})
	})
}

// 7. P1-3 & P2-6: TransferCommissionToBalance strict JSON + Pending/2FA handoff temp refresh token revocation
func TestRedTeamSubsite_P1_3_And_P2_6_Regressions(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("P1_3_transfer_commission_rejects_malformed_json_and_non_positive_amount", func(t *testing.T) {
		r, repo, _, _, _, _, _, _ := newRedTeamSubsiteAdminFixture()
		repo.wallets[10] = &service.SubsiteWallet{SubsiteID: 10, AvailableCommission: 25.0}

		// Malformed JSON MUST return 400 (not silently fall back to transferring full balance!)
		wBad := httptest.NewRecorder()
		reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/commission/transfer-to-balance", bytes.NewBufferString(`{not-valid-json`))
		reqBad.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(wBad, reqBad)
		require.Equal(t, http.StatusBadRequest, wBad.Code, "malformed JSON MUST return 400")
		require.Equal(t, 25.0, repo.wallets[10].AvailableCommission, "wallet must not be mutated on malformed JSON")

		// Non-positive amount MUST return 400
		for _, body := range []string{`{"amount":0}`, `{"amount":-10}`} {
			wNeg := httptest.NewRecorder()
			reqNeg := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/commission/transfer-to-balance", bytes.NewBufferString(body))
			reqNeg.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(wNeg, reqNeg)
			require.Equal(t, http.StatusBadRequest, wNeg.Code, "body %s MUST return 400", body)
			require.Equal(t, 25.0, repo.wallets[10].AvailableCommission)
		}

		// Empty body (io.EOF) transfers full available commission cleanly
		wEmpty := httptest.NewRecorder()
		reqEmpty := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/commission/transfer-to-balance", nil)
		r.ServeHTTP(wEmpty, reqEmpty)
		require.Equal(t, http.StatusOK, wEmpty.Code)
		require.InDelta(t, 0.0, repo.wallets[10].AvailableCommission, 1e-9)
	})

	t.Run("P2_6_pending_and_2fa_handoff_revoke_temp_refresh_token", func(t *testing.T) {
		repo := &rtSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubA"},
			},
			domains: map[int64]*service.SubsiteDomain{
				1: {ID: 1, SubsiteID: 1, Domain: "sub-a.example.test", Status: service.SubsiteDomainStatusActive},
			},
		}
		cfg := &config.Config{JWT: config.JWTConfig{Secret: "broker-p26-secret-1234567890", ExpireHour: 1}}
		subSvc := service.NewSubsiteService(repo, cfg, nil, nil, &rtTLSRateLimiter{allowed: true}, nil)
		ticketStore := &stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}
		broker := service.NewSubsiteOAuthBrokerService(ticketStore, subSvc)
		rtCache := &rtRefreshTokenCache{}
		authSvc := service.NewAuthService(nil, &rtUserRepo{}, nil, rtCache, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
		authHandler := NewAuthHandler(cfg, authSvc, nil, nil, nil, nil, nil, nil)
		authHandler.SetSubsiteServices(subSvc, broker)

		// Case A: 2FA handoff (populateAuthResponseSubsiteHandoff) revokes newly minted main-site refresh token
		subID := int64(1)
		resp := &AuthResponse{
			AccessToken:  "access-temp-2fa",
			RefreshToken: "rt_temp_2fa_refresh_token_abc",
		}
		require.NoError(t, authHandler.populateAuthResponseSubsiteHandoff(
			context.Background(),
			&service.User{ID: 88, SubsiteID: &subID},
			&service.SubsiteOAuthHandoffSession{SubsiteID: 1, Domain: "sub-a.example.test", RedirectTo: "/keys", Provider: "github"},
			resp,
		))
		require.NotEmpty(t, resp.SubsiteTicket)
		require.Empty(t, resp.AccessToken, "2FA handoff MUST clear platform access_token")
		require.Empty(t, resp.RefreshToken, "2FA handoff MUST clear platform refresh_token")
		require.Len(t, rtCache.deletedTokenHashes, 1, "2FA handoff MUST revoke main-site temp refresh token")

		// Case B: Pending OAuth handoff (writeOAuthTokenPairWithSubsiteHandoff) revokes newly minted main-site refresh token
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
		authHandler.writeOAuthTokenPairWithSubsiteHandoff(
			c,
			&service.PendingAuthSession{
				RedirectTo: "/keys",
				LocalFlowState: map[string]any{
					oauthSubsiteIDStateKey:     "1",
					oauthSubsiteDomainStateKey: "sub-a.example.test",
				},
			},
			&service.User{ID: 88, SubsiteID: &subID},
			"github",
			&service.TokenPair{
				AccessToken:  "access-temp-pending",
				RefreshToken: "rt_temp_pending_refresh_token_xyz",
				ExpiresIn:    3600,
			},
		)
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"subsite_ticket"`)
		require.Len(t, rtCache.deletedTokenHashes, 2, "pending OAuth handoff MUST revoke main-site temp refresh token")
	})
}
