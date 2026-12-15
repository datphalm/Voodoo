//go:build windows && amd64 && voodoo_stress

package drivers_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/journal"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
)

// Build the actual drivers and their unmodified companion programs. The Go
// overlay adds a rendezvous only to this private test build. It cannot supply
// a result, replace a handler or bypass the SDK's receipt journal. Require
// the insertion points to remain unique so a refactor fails visibly.
func faultDriverOverlay(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	path, err := filepath.Abs(filepath.Join("internal", "driverkit", "session.go"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(b), "\r\n", "\n")
	insert := func(marker, replacement string) {
		t.Helper()
		if strings.Count(source, marker) != 1 {
			t.Fatalf("missing or ambiguous fault point %q", marker)
		}
		source = strings.Replace(source, marker, replacement, 1)
	}
	insert("import (", "import (\n\t\"net\"\n\t\"time\"")
	// For the score and graphics fixtures stop after reserving the
	// inverse, before the real child exchange in either direction.
	// Network rules live in the Go process, so stop after changing the
	// actual rule set, before VDP can acknowledge apply or rollback.
	insert("result, err := apply()", `
	if s.id != "net" { faultBarrier("apply") }
	result, err := apply()
	if err == nil && s.id == "net" { faultBarrier("apply") }
	if err == nil && s.id != "net" { faultBarrier("committed") }`)
	insert("if err := undo(); err != nil {", "if s.id != \"net\" { faultBarrier(\"undo\") }\nif err := undo(); err != nil {")
	insert("if committed && publish != nil", "if s.id == \"net\" { faultBarrier(\"undo\") }\nif committed && publish != nil")
	source += `
func faultBarrier(phase string) {
	if phase != os.Getenv("VOODOO_TEST_FAULT_PHASE") { return }
	// A failed rollback can be retried. Only the first call is interrupted.
	if err := os.Unsetenv("VOODOO_TEST_FAULT_PHASE"); err != nil { panic(err) }
	conn, err := net.DialTimeout("tcp4", "127.0.0.1:"+os.Getenv("VOODOO_TEST_FAULT_PORT"), time.Second)
	if err != nil { panic(err) }
	defer conn.Close()
	if err:=conn.SetDeadline(time.Now().Add(3*time.Second));err!=nil{panic(err)}
	if _,err:=fmt.Fprintln(conn,os.Getenv("VOODOO_TEST_FAULT_NONCE"),phase,os.Getpid());err!=nil{panic(err)}
	var command [1]byte
	if _,err:=conn.Read(command[:]);err!=nil{panic(err)}
	switch command[0] {
	case 'X': os.Exit(86)
	case 'C': return
	default: panic("bad test barrier")
	}
}
`
	overlay := filepath.Join(dir, "overlay.json")
	copyPath := filepath.Join(dir, "session.go")
	if err := os.WriteFile(copyPath, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	spec, err := json.Marshal(map[string]map[string]string{"Replace": {path: copyPath}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, spec, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOFLAGS", strings.TrimSpace(os.Getenv("GOFLAGS")+" \"-overlay="+overlay+"\""))
}

type faultProcess struct {
	pid uint32
	h   syscall.Handle
}

func faultPin(t *testing.T, pid uint32, expected string, interrupt bool) faultProcess {
	t.Helper()
	access := uint32(syscall.SYNCHRONIZE | syscall.PROCESS_QUERY_INFORMATION)
	if interrupt {
		access |= syscall.PROCESS_TERMINATE
	}
	h, err := syscall.OpenProcess(access, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.CloseHandle(h); err != nil {
			t.Error(err)
		}
	})
	var path [32768]uint16
	n := uint32(len(path))
	query := syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW")
	if ok, _, err := query.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&path[0])), uintptr(unsafe.Pointer(&n))); ok == 0 {
		t.Fatal(err)
	}
	if actual := syscall.UTF16ToString(path[:n]); !strings.EqualFold(actual, expected) {
		t.Fatalf("unexpected image for PID %d: %s", pid, actual)
	}
	if status, err := syscall.WaitForSingleObject(h, 0); err != nil || status != syscall.WAIT_TIMEOUT {
		t.Fatalf("PID %d not live at fault: %v", pid, err)
	}
	return faultProcess{pid, h}
}

