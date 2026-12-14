package journal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func runChild(t *testing.T, dir string) {
	s := WALStore{Dir: dir}
	ctx := t.Context()
	switch os.Getenv("VOODOO_TEST_JOURNAL_MODE") {
	case "crash":
		if _, err := s.TrackSelf(ctx, "keeper"); err != nil {
			t.Fatal(err)
		}
		l, err := s.open(ctx)
		must(t, err)
		if _, err = l.log.WriteAt([]byte(`{"entry":{`), l.size); err != nil {
			t.Fatal(err)
		}
		must(t, l.log.Sync())
		os.Exit(17) // Simulate an abrupt exit with the cross-process lock held.
	case "write":
		for i := range 6 {
			must(t, s.Claim(ctx, claim(fmt.Sprintf("proc-%d-%d", os.Getpid(), i))))
		}
	case "wait":
		fmt.Println("ready")
		var ch [1]byte
		_, _ = os.Stdin.Read(ch[:])
	default:
		t.Fatal("invalid child mode")
	}
}

func child(t *testing.T, s WALStore, mode string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCrossProcessWriters$")
	cmd.Env = append(os.Environ(), "VOODOO_TEST_JOURNAL_CHILD="+s.Dir, "VOODOO_TEST_JOURNAL_MODE="+mode)
	return cmd
}

