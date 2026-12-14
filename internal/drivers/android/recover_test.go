package android

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
)

func privateJournal(t *testing.T) journal.WALStore {
	root := t.TempDir()
	for _, name := range []string{"LOCALAPPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, root)
	}
	t.Setenv("VOODOO_VDP_OWNED", "1")
	wal := journal.Default()
	if rel, err := filepath.Rel(root, wal.Dir); err != nil || !filepath.IsLocal(rel) {
		t.Fatal("test journal outside private root")
	}
	return wal
}

func TestRecoverChecksIdentity(t *testing.T) {
	ctx := t.Context()
	wal := privateJournal(t)
	var taps, mode atomic.Int32
	addr := mockADB(t, deviceList, func(cmd string) string {
		switch cmd {
		case dumpCmd:
			doc := dump
			switch mode.Load() {
			case 1:
				doc = strings.Replace(dump, checkbox, checkbox+checkbox, 1)
			case 2:
				doc = strings.Replace(dump, "android.widget.CheckBox", "android.widget.Switch", 1)
			case 3:
				doc = strings.Replace(dump, "android.widget.FrameLayout", `android.widget.FrameLayout" resource-id="dev.voodoo.demo:id/other`, 1)
			case 4:
				doc = strings.Replace(dump, `password="false"`, `password="true"`, 1)
			}
			if taps.Load()%2 != 0 {
				doc = strings.ReplaceAll(doc, `checked="false"`, `checked="true"`)
			}
			return "OKAY" + doc
		case tapCmd:
			taps.Add(1)
			return "OKAY"
		}
		return "FAIL0000"
	})
	d, _ := New(addr, serial, pkg, true)
	action := graph.Action{Node: "ui/ready", Name: "toggle"}
	for range 3 {
		if _, err := d.Invoke(ctx, action); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := wal.Pending(ctx)
	if err != nil || len(pending) != 1 || pending[0].Kind != "android" {
		t.Fatal(pending, err)
	}
	data := pending[0].Receipt
	if bytes.Contains(data, []byte("private label")) {
		t.Fatal("raw label in journal")
	}
	for _, bad := range []string{
		"null", string(data) + "{}", strings.Repeat(" ", 2049), `{"extra":0}`,
		strings.Replace(string(data), addr, "invalid", 1),
		strings.Replace(string(data), pkg, ";echo", 1),
		strings.Replace(string(data), serial, "other", 1),
		strings.Replace(string(data), "ui/ready", "ordinal/0", 1),
		strings.Replace(string(data), `"before":false`, `"before":true`, 1),
		strings.Replace(string(data), `"expected":true`, `"expected":null`, 1),
	} {
		if err := Recover(ctx, []byte(bad)); err == nil || taps.Load() != 3 {
			t.Fatalf("accepted %s", bad)
		}
	}
	for i := int32(1); i <= 4; i++ {
		mode.Store(i)
		if err := Recover(ctx, data); err == nil || taps.Load() != 3 {
			t.Fatalf("retargeted mode %d", i)
		}
	}
	mode.Store(0)
	for range 2 {
		if err := Recover(ctx, data); err != nil || taps.Load() != 4 {
			t.Fatal(err, taps.Load())
		}
	}
}

func TestNoInputWithoutDurability(t *testing.T) {
	wal := privateJournal(t)
	if err := os.MkdirAll(filepath.Dir(wal.Dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wal.Dir, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	addr, taps := testDevice(t)
	d, _ := New(addr, serial, pkg, true)
	if _, err := d.Invoke(t.Context(), graph.Action{Node: "ui/ready", Name: "toggle"}); err == nil || taps.Load() != 0 {
		t.Fatal(err)
	}
}
