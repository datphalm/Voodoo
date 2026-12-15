//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/drivers/internal/driverkit/verify"
	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	rt "voodoo/internal/runtime"
	"voodoo/internal/vdp"
)

// Every backend gets a private tree. Both the adapter and the graphics
// process are rebuilt here so concurrent runs cannot reuse a stale fixture.
func buildGraphics(t *testing.T, backend string) string {
	t.Helper()
	if _, err := os.Stat("C:/msys64/ucrt64/bin/g++.exe"); errors.Is(err, os.ErrNotExist) {
		t.Skipf("SKIPPED_MISSING_TOOLCHAIN: %v", err)
	}
	root, err := filepath.Abs("testdata/fixture")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(root, "e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-File", "./build.ps1", "-TestRun", filepath.Base(dir), "-Backend", backend)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s build: %v\n%s", backend, err, out)
	}
	t.Logf("%s build\n%s", backend, out)
	return filepath.Join(dir, "voodoo-driver-gfx.exe")
}

type frameState struct {
	pid, handles uint32
	pixel        []int
	shader       string
	frames       uint64
	depth        int
	wire         bool
	stats        map[string]any
}

func (f frameState) count(t *testing.T, name string) uint64 {
	t.Helper()
	v, ok := f.stats[name].(float64)
	if !ok || v < 0 || v != float64(uint64(v)) {
		t.Fatalf("invalid %s counter in %v", name, f.stats)
	}
	return uint64(v)
}

type graphicsSession struct {
	t         *testing.T
	backend   string
	client    *vdp.Client
	process   syscall.Handle
	base      frameState
	lastFrame uint64
	lastFence uint64
	closed    bool
}

func startGraphics(t *testing.T, exe, backend string, extra ...string) *graphicsSession {
	t.Helper()
	c, err := vdp.Start(t.Context(), exe, append([]string{"-backend", backend}, extra...)...)
	if err != nil {
		t.Fatal(err)
	}
	s := &graphicsSession{t: t, client: c, backend: backend}
	t.Cleanup(func() {
		s.close()
		if s.process != 0 {
			if err := syscall.CloseHandle(s.process); err != nil {
				t.Error(err)
			}
		}
	})
	if w := c.Welcome(); w.Driver != "gfx" || w.Version != 1 {
		t.Fatalf("unexpected welcome %+v", w)
	}
	s.base = s.snapshot()
	// Pin the fixture identity across closure and relaunch. A ProcessID
	// lookup made only after shutdown could identify a recycled PID.
	s.process, err = syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_QUERY_INFORMATION, false, s.base.pid)
	if err != nil {
		t.Fatal(err)
	}
	path := make([]uint16, 32768)
	size := uint32(len(path))
	imagePath := syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW")
	if ok, _, err := imagePath.Call(uintptr(s.process), 0, uintptr(unsafe.Pointer(&path[0])), uintptr(unsafe.Pointer(&size))); ok == 0 {
		t.Fatal(err)
	}
	expected := filepath.Join(filepath.Dir(exe), "testdata", "fixture", backend+"-fixture.exe")
	if got := syscall.UTF16ToString(path[:size]); !strings.EqualFold(got, expected) {
		t.Fatalf("PID %d image %q, expected %q", s.base.pid, got, expected)
	}
	if s.base.depth != 0 || s.base.wire || !slices.Equal(s.base.pixel, []int{255, 0, 0, 255}) {
		t.Fatalf("invalid baseline %+v", s.base)
	}
	t.Logf("baseline PID %d, pixel %v, shader %q, stats %v", s.base.pid, s.base.pixel, s.base.shader, s.base.stats)
	return s
}

func (s *graphicsSession) close() {
	if s.closed {
		return
	}
	s.closed = true
	if err := s.client.Close(); err != nil {
		s.t.Errorf("driver close: %v", err)
	}
	if s.process == 0 {
		return
	}
	if status, err := syscall.WaitForSingleObject(s.process, 2000); err != nil || status != syscall.WAIT_OBJECT_0 {
		s.t.Errorf("PID %d survived driver close (%d, %v)", s.base.pid, status, err)
		return
	}
	var exit uint32
	if err := syscall.GetExitCodeProcess(s.process, &exit); err != nil || exit != 0 {
		s.t.Errorf("PID %d exit %#x, err %v", s.base.pid, exit, err)
	}
}

