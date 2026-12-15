//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"errors"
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

// Build every layer of the selected adapter under a fresh, fixture-local
// directory. No previous build or caller-specified executable can be reused.
func buildVMTest(t *testing.T, backend string) string {
	t.Helper()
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
	build := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-File", "./build.ps1", "-TestRun", filepath.Base(dir), "-Backend", backend)
	logs, err := build.CombinedOutput()
	if err != nil {
		t.Fatalf("build %s: %v\n%s", backend, err, logs)
	}
	t.Logf("build %s\n%s", backend, logs)
	return filepath.Join(dir, "voodoo-driver-vm.exe")
}

type vmTest struct {
	t       *testing.T
	backend string
	driver  *vdp.Client
	process syscall.Handle
	pid     uint32
	closed  bool
}

func decodeVM[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var result *T
	if err := json.Unmarshal(raw, &result); err != nil || result == nil {
		t.Fatalf("invalid JSON value %q (%v)", raw, err)
	}
	return *result
}

func (s *vmTest) read(node, name string) graph.StateCell {
	s.t.Helper()
	c, err := s.driver.Read(s.t.Context(), graph.CellRef{Node: graph.NodeID(node), Name: name})
	if err != nil || c.Name != name {
		s.t.Fatalf("read %s.%s: %+v %v", node, name, c, err)
	}
	return c
}

func (s *vmTest) alive() {
	s.t.Helper()
	if state, err := syscall.WaitForSingleObject(s.process, 0); err != nil || state != syscall.WAIT_TIMEOUT {
		s.t.Fatalf("fixture PID %d stopped (wait %d, err %v)", s.pid, state, err)
	}
	if pid := decodeVM[uint32](s.t, s.read("root", "pid").Value); pid != s.pid {
		s.t.Fatalf("fixture changed from PID %d to %d", s.pid, pid)
	}
}

// Retain the process handle after exit, including across a second launch.
// This prevents a recycled PID from satisfying the relaunch check.
func startVMTest(t *testing.T, exe, backend string, extra ...string) *vmTest {
	t.Helper()
	c, err := vdp.Start(t.Context(), exe, append([]string{"-backend", backend}, extra...)...)
	if err != nil {
		t.Fatal(err)
	}
	s := &vmTest{t: t, backend: backend, driver: c}
	t.Cleanup(func() {
		s.close()
		if s.process != 0 {
			if err := syscall.CloseHandle(s.process); err != nil {
				t.Error(err)
			}
		}
	})
	if w := c.Welcome(); w.Driver != "vm" || w.Version != 1 {
		t.Fatalf("bad welcome %+v", w)
	}
	id := s.read("root", "pid")
	s.pid = decodeVM[uint32](t, id.Value)
	if s.pid == 0 || id.Writable {
		t.Fatalf("invalid fixture PID cell %+v", id)
	}
	s.process, err = syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_QUERY_INFORMATION, false, s.pid)
	if err != nil {
		t.Fatal(err)
	}
	image := make([]uint16, 32768)
	size := uint32(len(image))
	query := syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW")
	if ok, _, err := query.Call(uintptr(s.process), 0, uintptr(unsafe.Pointer(&image[0])), uintptr(unsafe.Pointer(&size))); ok == 0 {
		t.Fatal(err)
	}
	path := syscall.UTF16ToString(image[:size])
	want := filepath.Join(filepath.Dir(exe), "testdata", "fixture", backend+"-fixture.exe")
	switch backend {
	case "jvm":
		want = filepath.Join(os.Getenv("JAVA_HOME"), "bin", "java.exe")
	case "python":
		want, err = python314()
		if err != nil {
			t.Fatal(err)
		}
	case "dotnet":
		want = filepath.Join(os.Getenv("ProgramFiles"), "dotnet", "dotnet.exe")
	}
	if !strings.EqualFold(path, want) {
		t.Fatalf("PID %d launched %q, expected %q", s.pid, path, want)
	}
	s.alive()
	t.Logf("PID %d image %s", s.pid, path)
	return s
}

