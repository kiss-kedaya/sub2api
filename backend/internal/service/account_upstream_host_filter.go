package service

import (
	"context"
	"net"
	"net/url"
	"sort"
	"strings"
)

// AccountListUpstreamHostDefaultFilter selects accounts that have no custom
// upstream base URL (for example OAuth/Bedrock accounts or unset API-key URLs).
const AccountListUpstreamHostDefaultFilter = "__default__"

// AccountUpstreamHostSummary describes one canonical upstream host bucket for
// the admin accounts upstream-grouping quick-locate selector. It exposes only
// the canonical host key (never raw URLs with userinfo/query or credentials)
// and aggregate account count.
type AccountUpstreamHostSummary struct {
	Key          string `json:"key"`
	Host         string `json:"host"`
	IsDefault    bool   `json:"is_default"`
	AccountCount int64  `json:"account_count"`
}

// AccountUpstreamHostsRepository is a read-only repository capability for
// aggregating distinct canonical upstream host buckets across matching accounts
// without loading full account rows or decrypting credentials.
type AccountUpstreamHostsRepository interface {
	ListUpstreamHostsWithFilters(ctx context.Context, platform, accountType, status, search string, groupID int64, privacyMode string) ([]AccountUpstreamHostSummary, error)
}

// BuildAccountUpstreamHostSummaries normalizes raw count keys into sorted
// canonical upstream host summaries: custom upstreams first (account_count desc,
// host asc), followed by the __default__ bucket last.
func BuildAccountUpstreamHostSummaries(counts map[string]int64) []AccountUpstreamHostSummary {
	if len(counts) == 0 {
		return []AccountUpstreamHostSummary{}
	}
	merged := make(map[string]int64, len(counts))
	for rawKey, count := range counts {
		if count <= 0 {
			continue
		}
		trimmed := strings.TrimSpace(rawKey)
		if trimmed == "" || strings.EqualFold(trimmed, AccountListUpstreamHostDefaultFilter) {
			merged[AccountListUpstreamHostDefaultFilter] += count
			continue
		}
		canonical := NormalizeAccountUpstreamHostDisplay(trimmed)
		if canonical == "" {
			merged[AccountListUpstreamHostDefaultFilter] += count
			continue
		}
		merged[canonical] += count
	}
	items := make([]AccountUpstreamHostSummary, 0, len(merged))
	for key, count := range merged {
		if key == AccountListUpstreamHostDefaultFilter {
			items = append(items, AccountUpstreamHostSummary{
				Key:          AccountListUpstreamHostDefaultFilter,
				Host:         "",
				IsDefault:    true,
				AccountCount: count,
			})
			continue
		}
		items = append(items, AccountUpstreamHostSummary{
			Key:          key,
			Host:         key,
			IsDefault:    false,
			AccountCount: count,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDefault != items[j].IsDefault {
			return !items[i].IsDefault
		}
		if items[i].AccountCount != items[j].AccountCount {
			return items[i].AccountCount > items[j].AccountCount
		}
		return items[i].Host < items[j].Host
	})
	return items
}

type accountListUpstreamHostContextKey struct{}
type accountListHasUpstreamBalanceContextKey struct{}

// NormalizeAccountUpstreamHostFilter canonicalizes an admin account-list
// upstream_host filter into a lowercase host (with non-default port if any),
// AccountListUpstreamHostDefaultFilter, or empty string when blank/invalid.
func NormalizeAccountUpstreamHostFilter(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 255 {
		return ""
	}
	if strings.EqualFold(trimmed, AccountListUpstreamHostDefaultFilter) {
		return AccountListUpstreamHostDefaultFilter
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return ""
	}

	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Hostname() == "" {
			return ""
		}
		scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
		if scheme != "http" && scheme != "https" {
			return ""
		}
		return formatCanonicalUpstreamHost(parsed.Hostname(), parsed.Port(), scheme)
	}

	// Accept bare host or host:port (strip any trailing slash/dot).
	if strings.ContainsAny(trimmed, "/?#\\@") {
		return ""
	}
	parsed, err := url.Parse("https://" + trimmed)
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	return formatCanonicalUpstreamHost(parsed.Hostname(), parsed.Port(), "")
}

