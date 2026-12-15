package modpkg

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The source is always a private, local directory. Fuzz its contents, never
// the lookup string, and never execute an entrypoint or contact a URL.
func FuzzModLoad(f *testing.F) {
	const base = "[mod]\nid='fixture'\n"
	const intercept = "[intercept.test]\nurl='http://127.0.0.1:8080/*'\nresource_type='Fetch'\nbody_file='body.json'\n"
	for _, seed := range []string{
		base, base + "entry='src/main.js'\n", base + "schema=3\n" + intercept,
		base + intercept, base + "entry='../other.js'\n", base + "entry='empty.js'\n",
		base + "id='duplicate'\n", "[mod]\nid='\xff'\n",
	} {
		f.Add([]byte(seed))
	}
	dir := f.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		f.Setenv(key, dir)
	}
	if err := os.Mkdir(filepath.Join(dir, "src"), 0700); err != nil {
		f.Fatal(err)
	}
	const body = `{"fixture":true}`
	for name, content := range map[string]string{"mod.js": "void 0", "src/main.js": "void 1", "body.json": body, "empty.js": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			f.Fatal(err)
		}
	}
	path := filepath.Join(dir, "mod.toml")
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 16<<10 {
			return
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		parsed, parseErr := ParseManifest(data)
		got, err := Load(t.Context(), dir, nil)
		if err != nil {
			if got != nil {
				t.Fatal("failed load returned a partial mod")
			}
			// These valid fixture layouts have all required files.
			if parseErr == nil && (parsed.Mod.Entry == "mod.js" || parsed.Mod.Entry == "src/main.js" || parsed.Mod.Entry == "") {
				for _, rule := range parsed.Intercepts {
					if rule.BodyFile != "" && rule.BodyFile != "body.json" {
						return
					}
				}
				t.Fatalf("failed to load complete local package: %v", err)
			}
			return
		}
		if parseErr != nil || got == nil || got.Manifest.Mod.ID != parsed.Mod.ID || got.Manifest.Mod.Entry != parsed.Mod.Entry ||
			got.Dir != dir || got.ManifestPath != path || got.Source != path || got.Cached {
			t.Fatal("local load accepted an invalid manifest or changed source identity")
		}
		if parsed.Mod.Entry != "" {
			rel, err := filepath.Rel(dir, got.EntryPath)
			if err != nil || !filepath.IsLocal(rel) || filepath.ToSlash(rel) != parsed.Mod.Entry {
				t.Fatal("entry path was not confined to the package")
			}
			info, err := os.Stat(got.EntryPath)
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				t.Fatal("loaded missing, empty or non-regular entry")
			}
		} else if got.EntryPath != "" {
			t.Fatal("unexpected script for a declarative mod")
		}
		if len(parsed.Intercepts) != len(got.Manifest.Intercepts) {
			t.Fatal("load changed intercept count")
		}
		for _, r := range got.Manifest.Intercepts {
			if r.BodyFile == "body.json" && !bytes.Equal(r.Body, []byte(body)) {
				t.Fatal("local intercept body changed")
			}
		}
	})
}
