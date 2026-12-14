package cdp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/chromium"
	"voodoo/internal/e2e/testdata/livechrome"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

func TestMain(m *testing.M) {
	if out := os.Getenv("VOODOO_ATTACH_TEST_CHILD"); out != "" {
		if err := os.WriteFile(out, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			os.Exit(2)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if len(os.Args) == 2 && os.Args[1] == "_keep" {
		if err := cdp.RunKeeper(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestLiveBrowserTransactions(t *testing.T) {
	if os.Getenv("VOODOO_LIVE_TEST") != "1" {
		t.Skip("requires installed Chrome")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	b := livechrome.Start(t, ctx)
	d, p, s := chromium.New(), b.Page, b.Session
	opts := target.AttachOptions{Tab: s.TabID, Isolated: true}
	eval := func(expr, want string) {
		t.Helper()
		v, err := p.Eval(ctx, expr)
		if err != nil || string(v) != want {
			t.Fatalf("%s: got %s, want %s: %v", expr, v, want, err)
		}
	}
	if p.ID() != "cdp" || p.Kind() != graph.CDP || p.Input() == nil {
		t.Fatal("page identity")
	}
	if q, err := cdp.OpenPage(ctx, s, "no-such-tab"); err == nil {
		q.Close()
		t.Fatal("unknown selection")
	}
	if err := p.Track(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := p.Track(ctx, s); err == nil {
		t.Fatal("duplicate WAL claim")
	}
	init, err := p.AddInit(ctx, "window.owned=1")
	if err != nil || init == "" {
		t.Fatal(init, err)
	}
	if err := p.RemoveInit(ctx, init); err != nil {
		t.Fatal(err)
	}
	nodes, err := p.Query(ctx, graph.Selector{CSS: "button"})
	if err != nil || len(nodes) != 1 {
		t.Fatal(nodes, err)
	}
	ref := graph.CellRef{Node: nodes[0].ID, Name: "text"}
	cell, err := p.Read(ctx, ref)
	if err != nil || string(cell.Value) != `"Save"` {
		t.Fatal(cell, err)
	}
	eval("document.querySelector('button').textContent = 'external'", `"external"`)
	if _, err := p.Write(ctx, graph.Write{Cell: ref, Expected: &cell.Revision, Value: json.RawMessage(`"stale"`)}); err == nil {
		t.Fatal("stale write replaced another DOM edit")
	}
	eval("document.querySelector('button').textContent = 'Save'", `"Save"`)
	cell, err = p.Read(ctx, ref)
	if err != nil || string(cell.Value) != `"Save"` {
		t.Fatal(cell, err)
	}
	subCtx, stop := context.WithCancel(ctx)
	defer stop()
	events, err := p.Subscribe(subCtx, graph.Subscription{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Subscribe(ctx, graph.Subscription{}); err == nil {
		t.Fatal("multiple subscriptions")
	}
	change := func(which string) {
		t.Helper()
		select {
		case ev := <-events:
			if ev.Diff == nil || which == "added" && len(ev.Diff.Added) != 1 || which == "removed" && len(ev.Diff.Removed) != 1 || which == "updated" && len(ev.Diff.Updated) == 0 {
				t.Fatalf("%s: %+v", which, ev)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing change", which)
		}
	}
	eval(`document.body.append(document.createElement("aside"));true`, "true")
	change("added")
	eval(`document.querySelector("aside").remove();true`, "true")
	change("removed")
	e, err := p.Write(ctx, graph.Write{Cell: ref, Expected: &cell.Revision, Value: json.RawMessage(`"Changed"`)})
	if err != nil {
		t.Fatal(err)
	}
	change("updated")
	if _, err := p.Write(ctx, graph.Write{Cell: ref, Expected: &cell.Revision, Value: json.RawMessage(`"stale"`)}); err == nil {
		t.Fatal("stale write")
	}
	if err := p.Rollback(ctx, e.UndoID); err != nil {
		t.Fatal(err)
	}
	stop()
	for range events {
	}
	for _, a := range []graph.Action{{Name: "hide"}, {Name: "show"}, {Name: "setText", Args: json.RawMessage(`{"text":"alternate"}`)}, {Name: "setText", Args: json.RawMessage(`"string"`)}} {
		a.Node = ref.Node
		effect, err := p.Invoke(ctx, a)
		if err != nil || effect.UndoID == "" {
			t.Fatal(a, err)
		}
		if err := p.Rollback(ctx, effect.UndoID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Invoke(ctx, graph.Action{Name: "unsupported"}); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal(err)
	}
	eval("document.querySelector('button').textContent", `"Save"`)
	if _, err := p.Eval(ctx, `throw Error("expected failure")`); err == nil {
		t.Fatal("exception swallowed")
	}
	if _, err := p.Query(ctx, graph.Selector{CSS: "["}); err == nil {
		t.Fatal("malformed selector")
	}
	eval(`window.pulse=setInterval(()=>{console.info('pulse',false,42,null);fetch('/redirect').then(r=>r.json())},60);true`, "true")
	inspect, err := d.Inspect(ctx, b.App, target.InspectOptions{Attach: opts, Selector: "button", DOM: true, Net: true, Console: true, Duration: 480 * time.Millisecond})
	eval("clearInterval(window.pulse);delete window.pulse", "true")
	if err != nil || inspect.DOM == nil || !inspect.DOM.Matched || inspect.Console == nil || len(inspect.Console.Entries) == 0 || inspect.Network == nil || len(inspect.Network.Requests) == 0 {
		t.Fatal("live inspection", err)
	}
	for _, expr := range []string{"6*7", "const n=42;return n"} {
		out, err := d.Eval(ctx, b.App, target.EvalOptions{Attach: opts, Expression: expr})
		if err != nil || string(out.Value) != "42" {
			t.Fatal(expr, out, err)
		}
	}
	if _, err := d.Eval(ctx, b.App, target.EvalOptions{Expression: "throw Error('test')", Attach: opts}); err == nil {
		t.Error("eval exception")
	}
	if refound, err := cdp.Reconnect(ctx, s, s.PID, 0, s.TabID); err != nil || refound.TabID != s.TabID {
		t.Fatal(err)
	}
	if wrong, err := cdp.Reconnect(ctx, s, os.Getpid(), s.Port, s.TabID); err != nil || wrong.PID != 0 {
		t.Fatal("wrong owner accepted")
	}
	for _, part := range []string{"exe", "profile", "not isolated"} {
		stale := s
		stale.PID = 0
		switch part {
		case "exe":
			stale.ExePath += ".missing"
		case "profile":
			stale.UserDataDir += ".missing"
		default:
			stale.Isolated = false
		}
		if _, err := cdp.Reconnect(ctx, stale, 0, s.Port, s.TabID); err == nil {
			t.Fatal("stale watch", part)
		}
	}
	if _, err := cdp.Reconnect(ctx, s, 0, s.Port, "missing"); err == nil {
		t.Fatal("unknown tab")
	}
	testPageRecovery(t, ctx, b)
	testManagedStack(t, ctx, b)
	testKeeper(t, ctx, b)
	testSidecarKeeper(t, ctx, b)
	testUndoConflict(t, ctx, b)
	testTabSelection(t, ctx, b)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(time.Second):
		t.Fatal("page reader survived close")
	}
	if _, err := p.Subscribe(ctx, graph.Subscription{}); err == nil {
		t.Fatal("subscribe after close")
	}
	if _, err := p.Query(ctx, graph.Selector{}); err == nil {
		t.Fatal("query after close")
	}
	for end := time.Now().Add(5 * time.Second); ; {
		pending, err := journal.Default().Pending(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("stale receipt", pending[0].Kind)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func testManagedStack(t *testing.T, ctx context.Context, b *livechrome.Browser) {
	t.Helper()
	s := b.Session
	sc, err := sidecar.StartServer(sidecar.Config{DataDir: t.TempDir(), Control: func(*sidecar.Server) sidecar.Control { return sidecar.Control{} }})
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	info := sc.Info()
	req := cdp.InstallRequest{Browser: true, Tab: s.TabID}
	m, err := cdp.NewManaged(ctx, s, req, &info)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_, _ = m.Close()
		}
	}()
	if err = m.Remove(ctx, "absent"); err == nil {
		t.Fatal("unknown mod")
	}
	if _, err = m.Eval(ctx, "absent", "1"); err == nil {
		t.Fatal("unattached eval")
	}
	for _, id := range []string{"late", "early"} {
		priority := int32(9)
		if id == "early" {
			priority = 1
		}
		mod := runtime.Manifest{Mod: runtime.ModMeta{ID: id, Schema: 3, Priority: priority, Capabilities: []string{"dom", "net:127.0.0.1"}}, Intercepts: []target.Intercept{
			{URL: b.URL + "/data", Name: "edit", ResourceType: "Fetch", Stage: "Response", ReplaceFrom: "original", ReplaceTo: id + "-original"},
		}}
		pages, err := m.Add(ctx, mod, []byte(`voodoo.style("button { --`+id+`: yes }")`), id+".js", nil)
		if err != nil || len(pages) != 1 {
			t.Fatal(id, pages, err)
		}
	}
	read := func(want string) {
		t.Helper()
		v, err := m.Eval(ctx, s.TabID, `fetch('/data').then(r=>r.json()).then(x=>x.value)`)
		if err != nil || string(v) != fmt.Sprintf("%q", want) {
			t.Fatal(string(v), want, err)
		}
	}
	read("early-late-original")
	bad := runtime.Manifest{Mod: runtime.ModMeta{ID: "bad", Schema: 3}, Intercepts: []target.Intercept{{Name: "invalid"}}}
	if _, err := m.Add(ctx, bad, nil, "", nil); err == nil {
		t.Fatal("bad Fetch rule")
	}
	bad.Intercepts = nil
	if _, err := m.Add(ctx, bad, nil, "", []cdp.BinaryRule{{Name: "invalid"}}); err == nil {
		t.Fatal("bad binary Fetch rule")
	}
	wire := []cdp.BinaryRule{
		{Name: "capture", ResourceType: "XHR", URL: b.URL + "/binary", Format: "protobuf"},
		{Name: "edit", ResourceType: "Fetch", URL: b.URL + "/binary", Format: "protobuf", Path: "1", Value: json.RawMessage("9")},
	}
	if _, err := m.Add(ctx, bad, nil, "", wire); err != nil {
		t.Fatal(err)
	}
	v, err := m.Eval(ctx, s.TabID, "fetch('/binary').then(r=>r.arrayBuffer()).then(b=>Array.from(new Uint8Array(b)))")
	if err != nil || string(v) != "[8,9]" {
		t.Fatal(string(v), err)
	}
	if err := m.Remove(ctx, "bad"); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.Intercepts(canceled, "disable", "early/edit"); !errors.Is(err, context.Canceled) {
		t.Fatal("disable", err)
	}
	if _, err := m.Add(canceled, bad, nil, "", wire); !errors.Is(err, context.Canceled) {
		t.Fatal("add", err)
	}
	read("early-late-original")
	if _, err := m.Intercepts(ctx, "disable", "early/edit"); err != nil {
		t.Fatal(err)
	}
	read("late-original")
	if _, err := m.Intercepts(ctx, "enable", "early/edit"); err != nil {
		t.Fatal(err)
	}
	failed := runtime.Manifest{Mod: runtime.ModMeta{ID: "failed", Schema: 3, Capabilities: []string{"dom"}}}
	if _, err := m.Add(ctx, failed, []byte("throw Error('reject')"), "bad.js", nil); err == nil {
		t.Fatal("failed script accepted")
	}
	read("early-late-original")
	if err = m.Remove(ctx, "late"); err != nil {
		t.Fatal(err)
	}
	read("early-original")
	if n, err := m.Close(); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	closed = true
	select {
	case <-m.Done():
	case <-time.After(time.Second):
		t.Fatal("managed session still open")
	}
}

func testKeeper(t *testing.T, ctx context.Context, b *livechrome.Browser) {
	t.Helper()
	d := chromium.New()
	path := filepath.Join(t.TempDir(), "watch.js")
	script := func(value string) {
		if err := os.WriteFile(path, []byte(`voodoo.style(":root { --watch: `+value+`; }")`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	script("before")
	options := target.InjectOptions{ScriptPath: path, Attach: target.AttachOptions{Isolated: true, Tab: b.Session.TabID}, Intercepts: []target.Intercept{
		{Name: "data", URL: b.URL + "/data", Stage: "Request", ResourceType: "Fetch", ContentType: "application/json", Body: []byte(`{"value":"owned"}`)},
	}}
	wait := func(want string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; {
			got, err := b.Page.Eval(ctx, `getComputedStyle(document.documentElement).getPropertyValue('--watch').trim()`)
			if err == nil && string(got) == fmt.Sprintf("%q", want) {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("watch: got %s, want %s (%v)", got, want, err)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	bad := options
	bad.Intercepts = []target.Intercept{{Name: "missing-pattern"}}
	if err := d.Watch(ctx, b.App, bad); err == nil {
		t.Fatal("invalid interceptor accepted")
	}
	if err := os.WriteFile(path, []byte("throw Error('reject startup')"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.Watch(ctx, b.App, options); err == nil || !strings.Contains(err.Error(), "reject startup") {
		t.Fatal(err)
	}
	if _, err := d.Inject(ctx, b.App, options); err == nil || !strings.Contains(err.Error(), "reject startup") {
		t.Fatal("child startup failure", err)
	}
	wait("")
	script("before")
	run, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- d.Watch(run, b.App, options) }()
	wait("before")
	fetch := func(want string) {
		t.Helper()
		v, err := b.Page.Eval(ctx, `fetch('/data').then(r=>r.json()).then(x=>x.value)`)
		if err != nil || string(v) != fmt.Sprintf("%q", want) {
			t.Fatal(string(v), err)
		}
	}
	fetch("owned")
	for _, action := range []string{"list", "disable", "enable"} {
		status, err := cdp.ManageIntercepts(ctx, b.App, true, action, "data")
		if err != nil || len(status) != 1 || status[0].Enabled != (action != "disable") || status[0].Hits == 0 {
			t.Fatal(action, status, err)
		}
		if action == "disable" {
			fetch("original")
		}
	}
	for _, pair := range [][2]string{{"unknown", "data"}, {"list", "missing"}} {
		if _, err := cdp.ManageIntercepts(ctx, b.App, true, pair[0], pair[1]); err == nil {
			t.Fatal("accepted", pair)
		}
	}
	script("after-reload")
	wait("after-reload")
	if out, err := d.Undo(ctx, b.App, target.UndoOptions{Isolated: true}); err != nil || out.CDPRestoredPages != 1 {
		t.Fatal(out, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wait("")
	if _, err := cdp.ManageIntercepts(ctx, b.App, true, "list", ""); err == nil {
		t.Fatal("keeper remained")
	}
	options.Intercepts = nil
	result, err := d.Inject(ctx, b.App, options)
	if err != nil || len(result.Pages) != 1 {
		t.Fatal("subprocess keeper", err)
	}
	wait("after-reload")
	sess := target.LoadSessions()["chrome:isolated"]
	if sess.KeeperPID == 0 || sess.KeeperPID == os.Getpid() || sess.KeeperClaim == "" {
		t.Fatal("missing subprocess")
	}
	claims, err := journal.Default().Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(claims, func(c journal.ResourceClaim) bool { return c.ID == sess.KeeperClaim })
	if i < 0 {
		t.Fatal("missing keeper receipt")
	}
	stale := claims[i]
	stale.ID += "-old"
	if err := cdp.RecoverPage(ctx, stale, nil); err != nil || target.LoadSessions()["chrome:isolated"].KeeperClaim != sess.KeeperClaim {
		t.Fatal("stale recovery cleared the replacement keeper", err)
	}
	wait("after-reload")
	// Kill only the child keeper we launched from this test binary.
	exe, err := os.Executable()
	procs, scanErr := cdp.Processes()
	if err != nil || scanErr != nil || !slices.ContainsFunc(procs, func(p cdp.Process) bool {
		return p.PID == sess.KeeperPID && strings.EqualFold(exe, p.ExePath)
	}) || !strings.HasSuffix(cdp.CommandLine(sess.KeeperPID), " _keep") {
		t.Fatal("cannot verify child keeper")
	}
	child, err := os.FindProcess(sess.KeeperPID)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Release()
	if err := child.Kill(); err != nil {
		t.Fatal(err)
	}
	if _, err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	if out, err := d.Undo(ctx, b.App, target.UndoOptions{Isolated: true}); err != nil || out.CDPRestoredPages != 1 {
		t.Fatal("direct undo after keeper crash", out, err)
	}
	wait("")
	if report, err := session.Recover(ctx); err != nil || !slices.Contains(report.Recovered, sess.KeeperClaim) {
		t.Fatal("missing crashed keeper recovery", report, err)
	}
	if report, err := session.Recover(ctx); err != nil || len(report.Recovered) > 0 {
		t.Fatal("not idempotent", report, err)
	}
	if !slices.ContainsFunc(b.App.Running, func(p target.ProcInfo) bool { return p.PID == b.Session.PID }) {
		t.Fatal("lost target")
	}
	run2, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { done <- d.Watch(run2, b.App, options) }()
	wait("after-reload")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if v, err := b.Page.Eval(ctx, "Boolean(window.__voodoo?.active)"); err != nil || strings.TrimSpace(string(v)) != "false" {
		t.Fatal("watch cancellation left an active page", string(v), err)
	}
	wait("")
}

func TestFailedLaunchReapsIsolatedChild(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Avoid the predictable CDP port range used by concurrent browser
	// launches. Launch checks that the requested port is free before spawn.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	_, err = cdp.Launch(t.Context(), target.App{ID: "test", ExePath: exe}, target.AttachOptions{Isolated: true, Port: port, Timeout: 1500 * time.Millisecond}, dir, nil, []string{"VOODOO_ATTACH_TEST_CHILD=" + pidFile})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(raw))
	if err != nil || pid <= 0 || cdp.CommandLine(pid) != "" {
		t.Fatal("failed launch left a process", pid, err)
	}
}

func testPageRecovery(t *testing.T, ctx context.Context, b *livechrome.Browser) {
	t.Helper()
	s := b.Session
	page, err := cdp.OpenPage(ctx, s, s.TabID)
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	if err := page.Track(ctx, s); err != nil {
		t.Fatal(err)
	}
	nodes, err := page.Query(ctx, graph.Selector{CSS: "button"})
	if err != nil || len(nodes) != 1 {
		t.Fatal(err)
	}
	if _, err := page.Invoke(ctx, graph.Action{Name: "setText", Node: nodes[0].ID, Args: json.RawMessage(`"before crash"`)}); err != nil {
		t.Fatal(err)
	}
	claims, err := journal.Default().Pending(ctx)
	if err != nil || len(claims) != 2 {
		t.Fatal("graph claims", len(claims), err)
	}
	verify := func(want string) {
		v, err := b.Page.Eval(ctx, `document.querySelector("button").textContent`)
		if err != nil || string(v) != strconv.Quote(want) {
			t.Fatal(string(v), err)
		}
	}
	verify("before crash")
	for _, c := range claims {
		if c.Kind != "graph" {
			t.Fatal(c.Kind)
		}
		bad := c
		bad.Receipt = json.RawMessage(`{}`)
		if err := cdp.RecoverPage(ctx, bad, nil); err == nil {
			t.Fatal("empty receipt")
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := cdp.RecoverPage(canceled, c, nil); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		bad = c
		bad.Receipt = json.RawMessage(strings.Replace(string(c.Receipt), cdp.SHA256([]byte(s.BrowserWSURL)), strings.Repeat("0", 64), 1))
		if err := cdp.RecoverPage(ctx, bad, nil); err != nil {
			t.Fatal(err)
		}
		verify("before crash")
		bad = c
		bad.Receipt = json.RawMessage(strings.Replace(string(c.Receipt), "__voodooGraph", "other", 1))
		if err := cdp.RecoverPage(ctx, bad, nil); err == nil {
			t.Fatal("unowned binding")
		}
		bad = c
		bad.Kind = "probe"
		if err := cdp.RecoverPage(ctx, bad, nil); err == nil {
			t.Fatal("missing provider recovery")
		}
		err = cdp.RecoverPage(ctx, bad, func(ctx context.Context, eval func(context.Context, string) (json.RawMessage, error), key string) error {
			got, err := eval(ctx, "document.title")
			if err != nil || string(got) != `"Voodoo checks"` || !strings.HasPrefix(key, "__voodooGraph") {
				t.Fatal(string(got), err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range claims {
		if err := cdp.RecoverPage(ctx, c, nil); err != nil {
			t.Fatal(err)
		}
	}
	verify("Save")
	if err := page.Close(); err != nil {
		t.Fatal(err)
	}
	if err := page.Track(ctx, s); err == nil {
		t.Fatal("registered closed page")
	}
}

func testSidecarKeeper(t *testing.T, ctx context.Context, b *livechrome.Browser) {
	t.Helper()
	run, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- sidecar.ServeForeground(run, 0, session.New) }()
	for {
		if sc, _ := sidecar.Active(ctx); sc != nil && sc.PID == os.Getpid() {
			break
		}
		select {
		case err := <-done:
			cancel()
			t.Fatal("Sidecar failed", err)
		case <-ctx.Done():
			cancel()
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	loaded, err := modpkg.Load(ctx, filepath.Join("..", "..", "mods", "time-sandbox"), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := chromium.New()
	rec := modpkg.AppliedRecord("chrome", true, target.ModeCDP, loaded)
	opts := target.InjectOptions{Mod: &rec, ScriptPath: rec.EntryPath, Attach: target.AttachOptions{Isolated: true, Tab: b.Session.TabID}}
	result, err := d.Inject(ctx, b.App, opts)
	if err != nil || !result.Managed || len(result.Pages) != 1 {
		t.Fatal(result, err)
	}
	v, err := b.Page.Eval(ctx, `fetch("/api/time?offset=90").then(r=>r.json()).then(x=>Object.keys(x).length>0)`)
	if err != nil || string(v) != "true" {
		t.Fatal(string(v), err)
	}
	status, err := cdp.ManageIntercepts(ctx, b.App, true, "list", "clock")
	if err != nil || len(status) != 1 || status[0].Hits == 0 {
		t.Fatal(status, err)
	}
	if _, err := cdp.ManageIntercepts(ctx, b.App, true, "list", "absent"); err == nil {
		t.Fatal("unknown managed rule")
	}
	if _, err := d.Undo(ctx, b.App, target.UndoOptions{Isolated: true}); err != nil {
		t.Fatal(err)
	}
	v, err = b.Page.Eval(ctx, `fetch("/api/time").then(r=>r.status)`)
	if err != nil || string(v) != "404" {
		t.Fatal("sandbox survived teardown", string(v), err)
	}
	rec.ModID = "wrong"
	if _, err := d.Inject(ctx, b.App, opts); err == nil {
		t.Fatal("changed manifest identity accepted")
	}
}

func testTabSelection(t *testing.T, ctx context.Context, b *livechrome.Browser) {
	t.Helper()
	s := b.Session
	d := chromium.New()
	opts := target.AttachOptions{Isolated: true, Tab: s.TabID}
	if _, err := d.Inspect(ctx, b.App, target.InspectOptions{Attach: opts, Selector: "["}); err == nil {
		t.Fatal("malformed runtime selector")
	}
	probe, err := d.Inspect(ctx, b.App, target.InspectOptions{Attach: opts})
	if err != nil || probe.DOM == nil || probe.Runtime == nil {
		t.Fatal("default inspection", err)
	}
	for _, expr := range []string{"'x'.repeat(20000)", "Array(50).fill('<'.repeat(1500))", "Array(51).fill(1)"} {
		out, err := d.Eval(ctx, b.App, target.EvalOptions{Attach: opts, Expression: expr})
		if err != nil || !out.Truncated || !json.Valid(out.Value) || len(out.Value) > 16384 {
			t.Fatal("oversized eval", expr, err)
		}
	}
	r := target.AttachResult{AppID: s.AppID, Isolated: true, BrowserWSURL: s.BrowserWSURL, Reused: true}
	if err := cdp.SelectTab(ctx, &r, target.AttachOptions{URL: b.URL}, true); err != nil || len(r.Targets) != 1 || r.Targets[0].URL != "about:blank" {
		t.Fatal("deferred navigation", err)
	}
	id := r.Targets[0].ID
	defer func() {
		if id != "" {
			_ = b.Page.Call(ctx, "Target.closeTarget", map[string]string{"targetId": id}, nil)
		}
	}()
	if err := cdp.SelectTab(ctx, &r, target.AttachOptions{Tab: id, URL: b.URL}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Inspect(ctx, b.App, target.InspectOptions{Attach: target.AttachOptions{Isolated: true, Tab: "Voodoo checks", Timeout: time.Second}}); err == nil {
		t.Fatal("ambiguous selection")
	}
	if _, err := d.Inspect(ctx, b.App, target.InspectOptions{Attach: target.AttachOptions{Isolated: true, Tab: "missing", Timeout: 50 * time.Millisecond}}); err == nil {
		t.Fatal("missing selection")
	}
	page, err := cdp.OpenPage(ctx, s, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Track(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Subscribe(ctx, graph.Subscription{Selector: graph.Selector{CSS: "["}}); err == nil {
		t.Fatal("malformed subscription")
	}
	ch, err := page.Subscribe(ctx, graph.Subscription{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Write(ctx, graph.Write{Value: json.RawMessage("{")}); err == nil {
		t.Fatal("malformed cell")
	}
	if err := b.Page.Call(ctx, "Target.closeTarget", map[string]string{"targetId": id}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case _, open := <-ch:
		id = ""
		if open {
			t.Fatal("subscription survived detachment")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stuck subscription")
	}
	if err := page.Close(); err != nil {
		t.Fatal(err)
	}
}

func testUndoConflict(t *testing.T, ctx context.Context, b *livechrome.Browser) {
	t.Helper()
	p, err := cdp.OpenPage(ctx, b.Session, b.Session.TabID)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Track(ctx, b.Session); err != nil {
		t.Fatal(err)
	}
	nodes, err := p.Query(ctx, graph.Selector{CSS: "button"})
	if err != nil || len(nodes) != 1 {
		t.Fatal(nodes, err)
	}
	if _, err := p.Invoke(ctx, graph.Action{Node: nodes[0].ID, Name: "setText", Args: json.RawMessage(`"owned"`)}); err != nil {
		t.Fatal(err)
	}
	const text = `document.querySelector('button').textContent`
	if _, err := b.Page.Eval(ctx, text+"='user change'"); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err == nil || !strings.Contains(err.Error(), "outside the mod stack") {
		t.Fatal("lost undo conflict", err)
	}
	if value, err := b.Page.Eval(ctx, text); err != nil || string(value) != `"user change"` {
		t.Fatal(string(value), err)
	}
	if _, err := b.Page.Eval(ctx, text+"='owned'"); err != nil {
		t.Fatal(err)
	}
	if report, err := session.Recover(ctx); err != nil || len(report.Recovered) != 1 {
		t.Fatal(report, err)
	}
	if value, err := b.Page.Eval(ctx, text); err != nil || string(value) != `"Save"` {
		t.Fatal("failed to retry rollback", string(value), err)
	}
}
