package service

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

const (
	// SubsiteMaxSelfOperatedProxies caps static proxies per subsite tenant.
	SubsiteMaxSelfOperatedProxies = 20

	subsiteMaxProxyNameRunes = 100
	subsiteMaxProxyHostBytes = 255
	subsiteMaxProxyUserBytes = 100
	subsiteMaxProxyPassBytes = 512

	proxyStatusInactive = "inactive"
)

var (
	ErrSubsiteProxyQuotaExceeded   = infraerrors.BadRequest("SUBSITE_PROXY_QUOTA_EXCEEDED", "maximum number of self-operated proxies reached (20)")
	ErrSubsiteProxyHostNotAllowed  = infraerrors.BadRequest("PROXY_HOST_NOT_ALLOWED", "proxy host is not allowed")
	ErrSubsiteProxyProtocolInvalid = infraerrors.BadRequest("PROXY_PROTOCOL_INVALID", "proxy protocol must be one of http, https, socks5, socks5h")
	ErrSubsiteProxyNotActive       = infraerrors.BadRequest("PROXY_NOT_ACTIVE", "selected proxy is not active")
)

type SubsiteSelfOperatedProxyCreateInput struct {
	Name           string
	Protocol       string
	Host           string
	Port           int
	Username       string
	Password       string
	ExpiresAt      *time.Time
	FallbackMode   string
	BackupProxyID  *int64
	ExpiryWarnDays *int
}

type SubsiteSelfOperatedProxyUpdateInput struct {
	Name           *string
	Protocol       *string
	Host           *string
	Port           *int
	Username       *string
	Password       *string
	ClearPassword  bool
	Status         *string
	ExpiresAt      *time.Time
	ClearExpiresAt bool
	FallbackMode   *string
	BackupProxyID  *int64
	ClearBackupID  bool
	ExpiryWarnDays *int
}

type SubsiteSelfOperatedProxyPreviewInput struct {
	Protocol string
	Host     string
	Port     int
	Username string
	Password string
}

func hasASCIIControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			return true
		}
	}
	return false
}

// ValidateSubsiteProxyTarget strictly validates static SOCKS5/HTTP(S) proxy
// fields for subsite self-operated proxy pools:
//   - protocol allowlist: ONLY http, https, socks5, socks5h (rejects mihomo/clash/subscriptions/URLs)
//   - port: 1..65535
//   - host: rejects control chars, backslash, whitespace, @/?#, len > 255, blocked/private/
//     non-canonical IPv4/localhost/WireGuard/metadata literals, and requires public DNS resolution
//     with neutral PROXY_HOST_NOT_ALLOWED error (zero DNS/IP oracle)
//   - username: rejects mh_ prefix (case-insensitive) and control chars/CRLF
//   - password: rejects control chars/CRLF and enc: prefix
func ValidateSubsiteProxyTarget(
	ctx context.Context,
	protocol, host string,
	port int,
	username, password string,
) (normProtocol, normHost, normUser, normPass string, err error) {
	normProtocol = strings.ToLower(strings.TrimSpace(protocol))
	switch normProtocol {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", "", "", "", ErrSubsiteProxyProtocolInvalid
	}

	if port < 1 || port > 65535 {
		return "", "", "", "", infraerrors.BadRequest("PROXY_PORT_INVALID", "proxy port must be between 1 and 65535")
	}

	// Host validation: reject raw control chars, backslashes, whitespace, and URL delimiters
	// BEFORE trimming so embedded CR/LF/tabs/spaces never sneak through.
	if host == "" || len(host) > subsiteMaxProxyHostBytes ||
		urlvalidator.HasControlOrBackslash(host) ||
		strings.IndexFunc(host, unicode.IsSpace) >= 0 ||
		strings.ContainsAny(host, "@/?#") {
		return "", "", "", "", ErrSubsiteProxyHostNotAllowed
	}
	cleanHost := host
	if strings.HasPrefix(cleanHost, "[") && strings.HasSuffix(cleanHost, "]") {
		cleanHost = cleanHost[1 : len(cleanHost)-1]
	}
	if cleanHost == "" || strings.ContainsAny(cleanHost, "[]%") {
		return "", "", "", "", ErrSubsiteProxyHostNotAllowed
	}
	if strings.Contains(cleanHost, ":") {
		// Only allow strict, unzoned, public IPv6 literals when ':' is present
		// (blocks smuggled host:port, scheme://host, and IPv4-mapped loopback ::ffff:127.0.0.1).
		addr, parseErr := netip.ParseAddr(cleanHost)
		if parseErr != nil || !addr.Is6() || addr.Zone() != "" || !urlvalidator.IsPublicResolvedIP(addr) {
			return "", "", "", "", ErrSubsiteProxyHostNotAllowed
		}
		cleanHost = addr.String()
	} else {
		if urlvalidator.IsBlockedHost(cleanHost) {
			return "", "", "", "", ErrSubsiteProxyHostNotAllowed
		}
		if err := urlvalidator.ValidateOutboundHost(ctx, cleanHost, false); err != nil {
			// Return a fixed neutral error without resolved IP or DNS details.
			return "", "", "", "", ErrSubsiteProxyHostNotAllowed
		}
		cleanHost = strings.ToLower(strings.TrimSuffix(cleanHost, "."))
	}

	if hasASCIIControlChars(username) || len(username) > subsiteMaxProxyUserBytes {
		return "", "", "", "", infraerrors.BadRequest("INVALID_PROXY_USERNAME", "invalid proxy username")
	}
	normUser = strings.TrimSpace(username)
	if strings.HasPrefix(strings.ToLower(normUser), "mh_") {
		return "", "", "", "", infraerrors.BadRequest("INVALID_PROXY_USERNAME", "proxy username prefix is not allowed")
	}

	if hasASCIIControlChars(password) || len(password) > subsiteMaxProxyPassBytes {
		return "", "", "", "", infraerrors.BadRequest("INVALID_PROXY_PASSWORD", "invalid proxy password")
	}
	normPass = password
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(normPass)), "enc:") {
		return "", "", "", "", infraerrors.BadRequest("INVALID_PROXY_PASSWORD", "proxy password prefix is not allowed")
	}

	return normProtocol, cleanHost, normUser, normPass, nil
}

