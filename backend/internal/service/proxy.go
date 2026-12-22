package service

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	FallbackModeNone   = "none"
	FallbackModeProxy  = "proxy"
	FallbackModeDirect = "direct"
)

type Proxy struct {
	ID             int64
	Name           string
	Protocol       string
	Host           string
	Port           int
	Username       string
	Password       string
	Status         string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	ExpiresAt      *time.Time
	FallbackMode   string
	BackupProxyID  *int64
	ExpiryWarnDays int
	SubsiteID      *int64
}

// ProxySubsiteIDEqual reports whether two optional subsite tenant IDs match
// (both nil for main-site, or both non-nil with identical value).
func ProxySubsiteIDEqual(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// ProxyOriginChanged reports whether a proxy's connection origin (protocol, host, or port)
// changed between updates. Used for Credential-Origin Binding so stored passwords are
// never replayed to a different proxy target.
func ProxyOriginChanged(oldProtocol, oldHost string, oldPort int, newProtocol, newHost string, newPort int) bool {
	return !strings.EqualFold(strings.TrimSpace(oldProtocol), strings.TrimSpace(newProtocol)) ||
		!strings.EqualFold(strings.TrimSpace(oldHost), strings.TrimSpace(newHost)) ||
		oldPort != newPort
}

// ResolveAccountProxyURL resolves the outbound proxy URL for an account.
// If account has no ProxyID, returns ("", nil).
// If account.ProxyID is non-nil, it prefers eager-loaded account.Proxy (checking
// tenant parity), otherwise looks up via SubsiteProxyRepository.GetByIDForSubsite
// for subsite accounts or ProxyRepository.GetByID for main-site accounts.
// It fails closed (returns an error, NEVER silently degrading to direct IP) when
// lookup fails or the resolved proxy does not match the account's tenant.
func ResolveAccountProxyURL(ctx context.Context, account *Account, proxyRepo ProxyRepository) (string, error) {
	proxy, err := resolveAccountProxy(ctx, account, proxyRepo)
	if err != nil || proxy == nil {
		return "", err
	}
	if account.Proxy == nil {
		account.Proxy = proxy
	}
	return proxy.URL(), nil
}

// ResolveAccountProxyURLReadOnly resolves the outbound proxy URL for an account
// with the same fail-closed and tenant-isolation semantics as ResolveAccountProxyURL,
// without mutating account.Proxy. Safe to call concurrently on shared *Account pointers.
func ResolveAccountProxyURLReadOnly(ctx context.Context, account *Account, proxyRepo ProxyRepository) (string, error) {
	proxy, err := resolveAccountProxy(ctx, account, proxyRepo)
	if err != nil || proxy == nil {
		return "", err
	}
	return proxy.URL(), nil
}

func resolveAccountProxy(ctx context.Context, account *Account, proxyRepo ProxyRepository) (*Proxy, error) {
	if account == nil || account.ProxyID == nil {
		return nil, nil
	}
	if account.Proxy != nil {
		if !ProxySubsiteIDEqual(account.SubsiteID, account.Proxy.SubsiteID) {
			return nil, ErrProxyNotFound
		}
		return account.Proxy, nil
	}
	if proxyRepo == nil {
		return nil, ErrProxyNotFound
	}
	var (
		proxy *Proxy
		err   error
	)
	if account.SubsiteID != nil {
		sr, ok := proxyRepo.(SubsiteProxyRepository)
		if !ok || sr == nil {
			return nil, ErrProxyNotFound
		}
		proxy, err = sr.GetByIDForSubsite(ctx, *account.SubsiteID, *account.ProxyID)
	} else {
		proxy, err = proxyRepo.GetByID(ctx, *account.ProxyID)
	}
	if err != nil {
		return nil, err
	}
	if proxy == nil || !ProxySubsiteIDEqual(account.SubsiteID, proxy.SubsiteID) {
		return nil, ErrProxyNotFound
	}
	return proxy, nil
}

func (p *Proxy) IsActive() bool {
	return p.Status == StatusActive
}

// IsExpired 报告代理是否已过期（基于 expires_at，与 status 无关）。
func (p *Proxy) IsExpired(now time.Time) bool {
	return p.ExpiresAt != nil && !p.ExpiresAt.After(now)
}

func (p *Proxy) URL() string {
	u := &url.URL{
		Scheme: p.Protocol,
		Host:   net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
	}
	if p.Username != "" && p.Password != "" {
		u.User = url.UserPassword(p.Username, p.Password)
	}
	return u.String()
}

type ProxyWithAccountCount struct {
	Proxy
	AccountCount   int64
	LatencyMs      *int64
	LatencyStatus  string
	LatencyMessage string
	IPAddress      string
	Country        string
	CountryCode    string
	Region         string
	City           string
	QualityStatus  string
	QualityScore   *int
	QualityGrade   string
	QualitySummary string
	QualityChecked *int64
	LatencyChecked *time.Time
}

type ProxyAccountSummary struct {
	ID       int64
	Name     string
	Platform string
	Type     string
	Status   string
	Notes    *string
}
