//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
)

func TestMain(m *testing.M) {
	if os.Getenv("VOODOO_TEST_SYSMON") == "driver" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestVDP(t *testing.T) {
	t.Setenv("VOODOO_TEST_SYSMON", "driver")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"stdio", "pipe", "bad-auth"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var client *vdp.Client
			var err error
			args := []string{"--pid", strconv.Itoa(os.Getpid()), "--interval", "100ms"}
			if mode == "stdio" {
				client, err = vdp.Start(ctx, exe, args...)
			} else {
				h, e := vdp.NewSession()
				if e != nil {
					t.Fatal(e)
				}
				pipe := vdp.PipePrefix + h.Session
				cmd := exec.CommandContext(ctx, exe, append(args, "--pipe", pipe)...)
				cmd.Env = append(cmd.Environ(), "VOODOO_VDP_TOKEN="+h.Token, "VOODOO_VDP_SESSION="+h.Session)
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				secret := h.Token
				defer func() {
					exit := cmd.Wait()
					if mode == "bad-auth" {
						if exit == nil || !strings.Contains(stderr.String(), "unauthorized") || strings.Contains(stderr.String(), secret) {
							t.Errorf("unexpected auth failure %v: %s", exit, stderr.String())
						}
					} else if exit != nil {
						t.Errorf("driver exit %v: %s", exit, stderr.String())
					}
				}()
				if mode == "bad-auth" {
					h.Token = strings.Repeat("0", len(h.Token))
				}
				client, err = vdp.DialPipe(ctx, pipe, h)
				if mode == "bad-auth" {
					var auth *vdp.RPCError
					if client != nil || !errors.As(err, &auth) || auth.Code != -32001 {
						t.Fatal("authentication accepted", err)
					}
					return
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := client.Close(); err != nil {
					t.Error(err)
				}
			}()
			w := client.Welcome()
			if w.Version != 1 || w.Driver != "sysmon" || len(w.Capabilities) != 4 || w.Capabilities[3].Name != vdp.MethodUnsubscribe {
				t.Fatal(w)
			}
			reg := graph.NewRegistry(nil)
			if err := reg.Register(client); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := reg.Close(); err != nil {
					t.Error(err)
				}
			}()
			nodes, err := reg.Query(ctx, graph.Selector{Provider: "sysmon", CSS: "process > tcp"})
			if err != nil || len(nodes) != 1 || nodes[0].ID != "sysmon/tcp" {
				t.Fatal(nodes, err)
			}
			stream, err := reg.Subscribe(ctx, graph.Subscription{Topics: []string{"bus.sysmon.connections"}})
			if err != nil {
				t.Fatal(err)
			}
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			local, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer local.Close()
			peer, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			select {
			case e := <-stream:
				if e.Node != "sysmon/tcp" || e.Topic != "bus.sysmon.connections" || string(e.Data) != "2" {
					t.Fatal(e)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("missing TCP alert")
			}
			ref := graph.CellRef{Node: "sysmon/process", Name: "pid"}
			cell, err := reg.Read(ctx, ref)
			if err != nil || string(cell.Value) != strconv.Itoa(os.Getpid()) || cell.Writable {
				t.Fatal(cell, err)
			}
			if _, err = reg.Write(ctx, graph.Write{Cell: ref, Value: []byte("0")}); !errors.Is(err, graph.ErrUnsupported) {
				t.Fatal(err)
			}
			if _, err = client.Invoke(ctx, graph.Action{Node: "process", Name: "mutate"}); !errors.Is(err, graph.ErrUnsupported) {
				t.Fatal(err)
			}
		})
	}
}
