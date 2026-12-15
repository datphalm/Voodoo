//go:build windows && amd64

package drivers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
)

type hostCLI struct {
	path string
	info sidecar.Info
}

func (c hostCLI) command(t *testing.T, input string, success bool, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.path, args...)
	cmd.Stdin = strings.NewReader(input)
	var log bytes.Buffer
	cmd.Stderr = &log
	out, err := cmd.Output()
	for _, secret := range []string{c.info.Token, c.info.ControlToken} {
		if secret == "" || bytes.Contains(out, []byte(secret)) || bytes.Contains(log.Bytes(), []byte(secret)) {
			t.Fatal("private credential missing or leaked")
		}
	}
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	if success && err != nil {
		t.Fatalf("CLI %s: %v %s", args[0], err, log.String())
	}
	if !success {
		var failure *exec.ExitError
		if !errors.As(err, &failure) || failure.ExitCode() != 1 || log.Len() == 0 {
			t.Fatalf("CLI %s did not explicitly reject invalid request: %v", args[0], err)
		}
	}
	return out
}

func (c hostCLI) cli(t *testing.T, args ...string) []byte {
	t.Helper()
	return c.command(t, "", true, append(args, "--json")...)
}

func (c hostCLI) reject(t *testing.T, args ...string) {
	t.Helper()
	c.command(t, "", false, append(args, "--json")...)
}

func (c hostCLI) read(t *testing.T, node, name string) json.RawMessage {
	t.Helper()
	cell := parse[graph.StateCell](t, c.cli(t, "graph", "read", node, name))
	if cell.Name != name || len(cell.Value) == 0 {
		t.Fatalf("missing %s.%s", node, name)
	}
	return cell.Value
}

