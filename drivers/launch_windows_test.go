//go:build windows && amd64

package drivers_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/cdp"
	"voodoo/internal/graph"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
	"voodoo/internal/vdp"
)

// Snapshot the entire clean build, including the interpreter script and
// shader companions. A cached Python module or a side file is a failure too.
func targetHashes(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	hashes := make(map[string]string, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			t.Fatalf("unexpected target entry %s", entry.Name())
		}
		b, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		hashes[entry.Name()] = hex.EncodeToString(sum[:])
	}
	return hashes
}

// Check the real image on disk as well as the provider-reported PID. pin
// holds the original process alive as a kernel object through the exit check.
func pinImage(t *testing.T, pid uint32, expected string) func() {
	t.Helper()
	exited := pin(t, pid)
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(h)
	var path [32768]uint16
	n := uint32(len(path))
	query := syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW")
	if ok, _, err := query.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&path[0])), uintptr(unsafe.Pointer(&n))); ok == 0 {
		t.Fatal(err)
	}
	if actual := syscall.UTF16ToString(path[:n]); !strings.EqualFold(actual, expected) {
		t.Fatalf("PID %d is %s, expected %s", pid, actual, expected)
	}
	t.Logf("verified PID %d (%s)", pid, filepath.Base(expected))
	return exited
}

func TestExternalLaunch(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	dir := filepath.Join(t.TempDir(), "clean applications")
	buildTargets := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-NonInteractive",
		"-File", "../examples/drivers/targets/build.ps1", "-OutDir", dir)
	if out, err := buildTargets.CombinedOutput(); err != nil {
		t.Fatalf("build external targets: %v\n%s", err, out)
	}
	before := targetHashes(t, dir)
	cli := compileCLI(t, t.TempDir())
	for _, test := range []struct{ provider, backend, file, root string }{
		{"vm", "jvm", "Counter.class", "vm/root"},
		{"vm", "python", "counter.py", "vm/root"},
		{"native", "", "host.exe", "native/fixture"},
		{"gfx", "dx11", "host.exe", "gfx/pipeline"},
		{"net", "", "host.exe", "net/loopback"},
		{"gfx", "vulkan", "preview.exe", "gfx/pipeline"},
	} {
		name := test.backend
		if name == "" {
			name = test.provider
		}
		t.Run(name, func(t *testing.T) {
			target := filepath.Join(dir, test.file)
			digest := before[test.file]
			if digest == "" {
				t.Fatalf("missing external target %s", target)
			}
			image := target
			switch test.backend {
			case "jvm":
				image = filepath.Join(os.Getenv("JAVA_HOME"), "bin", "java.exe")
			case "python":
				image = filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Python", "Python314", "python.exe")
			}
			exe := build(t, test.provider, test.backend)
			sc := isolatedHost(t, t.TempDir())
			c := hostCLI{cli, sc.Info()}
			// If a check aborts, still close this private workspace before
			// its profile, test builds and target directory are removed.
			defer func() {
				if t.Failed() {
					ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					if _, err := sidecar.Call(ctx, &c.info, "undo.target", session.Request{Target: "local"}); err != nil {
						t.Errorf("launch cleanup: %v", err)
					}
				}
			}()
			base := []string{"vdp", "connect", "--command", exe, "--json", "--"}
			if test.backend != "" {
				base = append(base, "-backend", test.backend)
			}
			connect := func(ok bool, args ...string) {
				t.Helper()
				out := c.command(t, "", ok, append(base, args...)...)
				if ok {
					w := parse[vdp.Welcome](t, out)
					if w.Driver != test.provider || w.Version != 1 {
						t.Fatal("unexpected external driver handshake")
					}
				}
			}
			connect(false, "-launch", test.file, "-allow-sha256", digest)
			connect(false, "-launch", target)
			connect(false, "-allow-sha256", digest)
			connect(false, "-launch", target, "-allow-sha256", "malformed")
			driverClaims(t, 0)

			// Authorization precedes opening the external application. An
			// invalid digest must fail at the first authenticated observation.
			connect(true, "-launch", target, "-allow-sha256", strings.Repeat("0", 64))
			wrong := pinImage(t, uint32(driverClaims(t, 1)[0].PID), exe)
			field := "pid"
			if test.provider == "net" {
				field = "server"
			}
			c.reject(t, "graph", "read", test.root, field)
			c.cli(t, "undo", "local")
			wrong()
			driverClaims(t, 0)

			connect(true, "-launch", target, "-allow-sha256", digest)
			done := []func(){pinImage(t, uint32(driverClaims(t, 1)[0].PID), exe)}
			if test.backend != "" && parse[string](t, c.read(t, test.root, "backend")) != test.backend {
				t.Fatal("wrong live backend")
			}
			if test.provider == "net" {
				done = append(done, c.checkLaunchTLS(t, exe, target)...)
			} else {
				pid := parse[uint32](t, c.read(t, test.root, "pid"))
				done = append(done, pinImage(t, pid, image))
				if test.provider == "gfx" {
					c.checkLaunchShader(t, test.backend)
				} else {
					c.checkLaunchScore(t, test.root)
				}
				if parse[uint32](t, c.read(t, test.root, "pid")) != pid {
					t.Fatal("live mutation restarted target")
				}
			}
			if f, err := os.OpenFile(target, os.O_WRONLY, 0); err == nil {
				f.Close()
				t.Fatal("launch file writable during session")
			} else if !errors.Is(err, syscall.Errno(32)) && !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
				t.Fatalf("unexpected sharing check: %v", err)
			}
			c.cli(t, "undo", "local")
			for _, exited := range done {
				exited()
			}
			driverClaims(t, 0)
			checkProviders(t, c.cli(t, "vdp", "list"), nil)
			// Open without truncation. The exact operation denied by the
			// live pin must now succeed.
			f, err := os.OpenFile(target, os.O_WRONLY, 0)
			if err != nil {
				t.Fatalf("target still pinned after shutdown: %v", err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(targetHashes(t, dir), before) {
				t.Fatal("external build modified by launch")
			}
			t.Logf("verified undo, %d clean exits, no pending claims, %d unchanged target files", len(done), len(before))
		})
	}
}

