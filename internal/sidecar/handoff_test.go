package sidecar

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"voodoo/internal/target"
)

// Model the interval between removeInfoIfMatches and WAL release in
// ServeForeground. No scheduler sleeps or real service are needed.
func TestStopWaitsForLifecycleHandoff(t *testing.T) {
	isolateStateDir(t)
	dir := target.DataDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	owner, err := claim(filepath.Join(dir, ".sidecar.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		stop := func(ctx context.Context) {
			_, err := Stop(ctx)
			done <- err
		}
		go stop(ctx)
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Stop completed before lifecycle release: %v", err)
		default:
		}
		if lock, err := LockStopped(); err == nil {
			lock.Close()
			t.Fatal("concurrent recovery acquired the owner's lock")
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("Stop cancellation: %v", err)
		}
		// Model a caller that already observed a session and sent /api/stop.
		go func() {
			st, err := waitStopped(t.Context(), dir, Info{PID: 42})
			if err == nil && (st.Running || st.PID != 42) {
				err = errors.New("lost prior Sidecar identity")
			}
			done <- err
		}()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("acknowledged stop returned before release: %v", err)
		default:
		}
		if err := owner.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("Stop did not notice release")
		}
		lock, err := LockStopped()
		if err != nil {
			t.Fatalf("immediate recovery failed: %v", err)
		}
		defer lock.Close()
		if second, err := LockStopped(); err == nil {
			second.Close()
			t.Fatal("second recovery acquired the first recovery's lock")
		}
	})
}
