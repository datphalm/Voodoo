package android

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"voodoo/internal/graph"
)

func TestHierarchy(t *testing.T) {
	d, _ := New(DefaultAddress, serial, pkg, true)
	for _, xml := range []string{
		"", "<node/>", "<hierarchy>", "<hierarchy><other/></hierarchy>", "<hierarchy/> trailing", "<hierarchy/><hierarchy/>",
		"<!DOCTYPE hierarchy><hierarchy/>", "<hierarchy><node package='a' package='b'/></hierarchy>", "<?untrusted?><hierarchy/>",
		"<hierarchy>" + strings.Repeat("<node>", 64), "<hierarchy>" + strings.Repeat(checkbox, 801) + "</hierarchy>",
		strings.Repeat("a", 17<<10), strings.Repeat("b", maxDump+1),
	} {
		if _, err := d.parseUI([]byte(xml)); err == nil {
			t.Fatalf("accepted %.100s", xml)
		}
	}
	for _, bad := range []string{
		strings.Replace(checkbox, `password="false"`, `password="true"`, 1),
		strings.Replace(checkbox, `password="false"`, "", 1),
		strings.Replace(checkbox, pkg, "dev.other", 1),
		strings.Replace(checkbox, "android.widget.CheckBox", "invalid name", 1),
		`<node class="android.view.View" password="true" package="dev.voodoo.demo">` + checkbox + `</node>`,
	} {
		controls, err := d.parseUI([]byte("<hierarchy>" + bad + "</hierarchy>"))
		if err != nil || len(controls) != 0 {
			t.Fatalf("unscoped node: %+v, %v", controls, err)
		}
	}
	for _, unsafe := range []string{
		strings.Replace(checkbox, "[10,20][50,60]", "[10,20][50,99];", 1),
		strings.Replace(checkbox, "[10,20][50,60]", "[10,20][10,60]", 1),
		strings.Replace(checkbox, "android.widget.CheckBox", "android.widget.RadioButton", 1),
		strings.Replace(checkbox, `enabled="true"`, `enabled="false"`, 1),
		strings.Replace(checkbox, pkg+":id/ready", "", 1),
		checkbox + checkbox,
	} {
		controls, err := d.parseUI([]byte("<hierarchy>" + unsafe + "</hierarchy>"))
		if err != nil || len(controls) == 0 {
			t.Fatal(err)
		}
		for _, item := range controls {
			if item.Cells[0].Writable || len(item.Actions) > 0 {
				t.Fatal(item)
			}
		}
	}
	controls, err := d.parseUI([]byte(dump))
	if err != nil || len(controls) != 2 || controls[1].Parent != controls[0].ID || controls[1].x != 30 || controls[1].y != 40 {
		t.Fatal(controls, err)
	}
	data, err := json.Marshal(controls)
	if err != nil || bytes.Contains(data, []byte("private label")) {
		t.Fatal("label exposed")
	}
}

func TestBadReplies(t *testing.T) {
	for _, reply := range []string{"", "O", "NOPE", "FAILzzzz", "FAIL0008private!"} {
		err := request(struct {
			io.Reader
			io.Writer
		}{strings.NewReader(reply), io.Discard}, "host:devices")
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"z009", "0002a", "ffff", "00"} {
		if _, err := readBlock(strings.NewReader(bad)); err == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []string{"abc\n", deviceList + deviceList, "bad serial\tdevice\n"} {
		d, _ := New(mockADB(t, bad, nil), "", "", false)
		if _, err := d.Query(t.Context(), graph.Selector{}); err == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []string{"FAIL0004oops", "OKAY" + strings.Repeat("a", maxDump+1)} {
		d, _ := New(mockADB(t, deviceList, func(string) string { return bad }), serial, pkg, true)
		if _, err := d.Query(t.Context(), graph.Selector{}); err == nil {
			t.Fatal("bad dump accepted")
		}
	}
}

func TestInputFailureAndRetry(t *testing.T) {
	t.Setenv("VOODOO_VDP_OWNED", "")
	ctx := t.Context()
	action := graph.Action{Node: "ui/ready", Name: "toggle"}
	for _, reply := range []string{"OKAY", "OKAYError", "FAIL0000"} {
		addr := mockADB(t, deviceList, func(cmd string) string {
			if cmd == dumpCmd {
				return "OKAY" + dump
			}
			return reply
		})
		d, _ := New(addr, serial, pkg, true)
		if e, err := d.Invoke(ctx, action); err == nil || e.UndoID != "" || len(d.pending) != 0 {
			t.Fatal(e, err)
		}
	}
	var flipped, offline atomic.Bool
	addr := mockADB(t, deviceList, func(cmd string) string {
		if offline.Load() {
			return "FAIL0000"
		}
		if cmd == tapCmd {
			if !flipped.Swap(!flipped.Load()) {
				offline.Store(true)
			}
			return "OKAY"
		}
		if flipped.Load() {
			return "OKAY" + strings.Replace(dump, `checked="false"`, `checked="true"`, 1)
		}
		return "OKAY" + dump
	})
	d, _ := New(addr, serial, pkg, true)
	e, err := d.Invoke(ctx, action)
	if err == nil || e.UndoID == "" || !flipped.Load() {
		t.Fatal(e, err)
	}
	if err := d.Close(); err == nil {
		t.Fatal("offline rollback hidden")
	}
	offline.Store(false)
	if err := d.Close(); err != nil || flipped.Load() {
		t.Fatal(err)
	}
}

func TestOptionalDiscovery(t *testing.T) {
	for _, response := range []string{"FAIL0000", "OKAY", "OKAYn/a", "OKAY11"} {
		d, _ := New(mockADB(t, deviceList, func(cmd string) string {
			if cmd == dumpCmd {
				return "OKAY" + dump
			}
			if cmd == "shell:cat /proc/net/unix" {
				return "FAIL0000"
			}
			return response
		}), serial, pkg, false)
		ns, err := d.Query(t.Context(), graph.Selector{})
		if err != nil || len(ns) != 3 {
			t.Fatal(ns, err)
		}
	}
}

func TestCanceledExchange(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d, _ := New(mockADB(t, deviceList, func(string) string { cancel(); return "FAIL0000" }), serial, pkg, true)
	if _, err := d.Query(ctx, graph.Selector{}); err == nil {
		t.Fatal("canceled request succeeded")
	}
}

func FuzzADB(f *testing.F) {
	for _, seed := range []string{dump, "<hierarchy/>", "<hierarchy>" + checkbox + "</hierarchy>", "FAIL0004oops", "OKAY", "0004test", "ffff"} {
		f.Add([]byte(seed))
	}
	d, _ := New(DefaultAddress, serial, pkg, true)
	f.Fuzz(func(t *testing.T, b []byte) {
		block, err := readBlock(bytes.NewReader(b))
		if err == nil && len(block)+4 > len(b) {
			t.Fatal("truncated block")
		}
		_ = request(struct {
			io.Reader
			io.Writer
		}{bytes.NewReader(b), io.Discard}, "host:devices")
		controls, err := d.parseUI(b)
		if err != nil {
			return
		}
		seen := map[graph.NodeID]bool{"device/" + serial: true}
		for _, e := range controls {
			if seen[e.ID] || !seen[e.Parent] || len(e.Actions) != 0 && (!e.Cells[0].Writable || !strings.HasPrefix(string(e.ID), "ui/")) {
				t.Fatalf("inconsistent graph node %+v", e)
			}
			seen[e.ID] = true
		}
	})
}
