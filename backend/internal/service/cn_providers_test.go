//go:build unit

package service

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

func parseKimiUsageTiers(body []byte) []CNQuotaTier {
	tiers, _ := parseKimiUsageTiersDetailed(body)
	return tiers
}

// TestCNExtraKey 验证 provider 维度的 Extra 快照键由前缀 + 后缀拼接。
func TestCNExtraKey(t *testing.T) {
	t.Parallel()
	require.Equal(t, "kimi_5h_used_percent", cnExtraKey(PlatformKimi, cnExtraSuffix5hUsed))
	require.Equal(t, "zhipu_weekly_reset_at", cnExtraKey(PlatformZhipu, cnExtraSuffixWeeklyReset))
	require.Equal(t, "deepseek_balance", cnExtraKey(PlatformDeepseek, cnBalanceExtraSuffixBalance))
}

// TestCNParseF64 兼容 JSON 数值与字符串（cc-switch 与上游字段类型不一致）。
func TestCNParseF64(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  any
		want float64
		ok   bool
	}{
		{"float64", float64(12.5), 12.5, true},
		{"int", 100, 100, true},
		{"numeric string", "33.3", 33.3, true},
		{"trim string", "  7  ", 7, true},
		{"non-numeric string", "abc", 0, false},
		{"nil", nil, 0, false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := cnParseF64(tc.raw)
			require.Equal(t, tc.ok, ok)
			if ok {
				require.InDelta(t, tc.want, got, 1e-9)
			}
		})
	}
}

// TestCNMillisToRFC3339 秒级（<1e12）按秒、毫秒级按毫秒处理；非正返回空串。
func TestCNMillisToRFC3339(t *testing.T) {
	t.Parallel()
	// 1700000000 秒 = 1700000000000 毫秒
	want := time.UnixMilli(1700000000000).UTC().Format(time.RFC3339)
	require.Equal(t, want, cnMillisToRFC3339(1700000000))    // 秒级
	require.Equal(t, want, cnMillisToRFC3339(1700000000000)) // 毫秒级
	require.Equal(t, "", cnMillisToRFC3339(0))               // 非正
	require.Equal(t, "", cnMillisToRFC3339(-1))
}

// TestCnnormalizeResetTime 覆盖 ISO8601 字符串 / 数字（秒、毫秒）/ 非法输入。
func TestCnnormalizeResetTime(t *testing.T) {
	t.Parallel()
	// ISO8601 字符串归一化为 RFC3339（UTC）。
	require.Equal(t, "2026-08-14T10:00:00Z", cnNormalizeResetTime("2026-08-14T10:00:00Z"))
	// 毫秒级 float64。
	require.Equal(t,
		time.UnixMilli(1700000000000).UTC().Format(time.RFC3339),
		cnNormalizeResetTime(float64(1700000000000)))
	// 非法字符串。
	require.Equal(t, "", cnNormalizeResetTime("not-a-time"))
	require.Equal(t, "", cnNormalizeResetTime(""))
}

// TestParseKimiUsageTiers 验证 Kimi For Coding /usages 解析：
//   - 首个 limits[].detail → 5h 桶，utilization=(limit-remaining)/limit*100
//   - usage → weekly 桶
//   - 仅取首个 detail（多个 detail 时不应重复产出 5h）
func TestParseKimiUsageTiers(t *testing.T) {
	t.Parallel()
	body := []byte(`{
		"limits": [
			{"name": "5h", "detail": {"limit": 1000, "remaining": 600, "resetTime": "2026-08-14T15:00:00Z"}},
			{"name": "ignored-second-detail", "detail": {"limit": 999, "remaining": 0, "resetTime": "2026-08-14T20:00:00Z"}}
		],
		"usage": {"limit": 10000, "remaining": 4000, "resetTime": "2026-08-18T00:00:00Z"}
	}`)
	tiers := parseKimiUsageTiers(body)
	require.Len(t, tiers, 2)
	require.Equal(t, "5h", tiers[0].Window)
	require.InDelta(t, 40.0, tiers[0].UsedPercent, 1e-9) // (1000-600)/1000*100
	require.Equal(t, "2026-08-14T15:00:00Z", tiers[0].ResetAt)
	require.Equal(t, "weekly", tiers[1].Window)
	require.InDelta(t, 60.0, tiers[1].UsedPercent, 1e-9) // (10000-4000)/10000*100
	require.Equal(t, "2026-08-18T00:00:00Z", tiers[1].ResetAt)
}

// TestParseKimiUsageTiers_LimitZero limit=0 无法计算利用率：不能产出「已用 0%」伪窗口。
func TestParseKimiUsageTiers_LimitZero(t *testing.T) {
	t.Parallel()
	body := []byte(`{"limits":[{"detail":{"limit":0,"remaining":0,"resetTime":"2026-08-14T15:00:00Z"}}]}`)
	tiers := parseKimiUsageTiers(body)
	require.Len(t, tiers, 0)
}

// TestParseKimiUsageTiers_InvalidWindowPreservesOldSnapshot 验证 Kimi 窗口字段非法时
// 不清旧快照（防止 99% 已用窗口被畸形报文误清），真正缺席的窗口才清 nil。
func TestParseKimiUsageTiers_InvalidWindowPreservesOldSnapshot(t *testing.T) {
	t.Parallel()
	// 5h 合法、weekly 真正缺席、monthly 的 limit_month_total 非法（used_ratio 越界）。
	body := []byte(`{
		"usages": {
			"limit_5h": {"used_ratio": 0.25, "reset_time": "2026-11-20T15:00:00Z"},
			"limit_month_total": {"used_ratio": 150, "reset_time": "2026-11-25T00:00:00Z"}
		}
	}`)
	tiers, invalid := parseKimiUsageTiersDetailed(body)
	require.Len(t, tiers, 1)
	require.Equal(t, "5h", tiers[0].Window)
	require.True(t, invalid["monthly"], "invalid monthly window must be flagged to preserve previous snapshot")
	require.False(t, invalid["weekly"], "omitted weekly window must not be flagged invalid")

	updates := cnQuotaExtraUpdates(PlatformKimi, tiers, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	clearAbsentCNQuotaWindows(PlatformKimi, tiers, invalid, updates)

	// 缺席的 weekly 被清成 nil，非法的 monthly 键不在 updates 中（保留旧 99% 快照）。
	_, hasWeeklyClear := updates["kimi_weekly_used_percent"]
	require.True(t, hasWeeklyClear)
	require.Nil(t, updates["kimi_weekly_used_percent"])
	_, hasMonthlyTouch := updates["kimi_monthly_used_percent"]
	require.False(t, hasMonthlyTouch, "invalid monthly window must not wipe previous monthly snapshot")
	_, hasMonthlyResetTouch := updates["kimi_monthly_reset_at"]
	require.False(t, hasMonthlyResetTouch)
}

// TestParseKimiUsageTiers_MonthlySubwindowPairing 验证 limit_month_total 与 limit_month_code
// 保持各自 (usage, reset) 成对，不会把高使用率错配成低使用率的更晚 reset；同高水位时才取较晚 reset。
func TestParseKimiUsageTiers_MonthlySubwindowPairing(t *testing.T) {
	t.Parallel()
	// total 95% (Nov 20) vs code 10% (Nov 30) -> 保留 total 的 (95%, Nov 20)。
	asymmetric := []byte(`{
		"usages": {
			"limit_month_total": {"used_ratio": 0.95, "reset_time": "2026-11-20T00:00:00Z"},
			"limit_month_code": {"used_ratio": 0.10, "reset_time": "2026-11-30T00:00:00Z"}
		}
	}`)
	tiers := parseKimiUsageTiers(asymmetric)
	require.Len(t, tiers, 1)
	require.Equal(t, "monthly", tiers[0].Window)
	require.InDelta(t, 95.0, tiers[0].UsedPercent, 1e-9)
	require.Equal(t, "2026-11-20T00:00:00Z", tiers[0].ResetAt)

	// 同高水位（两者皆 100%）：取较晚的 reset（Nov 30）。
	tied := []byte(`{
		"usages": {
			"limit_month_total": {"used_ratio": 1.0, "reset_time": "2026-11-20T00:00:00Z"},
			"limit_month_code": {"used_ratio": 1.0, "reset_time": "2026-11-30T00:00:00Z"}
		}
	}`)
	tiersTied := parseKimiUsageTiers(tied)
	require.Len(t, tiersTied, 1)
	require.InDelta(t, 100.0, tiersTied[0].UsedPercent, 1e-9)
	require.Equal(t, "2026-11-30T00:00:00Z", tiersTied[0].ResetAt)
}

// TestParseZhipuTokenTiers_UnitClassification 显式 unit（3=5h / 6=weekly）优先分类，
// 不能被 reset 时间排序覆盖（周期末尾周窗口会更早重置）。
func TestParseZhipuTokenTiers_UnitClassification(t *testing.T) {
	t.Parallel()
	// weekly 的 nextResetTime 早于 5h（模拟周期末尾），但 unit 必须胜出。
	data := gjson.Parse(`{
		"limits": [
			{"type":"TOKENS_LIMIT","unit":6,"percentage":70,"nextResetTime":1700000000000},
			{"type":"TOKENS_LIMIT","unit":3,"percentage":20,"nextResetTime":1700000099999}
		]
	}`)
	tiers := parseZhipuTokenTiers(data)
	require.Len(t, tiers, 2)
	require.Equal(t, "5h", tiers[0].Window)
	require.InDelta(t, 20.0, tiers[0].UsedPercent, 1e-9)
	require.Equal(t, "weekly", tiers[1].Window)
	require.InDelta(t, 70.0, tiers[1].UsedPercent, 1e-9)
}

// TestParseZhipuTokenTiers_SingleTierOldPlan 老套餐仅回 1 条 → 降级为仅 5h。
func TestParseZhipuTokenTiers_SingleTierOldPlan(t *testing.T) {
	t.Parallel()
	data := gjson.Parse(`{"limits":[{"type":"TOKENS_LIMIT","unit":3,"percentage":15,"nextResetTime":1700000000000}]}`)
	tiers := parseZhipuTokenTiers(data)
	require.Len(t, tiers, 1)
	require.Equal(t, "5h", tiers[0].Window)
}

// TestParseZhipuTokenTiers_FallbackHeuristic unit 缺失时：无 reset 的条目优先归 5h，
// 其余按 reset 升序填入剩余槽位。
func TestParseZhipuTokenTiers_FallbackHeuristic(t *testing.T) {
	t.Parallel()
	// 无 unit：A 无 reset、B 有 reset。A 先填 5h，B 填 weekly。
	data := gjson.Parse(`{
		"limits": [
			{"type":"TOKENS_LIMIT","percentage":50,"nextResetTime":1700000000000},
			{"type":"TOKENS_LIMIT","percentage":10}
		]
	}`)
	tiers := parseZhipuTokenTiers(data)
	require.Len(t, tiers, 2)
	require.Equal(t, "5h", tiers[0].Window)
	require.InDelta(t, 10.0, tiers[0].UsedPercent, 1e-9) // 无 reset 优先 5h
	require.Equal(t, "weekly", tiers[1].Window)
	require.InDelta(t, 50.0, tiers[1].UsedPercent, 1e-9)
}

// TestParseZhipuTokenTiers_IgnoresNonTokenEntries 非 TOKENS_LIMIT/CREDIT_LIMIT 条目跳过。
func TestParseZhipuTokenTiers_IgnoresNonTokenEntries(t *testing.T) {
	t.Parallel()
	data := gjson.Parse(`{"limits":[{"type":"OTHER_LIMIT","unit":3,"percentage":99}]}`)
	require.Empty(t, parseZhipuTokenTiers(data))
}

// TestCNQuotaExtraUpdates 验证 tier 列表落 Extra 快照键的 provider 前缀与窗口映射。
func TestCNQuotaExtraUpdates(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 14, 0, 0, 0, 0, time.UTC)
	tiers := []CNQuotaTier{
		{Window: "5h", UsedPercent: 40, ResetAt: "2026-08-14T15:00:00Z"},
		{Window: "weekly", UsedPercent: 60, ResetAt: "2026-08-18T00:00:00Z"},
	}
	updates := cnQuotaExtraUpdates(PlatformKimi, tiers, now)
	require.Equal(t, 40.0, updates["kimi_5h_used_percent"])
	require.Equal(t, "2026-08-14T15:00:00Z", updates["kimi_5h_reset_at"])
	require.Equal(t, 60.0, updates["kimi_weekly_used_percent"])
	require.Equal(t, "2026-08-18T00:00:00Z", updates["kimi_weekly_reset_at"])
	require.Equal(t, now.Format(time.RFC3339), updates["kimi_usage_updated_at"])
}