func (c hostCLI) launchAction(t *testing.T, node, name, args string) json.RawMessage {
	t.Helper()
	result := parse[graph.Effect](t, c.cli(t, "graph", "invoke", node, name, "--value", args))
	if result.UndoID != "" || len(result.Value) == 0 {
		t.Fatalf("missing value or exposed receipt on %s", name)
	}
	return result.Value
}

func (c hostCLI) checkLaunchScore(t *testing.T, root string) {
	t.Helper()
	node := root
	if root == "vm/root" {
		node = "vm/player"
		if !parse[struct{ Launch bool }](t, c.read(t, root, "evidence")).Launch ||
			parse[int](t, c.read(t, root, "level")) != 7 {
			t.Fatal("missing external VM evidence")
		}
	}
	if parse[int](t, c.read(t, node, "score")) != 107 {
		t.Fatal("missing external score")
	}
	edit := parse[graph.Effect](t, c.cli(t, "graph", "write", node, "score", "--expected", "0", "--value", "325"))
	if edit.UndoID != "" || string(edit.Value) != "325" {
		t.Fatal("unexpected external write result")
	}
	c.reject(t, "graph", "write", node, "score", "--expected", "0", "--value", "326")
	if root == "vm/root" {
		count := parse[int](t, c.read(t, root, "collections"))
		c.launchAction(t, root, "gc", "{}")
		if parse[int](t, c.read(t, root, "collections")) <= count {
			t.Fatal("no collection observed")
		}
	}
	if parse[int](t, c.read(t, node, "score")) != 325 {
		t.Fatal("external live mutation did not persist")
	}
	t.Log("external score 107 -> 325")
}