// Query the cells in one frame. Separate state.read calls would sample
// different renders and could mix a stale pixel with a new shader identity.
func (s *graphicsSession) snapshot() frameState {
	t := s.t
	t.Helper()
	nodes, err := s.client.Query(t.Context(), graph.Selector{})
	if err != nil {
		t.Fatal(err)
	}
	var f frameState
	fields := map[string]any{"pid": &f.pid, "pixel": &f.pixel, "wireframe": &f.wire, "depth": &f.depth,
		"frames": &f.frames, "shaderId": &f.shader, "handles": &f.handles, "stats": &f.stats}
	for _, n := range nodes {
		if n.ID != "pipeline" {
			continue
		}
		for _, cell := range n.Cells {
			dst, want := fields[cell.Name]
			if !want {
				continue
			}
			if string(cell.Value) == "null" || json.Unmarshal(cell.Value, dst) != nil || cell.Writable != (cell.Name == "wireframe") {
				t.Fatalf("invalid %s cell: %s writable=%v", cell.Name, cell.Value, cell.Writable)
			}
			delete(fields, cell.Name)
		}
	}
	if len(fields) != 0 || f.pid == 0 || f.handles == 0 || len(f.pixel) != 4 || f.shader == "" || len(f.stats) == 0 || f.frames <= s.lastFrame {
		t.Fatalf("missing cells %v, previous frame %d, readback %+v", fields, s.lastFrame, f)
	}
	if s.process != 0 {
		if wait, err := syscall.WaitForSingleObject(s.process, 0); err != nil || wait != syscall.WAIT_TIMEOUT || f.pid != s.base.pid {
			t.Fatalf("fixture restarted or exited: expected PID %d, observed %d, wait=%d err=%v", s.base.pid, f.pid, wait, err)
		}
	}
	s.checkStats(f)
	s.lastFrame = f.frames
	return f
}

func (s *graphicsSession) checkStats(f frameState) {
	t := s.t
	t.Helper()
	// All fixtures read back the whole image. Wireframe should reveal
	// the black clear color away from the shared triangle diagonal.
	total := f.count(t, "totalPixels")
	colors := "coloredPixels"
	if s.backend == "vulkan" {
		colors = "litPixels"
	}
	colored := f.count(t, colors)
	if total == 0 || (!f.wire && colored != total) || (f.wire && (colored == 0 || colored >= total || !slices.Equal(f.pixel[:3], []int{0, 0, 0}))) {
		t.Fatalf("inconsistent rasterizer coverage: %+v", f)
	}
	switch s.backend {
	case "dx11", "dx12":
		if total != 32*32 || f.stats["renderer"] != "WARP" || f.stats["deviceRemoved"] != false || f.count(t, "draw") != f.frames {
			t.Fatalf("invalid WARP draw: %+v", f.stats)
		}
		if s.backend == "dx12" {
			pso, _ := f.stats["pipelineId"].(string)
			fence := f.count(t, "completedFence")
			live := f.count(t, "livePipelines")
			if pso == "" || live != uint64(f.depth+1) || f.count(t, "pipelineCreates") != live+f.count(t, "pipelineDestroys") {
				t.Fatalf("inconsistent retained PSOs: %+v", f.stats)
			}
			if fence <= s.lastFence || fence < f.frames {
				t.Fatalf("readback without a new completed fence after %d: %+v", s.lastFence, f.stats)
			}
			s.lastFence = fence
		} else {
			for _, op := range []string{"drawIndexed", "present"} {
				if f.stats[op] != float64(f.frames) {
					t.Fatalf("unexpected %s count at frame %d: %+v", op, f.frames, f.stats)
				}
			}
		}
		if !f.wire {
			h := fnv.New64a()
			for range 32 * 32 {
				for _, component := range f.pixel {
					h.Write([]byte{byte(component)})
				}
			}
			if f.stats["frameHash"] != fmt.Sprintf("%016x", h.Sum64()) {
				t.Fatalf("nonuniform readback: %+v", f)
			}
		}
	case "opengl":
		if f.count(t, "framebuffer") == 0 || f.stats["uniform"] != (!f.wire) {
			t.Fatalf("unexpected framebuffer readback: %+v", f.stats)
		}
	case "vulkan":
		if total != 32*32 || f.stats["uniform"] != (!f.wire) {
			t.Fatalf("inconsistent Vulkan mapping: %+v", f.stats)
		}
		if f.stats["layer"] != "VK_LAYER_VOODOO_live" || f.count(t, "shaderCreates") < 2 || f.count(t, "pipelineCreates") == 0 || f.count(t, "pipelineBinds") != f.frames {
			t.Fatalf("missing layer observations: %+v", f.stats)
		}
		if f.count(t, "livePipelines") != uint64(f.depth+1) || f.depth == 0 && f.count(t, "liveShaders") != 2 {
			t.Fatalf("unexpected resource count: %+v", f.stats)
		}
	}
}