// TestCNProviderResponseIndicatesInsufficientBalance 覆盖中英文余额不足文案与否定用例。
func TestCNProviderResponseIndicatesInsufficientBalance(t *testing.T) {
	t.Parallel()
	positive := []string{
		`{"error":{"message":"余额不足"}}`,
		`{"error":{"message":"Insufficient balance"}}`,
		`{"code":"insufficient_credit"}`,
		`"balance is not enough"`,
		`"no enough balance"`,
	}
	for _, body := range positive {
		require.True(t, cnProviderResponseIndicatesInsufficientBalance([]byte(body)), body)
	}
	negative := []string{
		`{"error":{"message":"rate limit exceeded"}}`,
		`{"error":{"message":"quota exhausted"}}`,
		``,
	}
	for _, body := range negative {
		require.False(t, cnProviderResponseIndicatesInsufficientBalance([]byte(body)), body)
	}
}

// TestCNBalanceLowReason 验证稳定前缀（供周期检测任务识别并清除）。
func TestCNBalanceLowReason(t *testing.T) {
	t.Parallel()
	require.Equal(t, "cn_balance_low: upstream said x",
		cnBalanceLowReason("upstream said x"))
	require.Equal(t, "cn_balance_low: 余额不足，账号临时停调",
		cnBalanceLowReason("   "))
	require.True(t, len(cnBalanceLowReason("")) > len(cnBalanceLowReasonPrefix))
}

// TestZhipuQuotaHost 按域名路由智谱额度端点主机（bigmodel.cn / z.ai / 默认国内站）。
func TestZhipuQuotaHost(t *testing.T) {
	t.Parallel()
	require.Equal(t, "https://open.bigmodel.cn", zhipuQuotaHost("https://open.bigmodel.cn/api/paas/v4"))
	require.Equal(t, "https://api.z.ai", zhipuQuotaHost("https://api.z.ai/api/paas/v4"))
	require.Equal(t, "https://open.bigmodel.cn", zhipuQuotaHost("https://custom.example.com")) // 默认国内站
	require.Equal(t, "https://open.bigmodel.cn/api/monitor/usage/quota/limit", zhipuQuotaURL("https://open.bigmodel.cn/api/paas/v4"))
}

// TestKimiQuotaURL 两种协议默认 base（coding/v1 与 coding）都归一到 /coding/v1/usages
// （cc-switch 固定端点；无 /v1 的 /coding/usages 实测 404）。
func TestKimiQuotaURL(t *testing.T) {
	t.Parallel()
	require.Equal(t, "https://api.kimi.com/coding/v1/usages", kimiQuotaURL("https://api.kimi.com/coding/v1"))
	require.Equal(t, "https://api.kimi.com/coding/v1/usages", kimiQuotaURL("https://api.kimi.com/coding"))
	require.Equal(t, "https://api.kimi.com/coding/v1/usages", kimiQuotaURL("https://api.kimi.com/coding/"))
	require.Equal(t, "https://api.kimi.com/coding/v1/usages", kimiQuotaURL("https://api.kimi.com/coding/v1/"))
}

func TestMiniMaxQuotaURL(t *testing.T) {
	t.Parallel()
	require.Equal(t, "https://api.minimax.io/v1/api/openplatform/coding_plan/remains",
		minimaxQuotaURL("https://api.minimax.io/v1"))
	require.Equal(t, "https://api.minimax.io/v1/api/openplatform/coding_plan/remains",
		minimaxQuotaURL("https://api.minimax.io/anthropic"))
	require.Equal(t, "https://api.minimaxi.com/v1/api/openplatform/coding_plan/remains",
		minimaxQuotaURL("https://api.minimaxi.com/v1"))
	require.Equal(t, "https://api.minimaxi.com/v1/api/openplatform/coding_plan/remains",
		minimaxQuotaURL("https://api.minimax.com/v1"))
	require.Equal(t, "https://api.minimaxi.com/v1/api/openplatform/coding_plan/remains",
		minimaxQuotaURL("https://custom.example.com"))
}

func TestParseMiniMaxUsageTiers(t *testing.T) {
	t.Parallel()
	endMs := int64(1_700_000_000_000)
	weeklyEndMs := endMs + 7*24*60*60*1000
	body := []byte(`{
		"base_resp": {"status_code": 0},
		"current_subscribe_title": "Max",
		"model_remains": [
			{"model_name": "video", "current_interval_remaining_percent": 10},
			{
				"model_name": "general",
				"current_interval_remaining_percent": 25,
				"end_time": 1700000000000,
				"current_weekly_status": 1,
				"current_weekly_remaining_percent": 40,
				"weekly_end_time": 1700604800000
			}
		]
	}`)
	tiers := parseMiniMaxUsageTiers(body)
	require.Len(t, tiers, 2)
	require.Equal(t, "5h", tiers[0].Window)
	require.InDelta(t, 75, tiers[0].UsedPercent, 1e-9)
	require.Equal(t, time.UnixMilli(endMs).UTC().Format(time.RFC3339), tiers[0].ResetAt)
	require.Equal(t, "weekly", tiers[1].Window)
	require.InDelta(t, 60, tiers[1].UsedPercent, 1e-9)
	require.Equal(t, time.UnixMilli(weeklyEndMs).UTC().Format(time.RFC3339), tiers[1].ResetAt)

	noWeekly := parseMiniMaxUsageTiers([]byte(`{
		"model_remains": [{
			"model_name": "general",
			"current_interval_remaining_percent": 80,
			"end_time": 1700000000000,
			"current_weekly_status": 3,
			"current_weekly_remaining_percent": 10
		}]
	}`))
	require.Len(t, noWeekly, 1)
	require.Equal(t, "5h", noWeekly[0].Window)
	require.InDelta(t, 20, noWeekly[0].UsedPercent, 1e-9)

	require.Nil(t, parseMiniMaxUsageTiers([]byte(`{"model_remains":[{"model_name":"video","current_interval_remaining_percent":5}]}`)))
}

func TestGetCodingPlanProvider_MiniMax(t *testing.T) {
	t.Parallel()
	coding := &Account{Platform: PlatformMiniMax, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"account_mode": AccountModeCoding,
		"base_url":     "https://api.minimaxi.com/v1",
	}}
	require.Equal(t, PlatformMiniMax, coding.GetCodingPlanProvider())
	intl := &Account{Platform: PlatformMiniMax, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"account_mode": AccountModeCoding,
		"base_url":     "https://api.minimax.io/anthropic",
	}}
	require.Equal(t, PlatformMiniMax, intl.GetCodingPlanProvider())
	// 未配 base_url 时走国内站默认域名，仍能识别官方额度端点。
	require.Equal(t, PlatformMiniMax, (&Account{Platform: PlatformMiniMax, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"account_mode": AccountModeCoding,
	}}).GetCodingPlanProvider())
	require.Empty(t, (&Account{Platform: PlatformMiniMax, Credentials: map[string]any{"account_mode": AccountModePayG}}).GetCodingPlanProvider())
	// 自定义中转不得把第三方 Key 发往官方额度端点。
	require.Empty(t, (&Account{Platform: PlatformMiniMax, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"account_mode": AccountModeCoding,
		"base_url":     "https://relay.example.com/v1",
	}}).GetCodingPlanProvider())
}

// TestCNBalanceURL Kimi 固定端点；DeepSeek 基于 base_url 拼接。
func TestCNBalanceURL(t *testing.T) {
	t.Parallel()
	kimi := &Account{Platform: PlatformKimi}
	require.Equal(t, "https://api.moonshot.cn/v1/users/me/balance", cnBalanceURL(kimi))

	deepseek := &Account{
		Platform:    PlatformDeepseek,
		Credentials: map[string]any{"base_url": "https://api.deepseek.com"},
	}
	require.Equal(t, "https://api.deepseek.com/user/balance", cnBalanceURL(deepseek))
}

