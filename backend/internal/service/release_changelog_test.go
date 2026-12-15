//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"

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