func (p faultProcess) exited(t *testing.T, expected uint32) {
	t.Helper()
	if result, err := syscall.WaitForSingleObject(p.h, 5000); err != nil || result != syscall.WAIT_OBJECT_0 {
		t.Errorf("PID %d still running: %v", p.pid, err)
		return
	}
	var code uint32
	if err := syscall.GetExitCodeProcess(p.h, &code); err != nil || code != expected {
		t.Errorf("PID %d exit %d, want %d: %v", p.pid, code, expected, err)
	}
}

// Validate the current driver against the journal's creation time, not
// just a numeric PID. Only its direct children with exact private build
// paths can be interrupted, and only via the handle checked here.
func faultTree(t *testing.T, driver, recipe, runtimePath string, pid int, interrupt bool) (faultProcess, []faultProcess) {
	t.Helper()
	c := driverClaims(t, 1)[0]
	if c.PID != pid || pid < 2 {
		t.Fatal("unexpected WAL owner at fault")
	}
	parent := faultPin(t, uint32(pid), driver, false)
	var creation, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(parent.h, &creation, &exit, &kernel, &user); err != nil || strconv.FormatInt(creation.Nanoseconds(), 16) != c.Identity {
		t.Fatalf("driver creation time differs from WAL: %v", err)
	}
	names := map[string]int{}
	dir := filepath.Join(filepath.Dir(driver), "testdata", "fixture")
	if recipe == "net" {
		names = map[string]int{"schannel-fixture.exe": 2, "openssl-fixture.exe": 2, "server-fixture.exe": 1}
	} else if runtimePath != "" {
		if interrupt || !filepath.IsAbs(runtimePath) {
			t.Fatal("managed fixture hosts require an absolute image path and observation only")
		}
		dir = filepath.Dir(runtimePath)
		names[filepath.Base(runtimePath)] = 1
	} else {
		_, backend, explicit := strings.Cut(recipe, "-")
		if !explicit {
			backend = recipe
		}
		names[backend+"-fixture.exe"] = 1
	}
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(snapshot)
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var children []faultProcess
	for err = syscall.Process32First(snapshot, &entry); err == nil; err = syscall.Process32Next(snapshot, &entry) {
		if entry.ParentProcessID != parent.pid {
			continue
		}
		name := syscall.UTF16ToString(entry.ExeFile[:])
		if names[name] < 1 {
			t.Fatalf("unexpected child image %s", name)
		}
		children = append(children, faultPin(t, entry.ProcessID, filepath.Join(dir, name), interrupt))
		names[name]--
	}
	if !errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
		t.Fatal(err)
	}
	for name, count := range names {
		if count != 0 {
			t.Fatalf("missing %d live %s", count, name)
		}
	}
	t.Logf("checked private driver WAL owner PID %d and %d live child images", pid, len(children))
	return parent, children
}

func TestFaultDriverRecovery(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	t.Setenv("VOODOO_TEST_FAULT_PHASE", "")
	cli := compileCLI(t, t.TempDir())
	faultDriverOverlay(t)
	// Resolve the runtime images before isolatedHost redirects LOCALAPPDATA.
	runtimes := map[string]string{
		"vm-jvm":    filepath.Join(os.Getenv("JAVA_HOME"), "bin", "java.exe"),
		"vm-python": filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Python", "Python314", "python.exe"),
		"vm-dotnet": filepath.Join(os.Getenv("ProgramFiles"), "dotnet", "dotnet.exe"),
	}
	for _, recipe := range []string{"native", "gfx-dx11", "gfx-dx12", "gfx-opengl", "gfx-vulkan", "vm-unity", "vm-unreal", "vm-jvm", "vm-python", "vm-dotnet", "net"} {
		t.Run(recipe, func(t *testing.T) {
			provider, backend, _ := strings.Cut(recipe, "-")
			driver := build(t, provider, backend)
			t.Setenv("VOODOO_DRIVER_DIR", filepath.Dir(driver))
			var phases []string
			switch recipe {
			case "native", "gfx-dx11", "vm-unity", "net":
				phases = []string{"apply", "undo", "concurrent"}
			}
			if recipe != "net" {
				// Exit after the change, before sending the receipt. The
				// network apply case already interrupts at this point.
				phases = append(phases, "committed")
			}
			for _, phase := range phases {
				t.Run(phase, func(t *testing.T) {
					sc := isolatedHost(t, t.TempDir())
					h := hostCLI{cli, sc.Info()}
					req, err := session.LocalDriverRequest(t.Context(), recipePath(t, recipe), false)
					if err != nil {
						t.Fatal(err)
					}
					if phase == "concurrent" {
						faultConcurrent(t, h, recipe, req)
						return
					}
					faultInterrupt(t, h, driver, recipe, runtimes[recipe], phase, req)
				})
			}
		})
	}
}

