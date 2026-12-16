//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSanitizeReleaseChangelog_MainAndSubsiteIsolation(t *testing.T) {
	raw := &ReleaseChangelog{
		Version:     "v2.5.6",
		PublishedAt: "2026-12-15",
		SummaryZH:   "本次发布优化控制台速度，详见 https://github.com/kiss-kedaya/sub2api/releases/tag/v2.5.6 (#1072, @alice) 4e0994ca",
		SummaryEN:   "Faster console loading and cleaner UI (#1072) https://github.com/kiss-kedaya/sub2api commit 9a1b2c3d",
		Items: []ReleaseChangelogItem{
			{
				Category: "feat",
				TitleZH:  "支持工作台内置更新日志（#1072）",
				TitleEN:  "Added in-app release changelog (#1072)",
				DetailZH: "刷新前可预览变更，提交 a1b2c3d4 已合入",
				DetailEN: "Preview release notes before reloading commit a1b2c3d4",
			},
			{
				Category: "fix",
				TitleZH:  "修复分站与主站域名隔离问题",
				TitleEN:  "Fix subsite and main-site domain isolation on kedaya.ai",
				DetailZH: "不再泄露 sub2api 内部信息",
				DetailEN: "Prevent sub2api internal metadata leaks",
			},
			{
				Category: "security",
				TitleZH:  "增强两步验证会话校验",
				TitleEN:  "Hardened 2FA session validation",
			},
		},
	}

	mainClean := SanitizeReleaseChangelog(raw, false)
	require.Equal(t, "2.5.6", mainClean.Version)
	require.Equal(t, "2026-12-15", mainClean.PublishedAt)
	require.NotContains(t, mainClean.SummaryZH, "github.com")
	require.NotContains(t, mainClean.SummaryZH, "#1072")
	require.NotContains(t, mainClean.SummaryZH, "@alice")
	require.NotContains(t, mainClean.SummaryZH, "4e0994ca")
	require.NotContains(t, mainClean.SummaryEN, "9a1b2c3d")
	require.GreaterOrEqual(t, len(mainClean.Items), 2)
	require.Equal(t, ReleaseChangelogCategoryFeature, mainClean.Items[0].Category)
	require.Equal(t, "支持工作台内置更新日志", mainClean.Items[0].TitleZH)
	require.Equal(t, "Added in-app release changelog", mainClean.Items[0].TitleEN)

	subClean := SanitizeReleaseChangelog(raw, true)
	require.Empty(t, subClean.Version, "subsite changelog must omit platform version")
	require.Equal(t, "2026-12-15", subClean.PublishedAt)
	// Subsite must drop the subsite/main-site/kedaya/sub2api item completely.
	require.Len(t, subClean.Items, 2)
	blob, err := json.Marshal(subClean)
	require.NoError(t, err)
	body := string(blob)
	for _, forbidden := range []string{"github", "sub2api", "kedaya", "subsite", "分站", "主站", "2.5.6", "#1072", "a1b2c3d4"} {
		require.NotContains(t, body, forbidden)
	}
}

func TestDefaultEmbeddedReleaseChangelog_IsWhiteLabelClean(t *testing.T) {
	var nilSvc *SettingService
	mainLog := nilSvc.GetReleaseChangelog(context.Background(), "2.5.5")
	require.Equal(t, "2.5.5", mainLog.Version)
	require.NotEmpty(t, mainLog.Items)

	subCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
		ID:           42,
		Status:       SubsiteStatusActive,
		Domain:       "partner.example.net",
		DomainStatus: SubsiteDomainStatusActive,
	})
	subLog := nilSvc.GetReleaseChangelog(subCtx, "2.5.5")
	require.Empty(t, subLog.Version)
	require.Equal(t, len(mainLog.Items), len(subLog.Items), "embedded changelog items must all be white-label neutral")
	require.GreaterOrEqual(t, len(mainLog.Releases), 5, "embedded changelog should provide multi-release history")
	require.Equal(t, len(mainLog.Releases), len(subLog.Releases), "embedded historical releases must all be white-label neutral")
	for _, rel := range subLog.Releases {
		require.Empty(t, rel.Version, "subsite historical releases must omit platform version")
	}
}

func TestParseReleaseChangelogSetting_ValidationAndOverride(t *testing.T) {
	parsed, err := ParseReleaseChangelogSetting("")
	require.NoError(t, err)
	require.Nil(t, parsed)

	_, err = ParseReleaseChangelogSetting("{not-json")
	require.Error(t, err)

	override := `{"published_at":"2026-12-16","summary_zh":"热修发布","summary_en":"Hotfix release","items":[{"category":"fix","title_zh":"修复统计显示","title_en":"Fix usage chart"}]}`
	norm, err := NormalizeReleaseChangelogSettingJSON(override)
	require.NoError(t, err)
	require.Contains(t, norm, `"修复统计显示"`)
	require.Contains(t, norm, `"Fix usage chart"`)
}