func (s *vmTest) close() {
	if s.closed {
		return
	}
	s.closed = true
	if err := s.driver.Close(); err != nil {
		s.t.Error("driver close", err)
	}
	if s.process == 0 {
		return
	}
	if state, err := syscall.WaitForSingleObject(s.process, 2000); err != nil || state != syscall.WAIT_OBJECT_0 {
		s.t.Errorf("child PID %d survived driver close (wait %d, err %v)", s.pid, state, err)
		return
	}
	var code uint32
	if err := syscall.GetExitCodeProcess(s.process, &code); err != nil || code != 0 {
		s.t.Errorf("child PID %d exited %#x (%v)", s.pid, code, err)
	}
}

func (s *vmTest) invoke(action string, args map[string]any) (graph.Effect, error) {
	s.t.Helper()
	data, err := json.Marshal(args)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.driver.Invoke(s.t.Context(), graph.Action{Node: "root", Name: action, Args: data})
}

func (s *vmTest) action(name string, args map[string]any) graph.Effect {
	s.t.Helper()
	effect, err := s.invoke(name, args)
	if err != nil {
		s.t.Fatalf("%s(%v): %v", name, args, err)
	}
	return effect
}

func expectVMInvalid(t *testing.T, err error) {
	t.Helper()
	var rpc *vdp.RPCError
	if !errors.As(err, &rpc) || rpc.Code != -32602 {
		t.Fatalf("expected invalid parameters, got %v", err)
	}
}

func (s *vmTest) expect(node, name, raw string) {
	s.t.Helper()
	cell := s.read(node, name)
	if !cell.Writable || string(cell.Value) != raw {
		s.t.Fatalf("%s.%s = %s writable=%v, expected writable %s", node, name, cell.Value, cell.Writable, raw)
	}
}

func (s *vmTest) set(node, name, raw string) string {
	s.t.Helper()
	revision := s.read(node, name).Revision
	w := graph.Write{Cell: graph.CellRef{Node: graph.NodeID(node), Name: name}, Value: json.RawMessage(raw), Expected: &revision}
	e, err := s.driver.Write(s.t.Context(), w)
	if err != nil || e.UndoID == "" {
		s.t.Fatalf("write %s.%s=%s: %+v err=%v", node, name, raw, e, err)
	}
	s.expect(node, name, raw)
	return e.UndoID
}

func (s *vmTest) undo(id string) {
	s.t.Helper()
	if id == "" {
		s.t.Fatal("empty undo receipt")
	}
	if err := s.driver.Rollback(s.t.Context(), id); err != nil {
		s.t.Fatalf("rollback %s: %v", id, err)
	}
}

const scorePath = "/root/player/score"

func (s *vmTest) lookup(path, node, name, value string) {
	s.t.Helper()
	e := s.action("lookup", map[string]any{"path": path})
	found := decodeVM[struct {
		Node, Name, Path, Type string
		Writable               bool
		Value                  json.RawMessage
	}](s.t, e.Value)
	kind := "int32"
	switch name {
	case "active", "enabled":
		kind = "bool"
	case "x", "y", "z":
		kind = "float32"
	}
	if e.UndoID != "" || !found.Writable || found.Path != path || found.Type != kind || found.Node != node || found.Name != name || string(found.Value) != value {
		s.t.Fatalf("lookup %s: got %s expected %s.%s=%s", path, e.Value, node, name, value)
	}
}

func (s *vmTest) tree() map[graph.NodeID]graph.Node {
	s.t.Helper()
	nodes, err := s.driver.Query(s.t.Context(), graph.Selector{Kind: graph.VDP})
	if err != nil {
		s.t.Fatal(err)
	}
	index := make(map[graph.NodeID]graph.Node)
	for _, n := range nodes {
		if n.ID == "" || n.Role == "" || n.Name == "" || n.Kind != graph.VDP || n.Provider != "vm" || index[n.ID].ID != "" {
			s.t.Fatalf("invalid graph node %+v", n)
		}
		index[n.ID] = n
	}
	if index["root"].ID != "root" || index["root"].Parent != "" || index["player"].Parent != "root" {
		s.t.Fatalf("missing root/player hierarchy %+v", nodes)
	}
	for _, n := range nodes {
		at := n.ID
		for hops := 0; at != "root"; hops++ {
			if hops >= len(nodes) || index[at].Parent == "" {
				s.t.Fatalf("detached or cyclic node %s", n.ID)
			}
			at = index[at].Parent
		}
	}
	if !slices.ContainsFunc(index["root"].Actions, func(a graph.ActionSpec) bool { return a.Name == "recipe.apply" && a.Reversible }) {
		s.t.Fatal("recipe.apply must advertise a reversible action")
	}
	return index
}