func normalizeSubsiteProxyName(raw string) (string, error) {
	if hasASCIIControlChars(raw) {
		return "", infraerrors.BadRequest("INVALID_PROXY_NAME", "proxy name contains invalid control characters")
	}
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > subsiteMaxProxyNameRunes {
		return "", infraerrors.BadRequest("INVALID_PROXY_NAME", "proxy name must be 1..100 characters")
	}
	return name, nil
}

func normalizeSubsiteProxyStatus(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case StatusActive:
		return StatusActive, nil
	case proxyStatusInactive, StatusDisabled:
		return proxyStatusInactive, nil
	default:
		return "", infraerrors.BadRequest("INVALID_STATUS", "status must be active or inactive")
	}
}

func normalizeSubsiteProxyFallbackMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return FallbackModeNone, nil
	}
	switch mode {
	case FallbackModeNone, FallbackModeDirect, FallbackModeProxy:
		return mode, nil
	default:
		return "", infraerrors.BadRequest("PROXY_FALLBACK_INVALID", "fallback_mode must be none, proxy, or direct")
	}
}

func (s *SubsiteConsoleService) subsiteProxyRepo() (SubsiteProxyRepository, error) {
	if s == nil || s.proxyRepo == nil {
		return nil, ErrServiceUnavailable
	}
	repo, ok := s.proxyRepo.(SubsiteProxyRepository)
	if !ok || repo == nil {
		return nil, ErrServiceUnavailable
	}
	return repo, nil
}

func (s *SubsiteConsoleService) withSubsiteProxyTx(
	ctx context.Context,
	subsiteID int64,
	fn func(txCtx context.Context) error,
) error {
	if s != nil && s.proxyRepo != nil {
		if runner, ok := s.proxyRepo.(SubsiteProxyTxRunner); ok && runner != nil {
			return runner.WithSubsiteProxyTx(ctx, subsiteID, fn)
		}
	}
	return fn(ctx)
}

