package service

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// isDeepSeekChatMaxTokensTarget reports whether a Chat Completions outbound
// request targets a DeepSeek backend (which honors max_tokens and silently
// ignores max_completion_tokens). Non-DeepSeek models on OpenAI / other
// platforms (such as o1/o3/gpt-5/gpt-6) return false so their native
// max_completion_tokens contract stays untouched.
func isDeepSeekChatMaxTokensTarget(account *Account, body []byte) bool {
	if account != nil && account.Platform == PlatformDeepseek {
		return true
	}
	return isDeepSeekModelID(gjson.GetBytes(body, "model").String())
}

// normalizeDeepSeekChatMaxTokens maps top-level max_completion_tokens onto
// max_tokens for DeepSeek Chat Completions requests when max_tokens is absent
// (or null). DeepSeek's /v1/chat/completions endpoint silently ignores
// max_completion_tokens, causing both direct Chat Completions callers and
// translated Responses/Messages fallbacks to generate unbounded outputs.
//
// Fast path: returns body untouched with zero allocations when
// "max_completion_tokens" does not appear in body, when the request does not
// target DeepSeek, or when max_tokens is already specified. Uses sjson
// surgical edits so the rest of the JSON payload (and its Prompt Cache prefix
// key ordering) stays byte-identical without full map decode/re-encode.
func normalizeDeepSeekChatMaxTokens(account *Account, body []byte) []byte {
	if len(body) == 0 || !bytes.Contains(body, jsonKeyMaxCompletionTokens) {
		return body
	}
	if !isDeepSeekChatMaxTokensTarget(account, body) {
		return body
	}
	mct := gjson.GetBytes(body, "max_completion_tokens")
	if !mct.Exists() || mct.Type == gjson.Null {
		return body
	}
	if mt := gjson.GetBytes(body, "max_tokens"); mt.Exists() && mt.Type != gjson.Null {
		return body
	}
	rawVal := strings.TrimSpace(mct.Raw)
	if rawVal == "" {
		return body
	}
	updated, err := sjson.DeleteBytes(body, "max_completion_tokens")
	if err != nil {
		return body
	}
	updated, err = sjson.SetRawBytes(updated, "max_tokens", []byte(rawVal))
	if err != nil {
		return body
	}
	return updated
}

// fallbackResponsesMaxOutputTokens extracts a legacy Chat Completions output
// token cap (max_tokens, then max_completion_tokens) from a Responses request
// body when max_output_tokens was omitted, so Responses→Chat / Anthropic
// translators do not silently drop the client's output limit.
func fallbackResponsesMaxOutputTokens(body []byte) *int {
	if len(body) == 0 || (!bytes.Contains(body, jsonKeyMaxTokens) && !bytes.Contains(body, jsonKeyMaxCompletionTokens)) {
		return nil
	}
	for _, key := range []string{"max_tokens", "max_completion_tokens"} {
		res := gjson.GetBytes(body, key)
		if !res.Exists() || res.Type != gjson.Number {
			continue
		}
		if val, err := strconv.Atoi(strings.TrimSpace(res.Raw)); err == nil {
			return &val
		}
	}
	return nil
}

// openAIJSONPatchValue preserves exact integer representation for gjson numeric
// values (avoiding float64 scientific notation on large integers like 1000000)
// before passing them into sjson/map patch paths.
func openAIJSONPatchValue(res gjson.Result) any {
	if res.Type == gjson.Number {
		if raw := strings.TrimSpace(res.Raw); raw != "" {
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
				return n
			}
		}
	}
	return res.Value()
}
