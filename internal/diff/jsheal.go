package diff

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func ident(r rune) bool { return r == '$' || r == '_' || unicode.IsLetter(r) }

func identifier(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return ident(r)
}

func regexStart(last string) bool {
	switch last {
	case "", "=", "(", "[", "{", ",", "!", ":", "?", ";", "=>", "return", "throw", "case", "&&", "||", "??":
		return true
	}
	return false
}

var errJS = errors.New("invalid or oversized JavaScript bundle")

// Pair delimiters once. A brace in a comment, literal, or regular expression
// does not start a block and must not shift later function boundaries.
func jsTokens(src string) ([]string, map[int]int, error) {
	if len(src) > 4<<20 || !utf8.ValidString(src) {
		return nil, nil, errJS
	}
	var tokens []string
	var stack []int
	pairs := make(map[int]int)
	last := ""
	for i := 0; i < len(src); {
		r, w := utf8.DecodeRuneInString(src[i:])
		if unicode.IsSpace(r) || r == '\ufeff' {
			i += w
			continue
		}
		if strings.HasPrefix(src[i:], "//") {
			n := strings.IndexAny(src[i:], "\n\r")
			if n < 0 {
				break
			}
			i += n
			continue
		}
		if strings.HasPrefix(src[i:], "/*") {
			n := strings.Index(src[i+2:], "*/")
			if n < 0 {
				return nil, nil, errJS
			}
			i += n + 4
			continue
		}
		start := i
		i += w
		switch {
		case ident(r):
			for i < len(src) {
				next, n := utf8.DecodeRuneInString(src[i:])
				if !ident(next) && !unicode.IsDigit(next) && !unicode.IsMark(next) {
					break
				}
				i += n
			}
		case r >= '0' && r <= '9':
			for i < len(src) && strings.ContainsRune("0123456789abcdefABCDEF.xXoOn_", rune(src[i])) {
				i++
			}
		case r == '\'' || r == '"' || r == 96 || r == '/' && regexStart(last):
			closed, inClass := false, false
			for i < len(src) {
				b := src[i]
				i++
				if b == '\\' {
					i++
					continue
				}
				if r == '/' {
					if b == '[' {
						inClass = true
					}
					if b == ']' {
						inClass = false
					}
				}
				if b == byte(r) && !inClass {
					closed = true
					break
				}
			}
			if !closed {
				return nil, nil, errJS
			}
			if r == '/' {
				for i < len(src) && src[i] >= 'a' && src[i] <= 'z' {
					i++
				}
			}
		case strings.ContainsRune("([{", r):
			stack = append(stack, len(tokens))
		case strings.ContainsRune(")]}", r):
			if len(stack) == 0 {
				return nil, nil, errJS
			}
			open := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if strings.Index("([{", tokens[open]) != strings.IndexRune(")]}", r) {
				return nil, nil, errJS
			}
			pairs[open], pairs[len(tokens)] = len(tokens), open
		default:
			if i < len(src) {
				switch src[start : i+1] {
				case "=>", "==", "!=", "<=", ">=", "++", "--", "&&", "||", "??", "?.", "**", "+=", "-=", "*=", "/=":
					i++
					if (src[start:i] == "==" || src[start:i] == "!=") && i < len(src) && src[i] == '=' {
						i++
					}
				}
			}
		}
		if len(tokens) >= 256<<10 || i-start > 65536 {
			return nil, nil, errJS
		}
		last = src[start:i]
		tokens = append(tokens, last)
	}
	if len(stack) > 0 {
		return nil, nil, errJS
	}
	return tokens, pairs, nil
}

func (t tokens) at(i int) string {
	if i < 0 || i >= len(t) {
		return ""
	}
	return t[i]
}

type tokens []string

type function struct {
	name       string
	args, body tokens
	expression bool
}

func functions(src string) ([]function, error) {
	raw, pairs, err := jsTokens(src)
	if err != nil {
		return nil, err
	}
	t := tokens(raw)
	var out []function
	scanned := 0
	for i, tok := range t {
		var f function
		start := i + 1
		switch tok {
		case "=>":
			arg := i - 1
			if t.at(arg) == ")" {
				arg = pairs[arg]
				f.args = t[arg+1 : i-1]
			} else if identifier(t.at(arg)) {
				f.args = t[arg:i]
			} else {
				continue
			}
			if t.at(arg-1) == "async" {
				arg--
			}
			if t.at(arg-1) != "=" && t.at(arg-1) != ":" {
				continue
			}
			f.name = t.at(arg - 2)
			f.expression = t.at(start) != "{"
		case "{":
			if t.at(i-1) != ")" {
				continue
			}
			open := pairs[i-1]
			f.args = t[open+1 : i-1]
			f.name = t.at(open - 1)
			switch f.name {
			case "function":
				if t.at(open-2) != "=" && t.at(open-2) != ":" {
					continue
				}
				f.name = t.at(open - 3)
			case "if", "while", "for", "switch", "catch", "with":
				continue
			}
			start = i
		default:
			continue
		}
		if !identifier(f.name) || start >= len(t) {
			continue
		}
		if f.expression {
			end := start
			for end < len(t) && !strings.Contains(",;)]}", t[end]) {
				if close := pairs[end]; close > end {
					end = close
				}
				end++
			}
			f.body = t[start:end]
		} else {
			f.body = t[start+1 : pairs[start]]
		}
		scanned += len(f.args) + len(f.body)
		if scanned > 2<<20 || len(out) > 16384 {
			return nil, errJS
		}
		if len(f.body) > 0 {
			out = append(out, f)
		}
	}
	return out, nil
}

