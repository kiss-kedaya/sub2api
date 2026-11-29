package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

const fastJSONMaxNestingDepth = 10000

func decodeOpenAIJSONUseNumber(data []byte, dst any) error {
	switch out := dst.(type) {
	case *map[string]any:
		if out != nil && len(*out) == 0 {
			p := fastJSONUseNumberParser{data: data}
			if m, isNull, ok := p.parseRootObjectOrNull(); ok {
				if isNull {
					*out = nil
				} else if *out != nil {
					for k, v := range m {
						(*out)[k] = v
					}
				} else {
					*out = m
				}
				return nil
			}
		}
	case *any:
		if out != nil {
			p := fastJSONUseNumberParser{data: data}
			if v, ok := p.parseRootAny(); ok {
				*out = v
				return nil
			}
		}
	}
	return decodeOpenAIJSONUseNumberStdlib(data, dst)
}

func decodeOpenAIJSONUseNumberStdlib(data []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values are not allowed")
		}
		return err
	}
	return nil
}

// fastJSONUseNumberParser decodes JSON directly from data into map[string]any /
// []any / string / json.Number / bool / nil in a single pass, eliminating
// json.Decoder's 512B-doubling refill buffer allocations and reflect overhead.
// Any syntax error, trailing token, nesting limit, or unsupported destination
// falls back to decodeOpenAIJSONUseNumberStdlib for exact error compatibility.
type fastJSONUseNumberParser struct {
	data []byte
	pos  int
}

func (p *fastJSONUseNumberParser) skipWS() {
	d := p.data
	i := p.pos
	for i < len(d) {
		switch d[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			p.pos = i
			return
		}
	}
	p.pos = i
}

func (p *fastJSONUseNumberParser) parseRootObjectOrNull() (map[string]any, bool, bool) {
	p.skipWS()
	if p.pos >= len(p.data) {
		return nil, false, false
	}
	switch p.data[p.pos] {
	case '{':
		m, ok := p.parseObject(1)
		if !ok {
			return nil, false, false
		}
		p.skipWS()
		if p.pos != len(p.data) {
			return nil, false, false
		}
		return m, false, true
	case 'n':
		if len(p.data)-p.pos >= 4 &&
			p.data[p.pos+1] == 'u' &&
			p.data[p.pos+2] == 'l' &&
			p.data[p.pos+3] == 'l' {
			p.pos += 4
			p.skipWS()
			if p.pos == len(p.data) {
				return nil, true, true
			}
		}
		return nil, false, false
	default:
		return nil, false, false
	}
}

func (p *fastJSONUseNumberParser) parseRootAny() (any, bool) {
	v, ok := p.parseValue(0)
	if !ok {
		return nil, false
	}
	p.skipWS()
	if p.pos != len(p.data) {
		return nil, false
	}
	return v, true
}

func (p *fastJSONUseNumberParser) parseValue(depth int) (any, bool) {
	p.skipWS()
	if p.pos >= len(p.data) {
		return nil, false
	}
	switch p.data[p.pos] {
	case '{':
		return p.parseObject(depth + 1)
	case '[':
		return p.parseArray(depth + 1)
	case '"':
		return p.parseString()
	case 't':
		if len(p.data)-p.pos >= 4 &&
			p.data[p.pos+1] == 'r' &&
			p.data[p.pos+2] == 'u' &&
			p.data[p.pos+3] == 'e' {
			p.pos += 4
			return true, true
		}
		return nil, false
	case 'f':
		if len(p.data)-p.pos >= 5 &&
			p.data[p.pos+1] == 'a' &&
			p.data[p.pos+2] == 'l' &&
			p.data[p.pos+3] == 's' &&
			p.data[p.pos+4] == 'e' {
			p.pos += 5
			return false, true
		}
		return nil, false
	case 'n':
		if len(p.data)-p.pos >= 4 &&
			p.data[p.pos+1] == 'u' &&
			p.data[p.pos+2] == 'l' &&
			p.data[p.pos+3] == 'l' {
			p.pos += 4
			return nil, true
		}
		return nil, false
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return p.parseNumber()
	default:
		return nil, false
	}
}

func (p *fastJSONUseNumberParser) parseObject(depth int) (map[string]any, bool) {
	if depth > fastJSONMaxNestingDepth {
		return nil, false
	}
	p.pos++ // '{'
	p.skipWS()
	m := make(map[string]any)
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		return m, true
	}
	for {
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return nil, false
		}
		key, ok := p.parseString()
		if !ok {
			return nil, false
		}
		p.skipWS()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return nil, false
		}
		p.pos++
		val, ok := p.parseValue(depth)
		if !ok {
			return nil, false
		}
		m[key] = val
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, false
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
			p.skipWS()
		case '}':
			p.pos++
			return m, true
		default:
			return nil, false
		}
	}
}

func (p *fastJSONUseNumberParser) parseArray(depth int) ([]any, bool) {
	if depth > fastJSONMaxNestingDepth {
		return nil, false
	}
	p.pos++ // '['
	p.skipWS()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return make([]any, 0), true
	}
	arr := make([]any, 0, 4)
	for {
		val, ok := p.parseValue(depth)
		if !ok {
			return nil, false
		}
		arr = append(arr, val)
		p.skipWS()
		if p.pos >= len(p.data) {
			return nil, false
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return arr, true
		default:
			return nil, false
		}
	}
}

func (p *fastJSONUseNumberParser) parseString() (string, bool) {
	d := p.data
	start := p.pos
	i := start + 1
	hasEscape := false
	hasNonASCII := false
	for i < len(d) {
		c := d[i]
		if c == '"' {
			end := i + 1
			p.pos = end
			if !hasEscape && (!hasNonASCII || utf8.Valid(d[start+1:i])) {
				// Copy into a detached Go string so the decoded map never pins
				// a large request body backing array.
				return string(d[start+1 : i]), true
			}
			var s string
			if err := json.Unmarshal(d[start:end], &s); err != nil {
				return "", false
			}
			return s, true
		}
		if c == '\\' {
			hasEscape = true
			i += 2
			continue
		}
		if c < 0x20 {
			return "", false
		}
		if c >= 0x80 {
			hasNonASCII = true
		}
		i++
	}
	return "", false
}

func (p *fastJSONUseNumberParser) parseNumber() (json.Number, bool) {
	d := p.data
	n := len(d)
	start := p.pos
	i := start
	if d[i] == '-' {
		i++
		if i >= n {
			return "", false
		}
	}
	if d[i] == '0' {
		i++
	} else if d[i] >= '1' && d[i] <= '9' {
		i++
		for i < n && d[i] >= '0' && d[i] <= '9' {
			i++
		}
	} else {
		return "", false
	}
	if i < n && d[i] == '.' {
		i++
		if i >= n || d[i] < '0' || d[i] > '9' {
			return "", false
		}
		for i < n && d[i] >= '0' && d[i] <= '9' {
			i++
		}
	}
	if i < n && (d[i] == 'e' || d[i] == 'E') {
		i++
		if i < n && (d[i] == '+' || d[i] == '-') {
			i++
		}
		if i >= n || d[i] < '0' || d[i] > '9' {
			return "", false
		}
		for i < n && d[i] >= '0' && d[i] <= '9' {
			i++
		}
	}
	p.pos = i
	return json.Number(string(d[start:i])), true
}
