package service

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"strconv"
	"strings"
)

var extraOfficialUpstreamHostSuffixes = []string{
	"moonshot.ai",
	"volces.com",
	"aliyuncs.com",
	"minimaxi.com",
	"minimax.io",
	"minimax.chat",
}

// isOfficialUpstreamHost reports whether host (bare host or host:port) targets
// a first-party official model API where separate API keys represent separate
// accounts/orgs and must never be collapsed by hostname alone.
func isOfficialUpstreamHost(rawHost string) bool {
	trimmed := strings.TrimSpace(strings.ToLower(rawHost))
	if trimmed == "" {
		return false
	}
	hostname := trimmed
	if strings.HasPrefix(hostname, "[") {
		if idx := strings.Index(hostname, "]"); idx > 1 {
			hostname = hostname[1:idx]
		}
	} else if h, _, err := net.SplitHostPort(hostname); err == nil {
		hostname = h
	}
	hostname = strings.TrimSuffix(hostname, ".")
	if hostname == "" {
		return false
	}
	for _, domain := range upstreamBillingProbeOfficialAPIDomains {
		if hostname == domain || strings.HasSuffix(hostname, "."+domain) {
			return true
		}
	}
	for _, domain := range extraOfficialUpstreamHostSuffixes {
		if hostname == domain || strings.HasSuffix(hostname, "."+domain) {
			return true
		}
	}
	return false
}

// upstreamCanonicalHostFromSite extracts a canonical lowercase host[:port] from
// either a full URL (https://relay.example.com/claude/v1) or a bare host/site
// string (relay.example.com/v1 or relay.example.com:8443).
func upstreamCanonicalHostFromSite(rawSite string) string {
	trimmed := strings.TrimSpace(rawSite)
	if trimmed == "" {
		return ""
	}
	if host := NormalizeAccountUpstreamHostDisplay(trimmed); host != "" {
		return host
	}
	if !strings.Contains(trimmed, "://") && !strings.ContainsAny(trimmed, " \t\r\n\\@") {
		if host := NormalizeAccountUpstreamHostDisplay("https://" + trimmed); host != "" {
			return host
		}
	}
	return ""
}

// upstreamAlertIdentity identifies the upstream wallet or relay site an account
// belongs to for alert deduplication (#1365). Key is tenant-scoped and non-sensitive.
// Empty Key means the account cannot be collapsed at the upstream level (e.g.
// official first-party APIs or accounts without a custom upstream host).
type upstreamAlertIdentity struct {
	Key         string
	DisplayHost string
	Scope       string // "user_wallet", "wallet_group", "site"
	UserID      int64
}

func extractAccountUpstreamBillingUserID(account *Account, snapshot *UpstreamBillingProbeSnapshot) int64 {
	if account != nil && account.Extra != nil {
		if uid := parsePositiveUpstreamUserID(account.Extra[UpstreamBillingUserIDExtraKey]); uid > 0 {
			return uid
		}
	}
	if snapshot != nil && snapshot.Balance != nil && snapshot.Balance.Data != nil {
		if uid := parsePositiveUpstreamUserID(snapshot.Balance.Data[UpstreamBillingUserIDExtraKey]); uid > 0 {
			return uid
		}
	}
	if account != nil && account.Extra != nil {
		if snap := decodeUpstreamBillingProbeSnapshot(account.Extra); snap != nil && snap.Balance != nil && snap.Balance.Data != nil {
			if uid := parsePositiveUpstreamUserID(snap.Balance.Data[UpstreamBillingUserIDExtraKey]); uid > 0 {
				return uid
			}
		}
	}
	return 0
}

func extractAccountWalletGroupKey(account *Account, snapshot *UpstreamBillingProbeSnapshot) string {
	if snapshot != nil && snapshot.Balance != nil && snapshot.Balance.Data != nil {
		if key, ok := snapshot.Balance.Data["wallet_group_key"].(string); ok && strings.TrimSpace(key) != "" {
			return strings.TrimSpace(key)
		}
	}
	if account != nil && account.Extra != nil {
		if snap := decodeUpstreamBillingProbeSnapshot(account.Extra); snap != nil && snap.Balance != nil && snap.Balance.Data != nil {
			if key, ok := snap.Balance.Data["wallet_group_key"].(string); ok && strings.TrimSpace(key) != "" {
				return strings.TrimSpace(key)
			}
		}
	}
	return ""
}

