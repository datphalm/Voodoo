package modpkg

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/runtime"
	"voodoo/internal/target"
)

func TestLocalDriverRecipes(t *testing.T) {
	isolateStateDir(t)
	root := filepath.Join("..", "..", "examples", "drivers", "recipes")
	files, err := filepath.Glob(filepath.Join(root, "*", "mod.toml"))
	if err != nil || len(files) < 10 {
		t.Fatalf("expected local driver recipes, got %d: %v", len(files), err)
	}
	for _, file := range files {
		t.Run(filepath.Base(filepath.Dir(file)), func(t *testing.T) {
			pkg, err := LoadLocalDriver(t.Context(), file, false)
			if err != nil {
				t.Fatal(err)
			}
			d := pkg.Spec
			backend, err := LocalDriverBackend(d)
			if err != nil {
				t.Fatal(err)
			}
			name := d.Name
			if name != backend {
				name += "-" + backend
			}
			if name != filepath.Base(filepath.Dir(file)) || string(pkg.Action.Node) != d.Name+"/"+LocalDriverNode(d.Name) || pkg.Action.Name != "recipe.apply" || !json.Valid(pkg.Action.Args) {
				t.Fatalf("incorrect recipe binding %+v %+v", d, pkg.Action)
			}
			data, err := os.ReadFile(file)
			if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != pkg.SHA256 {
				t.Fatal("wrong manifest digest", err)
			}
		})
	}
}

func TestLocalDriverPolicy(t *testing.T) {
	isolateStateDir(t)
	source, err := os.ReadFile(filepath.Join("..", "..", "examples", "drivers", "recipes", "vm-jvm", "mod.toml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, tc := range []struct{ from, to string }{
		{`"local"`, `"local","*"`},
		{`"vdp"`, `"vdp","graph"`},
		{`schema = 3`, "schema = 3\nentry = 'mod.js'"},
		{`voodoo-driver-vm.exe`, `../voodoo-driver-vm.exe`},
		{`voodoo-driver-vm.exe`, `voodoo-driver-net.exe`},
		{`"jvm"`, `"jvm","-target","other"`},
		{`"jvm"`, `"vulkan"`},
		{`"apply"`, `"timer:1s"`},
		{`"vdp.invoke"`, `"graph.invoke"`},
		{`"recipe.apply"`, `"gc"`},
		{`"root"`, `"player"`},
		{`"driver":"vm"`, `"driver":"net"`},
		{`"driver":"vm"`, `"driver":"net","driver":"vm"`},
		{`"driver":"vm"`, `"Driver":"vm"`},
		{`"driver":"vm"`, `"driver":"vm","token":"secret"`},
		{`"value":325`, `"value":325,"value":9`},
		{`"value":325`, `"value":325,"pid":123`},
		{`"/root/player/score"`, `"/root/../score"`},
		{`[rules.replay]`, "[layer]\n[rules.replay]"},
		{`[rules.replay]`, "[expose]\n[rules.replay]"},
		{`[rules.replay]`, "[anchors]\nselectors = ['*']\n[rules.replay]"},
		{`[rules.replay]`, "[rules.replay]\nselector = '*'"},
	} {
		body := strings.Replace(string(source), tc.from, tc.to, 1)
		if body == string(source) {
			t.Fatalf("bad test with %q", tc.from)
		}
		if err := os.WriteFile(filepath.Join(dir, "mod.toml"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadLocalDriver(t.Context(), dir, false); err == nil {
			t.Errorf("accepted substitution %q", tc.to)
		}
	}
}

func TestLocalDriverStorage(t *testing.T) {
	isolateStateDir(t)
	ctx := t.Context()
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "drivers", "recipes", "native", "mod.toml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(dir string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "mod.toml"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cache := filepath.Join(target.DataDir(), "cache", "mods", "native")
	write(cache, data)
	for _, bad := range []string{"", cache, "https://127.0.0.1:1/mod.toml", "http://127.0.0.1:1", "file:///mod.toml", `\\127.0.0.1\share\mod.toml`, dir + ":stream"} {
		if _, err := LoadLocalDriver(ctx, bad, false); err == nil {
			t.Errorf("accepted source %q", bad)
		}
	}
	write(dir, data)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := LoadLocalDriver(cancelled, dir, false); err == nil {
		t.Fatal("ignored cancellation")
	}
	if _, err := LoadLocalDriver(ctx, dir, true); err == nil {
		t.Fatal("missing lock accepted")
	}
	if err := runtime.WriteLock(dir); err != nil {
		t.Fatal(err)
	}
	pkg, err := LoadLocalDriver(ctx, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	write(dir, append(data, '\n'))
	if _, err := LoadLocalDriver(ctx, dir, true); err == nil {
		t.Fatal("changed document accepted with stale lock")
	}
	if err := runtime.WriteLock(dir); err != nil {
		t.Fatal(err)
	}
	if err := pkg.validate(true, pkg.SHA256); err == nil {
		t.Fatal("new lock authorized a different in-memory document")
	}
	if _, err := LoadLocalDriver(ctx, dir, true); err != nil {
		t.Fatal(err)
	}
	write(dir, append(data, []byte("\n[lock]\nrequired = true\n")...))
	if _, err := LoadLocalDriver(ctx, dir, false); err == nil {
		t.Fatal("ignored required lock")
	}
}
