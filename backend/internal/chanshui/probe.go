package chanshui

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/domain"
)

// Custom text probe match modes.
const (
	ProbeMatchEquals      = "equals"
	ProbeMatchContains    = "contains"
	ProbeMatchRegex       = "regex"
	ProbeMatchNotContains = "not_contains"

	MaxProbesPerPlan         = 5
	MaxProbeOutputTokens     = 4096
	DefaultProbeOutputTokens = 16

	maxProbePromptBytes = 4096
	maxProbePromptTotal = 20480
	maxProbeExpectBytes = 512
)

// Probe is one deterministic text question with an expected answer or match
// rule. Probes run locally against the account's own upstream, never through
// the shared Chanshui audit service.
type Probe struct {
	ID              string  `json:"id"`
	Prompt          string  `json:"prompt"`
	Expect          string  `json:"expect"`
	Pattern         string  `json:"pattern,omitempty"`
	Match           string  `json:"match"`
	CaseSensitive   bool    `json:"case_sensitive"`
	MaxOutputTokens int     `json:"max_output_tokens"`
	ReasoningEffort string  `json:"reasoning_effort,omitempty"`
	Weight          float64 `json:"weight"`
	Critical        *bool   `json:"critical,omitempty"`
}

// NormalizeProbeReasoningEffort validates and canonicalizes an optional custom
// text probe reasoning_effort value by reusing domain.NormalizeRecognizedReasoningEffort.
// Empty/whitespace input returns ("", nil) so the field is omitted on the wire.
func NormalizeProbeReasoningEffort(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	canonical, ok := domain.NormalizeRecognizedReasoningEffort(trimmed)
	if !ok {
		return "", fmt.Errorf("unsupported probe reasoning effort %q", trimmed)
	}
	switch canonical {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return canonical, nil
	default:
		return "", fmt.Errorf("unsupported probe reasoning effort %q", trimmed)
	}
}

// IsCritical reports whether failure of this probe can trigger the
// probe_failed stop condition. Probes are critical by default.
func (p Probe) IsCritical() bool {
	return p.Critical == nil || *p.Critical
}

// NormalizeProbe validates a custom-probe configuration and fills defaults.
// modelID is required because every probe is sent to the plan's target model.
func (c *Config) NormalizeProbe(modelID string) error {
	if c == nil {
		return fmt.Errorf("probe config is required")
	}
	if strings.TrimSpace(modelID) == "" {
		return fmt.Errorf("probe model is required")
	}
	if c.Protocol == "" {
		c.Protocol = "auto"
	}
	if c.Protocol != "auto" && c.Protocol != "chat" && c.Protocol != "anthropic" && c.Protocol != "openai" {
		return fmt.Errorf("unsupported probe protocol")
	}
	if c.Timeout == 0 {
		c.Timeout = 30
	}
	if c.Timeout < 10 || c.Timeout > 600 {
		return fmt.Errorf("probe timeout must be between 10 and 600 seconds")
	}
	if len(c.Probes) == 0 || len(c.Probes) > MaxProbesPerPlan {
		return fmt.Errorf("configure between 1 and 5 probes")
	}
	seen := make(map[string]bool, len(c.Probes))
	for i := range c.Probes {
		id := strings.TrimSpace(c.Probes[i].ID)
		c.Probes[i].ID = id
		if id == "" {
			continue
		}
		if len(id) > 64 || !validProbeID(id) {
			return fmt.Errorf("probe id must contain only letters, digits, underscores or hyphens")
		}
		if seen[id] {
			return fmt.Errorf("probe ids must be unique")
		}
		seen[id] = true
	}
	totalPrompt := 0
	for i := range c.Probes {
		p := &c.Probes[i]
		if p.ID == "" {
			n := 1
			id := fmt.Sprintf("probe_%d", n)
			for seen[id] {
				n++
				id = fmt.Sprintf("probe_%d", n)
			}
			p.ID = id
			seen[id] = true
		}

		p.Prompt = strings.TrimSpace(p.Prompt)
		if p.Prompt == "" {
			return fmt.Errorf("probe prompt is required")
		}
		if len([]byte(p.Prompt)) > maxProbePromptBytes {
			return fmt.Errorf("probe prompt is too long")
		}
		totalPrompt += len([]byte(p.Prompt))
		if totalPrompt > maxProbePromptTotal {
			return fmt.Errorf("probe prompts are too long")
		}

		p.Match = strings.ToLower(strings.TrimSpace(p.Match))
		if p.Match == "" {
			p.Match = ProbeMatchEquals
		}
		switch p.Match {
		case ProbeMatchEquals, ProbeMatchContains, ProbeMatchRegex, ProbeMatchNotContains:
		default:
			return fmt.Errorf("unsupported probe match mode")
		}

		p.Pattern = strings.TrimSpace(p.Pattern)
		p.Expect = strings.TrimSpace(p.Expect)
		if p.Match == ProbeMatchRegex {
			pattern := p.Pattern
			if pattern == "" {
				pattern = p.Expect
			}
			if pattern == "" {
				return fmt.Errorf("probe regex is required")
			}
			if len([]byte(pattern)) > maxProbeExpectBytes {
				return fmt.Errorf("probe regex is too long")
			}
			if _, err := compileProbeRegex(pattern, p.CaseSensitive); err != nil {
				return fmt.Errorf("probe regex is invalid")
			}
			// Fold the pattern into Expect so the stored contract has one source.
			p.Expect = pattern
			p.Pattern = ""
		} else {
			p.Pattern = ""
			if p.Expect == "" {
				return fmt.Errorf("probe expected answer is required")
			}
			if len([]byte(p.Expect)) > maxProbeExpectBytes {
				return fmt.Errorf("probe expected answer is too long")
			}
		}

		if p.MaxOutputTokens == 0 {
			p.MaxOutputTokens = DefaultProbeOutputTokens
		}
		if p.MaxOutputTokens < 1 || p.MaxOutputTokens > MaxProbeOutputTokens {
			return fmt.Errorf("probe max output tokens must be between 1 and %d", MaxProbeOutputTokens)
		}
		effort, err := NormalizeProbeReasoningEffort(p.ReasoningEffort)
		if err != nil {
			return err
		}
		p.ReasoningEffort = effort
		if p.Weight == 0 {
			p.Weight = 1
		}
		if math.IsNaN(p.Weight) || math.IsInf(p.Weight, 0) || p.Weight < 0.1 || p.Weight > 10 {
			return fmt.Errorf("probe weight must be between 0.1 and 10")
		}
		if p.Critical == nil {
			v := true
			p.Critical = &v
		}
	}
	return normalizeProbeStopCondition(c)
}

