package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// SubsiteOAuthTicketTTL is the short lifetime of a cross-domain single-use
	// subsite OAuth handoff ticket (30s, consumed atomically via Redis GETDEL).
	SubsiteOAuthTicketTTL       = 30 * time.Second
	subsiteOAuthTicketMaxLength = 256
)

// SubsiteOAuthTicket is the payload bound to a single-use opaque exchange ticket.
type SubsiteOAuthTicket struct {
	UserID     int64     `json:"user_id"`
	SubsiteID  int64     `json:"subsite_id"`
	Domain     string    `json:"domain"`
	RedirectTo string    `json:"redirect_to,omitempty"`
	Provider   string    `json:"provider,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// SubsiteOAuthTicketStore abstracts Redis storage for 30s single-use subsite
// OAuth tickets so internal/service stays decoupled from go-redis.
type SubsiteOAuthTicketStore interface {
	StoreSubsiteOAuthTicket(ctx context.Context, ticketHash string, ticket *SubsiteOAuthTicket, ttl time.Duration) error
	ConsumeSubsiteOAuthTicket(ctx context.Context, ticketHash string) (*SubsiteOAuthTicket, error)
}

// SubsiteOAuthBrokerService mints and atomically consumes short-lived single-use
// opaque tickets bridging OAuth completion on the main broker domain back to an
// active subsite custom domain.
type SubsiteOAuthBrokerService struct {
	store          SubsiteOAuthTicketStore
	subsiteService *SubsiteService
}

func NewSubsiteOAuthBrokerService(store SubsiteOAuthTicketStore, subsiteService *SubsiteService) *SubsiteOAuthBrokerService {
	return &SubsiteOAuthBrokerService{
		store:          store,
		subsiteService: subsiteService,
	}
}

// Available reports whether Redis-backed ticket minting/exchange is ready.
func (s *SubsiteOAuthBrokerService) Available() bool {
	return s != nil && s.store != nil && s.subsiteService != nil
}

// IssueTicket generates a 30s single-use opaque ticket strictly bound to userID,
// an active subsite, and one of its active domains.
func (s *SubsiteOAuthBrokerService) IssueTicket(
	ctx context.Context,
	userID int64,
	subsiteID int64,
	domain string,
	redirectTo string,
	provider string,
) (string, error) {
	if !s.Available() {
		return "", ErrSubsiteOAuthUnavailable
	}
	if userID <= 0 || subsiteID <= 0 {
		return "", ErrSubsiteOAuthTicketInvalid
	}
	tenant, err := s.subsiteService.ResolveActiveTenantByDomain(ctx, domain)
	if err != nil || tenant == nil || tenant.ID != subsiteID {
		return "", ErrSubsiteDomainInvalid
	}

	rawBytes := make([]byte, 32)
	if _, err := rand.Read(rawBytes); err != nil {
		return "", fmt.Errorf("generate subsite oauth ticket: %w", err)
	}
	opaque := hex.EncodeToString(rawBytes)

	ticket := &SubsiteOAuthTicket{
		UserID:     userID,
		SubsiteID:  tenant.ID,
		Domain:     tenant.Domain,
		RedirectTo: sanitizeSubsiteTicketRedirect(redirectTo),
		Provider:   strings.TrimSpace(provider),
		CreatedAt:  time.Now().UTC(),
	}
	if err := s.store.StoreSubsiteOAuthTicket(ctx, hashSubsiteOAuthTicket(opaque), ticket, SubsiteOAuthTicketTTL); err != nil {
		return "", fmt.Errorf("store subsite oauth ticket: %w", err)
	}
	return opaque, nil
}

// ConsumeTicket atomically consumes (GETDEL) the opaque ticket and enforces that:
//  1. the ticket existed and was not already consumed/expired;
//  2. expectedDomain matches the ticket's bound domain;
//  3. the target subsite and domain are still active.
//
// Any domain mismatch still leaves the ticket consumed (fail-closed, anti-replay).
func (s *SubsiteOAuthBrokerService) ConsumeTicket(ctx context.Context, opaqueTicket, expectedDomain string) (*SubsiteOAuthTicket, error) {
	if !s.Available() {
		return nil, ErrSubsiteOAuthUnavailable
	}
	opaqueTicket = strings.TrimSpace(opaqueTicket)
	if opaqueTicket == "" || len(opaqueTicket) > subsiteOAuthTicketMaxLength {
		return nil, ErrSubsiteOAuthTicketInvalid
	}
	normalizedExpected, err := NormalizeSubsiteDomain(expectedDomain)
	if err != nil {
		return nil, ErrSubsiteOAuthTicketInvalid
	}

	ticket, err := s.store.ConsumeSubsiteOAuthTicket(ctx, hashSubsiteOAuthTicket(opaqueTicket))
	if err != nil {
		if errors.Is(err, ErrSubsiteOAuthTicketInvalid) {
			return nil, ErrSubsiteOAuthTicketInvalid
		}
		return nil, ErrSubsiteOAuthUnavailable
	}
	if ticket == nil || ticket.UserID <= 0 || ticket.SubsiteID <= 0 {
		return nil, ErrSubsiteOAuthTicketInvalid
	}
	if !strings.EqualFold(strings.TrimSpace(ticket.Domain), normalizedExpected) {
		return nil, ErrSubsiteOAuthTicketInvalid
	}

	tenant, err := s.subsiteService.ResolveActiveTenantByDomain(ctx, normalizedExpected)
	if err != nil || tenant == nil || tenant.ID != ticket.SubsiteID {
		return nil, ErrSubsiteOAuthTicketInvalid
	}
	ticket.RedirectTo = sanitizeSubsiteTicketRedirect(ticket.RedirectTo)
	return ticket, nil
}

func hashSubsiteOAuthTicket(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func sanitizeSubsiteTicketRedirect(raw string) string {
	if hasUnsafeSubsiteChars(raw) {
		return "/dashboard"
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 {
		return "/dashboard"
	}
	if !strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "//") || strings.Contains(trimmed, "://") {
		return "/dashboard"
	}
	return trimmed
}
