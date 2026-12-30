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

	releaseChangelogMaxItems         = 20
	releaseChangelogMaxReleases      = 20
	releaseChangelogGitHubFetchLimit = 30
	releaseChangelogMaxSummaryRune   = 500
	releaseChangelogMaxTitleRune     = 160
	releaseChangelogMaxDetailRune    = 400
	releaseChangelogMaxBodyRune      = 2400
	releaseChangelogMaxDateRune      = 32
	releaseChangelogMaxJSONBytes     = 64 * 1024
	releaseChangelogDBReadTimeout    = 2 * time.Second
	releaseChangelogGitHubTimeout    = 4 * time.Second
	releaseChangelogCacheTTL         = 15 * time.Minute
	releaseChangelogFailureBackoff   = 3 * time.Minute
)

// ReleaseChangelogItem represents a single sanitized, user-facing release highlight.
type ReleaseChangelogItem struct {
	Category string `json:"category"`
	TitleZH  string `json:"title_zh,omitempty"`
	TitleEN  string `json:"title_en,omitempty"`
	DetailZH string `json:"detail_zh,omitempty"`
	DetailEN string `json:"detail_en,omitempty"`
}

// ReleaseChangelogEntry represents a single sanitized historical release in the timeline.
// On active subsite hosts, Version is always omitted and all brand/reseller/repo terms are stripped.
type ReleaseChangelogEntry struct {
	Version     string                 `json:"version,omitempty"`
	Title       string                 `json:"title,omitempty"`
	PublishedAt string                 `json:"published_at,omitempty"`
	SummaryZH   string                 `json:"summary_zh,omitempty"`
	SummaryEN   string                 `json:"summary_en,omitempty"`
	Body        string                 `json:"body,omitempty"`
	Items       []ReleaseChangelogItem `json:"items"`
}

// ReleaseChangelog represents the sanitized in-app release summary and historical release list
// served to console users.
// Top-level version/published_at/summary_zh/summary_en/items remain populated from the latest
// release for full backward compatibility.
// On active subsite hosts, Version is always omitted and all brand/reseller/repo terms are stripped.
type ReleaseChangelog struct {
	Version     string                  `json:"version,omitempty"`
	PublishedAt string                  `json:"published_at,omitempty"`
	SummaryZH   string                  `json:"summary_zh,omitempty"`
	SummaryEN   string                  `json:"summary_en,omitempty"`
	Items       []ReleaseChangelogItem  `json:"items"`
	Releases    []ReleaseChangelogEntry `json:"releases,omitempty"`
}

type cachedReleaseChangelogHistory struct {
	releases  []ReleaseChangelogEntry
	expiresAt time.Time
}