// TestCNProviderThresholdCandidates 从 Extra 快照读取 5h / weekly 候选。
func TestCNProviderThresholdCandidates(t *testing.T) {
	t.Parallel()
	account := &Account{
		Platform: PlatformKimi,
		Extra: map[string]any{
			"kimi_5h_used_percent":     90.0,
			"kimi_5h_reset_at":         "2026-08-14T15:00:00Z",
			"kimi_weekly_used_percent": 50.0,
			"kimi_weekly_reset_at":     "2026-08-18T00:00:00Z",
		},
	}
	cands := cnProviderThresholdCandidates(account, PlatformKimi)
	// 仅返回非 nil 候选（两窗口均存在 → 2 条）。
	var present []*accountSchedulingThresholdCandidate
	for _, c := range cands {
		if c != nil {
			present = append(present, c)
		}
	}
	require.Len(t, present, 2)

	// 缺少 used 键的窗口不产生候选。
	partial := &Account{
		Platform: PlatformKimi,
		Extra:    map[string]any{"kimi_5h_reset_at": "2026-08-14T15:00:00Z"}, // 无 used_percent
	}
	require.Empty(t, filterNil(cnProviderThresholdCandidates(partial, PlatformKimi)))

	// 空 Extra / nil account 安全返回。
	require.Empty(t, filterNil(cnProviderThresholdCandidates(&Account{Platform: PlatformKimi}, PlatformKimi)))
}

func filterNil(cands []*accountSchedulingThresholdCandidate) []*accountSchedulingThresholdCandidate {
	var out []*accountSchedulingThresholdCandidate
	for _, c := range cands {
		if c != nil {
			out = append(out, c)
		}
	}
	return out
}

// TestEvaluateAccountSchedulingThreshold_KimiCodingPlan 集成验证：kimi coding 账号
// 5h 用量超阈值且窗口未重置 → 主动停调至 5h 重置点。
func TestEvaluateAccountSchedulingThreshold_KimiCodingPlan(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	reset := now.Add(3 * time.Hour)
	account := &Account{
		Platform: PlatformKimi,
		Extra: map[string]any{
			"kimi_5h_used_percent":     90.0,
			"kimi_5h_reset_at":         reset.Format(time.RFC3339),
			"kimi_weekly_used_percent": 30.0,
			"kimi_weekly_reset_at":     now.Add(7 * 24 * time.Hour).Format(time.RFC3339),
		},
	}
	decision := EvaluateAccountSchedulingThreshold(account, map[string]int{PlatformKimi: 80}, now)
	require.True(t, decision.ShouldPause)
	require.Equal(t, PlatformKimi, decision.Platform)
	require.Equal(t, "5h", decision.Window)
	require.InDelta(t, 90.0, decision.UsedPercent, 1e-9)
	require.NotNil(t, decision.Until)
	require.True(t, reset.Equal(*decision.Until))
}

func TestEvaluateAccountSchedulingThreshold_MiniMaxCodingPlan(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	reset := now.Add(3 * time.Hour)
	account := &Account{
		Platform: PlatformMiniMax,
		Extra: map[string]any{
			"minimax_5h_used_percent":     90.0,
			"minimax_5h_reset_at":         reset.Format(time.RFC3339),
			"minimax_weekly_used_percent": 30.0,
			"minimax_weekly_reset_at":     now.Add(7 * 24 * time.Hour).Format(time.RFC3339),
		},
	}
	decision := EvaluateAccountSchedulingThreshold(account, map[string]int{PlatformMiniMax: 80}, now)
	require.True(t, decision.ShouldPause)
	require.Equal(t, PlatformMiniMax, decision.Platform)
	require.Equal(t, "5h", decision.Window)
	require.InDelta(t, 90.0, decision.UsedPercent, 1e-9)
	require.NotNil(t, decision.Until)
	require.True(t, reset.Equal(*decision.Until))
}

// TestEvaluateAccountSchedulingThreshold_CNWindowResetSkipped 窗口已重置（reset<=now）
// 或用量低于阈值 → 不停调（candidateMatchesThreshold 要求 until.After(now)）。
func TestEvaluateAccountSchedulingThreshold_CNWindowResetSkipped(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	// 重置时间已过。
	expired := &Account{
		Platform: PlatformZhipu,
		Extra: map[string]any{
			"zhipu_5h_used_percent": 99.0,
			"zhipu_5h_reset_at":     now.Add(-1 * time.Hour).Format(time.RFC3339),
		},
	}
	require.False(t, EvaluateAccountSchedulingThreshold(expired, map[string]int{PlatformZhipu: 80}, now).ShouldPause)

	// 用量低于阈值。
	low := &Account{
		Platform: PlatformZhipu,
		Extra: map[string]any{
			"zhipu_5h_used_percent": 20.0,
			"zhipu_5h_reset_at":     now.Add(3 * time.Hour).Format(time.RFC3339),
		},
	}
	require.False(t, EvaluateAccountSchedulingThreshold(low, map[string]int{PlatformZhipu: 80}, now).ShouldPause)
}

// TestCNProviderQuotaSnapshotReset Coding Plan 429 冷却：取快照中最早的「仍在未来」窗口重置点。
func TestCNProviderQuotaSnapshotReset(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	future5h := now.Add(2 * time.Hour)
	futureWeekly := now.Add(3 * 24 * time.Hour)
	pastWeekly := now.Add(-24 * time.Hour)

	// 5h 在未来、weekly 已过期 → 返回 5h。
	account := &Account{
		Platform:    PlatformKimi,
		Credentials: map[string]any{"account_mode": AccountModeCoding},
		Extra: map[string]any{
			"kimi_5h_reset_at":     future5h.Format(time.RFC3339),
			"kimi_weekly_reset_at": pastWeekly.Format(time.RFC3339),
		},
	}
	got := cnProviderQuotaSnapshotReset(account, now)
	require.NotNil(t, got)
	require.True(t, future5h.Equal(*got))

	// 两窗口均在未来 → 取较早者（429 多由 5h 窗口触发，避免冷却到 weekly 重置）。
	both := &Account{
		Platform:    PlatformKimi,
		Credentials: map[string]any{"account_mode": AccountModeCoding},
		Extra: map[string]any{
			"kimi_5h_reset_at":     future5h.Format(time.RFC3339),
			"kimi_weekly_reset_at": futureWeekly.Format(time.RFC3339),
		},
	}
	gotBoth := cnProviderQuotaSnapshotReset(both, now)
	require.NotNil(t, gotBoth)
	require.True(t, future5h.Equal(*gotBoth))

	// 两窗口均过期 → nil。
	expired := &Account{
		Platform:    PlatformKimi,
		Credentials: map[string]any{"account_mode": AccountModeCoding},
		Extra: map[string]any{
			"kimi_5h_reset_at":     pastWeekly.Format(time.RFC3339),
			"kimi_weekly_reset_at": pastWeekly.Format(time.RFC3339),
		},
	}
	require.Nil(t, cnProviderQuotaSnapshotReset(expired, now))

	// payg 账号（非 coding）→ nil（余额型走余额检测）。
	payg := &Account{
		Platform:    PlatformKimi,
		Credentials: map[string]any{"account_mode": AccountModePayG},
		Extra:       map[string]any{"kimi_5h_reset_at": future5h.Format(time.RFC3339)},
	}
	require.Nil(t, cnProviderQuotaSnapshotReset(payg, now))
}

// TestNormalizeOpenAICompatiblePlatform_SchedulerExactMatch 回归保护：
// grok 与国产供应商原样保留，其余归一为 openai —— 保证 kimi/zhipu/deepseek 分组请求
// 精确匹配同名账号（与 openai/grok 当前行为一致），不会错误并入 openai 池。
func TestNormalizeOpenAICompatiblePlatform_SchedulerExactMatch(t *testing.T) {
	t.Parallel()
	require.Equal(t, PlatformGrok, NormalizeOpenAICompatiblePlatform(PlatformGrok))
	require.Equal(t, PlatformKimi, NormalizeOpenAICompatiblePlatform(PlatformKimi))
	require.Equal(t, PlatformZhipu, NormalizeOpenAICompatiblePlatform(PlatformZhipu))
	require.Equal(t, PlatformDeepseek, NormalizeOpenAICompatiblePlatform(PlatformDeepseek))
	require.Equal(t, PlatformCline, NormalizeOpenAICompatiblePlatform(PlatformCline))
	require.Equal(t, PlatformCommandCode, NormalizeOpenAICompatiblePlatform(PlatformCommandCode))
	// 其他平台（含空、anthropic、未知）一律归一为 openai。
	require.Equal(t, PlatformOpenAI, NormalizeOpenAICompatiblePlatform(""))
	require.Equal(t, PlatformOpenAI, NormalizeOpenAICompatiblePlatform(PlatformAnthropic))
	require.Equal(t, PlatformOpenAI, NormalizeOpenAICompatiblePlatform("something-else"))
}

// TestGetOpenAIProtocolAPIKey_CNProviders 验证 OpenAI 协议族密钥读取覆盖国产供应商，
// 同时保持 IsOpenAIApiKey 的 openai-only 语义（调度倍率/WS 门控不受影响）。
func TestGetOpenAIProtocolAPIKey_CNProviders(t *testing.T) {
	t.Parallel()

	kimi := &Account{
		Platform:    PlatformKimi,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-kimi"},
	}
	require.Equal(t, "sk-kimi", kimi.GetOpenAIProtocolAPIKey())
	require.False(t, kimi.IsOpenAIApiKey(), "IsOpenAIApiKey stays openai-only for scheduling gates")

	// 非 APIKey 类型的 CN 账号不返回密钥
	notAPIKey := &Account{
		Platform:    PlatformDeepseek,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"api_key": "sk-leak"},
	}
	require.Equal(t, "", notAPIKey.GetOpenAIProtocolAPIKey())

	// openai 原生账号行为不变
	openai := &Account{
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-openai"},
	}
	require.Equal(t, "sk-openai", openai.GetOpenAIProtocolAPIKey())
}

// TestBuildUpstreamModelsRequest_CNProviders 验证“同步上游支持的模型”对国产供应商可用：
// 密钥经 GetOpenAIProtocolAPIKey 读取，/models 端点拼接到账号 base_url（含默认值）。
func TestBuildUpstreamModelsRequest_CNProviders(t *testing.T) {
	t.Parallel()

	svc := &AccountTestService{cfg: &config.Config{}}
	cases := []struct {
		name     string
		platform string
		mode     string
		wantURL  string
	}{
		{"kimi default", PlatformKimi, "", "https://api.moonshot.cn/v1/models"},
		{"kimi coding", PlatformKimi, AccountModeCoding, "https://api.kimi.com/coding/v1/models"},
		{"zhipu default", PlatformZhipu, "", "https://open.bigmodel.cn/api/paas/v4/models"},
		{"zhipu coding", PlatformZhipu, AccountModeCoding, "https://open.bigmodel.cn/api/coding/paas/v4/models"},
		{"deepseek", PlatformDeepseek, "", "https://api.deepseek.com/v1/models"},
		{"minimax default", PlatformMiniMax, "", "https://api.minimaxi.com/v1/models"},
		{"minimax coding", PlatformMiniMax, AccountModeCoding, "https://api.minimaxi.com/v1/models"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			creds := map[string]any{"api_key": "sk-test"}
			if tc.mode != "" {
				creds["account_mode"] = tc.mode
			}
			account := &Account{ID: 1, Platform: tc.platform, Type: AccountTypeAPIKey, Credentials: creds}
			req, err := svc.buildUpstreamModelsRequest(context.Background(), account)
			require.NoError(t, err)
			require.Equal(t, tc.wantURL, req.URL.String())
			require.Equal(t, "Bearer sk-test", req.Header.Get("Authorization"))
		})
	}
}

