package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"voodoo/internal/sandbox"
	"voodoo/internal/target"
)

type intercept struct {
	target.Intercept
	pattern, replace *regexp.Regexp
}

func sameType(a, b string) bool {
	return a == b || (a == "Fetch" || a == "XHR") && (b == "Fetch" || b == "XHR")
}

func (m *installed) compileIntercepts(rules []target.Intercept) error {
	for _, r := range rules {
		pattern, rx, err := r.Compile()
		if err != nil {
			return err
		}
		if m.meta.Schema == 3 {
			if err := m.gate.CheckURL(strings.Replace(r.URL, ":*/", ":1/", 1)); err != nil {
				return err
			}
		}
		for _, other := range m.fetch {
			if other.Name == r.Name || (m.meta.Schema == 3 && other.Stage == "Request" && r.Stage == "Request" && r.URL == other.URL && sameType(r.ResourceType, other.ResourceType)) {
				return fmt.Errorf("conflicting intercept %q", r.Name)
			}
		}
		m.fetch = append(m.fetch, intercept{r, pattern, rx})
	}
	return nil
}

// Rewrite runs response rules on the output of the preceding rule, in order.
// No match returns the original slice and no hit IDs.
func (s *Stack) Rewrite(ctx context.Context, url, resourceType string, body []byte) ([]byte, []string, error) {
	if len(body) > target.MaxInterceptBody {
		return body, nil, errors.New("response exceeds intercept limit")
	}
	out := body
	var hits []string
	var required string
	for _, m := range s.snapshot() {
		if m.draining.Load() || m.ctx.Err() != nil {
			continue
		}
		for i := range m.fetch {
			r := &m.fetch[i]
			if err := ctx.Err(); err != nil {
				return body, nil, err
			}
			if r.Stage != "Response" || !sameType(resourceType, r.ResourceType) || !r.pattern.MatchString(url) {
				continue
			}
			if m.meta.Schema == 3 {
				if required == "" {
					var err error
					required, err = sandbox.URLCapability(url)
					if err != nil {
						return body, nil, err
					}
				}
				if err := m.gate.Require(required); err != nil {
					return body, nil, err
				}
			}
			next, err := RewriteBody(out, r.Intercept, r.replace)
			if err != nil {
				return body, nil, err
			}
			if next != nil {
				out = next
				hits = append(hits, m.meta.ID+"/"+r.Name)
			}
		}
	}
	return out, hits, nil
}

// Replacements are literal bytes even for a regexp. Bound expansion before
// allocating the result so a small intercepted payload cannot exhaust memory.
func RewriteBody(body []byte, r target.Intercept, rx *regexp.Regexp) ([]byte, error) {
	if len(body) > target.MaxInterceptBody || r.ReplaceFrom == "" || r.Regex != (rx != nil) {
		return nil, errors.New("invalid response rewrite")
	}
	from, to := []byte(r.ReplaceFrom), []byte(r.ReplaceTo)
	if rx == nil {
		n := bytes.Count(body, from)
		if n == 0 {
			return nil, nil
		}
		if delta := len(to) - len(from); delta > 0 && n > (target.MaxInterceptBody-len(body))/delta {
			return nil, errors.New("rewrite exceeds intercept limit")
		}
		return bytes.ReplaceAll(body, from, to), nil
	}
	spans := rx.FindAllIndex(body, 4097)
	if len(spans) == 0 {
		return nil, nil
	}
	if len(spans) > 4096 {
		return nil, errors.New("too many regexp matches")
	}
	size := len(body)
	for _, span := range spans {
		size -= span[1] - span[0]
	}
	if len(to) > (target.MaxInterceptBody-size)/len(spans) {
		return nil, errors.New("rewrite exceeds intercept limit")
	}
	out := make([]byte, 0, size+len(to)*len(spans))
	offset := 0
	for _, span := range spans {
		out = append(out, body[offset:span[0]]...)
		out = append(out, to...)
		offset = span[1]
	}
	return append(out, body[offset:]...), nil
}

func (s *Stack) Transform(ctx context.Context, targetName string, body []byte) ([]byte, error) {
	if ctx.Value(s) != nil {
		return body, errors.New("recursive transform")
	}
	if len(body) > target.MaxInterceptBody {
		return body, errors.New("input exceeds hook limit")
	}
	out := body
	owned := false
	var guardCtx context.Context
	for _, m := range s.snapshot() {
		for _, h := range m.hooks {
			if h.Target != targetName || h.Transform == nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return body, err
			}
			m.run.Lock()
			if m.draining.Load() || m.ctx.Err() != nil {
				m.run.Unlock()
				break
			}
			if !owned {
				out = bytes.Clone(body)
				// A mod already inherits the stack's context. Only a distinct
				// caller needs a second cancellation path. Custom contexts may
				// contain uncomparable values, even inside interface fields.
				if !reflect.ValueOf(ctx).Comparable() || ctx != s.ctx {
					guardCtx = context.WithValue(ctx, s, true)
				}
				owned = true
			}
			next, err := m.runTransform(s, guardCtx, h, out)
			if err != nil {
				return body, err
			}
			if len(next) > target.MaxInterceptBody {
				return body, errors.New("output exceeds hook limit")
			}
			out = next
		}
	}
	return out, nil
}

// runTransform holds m.run through the callback and releases it on return.
// A nil caller means the stack context, so the mod can own the guard.
func (m *installed) runTransform(s *Stack, caller context.Context, h Hook, body []byte) ([]byte, error) {
	defer m.run.Unlock()
	parent := caller
	if parent == nil {
		if m.guard == nil {
			m.guard = context.WithValue(m.ctx, s, true)
		}
		parent = m.guard
	}
	call, cancel := context.WithCancel(parent)
	defer cancel()
	if caller != nil {
		stop := context.AfterFunc(m.ctx, cancel)
		defer stop()
	}
	return h.Transform(call, body)
}