func (c hostCLI) checkLaunchShader(t *testing.T, backend string) {
	t.Helper()
	const root = "gfx/pipeline"
	pixel := func() []int { return parse[[]int](t, c.read(t, root, "pixel")) }
	if !slices.Equal(pixel(), []int{255, 0, 0, 255}) {
		t.Fatal("no baseline red render")
	}
	source := "float4 main(): SV_Target { return float4(0,1,0,1); }"
	if backend == "vulkan" {
		source = "#version 450\nlayout(location=0) out vec4 color; void main(){color=vec4(0,1,0,1);}"
	}
	args, err := json.Marshal(map[string]string{"source": source})
	if err != nil {
		t.Fatal(err)
	}
	c.launchAction(t, root, "shader.push", string(args))
	if !slices.Equal(pixel(), []int{0, 255, 0, 255}) {
		t.Fatal("no live green render")
	}
	c.reject(t, "graph", "invoke", root, "shader.push", "--value", `{"source":"invalid shader"}`)
	if !slices.Equal(pixel(), []int{0, 255, 0, 255}) {
		t.Fatal("invalid shader disrupted active pipeline")
	}
	if backend == "vulkan" {
		stats := parse[struct {
			External      bool
			Layer         string
			PipelineBinds uint64
		}](t, c.read(t, root, "stats"))
		if !stats.External || stats.Layer != "VK_LAYER_VOODOO_live" || stats.PipelineBinds < 3 {
			t.Fatal("missing external Vulkan layer bind evidence")
		}
	}
	t.Log("external pixel red -> green")
}

func (c hostCLI) checkLaunchTLS(t *testing.T, exe, target string) []func() {
	t.Helper()
	const node = "net/loopback"
	type client struct {
		PID                           uint32
		Backend, Protocol, Thumbprint string
		Reads, Writes                 int
	}
	server := parse[struct {
		PID        uint32
		Port       int
		Thumbprint string
	}](t, c.read(t, node, "server"))
	if server.Port <= 0 || cdp.ListenerPID(server.Port) != int(server.PID) || len(server.Thumbprint) != 64 {
		t.Fatal("loopback endpoint or certificate identity mismatch")
	}
	dir := filepath.Join(filepath.Dir(exe), "testdata", "fixture")
	done := []func(){pinImage(t, server.PID, filepath.Join(dir, "server-fixture.exe"))}
	peers := map[uint32]client{}
	for _, peer := range parse[[]client](t, c.read(t, node, "clients")) {
		image := filepath.Join(dir, "openssl-fixture.exe")
		if peer.Backend == "schannel" {
			image = target
		}
		if peer.Thumbprint != server.Thumbprint || peers[peer.PID].PID != 0 {
			t.Fatal("client certificate or process mismatch")
		}
		done = append(done, pinImage(t, peer.PID, image))
		peers[peer.PID] = peer
	}
	c.launchAction(t, node, "rule.add", `{"field":"message","from":"hello","to":"world","scope":"both"}`)
	results := c.launchAction(t, node, "batch", `{"body":"{\"message\":\"hello\"}"}`)
	type exchange struct {
		client
		Sent, Received, Original string
		Changed                  bool
	}
	rows := parse[[]exchange](t, results)
	seen := map[string]bool{}
	for _, row := range rows {
		peer := peers[row.PID]
		if peer.PID == 0 || row.Backend != peer.Backend || row.Protocol != peer.Protocol ||
			row.Thumbprint != server.Thumbprint || row.Writes <= peer.Writes || row.Reads <= peer.Reads ||
			!row.Changed || row.Original != `{"message":"hello"}` || row.Sent != `{"message":"world"}` || row.Received != row.Sent {
			t.Fatal("unverified external TLS exchange")
		}
		seen[row.Backend+"/"+row.Protocol] = true
	}
	if !seen["schannel/http"] || !seen["schannel/ws"] || !seen["openssl/http"] || !seen["openssl/ws"] ||
		!slices.Equal(parse[[]exchange](t, c.read(t, node, "trace")), rows) {
		t.Fatal("missing loopback trace or transport")
	}
	t.Logf("127.0.0.1:%d, pinned TLS HTTP and WebSocket echoes transformed and traced", server.Port)
	return done
}
