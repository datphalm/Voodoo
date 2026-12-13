package modpkg

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

type tomlParser struct {
	src  string
	pos  int
	line int
}

// ParseTOML parses a minimal TOML subset (top-level keys, [section] headers, strings, string arrays, decimal integers, booleans, comments).
func ParseTOML(data []byte) (map[string]any, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("mod.toml contains invalid UTF-8")
	}

	p := &tomlParser{src: string(data), line: 1}
	root := make(map[string]any)
	cur := root
	seenSec := make(map[string]bool)

	for {
		p.skipWS(true)
		if p.pos >= len(p.src) {
			return root, nil
		}
		if p.src[p.pos] == '[' {
			line := p.line
			name, err := p.parseSection()
			if err != nil {
				return nil, err
			}
			if seenSec[name] {
				return nil, fmt.Errorf("line %d: duplicate section [%s]", line, name)
			}
			if _, exists := root[name]; exists {
				return nil, fmt.Errorf("line %d: section [%s] conflicts with existing key", line, name)
			}
			seenSec[name] = true
			sec := make(map[string]any)
			root[name] = sec
			cur = sec
			continue
		}

		line := p.line
		key, err := p.parseKey()
		if err != nil {
			return nil, err
		}
		if _, exists := cur[key]; exists {
			return nil, fmt.Errorf("line %d: duplicate key %q", line, key)
		}
		p.skipWS(false)
		if p.pos >= len(p.src) || p.src[p.pos] != '=' {
			return nil, fmt.Errorf("line %d: expected '=' after key %q", line, key)
		}
		p.pos++
		p.skipWS(false)

		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		cur[key] = val
		if err := p.expectLineEnd(); err != nil {
			return nil, err
		}
	}
}

func (p *tomlParser) skipWS(multiLine bool) {
	for p.pos < len(p.src) {
		ch := p.src[p.pos]
		if ch == ' ' || ch == '\t' || ch == '\r' {
			p.pos++
			continue
		}
		if multiLine && ch == '\n' {
			p.line++
			p.pos++
			continue
		}
		if multiLine && ch == '#' {
			for p.pos < len(p.src) && p.src[p.pos] != '\n' {
				p.pos++
			}
			continue
		}
		return
	}
}

func (p *tomlParser) expectLineEnd() error {
	p.skipWS(false)
	if p.pos < len(p.src) && p.src[p.pos] == '#' {
		for p.pos < len(p.src) && p.src[p.pos] != '\n' {
			p.pos++
		}
	}
	if p.pos >= len(p.src) {
		return nil
	}
	if p.src[p.pos] == '\n' {
		p.line++
		p.pos++
		return nil
	}
	return fmt.Errorf("line %d: unexpected trailing token %q", p.line, p.src[p.pos])
}

func (p *tomlParser) parseSection() (string, error) {
	line := p.line
	p.pos++
	p.skipWS(false)
	start := p.pos
	for p.pos < len(p.src) && p.src[p.pos] != ']' && p.src[p.pos] != '\n' && p.src[p.pos] != '#' {
		p.pos++
	}
	if p.pos >= len(p.src) || p.src[p.pos] != ']' {
		return "", fmt.Errorf("line %d: unterminated section header", line)
	}
	name := strings.TrimSpace(p.src[start:p.pos])
	p.pos++
	for key := range strings.SplitSeq(name, ".") {
		if key == "" || strings.ContainsFunc(key, func(r rune) bool { return !isBareChar(r) }) {
			return "", fmt.Errorf("line %d: invalid section name %q", line, name)
		}
	}
	return name, p.expectLineEnd()
}

func (p *tomlParser) parseKey() (string, error) {
	if p.src[p.pos] == '"' {
		return p.parseBasicString()
	}
	if p.src[p.pos] == '\'' {
		return p.parseLiteralString()
	}
	start := p.pos
	for p.pos < len(p.src) && isBareChar(rune(p.src[p.pos])) {
		p.pos++
	}
	if p.pos == start {
		return "", fmt.Errorf("line %d: expected key", p.line)
	}
	return p.src[start:p.pos], nil
}