func (s *vmTest) evidence() map[string]any {
	s.t.Helper()
	c := s.read("root", "evidence")
	e := decodeVM[map[string]any](s.t, c.Value)
	if c.Writable || len(e) == 0 {
		s.t.Fatalf("missing runtime evidence %+v", c)
	}
	s.t.Logf("PID %d evidence %s", s.pid, c.Value)
	return e
}

func (s *vmTest) gc() {
	s.t.Helper()
	before := decodeVM[uint64](s.t, s.read("root", "collections").Value)
	s.action("gc", map[string]any{})
	after := decodeVM[uint64](s.t, s.read("root", "collections").Value)
	if after <= before {
		s.t.Fatalf("collections did not advance: %d to %d", before, after)
	}
	s.alive()
}

func countVM(t *testing.T, e map[string]any, name string) float64 {
	t.Helper()
	n, ok := e[name].(float64)
	if !ok || n < 0 {
		t.Fatalf("missing count %s in %v", name, e)
	}
	return n
}

// Check runtime observations independent of the fixture's count of GC requests.
func (s *vmTest) checkGC(before, after map[string]any) {
	t := s.t
	t.Helper()
	if before["identity"] == nil || before["identity"] != after["identity"] {
		t.Fatalf("%s object identity changed: %v -> %v", s.backend, before, after)
	}
	checkCount := func(name string) {
		t.Helper()
		if countVM(t, after, name) < countVM(t, before, name)+3 {
			t.Fatalf("%s did not observe all collections: %v -> %v", name, before, after)
		}
	}
	runtime, _ := after["runtime"].(string)
	switch s.backend {
	case "jvm":
		checkCount("gcEvents")
		if runtime != "JVM" || after["javaVersion"] != float64(17) || countVM(t, after, "loadedClasses") < 2 ||
			countVM(t, after, "jvmtiVersion") == 0 || after["taggedInstances"] != float64(1) ||
			countVM(t, after, "tag") == 0 || before["tag"] != after["tag"] ||
			after["javaLevel"] != float64(14) || after["javaScore"] != float64(-123) {
			t.Fatalf("incorrect JVMTI observation: %v", after)
		}
	case "python":
		checkCount("gcCount")
		if !strings.HasPrefix(runtime, "CPython 3.14.") || after["adapter"] != "python314.dll" ||
			after["weakRefAlive"] != true || after["gilBefore"] != false || after["gilDuring"] != true || after["gilAfter"] != false {
			t.Fatalf("incorrect CPython observation: %v", after)
		}
	case "dotnet":
		checkCount("gcCount")
		checkCount("gcEvents")
		if !strings.HasPrefix(runtime, "CoreCLR ") || after["coreLib"] != "System.Private.CoreLib" ||
			after["weakRefAlive"] != true || after["handleType"] != "Normal" ||
			after["staticField"] != "Int32 level" || after["instanceField"] != "Int32 score" {
			t.Fatalf("incorrect CoreCLR observation: %v", after)
		}
	}
}

