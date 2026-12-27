package apicompat

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ReasoningJoiner puts a blank line where reasoning text moves to another summary
// part, of the same item or the next, unless there is whitespace on either side.
type ReasoningJoiner struct {
	item, part int
	last       rune
}

// Join returns text, a piece of the given part, with the blank line due before it.
// Raw reasoning text counts as part 0.
func (j *ReasoningJoiner) Join(item, part int, text string) string {
	if text == "" {
		return ""
	}
	first, _ := utf8.DecodeRuneInString(text)
	moved := j.last != 0 && (item != j.item || part != j.part)
	if moved && !unicode.IsSpace(j.last) && !unicode.IsSpace(first) {
		text = "\n\n" + text
	}
	j.item, j.part = item, part
	j.last, _ = utf8.DecodeLastRuneInString(text)
	return text
}

// responsesReasoningContentText returns provider-supplied chain-of-thought.
// summary_text is a display summary and must never be treated as replayable
// reasoning content.
func responsesReasoningContentText(parts []ResponsesContentPart) string {
	var out []string
	for _, part := range parts {
		if part.Type == "reasoning_text" && part.Text != "" {
			out = append(out, part.Text)
		}
	}
	return strings.Join(out, "\n")
}

func responsesReasoningSummaryText(summary []ResponsesSummary) string {
	var joiner ReasoningJoiner
	var text strings.Builder
	for part, item := range summary {
		if item.Type == "summary_text" {
			_, _ = text.WriteString(joiner.Join(0, part, item.Text))
		}
	}
	return text.String()
}

// responsesReasoningTextWithJoiner prefers genuine reasoning_text content and
// falls back to summary only when the provider did not supply content.
// Raw reasoning_text parts share part index 0 within an item while summary_text
// parts are separated with a blank line across part or item boundaries.
func responsesReasoningTextWithJoiner(joiner *ReasoningJoiner, index int, content []ResponsesContentPart, summary []ResponsesSummary) string {
	if joiner == nil {
		joiner = &ReasoningJoiner{}
	}
	var text strings.Builder
	for _, part := range content {
		if part.Type == "reasoning_text" {
			_, _ = text.WriteString(joiner.Join(index, 0, part.Text))
		}
	}
	if text.Len() == 0 {
		for part, item := range summary {
			if item.Type == "summary_text" {
				_, _ = text.WriteString(joiner.Join(index, part, item.Text))
			}
		}
	}
	return text.String()
}

// responsesReasoningText prefers genuine reasoning_text content and falls back
// to summary only when the provider did not supply content.
func responsesReasoningText(content []ResponsesContentPart, summary []ResponsesSummary) string {
	return responsesReasoningTextWithJoiner(&ReasoningJoiner{}, 0, content, summary)
}

func responsesInputReasoningContentText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var parts []ResponsesContentPart
	if err := json.Unmarshal(raw, &parts); err == nil {
		return responsesReasoningContentText(parts)
	}
	var part ResponsesContentPart
	if err := json.Unmarshal(raw, &part); err == nil {
		if part.Type == "reasoning_text" {
			return part.Text
		}
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	return ""
}

func responsesReasoningContentJSON(text string) (json.RawMessage, bool) {
	if text == "" {
		return nil, false
	}
	raw, err := json.Marshal([]ResponsesContentPart{{Type: "reasoning_text", Text: text}})
	if err != nil {
		return nil, false
	}
	return raw, true
}
