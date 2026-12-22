package service

import (
	"context"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

var (
	ErrProxyNotFound = infraerrors.NotFound("PROXY_NOT_FOUND", "proxy not found")
	ErrProxyInUse    = infraerrors.Conflict("PROXY_IN_USE", "proxy is in use by accounts")
)

type ProxyRepository interface {
	Create(ctx context.Context, proxy *Proxy) error
	GetByID(ctx context.Context, id int64) (*Proxy, error)
	ListByIDs(ctx context.Context, ids []int64) ([]Proxy, error)
	Update(ctx context.Context, proxy *Proxy) error
	Delete(ctx context.Context, id int64) error

	List(ctx context.Context, params pagination.PaginationParams) ([]Proxy, *pagination.PaginationResult, error)
	ListWithFilters(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]Proxy, *pagination.PaginationResult, error)
	ListWithFiltersAndAccountCount(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]ProxyWithAccountCount, *pagination.PaginationResult, error)
	ListActive(ctx context.Context) ([]Proxy, error)
	ListActiveWithAccountCount(ctx context.Context) ([]ProxyWithAccountCount, error)

	ExistsByHostPortAuth(ctx context.Context, host string, port int, username, password string) (bool, error)
	CountAccountsByProxyID(ctx context.Context, proxyID int64) (int64, error)
	ListAccountSummariesByProxyID(ctx context.Context, proxyID int64) ([]ProxyAccountSummary, error)

	SweepExpiredProxies(ctx context.Context, now time.Time) (changed int64, err error)
	ListAllForFallback(ctx context.Context) ([]Proxy, error)
	CountExpired(ctx context.Context) (int64, error)
	CountExpiringSoon(ctx context.Context, now time.Time) (int64, error)
}

// SubsiteProxyRepository provides strictly tenant-scoped proxy persistence for
// subsite self-operated static proxy pools. Every query filters by subsite_id.
type SubsiteProxyRepository interface {
	CreateForSubsite(ctx context.Context, subsiteID int64, proxy *Proxy) error
	GetByIDForSubsite(ctx context.Context, subsiteID, id int64) (*Proxy, error)
	UpdateForSubsite(ctx context.Context, subsiteID int64, proxy *Proxy) error
	DeleteForSubsite(ctx context.Context, subsiteID, id int64) error
	ListBySubsiteWithFiltersAndAccountCount(ctx context.Context, subsiteID int64, params pagination.PaginationParams, protocol, status, search string) ([]ProxyWithAccountCount, *pagination.PaginationResult, error)
	ListActiveBySubsite(ctx context.Context, subsiteID int64) ([]Proxy, error)
	ListActiveBySubsiteWithAccountCount(ctx context.Context, subsiteID int64) ([]ProxyWithAccountCount, error)
	CountBySubsite(ctx context.Context, subsiteID int64) (int64, error)
	CountAccountsByProxyIDForSubsite(ctx context.Context, subsiteID, proxyID int64) (int64, error)
}

// SubsiteProxyTxRunner serializes subsite proxy pool quota, delete, and
// account proxy-binding writes inside a single DB transaction under a
// per-subsite advisory lock so concurrent requests cannot race on the
// 20-proxy cap or soft-delete a proxy being bound to an account.
type SubsiteProxyTxRunner interface {
	WithSubsiteProxyTx(ctx context.Context, subsiteID int64, fn func(txCtx context.Context) error) error
}

// CreateProxyRequest 创建代理请求
type CreateProxyRequest struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// UpdateProxyRequest 更新代理请求
type UpdateProxyRequest struct {
	Name     *string `json:"name"`
	Protocol *string `json:"protocol"`
	Host     *string `json:"host"`
	Port     *int    `json:"port"`
	Username *string `json:"username"`
	Password *string `json:"password"`
	Status   *string `json:"status"`
}
