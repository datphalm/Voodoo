package wish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/graph"
)

func TestBundleOutputGuards(t *testing.T) {
	b := Bundle{Manifest: []byte("[mod]\n")}
	for _, name := range []string{"mod.toml", "voodoo.lock", "unrelated.txt"} {
		dir := t.TempDir()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := b.Write(dir); !errors.Is(err, os.ErrExist) {
			t.Fatalf("write with existing %s: got %v, want os.ErrExist", name, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != "keep" {
			t.Fatal("replaced file", err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Fatalf("unexpected output alongside %s: %v, %v", name, entries, err)
		}
	}
	t.Run("link", func(t *testing.T) {
		dir := t.TempDir()
		link := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(dir, link); err != nil {
			t.Skip(err)
		}
		if b.Write(link) == nil {
			t.Fatal("wrote through destination link")
		}
		if _, err := os.Stat(filepath.Join(dir, "mod.toml")); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	})
}

func TestVerifyLegacyAndRejectAmbiguity(t *testing.T) {
	ctx := t.Context()
	spec := Spec{ID: "legacy", Target: "local", Action: "bus.publish", Topic: "ping", Value: []byte("1")}
	b, err := Compile(ctx, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	publish := func(context.Context, string, json.RawMessage) error { calls++; return nil }
	legacy := bytes.TrimSuffix(b.Manifest, []byte(lockRequirement))
	if bytes.Equal(legacy, b.Manifest) {
		t.Fatal("missing required lock")
	}
	for _, raw := range [][]byte{legacy, b.Manifest} {
		for _, artifact := range [][]byte{raw, bytes.ReplaceAll(raw, []byte("\n"), []byte("\r\n"))} {
			if err := Verify(ctx, artifact, nil, publish); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := Verify(ctx, bytes.Replace(b.Manifest, []byte("true"), []byte("false"), 1), nil, publish); err == nil {
		t.Fatal("accepted weakened lock")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := Verify(canceled, b.Manifest, nil, publish); !errors.Is(err, context.Canceled) || calls != 4 {
		t.Fatal(err, calls)
	}
	spec.Topic = "*"
	if _, err := Compile(ctx, spec, nil); err == nil {
		t.Fatal("wildcard bus publication")
	}
	spec.Action, spec.Topic, spec.Name, spec.Selector = "graph.write", "", "n", "["
	spec.Snapshot = []graph.Node{{ID: "p/1", Cells: []graph.StateCell{{Name: "n", Writable: true}}}}
	if _, err := Compile(ctx, spec, nil); err == nil {
		t.Fatal("malformed selector accepted with preselected node")
	}
}