// TestGetAPIProtocol 验证协议凭证维度的平台校验矩阵：
// responses: deepseek / kimi / minimax / Gemini custom upstream; missing/invalid falls back to chat_completions.
func TestGetAPIProtocol(t *testing.T) {
	t.Parallel()

	mk := func(platform, protocol string) *Account {
		creds := map[string]any{"api_key": "sk-test"}
		if protocol != "" {
			creds["api_protocol"] = protocol
		}
		return &Account{Platform: platform, Type: AccountTypeAPIKey, Credentials: creds}
	}

	require.Equal(t, APIProtocolChatCompletions, mk(PlatformKimi, "").GetAPIProtocol(), "缺失回退默认")
	require.Equal(t, APIProtocolAnthropic, mk(PlatformZhipu, APIProtocolAnthropic).GetAPIProtocol())
	require.Equal(t, APIProtocolAnthropic, mk(PlatformKimi, APIProtocolAnthropic).GetAPIProtocol())
	require.Equal(t, APIProtocolAnthropic, mk(PlatformDeepseek, APIProtocolAnthropic).GetAPIProtocol())
	require.Equal(t, APIProtocolResponses, mk(PlatformDeepseek, APIProtocolResponses).GetAPIProtocol())
	require.Equal(t, APIProtocolResponses, mk(PlatformKimi, APIProtocolResponses).GetAPIProtocol())
	require.Equal(t, APIProtocolResponses, mk(PlatformMiniMax, APIProtocolResponses).GetAPIProtocol())
	require.Equal(t, APIProtocolAdaptive, mk(PlatformKimi, APIProtocolAdaptive).GetAPIProtocol())
	require.Equal(t, APIProtocolAdaptive, mk(PlatformMiniMax, APIProtocolAdaptive).GetAPIProtocol())
	require.Equal(t, APIProtocolAdaptive, mk(PlatformZhipu, APIProtocolAdaptive).GetAPIProtocol())
	require.Equal(t, APIProtocolAdaptive, mk(PlatformDeepseek, APIProtocolAdaptive).GetAPIProtocol())
	require.Equal(t, APIProtocolChatCompletions, mk(PlatformZhipu, APIProtocolResponses).GetAPIProtocol(), "zhipu 无 responses 端点")
	require.Equal(t, APIProtocolChatCompletions, mk(PlatformKimi, "bogus").GetAPIProtocol(), "非法值回退默认")
	require.Equal(t, APIProtocolChatCompletions, (&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}).GetAPIProtocol(), "非 CN 供应商恒为默认")
	require.Equal(t, APIProtocolChatCompletions, mk(PlatformGemini, "").GetAPIProtocol(), "未配协议的 Gemini 不是 OpenAI 兼容")
	require.Equal(t, APIProtocolResponses, mk(PlatformGemini, APIProtocolResponses).GetAPIProtocol())
	require.Equal(t, APIProtocolAdaptive, mk(PlatformGemini, APIProtocolAdaptive).GetAPIProtocol())
	require.True(t, mk(PlatformGemini, APIProtocolResponses).IsGeminiOpenAIProtocol())
	require.True(t, mk(PlatformGemini, APIProtocolResponses).IsOpenAICompatible())
	require.False(t, mk(PlatformGemini, "").IsOpenAICompatible())
	custom := &Account{
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "sk-test",
			"base_url": "https://custom-relay.example.com/v1",
		},
	}
	require.True(t, custom.IsGeminiOpenAIProtocol())
	require.True(t, custom.IsOpenAICompatible())
	require.Equal(t, APIProtocolChatCompletions, custom.GetAPIProtocol())
	official := &Account{
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "sk-test",
			"base_url": "https://generativelanguage.googleapis.com/v1beta",
		},
	}
	require.False(t, official.IsGeminiOpenAIProtocol())
	require.False(t, official.IsOpenAICompatible())
}

func mkGemini(protocol string) *Account {
	creds := map[string]any{"api_key": "sk-test"}
	if protocol != "" {
		creds["api_protocol"] = protocol
	}
	return &Account{Platform: PlatformGemini, Type: AccountTypeAPIKey, Credentials: creds}
}

func TestSupportsNativeCNResponses(t *testing.T) {
	t.Parallel()
	require.True(t, (&Account{Platform: PlatformDeepseek}).SupportsNativeCNResponses())
	require.True(t, (&Account{Platform: PlatformKimi}).SupportsNativeCNResponses())
	require.True(t, (&Account{Platform: PlatformKimi, Credentials: map[string]any{"account_mode": AccountModeCoding}}).SupportsNativeCNResponses())
	require.True(t, (&Account{Platform: PlatformMiniMax}).SupportsNativeCNResponses())
	require.False(t, (&Account{Platform: PlatformZhipu}).SupportsNativeCNResponses())
	require.False(t, (&Account{Platform: PlatformOpenAI}).SupportsNativeCNResponses())
	require.False(t, mkGemini("").SupportsNativeCNResponses())
}

func TestAdaptiveProtocolBaseURLs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		platform      string
		mode          string
		wantChat      string
		wantAnthropic string
		wantResponses string
	}{
		{"kimi payg", PlatformKimi, AccountModePayG, DefaultKimiPayGBaseURL, DefaultKimiPayGAnthropicBaseURL, DefaultKimiPayGBaseURL},
		{"kimi coding", PlatformKimi, AccountModeCoding, DefaultKimiCodingBaseURL, DefaultKimiCodingAnthropicBaseURL, DefaultKimiCodingBaseURL},
		{"zhipu payg", PlatformZhipu, AccountModePayG, DefaultZhipuPayGBaseURL, DefaultZhipuAnthropicBaseURL, DefaultZhipuPayGBaseURL},
		{"zhipu coding", PlatformZhipu, AccountModeCoding, DefaultZhipuCodingBaseURL, DefaultZhipuAnthropicBaseURL, DefaultZhipuCodingBaseURL},
		{"deepseek", PlatformDeepseek, AccountModePayG, DefaultDeepseekBaseURL, DefaultDeepseekAnthropicBaseURL, DefaultDeepseekBaseURL},
		{"minimax payg", PlatformMiniMax, AccountModePayG, DefaultMiniMaxBaseURL, DefaultMiniMaxAnthropicBaseURL, DefaultMiniMaxBaseURL},
		{"minimax coding", PlatformMiniMax, AccountModeCoding, DefaultMiniMaxBaseURL, DefaultMiniMaxAnthropicBaseURL, DefaultMiniMaxBaseURL},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{Platform: tc.platform, Type: AccountTypeAPIKey, Credentials: map[string]any{
				"api_protocol": APIProtocolAdaptive,
				"account_mode": tc.mode,
			}}
			require.Equal(t, tc.wantChat, account.GetCNProtocolBaseURL(APIProtocolChatCompletions))
			require.Equal(t, tc.wantAnthropic, account.GetCNProtocolBaseURL(APIProtocolAnthropic))
			require.Equal(t, tc.wantResponses, account.GetCNProtocolBaseURL(APIProtocolResponses))
			require.Equal(t, tc.wantAnthropic, account.GetAnthropicProtocolBaseURL())
		})
	}
}

func TestAdaptiveProtocolBaseURLOverrides(t *testing.T) {
	t.Parallel()

	account := &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"api_protocol": APIProtocolAdaptive,
		"base_url":     "https://legacy-chat.example.com",
		"api_base_urls": map[string]any{
			APIProtocolChatCompletions: "https://chat.example.com",
			APIProtocolAnthropic:       "https://anthropic.example.com",
			APIProtocolResponses:       "https://responses.example.com",
		},
	}}

	require.Equal(t, "https://chat.example.com", account.GetOpenAIBaseURL())
	require.Equal(t, "https://chat.example.com", account.GetCNProtocolBaseURL(APIProtocolChatCompletions))
	require.Equal(t, "https://anthropic.example.com", account.GetAnthropicProtocolBaseURL())
	require.Equal(t, "https://responses.example.com", account.GetCNProtocolBaseURL(APIProtocolResponses))
}

// TestAnthropicProtocolBaseURL 验证 Anthropic 协议默认端点与协议感知的
// OpenAI 格式 base 回退。
func TestAnthropicProtocolBaseURL(t *testing.T) {
	t.Parallel()

	// 默认端点（按供应商 × 模式）
	require.Equal(t, "https://api.moonshot.cn/anthropic", (&Account{
		Platform: PlatformKimi, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolAnthropic},
	}).GetAnthropicProtocolBaseURL())
	require.Equal(t, "https://api.kimi.com/coding", (&Account{
		Platform: PlatformKimi, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolAnthropic, "account_mode": AccountModeCoding},
	}).GetAnthropicProtocolBaseURL())
	require.Equal(t, "https://open.bigmodel.cn/api/anthropic", (&Account{
		Platform: PlatformZhipu, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolAnthropic},
	}).GetAnthropicProtocolBaseURL())
	require.Equal(t, "https://api.deepseek.com/anthropic", (&Account{
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolAnthropic},
	}).GetAnthropicProtocolBaseURL())
	require.Equal(t, "https://api.minimaxi.com/anthropic", (&Account{
		Platform: PlatformMiniMax, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolAnthropic},
	}).GetAnthropicProtocolBaseURL())

	// 凭证 base_url 覆盖默认值
	require.Equal(t, "https://custom.example.com/anthropic", (&Account{
		Platform: PlatformZhipu, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolAnthropic, "base_url": "https://custom.example.com/anthropic"},
	}).GetAnthropicProtocolBaseURL())

	// 非 Anthropic 协议返回空串
	require.Empty(t, (&Account{
		Platform: PlatformZhipu, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://open.bigmodel.cn/api/paas/v4"},
	}).GetAnthropicProtocolBaseURL())
}

