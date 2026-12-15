package service

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

//go:embed release_changelog_data.json
var embeddedReleaseChangelogJSON []byte

const (
	ReleaseChangelogCategoryFeature     = "feature"
	ReleaseChangelogCategoryImprovement = "improvement"
	ReleaseChangelogCategoryFix         = "fix"
	ReleaseChangelogCategorySecurity    = "security"

	releaseChangelogMaxItems       = 20
	releaseChangelogMaxSummaryRune = 500
	releaseChangelogMaxTitleRune   = 160
	releaseChangelogMaxDetailRune  = 400
	releaseChangelogMaxDateRune    = 32
	releaseChangelogMaxJSONBytes   = 16 * 1024
	releaseChangelogDBReadTimeout  = 2 * time.Second
)

// ReleaseChangelogItem represents a single sanitized, user-facing release highlight.
type ReleaseChangelogItem struct {
	Category string `json:"category"`
	TitleZH  string `json:"title_zh,omitempty"`
	TitleEN  string `json:"title_en,omitempty"`
	DetailZH string `json:"detail_zh,omitempty"`
	DetailEN string `json:"detail_en,omitempty"`
}

// ReleaseChangelog represents the sanitized in-app release summary served to console users.
// On active subsite hosts, Version is always omitted and all brand/reseller/repo terms are stripped.
type ReleaseChangelog struct {
	Version     string                 `json:"version,omitempty"`
	PublishedAt string                 `json:"published_at,omitempty"`
	SummaryZH   string                 `json:"summary_zh,omitempty"`
	SummaryEN   string                 `json:"summary_en,omitempty"`
	Items       []ReleaseChangelogItem `json:"items"`
}

var (
	changelogURLRe         = regexp.MustCompile(`(?i)\b(?:https?://|www\.)\S+`)
	changelogRepoRefRe     = regexp.MustCompile(`(?i)\b(?:github\.com|gitlab\.com|ghcr\.io)/[^\s,，。;；)）]+`)
	changelogPRSuffixRe    = regexp.MustCompile(`\s*[（(][^()（）]*#\d+[^()（）]*[)）]`)
	changelogMigrationRe   = regexp.MustCompile(`\s*[（(]\s*迁移\s*[0-9/、，,\s]+[)）]|\s*[，,]\s*迁移\s*[0-9/、]+`)
	changelogIssueTagRe    = regexp.MustCompile(`(?:^|\s)#\d+\b`)
	changelogMentionRe     = regexp.MustCompile(`(?:^|\s)@[A-Za-z0-9][A-Za-z0-9_.-]{1,38}\b`)
	changelogCommitSHARe   = regexp.MustCompile(`\b[0-9a-fA-F]{7,40}\b`)
	changelogHTMLTagRe     = regexp.MustCompile(`<[^>]+>`)
	changelogMultiSpaceRe  = regexp.MustCompile(`\s{2,}`)
	changelogDatePatternRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:?\d{2})?)?$`)

	// Redundant GitHub Release / GoReleaser boilerplate stripped before rendering in-app changelogs.
	changelogTaglineRe = regexp.MustCompile(
		`(?i)(?:^|\s)>?\s*AI\s+API\s+Gateway\s+Platform(?:\s*[-—–]\s*将\s*AI\s*订阅配额分发和管理)?`,
	)
	changelogBoilerplateHeadingRe = regexp.MustCompile(
		`(?i)^(?:#{1,6}\s*(?:📥\s*)?installation\b|#{1,6}\s*(?:📚\s*)?documentation\b|` +
			`#{1,6}\s*(?:🐳\s*)?docker\b|#{1,6}\s*迁移与上线\b|#{1,6}\s*回滚与验证\b)`,
	)
	changelogBoilerplateLineRe = regexp.MustCompile(
		`(?i)^\s*(?:>\s*⚡?\s*simple\s+release\b|docker\s+pull\b|curl\s+-[a-z]*s[a-z]*l\b|` +
			`\*\*one-line\s+install\b|\*\*manual\s+download\b|\*\*docker\b|` +
			`download\s+` + "`?" + `sub2api_|checksums\.txt\b|[-*]\s*\[(?:github\s+repository|installation\s+guide)\])`,
	)

	// Strict zero-trace forbidden vocabulary for subsite-hosted changelog payloads.
	changelogSubsiteForbiddenRe = regexp.MustCompile(
		`(?i)subsite|sub2api|kedaya|kiss-kedaya|wei-shaw|chanshui|掺水|可达鸭|分站|主站|站长|自营|` +
			`\bmain[- ]site\b|\bself[- ]operated\b|platform administrator|平台管理员|` +
			`is_self_operated|self_operated_funding_mode|show_on_subsites|github|mitnpkwxvfr|bsmkweb`,
	)
	// Platform/repo tokens stripped even on main-site user-facing changelogs.
	changelogExternalLeakRe = regexp.MustCompile(`(?i)kiss-kedaya/sub2api|wei-shaw/sub2api|github\.com|ghcr\.io`)

	embeddedChangelogOnce sync.Once
	embeddedChangelogData *ReleaseChangelog
)

