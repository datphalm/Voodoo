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
	stale := next
	stale.KeeperClaim = "superseded"
	if err := stale.RegisterKeeper(); !os.IsExist(err) {
		t.Fatal("reused control token replaced the current claim", err)
	}
	stale.ClearKeeper()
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

func TestPatchAndModRecordOwnership(t *testing.T) {
	for _, key := range []string{"LOCALAPPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(key, t.TempDir())
	}
	for _, app := range []string{"one", "two"} {
		if err := SavePatch(PatchRecord{AppID: app}); err != nil {
			t.Fatal(err)
		}
	}
	if p := LoadPatches(); len(p) != 2 || p["one"].PatchedAt.IsZero() {
		t.Fatal(p)
	}
	for range 2 {
		if err := DeletePatch("one"); err != nil {
			t.Fatal(err)
		}
	}
	if got := LoadPatches(); len(got) != 1 || got["two"].AppID != "two" {
		t.Fatal(got)
	}
	for _, id := range []string{"a", "b", "a"} {
		if err := SaveAppliedMod(AppliedMod{AppID: "one", ModID: id, Mode: ModeCDP, Isolated: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveAppliedMod(AppliedMod{AppID: "one", Mode: ModeAsar, ModID: "native", Isolated: true}); err != nil {
		t.Fatal(err)
	}
	if got := LoadAppliedMods(); len(got) != 3 || got["one"].Isolated || got["one"].ModID != "native" {
		t.Fatal(got)
	}
	if err := DeleteModRecord("one", true, "a"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteAppliedMod("one", true); err != nil {
		t.Fatal(err)
	}
	if got := LoadAppliedMods(); len(got) != 1 || got["one"].ModID != "native" {
		t.Fatal(got)
	}
	if err := (Session{AppID: "missing"}).RegisterKeeper(); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(DataDir(), nil, 0600); err == nil {
		t.Fatal("replaced directory")
	}
	if names, _ := filepath.Glob(filepath.Join(filepath.Dir(DataDir()), ".voodoo-*.tmp")); len(names) != 0 {
		t.Fatal("staging file survived failed rename")
	}
}

func TestFuseAndProfileSelection(t *testing.T) {
	for i, label := range []string{"unknown", "disabled", "enabled", "removed", "inherit", "unknown"} {
		b, err := FuseState(i).MarshalJSON()
		if err != nil || string(b) != strconv.Quote(label) {
			t.Fatal(i, string(b), err)
		}
	}
	for _, tc := range []struct {
		app  App
		want bool
	}{
		{App{Kind: KindChromium}, true}, {App{Kind: KindChromium, ActivePort: 9222}, false},
		{App{Kind: KindElectron, ExePath: "Obsidian.exe"}, true}, {App{Kind: KindElectron, ID: "discord"}, true},
		{App{Kind: KindElectron, ID: "other"}, false}, {App{}, false},
	} {
		if tc.app.RequiresIsolation() != tc.want {
			t.Fatal(tc)
		}
	}
}
