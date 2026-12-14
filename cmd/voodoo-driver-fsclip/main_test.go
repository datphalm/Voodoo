package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"voodoo/internal/drivers/fsclip"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/vdp"
)

func TestMain(m *testing.M) {
	if os.Getenv("VOODOO_FSCLIP_CHILD") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestKilledDriver(t *testing.T) {
	t.Setenv("VOODOO_FSCLIP_CHILD", "1")
	data := t.TempDir()
	for _, k := range []string{"LOCALAPPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(k, data)
	}
	path := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	h, err := vdp.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	pipe := vdp.PipePrefix + h.Session
	cmd := exec.CommandContext(ctx, os.Args[0], "--path", path, "--pipe", pipe, "--write")
	cmd.Env = append(cmd.Environ(), "VOODOO_VDP_SESSION="+h.Session, "VOODOO_VDP_TOKEN="+h.Token, "VOODOO_VDP_OWNED=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	c, err := vdp.DialPipe(ctx, pipe, h)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ref := graph.CellRef{Node: "file/note.txt", Name: "text"}
	if _, err := c.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage(`"changed"`)}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("unexpectedly graceful exit")
	}
	select {
	case <-c.Done():
	case <-ctx.Done():
		t.Fatal("client never saw driver exit")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "changed" {
		t.Fatal("write not persisted", err)
	}
	wal := journal.Default()
	wal.Restore = func(ctx context.Context, c journal.ResourceClaim) error { return fsclip.Recover(ctx, c.Receipt) }
	if report, err := wal.Recover(ctx); err != nil || len(report.Recovered) != 1 {
		t.Fatal(report, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "original" {
		t.Fatal("recovery did not persist", err)
	}
	if report, err := wal.Recover(ctx); err != nil || len(report.Recovered) != 0 {
		t.Fatal(report, err)
	}
}

func TestVDP(t *testing.T) {
	t.Setenv("VOODOO_FSCLIP_CHILD", "1")
	for _, transport := range []string{"stdio", "pipe"} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			path := filepath.Join(t.TempDir(), "note.txt")
			if err := os.WriteFile(path, []byte("base"), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"--path", path, "--write"}
			var c *vdp.Client
			var err error
			if transport == "stdio" {
				c, err = vdp.Start(ctx, os.Args[0], args...)
			} else {
				h, e := vdp.NewSession()
				if e != nil {
					t.Fatal(e)
				}
				name := vdp.PipePrefix + h.Session
				cmd := exec.CommandContext(ctx, os.Args[0], append(args, "--pipe", name)...)
				cmd.Env = append(cmd.Environ(), "VOODOO_VDP_SESSION="+h.Session, "VOODOO_VDP_TOKEN="+h.Token)
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				if e = cmd.Start(); e != nil {
					t.Fatal(e)
				}
				defer func() {
					if err := cmd.Wait(); err != nil {
						t.Errorf("child: %v %s", err, stderr.String())
					}
				}()
				c, err = vdp.DialPipe(ctx, name, h)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if h := c.Welcome(); h.Driver != "fsclip" || h.Version != 1 || len(h.Capabilities) != 6 || h.Capabilities[3].Name != vdp.MethodUnsubscribe {
				t.Fatal(h)
			}
			bus := make(chan graph.Event, 16)
			r := graph.NewRegistry(func(e graph.Event) {
				if e.Cell == "text" {
					bus <- e
				}
			})
			defer r.Close()
			if err := r.Register(c); err != nil {
				t.Fatal(err)
			}
			nodes, err := r.Query(ctx, graph.Selector{CSS: "file[provider=fsclip]"})
			if err != nil || len(nodes) != 1 || nodes[0].ID != "fsclip/file/note.txt" {
				t.Fatal(nodes, err)
			}
			ref := graph.CellRef{Node: nodes[0].ID, Name: "text"}
			cell, err := r.Read(ctx, ref)
			if err != nil || !cell.Writable || string(cell.Value) != `"base"` {
				t.Fatal(cell, err)
			}
			fx, err := r.Write(ctx, graph.Write{Cell: ref, Expected: &cell.Revision, Value: json.RawMessage(`"live"`)})
			if err != nil || fx.UndoID == "" {
				t.Fatal(fx, err)
			}
			select {
			case ev := <-bus:
				if ev.Node != ref.Node || string(ev.Data) != `"live"` || ev.Topic != "state.changed" {
					t.Fatal(ev)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if err := r.Rollback(ctx, fx.UndoID); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Invoke(ctx, graph.Action{Node: ref.Node, Name: "other"}); !errors.Is(err, graph.ErrUnsupported) {
				t.Fatal(err)
			}
			if _, err := r.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage(`"pending"`)}); err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != "base" {
				t.Fatalf("close: %q %v", b, err)
			}
		})
	}
}

func TestDriverShutdownRestoresWrites(t *testing.T) {
	modes := []string{"eof", "truncated", "broken-output"}
	if runtime.GOOS != "windows" {
		modes = append(modes, "interrupt", "terminate")
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "note.txt")
			if err := os.WriteFile(path, []byte("base"), 0600); err != nil {
				t.Fatal(err)
			}
			h, err := vdp.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "--path", path, "--write")
			cmd.Env = append(cmd.Environ(), "VOODOO_FSCLIP_CHILD=1", "VOODOO_VDP_OWNED=", "VOODOO_VDP_SESSION="+h.Session, "VOODOO_VDP_TOKEN="+h.Token)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					cancel()
					_ = cmd.Wait()
				}
			}()
			request := func(id, method string, args any) {
				t.Helper()
				params, err := json.Marshal(args)
				if err != nil {
					t.Fatal(err)
				}
				if err := vdp.WriteFrame(in, vdp.Frame{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: params}); err != nil {
					t.Fatal(err)
				}
				resp, err := vdp.ReadFrame(out)
				if err != nil || resp.Error != nil || string(resp.ID) != id {
					t.Fatal(resp.Error, err)
				}
			}
			request("1", vdp.MethodHello, h)
			request("2", vdp.MethodWrite, graph.Write{Cell: graph.CellRef{Node: "file/note.txt", Name: "text"}, Value: json.RawMessage(`"changed"`)})
			if b, err := os.ReadFile(path); err != nil || string(b) != "changed" {
				t.Fatal(string(b), err)
			}
			switch mode {
			case "eof":
				err = in.Close()
			case "truncated":
				if _, err = in.Write([]byte{5, 0, 0, 0}); err == nil {
					err = in.Close()
				}
			case "broken-output":
				if err = out.Close(); err == nil {
					err = vdp.WriteFrame(in, vdp.Frame{JSONRPC: "2.0", ID: json.RawMessage("3"), Method: vdp.MethodQuery})
				}
			case "interrupt":
				err = cmd.Process.Signal(os.Interrupt)
			case "terminate":
				err = cmd.Process.Signal(syscall.SIGTERM)
			}
			if err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			wantFailure := mode == "truncated" || mode == "broken-output"
			if ctx.Err() != nil || (err != nil) != wantFailure || bytes.Contains(stderr.Bytes(), []byte(h.Token)) {
				t.Fatalf("shutdown: %v, context: %v, stderr: %s", err, ctx.Err(), stderr.String())
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != "base" {
				t.Fatal("rollback", string(b), err)
			}
		})
	}
}
