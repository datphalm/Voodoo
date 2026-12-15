//go:build windows && amd64 && voodoo_stress

package drivers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/graph"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
)

type soakSample struct {
	handles, privateBytes, goroutines, files, processes int
}

// Measure the persistent test host, including its sidecar, after the cycle
// subtest has closed its own process handles. PrivateUsage is committed
// private memory, distinct from the working set and Go's heap counters.
func sampleSoakHost(t *testing.T, completed int) soakSample {
	t.Helper()
	runtime.GC()
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	kernel := soakKernel
	var handles uint32
	if ok, _, err := kernel.NewProc("GetProcessHandleCount").Call(uintptr(self), uintptr(unsafe.Pointer(&handles))); ok == 0 {
		t.Fatal(err)
	}
	var counters struct { // PROCESS_MEMORY_COUNTERS_EX on amd64
		Size, PageFaultCount uint32
		WorkingSetAndQuota   [8]uintptr
		PrivateUsage         uintptr
	}
	counters.Size = uint32(unsafe.Sizeof(counters))
	if ok, _, err := kernel.NewProc("K32GetProcessMemoryInfo").Call(uintptr(self), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size)); ok == 0 {
		t.Fatal(err)
	}
	if handles == 0 || counters.PrivateUsage == 0 {
		t.Fatal("empty process resource counters")
	}
	types, err := soakHandleTypes()
	if err != nil {
		t.Fatal(err)
	}
	workers, _ := runtime.ThreadCreateProfile(nil)
	s := soakSample{int(handles), int(counters.PrivateUsage), runtime.NumGoroutine(), types["File"], types["Process"]}
	if s.files == 0 {
		t.Fatal("no file handles in host snapshot")
	}
	t.Logf("host pid=%d cycles=%d handles=%d privateBytes=%d goroutines=%d files=%d processes=%d workers=%d types=%v",
		os.Getpid(), completed, s.handles, s.privateBytes, s.goroutines, s.files, s.processes, workers, types)
	return s
}

// Compare independent five-sample medians. Discard the first ten cycles
// for startup cost and tolerate isolated spikes from GC and worker threads.
func checkSoakGrowth(t *testing.T, samples []soakSample) {
	t.Helper()
	const window = 5
	if len(samples) < 2+2*window {
		t.Fatal("insufficient post-warmup samples")
	}
	median := func(rows []soakSample) soakSample {
		var h, p, g, f, c [window]int
		for i, s := range rows {
			h[i], p[i], g[i] = s.handles, s.privateBytes, s.goroutines
			f[i], c[i] = s.files, s.processes
		}
		slices.Sort(h[:])
		slices.Sort(p[:])
		slices.Sort(g[:])
		slices.Sort(f[:])
		slices.Sort(c[:])
		return soakSample{h[window/2], p[window/2], g[window/2], f[window/2], c[window/2]}
	}
	early := median(samples[2 : 2+window])
	late := median(samples[len(samples)-window:])
	t.Logf("host medians early=%+v late=%+v", early, late)
	if late.files > early.files || late.processes > early.processes {
		t.Errorf("persistent file or process handle growth: %+v -> %+v", early, late)
	}
	// Allow a small thread pool and allocator high-water changes. One
	// leaked handle or goroutine per cycle exceeds these budgets easily.
	if late.handles > early.handles+16 || late.privateBytes > early.privateBytes+(32<<20) || late.goroutines > early.goroutines+4 {
		t.Errorf("sustained host growth exceeds 16 handles, 32 MiB private commit or 4 goroutines: %+v -> %+v", early, late)
	}
}

type soakHost struct {
	info            sidecar.Info
	bundle          string
	handles, claims map[string]bool
	exited          int
}

func (host *soakHost) call(t *testing.T, op string, args session.Request) json.RawMessage {
	t.Helper()
	out, err := sidecar.Call(t.Context(), &host.info, op, args)
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return out
}

