package handler

import (
	"bytes"
	"math"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/tidwall/gjson"
)

func isMiniMaxModelIDForValidation(model string) bool {
	id := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndex(id, "/"); idx >= 0 {
		id = id[idx+1:]
	}
	return strings.HasPrefix(id, "minimax-")
}

// validateOpenAICompatTemperature validates top-level temperature on OpenAI
// /v1/chat/completions and /v1/responses requests against the OpenAI [0, 2]
// contract when targeting MiniMax (platform or model) or when strict validation
// is enabled. Leaves non-MiniMax OpenAI passthrough traffic untouched.
func validateOpenAICompatTemperature(reqModel, mappedModel, platform string, body []byte, strictGroup bool) (string, bool) {
	if !strictGroup &&
		platform != service.PlatformMiniMax &&
		!isMiniMaxModelIDForValidation(reqModel) &&
		!isMiniMaxModelIDForValidation(mappedModel) {
		return "", true
	}
	if !bytes.Contains(body, []byte(`"temperature"`)) {
		return "", true
	}
	parsed := gjson.ParseBytes(body)
	if !parsed.IsObject() {
		return "", true
	}
	var errMsg string
	parsed.ForEach(func(key, val gjson.Result) bool {
		if key.String() != "temperature" {
			return true
		}
		if val.Type == gjson.Null {
			return true
		}
		if val.Type != gjson.Number {
			errMsg = "temperature: must be between 0 and 2"
			return false
		}
		v := val.Float()
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 2 {
			errMsg = "temperature: must be between 0 and 2"
			return false
		}
		return true
	})
	if errMsg != "" {
		return errMsg, false
	}
	return "", true
}
