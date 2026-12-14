package runtime

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"voodoo/internal/graph"
)

type condition struct {
	path []string
	op   string
	want any
}

func parseCondition(src string) (condition, error) {
	if strings.TrimSpace(src) == "" {
		return condition{}, nil
	}
	invalid := errors.New("expected field == literal, !=, <, <=, > or >=")
	i := strings.IndexAny(src, "=!<>")
	if i < 1 {
		return condition{}, invalid
	}
	field := strings.TrimSpace(src[:i])
	for _, c := range field {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-') {
			return condition{}, invalid
		}
	}
	op := src[i : i+1]
	if len(src) > i+1 && src[i+1] == '=' {
		op += "="
	}
	if op == "!" || op == "=" || field == "" || strings.HasPrefix(field, ".") || strings.HasSuffix(field, ".") || strings.Contains(field, "..") {
		return condition{}, invalid
	}
	literal := strings.TrimSpace(src[i+len(op):])
	cond := condition{path: strings.Split(field, "."), op: op}
	if len(literal) >= 2 && literal[0] == '\'' && literal[len(literal)-1] == '\'' && !strings.Contains(literal[1:len(literal)-1], "'") {
		cond.want = literal[1 : len(literal)-1]
	} else if !json.Valid([]byte(literal)) || decodeValue([]byte(literal), &cond.want) != nil {
		return condition{}, invalid
	}
	switch cond.want.(type) {
	case json.Number:
	case string, bool, nil:
		if op != "==" && op != "!=" {
			return condition{}, invalid
		}
	default:
		return condition{}, invalid
	}
	return cond, nil
}

func decodeValue(raw []byte, out *any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return d.Decode(out)
}

func (p condition) matches(e graph.Event) bool {
	if p.op == "" {
		return true
	}
	var got any
	switch p.path[0] {
	case "topic":
		got = e.Topic
	case "node":
		got = string(e.Node)
	case "cell":
		got = e.Cell
	default:
		if decodeValue(e.Data, &got) != nil {
			return false
		}
		path := p.path
		if path[0] == "data" {
			path = path[1:]
		}
		for _, k := range path {
			object, ok := got.(map[string]any)
			if !ok {
				return false
			}
			if got, ok = object[k]; !ok {
				return false
			}
		}
		return p.compare(got)
	}
	return len(p.path) == 1 && p.compare(got)
}

func (p condition) compare(got any) bool {
	if want, ok := p.want.(json.Number); ok {
		n, ok := got.(json.Number)
		if !ok {
			return false
		}
		a, aErr := n.Int64()
		b, bErr := want.Int64()
		if aErr == nil && bErr == nil {
			return numericMatch(a, b, p.op)
		}
		// Adjacent integer IDs beyond int64 can collapse to the same float.
		if !strings.ContainsAny(n.String(), ".eE") && !strings.ContainsAny(want.String(), ".eE") {
			x, y := n.String(), want.String()
			if x[0] == '-' && y[0] == '-' {
				x, y = y[1:], x[1:]
			}
			d := strings.Compare(x, y)
			if (x[0] == '-') == (y[0] == '-') {
				d = cmp.Or(cmp.Compare(len(x), len(y)), d)
			}
			return numericMatch(d, 0, p.op)
		}
		x, xErr := strconv.ParseFloat(n.String(), 64)
		y, yErr := strconv.ParseFloat(want.String(), 64)
		return xErr == nil && yErr == nil && numericMatch(x, y, p.op)
	}
	switch got.(type) {
	case string, bool, nil:
		return (got == p.want) == (p.op == "==")
	}
	return false
}

func numericMatch[T int | int64 | float64](x, y T, op string) bool {
	switch op {
	case "==":
		return x == y
	case "!=":
		return x != y
	case "<":
		return x < y
	case ">":
		return x > y
	case "<=":
		return x <= y
	case ">=":
		return x >= y
	default:
		return false
	}
}
