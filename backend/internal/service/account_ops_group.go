package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const (
	accountOpsProviderExtraKey    = "upstream_billing_provider"
	UpstreamBillingSiteExtraKey   = "upstream_billing_site"
	UpstreamBillingUserIDExtraKey = "upstream_billing_user_id"
)

// AccountOpsGroup is a persisted, manually managed account group.
type AccountOpsGroup struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Provider   string  `json:"provider,omitempty"`
	Site       string  `json:"site,omitempty"`
	AccountIDs []int64 `json:"account_ids,omitempty"`
}

type AccountOpsGroupAssignment struct {
	ID          string
	Name        string
	DefaultName string
	Provider    string
	Site        string
	Mode        string
}

type AccountOpsGroupView struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	DefaultName string  `json:"default_name"`
	Provider    string  `json:"provider"`
	Site        string  `json:"site"`
	Mode        string  `json:"mode"`
	AccountIDs  []int64 `json:"account_ids"`
}

// accountOpsGroupAssignment resolves only persisted membership. Automatic
// discovery is kept in legacyAccountOpsGroupAssignment for one-time bootstrap.
func accountOpsGroupAssignment(a *Account, c AccountOpsConfig) AccountOpsGroupAssignment {
	if a == nil {
		return AccountOpsGroupAssignment{}
	}
	for _, group := range c.Groups {
		for _, id := range group.AccountIDs {
			if id == a.ID {
				name := strings.TrimSpace(group.Name)
				if name == "" {
					name = a.Name
				}
				provider, site, _ := accountOpsUpstreamIdentity(a)
				if group.Provider != "" {
					provider = group.Provider
				}
				if group.Site != "" {
					site = canonicalAccountOpsSite(group.Site)
				}
				return AccountOpsGroupAssignment{ID: group.ID, Name: name, DefaultName: name, Provider: provider, Site: site, Mode: "manual"}
			}
		}
	}
	provider, site, _ := accountOpsUpstreamIdentity(a)
	id := "account:" + strconv.FormatInt(a.ID, 10)
	return AccountOpsGroupAssignment{ID: id, Name: a.Name, DefaultName: a.Name, Provider: provider, Site: site, Mode: "account"}
}

// legacyAccountOpsGroupAssignment reproduces the former automatic grouping
// rules. It is used only to materialize the existing configuration into manual
// groups during the migration.
func legacyAccountOpsGroupAssignment(a *Account, c AccountOpsConfig) AccountOpsGroupAssignment {
	if a == nil {
		return AccountOpsGroupAssignment{}
	}
	for _, group := range c.Groups {
		for _, id := range group.AccountIDs {
			if id == a.ID {
				name := strings.TrimSpace(group.Name)
				if name == "" {
					name = a.Name
				}
				provider, site, _ := accountOpsUpstreamIdentity(a)
				return AccountOpsGroupAssignment{ID: group.ID, Name: name, DefaultName: name, Provider: provider, Site: site, Mode: "manual"}
			}
		}
	}

	provider, site, userID := accountOpsUpstreamIdentity(a)
	hostSite := canonicalAccountOpsHost(site)
	if hostSite == "" || upstreamBillingProbeTargetIsOfficialAPI(hostSite) || isOfficialUpstreamHost(upstreamCanonicalHostFromSite(hostSite)) {
		id := "account:" + strconv.FormatInt(a.ID, 10)
		assignment := AccountOpsGroupAssignment{ID: id, Name: a.Name, DefaultName: a.Name, Provider: provider, Site: site, Mode: "account"}
		for _, group := range c.Groups {
			if group.ID == id && strings.TrimSpace(group.Name) != "" {
				assignment.Name = strings.TrimSpace(group.Name)
				break
			}
		}
		return assignment
	}
	identity := provider + "|" + hostSite
	if userID > 0 {
		identity += "|" + strconv.FormatInt(userID, 10)
	}
	hash := sha256.Sum256([]byte(identity))
	id := "auto:" + hex.EncodeToString(hash[:])[:32]
	assignment := AccountOpsGroupAssignment{ID: id, Name: hostSite, DefaultName: hostSite, Provider: provider, Site: hostSite, Mode: "auto"}
	for _, group := range c.Groups {
		if group.ID == id && strings.TrimSpace(group.Name) != "" {
			assignment.Name = strings.TrimSpace(group.Name)
			break
		}
	}
	return assignment
}

func (s *AccountOpsService) legacyAccountOpsGroupAssignment(_ context.Context, a *Account, c AccountOpsConfig) AccountOpsGroupAssignment {
	return legacyAccountOpsGroupAssignment(a, c)
}

func accountOpsUpstreamIdentity(a *Account) (provider, site string, userID int64) {
	if a == nil {
		return "sub2api", "", 0
	}
	provider, _ = a.Extra[accountOpsProviderExtraKey].(string)
	site, _ = a.Extra[UpstreamBillingSiteExtraKey].(string)
	if site == "" {
		site = canonicalAccountOpsSite(upstreamProbeResolvedBaseURL(a))
	} else {
		site = canonicalAccountOpsSite(site)
	}
	if provider == "" {
		provider = "sub2api"
	}
	userID = extractAccountUpstreamBillingUserID(a, nil)
	return provider, site, userID
}

// canonicalAccountOpsHost normalizes an upstream URL down to its origin
// (scheme://host[:port] with default ports stripped and path removed) so
// accounts pointing to /claude, /openai/v1, /v1beta on the same custom relay
// group under one upstream identity (#1365).
func canonicalAccountOpsHost(raw string) string {
	canonical := canonicalAccountOpsSite(raw)
	if canonical == "" {
		return ""
	}
	u, err := url.Parse(canonical)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func canonicalAccountOpsSite(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" {
		return ""
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return ""
		}
		if (u.Scheme == "https" && n == 443) || (u.Scheme == "http" && n == 80) {
			port = ""
		}
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/")
}

func (a AccountOpsGroupAssignment) String() string {
	return fmt.Sprintf("%s:%s", a.Provider, a.ID)
}