func TestCrashWithLiveDriverAndStaleKeeper(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	dead := child(t, s, "crash")
	if out, err := dead.CombinedOutput(); err == nil || dead.ProcessState.ExitCode() != 17 {
		t.Fatalf("crash simulation: %s %v", out, err)
	}
	live := child(t, s, "wait")
	input, err := live.StdinPipe()
	must(t, err)
	defer input.Close()
	output, err := live.StdoutPipe()
	must(t, err)
	must(t, live.Start())
	defer func() {
		if live.ProcessState == nil {
			_ = live.Process.Kill()
			_ = live.Wait()
		}
	}()
	reader := bufio.NewReader(output)
	ready, err := reader.ReadString('\n')
	must(t, err)
	if strings.TrimSpace(ready) != "ready" {
		t.Fatal(ready)
	}
	driver, err := s.TrackProcess(ctx, "driver", live.Process)
	must(t, err)
	pending, err := s.Pending(ctx)
	must(t, err)
	if len(pending) != 2 || pending[0].Kind != "keeper" || pending[1].ID != driver || pending[1].PID != live.Process.Pid || pending[1].Identity == "" {
		t.Fatal(pending)
	}
	wrong := pending[1]
	wrong.Identity += "stale"
	must(t, stopProcess(ctx, wrong))
	if _, err := processIdentity(live.Process, true); err != nil {
		t.Fatal("signalled a replacement PID", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := stopProcess(canceled, pending[1]); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	must(t, s.Claim(ctx, claim("effect")))
	s.Restore = func(ctx context.Context, c ResourceClaim) error {
		if _, err := processIdentity(live.Process, false); !gone(err) {
			return fmt.Errorf("driver still running at recovery: %v", err)
		}
		return nil
	}
	report, err := s.Recover(ctx)
	must(t, err)
	if report.Corrupt != 1 || !slices.Equal(report.Recovered, []string{"effect", driver, pending[0].ID}) {
		t.Fatal(report)
	}
	if err := live.Wait(); err == nil || live.ProcessState.Success() {
		t.Fatal("live driver survived", err)
	}
	report, err = s.Recover(ctx)
	must(t, err)
	if len(report.Recovered) != 0 || len(report.Failed) != 0 {
		t.Fatal(report)
	}
}

func TestCrossProcessWriters(t *testing.T) {
	if dir := os.Getenv("VOODOO_TEST_JOURNAL_CHILD"); dir != "" {
		runChild(t, dir)
		return
	}
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	procs := []*exec.Cmd{child(t, s, "write"), child(t, s, "write"), child(t, s, "write")}
	for _, cmd := range procs {
		must(t, cmd.Start())
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
	}
	must(t, s.Claim(ctx, claim("local")))
	for _, cmd := range procs {
		must(t, cmd.Wait())
	}
	pending, err := s.Pending(ctx)
	must(t, err)
	if len(pending) != 19 {
		t.Fatal(pending)
	}
}

func TestProcessGuards(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	if _, err := s.TrackProcess(ctx, "driver", nil); err == nil {
		t.Fatal("nil process")
	}
	if _, err := s.TrackSelf(ctx, "bogus"); err == nil {
		t.Fatal("unknown process kind")
	}
	if err := stopProcess(ctx, ResourceClaim{PID: 1, Identity: "system"}); err == nil {
		t.Fatal("accepted system PID")
	}
	id, err := s.TrackSelf(ctx, "sidecar")
	must(t, err)
	if report, err := s.Recover(ctx); err == nil || report.Failed[id] == "" {
		t.Fatal(report, err)
	}
	must(t, s.Release(ctx, id))
	parent, err := os.FindProcess(os.Getppid())
	if err == nil {
		defer parent.Release()
		if _, err = s.TrackProcess(ctx, "driver", parent); err == nil {
			t.Fatal("claimed a non-child process")
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.TrackSelf(canceled, "sidecar"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestOwnedFilesAndReplacement(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	var ids []string
	var files []string
	for i, kind := range []string{"temp", "lock", "temp"} {
		path := filepath.Join(s.Dir, fmt.Sprintf("test-%d", i))
		must(t, os.WriteFile(path, []byte("ours"), 0600))
		id, err := s.TrackFile(ctx, kind, path)
		must(t, err)
		ids = append(ids, id)
		files = append(files, path)
	}
	must(t, os.Remove(files[0]))
	must(t, os.Rename(files[2], files[2]+".old"))
	must(t, os.WriteFile(files[2], []byte("replacement"), 0600))
	report, err := s.Recover(ctx)
	if err == nil || len(report.Failed) != 1 || report.Failed[ids[2]] == "" || !slices.Equal(report.Recovered, []string{ids[1], ids[0]}) {
		t.Fatal(report, err)
	}
	if _, err := os.Stat(files[1]); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missed lock", err)
	}
	if got := string(readFile(t, files[2])); got != "replacement" {
		t.Fatal(got)
	}
	must(t, os.Remove(files[2]))
	must(t, os.Rename(files[2]+".old", files[2]))
	report, err = s.Recover(ctx)
	must(t, err)
	if !slices.Equal(report.Recovered, ids[2:]) {
		t.Fatal(report)
	}
}

func TestUnsafeFileClaims(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	outside := filepath.Join(t.TempDir(), "keep")
	must(t, os.WriteFile(outside, []byte("preserve"), 0600))
	sub := filepath.Join(s.Dir, "sub")
	must(t, os.Mkdir(sub, 0700))
	local := filepath.Join(s.Dir, "regular")
	must(t, os.WriteFile(local, nil, 0600))
	for _, name := range []string{outside, sub, s.Dir, filepath.Join(sub, "nested"), filepath.Join(s.Dir, keyName), filepath.Join(s.Dir, logName), filepath.Join(s.Dir, "missing")} {
		if _, err := s.TrackFile(ctx, "temp", name); err == nil {
			t.Fatal("accepted", name)
		}
	}
	for _, kind := range []string{"unknown", "socket"} {
		if _, err := s.TrackFile(ctx, kind, local); err == nil {
			t.Fatal("accepted file kind", kind)
		}
	}
	link := filepath.Join(s.Dir, "link")
	must(t, os.Link(outside, link))
	if _, err := s.TrackFile(ctx, "lock", link); err == nil {
		t.Fatal("accepted hard link")
	}
	must(t, os.Remove(link))
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(outside, link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink creation unavailable: %v", err)
			}
			t.Fatal(err)
		}
		if _, err := s.TrackFile(ctx, "temp", link); err == nil {
			t.Fatal("accepted symlink")
		}
	})
	if string(readFile(t, outside)) != "preserve" {
		t.Fatal("changed outside file")
	}
}

func TestUnusableStore(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "file")
	must(t, os.WriteFile(path, []byte("preserve"), 0600))
	s := WALStore{Dir: path}
	if err := s.Claim(ctx, claim("x")); err == nil {
		t.Fatal("used a file as store")
	}
	if _, err := s.TrackFile(ctx, "lock", path); err == nil {
		t.Fatal("used invalid store")
	}
	for _, name := range []string{keyName, logName} {
		s.Dir = t.TempDir()
		bad := filepath.Join(s.Dir, name)
		must(t, os.Mkdir(bad, 0700))
		if _, err := s.Pending(ctx); err == nil {
			t.Fatal("accepted non-file", name)
		}
		must(t, os.Remove(bad))
		must(t, os.Link(path, bad))
		if _, err := s.Pending(ctx); err == nil {
			t.Fatal("accepted linked file", name)
		}
	}
	if string(readFile(t, path)) != "preserve" {
		t.Fatal("clobbered protected file")
	}
}