var (
	changelogMDLinkRe       = regexp.MustCompile(`\[([^\]]+)\]\((?:https?://|www\.)[^)]+\)`)
	changelogURLRe          = regexp.MustCompile(`(?i)\b(?:https?://|www\.)\S+`)
	changelogRepoRefRe      = regexp.MustCompile(`(?i)\b(?:github\.com|gitlab\.com|ghcr\.io)/[^\s,，。;；)）]+`)
	changelogBracketPRRe    = regexp.MustCompile(`\s*[\[【][^\]】]*#\d+[^\]】]*[\]】]\s*`)
	changelogPRSuffixRe     = regexp.MustCompile(`\s*[（(][^()（）]*#\d+[^()（）]*[)）]`)
	changelogMigrationRe    = regexp.MustCompile(`\s*[（(]\s*迁移\s*[0-9/、，,\s]+[)）]|\s*[，,]\s*迁移\s*[0-9/、]+`)
	changelogLeadingIssueRe = regexp.MustCompile(`(?i)^\s*(?:(?:上游|upstream)\s*)?(?:(?:PR|Issue)\s*)?#\d+\b(?:\s*[/、,，&]\s*(?:(?:PR|Issue)\s*)?#\d+\b)*\s*[:：—–\-·|｜]?\s*`)
	changelogIssueTagRe     = regexp.MustCompile(`(?:^|\s)#\d+\b`)
	changelogEmptyParensRe  = regexp.MustCompile(`(?:^|\s)[（(]\s*[)）]`)
	changelogMentionRe      = regexp.MustCompile(`(?:^|\s)@[A-Za-z0-9][A-Za-z0-9_.-]{1,38}\b`)
	changelogCommitSHARe    = regexp.MustCompile(`\b[0-9a-fA-F]{7,40}\b`)
	changelogHTMLTagRe      = regexp.MustCompile(`<[^>]+>`)
	changelogMultiSpaceRe   = regexp.MustCompile(`\s{2,}`)
	changelogDatePatternRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:?\d{2})?)?$`)
	changelogDatePrefixRe   = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})`)
	changelogBulletPrefixRe = regexp.MustCompile(`^(?:[-*•]\s+|\d+[.)]\s+)`)
	changelogBoldRe         = regexp.MustCompile(`\*\*([^*]+)\*\*|__([^_]+)__`)
	changelogInlineCodeRe   = regexp.MustCompile("`([^`]+)`")
	changelogTitleBrandRe   = regexp.MustCompile(`(?i)^\s*(?:sub2api|kedaya)\s*`)
	changelogTitleVerRe     = regexp.MustCompile(`(?i)^\s*v?\d+\.\d+\.\d+(?:-[0-9a-zA-Z.-]+)?\s*(?:[-—–:：·|｜]\s*)?`)
	changelogSubsiteVerRe   = regexp.MustCompile(`(?i)\bv?\d+\.\d+\.\d+(?:-[0-9a-zA-Z]+(?:\.[0-9a-zA-Z]+)*)?\b`)

	// Redundant GitHub Release / GoReleaser boilerplate stripped before rendering in-app changelogs.
	changelogTaglineRe = regexp.MustCompile(
		`(?i)(?:^|\s)>?\s*AI\s+API\s+Gateway\s+Platform(?:\s*[-—–]\s*将\s*AI\s*订阅配额分发和管理)?`,
	)
	changelogBoilerplateHeadingRe = regexp.MustCompile(
		`(?i)^(?:#{1,6}\s*(?:📥\s*)?installation\b|#{1,6}\s*(?:📚\s*)?documentation\b|` +
			`#{1,6}\s*(?:🐳\s*)?docker\b|#{1,6}\s*迁移与上线|#{1,6}\s*回滚与验证|` +
			`#{1,6}\s*(?:⚠️?\s*)?(?:升级提醒|升级说明|升级指引|(?:upgrade|migration)\s+notes?\b))`,
	)
	changelogBoilerplateLineRe = regexp.MustCompile(
		`(?i)^\s*(?:>\s*⚡?\s*simple\s+release\b|docker\s+pull\b|curl\s+-[a-z]*s[a-z]*l\b|` +
			`\*\*one-line\s+install\b|\*\*manual\s+download\b|\*\*docker\b|` +
			`download\s+` + "`?" + `sub2api_|checksums\.txt\b|[-*]\s*\[(?:github\s+repository|installation\s+guide)\])`,
	)

	// Strict zero-trace forbidden vocabulary for subsite-hosted changelog payloads.
	changelogSubsiteForbiddenRe = regexp.MustCompile(
		`(?i)subsite|sub2api|kedaya|kiss-kedaya|wei-shaw|chanshui|掺水|可达鸭|分站|主站|站长|站主|自营|白标|超管|` +
			`\bmain[- ]site\b|\bself[- ]operated\b|\bwhite[- ]?label\b|\breseller\b|platform administrator|平台管理员|` +
			`is_self_operated|self_operated_funding_mode|show_on_subsites|github|mitnpkwxvfr|bsmkweb`,
	)
	// Platform/repo tokens stripped even on main-site user-facing changelogs.
	changelogExternalLeakRe = regexp.MustCompile(`(?i)kiss-kedaya/sub2api|wei-shaw/sub2api|github\.com|ghcr\.io`)

	embeddedChangelogOnce sync.Once
	embeddedChangelogData *ReleaseChangelog
)