// TestGetOpenAIFormatBaseURL_ProtocolAware anthropic 协议账号的凭证 base_url
// 指向 Anthropic 端点，OpenAI 格式路径（模型同步等）必须回退到 CC 默认 base。
func TestGetOpenAIFormatBaseURL_ProtocolAware(t *testing.T) {
	t.Parallel()

	zhipuAnthropic := &Account{
		Platform: PlatformZhipu, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_protocol": APIProtocolAnthropic,
			"base_url":     "https://open.bigmodel.cn/api/anthropic",
		},
	}
	require.Equal(t, "https://open.bigmodel.cn/api/paas/v4", zhipuAnthropic.GetOpenAIFormatBaseURL())

	kimiCodingAnthropic := &Account{
		Platform: PlatformKimi, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_protocol": APIProtocolAnthropic,
			"account_mode": AccountModeCoding,
			"base_url":     "https://api.kimi.com/coding",
		},
	}
	require.Equal(t, "https://api.kimi.com/coding/v1", kimiCodingAnthropic.GetOpenAIFormatBaseURL())

	// chat_completions 协议下行为不变（凭证 base_url 原样返回）
	ccAccount := &Account{
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://ds-relay.example.com"},
	}
	require.Equal(t, "https://ds-relay.example.com", ccAccount.GetOpenAIFormatBaseURL())

	// G9: DeepSeek anthropic 协议自定义中转绝不得回落到 https://api.deepseek.com（防凭据泄漏）
	dsCustomAnthropic := &Account{
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_protocol": APIProtocolAnthropic,
			"base_url":     "https://ds-relay.example.com/anthropic",
		},
	}
	require.Equal(t, "https://ds-relay.example.com", dsCustomAnthropic.GetOpenAIFormatBaseURL())

	dsCustomAnthropicV1 := &Account{
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_protocol": APIProtocolAnthropic,
			"base_url":     "https://ds-relay.example.com/proxy/anthropic/v1/",
		},
	}
	require.Equal(t, "https://ds-relay.example.com/proxy", dsCustomAnthropicV1.GetOpenAIFormatBaseURL())

	dsCustomAnthropicBare := &Account{
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_protocol": APIProtocolAnthropic,
			"base_url":     "https://ds-relay.example.com",
		},
	}
	require.Equal(t, "https://ds-relay.example.com", dsCustomAnthropicBare.GetOpenAIFormatBaseURL())

	// 官方 DeepSeek anthropic 端点（空 base_url 或 api.deepseek.com/anthropic）仍回落官方 base
	dsOfficialAnthropic := &Account{
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_protocol": APIProtocolAnthropic,
			"base_url":     "https://api.deepseek.com/anthropic",
		},
	}
	require.Equal(t, "https://api.deepseek.com", dsOfficialAnthropic.GetOpenAIFormatBaseURL())

	dsOfficialAnthropicDefault := &Account{
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolAnthropic},
	}
	require.Equal(t, "https://api.deepseek.com", dsOfficialAnthropicDefault.GetOpenAIFormatBaseURL())

	// G9: adaptive 账号未填 chat_completions 和 base_url 时回落 api_base_urls["responses"]
	dsAdaptiveResponsesOnly := &Account{
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_protocol": APIProtocolAdaptive,
			"api_base_urls": map[string]any{
				APIProtocolResponses: "https://ds-responses-relay.example.com/v1",
			},
		},
	}
	require.Equal(t, "https://ds-responses-relay.example.com/v1", dsAdaptiveResponsesOnly.GetOpenAIBaseURL())
	require.Equal(t, "https://ds-responses-relay.example.com/v1", dsAdaptiveResponsesOnly.GetOpenAIFormatBaseURL())

	// adaptive 账号同时有 base_url 与 responses 时优先保留 legacy CC base_url
	dsAdaptiveBaseAndResp := &Account{
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_protocol": APIProtocolAdaptive,
			"base_url":     "https://ds-cc-relay.example.com",
			"api_base_urls": map[string]any{
				APIProtocolResponses: "https://ds-responses-relay.example.com/v1",
			},
		},
	}
	require.Equal(t, "https://ds-cc-relay.example.com", dsAdaptiveBaseAndResp.GetOpenAIBaseURL())
}

// TestBuildUpstreamModelsRequest_AnthropicProtocol 模型同步使用协议感知 base。
func TestBuildUpstreamModelsRequest_AnthropicProtocol(t *testing.T) {
	t.Parallel()
	svc := &AccountTestService{cfg: &config.Config{}}
	account := &Account{
		ID: 1, Platform: PlatformZhipu, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":      "sk-test",
			"api_protocol": APIProtocolAnthropic,
			"base_url":     "https://open.bigmodel.cn/api/anthropic",
		},
	}
	req, err := svc.buildUpstreamModelsRequest(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, "https://open.bigmodel.cn/api/paas/v4/models", req.URL.String())
}

// TestBuildOpenAIResponsesURLForPlatform deepseek 官方端点为 /responses（无 /v1）。
func TestBuildOpenAIResponsesURLForPlatform(t *testing.T) {
	t.Parallel()
	require.Equal(t, "https://api.deepseek.com/responses", buildOpenAIResponsesURLForPlatform(PlatformDeepseek, "https://api.deepseek.com"))
	require.Equal(t, "https://relay.example.com/responses", buildOpenAIResponsesURLForPlatform(PlatformDeepseek, "https://relay.example.com"))
	require.Equal(t, "https://relay.example.com/v1/responses", buildOpenAIResponsesURLForPlatform(PlatformDeepseek, "https://relay.example.com/v1"))
	require.Equal(t, "https://api.openai.com/v1/responses", buildOpenAIResponsesURLForPlatform(PlatformOpenAI, "https://api.openai.com"))
	require.Equal(t, "https://open.bigmodel.cn/api/paas/v4/responses", buildOpenAIResponsesURLForPlatform(PlatformZhipu, "https://open.bigmodel.cn/api/paas/v4"))
	require.Equal(t, "https://api.moonshot.cn/v1/responses", buildOpenAIResponsesURLForPlatform(PlatformKimi, "https://api.moonshot.cn/v1"))
	require.Equal(t, "https://api.kimi.com/coding/v1/responses", buildOpenAIResponsesURLForPlatform(PlatformKimi, "https://api.kimi.com/coding/v1"))
}

// Native DeepSeek accepts stateful Responses parameters. Preserve requests
// without tool-output images byte-for-byte and let the native upstream validate
// unsupported or invalid values.
func TestNormalizeDeepSeekResponsesRequestBodyPreservesNativeDeepSeek(t *testing.T) {
	t.Parallel()
	for _, protocol := range []string{APIProtocolResponses, APIProtocolAdaptive} {
		t.Run(protocol, func(t *testing.T) {
			account := &Account{
				Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_protocol": protocol},
			}
			for _, tc := range []struct {
				name string
				body string
			}{
				{"stateful-json", `{"model":"deepseek-v4-pro","stream":false,"store":true,"previous_response_id":"resp_123","reasoning":{"effort":"medium","summary":"auto"},"input":"hi"}`},
				{"stateful-stream", `{"model":"deepseek-v4-pro","stream":true,"store":true,"previous_response_id":"resp_123","reasoning":{"effort":"medium","summary":"auto"},"input":"hi"}`},
				{"omitted-options", `{"model":"deepseek-v4-pro","input":"hi"}`},
				{"explicit-store-false", `{"model":"deepseek-v4-pro","store":false,"previous_response_id":"resp_123","input":"hi"}`},
				{"plain-tool-output", `{"model":"deepseek-v4.1-flash","store":true,"input":[{"type":"function_call","id":"fc_shell","call_id":"call_shell","name":"shell","arguments":"{}"},{"type":"function_call_output","call_id":"call_shell","output":"ok"}],"opaque":9007199254740993}`},
				{"tool-output-file-id", `{"model":"deepseek-v4.1-flash","store":true,"input":[{"type":"function_call","id":"fc_file","call_id":"call_file","name":"view_image","arguments":"{}"},{"type":"function_call_output","call_id":"call_file","output":[{"type":"input_image","file_id":"file_abc123"}]}],"opaque":9007199254740993}`},
				{"user-content-image", `{"model":"deepseek-v4.1-flash","store":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"describe"},{"type":"input_image","image_url":"data:image/png;base64,AQID"}]}]}`},
			} {
				t.Run(tc.name, func(t *testing.T) {
					body := []byte(tc.body)
					normalized := normalizeDeepSeekResponsesRequestBody(account, body)
					require.Equal(t, tc.body, string(normalized), "native parameters and non-tool-media requests must remain byte-for-byte intact")
					require.Equal(t, tc.body, string(body), "normalization must not mutate the caller's input buffer")
					require.True(t, len(normalized) == len(body) && &normalized[0] == &body[0], "no-op native path must return original slice")
				})
			}
		})
	}
}