func defaultEmbeddedReleaseChangelog() *ReleaseChangelog {
	embeddedChangelogOnce.Do(func() {
		var parsed ReleaseChangelog
		if err := json.Unmarshal(embeddedReleaseChangelogJSON, &parsed); err == nil {
			embeddedChangelogData = &parsed
		} else {
			embeddedChangelogData = &ReleaseChangelog{Items: []ReleaseChangelogItem{}}
		}
	})
	if embeddedChangelogData == nil {
		return &ReleaseChangelog{Items: []ReleaseChangelogItem{}}
	}
	cp := *embeddedChangelogData
	cp.Items = append([]ReleaseChangelogItem(nil), embeddedChangelogData.Items...)
	return &cp
}

func normalizeReleaseChangelogCategory(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ReleaseChangelogCategoryFeature, "feat", "new", "added":
		return ReleaseChangelogCategoryFeature
	case ReleaseChangelogCategoryImprovement, "perf", "optimize", "optimization", "changed", "update":
		return ReleaseChangelogCategoryImprovement
	case ReleaseChangelogCategoryFix, "bugfix", "hotfix", "fixed":
		return ReleaseChangelogCategoryFix
	case ReleaseChangelogCategorySecurity, "sec":
		return ReleaseChangelogCategorySecurity
	default:
		return ReleaseChangelogCategoryImprovement
	}
}

func stripControlCharsAndTrim(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r == '\n' || r == '\r' || r == '\t' {
			_ = b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		_, _ = b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func truncateChangelogRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		_, _ = b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

// stripChangelogBoilerplate removes GoReleaser taglines, trailing installation/docs/docker
// sections, and shell/checksum snippet lines while preserving actual user-facing notes.
func stripChangelogBoilerplate(raw string) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	kept := make([]string, 0, len(lines))
	inCodeFence := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCodeFence = !inCodeFence
			continue
		}
		if inCodeFence {
			continue
		}
		if changelogBoilerplateHeadingRe.MatchString(trimmed) {
			break
		}
		if trimmed == "---" || trimmed == "***" {
			// Horizontal rule in release templates separates notes from Installation/Documentation footer.
			if len(kept) > 0 {
				break
			}
			continue
		}
		if changelogBoilerplateLineRe.MatchString(trimmed) {
			continue
		}
		cleaned := changelogTaglineRe.ReplaceAllString(trimmed, "")
		cleaned = strings.TrimSpace(strings.TrimLeft(cleaned, ">"))
		if cleaned == "" {
			continue
		}
		kept = append(kept, cleaned)
	}
	return strings.Join(kept, " ")
}

