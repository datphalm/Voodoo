//go:build windows && amd64

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	rt "voodoo/internal/runtime"
	"voodoo/internal/vdp"
)

// Use the same build as the demo, with a private tree for this test run.
// No caller-supplied fixture paths or PIDs cross the VDP boundary.
func buildNativeE2E(t testing.TB) string {
	t.Helper()
	if _, err := os.Stat("C:/msys64/ucrt64/bin/gcc.exe"); errors.Is(err, os.ErrNotExist) {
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
		if files, err := filepath.Glob(filepath.Join(dir, "testdata", "fixture", "*.wal")); err != nil || len(files) != 0 {
			t.Errorf("leftover fixture WAL files %v, err=%v", files, err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	build := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-NonInteractive", "-File", "./build.ps1", "-TestRun", filepath.Base(dir))
	output, err := build.CombinedOutput()
	if err != nil {
		t.Fatalf("native build: %v\n%s", err, output)
	}
	t.Logf("fixture imports\n%s", output)
	return filepath.Join(dir, "voodoo-driver-native.exe")
}

type nativeSession struct {
	t       testing.TB
	driver  *vdp.Client
	pid     uint32
	process syscall.Handle
	closed  bool
}

func startNativeE2E(t testing.TB, driver string) *nativeSession {
	t.Helper()
	client, err := vdp.Start(t.Context(), driver)
	if err != nil {
		t.Fatal(err)
	}
	s := &nativeSession{t: t, driver: client}
	t.Cleanup(func() {
		s.close()
		// Keep the handle for the entire subtest so a restart cannot recycle
		// the previous process identity between shutdown and the next launch.
		if s.process != 0 {
			if err := syscall.CloseHandle(s.process); err != nil {
				t.Error(err)
			}
		}
	})
	if w := client.Welcome(); w.Version != 1 || w.Driver != "native" {
		t.Fatalf("welcome %+v", w)
	}
	s.pid = nativeJSON[uint32](t, s.read("pid"))
	if s.pid == 0 {
		t.Fatal("fixture PID is zero")
	}
	// Pin the identity before shutdown. A lookup by PID after Close could
	// accidentally refer to a different process if Windows reused its PID.
	s.process, err = syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_QUERY_INFORMATION, false, s.pid)
	if err != nil {
		t.Fatal(err)
	}
	if wait, err := syscall.WaitForSingleObject(s.process, 0); err != nil || wait != syscall.WAIT_TIMEOUT {
		t.Fatalf("child %d not running: wait=%d err=%v", s.pid, wait, err)
	}
	return s
}

func (s *nativeSession) close() {
	if s.closed {
		return
	}
	s.closed = true
	if err := s.driver.Close(); err != nil {
		s.t.Errorf("closing driver: %v", err)
	}
	if s.process == 0 {
		return
	}
	wait, err := syscall.WaitForSingleObject(s.process, 2000)
	if err != nil || wait != syscall.WAIT_OBJECT_0 {
		s.t.Errorf("child %d survived shutdown: wait=%d err=%v", s.pid, wait, err)
		return
	}
	var code uint32
	if err := syscall.GetExitCodeProcess(s.process, &code); err != nil || code != 0 {
		s.t.Errorf("child %d exited with %#x: %v", s.pid, code, err)
	}
}

func nativeJSON[T any](t testing.TB, data json.RawMessage) T {
	t.Helper()
	var value *T
	if err := json.Unmarshal(data, &value); err != nil || value == nil {
		t.Fatalf("unexpected JSON %s (%v)", data, err)
	}
	return *value
}

func (s *nativeSession) read(name string) json.RawMessage {
	s.t.Helper()
	cell, err := s.driver.Read(s.t.Context(), graph.CellRef{Node: "fixture", Name: name})
	if err != nil || cell.Name != name {
		s.t.Fatalf("read %s: %+v, %v", name, cell, err)
	}
	return cell.Value
}

func (s *nativeSession) want(name string, value any) {
	s.t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		s.t.Fatal(err)
	}
	if got := s.read(name); string(got) != string(b) {
		s.t.Fatalf("%s = %s, want %s", name, got, b)
	}
}

func (s *nativeSession) write(name string, value any) string {
	s.t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		s.t.Fatal(err)
	}
	e, err := s.driver.Write(s.t.Context(), graph.Write{Cell: graph.CellRef{Node: "fixture", Name: name}, Value: b})
	if err != nil || e.UndoID == "" {
		s.t.Fatalf("write %s=%s: %+v, %v", name, b, e, err)
	}
	s.want(name, value)
	return e.UndoID
}

