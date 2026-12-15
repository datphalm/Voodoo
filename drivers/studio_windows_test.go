//go:build windows && amd64

package drivers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/graph"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
	"voodoo/internal/studio"
	"voodoo/internal/tui"
)

// Drive the actual Studio API while the CLI owns the same workspace. Treat
// both the token and the undo handles as private even on test failure.
func (c hostCLI) checkStudio(t *testing.T) {
	raw, err := sidecar.Call(t.Context(), &c.info, "studio.start", session.Request{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := sidecar.Call(ctx, &c.info, "studio.stop", session.Request{}); err != nil {
			t.Error(err)
		}
	}()
	var auth struct{ URL, Token string }
	if json.Unmarshal(raw, &auth) != nil || !strings.HasPrefix(auth.URL, "http://127.0.0.1:") || auth.Token == "" {
		t.Fatal("missing local Studio credentials")
	}
	client := http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	forbidden := []string{auth.Token, "hello from VDP", "thumbprint", "undo_", "recipe.apply({", "float4 main", "0x0000"}
	safe := func(raw []byte) {
		t.Helper()
		for _, marker := range forbidden {
			if bytes.Contains(raw, []byte(marker)) {
				t.Fatal("sensitive content in diagnostic response")
			}
		}
	}
	api := func(method, path, body string, want int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, auth.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+auth.Token)
		req.Header.Set("Origin", auth.URL)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d, read error %v", method, path, resp.StatusCode, want, err)
		}
		safe(raw)
		return raw
	}
	ticket := parse[struct{ Ticket string }](t, api("POST", "/api/ticket", "", 200))
	opts := &websocket.DialOptions{HTTPClient: &client, HTTPHeader: http.Header{"Origin": {auth.URL}}, Subprotocols: []string{"voodoo.events", "ticket." + ticket.Ticket}}
	ws, _, err := websocket.Dial(t.Context(), "ws"+auth.URL[4:]+"/ws/events", opts)
	if err != nil {
		t.Fatal("could not open Studio event stream")
	}
	defer ws.CloseNow()
	installs := map[string]string{}
	checks := map[string][]func(){}
	for _, name := range []string{"native", "gfx-dx12", "vm-unreal", "net"} {
		installs[name] = appliedHandle(t, c.cli(t, "apply", recipePath(t, name), "local"), name)
		checks[name] = c.verifyRecipe(t, name)
	}
	driverClaims(t, 4)
	want := []string{"gfx", "native", "net", "vm"}
	targets := parse[[]studio.Target](t, api("GET", "/api/targets", "", 200))
	if !slices.ContainsFunc(targets, func(row studio.Target) bool { return row.ID == "local" && slices.Equal(row.Drivers, want) }) {
		t.Fatal("incomplete Studio driver list")
	}
	dashboard := c.cli(t, "top", "--once")
	safe(dashboard)
	top := parse[tui.DashboardSnapshot](t, dashboard)
	if !slices.ContainsFunc(top.Targets, func(row tui.Target) bool {
		return row.ID == "local" && slices.Equal(row.Drivers, want) && len(row.DriverMods) == 4
	}) {
		t.Fatal("incomplete terminal dashboard")
	}
	nodes := parse[[]graph.Node](t, api("GET", "/api/graph?target=local", "", 200))
	cells := map[string]json.RawMessage{}
	for _, n := range nodes {
		for _, cell := range n.Cells {
			cells[string(n.ID)+"."+cell.Name] = cell.Value
		}
	}
	for _, key := range []string{"vm/player.displayName", "vm/root.evidence", "native/fixture.address", "gfx/pipeline.shaderId", "gfx/pipeline.pipelineId", "net/loopback.trace", "net/loopback.clients"} {
		if string(cells[key]) != `"[redacted]"` {
			t.Fatalf("missing redaction for %s", key)
		}
	}
	if string(cells["gfx/pipeline.pixel"]) != "[0,255,0,255]" || string(cells["vm/player.score"]) != "325" || string(cells["native/fixture.score"]) != "325" {
		t.Fatal("missing live values in graph")
	}
	rules := parse[[]struct {
		Scope              string
		FromBytes, ToBytes int
	}](t, cells["net/loopback.rules"])
	if len(rules) != 1 || rules[0].Scope != "both" || rules[0].FromBytes != 5 || rules[0].ToBytes != 14 {
		t.Fatal("incomplete rule summary")
	}
	mods := parse[[]studio.Mod](t, api("GET", "/api/mods?target=local", "", 200))
	if len(mods) != 4 {
		t.Fatalf("got %d installed mods", len(mods))
	}
	var selected studio.Mod
	for _, m := range mods {
		if len(m.Instance) != 32 || m.Driver == "" || m.Backend == "" {
			t.Fatal("missing mod instance")
		}
		if m.Driver == "gfx" && m.Backend == "dx12" {
			selected = m
		}
	}
	if selected.ID != "gfx-dx12" {
		t.Fatal("missing DX12 mod")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	events := map[string]bool{}
	for !events["gfx.swap"] || !events["vm.watch"] || !events["vm.mutate"] {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("Studio missing driver events, got %v: %v", events, err)
		}
		safe(data)
		e := parse[studio.Event](t, data)
		if e.Kind != "bus" || e.Target != "local" {
			continue
		}
		row := parse[map[string]any](t, e.Data)
		if len(row) != 3 || row["event"] != e.Name || row["driver"] != strings.SplitN(e.Name, ".", 2)[0] || row["sequence"] == nil {
			t.Fatal("unexpected Studio event projection")
		}
		events[e.Name] = true
	}
	undo, err := json.Marshal(map[string]string{"target": "local", "name": selected.ID, "instance": selected.Instance})
	if err != nil {
		t.Fatal(err)
	}
	api("POST", "/api/undo", string(undo), 204)
	for _, check := range checks["gfx-dx12"] {
		check()
	}
	driverClaims(t, 3)
	c.reject(t, "undo", installs["gfx-dx12"])
	checkProviders(t, c.cli(t, "vdp", "list"), []string{"native", "net", "vm"})
	installs["gfx-dx12"] = appliedHandle(t, c.cli(t, "apply", recipePath(t, "gfx-dx12"), "local"), "gfx-dx12")
	checks["gfx-dx12"] = c.verifyRecipe(t, "gfx-dx12")
	api("POST", "/api/undo", string(undo), 502)
	driverClaims(t, 4)
	for _, name := range []string{"vm-unreal", "net", "native", "gfx-dx12"} {
		c.cli(t, "undo", installs[name])
		for _, check := range checks[name] {
			check()
		}
	}
	driverClaims(t, 0)
	t.Log("four live drivers in Studio and top, sanitized live graph, bus summaries, scoped undo and stale-button rejection, empty WAL")
}