func (p *tomlParser) parseValue() (any, error) {
	if p.pos >= len(p.src) || p.src[p.pos] == '\n' || p.src[p.pos] == '#' {
		return nil, fmt.Errorf("line %d: missing value", p.line)
	}
	switch p.src[p.pos] {
	case '"':
		return p.parseBasicString()
	case '\'':
		return p.parseLiteralString()
	case '[':
		return p.parseStringArray()
	default:
		line, start := p.line, p.pos
		for p.pos < len(p.src) && !strings.ContainsRune(" \t\r\n#,]", rune(p.src[p.pos])) {
			p.pos++
		}
		switch tok := p.src[start:p.pos]; tok {
		case "true":
			return true, nil
		case "false":
			return false, nil
		default:
			digits := tok
			if len(digits) > 0 && (digits[0] == '+' || digits[0] == '-') {
				digits = digits[1:]
			}
			if len(digits) > 0 && (len(digits) == 1 || digits[0] != '0') && digits[0] != '_' && digits[len(digits)-1] != '_' && !strings.Contains(digits, "__") {
				if n, err := strconv.ParseInt(strings.ReplaceAll(tok, "_", ""), 10, 64); err == nil {
					return n, nil
				}
			}
			return nil, fmt.Errorf("line %d: unsupported value %q", line, tok)
		}
	}
}

func (p *tomlParser) parseBasicString() (string, error) {
	line := p.line
	p.pos++
	var b strings.Builder
	for p.pos < len(p.src) {
		ch := p.src[p.pos]
		if ch == '"' {
			p.pos++
			return b.String(), nil
		}
		if ch < ' ' && ch != '\t' || ch == 0x7f {
			break
		}
		if ch != '\\' {
			r, size := utf8.DecodeRuneInString(p.src[p.pos:])
			b.WriteRune(r)
			p.pos += size
			continue
		}
		p.pos++
		if p.pos >= len(p.src) {
			return "", fmt.Errorf("line %d: unterminated escape sequence", line)
		}
		esc := p.src[p.pos]
		p.pos++
		switch esc {
		case '"', '\\', '/':
			b.WriteByte(esc)
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'u':
			if p.pos+4 > len(p.src) {
				return "", fmt.Errorf("line %d: invalid \\u escape", line)
			}
			cp, err := strconv.ParseUint(p.src[p.pos:p.pos+4], 16, 32)
			if err != nil || !utf8.ValidRune(rune(cp)) {
				return "", fmt.Errorf("line %d: invalid \\u escape", line)
			}
			b.WriteRune(rune(cp))
			p.pos += 4
		default:
			return "", fmt.Errorf("line %d: unsupported escape \\%c", line, esc)
		}
	}
	return "", fmt.Errorf("line %d: unterminated string", line)
}

func (p *tomlParser) parseLiteralString() (string, error) {
	line := p.line
	p.pos++
	start := p.pos
	for p.pos < len(p.src) {
		ch := p.src[p.pos]
		if ch == '\'' {
			out := p.src[start:p.pos]
			p.pos++
			return out, nil
		}
		if ch < ' ' && ch != '\t' || ch == 0x7f {
			break
		}
		p.pos++
	}
	return "", fmt.Errorf("line %d: unterminated literal string", line)
}

func (p *tomlParser) parseStringArray() ([]string, error) {
	startLine := p.line
	p.pos++
	items := []string{}
	for {
		p.skipWS(true)
		if p.pos >= len(p.src) {
			return nil, fmt.Errorf("line %d: unterminated array", startLine)
		}
		if p.src[p.pos] == ']' {
			p.pos++
			return items, nil
		}
		var s string
		var err error
		switch p.src[p.pos] {
		case '"':
			s, err = p.parseBasicString()
		case '\'':
			s, err = p.parseLiteralString()
		default:
			return nil, fmt.Errorf("line %d: array elements must be quoted strings", p.line)
		}
		if err != nil {
			return nil, err
		}
		items = append(items, s)
		p.skipWS(true)
		if p.pos >= len(p.src) {
			return nil, fmt.Errorf("line %d: unterminated array", startLine)
		}
		switch p.src[p.pos] {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return items, nil
		default:
			return nil, fmt.Errorf("line %d: expected ',' or ']' in array", p.line)
		}
	}
}

func isBareChar(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
}