// These two targets exercise declared C++ ABI layouts only. Verify the
// discoverable hierarchy and field offsets before mutating the live objects.
func (s *vmTest) checkABI(nodes map[graph.NodeID]graph.Node, e map[string]any) {
	t := s.t
	t.Helper()
	kinds, _ := e["types"].(map[string]any)
	offsets, _ := e["layouts"].(map[string]any)
	if e["abiHarness"] != true || e["backend"] != s.backend || countVM(t, e, "objects") != float64(len(nodes)) ||
		len(nodes) < 4 || countVM(t, e, "classes") < 2 || countVM(t, e, "fields") != float64(len(kinds)) || len(kinds) != len(offsets) ||
		nodes["transform"].Parent != "player" || nodes["component"].Parent != "player" {
		t.Fatalf("bad ABI metadata %v, graph %v", e, nodes)
	}
	if s.backend == "unity" {
		if countVM(t, e, "monoAssemblies") == 0 || countVM(t, e, "il2cppAssemblies") == 0 || e["mirroredObjects"] != e["objects"] {
			t.Fatalf("Unity runtime tables disagree: %v", e)
		}
	} else if countVM(t, e, "chunks") < 2 || countVM(t, e, "nameBlocks") == 0 || countVM(t, e, "names") == 0 {
		t.Fatalf("Unreal table or name pool absent: %v", e)
	}
	fields := map[string]string{
		"root.level": "int32", "player.score": "int32", "player.active": "bool", "component.enabled": "bool",
		"transform.x": "float32", "transform.y": "float32", "transform.z": "float32",
		"player.displayName": "string", "player.loadout": "int32[4]", "player.inventory": "int32[]",
		"transform.velocity": "FVector",
	}
	if s.backend == "unity" {
		fields["transform.velocity"] = "Vector3"
		fields["rootTransform.velocity"] = "Vector3"
		for _, axis := range []string{"x", "y", "z"} {
			fields["rootTransform."+axis] = "float32"
		}
	}
	for name, kind := range fields {
		if kinds[name] != kind || countVM(t, offsets, name) == 0 {
			t.Fatalf("ABI field %s: expected %s, got %v", name, kind, e)
		}
	}
	if slices.ContainsFunc(nodes["root"].Actions, func(a graph.ActionSpec) bool { return a.Name == "gc" }) {
		t.Fatal("ABI harness advertised managed GC")
	}
	_, err := s.invoke("gc", map[string]any{})
	expectVMInvalid(t, err)
	type sample struct{ node, name, path, before, after, invalid string }
	samples := []sample{
		{"player", "active", "/root/player/active", "true", "false", "1"},
		{"component", "enabled", "/root/player/component/enabled", "true", "false", "0"},
		{"transform", "x", "/root/player/transform/x", "1.5", "2.25", "1e100"},
		{"transform", "x", "/root/player/transform/x", "1.5", "3.4028235e+38", "3.402824e+38"},
		{"transform", "y", "/root/player/transform/y", "0", "0.125", "1e-100"},
		{"transform", "z", "/root/player/transform/z", "0", "-7.75", "false"},
	}
	if s.backend == "unity" {
		for _, axis := range []string{"x", "y", "z"} {
			samples = append(samples, sample{"rootTransform", axis, "/root/rootTransform/" + axis, "0", "-0.5", "true"})
		}
	}
	for _, f := range samples {
		s.lookup(f.path, f.node, f.name, f.before)
		_, err := s.driver.Write(t.Context(), graph.Write{Cell: graph.CellRef{Node: graph.NodeID(f.node), Name: f.name}, Value: json.RawMessage(f.invalid)})
		expectVMInvalid(t, err)
		s.expect(f.node, f.name, f.before)
		id := s.set(f.node, f.name, f.after)
		s.lookup(f.path, f.node, f.name, f.after)
		s.undo(id)
		s.lookup(f.path, f.node, f.name, f.before)
	}
}

func (s *vmTest) exercise() {
	t := s.t
	t.Helper()
	nodes := s.tree()
	evidence := s.evidence()
	t.Logf("backend %s exposed %d nodes and %d evidence fields", s.backend, len(nodes), len(evidence))
	s.expect("root", "level", "7")
	s.expect("player", "score", "100")
	s.lookup(scorePath, "player", "score", "100")
	for _, name := range []string{"pid", "collections", "evidence", "backend", "path"} {
		_, err := s.driver.Write(t.Context(), graph.Write{Cell: graph.CellRef{Node: "root", Name: name}, Value: json.RawMessage("0")})
		expectVMInvalid(t, err)
	}
	for _, path := range []string{"/root/../player/score", "/root//player/score", "/root/score", "/root/player/score\nset root level 9"} {
		_, err := s.invoke("lookup", map[string]any{"path": path})
		expectVMInvalid(t, err)
	}
	for _, value := range []string{"null", "true", "\"123\"", "1.25", "2147483648", "-2147483649"} {
		_, err := s.driver.Write(t.Context(), graph.Write{Cell: graph.CellRef{Node: "player", Name: "score"}, Value: json.RawMessage(value)})
		expectVMInvalid(t, err)
	}
	if c := s.read("player", "score"); c.Revision != 0 || string(c.Value) != "100" {
		t.Fatalf("rejected change had side effects: %+v", c)
	}
	a := s.set("root", "level", "14")
	b := s.set("player", "score", "-123")
	if a == b {
		t.Fatal("duplicate receipt")
	}
	expectVMInvalid(t, s.driver.Rollback(t.Context(), a))
	managed := s.backend != "unreal" && s.backend != "unity"
	if managed {
		for range 3 {
			s.gc()
			s.lookup(scorePath, "player", "score", "-123")
			s.expect("root", "level", "14")
		}
		s.checkGC(evidence, s.evidence())
	} else {
		s.checkABI(nodes, evidence)
	}
	s.undo(b)
	s.expect("player", "score", "100")
	s.expect("root", "level", "14")
	s.undo(a)
	expectVMInvalid(t, s.driver.Rollback(t.Context(), a))
	if managed {
		s.gc()
	}
	s.expect("root", "level", "7")
	s.expect("player", "score", "100")
	minScore := s.set("player", "score", "-2147483648")
	maxScore := s.set("player", "score", "2147483647")
	s.undo(maxScore)
	s.lookup(scorePath, "player", "score", "-2147483648")
	s.undo(minScore)
	s.expect("player", "score", "100")
	s.alive()
}