func (s *SubsiteConsoleService) validateOwnedSubsiteBackupProxy(
	ctx context.Context,
	repo SubsiteProxyRepository,
	subsiteID int64,
	selfID int64,
	backupProxyID *int64,
) error {
	if backupProxyID == nil {
		return nil
	}
	if *backupProxyID <= 0 {
		return ErrProxyNotFound
	}
	if selfID > 0 && *backupProxyID == selfID {
		return infraerrors.BadRequest("PROXY_BACKUP_SELF", "backup proxy cannot be itself")
	}
	backup, err := repo.GetByIDForSubsite(ctx, subsiteID, *backupProxyID)
	if err != nil {
		if errors.Is(err, ErrProxyNotFound) {
			return ErrProxyNotFound
		}
		return err
	}
	if backup == nil || backup.SubsiteID == nil || *backup.SubsiteID != subsiteID {
		return ErrProxyNotFound
	}
	return nil
}

func (s *SubsiteConsoleService) validateOwnedActiveSubsiteProxyID(
	ctx context.Context,
	subsiteID int64,
	proxyID int64,
) (*int64, error) {
	if proxyID <= 0 {
		return nil, ErrProxyNotFound
	}
	repo, err := s.subsiteProxyRepo()
	if err != nil {
		return nil, err
	}
	p, err := repo.GetByIDForSubsite(ctx, subsiteID, proxyID)
	if err != nil {
		return nil, err
	}
	if p == nil || p.SubsiteID == nil || *p.SubsiteID != subsiteID {
		return nil, ErrProxyNotFound
	}
	if p.Status != StatusActive || p.IsExpired(time.Now()) {
		return nil, ErrSubsiteProxyNotActive
	}
	id := p.ID
	return &id, nil
}

func (s *SubsiteConsoleService) ListOwnerSelfOperatedProxies(
	ctx context.Context,
	subsite *Subsite,
	params pagination.PaginationParams,
	protocol, status, search string,
) ([]ProxyWithAccountCount, *pagination.PaginationResult, error) {
	if subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	repo, err := s.subsiteProxyRepo()
	if err != nil {
		return nil, nil, err
	}
	protoFilter := strings.ToLower(strings.TrimSpace(protocol))
	if protoFilter != "" {
		switch protoFilter {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, nil, ErrSubsiteProxyProtocolInvalid
		}
	}
	statusFilter := strings.ToLower(strings.TrimSpace(status))
	if statusFilter == StatusDisabled {
		statusFilter = proxyStatusInactive
	}
	if statusFilter != "" && statusFilter != StatusActive && statusFilter != proxyStatusInactive && statusFilter != StatusExpired {
		return nil, nil, infraerrors.BadRequest("INVALID_STATUS", "invalid status filter")
	}
	return repo.ListBySubsiteWithFiltersAndAccountCount(ctx, subsite.ID, params, protoFilter, statusFilter, strings.TrimSpace(search))
}

func (s *SubsiteConsoleService) ListAllActiveOwnerSelfOperatedProxies(
	ctx context.Context,
	subsite *Subsite,
) ([]ProxyWithAccountCount, error) {
	if subsite == nil {
		return nil, ErrServiceUnavailable
	}
	repo, err := s.subsiteProxyRepo()
	if err != nil {
		return nil, err
	}
	return repo.ListActiveBySubsiteWithAccountCount(ctx, subsite.ID)
}

