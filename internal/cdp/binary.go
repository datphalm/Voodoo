package cdp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"voodoo/internal/proto"
	"voodoo/internal/runtime"
	"voodoo/internal/sandbox"
	"voodoo/internal/target"
	"voodoo/internal/wasm"
)

type BinaryRule struct {
	Name         string               `json:"-"`
	URL          string               `json:"url"`
	ResourceType string               `json:"resourceType"`
	Format       string               `json:"format"`
	Encoding     string               `json:"encoding,omitempty"`
	Options      *wasm.Options        `json:"options,omitempty"`
	Path         string               `json:"path,omitempty"`
	Value        json.RawMessage      `json:"value,omitempty"`
	Observe      func(string, []byte) `json:"-"`
}

// Fetch responses run before navigation. Extract them once, before starting
// ordinary timer, graph and bus rules.
func BinaryRules(m *runtime.Manifest, observe func(string, []byte)) ([]BinaryRule, error) {
	var out []BinaryRule
	gate, err := sandbox.NewGate(m.Mod.Schema, m.Mod.Capabilities)
	if err != nil {
		return nil, err
	}
	keep := make([]runtime.Rule, 0, len(m.Rules))
	for _, r := range m.Rules {
		if r.Trigger != "fetch.response" {
			keep = append(keep, r)
			continue
		}
		if r.Predicate != "" || r.Selector != "" || !json.Valid([]byte(r.Args)) {
			return nil, errors.New("fetch.response requires only URL-scoped JSON arguments")
		}
		b := BinaryRule{Name: r.Name, ResourceType: "Fetch", Observe: observe}
		dec := json.NewDecoder(strings.NewReader(r.Args))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil {
			return nil, err
		}
		if err := gate.CheckURL(strings.Replace(b.URL, ":*/", ":1/", 1)); err != nil {
			return nil, err
		}
		switch r.Action {
		case "wasm.inspect", "wasm.rewrite":
			if b.Format != "" && b.Format != "wasm" || b.Path != "" || b.Value != nil || b.Encoding != "" || (r.Action == "wasm.rewrite") != (b.Options != nil) {
				return nil, errors.New("invalid WASM transform")
			}
			b.Format = "wasm"
		case "proto.inspect", "proto.edit":
			if b.Format != "protobuf" && b.Format != "msgpack" || b.Options != nil || (r.Action == "proto.edit") != (b.Path != "" && b.Value != nil) || (b.Path == "") != (b.Value == nil) {
				return nil, errors.New("invalid wire transform")
			}
		default:
			return nil, fmt.Errorf("unknown fetch action %q", r.Action)
		}
		if _, err := b.compile(); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	m.Rules = keep
	return out, nil
}

func (b BinaryRule) compile() (*rule, error) {
	spec := target.Intercept{Name: b.Name, URL: b.URL, ResourceType: b.ResourceType, Stage: "Response"}
	pat, err := spec.Pattern()
	if err != nil {
		return nil, err
	}
	r := &rule{Intercept: spec, pattern: pat, binary: &b}
	r.enabled.Store(true)
	return r, nil
}

func (b *BinaryRule) transform(body []byte) ([]byte, error) {
	var data []byte
	var err error
	if b.Format == "wasm" {
		if b.Options != nil {
			data, _, err = wasm.Rewrite(body, *b.Options)
		} else {
			_, err = wasm.Inspect(body)
		}
	} else if b.Path != "" {
		data, err = proto.Edit(b.Format, b.Encoding, body, b.Path, b.Value)
	} else {
		_, err = proto.Decode(b.Format, b.Encoding, body)
	}
	if err != nil {
		return nil, err
	}
	if b.Observe != nil {
		b.Observe(b.Format, body)
	}
	if bytes.Equal(data, body) {
		return nil, nil
	}
	return data, nil
}
