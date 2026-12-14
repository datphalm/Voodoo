package shader

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"unicode/utf8"
)

func ValidatePatch(p ShaderPatch) error {
	for _, s := range []string{p.Mod, p.Canvas, p.Program, p.Uniform} {
		if len(s) > 256 || !utf8.ValidString(s) || strings.TrimSpace(s) != s || strings.ContainsAny(s, "\x00\r\n") {
			return errors.New("invalid shader patch identifier")
		}
	}
	if p.Mod == "" || p.Canvas == "" {
		return errors.New("shader patch needs a mod and canvas")
	}
	switch {
	case p.Pass != "":
		if p.Program != "" || p.Fragment != "" || p.Uniform != "" || p.Value != nil {
			return errors.New("a canvas pass cannot change a program")
		}
		switch p.Pass {
		case "xray", "wireframe", "edge", "crt", "thermal", "tint":
			return nil
		}
		return errors.New("unknown canvas pass")
	case p.Program == "":
		return errors.New("shader program required")
	case p.Fragment != "" && p.Uniform == "" && p.Value == nil:
		return ValidateGLSL(p.Fragment)
	case p.Fragment == "" && p.Uniform != "" && len(p.Value) > 0 && len(p.Value) <= 64<<10:
		var v any
		if err := json.Unmarshal(p.Value, &v); err != nil {
			return err
		}
		xs, ok := v.([]any)
		if !ok {
			xs = []any{v}
		}
		if len(xs) == 0 || len(xs) > 4096 {
			return errors.New("invalid uniform length")
		}
		for _, x := range xs {
			switch n := x.(type) {
			case bool:
			case float64:
				if math.Abs(n) > math.MaxFloat32 {
					return errors.New("uniform out of range")
				}
			default:
				return errors.New("uniform expects a number, boolean or flat array")
			}
		}
		return nil
	}
	return errors.New("provide one fragment override or uniform assignment")
}

// ValidateGLSL checks the fragment's structure before sending it over CDP.
// Only the target's GL compiler can check extensions, types and varyings.
func ValidateGLSL(source string) error {
	if len(source) == 0 || len(source) > 256<<10 || !utf8.ValidString(source) || strings.IndexByte(source, 0) >= 0 {
		return errors.New("invalid GLSL size or encoding")
	}
	var stack [256]byte
	depth, state := 0, 0
	found := false
	for s := source; len(s) > 0; {
		c := s[0]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			s = s[1:]
			continue
		case strings.HasPrefix(s, "//") || c == '#':
			_, s, _ = strings.Cut(s, "\n")
			continue
		case strings.HasPrefix(s, "/*"):
			var ok bool
			_, s, ok = strings.Cut(s[2:], "*/")
			if !ok {
				return errors.New("unterminated GLSL comment")
			}
			continue
		}
		n := 1
		if word(c) {
			for n < len(s) && word(s[n]) {
				n++
			}
		}
		tok := s[:n]
		s = s[n:]
		switch {
		case depth == 0 && tok == "void":
			state = 1
		case state == 1 && tok == "main":
			state = 2
		case state == 2 && tok == "(":
			state = 3
		case state == 3 && tok == "void":
			state = 4
		case (state == 3 || state == 4) && tok == ")":
			state = 5
		case state == 5 && tok == "{":
			found = true
		default:
			state = 0
		}
		if i := strings.IndexByte("([{", c); i >= 0 {
			if depth == len(stack) {
				return errors.New("GLSL nesting exceeds 256")
			}
			stack[depth] = ")]}"[i]
			depth++
		} else if strings.IndexByte(")]}", c) >= 0 {
			if depth == 0 || stack[depth-1] != c {
				return errors.New("mismatched GLSL delimiter")
			}
			depth--
		}
	}
	if depth != 0 || !found {
		return errors.New("expected a complete GLSL void main() body")
	}
	return nil
}

func word(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}