func (s *SubsiteConsoleService) CreateOwnerSelfOperatedProxy(
	ctx context.Context,
	subsite *Subsite,
	input SubsiteSelfOperatedProxyCreateInput,
) (*Proxy, error) {
	if subsite == nil {
		return nil, ErrServiceUnavailable
	}
	repo, err := s.subsiteProxyRepo()
	if err != nil {
		return nil, err
	}
	name, err := normalizeSubsiteProxyName(input.Name)
	if err != nil {
		return nil, err
	}
	if !isJSONTimeInRange(input.ExpiresAt) {
		return nil, infraerrors.BadRequest("PROXY_EXPIRY_INVALID", "proxy expiry year must be between 0 and 9999")
	}
	mode, err := normalizeSubsiteProxyFallbackMode(input.FallbackMode)
	if err != nil {
		return nil, err
	}
	if mode == FallbackModeProxy && input.BackupProxyID == nil {
		return nil, infraerrors.BadRequest("PROXY_BACKUP_REQUIRED", "backup proxy required when fallback_mode=proxy")
	}
	warnDays := 7
	if input.ExpiryWarnDays != nil {
		if *input.ExpiryWarnDays < 0 {
			return nil, infraerrors.BadRequest("PROXY_WARN_DAYS_INVALID", "expiry_warn_days must be >= 0")
		}
		warnDays = *input.ExpiryWarnDays
	}

	// Perform outbound host/DNS validation outside the DB transaction so external
	// DNS resolution never holds a per-subsite advisory lock or DB connection.
	normProtocol, normHost, normUser, normPass, err := ValidateSubsiteProxyTarget(
		ctx, input.Protocol, input.Host, input.Port, input.Username, input.Password,
	)
	if err != nil {
		return nil, err
	}

	sid := subsite.ID
	proxy := &Proxy{
		Name:           name,
		Protocol:       normProtocol,
		Host:           normHost,
		Port:           input.Port,
		Username:       normUser,
		Password:       normPass,
		Status:         StatusActive,
		ExpiresAt:      input.ExpiresAt,
		FallbackMode:   mode,
		BackupProxyID:  input.BackupProxyID,
		ExpiryWarnDays: warnDays,
		SubsiteID:      &sid,
	}
	if err := s.withSubsiteProxyTx(ctx, subsite.ID, func(txCtx context.Context) error {
		existingCount, cErr := repo.CountBySubsite(txCtx, subsite.ID)
		if cErr != nil {
			return cErr
		}
		if existingCount >= SubsiteMaxSelfOperatedProxies {
			return ErrSubsiteProxyQuotaExceeded
		}
		if bErr := s.validateOwnedSubsiteBackupProxy(txCtx, repo, subsite.ID, 0, input.BackupProxyID); bErr != nil {
			return bErr
		}
		return repo.CreateForSubsite(txCtx, subsite.ID, proxy)
	}); err != nil {
		return nil, err
	}
	return proxy, nil
}

func computeSubsiteProxyTargetFields(existing *Proxy, input SubsiteSelfOperatedProxyUpdateInput) (protocol, host string, port int, username, password string) {
	protocol = existing.Protocol
	if input.Protocol != nil && strings.TrimSpace(*input.Protocol) != "" {
		protocol = *input.Protocol
	}
	host = existing.Host
	if input.Host != nil && strings.TrimSpace(*input.Host) != "" {
		host = *input.Host
	}
	port = existing.Port
	if input.Port != nil && *input.Port != 0 {
		port = *input.Port
	}
	username = existing.Username
	if input.Username != nil {
		username = *input.Username
	}
	// Credential-Origin Binding: if protocol, host, or port changes without an
	// explicitly supplied new non-empty password, wipe the stored password so
	// credentials are never replayed to a different proxy origin.
	originChanged := ProxyOriginChanged(existing.Protocol, existing.Host, existing.Port, protocol, host, port)
	password = existing.Password
	if input.Password != nil && *input.Password != "" {
		password = *input.Password
	} else if input.ClearPassword || originChanged {
		password = ""
	}
	return protocol, host, port, username, password
}