func hashUpstreamAlertIdentityKey(prefix, raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return prefix + ":" + hex.EncodeToString(sum[:16])
}

// resolveUpstreamAlertIdentity computes a tenant-isolated upstream deduplication
// identity for an account:
//  1. Proven host + positive upstream_billing_user_id -> distinct user wallets stay separate.
//  2. Proven user-scoped wallet_group_key ("u1:...") -> shared user wallet.
//  3. Custom (non-official) upstream canonical host[:port] -> collapses multiple API keys
//     pointing to the same relay (across /v1, /claude, /openai/v1, etc.).
//  4. Official multi-tenant APIs (api.openai.com, api.anthropic.com, etc.) or empty hosts
//     return Key="" so independent accounts keep per-account notifications.
func resolveUpstreamAlertIdentity(account *Account, snapshot *UpstreamBillingProbeSnapshot) upstreamAlertIdentity {
	if account == nil {
		return upstreamAlertIdentity{}
	}
	tenant := upstreamProbeSubsiteScope(account)
	displayHost := ExtractAccountUpstreamHostDisplay(account)
	if displayHost == "" {
		displayHost = upstreamCanonicalHostFromSite(upstreamProbeResolvedBaseURL(account))
	}
	userID := extractAccountUpstreamBillingUserID(account, snapshot)
	if userID > 0 && displayHost != "" {
		return upstreamAlertIdentity{
			Key:         hashUpstreamAlertIdentityKey("u1", tenant+"|u1|"+displayHost+"|"+strconv.FormatInt(userID, 10)),
			DisplayHost: displayHost,
			Scope:       "user_wallet",
			UserID:      userID,
		}
	}
	walletGroupKey := extractAccountWalletGroupKey(account, snapshot)
	if strings.HasPrefix(walletGroupKey, "u1:") {
		return upstreamAlertIdentity{
			Key:         hashUpstreamAlertIdentityKey("w1", tenant+"|w1|"+walletGroupKey),
			DisplayHost: displayHost,
			Scope:       "wallet_group",
			UserID:      userID,
		}
	}
	if displayHost != "" && !isOfficialUpstreamHost(displayHost) {
		return upstreamAlertIdentity{
			Key:         hashUpstreamAlertIdentityKey("h1", tenant+"|h1|"+displayHost),
			DisplayHost: displayHost,
			Scope:       "site",
		}
	}
	return upstreamAlertIdentity{DisplayHost: displayHost}
}

// resolveUpstreamAlertIdentityFromSnapshot computes the main-site upstream alert
// identity for an UpstreamMonitor probe snapshot.
func resolveUpstreamAlertIdentityFromSnapshot(snapshot UpstreamProbeSnapshot) upstreamAlertIdentity {
	const tenant = "main"
	displayHost := upstreamCanonicalHostFromSite(snapshot.UpstreamSite)
	if snapshot.WalletUserID > 0 && displayHost != "" {
		return upstreamAlertIdentity{
			Key:         hashUpstreamAlertIdentityKey("u1", tenant+"|u1|"+displayHost+"|"+strconv.FormatInt(snapshot.WalletUserID, 10)),
			DisplayHost: displayHost,
			Scope:       "user_wallet",
			UserID:      snapshot.WalletUserID,
		}
	}
	if wgk := strings.TrimSpace(snapshot.WalletGroupKey); strings.HasPrefix(wgk, "u1:") {
		return upstreamAlertIdentity{
			Key:         hashUpstreamAlertIdentityKey("w1", tenant+"|w1|"+wgk),
			DisplayHost: displayHost,
			Scope:       "wallet_group",
			UserID:      snapshot.WalletUserID,
		}
	}
	if displayHost != "" && !isOfficialUpstreamHost(displayHost) {
		return upstreamAlertIdentity{
			Key:         hashUpstreamAlertIdentityKey("h1", tenant+"|h1|"+displayHost),
			DisplayHost: displayHost,
			Scope:       "site",
		}
	}
	return upstreamAlertIdentity{DisplayHost: displayHost}
}