// Canonical identifiers retain data flow (a+a differs from a+b). Member names,
// constants, call order and control-flow tokens provide independent evidence.
func (f function) signature() tokens {
	ids := map[string]string{}
	shape := make(tokens, 0, len(f.args)+len(f.body)+2)
	add := func(t tokens) {
		for i, v := range t {
			switch v {
			case ";":
				continue
			case "var", "let", "const":
				v = "var"
			case "return", "this", "true", "false", "null", "undefined", "new", "typeof", "function", "async", "await", "throw", "try", "catch", "finally", "if", "else", "for", "in", "of", "while", "break", "continue", "switch", "case", "default", "delete", "instanceof", "void", "yield":
			default:
				if identifier(v) && t.at(i-1) != "." && t.at(i-1) != "?." && t.at(i+1) != ":" {
					if _, ok := ids[v]; !ok {
						ids[v] = "#" + strconv.Itoa(len(ids))
					}
					v = ids[v]
				} else if v[0] == '\'' || v[0] == '"' {
					v = "str:" + v[1:len(v)-1]
				}
			}
			shape = append(shape, v)
		}
	}
	add(f.args)
	shape = append(shape, "body:")
	if f.expression {
		shape = append(shape, "return")
	}
	add(f.body)
	return shape
}

func structuralScore(a, b tokens) int {
	if slices.Equal(a, b) {
		return 100
	}
	if len(a) < 3 || len(b) < 3 || len(a) > 2*len(b) || len(b) > 2*len(a) {
		return 0
	}
	counts := make(map[[3]string]int, len(a)-2)
	for i := 2; i < len(a); i++ {
		counts[[3]string(a[i-2:i+1])]++
	}
	hit := 0
	for i := 2; i < len(b); i++ {
		gram := [3]string(b[i-2 : i+1])
		if counts[gram] > 0 {
			counts[gram]--
			hit++
		}
	}
	return 200 * hit / (len(a) + len(b) - 4)
}

// JSAnchor retains the token signature of one declared function. The original
// source never enters a report or a persistent snapshot.
type JSAnchor struct{ shape tokens }

func FingerprintJS(source string) (JSAnchor, error) {
	input, err := functions("anchor = " + source)
	if err != nil {
		return JSAnchor{}, err
	}
	if len(input) == 0 {
		return JSAnchor{}, ErrNoMatch
	}
	return JSAnchor{input[0].signature()}, nil
}

func (a JSAnchor) Match(candidates map[string]string) (string, error) {
	var best match
	for key, src := range candidates {
		b, err := FingerprintJS(src)
		if err == nil {
			best.consider(key, a.shape, b.shape)
		}
	}
	return best.result()
}

type match struct {
	name         string
	best, runner int
}

func (m *match) consider(name string, anchor, shape tokens) {
	if len(anchor) < 4 {
		return
	}
	score := structuralScore(anchor, shape)
	if score > m.best {
		m.name = name
		m.runner, m.best = m.best, score
	} else if score > m.runner {
		m.runner = score
	}
}
func (m match) result() (string, error) {
	if m.best < 68 {
		return "", ErrNoMatch
	}
	if m.best-m.runner < 6 {
		return "", ErrAmbiguous
	}
	return m.name, nil
}

// HealJS compares tokenized function bodies without executing either bundle.
func HealJS(before, after, oldName string) (string, error) {
	previous, err := functions(before)
	if err != nil {
		return "", err
	}
	var anchor tokens
	for _, f := range previous {
		if f.name != oldName {
			continue
		}
		if anchor != nil {
			return "", ErrAmbiguous
		}
		anchor = f.signature()
	}
	if len(anchor) < 4 {
		return "", ErrNoMatch
	}
	candidates, err := functions(after)
	if err != nil {
		return "", err
	}
	var best match
	for _, f := range candidates {
		best.consider(f.name, anchor, f.signature())
	}
	return best.result()
}