// Regression for #302: native DeepSeek /v1/responses must lift image parts out
// of tool outputs into a following user message (avoiding NewAPI base64 text
// inflation and model blindness) while keeping store, previous_response_id,
// reasoning.summary, opaque/duplicate call_ids, and 64-bit integer precision.
func TestNormalizeDeepSeekResponsesRequestBodyLiftsNativeDeepSeekToolOutputMedia(t *testing.T) {
	t.Parallel()
	const imgDataURL = "data:image/png;base64,AQID"
	for _, protocol := range []string{APIProtocolResponses, APIProtocolAdaptive} {
		t.Run(protocol, func(t *testing.T) {
			account := &Account{
				Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_protocol": protocol},
			}

			t.Run("structured-tool-media-preserves-native-fields-and-int64", func(t *testing.T) {
				raw := `{"model":"alias-without-prefix","store":true,"previous_response_id":"resp_opaque_302","reasoning":{"effort":"high","summary":"auto"},"input":[` +
					`{"type":"function_call","id":"call_00_opaque","call_id":"call_00_opaque","name":"view_image","arguments":"{}"},` +
					`{"type":"function_call_output","call_id":"call_00_opaque","output":[{"type":"input_text","text":"image result"},{"type":"input_image","image_url":"` + imgDataURL + `"}]}],` +
					`"opaque":9007199254740993}`
				body := []byte(raw)
				original := append([]byte(nil), body...)

				normalized := normalizeDeepSeekResponsesRequestBody(account, body)
				require.Equal(t, original, body, "must not mutate caller input buffer")

				require.True(t, gjson.GetBytes(normalized, "store").Bool())
				require.Equal(t, "resp_opaque_302", gjson.GetBytes(normalized, "previous_response_id").String())
				require.Equal(t, "auto", gjson.GetBytes(normalized, "reasoning.summary").String())
				require.Equal(t, "high", gjson.GetBytes(normalized, "reasoning.effort").String())
				require.Equal(t, "9007199254740993", gjson.GetBytes(normalized, "opaque").Raw)

				items := gjson.GetBytes(normalized, "input").Array()
				require.Len(t, items, 3)
				require.Equal(t, "call_00_opaque", items[0].Get("id").String())
				require.Equal(t, "call_00_opaque", items[0].Get("call_id").String())
				require.Equal(t, "function_call_output", items[1].Get("type").String())
				require.Equal(t, "call_00_opaque", items[1].Get("call_id").String())
				require.Equal(t, gjson.String, items[1].Get("output").Type)
				require.NotContains(t, items[1].Get("output").String(), imgDataURL)
				require.Contains(t, items[1].Get("output").String(), "image result")

				require.Equal(t, "message", items[2].Get("type").String())
				require.Equal(t, "user", items[2].Get("role").String())
				require.Equal(t, "input_text", items[2].Get("content.0.type").String())
				require.Contains(t, items[2].Get("content.0.text").String(), "call_00_opaque")
				require.Equal(t, "input_image", items[2].Get("content.1.type").String())
				require.Equal(t, imgDataURL, items[2].Get("content.1.image_url").String())

				// Second call must be strictly idempotent and take the zero-copy no-op path.
				second := normalizeDeepSeekResponsesRequestBody(account, normalized)
				require.Equal(t, string(normalized), string(second))
				require.True(t, len(second) == len(normalized) && &second[0] == &normalized[0], "second pass must be a no-op returning the same slice")
			})

			t.Run("nested-json-string-and-data-uri-and-unicode-escapes", func(t *testing.T) {
				cases := []struct {
					name string
					raw  string
					want string
				}{
					{
						name: "raw-data-uri-string",
						raw:  `{"model":"deepseek-v4.1-flash","input":[{"type":"function_call_output","call_id":"call_raw","output":"data:image/png;base64,AQID"}]}`,
						want: "data:image/png;base64,AQID",
					},
					{
						name: "nested-json-string",
						raw:  `{"model":"deepseek-v4.1-flash","input":[{"type":"custom_tool_call_output","call_id":"call_nested","output":"[{\"type\":\"input_image\",\"image_url\":\"https://example.com/a.png\"}]"}]}`,
						want: "https://example.com/a.png",
					},
					{
						name: "unicode-escaped-type-and-image",
						raw:  strings.ReplaceAll(`{"model":"deepseek-v4.1-flash","input":[{"type":"function_call_outp@u0075t","call_id":"call_esc","output":[{"type":"input_imag@u0065","image_url":"data:image/png;base64,AQID"}]}]}`, "@u", `\u`),
						want: "data:image/png;base64,AQID",
					},
					{
						name: "unicode-escaped-data-uri-prefix",
						raw:  strings.ReplaceAll(`{"model":"deepseek-v4.1-flash","input":[{"type":"function_call_output","call_id":"call_d_esc","output":"@u0064ata:image/png;base64,AQID"}]}`, "@u", `\u`),
						want: "data:image/png;base64,AQID",
					},
					{
						name: "unicode-escaped-nested-json-string",
						raw:  strings.ReplaceAll(`{"model":"deepseek-v4.1-flash","input":[{"type":"function_call_output","call_id":"call_n_esc","output":"[{\"type\":\"image_url\",\"@u0069mage_url\":{\"url\":\"https://example.com/b.png\"}}]"}]}`, "@u", `\u`),
						want: "https://example.com/b.png",
					},
				}
				for _, tc := range cases {
					t.Run(tc.name, func(t *testing.T) {
						body := []byte(tc.raw)
						require.True(t, responsesBodyMayHaveToolOutputMedia(body), "fast probe must not miss %s", tc.name)
						out := normalizeDeepSeekResponsesRequestBody(account, body)
						require.False(t, bytes.Equal(body, out), "expected tool output media to be lifted")
						items := gjson.GetBytes(out, "input").Array()
						require.Len(t, items, 2)
						require.Equal(t, "message", items[1].Get("type").String())
						require.Equal(t, "user", items[1].Get("role").String())
						require.Equal(t, tc.want, items[1].Get("content.1.image_url").String())
						// Idempotency check.
						again := normalizeDeepSeekResponsesRequestBody(account, out)
						require.Equal(t, string(out), string(again))
					})
				}
			})
		})
	}

	t.Run("non-native-openai-relay-lifts-deepseek-but-preserves-gpt5", func(t *testing.T) {
		relay := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		dsBody := []byte(`{"model":"deepseek-v4.1-flash","input":[{"type":"reasoning","id":"rs_1","summary":[]},{"type":"function_call","id":"fc_1","call_id":"call_1","name":"view_image","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_image","image_url":"data:image/png;base64,AQID"}]}]}`)
		dsOut := normalizeDeepSeekResponsesRequestBody(relay, dsBody)
		dsItems := gjson.GetBytes(dsOut, "input").Array()
		require.Len(t, dsItems, 4)
		require.Equal(t, "message", dsItems[3].Get("type").String())
		require.Equal(t, "user", dsItems[3].Get("role").String())
		require.Equal(t, imgDataURL, dsItems[3].Get("content.1.image_url").String())

		// Non-DeepSeek models on OpenAI accounts must remain byte-for-byte untouched.
		gptBody := []byte(`{"model":"gpt-5","input":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"view_image","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_image","image_url":"data:image/png;base64,AQID"}]}]}`)
		gptOut := normalizeDeepSeekResponsesRequestBody(relay, gptBody)
		require.Equal(t, string(gptBody), string(gptOut))
		require.True(t, len(gptOut) == len(gptBody) && &gptOut[0] == &gptBody[0])
	})

	t.Run("preserves_unsorted_tools_instructions_and_earlier_turns_byte_for_byte", func(t *testing.T) {
		toolsRaw := `[{"type":"function","name":"workspace_tool_00","description":"Inspect workspace","parameters":{"type":"object","properties":{"z_path":{"type":"string"},"a_mode":{"type":"string","enum":["read","stat"]},"m_limit":{"type":"integer"}},"required":["z_path","a_mode"]}}]`
		priorUser := `{"type":"message","role":"user","content":[{"type":"input_text","text":"Turn 1 text"}]}`
		priorAssistant := `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK T1."}]}`
		priorUserImg := `{"type":"message","role":"user","content":[{"type":"input_text","text":"Turn 2 user image"},{"type":"input_image","image_url":"data:image/png;base64,USERIMG"}]}`
		priorCall := `{"type":"function_call","call_id":"call_img_01","name":"workspace_tool_00","arguments":"{\"z_path\":\"a.png\"}"}`
		prefix := `{"model":"deepseek-v4.1-flash-1214","instructions":"Static system prompt","tools":` + toolsRaw + `,"input":[` +
			priorUser + `,` + priorAssistant + `,` + priorUserImg + `,` + priorCall + `,`
		raw := prefix + `{"type":"function_call_output","call_id":"call_img_01","output":[{"type":"input_text","text":"Loaded screenshot"},{"type":"input_image","image_url":"` + imgDataURL + `"}]}],"max_output_tokens":16,"reasoning":{"effort":"none"}}`

		for _, protocol := range []string{APIProtocolResponses, APIProtocolAdaptive} {
			account := &Account{
				Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_protocol": protocol},
			}
			out := normalizeDeepSeekResponsesRequestBody(account, []byte(raw))
			// Everything before the lifted tool-output batch — root key order,
			// instructions, unsorted tools schema, and all prior turns — must
			// stay byte-for-byte identical so DeepSeek's prompt cache survives.
			require.Truef(t, strings.HasPrefix(string(out), prefix), "protocol=%s prefix mutated:\ngot=%s", protocol, string(out))
			require.True(t, strings.HasSuffix(string(out), `],"max_output_tokens":16,"reasoning":{"effort":"none"}}`))
			items := gjson.GetBytes(out, "input").Array()
			require.Len(t, items, 6)
			require.Equal(t, "function_call_output", items[4].Get("type").String())
			require.Equal(t, gjson.String, items[4].Get("output").Type)
			require.Equal(t, "message", items[5].Get("type").String())
			require.Equal(t, imgDataURL, items[5].Get("content.1.image_url").String())
		}

		// Non-native OpenAI relay serving DeepSeek must also preserve unsorted tools & instructions.
		relay := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		relayOut := normalizeDeepSeekResponsesRequestBody(relay, []byte(raw))
		require.Contains(t, string(relayOut), `"instructions":"Static system prompt","tools":`+toolsRaw+`,"input":[`)

		// Non-native OpenAI relay with no other input mutations (reasoning already present)
		// must preserve all earlier input turns byte-for-byte too.
		relayPrefix := `{"model":"deepseek-v4.1-flash-1214","instructions":"Static system prompt","tools":` + toolsRaw + `,"input":[` +
			priorUser + `,{"type":"reasoning","id":"rs_1","summary":[],"content":[{"type":"reasoning_text","text":"thinking"}]},` + priorCall + `,`
		relayRaw := relayPrefix + `{"type":"function_call_output","call_id":"call_img_01","output":[{"type":"input_image","image_url":"` + imgDataURL + `"}]}]}`
		relayLiftOnly := normalizeDeepSeekResponsesRequestBody(relay, []byte(relayRaw))
		require.Truef(t, strings.HasPrefix(string(relayLiftOnly), relayPrefix), "relay prefix mutated:\ngot=%s", string(relayLiftOnly))
	})

	t.Run("preserves_pretty_printed_input_prefix_and_unchanged_batch_items", func(t *testing.T) {
		account := &Account{
			Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
			Credentials: map[string]any{"api_protocol": APIProtocolResponses},
		}
		plainOutput := `{"type":"function_call_output","call_id":"call_plain","output":"plain ok","z_meta":1,"a_meta":2}`
		devNotice := `{"type":"message","role":"developer","content":"keep notice","z_tag":true,"a_tag":false}`
		prettyPrefix := "{\n  \"model\": \"deepseek-v4.1-flash-1214\",\n  \"input\": [\n    {\"role\": \"user\", \"content\": \"Turn 1\"},\n    "
		prettyBody := prettyPrefix +
			plainOutput + ",\n    " +
			devNotice + ",\n    " +
			`{"type":"function_call_output","call_id":"call_img_1","output":[{"type":"input_image","image_url":"data:image/png;base64,IMG1"}]}` + ",\n    " +
			`{"type":"function_call_output","call_id":"call_img_2","output":[{"type":"input_image","image_url":"data:image/png;base64,IMG2"}]}` + "\n  ]\n}"

		out := normalizeDeepSeekResponsesRequestBody(account, []byte(prettyBody))
		got := string(out)
		require.Truef(t, strings.HasPrefix(got, prettyPrefix+plainOutput+","), "pretty prefix & unchanged tool output mutated:\ngot=%s", got)
		require.Contains(t, got, devNotice)
		require.True(t, strings.HasSuffix(got, "\n  ]\n}"))
		items := gjson.GetBytes(out, "input").Array()
		require.Len(t, items, 6)
		require.Equal(t, "call_plain", items[1].Get("call_id").String())
		require.Equal(t, "call_img_1", items[2].Get("call_id").String())
		require.Equal(t, "call_img_2", items[3].Get("call_id").String())
		require.Equal(t, "user", items[4].Get("role").String())
		require.Equal(t, "data:image/png;base64,IMG1", items[4].Get("content.1.image_url").String())
		require.Equal(t, "data:image/png;base64,IMG2", items[4].Get("content.3.image_url").String())
		require.Equal(t, "developer", items[5].Get("role").String())
	})
}

