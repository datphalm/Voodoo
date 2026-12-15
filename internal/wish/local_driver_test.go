package wish

import (
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
)

func TestCompileLocalDriver(t *testing.T) {
	for _, tc := range []struct{ driver, backend, payload string }{
		{"native", "", `{"pattern":"56 44 50 31 ?? ?? ?? ?? 53 43 4F 52","score":123}`},
		{"gfx", "dx11", `{"source":"float4 main() : SV_Target { return float4(0,1,0,1); }"}`},
		{"gfx", "dx12", `{"source":"float4 main() : SV_Target { return float4(0,1,0,1); }"}`},
		{"vm", "jvm", `{"path":"/root/player/score","value":123}`},
		{"net", "", `{"rules":[{"field":"message","scope":"both","from":"one","to":"two"}]}`},
	} {
		name := tc.driver
		if tc.backend != "" {
			name += "-" + tc.backend
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := Spec{ID: "demo", Target: "local", Action: "vdp.invoke", Name: "recipe.apply", Driver: tc.driver, Backend: tc.backend, Args: []byte(tc.payload)}
			bundle, err := Compile(ctx, s, nil)
			if err != nil {
				t.Fatal(err)
			}
			out := t.TempDir()
			if err := bundle.Write(out); err != nil {
				t.Fatal(err)
			}
			if _, err := modpkg.LoadLocalDriver(ctx, out, false); err == nil {
				t.Fatal("wish missing its required lock was accepted")
			}
			if err := runtime.WriteLock(out); err != nil {
				t.Fatal(err)
			}
			pkg, err := modpkg.LoadLocalDriver(ctx, out, false)
			if err != nil || pkg.Spec.Name != tc.driver || pkg.Manifest.Lock == nil || !pkg.Manifest.Lock.Required {
				t.Fatal("invalid wish package", err)
			}
			if err := os.WriteFile(filepath.Join(out, "mod.toml"), append(bundle.Manifest, '\n'), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := modpkg.LoadLocalDriver(ctx, out, false); err == nil {
				t.Fatal("tampered wish was accepted")
			}
			for _, change := range []func(*Spec){
				func(s *Spec) { s.Target = "other" },
				func(s *Spec) { s.Name = "recipe.export" },
				func(s *Spec) { s.Backend = "-command" },
				func(s *Spec) { s.Driver = "../vm" },
				func(s *Spec) { s.Selector = "*" },
				func(s *Spec) { s.Args = []byte(`{"token":"forbidden"}`) },
				func(s *Spec) { s.Args = []byte(`{"toml":"nested"}`) },
				func(s *Spec) { s.Args = []byte(`{"rules":[],"host":"untrusted"}`) },
			} {
				bad := s
				change(&bad)
				if _, err := Compile(ctx, bad, nil); err == nil {
					t.Fatalf("accepted invalid driver wish %+v", bad)
				}
			}
		})
	}
}
