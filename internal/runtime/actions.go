package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"voodoo/internal/graph"
	"voodoo/internal/proto"
	"voodoo/internal/shader"
	"voodoo/internal/wasm"
)

type UIAAction struct {
	Action   string       `json:"action"`
	Node     graph.NodeID `json:"node,omitempty"`
	Selector string       `json:"selector,omitempty"`
	Value    *string      `json:"value,omitempty"`
}

type GhostAction struct {
	Action string `json:"action"`
	Name   string `json:"name,omitempty"`
	X, Y   int
}

type LayerAction struct {
	Text          string `json:"text"`
	Width, Height int32
	Opacity       uint8
}

// The same argument checks run during manifest preview and live installation.
func DecodeAction(r Rule, id string) (any, error) {
	if r.Selector != "" {
		return nil, errors.New("use the action's scoped arguments instead of a rule selector")
	}
	decode := func(dst any) error {
		d := json.NewDecoder(strings.NewReader(r.Args))
		d.DisallowUnknownFields()
		return d.Decode(dst)
	}
	switch r.Action {
	case "bus.deliver":
		var a struct{ Topic string }
		if err := decode(&a); err != nil {
			return nil, err
		}
		if !validTopic(a.Topic) || r.Trigger != "bus."+a.Topic {
			return nil, errors.New("deliver requires the same explicit bus trigger and topic")
		}
		return a.Topic, nil
	case "uia.action":
		var a UIAAction
		if err := decode(&a); err != nil {
			return nil, err
		}
		if (a.Node == "") == (a.Selector == "") || len(a.Node) > 2048 || len(a.Selector) > 2048 {
			return nil, errors.New("choose a UIA node or a single selector")
		}
		if a.Selector != "" {
			if _, err := graph.Filter(nil, graph.Selector{CSS: a.Selector}); err != nil {
				return nil, err
			}
		}
		switch a.Action {
		case "set-value":
			if a.Value == nil || strings.ContainsRune(*a.Value, 0) {
				return nil, errors.New("set-value requires text")
			}
		case "select", "toggle", "remove-from-selection":
			if a.Value != nil {
				return nil, errors.New("unexpected UIA value")
			}
		default:
			return nil, errors.New("expected a reversible UIA action")
		}
		return a, nil
	case "ghost":
		var a GhostAction
		if err := decode(&a); err != nil {
			return nil, err
		}
		switch a.Action {
		case "key", "text":
			if a.Name == "" || len(a.Name) > 4096 || strings.ContainsRune(a.Name, 0) || a.X != 0 || a.Y != 0 {
				return nil, errors.New("invalid input name")
			}
		case "click":
			if a.Name != "" || a.X < 0 || a.Y < 0 || a.X > 65535 || a.Y > 65535 {
				return nil, errors.New("invalid click position")
			}
		default:
			return nil, errors.New("expected key, text or click")
		}
		return a, nil
	case "layer":
		a := LayerAction{Opacity: 230}
		if err := decode(&a); err != nil {
			return nil, err
		}
		if a.Text == "" || len(a.Text) > 1024 || strings.ContainsRune(a.Text, 0) || a.Width < 0 || a.Height < 0 || a.Width > 16384 || a.Height > 16384 || a.Opacity == 0 {
			return nil, errors.New("invalid overlay text, dimensions or opacity")
		}
		return a, nil
	case "shader":
		var a shader.ShaderPatch
		if err := decode(&a); err != nil {
			return nil, err
		}
		a.Mod = id
		return a, shader.ValidatePatch(a)
	}
	return nil, errors.ErrUnsupported
}

func transform(kind string, data json.RawMessage) (json.RawMessage, error) {
	var packet struct {
		Base64 []byte `json:"base64"`
	}
	data = bytes.TrimSpace(data)
	var dst any = &packet
	if len(data) > 0 && data[0] == '"' {
		dst = &packet.Base64
	}
	if err := json.Unmarshal(data, dst); err != nil || len(packet.Base64) == 0 || len(packet.Base64) > 256<<10 {
		return nil, errors.New("expected 1..262144 base64-encoded bytes")
	}
	var result any
	var err error
	if kind == "proto" {
		result, err = proto.Decode("protobuf", "", packet.Base64)
	} else {
		result, err = wasm.Inspect(packet.Base64)
	}
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(result)
	if len(out) > 1<<20 {
		return nil, errors.New("transformed event exceeds 1 MiB")
	}
	return out, err
}