// Regression for #1474: native DeepSeek /v1/responses deterministically
// suffix-renames 2nd+ repeated call_ids (and paired outputs) while preserving
// unique requests byte-for-byte, keeping KV-cache prefixes untouched, avoiding
// collisions with pre-existing _dupN IDs, and leaving Kimi/OpenAI untouched.
func TestNormalizeDeepSeekResponsesRequestBodyRenamesDuplicateCallIDsNative(t *testing.T) {
	t.Parallel()

	t.Run("no_duplicates_returns_original_slice_byte_identical", func(t *testing.T) {
		raw := `{"model":"deepseek-v4.1-flash-1214","store":true,"input":[` +
			`{"type":"function_call","id":"call_1","call_id":"call_1","name":"shell","arguments":"{\"cmd\":\"pwd\"}"},` +
			`{"type":"function_call_output","call_id":"call_1","output":"/tmp"},` +
			`{"type":"function_call","id":"fc_2","call_id":"call_2","name":"read","arguments":"{\"p\":\"a\"}"},` +
			`{"type":"function_call_output","call_id":"call_2","output":"ok"}]}`
		for _, protocol := range []string{APIProtocolResponses, APIProtocolAdaptive} {
			account := &Account{
				Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_protocol": protocol},
			}
			body := []byte(raw)
			got := normalizeDeepSeekResponsesRequestBody(account, body)
			require.Equal(t, raw, string(got))
			require.True(t, len(got) == len(body) && &got[0] == &body[0], "unique native body must take zero-rewrite fast path")
		}
	})

	t.Run("2x_and_3x_duplicates_renamed_deterministically_with_prefix_preserved", func(t *testing.T) {
		prefix := `{"model":"deepseek-v4-pro","instructions":"Keep exact prefix","tools":[{"type":"function","name":"shell","parameters":{"z":1,"a":2}}],"store":true,"input":[` +
			`{"type":"message","role":"user","content":[{"type":"input_text","text":"turn 1"}]},` +
			`{"type":"function_call","id":"fc_1","call_id":"call_dup","name":"shell","arguments":"{\"n\":1}"},` +
			`{"type":"function_call_output","call_id":"call_dup","output":"out1"},`
		raw := prefix +
			`{"type":"function_call","id":"fc_2","call_id":"call_dup","name":"shell","arguments":"{\"n\":2}"},` +
			`{"type":"function_call_output","call_id":"call_dup","output":"out2"},` +
			`{"type":"function_call","id":"call_dup","call_id":"call_dup","name":"shell","arguments":"{\"n\":3}"},` +
			`{"type":"function_call_output","call_id":"call_dup","output":"out3"}],"opaque":9007199254740993}`

		for _, protocol := range []string{APIProtocolResponses, APIProtocolAdaptive} {
			t.Run(protocol, func(t *testing.T) {
				account := &Account{
					Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
					Credentials: map[string]any{"api_protocol": protocol},
				}
				body := []byte(raw)
				orig := append([]byte(nil), body...)
				got := normalizeDeepSeekResponsesRequestBody(account, body)
				require.Equal(t, orig, body, "must not mutate caller buffer")
				require.Truef(t, strings.HasPrefix(string(got), prefix), "KV-cache prefix mutated:\ngot=%s", string(got))
				require.Equal(t, "9007199254740993", gjson.GetBytes(got, "opaque").Raw)
				require.True(t, gjson.GetBytes(got, "store").Bool())

				items := gjson.GetBytes(got, "input").Array()
				require.Len(t, items, 7)
				require.Equal(t, "call_dup", items[1].Get("call_id").String())
				require.Equal(t, "call_dup", items[2].Get("call_id").String())
				require.Equal(t, "call_dup_dup2", items[3].Get("call_id").String())
				require.Equal(t, "fc_2", items[3].Get("id").String())
				require.Equal(t, "call_dup_dup2", items[4].Get("call_id").String())
				require.Equal(t, "call_dup_dup3", items[5].Get("call_id").String())
				require.Equal(t, "call_dup_dup3", items[5].Get("id").String())
				require.Equal(t, "call_dup_dup3", items[6].Get("call_id").String())

				// Second pass is strictly idempotent and returns exact original slice.
				second := normalizeDeepSeekResponsesRequestBody(account, got)
				require.Equal(t, string(got), string(second))
				require.True(t, len(second) == len(got) && &second[0] == &got[0])
			})
		}
	})

	t.Run("collision_avoidance_when_dup2_already_exists", func(t *testing.T) {
		raw := `{"model":"deepseek-v4.1-flash-1214","input":[` +
			`{"type":"function_call","call_id":"call_1","name":"f","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_1","output":"o1"},` +
			`{"type":"function_call","call_id":"call_1_dup2","name":"f","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_1_dup2","output":"o2"},` +
			`{"type":"function_call","call_id":"call_1","name":"f","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_1","output":"o3"}]}`
		account := &Account{
			Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
			Credentials: map[string]any{"api_protocol": APIProtocolAdaptive},
		}
		got := normalizeDeepSeekResponsesRequestBody(account, []byte(raw))
		items := gjson.GetBytes(got, "input").Array()
		require.Len(t, items, 6)
		require.Equal(t, "call_1", items[0].Get("call_id").String())
		require.Equal(t, "call_1", items[1].Get("call_id").String())
		require.Equal(t, "call_1_dup2", items[2].Get("call_id").String())
		require.Equal(t, "call_1_dup2", items[3].Get("call_id").String())
		require.Equal(t, "call_1_dup3", items[4].Get("call_id").String())
		require.Equal(t, "call_1_dup3", items[5].Get("call_id").String())
	})

	t.Run("orphan_leading_output_preserves_subsequent_valid_pair", func(t *testing.T) {
		raw := `{"model":"deepseek-v4.1-flash-1214","input":[` +
			`{"type":"function_call_output","call_id":"call_o","output":"orphan"},` +
			`{"type":"function_call","call_id":"call_o","name":"shell","arguments":"{\"cmd\":\"pwd\"}"},` +
			`{"type":"function_call_output","call_id":"call_o","output":"/workspace"}]}`
		account := &Account{
			Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
			Credentials: map[string]any{"api_protocol": APIProtocolAdaptive},
		}
		got := normalizeDeepSeekResponsesRequestBody(account, []byte(raw))
		items := gjson.GetBytes(got, "input").Array()
		require.Len(t, items, 3)
		require.Equal(t, "call_o", items[0].Get("call_id").String())
		require.Equal(t, "call_o_dup2", items[1].Get("call_id").String())
		require.Equal(t, "call_o_dup2", items[2].Get("call_id").String())
	})

	t.Run("kimi_and_openai_non_deepseek_remain_untouched", func(t *testing.T) {
		dupBody := []byte(`{"model":"gpt-5.4","input":[` +
			`{"type":"function_call","call_id":"call_1","name":"f","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_1","output":"o1"},` +
			`{"type":"function_call","call_id":"call_1","name":"f","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_1","output":"o2"}]}`)
		openaiAcct := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		gotOpenAI := normalizeDeepSeekResponsesRequestBody(openaiAcct, dupBody)
		require.Equal(t, string(dupBody), string(gotOpenAI))
		require.True(t, len(gotOpenAI) == len(dupBody) && &gotOpenAI[0] == &dupBody[0])

		kimiBody := []byte(`{"model":"kimi-k2.5","input":[` +
			`{"type":"function_call","call_id":"call_1","name":"f","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_1","output":"o1"},` +
			`{"type":"function_call","call_id":"call_1","name":"f","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_1","output":"o2"}]}`)
		kimiAcct := &Account{
			Platform: PlatformKimi, Type: AccountTypeAPIKey,
			Credentials: map[string]any{"api_protocol": APIProtocolResponses},
		}
		gotKimi := normalizeDeepSeekResponsesRequestBody(kimiAcct, kimiBody)
		items := gjson.GetBytes(gotKimi, "input").Array()
		require.Len(t, items, 4)
		// Kimi only sets store=false; its repeated call_ids must NOT be renamed or dropped.
		require.Equal(t, "call_1", items[0].Get("call_id").String())
		require.Equal(t, "call_1", items[1].Get("call_id").String())
		require.Equal(t, "call_1", items[2].Get("call_id").String())
		require.Equal(t, "call_1", items[3].Get("call_id").String())
	})
}

func TestNormalizeDeepSeekResponsesRequestBodyKeepsOtherProtocolBehavior(t *testing.T) {
	t.Parallel()

	body := []byte(`{"model":"deepseek-v4-pro","store":true,"previous_response_id":"resp_123","input":"hi"}`)

	// The native guard must not change the existing Chat account behavior.
	deepseekCC := &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey}
	require.Equal(t, string(body), string(normalizeDeepSeekResponsesRequestBody(deepseekCC, body)))

	kimiResponses := &Account{
		Platform: PlatformKimi, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolResponses},
	}
	kimiNormalized := normalizeDeepSeekResponsesRequestBody(kimiResponses, body)
	require.False(t, gjson.GetBytes(kimiNormalized, "store").Bool())
	require.False(t, gjson.GetBytes(kimiNormalized, "previous_response_id").Exists())

	kimiCodingAdaptive := &Account{
		Platform: PlatformKimi, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolAdaptive, "account_mode": AccountModeCoding},
	}
	kimiCodingNormalized := normalizeDeepSeekResponsesRequestBody(kimiCodingAdaptive, body)
	require.False(t, gjson.GetBytes(kimiCodingNormalized, "store").Bool())
	require.False(t, gjson.GetBytes(kimiCodingNormalized, "previous_response_id").Exists())

	// openai 账号原样返回
	openai := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	require.Equal(t, string(body), string(normalizeDeepSeekResponsesRequestBody(openai, body)))
}

