package journal

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Exercise each possible cut of one frame. A complete authenticated record
// does not need its final newline. No shorter prefix may grant ownership.
func TestEveryTornFrameBoundary(t *testing.T) {
	ctx := t.Context()
	l, err := (WALStore{Dir: t.TempDir()}).open(ctx)
	must(t, err)
	defer l.close()
	encode := func(e WALEntry) []byte {
		t.Helper()
		line, err := l.encode(e)
		must(t, err)
		return line
	}
	first := encode(WALEntry{Kind: Claim, Resource: claim("first")})
	last := encode(WALEntry{Kind: Claim, Resource: claim("last")})
	for _, kind := range []WALRecordKind{Claim, Release} {
		c := claim("middle")
		if kind == Release {
			c = ResourceClaim{ID: "first"}
		}
		line := encode(WALEntry{Kind: kind, Resource: c})
		for i := 1; i < len(line); i++ {
			data := bytes.Join([][]byte{first, line[:i], []byte{'\n'}, last}, nil)
			entries, corrupt, err := l.read(ctx, bytes.NewReader(data))
			must(t, err)
			var got []string
			for _, e := range entries {
				got = append(got, e.Resource.ID)
			}
			want, bad := []string{"first", "last"}, 1
			if i == len(line)-1 {
				bad = 0
				want = []string{"last"}
				if kind == Claim {
					want = []string{"first", "middle", "last"}
				}
			}
			if corrupt != bad || !slices.Equal(got, want) {
				t.Fatalf("%s cut %d: pending %q, corrupt %d", kind, i, got, corrupt)
			}
		}
	}
}

func TestBitFlipNeverAuthorizesCleanup(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir(), Restore: func(context.Context, ResourceClaim) error {
		t.Fatal("unverified record reached restore")
		return nil
	}}
	must(t, s.Claim(ctx, claim("owned")))
	path := filepath.Join(s.Dir, logName)
	var f frame
	must(t, json.Unmarshal(readFile(t, path), &f))
	f.Entry[bytes.Index(f.Entry, []byte("before"))] ^= 1
	write := func() []byte {
		t.Helper()
		data, err := json.Marshal(f)
		must(t, err)
		must(t, os.WriteFile(path, data, 0600))
		return data
	}
	write()
	if err := s.Verify(ctx); err == nil {
		t.Fatal("missed damaged payload")
	}
	report, err := s.Recover(ctx)
	must(t, err)
	if report.Corrupt != 1 || len(report.Recovered) != 0 {
		t.Fatal(report)
	}
	f.CRC = crc32.ChecksumIEEE(f.Entry)
	evidence := write()
	if err := s.Verify(ctx); err == nil {
		t.Fatal("trusted CRC without HMAC")
	}
	if _, err := s.Recover(ctx); err == nil || !bytes.Equal(evidence, readFile(t, path)) {
		t.Fatal("unauthenticated WAL accepted or rewritten")
	}
}

func TestKeeperStoppedBeforePageRollback(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	keeper := child(t, s, "wait")
	in, err := keeper.StdinPipe()
	must(t, err)
	defer in.Close()
	out, err := keeper.StdoutPipe()
	must(t, err)
	must(t, keeper.Start())
	defer func() {
		if keeper.ProcessState == nil {
			_ = keeper.Process.Kill()
			_ = keeper.Wait()
		}
	}()
	if ready, err := bufio.NewReader(out).ReadString('\n'); err != nil || strings.TrimSpace(ready) != "ready" {
		t.Fatal(ready, err)
	}
	id, err := s.TrackProcess(ctx, "keeper", keeper.Process)
	must(t, err)
	must(t, s.Claim(ctx, ResourceClaim{ID: "page", Kind: "mods"}))
	s.Restore = func(context.Context, ResourceClaim) error {
		if _, err := processIdentity(keeper.Process, false); !gone(err) {
			t.Fatalf("keeper can still modify the page during recovery: %v", err)
		}
		return nil
	}
	report, err := s.Recover(ctx)
	must(t, err)
	if !slices.Equal(report.Recovered, []string{"page", id}) || keeper.Wait() == nil {
		t.Fatal(report)
	}
}

func TestInterruptedRecovery(t *testing.T) {
	const env = "VOODOO_TEST_RECOVERY_CHILD"
	if dir := os.Getenv(env); dir != "" {
		s := WALStore{Dir: dir}
		s.Restore = func(_ context.Context, c ResourceClaim) error {
			if c.ID == "middle" {
				// The newest release was synced. Pause in an idempotent restore,
				// after its effect but before its own release reaches the WAL.
				must(t, os.Remove(filepath.Join(dir, "effect")))
				fmt.Println("restoring")
				var b [1]byte
				_, _ = os.Stdin.Read(b[:])
				return errors.New("interruption expected")
			}
			return nil
		}
		_, err := s.Recover(t.Context())
		t.Fatal("helper survived", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	s := WALStore{Dir: t.TempDir()}
	effect := filepath.Join(s.Dir, "effect")
	must(t, os.WriteFile(effect, []byte("changed"), 0600))
	for _, id := range []string{"oldest", "middle", "newest"} {
		must(t, s.Claim(ctx, claim(id)))
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInterruptedRecovery$")
	cmd.Env = append(os.Environ(), env+"="+s.Dir)
	in, err := cmd.StdinPipe()
	must(t, err)
	defer in.Close()
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	ready, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || strings.TrimSpace(ready) != "restoring" {
		t.Fatal(ready, err)
	}
	locked, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	err = s.Verify(locked)
	stop()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("process lock ignored: %v", err)
	}
	must(t, cmd.Process.Kill())
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected abrupt helper exit")
	}
	must(t, s.Verify(ctx))
	var order []string
	s.Restore = func(_ context.Context, c ResourceClaim) error {
		order = append(order, c.ID)
		if c.ID == "middle" {
			if err := os.Remove(effect); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("expected already reversed effect", err)
			}
		}
		return nil
	}
	report, err := s.Recover(ctx)
	must(t, err)
	if !slices.Equal(order, []string{"middle", "oldest"}) || !slices.Equal(report.Recovered, order) {
		t.Fatal(order, report)
	}
	report, err = s.Recover(ctx)
	must(t, err)
	if len(order) != 2 || len(report.Recovered) != 0 {
		t.Fatal("recovered a committed release twice", order, report)
	}
}