// SetGitHubReleaseClient injects the GitHub Release API client used to load
// cached historical release notes for the in-app changelog timeline.
func (s *SettingService) SetGitHubReleaseClient(client GitHubReleaseClient) {
	if s == nil {
		return
	}
	s.githubReleaseClient = client
}

func cloneReleaseChangelogEntry(e ReleaseChangelogEntry) ReleaseChangelogEntry {
	cp := e
	cp.Items = append([]ReleaseChangelogItem(nil), e.Items...)
	if cp.Items == nil {
		cp.Items = []ReleaseChangelogItem{}
	}
	return cp
}

func cloneReleaseChangelogEntries(entries []ReleaseChangelogEntry) []ReleaseChangelogEntry {
	if len(entries) == 0 {
		return nil
	}
	out := make([]ReleaseChangelogEntry, len(entries))
	for i, e := range entries {
		out[i] = cloneReleaseChangelogEntry(e)
	}
	return out
}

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
	cp.Releases = cloneReleaseChangelogEntries(embeddedChangelogData.Releases)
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

func cleanInlineMarkdown(raw string) string {
	s := changelogMDLinkRe.ReplaceAllString(raw, "$1")
	s = changelogBoldRe.ReplaceAllStringFunc(s, func(m string) string {
		trimmed := strings.TrimPrefix(strings.TrimSuffix(m, "**"), "**")
		trimmed = strings.TrimPrefix(strings.TrimSuffix(trimmed, "__"), "__")
		return trimmed
	})
	s = changelogInlineCodeRe.ReplaceAllString(s, "$1")
	return s
}

func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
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

func isChangelogASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

// stripSubsiteSemver strips both v-prefixed and bare 3-part semver strings (e.g. v2.5.10, 2.5.10)
// while preserving IPv4 / 4-part dotted addresses such as 127.0.0.1.
func stripSubsiteSemver(s string) string {
	locs := changelogSubsiteVerRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if start > 0 && (s[start-1] == '.' || isChangelogASCIIDigit(s[start-1])) {
			continue
		}
		if end < len(s) && (isChangelogASCIIDigit(s[end]) || (s[end] == '.' && end+1 < len(s) && isChangelogASCIIDigit(s[end+1]))) {
			continue
		}
		_, _ = b.WriteString(s[last:start])
		last = end
	}
	_, _ = b.WriteString(s[last:])
	return b.String()
}

func isChangelogEdgeTrimRune(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '·', '•', '-', '—', '–', ':', ';', '：', '；', '，', '、', '｜':
		return true
	default:
		return false
	}
}

func trimChangelogEdgePunctuation(s string) string {
	return strings.TrimFunc(s, isChangelogEdgeTrimRune)
}

