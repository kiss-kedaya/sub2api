package service

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

func extractAccountOpsErrorFields(body []byte) (code, message string) {
	if len(body) == 0 {
		return "", ""
	}
	if !gjson.ValidBytes(body) {
		raw := string(body)
		if !strings.Contains(raw, "<") {
			return "", raw
		}
		return "", ""
	}
	root := gjson.ParseBytes(body)
	// Gemini REST error responses are occasionally wrapped in a single-element array.
	if root.IsArray() {
		if first := root.Get("0"); first.IsObject() {
			root = first
		}
	}
	if !root.IsObject() {
		return "", ""
	}
	firstString := func(paths ...string) string {
		for _, p := range paths {
			v := root.Get(p)
			if v.Type == gjson.String {
				if s := strings.TrimSpace(v.String()); s != "" {
					return s
				}
			}
		}
		return ""
	}
	// Numeric error.code values (such as Google/Gemini {"error":{"code":403,...}})
	// must never abort parsing or discard error.message.
	code = firstString("error.code", "response.error.code", "error.type", "response.error.type", "code", "type")
	message = firstString("error.message", "response.error.message", "error", "detail.message", "detail", "message")
	return code, message
}

func classifyAccountOpsFailure(platform string, status int, headers http.Header, body []byte) (string, string) {
	if status < 400 || status > 599 {
		return "", ""
	}
	if platform == PlatformOpenAI && status == 429 {
		for _, window := range []string{"primary", "secondary"} {
			minutes, _ := strconv.Atoi(headers.Get("x-codex-" + window + "-window-minutes"))
			used, _ := strconv.ParseFloat(headers.Get("x-codex-"+window+"-used-percent"), 64)
			if minutes == 10080 && used >= 100 && !math.IsInf(used, 0) {
				return "weekly_quota", "codex_weekly_header"
			}
		}
	}
	if platform == PlatformAnthropic && status == 429 && strings.EqualFold(headers.Get("anthropic-ratelimit-unified-7d-status"), "rejected") {
		return "weekly_quota", "anthropic_weekly_header"
	}
	if len(body) > 32*1024 {
		return "", ""
	}
	code, message := extractAccountOpsErrorFields(body)
	switch strings.ToLower(code) {
	case "insufficient_balance",
		"balance_not_enough",
		"insufficient_credit",
		"insufficient_credits",
		"insufficient_funds",
		"insufficient_user_quota",
		"credit_balance_too_low",
		"account_balance_insufficient",
		"balance_insufficient",
		"balance_exhausted",
		"billing_hard_limit_reached":
		return "balance_low", "balance_error_code"
	case "weekly_limit_exceeded", "weekly_quota_exceeded", "weekly_quota_exhausted", "weekly_usage_limit_reached":
		return "weekly_quota", "weekly_error_code"
	}
	text := strings.ToLower(message)
	for _, phrase := range []string{"余额不足", "余额已用尽", "余额耗尽", "余额已耗尽", "账户欠费", "账号欠费", "余额为0", "余额为 0"} {
		if strings.Contains(text, phrase) {
			return "balance_low", "balance_error_message"
		}
	}
	for _, phrase := range []string{
		"insufficient balance",
		"insufficient account balance",
		"insufficient user balance",
		"insufficient wallet balance",
		"insufficient token balance",
		"insufficient credit balance",
		"insufficient credit",
		"insufficient credits",
		"insufficient funds",
		"credit balance is too low",
		"balance is insufficient",
		"account balance is insufficient",
		"balance has been exhausted",
		"balance depleted",
		"not enough balance",
		"balance is not enough",
		"no enough balance",
		"out of credits",
		"run out of credits",
		"running out of credits",
		"billing hard limit",
	} {
		if strings.Contains(text, phrase) {
			return "balance_low", "balance_error_message"
		}
	}
	weekly := false
	for _, phrase := range []string{"weekly limit", "weekly quota", "weekly usage limit", "周额度", "周限额", "周使用额度"} {
		if strings.Contains(text, phrase) {
			weekly = true
		}
	}
	if weekly {
		for _, phrase := range []string{"exceeded", "exhausted", "reached", "hit", "已用尽", "耗尽", "已达", "超出", "达到"} {
			if strings.Contains(text, phrase) {
				return "weekly_quota", "weekly_error_message"
			}
		}
	}
	return "", ""
}
