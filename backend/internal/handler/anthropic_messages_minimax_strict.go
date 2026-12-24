package handler

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/tidwall/gjson"
)

// allowedAnthropicMessagesTopLevelFields lists official Anthropic Messages API
// (POST /v1/messages) top-level fields, including active beta fields supported
// by Claude Code and Anthropic-compatible endpoints.
//
// Intentionally excluded: non-standard top-level fields such as "effort"
// (valid location is output_config.effort) or arbitrary custom keys.
var allowedAnthropicMessagesTopLevelFields = map[string]struct{}{
	"model":                 {},
	"messages":              {},
	"max_tokens":            {},
	"system":                {},
	"stream":                {},
	"temperature":           {},
	"top_p":                 {},
	"top_k":                 {},
	"stop_sequences":        {},
	"metadata":              {},
	"tools":                 {},
	"tool_choice":           {},
	"thinking":              {},
	"output_config":         {},
	"output_format":         {},
	"service_tier":          {},
	"speed":                 {},
	"cache_control":         {},
	"context_management":    {},
	"container":             {},
	"mcp_servers":           {},
	"inference_geo":         {},
	"betas":                 {},
	"fallbacks":             {},
	"fallback_credit_token": {},
}

func isMiniMaxM4Model(model string) bool {
	id := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndex(id, "/"); idx >= 0 {
		id = id[idx+1:]
	}
	return id == "minimax-m4" || strings.HasPrefix(id, "minimax-m4-")
}

// sanitizeValidationFieldName strips control characters and caps length so
// attacker-controlled JSON keys/values never inject newlines or bloat 400 bodies.
func sanitizeValidationFieldName(raw string) string {
	const maxRunes = 64
	var b strings.Builder
	count := 0
	for _, r := range raw {
		if unicode.IsControl(r) {
			continue
		}
		if count >= maxRunes {
			_, _ = b.WriteString("...")
			break
		}
		_, _ = b.WriteRune(r)
		count++
	}
	if b.Len() == 0 {
		return "<invalid>"
	}
	return b.String()
}

// ValidateStrictMessagesRequest enforces POST /v1/messages parameter contracts:
//
//  1. Core parameter checks (always active for MiniMax-M4 and whenever
//     strictGroup is enabled):
//     - messages: must be a non-empty array
//     - max_tokens (when present): finite integer >= 1
//     - top_p (when present and non-null): finite number in (0, 1]
//     - thinking (when present and non-null): object with thinking.type in
//     {"adaptive", "enabled", "disabled"} for MiniMax-M4, or also
//     "between_tools" for non-MiniMax-M4 models
//  2. Strict unknown top-level field rejection (active only when strictGroup is
//     enabled on the effective group, preventing regressions for general
//     clients/SDKs sending extension fields).
func ValidateStrictMessagesRequest(reqModel, mappedModel string, body []byte, strictGroup bool) (string, bool) {
	isMiniMaxM4 := isMiniMaxM4Model(reqModel) || isMiniMaxM4Model(mappedModel)
	if !strictGroup && !isMiniMaxM4 {
		return "", true
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return "field messages is required", false
	}
	parsed := gjson.ParseBytes(body)
	if !parsed.IsObject() {
		return "request body must be a JSON object", false
	}

	var errMsg string
	hasValidMessages := false
	hasMaxTokens := false

	parsed.ForEach(func(key, val gjson.Result) bool {
		k := key.String()
		if strictGroup {
			if _, ok := allowedAnthropicMessagesTopLevelFields[k]; !ok {
				errMsg = fmt.Sprintf("%s: Extra inputs are not permitted", sanitizeValidationFieldName(k))
				return false
			}
		}

		switch k {
		case "messages":
			if !val.IsArray() || len(val.Array()) == 0 {
				errMsg = "field messages is required"
				return false
			}
			hasValidMessages = true
		case "max_tokens":
			hasMaxTokens = true
			if val.Type != gjson.Number {
				errMsg = "max_tokens: must be an integer greater than or equal to 1"
				return false
			}
			v := val.Float()
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 1 || math.Trunc(v) != v {
				errMsg = "max_tokens: must be an integer greater than or equal to 1"
				return false
			}
		case "temperature":
			if val.Type == gjson.Null {
				return true
			}
			if val.Type != gjson.Number {
				errMsg = "temperature: must be in [0, 1]"
				return false
			}
			v := val.Float()
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
				errMsg = "temperature: must be in [0, 1]"
				return false
			}
		case "top_p":
			if val.Type == gjson.Null {
				return true
			}
			if val.Type != gjson.Number {
				errMsg = "top_p: must be in (0, 1]"
				return false
			}
			v := val.Float()
			if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 1 {
				errMsg = "top_p: must be in (0, 1]"
				return false
			}
		case "thinking":
			if val.Type == gjson.Null {
				return true
			}
			if !val.IsObject() {
				errMsg = "thinking: must be an object"
				return false
			}
			hasType := false
			var thinkingErr string
			allowedThinkingTypes := "adaptive, enabled, disabled"
			if !isMiniMaxM4 {
				allowedThinkingTypes = "adaptive, enabled, disabled, between_tools"
			}
			val.ForEach(func(tk, tv gjson.Result) bool {
				if tk.String() != "type" {
					return true
				}
				hasType = true
				if tv.Type != gjson.String {
					thinkingErr = fmt.Sprintf("thinking.type: must be one of %s", allowedThinkingTypes)
					return false
				}
				switch tv.String() {
				case "adaptive", "enabled", "disabled":
					return true
				case "between_tools":
					if !isMiniMaxM4 {
						return true
					}
					fallthrough
				default:
					thinkingErr = fmt.Sprintf(
						"thinking.type: invalid value %s (allowed: %s)",
						strconv.Quote(sanitizeValidationFieldName(tv.String())),
						allowedThinkingTypes,
					)
					return false
				}
			})
			if thinkingErr != "" {
				errMsg = thinkingErr
				return false
			}
			if !hasType {
				errMsg = fmt.Sprintf("thinking.type: Field required (allowed: %s)", allowedThinkingTypes)
				return false
			}
		}
		return true
	})

	if errMsg != "" {
		return errMsg, false
	}
	if !hasValidMessages {
		return "field messages is required", false
	}
	if !hasMaxTokens {
		return "max_tokens: Field required", false
	}
	return "", true
}
