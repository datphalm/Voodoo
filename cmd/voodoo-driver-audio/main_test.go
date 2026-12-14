package main

import (
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
)

func TestDriverArguments(t *testing.T) {
	t.Setenv("VOODOO_VDP_SESSION", "")
	t.Setenv("VOODOO_VDP_TOKEN", "")
	if err := run(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Fatal(err)
	}
	h, err := vdp.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOODOO_VDP_SESSION", h.Session)
	t.Setenv("VOODOO_VDP_TOKEN", h.Token)
	for _, args := range [][]string{{"unexpected"}, {"--pid", "4294967296"}, {"--allow-write"}, {"--threshold", "0"}, {"--threshold", "NaN"}, {"--interval", "1ms"}, {"--interval", "wrong"}} {
		if err := run(t.Context(), args); err == nil {
			t.Fatal(args)
		}
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("VOODOO_TEST_AUDIO") == "driver" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestAudioVDP(t *testing.T) {
	if runtime.GOOS != "windows" {
		h, err := vdp.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("VOODOO_VDP_SESSION", h.Session)
		t.Setenv("VOODOO_VDP_TOKEN", h.Token)
		if err := run(t.Context(), nil); !errors.Is(err, graph.ErrUnsupported) || !strings.Contains(err.Error(), "WASAPI is Windows-only") {
			t.Fatal(err)
		}
		return
	}
	// Only inspect the test process. No audio writer is enabled.
	t.Setenv("VOODOO_TEST_AUDIO", "driver")
	c, err := vdp.Start(t.Context(), os.Args[0], "--pid", strconv.Itoa(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	w := c.Welcome()
	if w.Driver != "audio" || len(w.Capabilities) != 4 || w.Capabilities[3].Name != vdp.MethodUnsubscribe {
		t.Fatal(w)
	}
	nodes, err := c.Query(t.Context(), graph.Selector{})
	if err != nil || nodes == nil {
		t.Fatal(nodes, err)
	}
	for _, n := range nodes {
		for _, cell := range n.Cells {
			if cell.Writable {
				t.Fatal("unexpected write access")
			}
		}
	}
	if _, err := c.Write(t.Context(), graph.Write{Cell: graph.CellRef{Node: "missing", Name: "mute"}, Value: []byte("true")}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}