func (s *graphicsSession) expect(depth int, wire bool, shader string, pixel []int) frameState {
	s.t.Helper()
	f := s.snapshot()
	if f.depth != depth || f.wire != wire || shader != "" && f.shader != shader || pixel != nil && !slices.Equal(f.pixel, pixel) {
		s.t.Fatalf("expected depth %d wireframe %v shader %q pixel %v, got %+v", depth, wire, shader, pixel, f)
	}
	return f
}

// A second shader with the same color must not mask a failed rollback.
// Compare the retained object and all pixels, ignoring per-draw counters.
func (s *graphicsSession) expectRestored(want frameState) frameState {
	s.t.Helper()
	got := s.expect(want.depth, want.wire, want.shader, want.pixel)
	for _, key := range []string{"pipelineId", "rasterizerId", "frameHash"} {
		if got.stats[key] != want.stats[key] {
			s.t.Fatalf("%s changed: %v -> %v", key, want.stats[key], got.stats[key])
		}
	}
	return got
}

func (s *graphicsSession) call(name string, params map[string]string) (graph.Effect, error) {
	s.t.Helper()
	b, err := json.Marshal(params)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.client.Invoke(s.t.Context(), graph.Action{Node: "pipeline", Name: name, Args: b})
}

func (s *graphicsSession) change(name string, params map[string]string) string {
	s.t.Helper()
	e, err := s.call(name, params)
	if err != nil || e.UndoID == "" {
		s.t.Fatalf("%s missing receipt: %+v err=%v", name, e, err)
	}
	return e.UndoID
}

func (s *graphicsSession) wireframe() string {
	s.t.Helper()
	e, err := s.client.Write(s.t.Context(), graph.Write{Cell: graph.CellRef{Node: "pipeline", Name: "wireframe"}, Value: json.RawMessage("true")})
	if err != nil || e.UndoID == "" {
		s.t.Fatalf("wireframe: %+v err=%v", e, err)
	}
	return e.UndoID
}

func (s *graphicsSession) undo(id string) {
	s.t.Helper()
	if err := s.client.Rollback(s.t.Context(), id); err != nil {
		s.t.Fatalf("undo %q: %v", id, err)
	}
}

func (s *graphicsSession) export(source string) string {
	s.t.Helper()
	e, err := s.call("recipe.export", map[string]string{"source": source})
	var doc string
	if err != nil || e.UndoID != "" || json.Unmarshal(e.Value, &doc) != nil || doc == "" {
		s.t.Fatalf("bad export %+v: %v", e, err)
	}
	return doc
}

// Confirm the adapter returned an actual new pipeline by observing the
// fixture's readback and live resource ID, not just the action result.
func (s *graphicsSession) green() frameState {
	s.t.Helper()
	f := s.expect(1, false, "", []int{0, 255, 0, 255})
	if f.shader == s.base.shader {
		s.t.Fatal("live shader identity did not change")
	}
	return f
}