// NormalizeAccountUpstreamHostDisplay canonicalizes a raw upstream URL/host into a safe
// lowercase host[:port] suitable for admin/subsite-self-operated display. It strips
// scheme, userinfo, path, query, fragment, and default ports, and never returns the
// sentinel AccountListUpstreamHostDefaultFilter.
func NormalizeAccountUpstreamHostDisplay(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, AccountListUpstreamHostDefaultFilter) {
		return ""
	}
	normalized := NormalizeAccountUpstreamHostFilter(trimmed)
	if normalized == "" || normalized == AccountListUpstreamHostDefaultFilter {
		return ""
	}
	return normalized
}

// ExtractAccountUpstreamHostDisplay returns the canonicalized upstream host for display
// from an Account's non-sensitive URL fields (preferring the compact UpstreamHost projection
// when already computed).
func ExtractAccountUpstreamHostDisplay(acc *Account) string {
	if acc == nil {
		return ""
	}
	if host := NormalizeAccountUpstreamHostDisplay(acc.UpstreamHost); host != "" {
		return host
	}
	if acc.Credentials != nil {
		if raw, ok := acc.Credentials["base_url"].(string); ok {
			if host := NormalizeAccountUpstreamHostDisplay(raw); host != "" {
				return host
			}
		}
		if rawMap, ok := acc.Credentials["api_base_urls"].(map[string]any); ok {
			for _, key := range []string{"chat_completions", "responses"} {
				if raw, ok := rawMap[key].(string); ok {
					if host := NormalizeAccountUpstreamHostDisplay(raw); host != "" {
						return host
					}
				}
			}
		}
		if rawMap, ok := acc.Credentials["api_base_urls"].(map[string]string); ok {
			for _, key := range []string{"chat_completions", "responses"} {
				if host := NormalizeAccountUpstreamHostDisplay(rawMap[key]); host != "" {
					return host
				}
			}
		}
	}
	if acc.Extra != nil {
		if raw, ok := acc.Extra["upstream_billing_site"].(string); ok {
			if host := NormalizeAccountUpstreamHostDisplay(raw); host != "" {
				return host
			}
		}
	}
	return ""
}

func formatCanonicalUpstreamHost(hostname, port, scheme string) string {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(hostname)), ".")
	if host == "" {
		return ""
	}
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

// WithAccountListUpstreamHost attaches a normalized upstream_host filter to ctx
// for account list, rate-polling, and filtered bulk-update queries.
func WithAccountListUpstreamHost(ctx context.Context, host string) context.Context {
	normalized := NormalizeAccountUpstreamHostFilter(host)
	if normalized == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, accountListUpstreamHostContextKey{}, normalized)
}

// AccountListUpstreamHostFromContext returns the normalized upstream_host
// filter attached to ctx, or empty string if none is set.
func AccountListUpstreamHostFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	host, _ := ctx.Value(accountListUpstreamHostContextKey{}).(string)
	return host
}

// WithoutAccountListUpstreamHost clears any upstream_host filter from ctx so
// upstream-host catalog queries list all sibling upstreams within the remaining
// active filters.
func WithoutAccountListUpstreamHost(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	if AccountListUpstreamHostFromContext(ctx) == "" {
		return ctx
	}
	return context.WithValue(ctx, accountListUpstreamHostContextKey{}, "")
}

// WithAccountListHasUpstreamBalance attaches a filter restricting account-list,
// rate-polling, and filtered bulk-update queries to API-key accounts that have a
// valid numeric upstream balance snapshot.
func WithAccountListHasUpstreamBalance(ctx context.Context, hasBalance bool) context.Context {
	if !hasBalance {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, accountListHasUpstreamBalanceContextKey{}, true)
}

// AccountListHasUpstreamBalanceFromContext reports whether ctx restricts account
// list queries to accounts with a numeric upstream balance.
func AccountListHasUpstreamBalanceFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	hasBalance, _ := ctx.Value(accountListHasUpstreamBalanceContextKey{}).(bool)
	return hasBalance
}