func (s *SubsiteConsoleService) UpdateOwnerSelfOperatedProxy(
	ctx context.Context,
	subsite *Subsite,
	proxyID int64,
	input SubsiteSelfOperatedProxyUpdateInput,
) (*Proxy, error) {
	if subsite == nil {
		return nil, ErrServiceUnavailable
	}
	repo, err := s.subsiteProxyRepo()
	if err != nil {
		return nil, err
	}
	if !isJSONTimeInRange(input.ExpiresAt) {
		return nil, infraerrors.BadRequest("PROXY_EXPIRY_INVALID", "proxy expiry year must be between 0 and 9999")
	}

	var parsedName *string
	if input.Name != nil {
		n, nErr := normalizeSubsiteProxyName(*input.Name)
		if nErr != nil {
			return nil, nErr
		}
		parsedName = &n
	}
	var parsedStatus *string
	if input.Status != nil && strings.TrimSpace(*input.Status) != "" {
		st, stErr := normalizeSubsiteProxyStatus(*input.Status)
		if stErr != nil {
			return nil, stErr
		}
		parsedStatus = &st
	}
	var parsedMode *string
	if input.FallbackMode != nil && strings.TrimSpace(*input.FallbackMode) != "" {
		m, mErr := normalizeSubsiteProxyFallbackMode(*input.FallbackMode)
		if mErr != nil {
			return nil, mErr
		}
		parsedMode = &m
	}
	if input.ExpiryWarnDays != nil && *input.ExpiryWarnDays < 0 {
		return nil, infraerrors.BadRequest("PROXY_WARN_DAYS_INVALID", "expiry_warn_days must be >= 0")
	}

	errRetryTargetChanged := errors.New("subsite proxy target changed concurrently")
	var updated *Proxy
	for attempt := 0; attempt < 2; attempt++ {
		existing, gErr := repo.GetByIDForSubsite(ctx, subsite.ID, proxyID)
		if gErr != nil {
			return nil, gErr
		}
		if existing == nil || existing.SubsiteID == nil || *existing.SubsiteID != subsite.ID {
			return nil, ErrProxyNotFound
		}

		// Perform outbound host/DNS validation outside the DB transaction so external
		// DNS resolution never holds a per-subsite advisory lock or DB connection.
		preProtocol, preHost, prePort, preUser, prePass := computeSubsiteProxyTargetFields(existing, input)
		normProtocol, normHost, normUser, normPass, valErr := ValidateSubsiteProxyTarget(
			ctx, preProtocol, preHost, prePort, preUser, prePass,
		)
		if valErr != nil {
			return nil, valErr
		}

		txErr := s.withSubsiteProxyTx(ctx, subsite.ID, func(txCtx context.Context) error {
			locked, lockErr := repo.GetByIDForSubsite(txCtx, subsite.ID, proxyID)
			if lockErr != nil {
				return lockErr
			}
			if locked == nil || locked.SubsiteID == nil || *locked.SubsiteID != subsite.ID {
				return ErrProxyNotFound
			}

			curProtocol, curHost, curPort, curUser, curPass := computeSubsiteProxyTargetFields(locked, input)
			if curProtocol != preProtocol || curHost != preHost || curPort != prePort || curUser != preUser || curPass != prePass {
				return errRetryTargetChanged
			}

			nextName := locked.Name
			if parsedName != nil {
				nextName = *parsedName
			}
			nextStatus := locked.Status
			if parsedStatus != nil {
				nextStatus = *parsedStatus
			}
			mode := locked.FallbackMode
			if parsedMode != nil {
				mode = *parsedMode
			}
			backupID := locked.BackupProxyID
			if input.BackupProxyID != nil || input.ClearBackupID {
				backupID = input.BackupProxyID
			}
			if mode == FallbackModeProxy && backupID == nil {
				return infraerrors.BadRequest("PROXY_BACKUP_REQUIRED", "backup proxy required when fallback_mode=proxy")
			}
			if bErr := s.validateOwnedSubsiteBackupProxy(txCtx, repo, subsite.ID, locked.ID, backupID); bErr != nil {
				return bErr
			}

			nextWarnDays := locked.ExpiryWarnDays
			if input.ExpiryWarnDays != nil {
				nextWarnDays = *input.ExpiryWarnDays
			}
			nextExpiresAt := locked.ExpiresAt
			if input.ExpiresAt != nil || input.ClearExpiresAt {
				nextExpiresAt = input.ExpiresAt
			}

			sid := subsite.ID
			locked.Name = nextName
			locked.Protocol = normProtocol
			locked.Host = normHost
			locked.Port = curPort
			locked.Username = normUser
			locked.Password = normPass
			locked.Status = nextStatus
			locked.ExpiresAt = nextExpiresAt
			locked.FallbackMode = mode
			locked.BackupProxyID = backupID
			locked.ExpiryWarnDays = nextWarnDays
			locked.SubsiteID = &sid

			if uErr := repo.UpdateForSubsite(txCtx, subsite.ID, locked); uErr != nil {
				return uErr
			}
			updated = locked
			return nil
		})
		if errors.Is(txErr, errRetryTargetChanged) {
			if attempt == 0 {
				continue
			}
			return nil, infraerrors.Conflict("PROXY_CONCURRENT_MODIFICATION", "proxy was modified concurrently; please retry")
		}
		if txErr != nil {
			return nil, txErr
		}
		return updated, nil
	}
	return updated, nil
}

