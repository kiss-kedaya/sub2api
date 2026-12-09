package apicompat

import (
	"bytes"
	"encoding/json"
	"strings"
)

func cloneRawPromptCacheOptions(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return append(json.RawMessage(nil), trimmed...)
}

func normalizePromptCacheTTL(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "5m":
		return "5m"
	case "1h":
		return "1h"
	default:
		return ""
	}
}

func implicitPromptCacheOptionsJSON(ttl string) json.RawMessage {
	ttl = normalizePromptCacheTTL(ttl)
	if ttl == "" {
		return nil
	}
	return json.RawMessage(`{"mode":"implicit","ttl":"` + ttl + `"}`)
}

// cacheControlFromPromptCacheOptions derives an Anthropic top-level
// cache_control from OpenAI/Kimi prompt_cache_options.ttl ("5m" or "1h").
func cacheControlFromPromptCacheOptions(raw json.RawMessage) *AnthropicCacheControl {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var opts struct {
		TTL string `json:"ttl"`
	}
	if err := json.Unmarshal(trimmed, &opts); err != nil {
		return nil
	}
	ttl := normalizePromptCacheTTL(opts.TTL)
	if ttl == "" {
		return nil
	}
	return &AnthropicCacheControl{Type: "ephemeral", TTL: ttl}
}

// promptCacheOptionsFromAnthropic resolves Kimi-compatible prompt_cache_options
// from an Anthropic Messages request: explicit prompt_cache_options first, then
// top-level cache_control.ttl, then block-level cache_control.ttl ("1h" wins
// over "5m"). Returns nil when no TTL was specified.
func promptCacheOptionsFromAnthropic(req *AnthropicRequest) json.RawMessage {
	if req == nil {
		return nil
	}
	if cloned := cloneRawPromptCacheOptions(req.PromptCacheOptions); len(cloned) > 0 {
		return cloned
	}
	if req.CacheControl != nil {
		if opts := implicitPromptCacheOptionsJSON(req.CacheControl.TTL); len(opts) > 0 {
			return opts
		}
	}
	saw5m := false
	checkCC := func(cc *AnthropicCacheControl) bool {
		if cc == nil {
			return false
		}
		switch normalizePromptCacheTTL(cc.TTL) {
		case "1h":
			return true
		case "5m":
			saw5m = true
		}
		return false
	}
	for i := range req.Tools {
		if checkCC(req.Tools[i].CacheControl) {
			return implicitPromptCacheOptionsJSON("1h")
		}
	}
	if sysRaw := bytes.TrimSpace(req.System); len(sysRaw) > 0 && sysRaw[0] == '[' {
		var sysBlocks []struct {
			CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`
		}
		if err := json.Unmarshal(sysRaw, &sysBlocks); err == nil {
			for i := range sysBlocks {
				if checkCC(sysBlocks[i].CacheControl) {
					return implicitPromptCacheOptionsJSON("1h")
				}
			}
		}
	}
	for i := range req.Messages {
		contentRaw := bytes.TrimSpace(req.Messages[i].Content)
		if len(contentRaw) == 0 || contentRaw[0] != '[' {
			continue
		}
		var blocks []struct {
			CacheControl *AnthropicCacheControl `json:"cache_control,omitempty"`
		}
		if err := json.Unmarshal(contentRaw, &blocks); err != nil {
			continue
		}
		for j := range blocks {
			if checkCC(blocks[j].CacheControl) {
				return implicitPromptCacheOptionsJSON("1h")
			}
		}
	}
	if saw5m {
		return implicitPromptCacheOptionsJSON("5m")
	}
	return nil
}