func TestNormalizeDeepSeekResponsesRequestBodyPreservesNativeDeepSeekDuplicateCallIDs(t *testing.T) {
	t.Parallel()
	body := []byte(`{"model":"alias-without-prefix","store":true,"input":[{"type":"custom_tool_call","call_id":"call_00_Q5acE0gqo6rWTzjZrAce4855","name":"apply_patch"},{"type":"custom_tool_call","call_id":"call_00_Q5acE0gqo6rWTzjZrAce4855","name":"apply_patch"},{"type":"custom_tool_call_output","call_id":"call_00_Q5acE0gqo6rWTzjZrAce4855","output":"ok"},{"type":"custom_tool_call_output","call_id":"call_00_Q5acE0gqo6rWTzjZrAce4855","output":"fail"}]}`)
	for _, protocol := range []string{APIProtocolResponses, APIProtocolAdaptive} {
		t.Run(protocol, func(t *testing.T) {
			account := &Account{
				Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_protocol": protocol},
			}
			normalized := normalizeDeepSeekResponsesRequestBody(account, body)
			// Issue #1474: preserve all 4 history items without dropping either
			// call/output pair, while deterministically suffix-renaming only the
			// 2nd duplicate call and its paired output.
			require.True(t, gjson.GetBytes(normalized, "store").Bool())
			require.Len(t, gjson.GetBytes(normalized, "input").Array(), 4)
			require.Equal(t, "call_00_Q5acE0gqo6rWTzjZrAce4855", gjson.GetBytes(normalized, "input.0.call_id").String())
			require.Equal(t, "call_00_Q5acE0gqo6rWTzjZrAce4855_dup2", gjson.GetBytes(normalized, "input.1.call_id").String())
			require.Equal(t, "call_00_Q5acE0gqo6rWTzjZrAce4855", gjson.GetBytes(normalized, "input.2.call_id").String())
			require.Equal(t, "ok", gjson.GetBytes(normalized, "input.2.output").String())
			require.Equal(t, "call_00_Q5acE0gqo6rWTzjZrAce4855_dup2", gjson.GetBytes(normalized, "input.3.call_id").String())
			require.Equal(t, "fail", gjson.GetBytes(normalized, "input.3.output").String())
		})
	}
}

func TestNormalizeDeepSeekResponsesRequestBodyKeepsOtherProviderCallIDDedupe(t *testing.T) {
	t.Parallel()

	byModel := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	modelBody := []byte(`{"model":"deepseek-v4.1-flash","input":[{"type":"function_call","call_id":"call_a","name":"do"},{"type":"function_call","call_id":"call_a","name":"do"},{"type":"function_call_output","call_id":"call_a","output":"1"}]}`)
	modelNormalized := normalizeDeepSeekResponsesRequestBody(byModel, modelBody)
	// Dedupe still collapses the two identical calls, and the DeepSeek model now
	// also gains one placeholder reasoning ahead of the surviving call.
	require.Equal(t, 3, len(gjson.GetBytes(modelNormalized, "input").Array()))
	require.Equal(t, "reasoning", gjson.GetBytes(modelNormalized, "input.0.type").String())
	require.Equal(t, "call_a", gjson.GetBytes(modelNormalized, "input.1.call_id").String())
	require.Equal(t, "1", gjson.GetBytes(modelNormalized, "input.2.output").String())
	require.True(t, gjson.GetBytes(modelNormalized, "store").Exists() == false || gjson.GetBytes(modelNormalized, "store").Raw == "")

	kimi := &Account{
		Platform: PlatformKimi, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolResponses},
	}
	kimiBody := []byte(`{"model":"kimi-k2","store":true,"reasoning":{"effort":"medium","summary":"auto"},"input":[{"type":"function_call","call_id":"call_a","name":"do"},{"type":"function_call","call_id":"call_a","name":"do"}]}`)
	kimiNormalized := normalizeDeepSeekResponsesRequestBody(kimi, kimiBody)
	// Kimi is an explicit non-DeepSeek platform and model: native Responses
	// normalization still forces store=false, while DeepSeek call-id dedupe
	// and reasoning.summary stripping must NOT touch Kimi's tool history.
	require.False(t, gjson.GetBytes(kimiNormalized, "store").Bool())
	require.Equal(t, "auto", gjson.GetBytes(kimiNormalized, "reasoning.summary").String())
	require.Equal(t, 2, len(gjson.GetBytes(kimiNormalized, "input").Array()))
	require.Equal(t, "call_a", gjson.GetBytes(kimiNormalized, "input.0.call_id").String())
	require.Equal(t, "call_a", gjson.GetBytes(kimiNormalized, "input.1.call_id").String())
}

// Native DeepSeek preserves summary switches, including otherwise invalid
// combinations: validation errors must remain visible rather than be hidden.
func TestNormalizeDeepSeekResponsesRequestBodyPreservesNativeDeepSeekReasoningOptions(t *testing.T) {
	t.Parallel()
	for _, protocol := range []string{APIProtocolResponses, APIProtocolAdaptive} {
		t.Run(protocol, func(t *testing.T) {
			account := &Account{
				Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_protocol": protocol},
			}
			for _, tc := range []struct {
				name string
				body string
			}{
				{"effort-and-summary", `{"model":"deepseek-v4.1-flash","store":true,"reasoning":{"effort":"medium","summary":"auto"},"input":"hi"}`},
				{"summary-only", `{"model":"deepseek-v4.1-flash","reasoning":{"summary":"auto"},"input":"hi"}`},
				{"generate-summary", `{"model":"deepseek-v4.1-flash","reasoning":{"effort":"high","generate_summary":"auto"},"input":"hi"}`},
				{"both-switches", `{"model":"deepseek-v4.1-flash","reasoning":{"summary":"auto","generate_summary":"auto"},"input":"hi"}`},
			} {
				t.Run(tc.name, func(t *testing.T) {
					require.Equal(t, tc.body, string(normalizeDeepSeekResponsesRequestBody(account, []byte(tc.body))))
				})
			}
		})
	}
}

func TestNormalizeDeepSeekResponsesRequestBodyKeepsOtherProviderReasoningBehavior(t *testing.T) {
	t.Parallel()
	// The native DeepSeek guard does not alter OpenAI-platform relay behavior.
	byModel := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	modelBody := []byte(`{"model":"deepseek-v4.1-flash","reasoning":{"effort":"low","summary":"auto"},"input":"hi"}`)
	normalized := normalizeDeepSeekResponsesRequestBody(byModel, modelBody)
	require.False(t, gjson.GetBytes(normalized, "reasoning.summary").Exists())
	require.Equal(t, "low", gjson.GetBytes(normalized, "reasoning.effort").String())

	// Kimi（native 但不在 deepseek scope）保持原样，不动 reasoning.summary。
	kimi := &Account{
		Platform: PlatformKimi, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolResponses},
	}
	kimiBody := []byte(`{"model":"kimi-k2","store":true,"reasoning":{"effort":"medium","summary":"auto"},"input":"hi"}`)
	kimiNormalized := normalizeDeepSeekResponsesRequestBody(kimi, kimiBody)
	require.Equal(t, "auto", gjson.GetBytes(kimiNormalized, "reasoning.summary").String())
	require.False(t, gjson.GetBytes(kimiNormalized, "store").Bool())
}

// TestGetAnthropicAPIKeyAuthScheme_CNProvider CN 账号可经 extra 覆写鉴权方案，
// 默认保持 x-api-key。
func TestGetAnthropicAPIKeyAuthScheme_CNProvider(t *testing.T) {
	t.Parallel()

	zhipu := &Account{
		Platform: PlatformZhipu, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_protocol": APIProtocolAnthropic},
	}
	require.Equal(t, AnthropicAPIKeyAuthSchemeXAPIKey, zhipu.GetAnthropicAPIKeyAuthScheme())

	zhipu.Extra = map[string]any{"anthropic_apikey_auth_scheme": "authorization_bearer"}
	require.Equal(t, AnthropicAPIKeyAuthSchemeAuthorizationBearer, zhipu.GetAnthropicAPIKeyAuthScheme())
}

// A relay registered as an openai account still enforces DeepSeek's
// thinking-mode contract, so the placeholder must key off the model too.
func TestNormalizeResponsesBodyInjectsReasoningPlaceholderForRelayDeepSeekModel(t *testing.T) {
	t.Parallel()
	body := []byte(`{"model":"deepseek-flash","store":true,"input":[` +
		`{"type":"function_call","call_id":"call_a","name":"do"},` +
		`{"type":"function_call_output","call_id":"call_a","output":"ok"}]}`)
	relay := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	normalized := normalizeDeepSeekResponsesRequestBody(relay, body)
	require.Equal(t, "reasoning", gjson.GetBytes(normalized, "input.0.type").String())
	require.Equal(t, "function_call", gjson.GetBytes(normalized, "input.1.type").String())

	// A non-DeepSeek model on the same relay is left untouched.
	other := []byte(`{"model":"gpt-5.1","input":[{"type":"function_call","call_id":"call_a","name":"do"}]}`)
	require.Equal(t, string(other), string(normalizeDeepSeekResponsesRequestBody(relay, other)))
}

// A relay body with unique call ids used to return early, before the reasoning
// repair could run, so tool-heavy DeepSeek requests kept being rejected.
func TestNormalizeResponsesBodyRepairsReasoningWithoutDuplicateCallIDs(t *testing.T) {
	t.Parallel()
	body := []byte(`{"model":"deepseek-v4.1-flash","input":[` +
		`{"type":"function_call","call_id":"call_a","name":"do"},` +
		`{"type":"function_call_output","call_id":"call_a","output":"ok"},` +
		`{"type":"function_call","call_id":"call_b","name":"do"},` +
		`{"type":"function_call_output","call_id":"call_b","output":"ok"}]}`)
	relay := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	normalized := normalizeDeepSeekResponsesRequestBody(relay, body)

	require.Equal(t, "reasoning", gjson.GetBytes(normalized, "input.0.type").String())
	require.Equal(t, 6, len(gjson.GetBytes(normalized, "input").Array()), "one placeholder per call, nothing dropped")
}