// A fresh MCP process per call ensures handles and the stack belong to the
// authenticated live workspace and survive a single stdio client's EOF.
func (c hostCLI) tool(t *testing.T, name string, args map[string]any, success bool) json.RawMessage {
	t.Helper()
	var script bytes.Buffer
	script.WriteString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
`)
	if err := json.NewEncoder(&script).Encode(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}); err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(c.command(t, script.String(), true, "mcp")))
	var init struct {
		ID     int
		Result struct{ ProtocolVersion string }
	}
	if err := d.Decode(&init); err != nil || init.ID != 1 || init.Result.ProtocolVersion != "2025-06-18" {
		t.Fatalf("MCP initialization: %v", err)
	}
	var reply struct {
		ID     int
		Error  json.RawMessage
		Result struct {
			IsError           bool
			Content           []struct{ Text string }
			StructuredContent json.RawMessage
		}
	}
	if err := d.Decode(&reply); err != nil || reply.ID != 2 || !errors.Is(d.Decode(new(any)), io.EOF) {
		t.Fatalf("MCP %s malformed response: %v", name, err)
	}
	r := reply.Result
	if len(reply.Error) != 0 || len(r.Content) != 1 || r.IsError == success {
		t.Fatalf("MCP %s success mismatch, isError=%t protocolError=%s", name, r.IsError, reply.Error)
	}
	if !success {
		if len(r.StructuredContent) > 0 {
			t.Fatalf("MCP %s returned data on failure", name)
		}
		return nil
	}
	if !bytes.Equal(r.StructuredContent, []byte(r.Content[0].Text)) {
		t.Fatalf("MCP %s text and structured responses differ", name)
	}
	return r.StructuredContent
}

func claims(t *testing.T, want int) []journal.ResourceClaim {
	t.Helper()
	wal := journal.Default()
	pending, err := wal.Pending(t.Context())
	if err != nil || len(pending) != want {
		t.Fatalf("want %d ownership claims, got %d: %v", want, len(pending), err)
	}
	if err := wal.Verify(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, claim := range pending {
		if claim.ID == "" || claim.PID < 2 || claim.Identity == "" {
			t.Fatal("missing WAL process identity")
		}
	}
	return pending
}

func driverClaims(t *testing.T, want int) []journal.ResourceClaim {
	t.Helper()
	pending := claims(t, want)
	for _, c := range pending {
		if c.Kind != "driver" {
			t.Fatalf("unexpected WAL claim %q", c.Kind)
		}
	}
	return pending
}

func recipePath(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "examples", "drivers", "recipes", name, "mod.toml"))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func appliedHandle(t *testing.T, out []byte, recipe string) string {
	t.Helper()
	var got struct {
		Mod                               struct{ ID string }
		Provider, Backend, Target, Handle string
	}
	provider, backend, explicit := strings.Cut(recipe, "-")
	if !explicit {
		backend = provider
	}
	id := recipe
	switch provider {
	case "native":
		id = "native-score"
	case "net":
		id = "net-loopback"
	}
	if json.Unmarshal(out, &got) != nil || got.Mod.ID != id || got.Provider != provider || got.Backend != backend || got.Target != "local" ||
		!session.IsUndoHandle(got.Handle) || !strings.HasPrefix(got.Handle, "undo_") || len(got.Handle) < 25 || strings.ContainsAny(got.Handle, "/\\") {
		t.Fatalf("bad %s apply response or rollback handle", recipe)
	}
	low := bytes.ToLower(out)
	for _, marker := range []string{`"undoid"`, `"receipt"`, `"identity"`, `"command"`} {
		if bytes.Contains(low, []byte(marker)) {
			t.Fatalf("%s leaked provider metadata", recipe)
		}
	}
	return got.Handle
}

func (c hostCLI) verifyRecipe(t *testing.T, recipe string) []func() {
	t.Helper()
	provider, backend, _ := strings.Cut(recipe, "-")
	root := map[string]string{"native": "native/fixture", "vm": "vm/root", "gfx": "gfx/pipeline", "net": "net/loopback"}[provider]
	if backend != "" && parse[string](t, c.read(t, root, "backend")) != backend {
		t.Fatalf("wrong live backend for %s", recipe)
	}
	switch provider {
	case "native", "vm":
		node := root
		if provider == "vm" {
			node = "vm/player"
		}
		if parse[int](t, c.read(t, node, "score")) != 325 {
			t.Fatalf("%s did not set score", recipe)
		}
	case "gfx":
		if !slices.Equal(parse[[]int](t, c.read(t, root, "pixel")), []int{0, 255, 0, 255}) {
			t.Fatalf("%s did not render green", recipe)
		}
	case "net":
		type rule struct{ Field, From, To, Scope string }
		rules := parse[[]rule](t, c.read(t, root, "rules"))
		if !slices.Equal(rules, []rule{{"message", "hello", "hello from VDP", "both"}}) {
			t.Fatal("wrong live loopback rules")
		}
		type process struct{ PID uint32 }
		server := parse[process](t, c.read(t, root, "server"))
		clients := parse[[]process](t, c.read(t, root, "clients"))
		if len(clients) < 4 {
			t.Fatal("incomplete TLS client group")
		}
		var exited []func()
		for _, p := range append(clients, server) {
			exited = append(exited, pin(t, p.PID))
		}
		return exited
	default:
		t.Fatalf("unknown recipe %s", recipe)
	}
	return []func(){pin(t, parse[uint32](t, c.read(t, root, "pid")))}
}

func TestLocalDriverRecipes(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	profile := privateDir(t, ".")
	exe := compileCLI(t, profile)
	bundle := filepath.Join(profile, "staged drivers")
	cmd := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-NonInteractive",
		"-File", "../scripts/stage-driver-fixtures.ps1", "-OutDir", bundle)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("staging drivers: %v\n%s", err, output)
	}
	t.Setenv("VOODOO_DRIVER_DIR", bundle)
	sc := isolatedHost(t, profile)
	c := hostCLI{exe, sc.Info()}
	run := func(name string, check func(*testing.T)) {
		t.Run(name, func(t *testing.T) {
			// Contain an assertion failure to one backend. The explicit undo and
			// exit checks in successful paths must complete without this fallback.
			t.Cleanup(func() {
				if !t.Failed() {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if _, err := sidecar.Call(ctx, &c.info, "undo.target", session.Request{Target: "local"}); err != nil {
					t.Errorf("cleanup after failure: %v", err)
				}
			})
			check(t)
		})
	}
	for _, recipe := range []string{"native", "gfx-dx11", "gfx-dx12", "gfx-opengl", "gfx-vulkan", "vm-jvm", "vm-python", "vm-dotnet", "vm-unity", "vm-unreal", "net"} {
		run(recipe, func(t *testing.T) {
			path := recipePath(t, recipe)
			var stale string
			for range 2 {
				handle := appliedHandle(t, c.cli(t, "apply", path, "local"), recipe)
				if handle == stale {
					t.Fatal("stale handle reused")
				}
				if stale != "" {
					c.reject(t, "undo", stale)
				}
				claim := driverClaims(t, 1)[0]
				done := append(c.verifyRecipe(t, recipe), pin(t, uint32(claim.PID)))
				c.cli(t, "undo", handle)
				driverClaims(t, 0)
				checkProviders(t, c.cli(t, "vdp", "list"), nil)
				for _, check := range done {
					check()
				}
				stale = handle
			}
			t.Log("applied and replayed on fresh children, two independent handles, empty verified WAL after both undos")
		})
	}
	run("ownership", c.checkOwnership)
	run("studio", c.checkStudio)
	run("guardrails", c.checkGuardrails)
	run("wish", c.checkWish)
	run("MCP", c.checkScanner)
	t.Run("crashRecovery", func(t *testing.T) { checkCrashRecovery(t, exe) })
}

func (c hostCLI) checkOwnership(t *testing.T) {
	native, vm := recipePath(t, "native"), recipePath(t, "vm-jvm")
	one := appliedHandle(t, c.cli(t, "apply", native, "local"), "native")
	two := appliedHandle(t, c.cli(t, "apply", vm, "local"), "vm-jvm")
	if one == two {
		t.Fatal("handle collision")
	}
	driverClaims(t, 2)
	c.reject(t, "apply", native, "local")
	c.reject(t, "apply", recipePath(t, "vm-python"), "local")
	c.reject(t, "graph", "write", "native/fixture", "score", "--value", "123")
	c.cli(t, "undo", one)
	c.reject(t, "undo", one)
	driverClaims(t, 1)
	checkProviders(t, c.cli(t, "vdp", "list"), []string{"vm"})
	if parse[int](t, c.read(t, "vm/player", "score")) != 325 {
		t.Fatal("undo crossed provider ownership")
	}
	c.cli(t, "vdp", "disconnect", "vm")
	c.reject(t, "undo", two)
	driverClaims(t, 0)
	old := appliedHandle(t, c.cli(t, "apply", native, "local"), "native")
	c.cli(t, "undo", "local")
	driverClaims(t, 0)
	current := appliedHandle(t, c.cli(t, "apply", native, "local"), "native")
	if current == old {
		t.Fatal("reused handle across workspaces")
	}
	c.reject(t, "undo", old)
	if parse[int](t, c.read(t, "native/fixture", "score")) != 325 {
		t.Fatal("stale workspace handle affected new session")
	}
	c.cli(t, "undo", "--mod", "native-score", "--app", "local")
	driverClaims(t, 0)
	c.reject(t, "undo", current)
}

func (c hostCLI) checkGuardrails(t *testing.T) {
	path := recipePath(t, "native")
	c.cli(t, "apply", path, "local", "--dry-run")
	c.reject(t, "apply", path, "local", "--lock")
	c.reject(t, "apply", path, "local", "--pid", "1")
	c.reject(t, "apply", path, "local", "--watch")
	driverClaims(t, 0)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "mod.toml")
	write := func(raw []byte) {
		t.Helper()
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(data)
	req, err := session.LocalDriverRequest(t.Context(), file, false)
	if err != nil {
		t.Fatal(err)
	}
	bad := c.info
	bad.ControlToken = bad.Token
	if _, err := sidecar.Call(t.Context(), &bad, "driver.apply", req); err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("expected control authorization rejection, got %v", err)
	}
	write(bytes.Replace(data, []byte(`"score":325`), []byte(`"score":326`), 1))
	if _, err := sidecar.Call(t.Context(), &c.info, "driver.apply", req); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected stale manifest rejection, got %v", err)
	}
	write(bytes.Replace(data, []byte("voodoo-driver-native.exe"), []byte("../voodoo-driver-native.exe"), 1))
	c.reject(t, "apply", file, "local")
	// A syntactically valid recipe reaches the live compiler. A failed
	// compilation must tear down the new driver, including its WAL claim.
	// A rejected preflight alone would also leave zero pending claims.
	// Require the authenticated ledger to show an actual driver lifecycle.
	ledgerSize := func() int64 {
		t.Helper()
		file, err := os.Stat(filepath.Join(journal.Default().Dir, "journal.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return file.Size()
	}
	for _, recipe := range []string{"gfx-dx11", "gfx-dx12"} {
		gfx, err := os.ReadFile(recipePath(t, recipe))
		if err != nil {
			t.Fatal(err)
		}
		invalid := bytes.Replace(gfx, []byte("float4(0,1,0,1)"), []byte("undefinedFunction()"), 1)
		if bytes.Equal(invalid, gfx) {
			t.Fatalf("could not corrupt %s HLSL", recipe)
		}
		write(invalid)
		if _, err := session.LocalDriverRequest(t.Context(), file, false); err != nil {
			t.Fatalf("%s test did not reach compiler: %v", recipe, err)
		}
		before := ledgerSize()
		c.reject(t, "apply", file, "local")
		driverClaims(t, 0)
		if ledgerSize() <= before {
			t.Fatalf("invalid %s shader did not reach a journal-owned driver", recipe)
		}
		checkProviders(t, c.cli(t, "vdp", "list"), nil)
	}
}

func (c hostCLI) checkScanner(t *testing.T) {
	type args = map[string]any
	empty := args{}
	c.tool(t, "verify_score", empty, false)
	exe := filepath.Join(os.Getenv("VOODOO_DRIVER_DIR"), "native", "voodoo-driver-native.exe")
	c.cli(t, "vdp", "connect", "--command", exe)
	driverClaims(t, 1)
	scan := func(args args) {
		t.Helper()
		result := parse[struct {
			Matches int
			Fields  []string
		}](t, c.tool(t, "scan_fields", args, true))
		if result.Matches != 1 || !slices.Equal(result.Fields, []string{"heap.score"}) {
			t.Fatal("wrong differential scan")
		}
	}
	verify := c.tool(t, "verify_score", empty, true)
	baseline := parse[struct {
		Verified bool
		Score    int
	}](t, verify)
	if !baseline.Verified || baseline.Score != 100 || bytes.Contains(verify, []byte("address")) {
		t.Fatal("bad native score verification")
	}
	check := func(name string, input args, score, pending int) {
		t.Helper()
		body := c.tool(t, name, input, true)
		result := parse[struct{ Score, Pending int }](t, body)
		if result.Score != score || result.Pending != pending || parse[int](t, c.read(t, "native/fixture", "score")) != score ||
			bytes.Contains(bytes.ToLower(body), []byte("undoid")) {
			t.Fatalf("wrong live score, undo depth or receipt exposure after %s", name)
		}
	}
	scan(args{"mode": "exact", "value": 100})
	check("set_score", args{"score": 120}, 120, 1)
	scan(args{"mode": "increased"})
	doc := parse[struct{ Toml string }](t, c.tool(t, "export_score_recipe", args{"score": 324}, true))
	if !strings.Contains(doc.Toml, "schema = 3") {
		t.Fatal("scanner did not export a recipe")
	}
	check("apply_score_recipe", args{"toml": doc.Toml}, 324, 2)
	check("undo_score", empty, 120, 1)
	check("undo_score", empty, 100, 0)
	c.tool(t, "undo_score", empty, false)
	c.cli(t, "vdp", "disconnect", "native")
	c.tool(t, "verify_score", empty, false)
	out := c.tool(t, "apply_mod", args{"app": "local", "mod_path": recipePath(t, "native")}, true)
	handle := appliedHandle(t, out, "native")
	c.tool(t, "set_score", args{"score": 12}, false)
	if parse[int](t, c.read(t, "native/fixture", "score")) != 325 {
		t.Fatal("scanner overrode mod-owned score")
	}
	c.tool(t, "rollback_mod", args{"app": "local", "mod_id": handle}, true)
	driverClaims(t, 0)
	c.reject(t, "undo", handle)
}

func checkCrashRecovery(t *testing.T, exe string) {
	// Own the foreground Sidecar in a second private profile. No PID is
	// selected from a process list and a crash cannot touch the other host.
	t.Setenv("LOCALAPPDATA", t.TempDir())
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "sidecar", "start", "--foreground", "--port", strconv.Itoa(port))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := session.Recover(ctx); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	info, _ := sidecar.Active(ctx)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for info == nil {
		select {
		case <-ctx.Done():
			t.Fatal("private sidecar did not start")
		case <-tick.C:
			info, _ = sidecar.Active(ctx)
		}
	}
	if info.PID != cmd.Process.Pid || info.Port != port {
		t.Fatal("wrong sidecar identity")
	}
	c := hostCLI{exe, *info}
	appliedHandle(t, c.cli(t, "apply", recipePath(t, "native"), "local"), "native")
	pending := claims(t, 2)
	if pending[0].Kind != "sidecar" || pending[0].PID != cmd.Process.Pid || pending[1].Kind != "driver" {
		t.Fatal("missing sidecar or driver ownership")
	}
	exited := pin(t, uint32(pending[1].PID))
	fixture := pin(t, parse[uint32](t, c.read(t, "native/fixture", "pid")))
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("sidecar did not crash")
	}
	exited()
	fixture()
	claims(t, 2)
	recovery := parse[struct{ Recovery journal.RecoveryReport }](t, c.cli(t, "undo", "--recover")).Recovery
	if recovery.Corrupt != 0 || len(recovery.Failed) != 0 || !slices.Equal(recovery.Recovered, []string{pending[1].ID, pending[0].ID}) {
		t.Fatal("did not recover the two identity-bound claims in reverse order")
	}
	driverClaims(t, 0)
	t.Log("owned foreground sidecar terminated, driver and fixture exited on EOF, undo --recover released both claims")
}