func testRendering(t *testing.T, exe, backend, source string) string {
	s := startGraphics(t, exe, backend)
	args := map[string]string{"source": source}
	replace := s.change("shader.push", args)
	green := s.green()
	// Keep a successful write outstanding while attempting a real compiler
	// failure. Its receipt must remain usable and its pipeline must survive.
	var rpc *vdp.RPCError
	if _, err := s.call("shader.push", map[string]string{"source": source + "\nsyntax error !"}); !errors.As(err, &rpc) || rpc.Code != -32000 {
		t.Fatalf("malformed source did not fail cleanly: %v", err)
	}
	for _, invalid := range []string{"#include \"other.glsl\"\n" + source, source + "\x00", strings.Repeat("x", 16385)} {
		if _, err := s.call("shader.push", map[string]string{"source": invalid}); !errors.As(err, &rpc) || rpc.Code != -32602 {
			t.Fatalf("disallowed shader input accepted: %v", err)
		}
	}
	s.expectRestored(green)
	wire := s.wireframe()
	if wire == replace {
		t.Fatal("reused receipt")
	}
	outlined := s.expect(2, true, "", nil)
	if backend == "dx12" {
		if !slices.Equal(outlined.pixel, []int{0, 0, 0, 255}) || outlined.shader != green.shader ||
			outlined.stats["frameHash"] == green.stats["frameHash"] {
			t.Fatalf("wireframe did not expose the clear color using the same shader: %+v", outlined)
		}
		bad := map[string]string{"source": "float4 main() : SV_Target { return undefinedFunction(); }"}
		if _, err := s.call("shader.push", bad); !errors.As(err, &rpc) || rpc.Code != -32000 || !strings.Contains(rpc.Message, "D3DCompile") {
			t.Fatalf("expected D3DCompile failure while wireframe active: %v", err)
		}
		after := s.expectRestored(outlined)
		if after.count(t, "pipelineCreates") != outlined.count(t, "pipelineCreates") {
			t.Fatal("failed HLSL compilation created a PSO")
		}
		// This compiles successfully. D3DReflect must still reject a shader
		// requiring a resource that the empty root signature cannot supply.
		unbound := map[string]string{"source": `Texture2D<float4> image : register(t0);
float4 main() : SV_Target { return image.Load(int3(0, 0, 0)); }`}
		if _, err := s.call("shader.push", unbound); !errors.As(err, &rpc) || rpc.Code != -32000 ||
			!strings.Contains(rpc.Message, "no shader resource bindings") {
			t.Fatalf("expected DX12 resource reflection rejection: %v", err)
		}
		unchanged := s.expectRestored(outlined)
		for _, metric := range []string{"pipelineCreates", "pipelineDestroys", "livePipelines"} {
			if unchanged.count(t, metric) != outlined.count(t, metric) {
				t.Fatalf("unbound resource affected %s", metric)
			}
		}
	}
	if err := s.client.Rollback(t.Context(), replace); err == nil {
		t.Fatal("out of order shader rollback succeeded")
	}
	s.expectRestored(outlined)
	s.undo(wire)
	s.expectRestored(green)
	s.undo(replace)
	if err := s.client.Rollback(t.Context(), replace); err == nil {
		t.Fatal("receipt replay succeeded")
	}
	restored := s.expectRestored(s.base)
	if backend == "vulkan" || backend == "dx12" {
		a, b, c := s.base.stats["pipelineId"], green.stats["pipelineId"], outlined.stats["pipelineId"]
		if a == b || b == c || a == c {
			t.Fatalf("expected three distinct retained pipelines: %v -> %v -> %v", a, b, c)
		}
		t.Logf("retained pipelines %v -> %v -> %v, restored %v", a, b, c, restored.stats["pipelineId"])
	}
	if backend == "dx11" && s.base.stats["rasterizerId"] == outlined.stats["rasterizerId"] {
		t.Fatalf("rasterizer did not change and restore: %v -> %v -> %v", s.base.stats, outlined.stats, restored.stats)
	}
	t.Logf("PID %d readback %v -> %v -> %v, shader %q -> %q -> %q, wire pixel %v", s.base.pid, s.base.pixel, green.pixel, restored.pixel, s.base.shader, green.shader, restored.shader, outlined.pixel)

	// Warm both compilation and rasterizer caches before counting handles.
	warm := restored
	const cycles = 8
	peak := warm.handles
	for range cycles {
		shader := s.change("shader.push", args)
		s.green()
		wire := s.wireframe()
		s.expect(2, true, "", nil)
		s.undo(wire)
		s.undo(shader)
		restored = s.expectRestored(s.base)
		peak = max(peak, restored.handles)
	}
	// The Intel OpenGL and Vulkan ICDs use pools of four and six async
	// worker handles here. Require exact API resource accounting as well.
	allowance := map[string]uint32{"opengl": 4, "vulkan": 6}[backend]
	if peak > warm.handles+allowance {
		t.Fatalf("fixture handle growth over %d cycles: %d -> %d (peak %d)", cycles, warm.handles, restored.handles, peak)
	}
	switch backend {
	case "opengl":
		for _, name := range []string{"releasedPrograms", "releasedShaders"} {
			if restored.count(t, name) != warm.count(t, name)+cycles {
				t.Fatalf("%s mismatch: %v -> %v", name, warm.stats, restored.stats)
			}
		}
	case "vulkan", "dx12":
		deltas := map[string]uint64{"pipelineCreates": 2 * cycles, "pipelineDestroys": 2 * cycles}
		if backend == "vulkan" {
			deltas["shaderCreates"], deltas["shaderDestroys"] = cycles, cycles
		}
		for name, delta := range deltas {
			if restored.count(t, name) != warm.count(t, name)+delta {
				t.Fatalf("%s mismatch: %v -> %v", name, warm.stats, restored.stats)
			}
		}
	}
	t.Logf("handles %d -> %d (peak %d), frame %d stats %v", warm.handles, restored.handles, peak, restored.frames, restored.stats)
	doc := s.export(source)
	if doc != s.export(source) {
		t.Fatal("non-deterministic shader recipe")
	}
	s.expect(0, false, s.base.shader, s.base.pixel)
	// Exercise vdp.close with outstanding changes and verify clean exit.
	s.change("shader.push", args)
	s.wireframe()
	s.expect(2, true, "", nil)
	s.close()
	return doc
}