func validProbeID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func compileProbeRegex(pattern string, caseSensitive bool) (*regexp.Regexp, error) {
	if !caseSensitive {
		pattern = "(?i)" + pattern
	}
	return regexp.Compile(pattern)
}

func normalizeProbeStopCondition(c *Config) error {
	if c.StopCondition == nil {
		one := 1
		c.StopCondition = &StopCondition{Match: "any", Rules: []StopRule{{Type: "probe_failed", MinFailed: &one}}}
	}
	p := c.StopCondition
	if p.Match == "" {
		p.Match = "any"
	}
	p.ExpectedModel = ""
	if p.Match != "any" && p.Match != "all" {
		return fmt.Errorf("stop condition match must be any or all")
	}
	if len(p.Rules) == 0 || len(p.Rules) > 10 {
		return fmt.Errorf("configure between 1 and 10 stop conditions")
	}
	for i := range p.Rules {
		r := &p.Rules[i]
		switch r.Type {
		case "probe_failed":
			if r.MinFailed == nil {
				one := 1
				r.MinFailed = &one
			}
			if *r.MinFailed < 1 || *r.MinFailed > len(c.Probes) {
				return fmt.Errorf("failed probe threshold must be between 1 and the probe count")
			}
			r.Threshold = nil
			r.Section = ""
			r.Status = ""
		case "total_score_below":
			if r.Threshold == nil || math.IsNaN(*r.Threshold) || math.IsInf(*r.Threshold, 0) || *r.Threshold < 0 || *r.Threshold > 100 {
				return fmt.Errorf("total-score threshold must be between 0 and 100")
			}
			r.MinFailed = nil
			r.Section = ""
			r.Status = ""
		default:
			return fmt.Errorf("unsupported stop condition")
		}
	}
	return nil
}

// MatchProbeOutput compares one model reply with the probe's expected answer.
// Empty replies never pass, and equals ignores surrounding quotes/punctuation.
func MatchProbeOutput(p Probe, output string) bool {
	output = strings.TrimSpace(output)
	if output == "" {
		return false
	}
	match := strings.ToLower(strings.TrimSpace(p.Match))
	expect := strings.TrimSpace(p.Expect)
	if match == ProbeMatchRegex {
		re, err := compileProbeRegex(expect, p.CaseSensitive)
		if err != nil {
			return false
		}
		return re.MatchString(output)
	}
	out, exp := output, expect
	if match == ProbeMatchEquals {
		out = normalizeProbeAnswer(out)
		exp = normalizeProbeAnswer(exp)
	}
	if !p.CaseSensitive {
		out = strings.ToLower(out)
		exp = strings.ToLower(exp)
	}
	switch match {
	case ProbeMatchEquals:
		return out != "" && out == exp
	case ProbeMatchContains:
		return exp != "" && strings.Contains(out, exp)
	case ProbeMatchNotContains:
		return exp != "" && !strings.Contains(out, exp)
	default:
		return false
	}
}