func (s *vmTest) export() string {
	s.t.Helper()
	e := s.action("recipe.export", map[string]any{"path": scorePath, "value": 325})
	if e.UndoID != "" {
		s.t.Fatal("recipe export changed state")
	}
	return decodeVM[string](s.t, e.Value)
}

func replayVMTest(t *testing.T, exe, backend string, first uint32, file string) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := modpkg.ParseManifest(data)
	if err != nil || manifest.Mod.Schema != 3 || manifest.Mod.Entry != "" || len(manifest.Rules) != 1 || manifest.Rules[0].Action != "vdp.invoke" || len(manifest.Drivers) != 1 {
		t.Fatalf("invalid standalone mod.toml: %v\n%s", err, data)
	}
	next := startVMTest(t, exe, backend)
	if next.pid == first || next.export() != string(data) {
		t.Fatal("relaunch or deterministic export failed")
	}
	tampered := strings.Replace(string(data), filepath.Base(exe), "unapproved.exe", 1)
	if tampered == string(data) {
		t.Fatal("missing fixed driver executable")
	}
	_, err = next.invoke("recipe.apply", map[string]any{"toml": tampered})
	expectVMInvalid(t, err)
	next.expect("player", "score", "100")
	e := next.action("recipe.apply", map[string]any{"toml": string(data)})
	next.expect("player", "score", "325")
	next.undo(e.UndoID)
	next.expect("player", "score", "100")
	// Exercise the real rule engine against the same verified child.
	// Only our already-open provider can be selected by this resolver.
	stack := rt.New(context.Background(), rt.Host{Driver: func(_ context.Context, spec rt.DriverSpec) (graph.GraphProvider, error) {
		if spec.Name != "vm" || spec.Transport != "stdio" || spec.Command != filepath.Base(exe) || !slices.Equal(spec.Args, []string{"-backend", backend}) {
			return nil, errors.New("unexpected VM manifest driver")
		}
		return next.driver, nil
	}})
	t.Cleanup(func() {
		if err := stack.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := stack.Install(t.Context(), manifest); err != nil {
		t.Fatal(err)
	}
	next.expect("player", "score", "325")
	if err := stack.UndoMod(manifest.Mod.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-next.driver.Done():
	default:
		t.Fatal("provider survived runtime undo")
	}
	next.close()
	t.Logf("%s recipe from PID %d replayed on PID %d, 100 -> 325 -> 100", backend, first, next.pid)
}

func TestVME2E(t *testing.T) {
	for _, backend := range []string{"jvm", "python", "dotnet", "unreal", "unity"} {
		t.Run(backend, func(t *testing.T) {
			exe := buildVMTest(t, backend)
			t.Run("transactions", func(t *testing.T) { testVMTransactions(t, exe, backend) })
			if backend == "unreal" || backend == "unity" {
				t.Run("typedABI", func(t *testing.T) { testTypedABI(t, exe, backend) })
			}
			s := startVMTest(t, exe, backend)
			s.exercise()
			file := filepath.Join(filepath.Dir(exe), "mod.toml")
			if err := os.WriteFile(file, []byte(s.export()), 0600); err != nil {
				t.Fatal(err)
			}
			s.expect("player", "score", "100")
			s.close()
			replayVMTest(t, exe, backend, s.pid, file)
			verify.Contract(t, exe, []string{"-backend", backend}, "vm", "player", "score", 213)
		})
	}
}