func testShaderRecipe(t *testing.T, exe, backend, doc string) {
	file := filepath.Join(filepath.Dir(exe), "mod.toml")
	if err := os.WriteFile(file, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := modpkg.ParseManifest(data)
	if err != nil || manifest.Mod.Schema != 3 || manifest.Mod.Entry != "" || len(manifest.Drivers) != 1 || len(manifest.Rules) != 1 || manifest.Rules[0].Action != "vdp.invoke" {
		t.Fatalf("bad schema-3 recipe: %v\n%s", err, data)
	}
	s := startGraphics(t, exe, backend)
	altered := strings.Replace(string(data), filepath.Base(exe), "unapproved.exe", 1)
	if altered == string(data) {
		t.Fatal("missing fixed driver command")
	}
	var rpc *vdp.RPCError
	if _, err := s.call("recipe.apply", map[string]string{"toml": altered}); !errors.As(err, &rpc) || rpc.Code != -32602 {
		t.Fatalf("tampered driver: %v", err)
	}
	s.expect(0, false, s.base.shader, s.base.pixel)
	receipt := s.change("recipe.apply", map[string]string{"toml": string(data)})
	s.green()
	s.undo(receipt)
	s.expectRestored(s.base)
	// Also use the actual schema-3 rule engine with an allowlisted resolver.
	// The resolver may only return the live fixture session we just verified.
	stack := rt.New(context.Background(), rt.Host{Driver: func(_ context.Context, spec rt.DriverSpec) (graph.GraphProvider, error) {
		if spec.Name != "gfx" || spec.Transport != "stdio" || spec.Command != filepath.Base(exe) || !slices.Equal(spec.Args, []string{"-backend", backend}) {
			return nil, errors.New("unexpected shader recipe driver or backend")
		}
		return s.client, nil
	}})
	t.Cleanup(func() {
		if err := stack.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := stack.Install(t.Context(), manifest); err != nil {
		t.Fatal(err)
	}
	s.green()
	if err := stack.UndoMod(manifest.Mod.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.client.Done():
	default:
		t.Fatal("driver survived UndoMod")
	}
	s.close()
}

func testLayerModes(t *testing.T, exe, source string) {
	// The renderer passes no layer names to vkCreateInstance. Prove the
	// loader found our manifest by exercising its disable_environment key.
	dir := filepath.Join(filepath.Dir(exe), "testdata", "fixture")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "vulkan-fixture.exe"))
	cmd.Dir = dir
	cmd.Env = append(layerEnvironment(cmd.Environ(), dir, false), "VOODOO_FIXTURE_DISABLE=1")
	cmd.Stdin = strings.NewReader("status\n")
	var failure struct{ Error string }
	out, err := cmd.Output()
	if ctx.Err() != nil || err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 ||
		json.Unmarshal(out, &failure) != nil || failure.Error != "Missing VK_LAYER_VOODOO_live in this process" {
		t.Fatalf("implicit layer manifest disable failed: %s %v", out, err)
	}
	t.Log("implicit manifest disable prevented the fixture layer from loading")

	// The explicit fallback uses only VK_LAYER_PATH and VK_INSTANCE_LAYERS.
	s := startGraphics(t, exe, "vulkan", "-vk-explicit")
	doc := s.export(source)
	m, err := modpkg.ParseManifest([]byte(doc))
	if err != nil || len(m.Drivers) != 1 || !slices.Equal(m.Drivers[0].Args, []string{"-backend", "vulkan", "-vk-explicit"}) {
		t.Fatal("explicit layer mode did not survive recipe export", err)
	}
	id := s.change("recipe.apply", map[string]string{"toml": doc})
	green := s.green()
	wire := s.wireframe()
	s.expect(2, true, "", nil)
	s.undo(wire)
	s.expect(1, false, green.shader, green.pixel)
	s.undo(id)
	s.expect(0, false, s.base.shader, s.base.pixel)
	s.close()
}

func testFailedInstance(t *testing.T, exe string) {
	probe := filepath.Join(t.TempDir(), "vk-failed-instance.exe")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	build := exec.CommandContext(ctx, "C:/msys64/ucrt64/bin/gcc.exe", "-std=c17", "-O2", "-Wall", "-Wextra",
		"-Wshadow", "-Werror", "-static-libgcc", "-municode", "testdata/fixture/vk_failed_instance.c", "-o", probe)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed-instance probe: %v\n%s", err, out)
	}
	layer := filepath.Join(filepath.Dir(exe), "testdata", "fixture", "VK_LAYER_VOODOO_live.dll")
	out, err := exec.CommandContext(ctx, probe, layer).CombinedOutput()
	if err != nil {
		t.Fatalf("failed instance cleanup: %v\n%s", err, out)
	}
	t.Logf("layer handle ownership\n%s", out)
}

func TestGfxE2E(t *testing.T) {
	for _, spec := range []struct{ backend, source string }{
		{"dx11", "float4 main() : SV_Target { return float4(0,1,0,1); }"},
		{"dx12", "float4 main() : SV_Target { return float4(0,1,0,1); }"},
		{"vulkan", "#version 450\nlayout(location=0) out vec4 color; void main(){color=vec4(0,1,0,1);}"},
		{"opengl", "#version 330 core\nout vec4 color; void main(){color=vec4(0,1,0,1);}"},
	} {
		t.Run(spec.backend, func(t *testing.T) {
			exe := buildGraphics(t, spec.backend)
			doc := testRendering(t, exe, spec.backend, spec.source)
			testShaderRecipe(t, exe, spec.backend, doc)
			if spec.backend == "vulkan" {
				t.Run("failedInstance", func(t *testing.T) { testFailedInstance(t, exe) })
				t.Run("layerModes", func(t *testing.T) { testLayerModes(t, exe, spec.source) })
			}
			verify.Contract(t, exe, []string{"-backend", spec.backend}, "gfx", "pipeline", "wireframe", true)
		})
	}
}