func normalizeProbeAnswer(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'`“”‘’")
	s = strings.TrimRight(s, ".。!！?？;；,，:：")
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'`“”‘’")
	return strings.TrimSpace(s)
}

func cloneProbeConfig(c Config) Config {
	copy := c
	if len(c.Probes) > 0 {
		copy.Probes = make([]Probe, len(c.Probes))
		for i := range c.Probes {
			copy.Probes[i] = c.Probes[i]
			if c.Probes[i].Critical != nil {
				v := *c.Probes[i].Critical
				copy.Probes[i].Critical = &v
			}
		}
	}
	if c.StopCondition != nil {
		cond := *c.StopCondition
		cond.Rules = make([]StopRule, len(c.StopCondition.Rules))
		for i := range c.StopCondition.Rules {
			cond.Rules[i] = c.StopCondition.Rules[i]
			if c.StopCondition.Rules[i].MinFailed != nil {
				v := *c.StopCondition.Rules[i].MinFailed
				cond.Rules[i].MinFailed = &v
			}
			if c.StopCondition.Rules[i].Threshold != nil {
				v := *c.StopCondition.Rules[i].Threshold
				cond.Rules[i].Threshold = &v
			}
		}
		copy.StopCondition = &cond
	}
	return copy
}

// EvaluateProbeStopCondition decides a completed probe report against the
// plan's stop condition. Definite critical failures can fail immediately;
// missing evidence yields unknown so accounts are not recovered or paused on
// incomplete results.
func EvaluateProbeStopCondition(modelID string, c Config, data map[string]any) Decision {
	copy := cloneProbeConfig(c)
	if err := copy.NormalizeProbe(modelID); err != nil {
		return Decision{Status: "unknown", Reason: "停止条件配置无效"}
	}
	p := copy.StopCondition
	statuses := map[string]string{}
	recordProbe := func(o map[string]any) {
		id, _ := o["id"].(string)
		status, _ := o["status"].(string)
		if id == "" {
			return
		}
		statuses[id] = status
	}
	switch rawProbes := data["probes"].(type) {
	case []any:
		for _, item := range rawProbes {
			recordProbe(Object(item))
		}
	case []map[string]any:
		for _, item := range rawProbes {
			recordProbe(item)
		}
	}
	hasError := false
	for _, probe := range copy.Probes {
		if status := statuses[probe.ID]; status == "" || status == "error" {
			hasError = true
		}
	}
	total := Object(Object(data["verdict"])["total"])
	score, scoreOK := total["score"].(float64)
	if scoreOK && (math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 100) {
		scoreOK = false
	}
	complete, _ := total["complete"].(bool)

	matched, known := 0, 0
	reasons := make([]string, 0, len(p.Rules))
	for _, r := range p.Rules {
		hit, available := false, false
		switch r.Type {
		case "probe_failed":
			minFailed := 1
			if r.MinFailed != nil {
				minFailed = *r.MinFailed
			}
			failed, errored := 0, 0
			for _, probe := range copy.Probes {
				if !probe.IsCritical() {
					continue
				}
				switch statuses[probe.ID] {
				case "fail":
					failed++
				case "pass":
				default:
					errored++
				}
			}
			if failed >= minFailed {
				available = true
				hit = true
				reasons = append(reasons, fmt.Sprintf("关键探针失败 %d 条，达到阈值 %d", failed, minFailed))
			} else if errored == 0 {
				available = true
			}
		case "total_score_below":
			if scoreOK && complete && !hasError {
				available = true
				hit = score < *r.Threshold
				if hit {
					reasons = append(reasons, fmt.Sprintf("加权总分 %.2f 低于阈值 %.2f", score, *r.Threshold))
				}
			}
		}
		if available {
			known++
			if hit {
				matched++
			}
		}
	}
	if (p.Match == "any" && matched > 0) || (p.Match == "all" && matched == len(p.Rules)) {
		return Decision{Status: "audit_fail", Reason: strings.Join(reasons, "；")}
	}
	if known < len(p.Rules) || hasError {
		return Decision{Status: "unknown", Reason: "检测证据不足，保持当前调度状态"}
	}
	return Decision{Status: "audit_pass", Reason: "停止条件未命中，可解除本计划造成的暂停"}
}