func faultInterrupt(t *testing.T, h hostCLI, driver, recipe, runtimePath, phase string, req session.Request) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	nonce := rand.Text()
	t.Setenv("VOODOO_TEST_FAULT_PORT", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	t.Setenv("VOODOO_TEST_FAULT_NONCE", nonce)
	t.Setenv("VOODOO_TEST_FAULT_PHASE", phase)
	var stale string
	op := "driver.apply"
	if phase == "undo" {
		stale = appliedHandle(t, h.cli(t, "apply", recipePath(t, recipe), "local"), recipe)
		// The process intentionally interrupted below cannot exit zero.
		// faultTree checks its exit code and all siblings separately.
		h.verifyRecipe(t, recipe)
		op = "undo.handle"
		req = session.Request{Target: "local", Name: stale}
	}
	result := make(chan error, 1)
	if err := ln.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var request sync.WaitGroup
	defer func() {
		cancel()
		request.Wait()
	}()
	request.Go(func() {
		_, err := sidecar.Call(ctx, &h.info, op, req)
		result <- err
		_ = ln.Close()
	})
	conn, err := ln.AcceptTCP()
	if err != nil {
		cancel()
		t.Fatalf("never reached %s barrier: %v, control: %v", phase, err, <-result)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var gotNonce, gotPhase string
	var pid int
	if _, err := fmt.Fscanln(bufio.NewReader(conn), &gotNonce, &gotPhase, &pid); err != nil || gotNonce != nonce || gotPhase != phase {
		t.Fatalf("barrier authentication or direction failed: %v", err)
	}
	providerExit := recipe == "net" || phase == "committed"
	parent, children := faultTree(t, driver, recipe, runtimePath, pid, !providerExit)
	parentExit := uint32(0)
	if providerExit {
		parentExit = 86
		if _, err := conn.Write([]byte("X")); err != nil {
			t.Fatal(err)
		}
	} else {
		if len(children) != 1 {
			t.Fatal("expected one isolated child")
		}
		child := children[0]
		if err := syscall.TerminateProcess(child.h, 86); err != nil {
			t.Fatal(err)
		}
		child.exited(t, 86)
		if _, err := conn.Write([]byte("C")); err != nil {
			t.Fatal(err)
		}
	}
	err = <-result
	if err == nil || ctx.Err() != nil {
		t.Fatalf("interrupted %s returned %v, context %v", phase, err, ctx.Err())
	}
	t.Logf("%s rejected interrupted %s: %v", recipe, phase, err)
	if providerExit && !strings.Contains(err.Error(), "EOF") && !strings.Contains(err.Error(), "closed pipe") {
		t.Errorf("missing driver channel error: %v", err)
	}
	if providerExit && op == "driver.apply" && !strings.Contains(err.Error(), "exit status 86") {
		t.Errorf("missing provider exit error on failed apply: %v", err)
	}
	if !providerExit && !strings.Contains(err.Error(), fmt.Sprintf("fixture %d:", children[0].pid)) {
		t.Errorf("missing failed fixture identity: %v", err)
	}
	if !providerExit && phase == "undo" {
		// A failed inverse remains owned until a successful retry or
		// explicit workspace teardown, which must report the broken pipe.
		if got := driverClaims(t, 1)[0]; got.PID != pid {
			t.Fatal("rollback failure changed the WAL owner")
		}
		h.reject(t, "undo", stale)
		if _, err := sidecar.Call(ctx, &h.info, "undo.target", session.Request{Target: "local"}); err == nil || ctx.Err() != nil {
			t.Fatalf("failed inverse disappeared on shutdown: %v", err)
		}
		parentExit = 1
	}
	parent.exited(t, parentExit)
	if providerExit {
		childExit := uint32(0)
		if phase == "committed" && (recipe == "vm-unity" || recipe == "vm-unreal") {
			// abi::serve checks the original snapshot at EOF. The provider
			// exited after the write, so the ABI fixture must detect the
			// missing rollback. Normal undo below must still exit zero.
			childExit = 1
		}
		for _, p := range children {
			p.exited(t, childExit)
		}
		t.Logf("verified provider exit %d and %d child exits with status %d", parentExit, len(children), childExit)
	}
	// The connection watcher removes the exited driver asynchronously.
	faultWaitEmpty(t, h)
	mods, err := sidecar.Call(ctx, &h.info, "mods", session.Request{Target: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if string(mods) != "[]" {
		t.Errorf("runtime still owns a mod after every process exited, empty verified WAL and vdp.list: %s", mods)
	}
	t.Setenv("VOODOO_TEST_FAULT_PHASE", "")
	current := appliedHandle(t, h.cli(t, "apply", recipePath(t, recipe), "local"), recipe)
	if stale != "" {
		if current == stale {
			t.Fatal("handle reused after child exit")
		}
		h.reject(t, "undo", stale)
	}
	done := append(h.verifyRecipe(t, recipe), pinImage(t, uint32(driverClaims(t, 1)[0].PID), driver))
	h.cli(t, "undo", current)
	for _, exit := range done {
		exit()
	}
	driverClaims(t, 0)
	checkProviders(t, h.cli(t, "vdp", "list"), nil)
}

func faultWaitEmpty(t *testing.T, h hostCLI) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		providers, err := sidecar.Call(ctx, &h.info, "vdp.list", session.Request{Target: "local"})
		if err != nil {
			t.Fatal(err)
		}
		claims, err := journal.Default().Pending(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(claims) == 0 && string(providers) == "[]" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%d claims and %s providers after interruption", len(claims), providers)
		case <-tick.C:
		}
	}
	driverClaims(t, 0)
}

func faultConcurrent(t *testing.T, h hostCLI, recipe string, req session.Request) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	type answer struct {
		body json.RawMessage
		err  error
	}
	// A cohort may race a previous handle's undo against new applies.
	// Exactly one undo wins. Zero or one apply may win, depending on
	// whether an applicant was serialized after the successful undo.
	group := func(apply bool, undo string) json.RawMessage {
		t.Helper()
		start := make(chan struct{})
		var wg sync.WaitGroup
		var applied, undone [8]answer
		send := func(op string, r session.Request, answers []answer) {
			for i := range answers {
				wg.Go(func() {
					<-start
					answers[i].body, answers[i].err = sidecar.Call(ctx, &h.info, op, r)
				})
			}
		}
		if apply {
			send("driver.apply", req, applied[:])
		}
		if undo != "" {
			send("undo.handle", session.Request{Target: "local", Name: undo}, undone[:])
		}
		close(start)
		wg.Wait()
		check := func(answers []answer, rejection string) json.RawMessage {
			var winner json.RawMessage
			for _, a := range answers {
				if a.err != nil {
					if !strings.Contains(a.err.Error(), rejection) {
						t.Fatalf("unexpected rejection: %v", a.err)
					}
					continue
				}
				if winner != nil || len(a.body) == 0 {
					t.Fatal("duplicate winner or empty success reply")
				}
				winner = a.body
			}
			return winner
		}
		if undo != "" && check(undone[:], "no active driver installation") == nil {
			t.Fatal("no undo winner")
		}
		if apply {
			return check(applied[:], "driver already connected")
		}
		return nil
	}
	handle := appliedHandle(t, group(true, ""), recipe)
	old := driverClaims(t, 1)[0]
	done := append(h.verifyRecipe(t, recipe), pin(t, uint32(old.PID)))
	replacement := group(true, handle)
	for _, exit := range done {
		exit()
	}
	if replacement == nil {
		driverClaims(t, 0)
		checkProviders(t, h.cli(t, "vdp", "list"), nil)
		replacement = group(true, "")
	}
	next := appliedHandle(t, replacement, recipe)
	owner := driverClaims(t, 1)[0]
	if next == handle || old.ID == owner.ID || old.PID == owner.PID && old.Identity == owner.Identity {
		t.Fatal("replacement reused ownership")
	}
	h.reject(t, "undo", handle)
	done = append(h.verifyRecipe(t, recipe), pin(t, uint32(owner.PID)))
	group(false, next)
	for _, exit := range done {
		exit()
	}
	driverClaims(t, 0)
	checkProviders(t, h.cli(t, "vdp", "list"), nil)
	t.Log("two distinct owners and one undo each across duplicate and mixed cohorts of eight clients per operation")
}