func (s *SubsiteConsoleService) DeleteOwnerSelfOperatedProxy(
	ctx context.Context,
	subsite *Subsite,
	proxyID int64,
) error {
	if subsite == nil {
		return ErrServiceUnavailable
	}
	repo, err := s.subsiteProxyRepo()
	if err != nil {
		return err
	}
	return s.withSubsiteProxyTx(ctx, subsite.ID, func(txCtx context.Context) error {
		existing, gErr := repo.GetByIDForSubsite(txCtx, subsite.ID, proxyID)
		if gErr != nil {
			return gErr
		}
		if existing == nil || existing.SubsiteID == nil || *existing.SubsiteID != subsite.ID {
			return ErrProxyNotFound
		}
		boundCount, cErr := repo.CountAccountsByProxyIDForSubsite(txCtx, subsite.ID, proxyID)
		if cErr != nil {
			return cErr
		}
		if boundCount > 0 {
			return ErrProxyInUse
		}
		return repo.DeleteForSubsite(txCtx, subsite.ID, proxyID)
	})
}

func (s *SubsiteConsoleService) TestOwnerSelfOperatedProxy(
	ctx context.Context,
	subsite *Subsite,
	proxyID int64,
) (*ProxyTestResult, error) {
	if subsite == nil {
		return nil, ErrServiceUnavailable
	}
	repo, err := s.subsiteProxyRepo()
	if err != nil {
		return nil, err
	}
	existing, err := repo.GetByIDForSubsite(ctx, subsite.ID, proxyID)
	if err != nil {
		return nil, err
	}
	if existing == nil || existing.SubsiteID == nil || *existing.SubsiteID != subsite.ID {
		return nil, ErrProxyNotFound
	}
	if _, _, _, _, err := ValidateSubsiteProxyTarget(
		ctx, existing.Protocol, existing.Host, existing.Port, existing.Username, existing.Password,
	); err != nil {
		return nil, err
	}
	return s.probeSubsiteProxyURL(ctx, existing.URL())
}

func (s *SubsiteConsoleService) TestOwnerSelfOperatedProxyPreview(
	ctx context.Context,
	subsite *Subsite,
	input SubsiteSelfOperatedProxyPreviewInput,
) (*ProxyTestResult, error) {
	if subsite == nil {
		return nil, ErrServiceUnavailable
	}
	normProtocol, normHost, normUser, normPass, err := ValidateSubsiteProxyTarget(
		ctx, input.Protocol, input.Host, input.Port, input.Username, input.Password,
	)
	if err != nil {
		return nil, err
	}
	tmp := &Proxy{
		Protocol: normProtocol,
		Host:     normHost,
		Port:     input.Port,
		Username: normUser,
		Password: normPass,
	}
	return s.probeSubsiteProxyURL(ctx, tmp.URL())
}

func (s *SubsiteConsoleService) probeSubsiteProxyURL(ctx context.Context, proxyURL string) (*ProxyTestResult, error) {
	if s == nil || s.proxyProber == nil {
		return nil, ErrServiceUnavailable
	}
	publicProber, ok := s.proxyProber.(PublicProxyExitInfoProber)
	if !ok || publicProber == nil {
		// Fail closed: subsite proxy probes must NEVER run through an unhardened prober.
		return nil, ErrServiceUnavailable
	}
	exitInfo, latencyMs, err := publicProber.ProbeProxyPublicOnly(ctx, proxyURL)
	if err != nil {
		if errors.Is(err, urlvalidator.ErrOutboundTargetNotAllowed) {
			return &ProxyTestResult{
				Success: false,
				Message: "Proxy target host is not allowed",
			}, nil
		}
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timed out") {
			return &ProxyTestResult{
				Success: false,
				Message: "Proxy connection timed out",
			}, nil
		}
		return &ProxyTestResult{
			Success: false,
			Message: "Proxy connectivity test failed",
		}, nil
	}
	return &ProxyTestResult{
		Success:     true,
		Message:     "Proxy is accessible",
		LatencyMs:   latencyMs,
		IPAddress:   exitInfo.IP,
		City:        exitInfo.City,
		Region:      exitInfo.Region,
		Country:     exitInfo.Country,
		CountryCode: exitInfo.CountryCode,
	}, nil
}