// Keep the original process objects pinned until undo completes. Windows
// may recycle a PID in a later cycle, so PID history alone cannot prove exit.
func (host *soakHost) cycle(t *testing.T, recipe string, req session.Request) {
	provider, backend, _ := strings.Cut(recipe, "-")
	root := map[string]graph.NodeID{"native": "native/fixture", "gfx": "gfx/pipeline", "vm": "vm/root", "net": "net/loopback"}[provider]
	read := func(node graph.NodeID, field string) json.RawMessage {
		t.Helper()
		out := host.call(t, "graph.read", session.Request{Target: "local", Node: node, Name: field})
		cell := parse[graph.StateCell](t, out)
		if cell.Name != field || len(cell.Value) == 0 {
			t.Fatalf("missing live %s.%s", node, field)
		}
		return cell.Value
	}

	var exits []func()
	defer func() {
		if t.Failed() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := sidecar.Call(ctx, &host.info, "undo.target", session.Request{Target: "local"}); err != nil {
				t.Errorf("cleanup after failure: %v", err)
			}
		}
		for _, exited := range exits {
			exited()
		}
		if !t.Failed() {
			host.exited += len(exits)
		}
	}()
	handle := appliedHandle(t, host.call(t, "driver.apply", req), recipe)
	claim := driverClaims(t, 1)[0]
	if host.handles[handle] || host.claims[claim.ID] {
		t.Fatal("reused undo handle or WAL claim")
	}
	host.handles[handle], host.claims[claim.ID] = true, true
	dir := filepath.Join(host.bundle, provider)
	pid := uint32(claim.PID)
	exits = append(exits, pinImage(t, pid, filepath.Join(dir, "voodoo-driver-"+provider+".exe")))
	checkProviders(t, host.call(t, "vdp.list", session.Request{Target: "local"}), []string{provider})
	if backend != "" && parse[string](t, read(root, "backend")) != backend {
		t.Fatalf("wrong backend for %s", recipe)
	}
	if provider == "net" {
		type peer struct {
			PID                           uint32
			Backend, Protocol, Thumbprint string
		}
		server := parse[peer](t, read(root, "server"))
		clients := parse[[]peer](t, read(root, "clients"))
		fixtures := filepath.Join(dir, "testdata", "fixture")
		if server.PID == pid || len(server.Thumbprint) != 64 || len(clients) != 4 {
			t.Fatal("incomplete TLS fixture group")
		}
		exits = append(exits, pinImage(t, server.PID, filepath.Join(fixtures, "server-fixture.exe")))
		seen := map[uint32]bool{pid: true, server.PID: true}
		want := map[string]bool{"schannel/http": true, "schannel/ws": true, "openssl/http": true, "openssl/ws": true}
		for _, client := range clients {
			transport := client.Backend + "/" + client.Protocol
			if seen[client.PID] || !want[transport] || client.Thumbprint != server.Thumbprint {
				t.Fatal("duplicate or mismatched TLS client")
			}
			delete(want, transport)
			seen[client.PID] = true
			exits = append(exits, pinImage(t, client.PID, filepath.Join(fixtures, client.Backend+"-fixture.exe")))
		}
		type rule struct{ Field, From, To, Scope string }
		if rules := parse[[]rule](t, read(root, "rules")); !slices.Equal(rules, []rule{{"message", "hello", "hello from VDP", "both"}}) {
			t.Fatal("missing live loopback rule")
		}
	} else {
		child := parse[uint32](t, read(root, "pid"))
		if child == pid || child == uint32(os.Getpid()) {
			t.Fatal("fixture PID aliases its driver or host")
		}
		exits = append(exits, pin(t, child))
		if provider == "gfx" {
			if !slices.Equal(parse[[]int](t, read(root, "pixel")), []int{0, 255, 0, 255}) {
				t.Fatal("live render was not green")
			}
		} else {
			node := root
			if provider == "vm" {
				node = "vm/player"
			}
			if parse[int](t, read(node, "score")) != 325 {
				t.Fatal("live score was not 325")
			}
		}
	}

	undo := session.Request{Target: "local", Name: handle}
	result := parse[struct {
		Mod      string
		Restored []string
	}](t, host.call(t, "undo.handle", undo))
	if result.Mod != req.Name || !slices.Equal(result.Restored, []string{"local"}) {
		t.Fatal("undo did not restore the requested local mod")
	}
	driverClaims(t, 0)
	checkProviders(t, host.call(t, "vdp.list", session.Request{Target: "local"}), nil)
	if _, err := sidecar.Call(t.Context(), &host.info, "undo.handle", undo); err == nil || !strings.Contains(err.Error(), "no active driver installation") {
		t.Fatalf("expected expired handle rejection, got %v", err)
	}
}

func TestLocalDriverRecipeSoak(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	profile := privateDir(t, ".")
	bundle := filepath.Join(profile, "soak drivers")
	stage := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-NonInteractive",
		"-File", "../scripts/stage-driver-fixtures.ps1", "-OutDir", bundle)
	if out, err := stage.CombinedOutput(); err != nil {
		t.Fatalf("staging private drivers: %v\n%s", err, out)
	}
	t.Setenv("VOODOO_DRIVER_DIR", bundle)
	host := soakHost{info: isolatedHost(t, profile).Info(), bundle: bundle, handles: map[string]bool{}, claims: map[string]bool{}}
	const cycles = 100
	var samples []soakSample
	completed := 0
	sampleSoakHost(t, completed)
	recipes := []string{"native", "gfx-dx11", "gfx-dx12", "gfx-opengl", "gfx-vulkan", "vm-jvm", "vm-python", "vm-dotnet", "vm-unity", "vm-unreal", "net"}

	request := func(t *testing.T, recipe string) session.Request {
		t.Helper()
		req, err := session.LocalDriverRequest(t.Context(), recipePath(t, recipe), false)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	// Give all SDKs and the host one complete pass before comparing raw
	// counters. Every warmup uses the same ownership and teardown assertions.
	warmups := 0
	t.Run("warmup", func(t *testing.T) {
		for _, recipe := range recipes {
			t.Run(recipe, func(t *testing.T) {
				host.cycle(t, recipe, request(t, recipe))
				if !t.Failed() {
					warmups++
				}
			})
			sampleSoakHost(t, warmups)
		}
	})
	for _, recipe := range recipes {
		t.Run(recipe, func(t *testing.T) {
			req := request(t, recipe)
			before := completed
			start := len(samples)
			for i := 1; i <= cycles; i++ {
				if !t.Run(fmt.Sprintf("cycle-%03d", i), func(t *testing.T) {
					host.cycle(t, recipe, req)
					if !t.Failed() {
						completed++
					}
				}) {
					return
				}
				if i%5 == 0 {
					samples = append(samples, sampleSoakHost(t, completed))
				}
			}
			if completed-before != cycles {
				t.Fatalf("completed %d of %d cycles", completed-before, cycles)
			}
			checkSoakGrowth(t, samples[start:])
		})
	}
	t.Logf("completed=%d warmups=%d distinctHandles=%d distinctClaims=%d verifiedExits=%d", completed, warmups, len(host.handles), len(host.claims), host.exited)
	if completed == 0 || completed+warmups != len(host.handles) || completed+warmups != len(host.claims) {
		t.Fatal("incomplete lifecycle evidence")
	}
	driverClaims(t, 0)
	checkSoakGrowth(t, samples)
}
