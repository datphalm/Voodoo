package conformance

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"voodoo/internal/vdp"
)

func source(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("../../..", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func require(t *testing.T, content string, fragments ...string) {
	t.Helper()
	for _, text := range fragments {
		if !strings.Contains(content, text) {
			t.Errorf("missing %q", text)
		}
	}
}

func TestProtocolSpec(t *testing.T) {
	spec := source(t, "docs/VDP_V1_SPEC.md")
	for _, method := range []string{vdp.MethodHello, vdp.MethodQuery, vdp.MethodRead, vdp.MethodWrite, vdp.MethodInvoke,
		vdp.MethodSubscribe, vdp.MethodUnsubscribe, vdp.MethodEvent, vdp.MethodRollback, vdp.MethodClose} {
		require(t, spec, "| `"+method+"` |")
	}
	require(t, spec, hello[4:], closeFrame[4:], "39 00 00 00", "-32601", "-32602", "-32001", "-32000",
		"VOODOO_VDP_TOKEN", "VOODOO_VDP_SESSION", vdp.PipePrefix, "1,048,576")
	for _, m := range regexp.MustCompile(`\]\((\.\./[^)]+)\)`).FindAllStringSubmatch(spec, -1) {
		if _, err := os.Stat(filepath.Join("../../../docs", m[1])); err != nil {
			t.Error(err)
		}
	}
	for _, line := range strings.Split(spec, "\n") {
		if strings.HasPrefix(line, "{\"jsonrpc\"") {
			if _, err := vdp.DecodeFrame([]byte(line)); err != nil {
				t.Error(err, line)
			}
		}
	}
}

func TestFootprint(t *testing.T) {
	for _, pair := range [][2]string{{"go/vdp.go", "go/example/main.go"}, {"ts/vdp.mts", "ts/example.mts"},
		{"python/vdp.py", "python/example.py"}, {"rust/vdp.rs", "rust/example.rs"}, {"cpp/vdp.hpp", "cpp/example.cpp"}} {
		for i, file := range pair {
			code := source(t, "sdk/vdp/"+file)
			limit := []int{200, 50}[i]
			if lines := strings.Count(strings.TrimSuffix(code, "\n"), "\n") + 1; lines >= limit {
				t.Errorf("%s has %d lines, want <%d", file, lines, limit)
			}
		}
	}
	deps, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "../go/example").CombinedOutput()
	if err != nil || strings.Join(strings.Fields(string(deps)), " ") != "voodoo/sdk/vdp/go voodoo/sdk/vdp/go/example" {
		t.Errorf("non-standard Go dependencies: %s (%v)", deps, err)
	}
	if strings.Contains(source(t, "sdk/vdp/rust/Cargo.toml"), "[dependencies]") ||
		strings.Count(source(t, "sdk/vdp/rust/Cargo.lock"), "[[package]]") != 1 {
		t.Error("unexpected Rust dependencies")
	}
}

func TestWorkflows(t *testing.T) {
	ci := source(t, ".github/workflows/ci.yml")
	release := source(t, ".github/workflows/release.yml")
	require(t, ci, "workflow_call:", "windows-latest", "ubuntu-latest", "macos-latest", "CGO_ENABLED: \"0\"",
		"go build ./cmd/... ./drivers/...", "go vet ./...", "go test -p 1 -race -count=1 ./...", "VOODOO_SDK_REQUIRED: \"1\"",
		"windows/amd64, linux/amd64, darwin/amd64, darwin/arm64", "packaging/release.py --platform", "-eq 9",
		"windows_fixtures:", "type: boolean\n        default: false",
		"github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main' && inputs.windows_fixtures",
		"verify-drivers.ps1 -RaceChildren", "audit-drivers.ps1 -RequireBuild -RequireClean")
	require(t, release, "tags:", "uses: ./.github/workflows/ci.yml", "needs: verify", "CGO_ENABLED: \"0\"",
		"packaging/release.py --build", "android|audio|fsclip|sysmon|native|gfx|vm|net",
		"sha256sum voodoo-* > SHA256SUMS", "sha256sum --check SHA256SUMS", "-eq 15", "--verify-tag")
	// The 36 commands, four native bundles, four support files and the
	// offline playground must all be covered by the checksum list.
	require(t, release, "-eq 36", "-eq 40", "-eq 45",
		"sha256sum install.sh install.ps1 THIRD_PARTY_NOTICES.txt package-manifests.zip playground.zip >> SHA256SUMS")
	pin := regexp.MustCompile(`^actions/[a-z-]+@[a-f0-9]{40}$`)
	for _, workflow := range []string{ci, release} {
		require(t, workflow, "contents: read", "persist-credentials: false", "go-version-file: go.mod", "git diff --exit-code -- go.mod go.sum")
		for line := range strings.Lines(workflow) {
			if strings.ContainsRune(line, '\t') {
				t.Fatal("tab in workflow")
			}
			if _, ref, ok := strings.Cut(line, "uses: "); ok && !strings.HasPrefix(ref, "./") && !pin.MatchString(strings.Fields(ref)[0]) {
				t.Errorf("unverified action %s", ref)
			}
		}
	}
	if strings.Contains(ci, "contents: write") || strings.Contains(ci, "pull_request_target") ||
		strings.Count(release, "contents: write") != 1 {
		t.Fatal("workflow permissions")
	}
}