func sanitizeChangelogText(raw string, maxRunes int, forSubsite bool) string {
	s := stripControlCharsAndTrim(stripChangelogBoilerplate(raw))
	if s == "" {
		return ""
	}
	s = changelogHTMLTagRe.ReplaceAllString(s, " ")
	s = changelogURLRe.ReplaceAllString(s, "")
	s = changelogRepoRefRe.ReplaceAllString(s, "")
	s = changelogPRSuffixRe.ReplaceAllString(s, "")
	s = changelogMigrationRe.ReplaceAllString(s, "")
	s = changelogIssueTagRe.ReplaceAllString(s, " ")
	s = changelogMentionRe.ReplaceAllString(s, " ")
	s = changelogCommitSHARe.ReplaceAllStringFunc(s, func(tok string) string {
		// Only strip tokens containing at least one digit and one hex letter (real git SHAs)
		// or pure hex strings of length >= 8, so normal English words like "added"/"feed" survive.
		hasDigit := false
		hasAlpha := false
		for _, r := range tok {
			if r >= '0' && r <= '9' {
				hasDigit = true
			} else {
				hasAlpha = true
			}
		}
		if hasDigit && hasAlpha {
			return ""
		}
		if len(tok) >= 8 && hasDigit && !hasAlpha {
			return tok
		}
		if len(tok) >= 12 && hasAlpha {
			return ""
		}
		return tok
	})
	s = changelogMultiSpaceRe.ReplaceAllString(s, " ")
	s = strings.TrimSpace(strings.Trim(s, "·-—:;"))
	if s == "" {
		return ""
	}
	if changelogExternalLeakRe.MatchString(s) {
		return ""
	}
	if forSubsite && changelogSubsiteForbiddenRe.MatchString(s) {
		return ""
	}
	return truncateChangelogRunes(s, maxRunes)
}

func sanitizeChangelogDate(raw string) string {
	s := stripControlCharsAndTrim(raw)
	if s == "" || utf8.RuneCountInString(s) > releaseChangelogMaxDateRune {
		return ""
	}
	if !changelogDatePatternRe.MatchString(s) {
		return ""
	}
	return s
}

func isAllowedChangelogVersionRune(r rune) bool {
	return (r >= '0' && r <= '9') ||
		(r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		r == '.' || r == '-'
}

func sanitizeChangelogVersion(raw string) string {
	s := strings.TrimPrefix(stripControlCharsAndTrim(raw), "v")
	if s == "" || len(s) > 32 {
		return ""
	}
	for _, r := range s {
		if !isAllowedChangelogVersionRune(r) {
			return ""
		}
	}
	return s
}

// SanitizeReleaseChangelog produces a white-label-safe copy of raw.
// When forSubsite is true, Version is always cleared and any summary or item mentioning
// platform/main-site/subsite/reseller/repo terms is dropped fail-closed.
func SanitizeReleaseChangelog(raw *ReleaseChangelog, forSubsite bool) *ReleaseChangelog {
	out := &ReleaseChangelog{
		Items: []ReleaseChangelogItem{},
	}
	if raw == nil {
		return out
	}
	if !forSubsite {
		out.Version = sanitizeChangelogVersion(raw.Version)
	}
	out.PublishedAt = sanitizeChangelogDate(raw.PublishedAt)
	out.SummaryZH = sanitizeChangelogText(raw.SummaryZH, releaseChangelogMaxSummaryRune, forSubsite)
	out.SummaryEN = sanitizeChangelogText(raw.SummaryEN, releaseChangelogMaxSummaryRune, forSubsite)

	for _, item := range raw.Items {
		if len(out.Items) >= releaseChangelogMaxItems {
			break
		}
		clean := ReleaseChangelogItem{
			Category: normalizeReleaseChangelogCategory(item.Category),
			TitleZH:  sanitizeChangelogText(item.TitleZH, releaseChangelogMaxTitleRune, forSubsite),
			TitleEN:  sanitizeChangelogText(item.TitleEN, releaseChangelogMaxTitleRune, forSubsite),
			DetailZH: sanitizeChangelogText(item.DetailZH, releaseChangelogMaxDetailRune, forSubsite),
			DetailEN: sanitizeChangelogText(item.DetailEN, releaseChangelogMaxDetailRune, forSubsite),
		}
		// If a bilingual item was filtered out in one language on a subsite host due to forbidden
		// terms in the original input, drop the entire item so partial translations never leak context.
		if forSubsite {
			if (strings.TrimSpace(item.TitleZH) != "" && clean.TitleZH == "") ||
				(strings.TrimSpace(item.TitleEN) != "" && clean.TitleEN == "") ||
				(strings.TrimSpace(item.DetailZH) != "" && clean.DetailZH == "") ||
				(strings.TrimSpace(item.DetailEN) != "" && clean.DetailEN == "") {
				continue
			}
		}
		if clean.TitleZH == "" && clean.TitleEN == "" {
			continue
		}
		out.Items = append(out.Items, clean)
	}
	return out
}

// ParseReleaseChangelogSetting validates and normalizes an admin-configured JSON changelog override.
// Empty string clears the override and returns (nil, nil).
func ParseReleaseChangelogSetting(raw string) (*ReleaseChangelog, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if len(trimmed) > releaseChangelogMaxJSONBytes {
		return nil, infraerrors.BadRequest(
			"INVALID_RELEASE_CHANGELOG",
			fmt.Sprintf("release_changelog exceeds maximum %d bytes", releaseChangelogMaxJSONBytes),
		)
	}
	var parsed ReleaseChangelog
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return nil, infraerrors.BadRequest("INVALID_RELEASE_CHANGELOG", "release_changelog must be valid JSON")
	}
	if len(parsed.Items) > releaseChangelogMaxItems {
		return nil, infraerrors.BadRequest(
			"INVALID_RELEASE_CHANGELOG",
			fmt.Sprintf("release_changelog supports at most %d items", releaseChangelogMaxItems),
		)
	}
	return SanitizeReleaseChangelog(&parsed, false), nil
}

