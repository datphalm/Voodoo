package main

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
)

func TestMain(m *testing.M) {
	if os.Getenv("VOODOO_TEST_ANDROID") == "driver" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestDiscoveryWithoutADB(t *testing.T) {
	t.Setenv("VOODOO_TEST_ANDROID", "driver")
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	c, err := vdp.Start(t.Context(), os.Args[0], "--adb", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	w := c.Welcome()
	if w.Driver != "android" || len(w.Capabilities) != 1 || w.Capabilities[0].Name != vdp.MethodQuery {
		t.Fatal(w)
	}
	var rpc *vdp.RPCError
	if _, err := c.Query(t.Context(), graph.Selector{}); !errors.As(err, &rpc) || rpc.Code != -32000 || !strings.Contains(rpc.Message, "adb start-server") {
		t.Fatal(err)
	}
	if _, err := c.Subscribe(t.Context(), graph.Subscription{}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDriverArguments(t *testing.T) {
	h, err := vdp.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOODOO_TEST_ANDROID", "driver")
	t.Setenv("VOODOO_VDP_SESSION", h.Session)
	t.Setenv("VOODOO_VDP_TOKEN", h.Token)
	for _, args := range [][]string{{"--allow-input"}, {"--serial", "demo"}, {"--package", "dev.example"}, {"--adb", "192.0.2.1:5037"}, {"unexpected"}} {
		if out, err := exec.CommandContext(t.Context(), os.Args[0], args...).CombinedOutput(); err == nil || strings.Contains(string(out), h.Token) {
			t.Fatalf("bad arguments %q", args)
		}
	}
}
