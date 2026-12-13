package target

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

func TestConcurrentSessions(t *testing.T) {
	for _, name := range []string{"LOCALAPPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	const writers = 24
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			id := strconv.Itoa(i)
			if err := SaveSession(Session{AppID: id, PID: i + 1}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := len(LoadSessions()); n != writers {
		t.Fatalf("saved %d of %d sessions", n, writers)
	}
	k := Session{AppID: "1", KeeperPID: 29, KeeperToken: "old", TabID: "first"}
	if err := k.RegisterKeeper(); err != nil {
		t.Fatal(err)
	}
	next := k
	next.KeeperToken, next.TabID = "new", "second"
	if err := next.RegisterKeeper(); !os.IsExist(err) {
		t.Fatalf("replaced an active keeper: %v", err)
	}
	k.ClearKeeper()
	if err := next.RegisterKeeper(); err != nil {
		t.Fatal(err)
	}
	k.ClearKeeper()
	if got := LoadSessions()[k.AppID]; got.TabID != next.TabID || got.KeeperToken != next.KeeperToken {
		t.Fatal("stale shutdown cleared the replacement keeper")
	}
	path := filepath.Join(DataDir(), "sessions.json")
	for _, data := range []string{"null", "{broken"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SaveSession(Session{AppID: "new"}); err == nil {
			t.Fatalf("overwrote corrupt records: %s", data)
		}
	}
}