func (s *nativeSession) invoke(name string, args map[string]any) graph.Effect {
	s.t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		s.t.Fatal(err)
	}
	e, err := s.driver.Invoke(s.t.Context(), graph.Action{Node: "fixture", Name: name, Args: b})
	if err != nil {
		s.t.Fatalf("invoke %s(%s): %v", name, b, err)
	}
	return e
}

func (s *nativeSession) undo(id string) {
	s.t.Helper()
	if id == "" {
		s.t.Fatal("empty undo receipt")
	}
	if err := s.driver.Rollback(s.t.Context(), id); err != nil {
		s.t.Fatalf("rollback %q: %v", id, err)
	}
}

// Includes the VDP client, driver and child pipe round trip. All four initial
// fields remain candidates throughout the unchanged refinement.
func BenchmarkNativeDifferentialScan(b *testing.B) {
	s := startNativeE2E(b, buildNativeE2E(b))
	action := graph.Action{Node: "fixture", Name: "scan", Args: json.RawMessage(`{"mode":"unchanged"}`)}
	var result struct {
		Matches int
		Fields  []string
	}
	want := []string{"heap.score", "heap.energy", "data.level", "data.limit"}
	b.ReportAllocs()
	for b.Loop() {
		e, err := s.driver.Invoke(b.Context(), action)
		result.Matches, result.Fields = 0, result.Fields[:0]
		if err != nil || json.Unmarshal(e.Value, &result) != nil || result.Matches != len(want) || !slices.Equal(result.Fields, want) {
			b.Fatalf("scan returned %s, %v", e.Value, err)
		}
	}
}

