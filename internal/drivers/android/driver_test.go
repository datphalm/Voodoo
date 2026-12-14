package android

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/vdp"
)

const (
	serial     = "emulator-5554"
	pkg        = "dev.voodoo.demo"
	deviceList = serial + "\tdevice\nother\tunauthorized\n"
	checkbox   = `<node package="dev.voodoo.demo" class="android.widget.CheckBox" text="private label" resource-id="dev.voodoo.demo:id/ready" password="false" enabled="true" clickable="true" checkable="true" checked="false" bounds="[10,20][50,60]"/>`
	dump       = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><hierarchy rotation="0"><node class="android.widget.FrameLayout" package="dev.voodoo.demo" password="false">` + checkbox + `</node></hierarchy>UI hierchary dumped to: /dev/tty`
	dumpCmd    = "shell:uiautomator dump /dev/tty"
	tapCmd     = "shell:input tap 30 40"
)

func mockADB(t *testing.T, devices string, reply func(string) string) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(3 * time.Second))
				msg, err := readBlock(conn)
				if err != nil {
					return
				}
				switch string(msg) {
				case "host:devices":
					fmt.Fprintf(conn, "OKAY%04x%s", len(devices), devices)
				case "host:transport:" + serial:
					io.WriteString(conn, "OKAY")
					request, err := readBlock(conn)
					if err == nil {
						io.WriteString(conn, reply(string(request)))
					}
				default:
					t.Errorf("unexpected ADB request %q", msg)
				}
			}()
		}
	}()
	t.Cleanup(func() { l.Close(); <-done })
	return l.Addr().String()
}

func testDevice(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	taps := new(atomic.Int32)
	addr := mockADB(t, deviceList, func(cmd string) string {
		switch cmd {
		case dumpCmd:
			if taps.Load()%2 == 1 {
				return "OKAY" + strings.Replace(dump, `checked="false"`, `checked="true"`, 1)
			}
			return "OKAY" + dump
		case "shell:pidof " + pkg:
			return "OKAY42\r\n"
		case "shell:cat /proc/net/unix":
			return "OKAYNum ... Path\n0: 2 0 100 1 01 123 @webview_devtools_remote_42\n0: 2 0 100 1 01 123 @webview_devtools_remote_85\n"
		case tapCmd:
			taps.Add(1)
			return "OKAY"
		default:
			t.Errorf("unexpected ADB service %q", cmd)
			return "FAIL0000"
		}
	})
	return addr, taps
}

func TestBinaryVDP(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "voodoo-driver-android.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "../../../cmd/voodoo-driver-android").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	for _, transport := range []string{"stdio", "pipe", "kill"} {
		t.Run(transport, func(t *testing.T) {
			wal := privateJournal(t)
			if transport == "stdio" {
				t.Setenv("VOODOO_VDP_OWNED", "")
			}
			var child *exec.Cmd
			var killed bool
			addr, taps := testDevice(t)
			args := []string{"--adb", addr, "--serial", serial, "--package", pkg, "--allow-input"}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var c *vdp.Client
			var err error
			if transport == "stdio" {
				c, err = vdp.Start(ctx, exe, args...)
			} else {
				h, authErr := vdp.NewSession()
				if authErr != nil {
					t.Fatal(authErr)
				}
				name := vdp.PipePrefix + h.Session
				child = exec.CommandContext(ctx, exe, append(args, "--pipe", name)...)
				child.Env = append(child.Environ(), "VOODOO_VDP_SESSION="+h.Session, "VOODOO_VDP_TOKEN="+h.Token)
				var stderr bytes.Buffer
				child.Stderr = &stderr
				if err := child.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := child.Wait(); (err != nil) != killed {
						t.Errorf("pipe driver exit: %v %s", err, stderr.String())
					}
				}()
				c, err = vdp.DialPipe(ctx, name, h)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if w := c.Welcome(); w.Driver != "android" || len(w.Capabilities) != 5 || w.Version != 1 {
				t.Fatal(w)
			}
			g := graph.NewRegistry(nil)
			defer g.Close()
			if err := g.Register(c); err != nil {
				t.Fatal(err)
			}
			controls, err := g.Query(ctx, graph.Selector{CSS: "device > framelayout > checkbox#ready, device > webview"})
			if err != nil || len(controls) != 2 || string(controls[1].Attributes["socket"]) != `"localabstract:webview_devtools_remote_42"` {
				t.Fatalf("nodes: %+v, %v", controls, err)
			}
			ref := graph.CellRef{Node: "android/ui/ready", Name: "checked"}
			cell, err := g.Read(ctx, ref)
			if err != nil || !cell.Writable || string(cell.Value) != "false" {
				t.Fatal(cell, err)
			}
			effect, err := g.Invoke(ctx, graph.Action{Node: ref.Node, Name: "toggle"})
			if err != nil || string(effect.Value) != "true" || effect.UndoID != "android/1" || taps.Load() != 1 {
				t.Fatal(effect, err)
			}
			if err := g.Rollback(ctx, effect.UndoID); err != nil || taps.Load() != 2 {
				t.Fatal("rollback", err, taps.Load())
			}
			if _, err := g.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage("true")}); err != nil {
				t.Fatal(err)
			}
			claims, err := wal.Pending(ctx)
			if err != nil || (transport == "stdio") != (len(claims) == 0) {
				t.Fatalf("pending %v %v", claims, err)
			}
			if transport == "kill" {
				if err := child.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				killed = true
				select {
				case <-c.Done():
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				wal.Restore = func(ctx context.Context, c journal.ResourceClaim) error {
					if c.Kind != "android" {
						t.Fatalf("unexpected claim %q", c.Kind)
					}
					return Recover(ctx, c.Receipt)
				}
				if result, err := wal.Recover(ctx); err != nil || len(result.Recovered) != 1 {
					t.Fatal(result, err)
				}
				if result, err := wal.Recover(ctx); err != nil || len(result.Recovered) != 0 {
					t.Fatal(result, err)
				}
			}
			if err := g.Close(); err != nil || taps.Load() != 4 {
				t.Fatal("close rollback", err, taps.Load())
			}
			if pending, err := wal.Pending(ctx); err != nil || len(pending) != 0 {
				t.Fatal(pending, err)
			}
		})
	}
}

func TestReadOnlyAndScope(t *testing.T) {
	addr, taps := testDevice(t)
	ctx := t.Context()
	for _, bad := range [][3]string{
		{"127.0.0.1:0", serial, pkg}, {"localhost:5037", serial, pkg}, {"192.0.2.1:1234", serial, pkg},
		{addr, serial, ""}, {addr, "", pkg}, {addr, "", ""}, {addr, "bad\nserial", pkg}, {addr, serial, "dev.bad;id"},
	} {
		if _, err := New(bad[0], bad[1], bad[2], true); err == nil {
			t.Fatal(bad)
		}
	}
	listed, _ := New(addr, "", "", false)
	if nodes, err := listed.Query(ctx, graph.Selector{}); err != nil || len(nodes) != 2 {
		t.Fatal(nodes, err)
	}
	if _, err := listed.exchange(ctx, dumpCmd); err == nil {
		t.Fatal("no device selected")
	}
	if _, err := listed.Read(ctx, graph.CellRef{Name: "checked"}); err == nil {
		t.Fatal("unscoped read")
	}
	for _, s := range []string{"other", "missing"} {
		d, _ := New(addr, s, pkg, true)
		if _, err := d.Query(ctx, graph.Selector{}); err == nil {
			t.Fatal(s)
		}
	}
	d, _ := New(addr, serial, pkg, false)
	if d.ID() != "android" || d.Kind() != graph.VDP {
		t.Fatal("provider identity")
	}
	ns, err := d.Query(ctx, graph.Selector{CSS: "checkbox#ready"})
	if err != nil || len(ns) != 1 || ns[0].Cells[0].Writable || len(ns[0].Actions) != 0 {
		t.Fatal(ns, err)
	}
	if _, err := d.Invoke(ctx, graph.Action{Node: ns[0].ID, Name: "toggle"}); !errors.Is(err, graph.ErrUnsupported) || taps.Load() != 0 {
		t.Fatal(err)
	}
	if _, err := d.Subscribe(ctx, graph.Subscription{}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := d.Query(ctx, graph.Selector{CSS: "["}); err == nil {
		t.Fatal("invalid filter accepted")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := d.Query(canceled, graph.Selector{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestControls(t *testing.T) {
	t.Setenv("VOODOO_VDP_OWNED", "")
	addr, taps := testDevice(t)
	d, _ := New(addr, serial, pkg, true)
	ctx := t.Context()
	ref := graph.CellRef{Node: "ui/ready", Name: "checked"}
	initial, err := d.Read(ctx, ref)
	if err != nil || !initial.Writable {
		t.Fatal(initial, err)
	}
	if _, err := d.Read(ctx, graph.CellRef{Name: "text"}); err == nil {
		t.Fatal("raw text")
	}
	if _, err := d.Read(ctx, graph.CellRef{Node: "unknown", Name: "checked"}); err == nil {
		t.Fatal("unknown control")
	}
	for _, a := range []graph.Action{{Node: ref.Node, Name: "shell"}, {Node: ref.Node, Name: "toggle", Args: json.RawMessage(`{"x":3}`)}} {
		if _, err := d.Invoke(ctx, a); err == nil {
			t.Fatal(a)
		}
	}
	if _, err := d.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage("null")}); err == nil {
		t.Fatal("invalid value")
	}
	if e, err := d.Write(ctx, graph.Write{Cell: ref, Value: initial.Value}); err != nil || e.UndoID != "" || taps.Load() != 0 {
		t.Fatal(e, err)
	}
	w := graph.Write{Cell: ref, Value: json.RawMessage("true"), Expected: &initial.Revision}
	effect, err := d.Write(ctx, w)
	if err != nil || effect.UndoID == "" || taps.Load() != 1 {
		t.Fatal(effect, err)
	}
	if _, err := d.Write(ctx, w); err == nil {
		t.Fatal("stale revision")
	}
	toggle, err := d.Invoke(ctx, graph.Action{Node: ref.Node, Name: "toggle", Args: json.RawMessage("{}")})
	if err != nil || taps.Load() != 2 {
		t.Fatal(err)
	}
	if _, err := d.Write(ctx, w); err == nil || taps.Load() != 2 {
		t.Fatal("stale revision after two toggles", err)
	}
	if err := d.Rollback(ctx, effect.UndoID); err == nil {
		t.Fatal("out of order")
	}
	if err := d.Rollback(ctx, toggle.UndoID); err != nil || taps.Load() != 3 {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil || taps.Load() != 4 {
		t.Fatal(err)
	}
	if _, err := d.Read(ctx, ref); !errors.Is(err, graph.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := d.Query(ctx, graph.Selector{}); !errors.Is(err, graph.ErrClosed) {
		t.Fatal(err)
	}
}