// NormalizeReleaseChangelogSettingJSON validates an admin-configured release_changelog JSON string
// and returns canonical sanitized JSON (or "" when cleared).
func NormalizeReleaseChangelogSettingJSON(raw string) (string, error) {
	parsed, err := ParseReleaseChangelogSetting(raw)
	if err != nil {
		return "", err
	}
	if parsed == nil {
		return "", nil
	}
	blob, err := json.Marshal(parsed)
	if err != nil {
		return "", fmt.Errorf("marshal release_changelog: %w", err)
	}
	return string(blob), nil
}

// GetReleaseChangelog returns the sanitized in-app release changelog for the current request context.
// Active subsite hosts always receive a zero-trace white-label payload with Version omitted.
func (s *SettingService) GetReleaseChangelog(ctx context.Context, buildVersion string) *ReleaseChangelog {
	tenant, hasTenant := SubsiteTenantFromContext(ctx)
	forSubsite := hasTenant && tenant != nil && tenant.IsActive()

	var source *ReleaseChangelog
	if s != nil {
		readCtx := ctx
		var cancel context.CancelFunc
		if readCtx == nil {
			readCtx = context.Background()
		}
		readCtx, cancel = context.WithTimeout(readCtx, releaseChangelogDBReadTimeout)
		raw, err := s.GetRawSetting(readCtx, SettingKeyReleaseChangelog)
		cancel()
		if err == nil && strings.TrimSpace(raw) != "" {
			if parsed, parseErr := ParseReleaseChangelogSetting(raw); parseErr == nil && parsed != nil {
				source = parsed
			}
		} else if err != nil && !errors.Is(err, ErrSettingNotFound) {
			// Best-effort fallback to embedded notes when DB read fails or times out.
			source = nil
		}
	}
	if source == nil {
		source = defaultEmbeddedReleaseChangelog()
	}

	sanitized := SanitizeReleaseChangelog(source, forSubsite)
	if !forSubsite && sanitized.Version == "" {
		effectiveVer := strings.TrimSpace(buildVersion)
		if effectiveVer == "" && s != nil {
			effectiveVer = strings.TrimSpace(s.version)
		}
		sanitized.Version = sanitizeChangelogVersion(effectiveVer)
	}
	if forSubsite {
		sanitized.Version = ""
	}
	return sanitized
}