func TestNativeE2E(t *testing.T) {
	driver := buildNativeE2E(t)
	t.Run("extensionEOF", func(t *testing.T) {
		// This ordinary host explicitly borrows its score to the DLL and
		// returns exit code 6 if it is not restored before unloading.
		host := filepath.Join(t.TempDir(), "host.exe")
		build := exec.CommandContext(t.Context(), "C:/msys64/ucrt64/bin/g++.exe",
			"-std=c++20", "-Wall", "-Wextra", "-Wshadow", "-Werror", "-municode", "-static",
			"../../examples/drivers/targets/host.cpp", "-o", host)
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("extension host build: %v\n%s", err, out)
		}
		dll := filepath.Join(filepath.Dir(driver), "testdata", "fixture", "voodoo-native-rt.dll")
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, host, dll)
		cmd.Stdin = strings.NewReader("state\nstate -2147483648\nstate 2147483648\nstate\n" +
			"state 1\x00extra\npatch 1\nscan exact 3\nstate " + strings.Repeat("0", 4096) +
			"\nstate\nstate 325\n")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("extension child failed: %v\n%s", err, out)
		}
		want := []any{107, math.MinInt32, nil, math.MinInt32, nil, nil, nil, nil, math.MinInt32, 325}
		rows := bytes.Split(bytes.TrimSpace(out), []byte{'\n'})
		if len(rows) != len(want) {
			t.Fatalf("unexpected extension output: %s", out)
		}
		for i, line := range rows {
			reply := nativeJSON[struct {
				PID   int
				Score *int
				Error string
			}](t, line)
			if want[i] == nil {
				if reply.Error == "" || reply.Score != nil {
					t.Fatalf("expected rejection at line %d: %s", i+1, line)
				}
			} else if reply.Error != "" || reply.PID != cmd.Process.Pid || reply.Score == nil || *reply.Score != want[i] {
				t.Fatalf("unexpected extension state at line %d: %s", i+1, line)
			}
		}
	})
	t.Run("scannerMCP", func(t *testing.T) { testScannerMCP(t, driver) })
	t.Run("fixtureEOF", func(t *testing.T) {
		// Truncated or overlong input must never execute a command prefix.
		// Shut down at EOF with both a live patch and held key.
		dir := filepath.Join(filepath.Dir(driver), "testdata", "fixture")
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, filepath.Join(dir, "native-fixture.exe"))
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(strings.Join([]string{
			"state 400\x00ignored", "state 400\rignored", "state 400" + strings.Repeat(" ", 4096),
			"state", "patch 1", "input keydown", "",
		}, "\n"))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("fixture exit: %v %s", err, stderr.String())
		}
		lines := bufio.NewScanner(bytes.NewReader(out))
		for i := 0; i < 6; i++ {
			if !lines.Scan() {
				t.Fatalf("missing fixture reply %d: %v, %s", i, lines.Err(), out)
			}
			reply := nativeJSON[struct {
				Error              string
				Score, Mode, Value int
				Down               bool
			}](t, lines.Bytes())
			if i < 3 && reply.Error == "" || i == 3 && reply.Score != 100 ||
				i == 4 && (reply.Mode != 1 || reply.Value != 42) || i == 5 && !reply.Down {
				t.Fatalf("reply %d: %s", i, lines.Text())
			}
		}
		if lines.Scan() || lines.Err() != nil {
			t.Fatalf("unexpected extra fixture output: %s (%v)", out, lines.Err())
		}
	})
	t.Run("recovery", func(t *testing.T) {
		s := startNativeE2E(t, driver)
		events, err := s.driver.Subscribe(t.Context(), graph.Subscription{Topics: []string{"native.rollback"}})
		if err != nil {
			t.Fatal(err)
		}
		s.want("value", 7)
		s.want("guarded", false)
		id := s.write("patch", 1)
		s.want("value", 42)
		s.want("guarded", true)
		type recovery struct {
			Recovered, BytesRestored bool
			Fault                    string
			Mode, Value              int
			ExceptionCode            uint32
			WALRecords               int
		}
		var last uint64
		for i, fault := range []struct {
			kind string
			code uint32
		}{{"illegal", 0xc000001d}, {"access", 0xc0000005}} {
			e := s.invoke("fault", map[string]any{"kind": fault.kind})
			r := nativeJSON[recovery](t, e.Value)
			if !r.Recovered || !r.BytesRestored || r.Fault != fault.kind || r.Mode != 1 || r.Value != 42 ||
				r.ExceptionCode != fault.code || r.WALRecords != i+2 {
				t.Fatalf("unexpected recovery %s", e.Value)
			}
			select {
			case event, ok := <-events:
				if !ok || event.Topic != "native.rollback" || event.Sequence <= last || nativeJSON[recovery](t, event.Data) != r {
					t.Fatalf("missing or invalid rollback event: %+v", event)
				}
				last = event.Sequence
			case <-time.After(2 * time.Second):
				t.Fatal("no rollback event")
			}
			s.want("pid", s.pid)
			s.want("value", 42)
			t.Logf("PID %d recovered: %s", s.pid, e.Value)
		}
		s.undo(id)
		s.want("patch", 0)
		s.want("guarded", false)
		s.want("value", 7)
		before := nativeJSON[int](t, s.read("handles"))
		for range 12 {
			s.undo(s.write("patch", 1))
		}
		after := nativeJSON[int](t, s.read("handles"))
		if before <= 0 || after != before {
			t.Fatalf("fixture handle count %d -> %d", before, after)
		}
		t.Logf("fixture handles after repeated patch and undo: %d -> %d", before, after)
	})

	t.Run("clock", func(t *testing.T) {
		s := startNativeE2E(t, driver)
		type sample struct {
			RealMs, VirtualMs, TickMs float64
			Samples                   uint64
		}
		now := func() sample { return nativeJSON[sample](t, s.read("time")) }
		measure := func(scale float64) {
			t.Helper()
			start := time.Now()
			a := now()
			time.Sleep(325 * time.Millisecond)
			b := now()
			elapsed := float64(time.Since(start)) / float64(time.Millisecond)
			realMS, virtualMS, ticks := b.RealMs-a.RealMs, b.VirtualMs-a.VirtualMs, b.TickMs-a.TickMs
			// GetTickCount64 has coarser granularity than the performance counter.
			if realMS < 300 || b.Samples <= a.Samples || math.Abs(realMS-elapsed) > elapsed*0.2+20 ||
				math.Abs(virtualMS-realMS*scale) > realMS*scale*0.05+2 ||
				math.Abs(ticks-realMS*scale) > 18*scale+1 {
				t.Fatalf("%.2fx elapsed %.1fms, start %+v end %+v", scale, elapsed, a, b)
			}
			t.Logf("target %.2fx, measured %.4fx QPC and %.4fx ticks", scale, virtualMS/realMS, ticks/realMS)
		}
		s.want("scale", 1)
		var previous float64
		for _, scale := range []float64{0.25, 4} {
			id := s.write("scale", scale)
			if now().VirtualMs < previous {
				t.Fatal("clock moved backwards on scale")
			}
			measure(scale)
			a := now()
			s.invoke("sleep", map[string]any{"ms": 80})
			b := now()
			if b.VirtualMs-a.VirtualMs < 79 || b.RealMs-a.RealMs > 80/scale+120 {
				t.Fatalf("%.2fx virtual sleep: %+v -> %+v", scale, a, b)
			}
			previous = b.VirtualMs
			s.undo(id)
			s.want("scale", 1)
			if now().VirtualMs < previous {
				t.Fatal("clock moved backwards on rollback")
			}
		}
		measure(1)
		id := s.write("paused", true)
		a := now()
		time.Sleep(75 * time.Millisecond)
		b := now()
		if b.VirtualMs != a.VirtualMs || b.TickMs != a.TickMs || b.RealMs <= a.RealMs {
			t.Fatalf("pause: %+v -> %+v", a, b)
		}
		s.invoke("step", map[string]any{"ms": 37})
		c := now()
		if math.Abs(c.VirtualMs-b.VirtualMs-37) > 0.01 || c.TickMs-b.TickMs != 37 {
			t.Fatalf("step: %+v -> %+v", b, c)
		}
		s.undo(id)
		s.want("paused", false)
		measure(1)
	})

	t.Run("window", func(t *testing.T) {
		s := startNativeE2E(t, driver)
		getCursorPos := syscall.NewLazyDLL("user32.dll").NewProc("GetCursorPos")
		cursor := func() [2]int32 {
			var p [2]int32
			if ok, _, err := getCursorPos.Call(uintptr(unsafe.Pointer(&p[0]))); ok == 0 {
				t.Fatal(err)
			}
			return p
		}
		type input struct {
			Keys, Clicks              int
			Down                      bool
			CursorBefore, CursorAfter [2]int32
		}
		for _, step := range []struct {
			event        string
			keys, clicks int
			down         bool
		}{
			{"keydown", 1, 0, true}, {"click", 1, 1, true}, {"keyup", 1, 1, false}, {"click", 1, 2, false},
		} {
			before := cursor()
			event := s.invoke("input", map[string]any{"event": step.event})
			atDispatch := nativeJSON[input](t, event.Value)
			got := nativeJSON[input](t, s.read("input"))
			after := cursor()
			if got.Keys != step.keys || got.Clicks != step.clicks || got.Down != step.down ||
				atDispatch != got || got.CursorBefore != before || got.CursorAfter != before || after != before {
				t.Fatalf("%s: fixture %+v, system cursor %v -> %v", step.event, got, before, after)
			}
		}
	})

	t.Run("recipe", func(t *testing.T) {
		s := startNativeE2E(t, driver)
		original := nativeJSON[string](t, s.read("address"))
		s.want("score", 100)
		scan := func(mode string, value int, want string) {
			t.Helper()
			args := map[string]any{"mode": mode}
			if mode == "exact" {
				args["value"] = value
			}
			result := s.invoke("scan", args)
			got := nativeJSON[struct {
				Matches int
				Fields  []string
			}](t, result.Value)
			if got.Matches != 1 || len(got.Fields) != 1 || got.Fields[0] != want {
				t.Fatalf("%s scan expected %s, got %s", mode, want, result.Value)
			}
		}
		scan("exact", 7, "data.level")
		scan("exact", 25, "heap.energy")
		scan("exact", 100, "heap.score")
		scan("unchanged", 0, "heap.score")
		id := s.write("score", 131)
		scan("increased", 0, "heap.score")
		s.undo(id)
		scan("decreased", 0, "heap.score")
		id = s.write("score", 117)
		scan("changed", 0, "heap.score")
		s.undo(id)
		sig := nativeJSON[struct {
			Verified bool
			Pattern  string
		}](t, s.invoke("scan.verify", map[string]any{}).Value)
		if !sig.Verified || !strings.Contains(sig.Pattern, "?") {
			t.Fatalf("bad signature %+v", sig)
		}
		export := func() string {
			return nativeJSON[string](t, s.invoke("recipe.export", map[string]any{"score": 325}).Value)
		}
		recipe := export()
		if !strings.Contains(recipe, sig.Pattern) || recipe != export() {
			t.Fatalf("nondeterministic or incomplete recipe: %s", recipe)
		}
		manifest, err := modpkg.ParseManifest([]byte(recipe))
		if err != nil || manifest.Mod.Schema != 3 || manifest.Mod.Entry != "" || len(manifest.Drivers) != 1 || manifest.Drivers[0].Name != "native" ||
			len(manifest.Rules) != 1 || manifest.Rules[0].Action != "vdp.invoke" {
			t.Fatalf("invalid standalone recipe: %v\n%s", err, recipe)
		}
		// Persist the actual document across the child process boundary.
		path := filepath.Join(filepath.Dir(driver), "mod.toml")
		if err := os.WriteFile(path, []byte(recipe), 0600); err != nil {
			t.Fatal(err)
		}
		s.close()
		next := startNativeE2E(t, driver)
		address := nativeJSON[string](t, next.read("address"))
		if s.pid == next.pid || original == "" || address == "" || address == original {
			t.Fatalf("expected new PID and relocated state, got %d/%s -> %d/%s", s.pid, original, next.pid, address)
		}
		next.want("score", 100)
		saved, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		bad := strings.Replace(string(saved), sig.Pattern, "00 00", 1)
		args, err := json.Marshal(map[string]string{"toml": bad})
		if err != nil {
			t.Fatal(err)
		}
		var rpc *vdp.RPCError
		if _, err := next.driver.Invoke(t.Context(), graph.Action{Node: "fixture", Name: "recipe.apply", Args: args}); !errors.As(err, &rpc) || rpc.Code != -32602 {
			t.Fatalf("tampered signature: %v", err)
		}
		next.want("score", 100)
		e := next.invoke("recipe.apply", map[string]any{"toml": string(saved)})
		next.want("score", 325)
		next.undo(e.UndoID)
		next.want("score", 100)
		if err := next.driver.Rollback(t.Context(), e.UndoID); err == nil {
			t.Fatal("replayed receipt")
		}
		// Install the exported apply rule through the existing rule engine, too.
		// Resolve only the expected driver to our already-running child session.
		stack := rt.New(context.Background(), rt.Host{Driver: func(_ context.Context, spec rt.DriverSpec) (graph.GraphProvider, error) {
			if spec.Name != "native" || spec.Transport != "stdio" || spec.Command != filepath.Base(driver) || len(spec.Args) != 0 {
				return nil, errors.New("unexpected recipe driver")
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
		next.want("score", 325)
		if err := stack.UndoMod(manifest.Mod.ID); err != nil {
			t.Fatal(err)
		}
		select {
		case <-next.driver.Done():
		default:
			t.Fatal("driver survived runtime undo")
		}
		t.Logf("replayed recipe from PID %d on relocated PID %d, 100 -> 325 -> 100", s.pid, next.pid)
	})
}
