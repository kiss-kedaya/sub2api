package service

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var anthropicBillingHeaderPrefixBytes = []byte("x-anthropic-billing-header")

// OAuth mimicry forces the built-in User-Agent after applying account fingerprints.
func effectiveBillingUserAgent(tokenType string, mimicClaudeCode bool, fingerprint *Fingerprint) string {
	if tokenType == "oauth" && mimicClaudeCode {
		return claude.DefaultHeaders["User-Agent"]
	}
	if fingerprint == nil {
		return ""
	}
	return fingerprint.UserAgent
}

func isBillingWordByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isBillingHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// replaceCCVersionInBillingText rewrites `cc_version=X.Y.Z(.hhh\b)?` in a single
// pass without regexp allocation, preserving exact parity with the former
// ccVersionWithFingerprintInBillingRe + ccVersionInBillingRe pipeline.
func replaceCCVersionInBillingText(text, replacement string, fingerprintedFn func() string) string {
	const prefix = "cc_version="
	first := strings.Index(text, prefix)
	if first < 0 {
		return text
	}
	var (
		sb            strings.Builder
		wrote         bool
		cursor        int
		fingerprinted string
		haveFP        bool
	)
	for pos := first; pos >= 0; {
		numStart := pos + len(prefix)
		// Parse \d+\.\d+\.\d+
		p := numStart
		d1Start := p
		for p < len(text) && text[p] >= '0' && text[p] <= '9' {
			p++
		}
		if p == d1Start || p >= len(text) || text[p] != '.' {
			next := strings.Index(text[numStart:], prefix)
			if next < 0 {
				break
			}
			pos = numStart + next
			continue
		}
		p++ // skip '.'
		d2Start := p
		for p < len(text) && text[p] >= '0' && text[p] <= '9' {
			p++
		}
		if p == d2Start || p >= len(text) || text[p] != '.' {
			next := strings.Index(text[numStart:], prefix)
			if next < 0 {
				break
			}
			pos = numStart + next
			continue
		}
		p++ // skip '.'
		d3Start := p
		for p < len(text) && text[p] >= '0' && text[p] <= '9' {
			p++
		}
		if p == d3Start {
			next := strings.Index(text[numStart:], prefix)
			if next < 0 {
				break
			}
			pos = numStart + next
			continue
		}

		matchEnd := p
		rep := replacement
		if p+4 <= len(text) && text[p] == '.' &&
			isBillingHexByte(text[p+1]) && isBillingHexByte(text[p+2]) && isBillingHexByte(text[p+3]) &&
			(p+4 == len(text) || !isBillingWordByte(text[p+4])) {
			matchEnd = p + 4
			if !haveFP {
				fingerprinted = fingerprintedFn()
				haveFP = true
			}
			rep = fingerprinted
		}

		if text[pos:matchEnd] != rep {
			if !wrote {
				sb.Grow(len(text) + 16)
				wrote = true
			}
			_, _ = sb.WriteString(text[cursor:pos])
			_, _ = sb.WriteString(rep)
			cursor = matchEnd
		}

		next := strings.Index(text[matchEnd:], prefix)
		if next < 0 {
			break
		}
		pos = matchEnd + next
	}
	if !wrote {
		return text
	}
	_, _ = sb.WriteString(text[cursor:])
	return sb.String()
}

// syncBillingHeaderVersion rewrites cc_version in x-anthropic-billing-header
// system text blocks to match the version extracted from userAgent.
// Recompute any recognized fingerprint suffix because its input includes the version.
// Only touches system array blocks whose text starts with "x-anthropic-billing-header".
func syncBillingHeaderVersion(body []byte, userAgent string) []byte {
	version := ExtractCLIVersion(userAgent)
	if version == "" {
		return body
	}
	if !bytes.Contains(body, anthropicBillingHeaderPrefixBytes) {
		return body
	}

	systemResult := gjson.GetBytes(body, "system")
	if !systemResult.Exists() || !systemResult.IsArray() {
		return body
	}

	replacement := "cc_version=" + version
	idx := 0
	systemResult.ForEach(func(_, item gjson.Result) bool {
		text := item.Get("text")
		if text.Exists() && text.Type == gjson.String {
			orig := text.String()
			if strings.HasPrefix(orig, "x-anthropic-billing-header") {
				newText := replaceCCVersionInBillingText(orig, replacement, func() string {
					return replacement + "." + computeClaudeCodeFingerprint(body, version)
				})
				if newText != orig {
					if updated, err := sjson.SetBytes(body, fmt.Sprintf("system.%d.text", idx), newText); err == nil {
						body = updated
					}
				}
			}
		}
		idx++
		return true
	})

	return body
}