func TestSanitizeReleaseChangelog_StripsReleaseBoilerplateAndTagline(t *testing.T) {
	raw := &ReleaseChangelog{
		Version:     "v2.5.6",
		PublishedAt: "2026-12-15",
		SummaryZH: "> AI API Gateway Platform - 将 AI 订阅配额分发和管理\n\n" +
			"本次更新优化了充值入口和稳定性（#1186，迁移 484）。\n\n---\n\n## 📥 Installation\n```bash\ncurl -sSL https://raw.githubusercontent.com/kiss-kedaya/sub2api/main/deploy/install.sh | sudo bash\n```\nDownload `sub2api_2.5.6_linux_amd64.tar.gz` and `checksums.txt`\n## 📚 Documentation\n- [GitHub Repository](https://github.com/kiss-kedaya/sub2api)",
		SummaryEN: "> AI API Gateway Platform\nUnified recharge entry and stability improvements (#1186).\n---\n## Installation\ndocker pull ghcr.io/kiss-kedaya/sub2api:2.5.6",
		Items: []ReleaseChangelogItem{
			{
				Category: "feature",
				TitleZH:  "侧边栏充值入口合并（#1191，迁移 486）",
				TitleEN:  "Unified sidebar recharge entry (#1191)",
				DetailZH: "> AI API Gateway Platform - 将 AI 订阅配额分发和管理\n点开「在线充值」后可自由切换充值方式。\n## 📚 Documentation\n- [Installation Guide](https://example.com)",
				DetailEN: "Switch top-up channels in one place.\ndocker pull ghcr.io/example/app:latest",
			},
			{
				Category: "improvement",
				TitleZH:  "> AI API Gateway Platform - 将 AI 订阅配额分发和管理",
				TitleEN:  "docker pull ghcr.io/example/app:latest",
			},
		},
	}

	cleaned := SanitizeReleaseChangelog(raw, false)
	require.Equal(t, "本次更新优化了充值入口和稳定性。", cleaned.SummaryZH)
	require.Equal(t, "Unified recharge entry and stability improvements.", cleaned.SummaryEN)
	require.Len(t, cleaned.Items, 1)
	require.Equal(t, "侧边栏充值入口合并", cleaned.Items[0].TitleZH)
	require.Equal(t, "Unified sidebar recharge entry", cleaned.Items[0].TitleEN)
	require.Equal(t, "点开「在线充值」后可自由切换充值方式。", cleaned.Items[0].DetailZH)
	require.Equal(t, "Switch top-up channels in one place.", cleaned.Items[0].DetailEN)

	blob, err := json.Marshal(cleaned)
	require.NoError(t, err)
	body := string(blob)
	for _, noise := range []string{"AI API Gateway Platform", "将 AI 订阅配额分发和管理", "Installation", "Documentation", "docker pull", "checksums.txt", "迁移 484", "迁移 486", "#1186", "#1191"} {
		require.NotContains(t, body, noise)
	}
}

type changelogGitHubClientStub struct {
	releases []*GitHubRelease
	err      error
	calls    int
}

func (s *changelogGitHubClientStub) FetchLatestRelease(context.Context, string) (*GitHubRelease, error) {
	return nil, nil
}

func (s *changelogGitHubClientStub) FetchRecentReleases(_ context.Context, _ string, _ int) ([]*GitHubRelease, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.releases, nil
}

func (s *changelogGitHubClientStub) DownloadFile(context.Context, string, string, int64) error {
	return nil
}

func (s *changelogGitHubClientStub) FetchChecksumFile(context.Context, string) ([]byte, error) {
	return nil, nil
}

