package diff

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

//go:embed browser.js
var browserJS string

type Store struct {
	Database string `json:"database"`
	Store    string `json:"store"`
}

type Watch struct {
	Memory string `json:"memory"`
	Offset uint32 `json:"offset"`
	Length uint32 `json:"length"`
}

type Browser struct {
	Globals         []string                                               `json:"globals,omitempty"`
	LocalStorage    []string                                               `json:"localStorage,omitempty"`
	AllLocalStorage bool                                                   `json:"allLocalStorage,omitempty"`
	IndexedDB       []Store                                                `json:"indexedDB,omitempty"`
	WASM            []Watch                                                `json:"wasm,omitempty"`
	Eval            func(context.Context, string) (json.RawMessage, error) `json:"-"`
}

func (b Browser) eval(ctx context.Context, s Snapshot) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.Eval == nil {
		return nil, errors.New("missing browser evaluator")
	}
	if len(b.Globals)+len(b.LocalStorage)+len(b.IndexedDB)+len(b.WASM) > 256 || len(b.IndexedDB) > 16 {
		return nil, errors.New("too many browser watches")
	}
	for i, path := range b.Globals {
		for _, prior := range b.Globals[:i] {
			if path == prior || strings.HasPrefix(path, prior+".") || strings.HasPrefix(prior, path+".") {
				return nil, errors.New("overlapping global watches")
			}
		}
	}
	for i, store := range b.IndexedDB {
		for _, prior := range b.IndexedDB[:i] {
			if store == prior {
				return nil, errors.New("duplicate IndexedDB store")
			}
		}
	}
	for i, w := range b.WASM {
		if w.Length == 0 || w.Length > 8192 || w.Memory == "" {
			return nil, errors.New("invalid WASM watch")
		}
		for _, other := range b.WASM[:i] {
			if w.Memory == other.Memory && uint64(w.Offset) < uint64(other.Offset)+uint64(other.Length) && uint64(other.Offset) < uint64(w.Offset)+uint64(w.Length) {
				return nil, errors.New("overlapping WASM watches")
			}
		}
	}
	cfg, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	if len(cfg) > 32768 {
		return nil, errors.New("browser watch configuration exceeds 32 KiB")
	}
	input := "null"
	if s != nil {
		payload := make(Snapshot)
		for _, k := range []Layer{Page, Globals, LocalStorage, IndexedDB, WASM} {
			if len(s[k]) > 0 {
				payload[k] = s[k]
			}
		}
		if err := payload.Validate(); err != nil {
			return nil, err
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		if len(data) > 64<<10 {
			return nil, errors.New("browser restore payload exceeds 64 KiB")
		}
		quoted, _ := json.Marshal(string(data))
		input = "JSON.parse(" + string(quoted) + ")"
	}
	return b.Eval(ctx, "("+browserJS+")("+string(cfg)+","+input+")")
}

func (b Browser) Capture(ctx context.Context) (Snapshot, error) {
	raw, err := b.eval(ctx, nil)
	if err != nil {
		return nil, err
	}
	// v0.2 Eval truncates deep objects and individual strings. The page sends
	// small ASCII chunks and rejects states beyond the total transport cap.
	var parts []string
	if len(raw) > 16<<10 || json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
		return nil, errors.New("incomplete browser snapshot")
	}
	data, err := base64.StdEncoding.DecodeString(strings.Join(parts, ""))
	if err != nil {
		return nil, fmt.Errorf("browser snapshot: %w", err)
	}
	var out Snapshot
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if len(out[Page]["origin"]) == 0 {
		return nil, errors.New("missing browser origin")
	}
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return out, nil
}

func (b Browser) Restore(ctx context.Context, s Snapshot) error {
	if len(s[Page]["origin"]) == 0 {
		return errors.New("missing browser origin")
	}
	result, err := b.eval(ctx, s)
	if err != nil {
		return err
	}
	if string(result) != "true" {
		return errors.New("browser did not confirm restoration")
	}
	return nil
}