func sanitizeChangelogText(raw string, maxRunes int, forSubsite bool) string {
	s := stripControlCharsAndTrim(cleanInlineMarkdown(stripChangelogBoilerplate(raw)))
	if s == "" {
		return ""
	}
	s = changelogHTMLTagRe.ReplaceAllString(s, " ")
	s = changelogURLRe.ReplaceAllString(s, "")
	s = changelogRepoRefRe.ReplaceAllString(s, "")
	s = changelogBracketPRRe.ReplaceAllString(s, " ")
	s = changelogPRSuffixRe.ReplaceAllString(s, "")
	s = changelogMigrationRe.ReplaceAllString(s, "")
	s = changelogLeadingIssueRe.ReplaceAllString(s, "")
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
	if forSubsite {
		s = stripSubsiteSemver(s)
	}
	s = changelogEmptyParensRe.ReplaceAllString(s, "")
	s = changelogMultiSpaceRe.ReplaceAllString(s, " ")
	s = trimChangelogEdgePunctuation(s)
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

func sanitizeChangelogTitle(rawTitle, version string, forSubsite bool) string {
	s := stripControlCharsAndTrim(rawTitle)
	if s == "" {
		return ""
	}
	// Strip redundant platform brand + version prefix such as "Sub2API 2.5.10" or "v2.5.10 - Title".
	s = changelogTitleBrandRe.ReplaceAllString(s, "")
	s = changelogTitleVerRe.ReplaceAllString(s, "")
	s = trimChangelogEdgePunctuation(strings.Trim(trimChangelogEdgePunctuation(s), "|"))
	if s == "" {
		return ""
	}
	if version != "" && (strings.EqualFold(s, version) || strings.EqualFold(s, "v"+version)) {
		return ""
	}
	return sanitizeChangelogText(s, releaseChangelogMaxTitleRune, forSubsite)
}

func sanitizeChangelogBody(rawBody string, forSubsite bool) string {
	normalized := strings.ReplaceAll(rawBody, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	kept := make([]string, 0, len(lines))
	inCodeFence := false
	skipSection := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCodeFence = !inCodeFence
			continue
		}
		if inCodeFence || trimmed == "" {
			continue
		}
		if changelogBoilerplateHeadingRe.MatchString(trimmed) {
			skipSection = true
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if _, ok := detectChangelogSectionCategory(trimmed); ok {
				skipSection = false
			}
			continue
		}
		if skipSection {
			continue
		}
		if trimmed == "---" || trimmed == "***" {
			if len(kept) > 0 {
				break
			}
			continue
		}
		if changelogBoilerplateLineRe.MatchString(trimmed) {
			continue
		}
		trimmed = changelogBulletPrefixRe.ReplaceAllString(trimmed, "")
		clean := sanitizeChangelogText(trimmed, releaseChangelogMaxDetailRune, forSubsite)
		if clean == "" {
			continue
		}
		kept = append(kept, clean)
	}
	if len(kept) == 0 {
		return ""
	}
	return truncateChangelogRunes(strings.Join(kept, "\n"), releaseChangelogMaxBodyRune)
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

func normalizeChangelogPublishedDate(raw string) string {
	s := stripControlCharsAndTrim(raw)
	if m := changelogDatePrefixRe.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	return sanitizeChangelogDate(s)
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

func detectChangelogSectionCategory(headingLine string) (string, bool) {
	cleaned := strings.TrimSpace(strings.TrimLeft(headingLine, "#"))
	lower := strings.ToLower(cleaned)
	switch {
	case strings.Contains(cleaned, "新功能"),
		strings.Contains(cleaned, "新增"),
		strings.Contains(lower, "feature"),
		strings.Contains(lower, "what's new"),
		strings.Contains(lower, "added"):
		return ReleaseChangelogCategoryFeature, true
	case strings.Contains(cleaned, "安全"),
		strings.Contains(lower, "security"):
		return ReleaseChangelogCategorySecurity, true
	case strings.Contains(cleaned, "修复"),
		strings.Contains(lower, "fix"),
		strings.Contains(lower, "bug"):
		return ReleaseChangelogCategoryFix, true
	case strings.Contains(cleaned, "优化"),
		strings.Contains(cleaned, "改进"),
		strings.Contains(cleaned, "性能"),
		strings.Contains(lower, "improv"),
		strings.Contains(lower, "perf"),
		strings.Contains(lower, "chang"),
		strings.Contains(lower, "enhanc"):
		return ReleaseChangelogCategoryImprovement, true
	default:
		return "", false
	}
}

func inferChangelogItemCategory(text string) string {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	switch {
	case strings.Contains(trimmed, "安全防护"),
		strings.Contains(trimmed, "安全加固"),
		strings.Contains(trimmed, "漏洞"),
		strings.Contains(trimmed, "防重放"),
		strings.Contains(lower, "ssrf"),
		strings.Contains(lower, "xss"),
		strings.Contains(lower, "security"):
		return ReleaseChangelogCategorySecurity
	case strings.HasPrefix(trimmed, "修复"),
		strings.HasPrefix(trimmed, "解决"),
		strings.HasPrefix(trimmed, "修正"),
		strings.HasPrefix(lower, "fix"),
		strings.HasPrefix(lower, "resolve"):
		return ReleaseChangelogCategoryFix
	case strings.HasPrefix(trimmed, "新增"),
		strings.HasPrefix(trimmed, "支持"),
		strings.HasPrefix(trimmed, "上线"),
		strings.HasPrefix(trimmed, "工作台新增"),
		strings.HasPrefix(trimmed, "运维大盘新增"),
		strings.HasPrefix(lower, "add"),
		strings.HasPrefix(lower, "feat"),
		strings.HasPrefix(lower, "support"),
		strings.HasPrefix(lower, "new "):
		return ReleaseChangelogCategoryFeature
	default:
		return ReleaseChangelogCategoryImprovement
	}
}

func splitChangelogBullet(text string) (title, detail string) {
	text = trimChangelogEdgePunctuation(text)
	if text == "" {
		return "", ""
	}
	// Split "标题：详细说明" or "Title: detail" when the leading headline is concise (2..40 runes).
	for _, sep := range []string{"：", ": "} {
		idx := strings.Index(text, sep)
		if idx <= 0 {
			continue
		}
		head := trimChangelogEdgePunctuation(text[:idx])
		tail := trimChangelogEdgePunctuation(text[idx+len(sep):])
		headRunes := utf8.RuneCountInString(head)
		if headRunes >= 2 && headRunes <= 40 && tail != "" {
			return head, tail
		}
	}
	return text, ""
}

// ParseGitHubReleaseToChangelogEntry parses a published non-draft GitHub Release into a
// sanitized ReleaseChangelogEntry (preserving main-site content before subsite filtering).
func ParseGitHubReleaseToChangelogEntry(rel *GitHubRelease) (ReleaseChangelogEntry, bool) {
	if rel == nil || rel.Draft || rel.Prerelease {
		return ReleaseChangelogEntry{}, false
	}
	version := sanitizeChangelogVersion(rel.TagName)
	publishedAt := normalizeChangelogPublishedDate(rel.PublishedAt)
	title := sanitizeChangelogTitle(rel.Name, version, false)

	normalized := strings.ReplaceAll(rel.Body, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var (
		items       []ReleaseChangelogItem
		introLines  []string
		bodyLines   []string
		sectionCat  string
		inCodeFence bool
		skipSection bool
	)

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCodeFence = !inCodeFence
			continue
		}
		if inCodeFence || trimmed == "" {
			continue
		}
		if changelogBoilerplateHeadingRe.MatchString(trimmed) {
			skipSection = true
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if cat, ok := detectChangelogSectionCategory(trimmed); ok {
				sectionCat = cat
				skipSection = false
			}
			continue
		}
		if skipSection {
			continue
		}
		if trimmed == "---" || trimmed == "***" {
			if len(items) > 0 || len(introLines) > 0 {
				break
			}
			continue
		}
		if changelogBoilerplateLineRe.MatchString(trimmed) {
			continue
		}

		isBullet := changelogBulletPrefixRe.MatchString(trimmed)
		if isBullet {
			bulletText := changelogBulletPrefixRe.ReplaceAllString(trimmed, "")
			clean := sanitizeChangelogText(bulletText, releaseChangelogMaxDetailRune, false)
			if clean == "" {
				continue
			}
			bodyLines = append(bodyLines, clean)
			if len(items) >= releaseChangelogMaxItems {
				continue
			}
			cat := sectionCat
			if cat == "" {
				cat = inferChangelogItemCategory(clean)
			}
			head, detail := splitChangelogBullet(clean)
			item := ReleaseChangelogItem{Category: cat}
			if containsCJK(clean) {
				item.TitleZH = truncateChangelogRunes(head, releaseChangelogMaxTitleRune)
				item.DetailZH = truncateChangelogRunes(detail, releaseChangelogMaxDetailRune)
			} else {
				item.TitleEN = truncateChangelogRunes(head, releaseChangelogMaxTitleRune)
				item.DetailEN = truncateChangelogRunes(detail, releaseChangelogMaxDetailRune)
			}
			items = append(items, item)
			continue
		}

		clean := sanitizeChangelogText(trimmed, releaseChangelogMaxSummaryRune, false)
		if clean == "" {
			continue
		}
		bodyLines = append(bodyLines, clean)
		if len(items) == 0 && sectionCat == "" {
			introLines = append(introLines, clean)
		} else if len(items) < releaseChangelogMaxItems {
			cat := sectionCat
			if cat == "" {
				cat = inferChangelogItemCategory(clean)
			}
			head, detail := splitChangelogBullet(clean)
			item := ReleaseChangelogItem{Category: cat}
			if containsCJK(clean) {
				item.TitleZH = truncateChangelogRunes(head, releaseChangelogMaxTitleRune)
				item.DetailZH = truncateChangelogRunes(detail, releaseChangelogMaxDetailRune)
			} else {
				item.TitleEN = truncateChangelogRunes(head, releaseChangelogMaxTitleRune)
				item.DetailEN = truncateChangelogRunes(detail, releaseChangelogMaxDetailRune)
			}
			items = append(items, item)
		}
	}

	entry := ReleaseChangelogEntry{
		Version:     version,
		Title:       title,
		PublishedAt: publishedAt,
		Items:       items,
	}
	if entry.Items == nil {
		entry.Items = []ReleaseChangelogItem{}
	}
	if len(introLines) > 0 {
		intro := truncateChangelogRunes(strings.Join(introLines, " "), releaseChangelogMaxSummaryRune)
		if containsCJK(intro) {
			entry.SummaryZH = intro
		} else {
			entry.SummaryEN = intro
		}
	}
	if len(entry.Items) == 0 && len(bodyLines) > 0 {
		entry.Body = truncateChangelogRunes(strings.Join(bodyLines, "\n"), releaseChangelogMaxBodyRune)
	}
	hasContent := len(entry.Items) > 0 || entry.SummaryZH != "" || entry.SummaryEN != "" || entry.Body != ""
	return entry, hasContent
}

func sanitizeChangelogItems(rawItems []ReleaseChangelogItem, forSubsite bool) []ReleaseChangelogItem {
	out := make([]ReleaseChangelogItem, 0, len(rawItems))
	for _, item := range rawItems {
		if len(out) >= releaseChangelogMaxItems {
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
		out = append(out, clean)
	}
	return out
}

func sanitizeChangelogEntry(raw ReleaseChangelogEntry, forSubsite bool) (ReleaseChangelogEntry, bool) {
	out := ReleaseChangelogEntry{
		PublishedAt: sanitizeChangelogDate(raw.PublishedAt),
		Items:       sanitizeChangelogItems(raw.Items, forSubsite),
	}
	rawVer := sanitizeChangelogVersion(raw.Version)
	if !forSubsite {
		out.Version = rawVer
	}
	out.Title = sanitizeChangelogTitle(raw.Title, rawVer, forSubsite)
	out.SummaryZH = sanitizeChangelogText(raw.SummaryZH, releaseChangelogMaxSummaryRune, forSubsite)
	out.SummaryEN = sanitizeChangelogText(raw.SummaryEN, releaseChangelogMaxSummaryRune, forSubsite)
	if forSubsite {
		if (strings.TrimSpace(raw.SummaryZH) != "" && out.SummaryZH == "") ||
			(strings.TrimSpace(raw.SummaryEN) != "" && out.SummaryEN == "") {
			out.SummaryZH = ""
			out.SummaryEN = ""
		}
	}
	if len(out.Items) == 0 {
		out.Body = sanitizeChangelogBody(raw.Body, forSubsite)
	}

	hasContent := len(out.Items) > 0 || out.SummaryZH != "" || out.SummaryEN != "" || out.Body != "" || out.Title != ""
	return out, hasContent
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
	if forSubsite {
		if (strings.TrimSpace(raw.SummaryZH) != "" && out.SummaryZH == "") ||
			(strings.TrimSpace(raw.SummaryEN) != "" && out.SummaryEN == "") {
			out.SummaryZH = ""
			out.SummaryEN = ""
		}
	}
	out.Items = sanitizeChangelogItems(raw.Items, forSubsite)

	if len(raw.Releases) > 0 {
		releases := make([]ReleaseChangelogEntry, 0, len(raw.Releases))
		for _, entry := range raw.Releases {
			if len(releases) >= releaseChangelogMaxReleases {
				break
			}
			cleanEntry, ok := sanitizeChangelogEntry(entry, forSubsite)
			if !ok {
				continue
			}
			releases = append(releases, cleanEntry)
		}
		if len(releases) > 0 {
			out.Releases = releases
		}
	}

	// Keep top-level fields and Releases array mutually consistent for backward compatibility.
	hasTopLevel := out.SummaryZH != "" || out.SummaryEN != "" || len(out.Items) > 0
	if len(out.Releases) == 0 && hasTopLevel {
		out.Releases = []ReleaseChangelogEntry{
			{
				Version:     out.Version,
				PublishedAt: out.PublishedAt,
				SummaryZH:   out.SummaryZH,
				SummaryEN:   out.SummaryEN,
				Items:       append([]ReleaseChangelogItem(nil), out.Items...),
			},
		}
	} else if len(out.Releases) > 0 && !hasTopLevel {
		latest := out.Releases[0]
		if !forSubsite && out.Version == "" {
			out.Version = latest.Version
		}
		if latest.PublishedAt != "" {
			out.PublishedAt = latest.PublishedAt
		}
		out.SummaryZH = latest.SummaryZH
		out.SummaryEN = latest.SummaryEN
		out.Items = append([]ReleaseChangelogItem(nil), latest.Items...)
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
	if len(parsed.Releases) > releaseChangelogMaxReleases {
		return nil, infraerrors.BadRequest(
			"INVALID_RELEASE_CHANGELOG",
			fmt.Sprintf("release_changelog supports at most %d releases", releaseChangelogMaxReleases),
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

func (s *SettingService) loadCachedGitHubReleaseHistory(ctx context.Context) []ReleaseChangelogEntry {
	if s == nil || s.githubReleaseClient == nil {
		return nil
	}
	now := time.Now()
	if cached, ok := s.releaseChangelogHistoryCache.Load().(*cachedReleaseChangelogHistory); ok && cached != nil && now.Before(cached.expiresAt) {
		return cloneReleaseChangelogEntries(cached.releases)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	ch := s.releaseChangelogHistorySF.DoChan("github_release_changelog_history", func() (any, error) {
		if cached, ok := s.releaseChangelogHistoryCache.Load().(*cachedReleaseChangelogHistory); ok && cached != nil && time.Now().Before(cached.expiresAt) {
			return cloneReleaseChangelogEntries(cached.releases), nil
		}
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseChangelogGitHubTimeout)
		defer cancel()

		rawReleases, err := s.githubReleaseClient.FetchRecentReleases(fetchCtx, githubRepo, releaseChangelogGitHubFetchLimit)
		if err != nil {
			var stale []ReleaseChangelogEntry
			if cached, ok := s.releaseChangelogHistoryCache.Load().(*cachedReleaseChangelogHistory); ok && cached != nil {
				stale = cloneReleaseChangelogEntries(cached.releases)
			}
			s.releaseChangelogHistoryCache.Store(&cachedReleaseChangelogHistory{
				releases:  stale,
				expiresAt: time.Now().Add(releaseChangelogFailureBackoff),
			})
			return stale, err
		}

		entries := make([]ReleaseChangelogEntry, 0, releaseChangelogMaxReleases)
		seenVersions := make(map[string]struct{}, len(rawReleases))
		for _, rel := range rawReleases {
			if len(entries) >= releaseChangelogMaxReleases {
				break
			}
			entry, ok := ParseGitHubReleaseToChangelogEntry(rel)
			if !ok {
				continue
			}
			if entry.Version != "" {
				if _, dup := seenVersions[entry.Version]; dup {
					continue
				}
				seenVersions[entry.Version] = struct{}{}
			}
			entries = append(entries, entry)
		}

		s.releaseChangelogHistoryCache.Store(&cachedReleaseChangelogHistory{
			releases:  cloneReleaseChangelogEntries(entries),
			expiresAt: time.Now().Add(releaseChangelogCacheTTL),
		})
		return entries, nil
	})

	select {
	case <-ctx.Done():
		if cached, ok := s.releaseChangelogHistoryCache.Load().(*cachedReleaseChangelogHistory); ok && cached != nil {
			return cloneReleaseChangelogEntries(cached.releases)
		}
		return nil
	case res := <-ch:
		entries, _ := res.Val.([]ReleaseChangelogEntry)
		return cloneReleaseChangelogEntries(entries)
	}
}

// GetReleaseChangelog returns the sanitized in-app release changelog and historical releases list
// for the current request context.
// Active subsite hosts always receive a zero-trace white-label payload with Version omitted.
func (s *SettingService) GetReleaseChangelog(ctx context.Context, buildVersion string) *ReleaseChangelog {
	tenant, hasTenant := SubsiteTenantFromContext(ctx)
	forSubsite := hasTenant && tenant != nil && tenant.IsActive()

	var override *ReleaseChangelog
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
				override = parsed
			}
		} else if err != nil && !errors.Is(err, ErrSettingNotFound) {
			// Best-effort fallback when DB read fails or times out.
			override = nil
		}
	}

	effectiveVer := strings.TrimSpace(buildVersion)
	if effectiveVer == "" && s != nil {
		effectiveVer = strings.TrimSpace(s.version)
	}
	cleanEffectiveVer := sanitizeChangelogVersion(effectiveVer)

	var githubHistory []ReleaseChangelogEntry
	if override == nil || len(override.Releases) <= 1 {
		githubHistory = s.loadCachedGitHubReleaseHistory(ctx)
	}

	var source *ReleaseChangelog
	usedGitHubHistory := false
	switch {
	case override != nil:
		source = override
		// When an admin configures a single-release override and live GitHub history is available,
		// append older releases below the pinned override so users can still browse history.
		if len(source.Releases) <= 1 && len(githubHistory) > 0 {
			combined := make([]ReleaseChangelogEntry, 0, releaseChangelogMaxReleases)
			overrideVer := sanitizeChangelogVersion(source.Version)
			if len(source.Releases) == 1 {
				combined = append(combined, cloneReleaseChangelogEntry(source.Releases[0]))
				if overrideVer == "" {
					overrideVer = sanitizeChangelogVersion(source.Releases[0].Version)
				}
			}
			if overrideVer == "" {
				overrideVer = cleanEffectiveVer
			}
			for _, hist := range githubHistory {
				if len(combined) >= releaseChangelogMaxReleases {
					break
				}
				if overrideVer != "" && hist.Version == overrideVer {
					continue
				}
				combined = append(combined, hist)
			}
			source.Releases = combined
		}
	case len(githubHistory) > 0:
		usedGitHubHistory = true
		source = &ReleaseChangelog{
			Version:     githubHistory[0].Version,
			PublishedAt: githubHistory[0].PublishedAt,
			SummaryZH:   githubHistory[0].SummaryZH,
			SummaryEN:   githubHistory[0].SummaryEN,
			Items:       append([]ReleaseChangelogItem(nil), githubHistory[0].Items...),
			Releases:    githubHistory,
		}
	default:
		source = defaultEmbeddedReleaseChangelog()
	}

	sanitized := SanitizeReleaseChangelog(source, forSubsite)
	// If live GitHub releases were completely filtered out on a subsite host, fall back to
	// white-label-clean embedded notes so subsite users never see an empty modal.
	if forSubsite && usedGitHubHistory && len(sanitized.Releases) == 0 && len(sanitized.Items) == 0 {
		sanitized = SanitizeReleaseChangelog(defaultEmbeddedReleaseChangelog(), true)
	}

	if !forSubsite {
		if sanitized.Version == "" && cleanEffectiveVer != "" {
			sanitized.Version = cleanEffectiveVer
		}
		if len(sanitized.Releases) > 0 && sanitized.Releases[0].Version == "" && sanitized.Version != "" {
			sanitized.Releases[0].Version = sanitized.Version
		}
	} else {
		sanitized.Version = ""
		for i := range sanitized.Releases {
			sanitized.Releases[i].Version = ""
		}
	}
	return sanitized
}