func TestGetReleaseChangelog_HistoricalGitHubReleasesCacheAndSubsiteIsolation(t *testing.T) {
	t.Run("parses up to 20 published non-draft releases, caches result, and enforces subsite zero-trace", func(t *testing.T) {
		releases := []*GitHubRelease{
			{
				TagName:     "v2.5.99-draft",
				Name:        "Draft",
				Body:        "- 草稿内容",
				PublishedAt: "2026-12-16T08:00:00Z",
				Draft:       true,
			},
			{
				TagName:     "v2.5.98-rc.1",
				Name:        "RC",
				Body:        "- 预发布内容",
				PublishedAt: "2026-12-16T07:00:00Z",
				Prerelease:  true,
			},
			{
				TagName:     "v2.5.10",
				Name:        "Sub2API 2.5.10",
				PublishedAt: "2026-12-15T21:18:41Z",
				Body:        "## 新功能\n\n- 更新日志列表：支持查看历史版本更新说明（#1202）\n- 分站泛域名：支持分站主站一键绑定\n\n## 修复\n\n- 修复计费精度截断问题\n\n## 升级提醒\n\n- 请先备份数据库并执行迁移检查\n",
			},
			{
				TagName:     "v2.5.9",
				Name:        "Sub2API 2.5.9 - 分站专属补丁",
				PublishedAt: "2026-12-15T18:00:00Z",
				Body:        "- 强化分站资金与主站账务隔离\n",
			},
		}
		for i := 8; i >= 0; i-- {
			releases = append(releases, &GitHubRelease{
				TagName:     fmt.Sprintf("v2.5.%d", i),
				Name:        fmt.Sprintf("Sub2API 2.5.%d", i),
				PublishedAt: "2026-12-14T10:00:00Z",
				Body:        fmt.Sprintf("- 优化控制台体验与稳定性 批次%d\n", i),
			})
		}
		for i := 65; i >= 50; i-- {
			releases = append(releases, &GitHubRelease{
				TagName:     fmt.Sprintf("v2.4.%d", i),
				Name:        fmt.Sprintf("Sub2API 2.4.%d", i),
				PublishedAt: "2026-12-13T10:00:00Z",
				Body:        fmt.Sprintf("- 修复日常细节问题 批次%d\n", i),
			})
		}

		stub := &changelogGitHubClientStub{releases: releases}
		svc := NewSettingService(nil, &config.Config{})
		svc.SetGitHubReleaseClient(stub)

		mainLog := svc.GetReleaseChangelog(context.Background(), "2.5.10")
		require.Equal(t, 1, stub.calls)
		require.Equal(t, "2.5.10", mainLog.Version)
		require.Equal(t, "2026-12-15", mainLog.PublishedAt)
		require.Len(t, mainLog.Releases, releaseChangelogMaxReleases)
		require.Equal(t, "2.5.10", mainLog.Releases[0].Version)
		require.Empty(t, mainLog.Releases[0].Title, "redundant 'Sub2API 2.5.10' title must be stripped")
		require.Len(t, mainLog.Releases[0].Items, 3)
		require.Equal(t, ReleaseChangelogCategoryFeature, mainLog.Releases[0].Items[0].Category)
		require.Equal(t, "更新日志列表", mainLog.Releases[0].Items[0].TitleZH)
		require.Equal(t, "支持查看历史版本更新说明", mainLog.Releases[0].Items[0].DetailZH)
		require.NotContains(t, mainLog.Releases[0].Body, "备份数据库")
		require.NotContains(t, mainLog.Releases[0].Body, "#1202")

		// Second call hits the 15-minute cache instead of calling GitHub again.
		subCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
			ID:           99,
			Status:       SubsiteStatusActive,
			Domain:       "partner.example.net",
			DomainStatus: SubsiteDomainStatusActive,
		})
		subLog := svc.GetReleaseChangelog(subCtx, "2.5.10")
		require.Equal(t, 1, stub.calls, "cached GitHub releases should be reused across main and subsite calls")
		require.Empty(t, subLog.Version)
		// Subsite-only release v2.5.9 must be dropped completely, leaving 19 clean releases.
		require.Len(t, subLog.Releases, releaseChangelogMaxReleases-1)
		require.Len(t, subLog.Releases[0].Items, 2)

		blob, err := json.Marshal(subLog)
		require.NoError(t, err)
		body := string(blob)
		for _, forbidden := range []string{`"version"`, "Sub2API", "sub2api", "2.5.10", "2.5.9", "分站", "主站", "github", "#1202"} {
			require.NotContains(t, body, forbidden)
		}
	})

	t.Run("falls back to embedded multi-release notes when GitHub API errors", func(t *testing.T) {
		stub := &changelogGitHubClientStub{err: errors.New("github timeout")}
		svc := NewSettingService(nil, &config.Config{})
		svc.SetGitHubReleaseClient(stub)

		log := svc.GetReleaseChangelog(context.Background(), "2.5.10")
		require.Equal(t, 1, stub.calls)
		require.Equal(t, "2.5.10", log.Version)
		require.GreaterOrEqual(t, len(log.Releases), 5)
		require.NotEmpty(t, log.Items)
	})
}
