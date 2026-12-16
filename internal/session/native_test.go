package session

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/runtime"
)

func TestScenePixels(t *testing.T) {
	const row = "#.#...#"
	const nl = "\r\n"
	drawing := "draw" + nl + strings.Repeat(row+nl, 6) + row
	want := "draw:" + strings.Repeat(row, 7)
	for _, sep := range []string{nl, "\n", "\r"} {
		for _, suffix := range []string{"", sep} {
			text := strings.ReplaceAll(drawing, nl, sep) + suffix
			if got := sceneCommand(text); got != want {
				t.Errorf("sceneCommand returned %q, want %q", got, want)
			}
		}
	}
	for _, text := range []string{"draw", "draw\n" + row, drawing + nl + "home", drawing + "#", drawing[:len(drawing)-1] + "!",
		"draft\n" + drawing, "draw\n.......\n.......\n.......\n.......\n.......\n.......\n......."} {
		if sceneCommand(text) != "" {
			t.Errorf("unexpected pixels from %q", text)
		}
	}
}

func TestSceneCommands(t *testing.T) {
	for input, want := range map[string]string{
		"draft\r\n  WIRE \r\n": "wire", "dust": "dust", "HeArT": "heart", "voodoo": "voodoo", "home": "home",
		"wire\nanything": "", "heart.txt": "", "speed 3x": "", "night": "", "other words": "", "dust\x00": "",
	} {
		if got := sceneCommand(input); got != want {
			t.Errorf("%q -> %q, want %q", input, got, want)
		}
		if want != "" && runnerCommand(input) != "" {
			t.Errorf("scene command %q also reached the runner", input)
		}
	}
	var w workspace
	for _, req := range []Request{
		{Name: "other"}, {Name: "scene", Target: "chrome:isolated"},
		{Name: "scene", Target: "chrome", HWND: 1},
		{Name: "scene", Target: "chrome:isolated", HWND: 1, Action: "values", PID: 2},
	} {
		if _, err := w.startCommands(t.Context(), req); err == nil {
			t.Fatalf("accepted unscoped request %+v", req)
		}
	}
}

func TestCommandBoundary(t *testing.T) {
	for input, want := range map[string]string{
		"ignored\r\nGravity 0.4\r\n": "gravity 0.4", "  NiGht ": "night", "bird": "bird", "rewind": "rewind", "speed 3x": "speed 3x", "gravity 1": "gravity 1",
		"gravity .4": "", "speed 2.x": "", "command\rnight\r": "night", "speed 3": "", "speed 12x": "", "speed 0x": "", "gravity +.5": "", "gravity 0.1": "", "gravity 0.2x": "", "speed -3x": "", "speed NaNx": "", "speed .x": "", "speed 1.2.3x": "", "gravity 0.2 extra": "", "save file": "", "document data": "", "night\nnot a command": "", "bird\x00": "", "speed 00000000003x": "",
	} {
		if got := runnerCommand(input); got != want {
			t.Errorf("%q -> %q, want %q", input, got, want)
		}
	}
	h := testHost(t)
	for _, op := range []string{"native.apply", "uia.commands"} {
		if _, err := h.run(t.Context(), op, raw(Request{Target: "local", PID: 1, Name: "test"})); err == nil {
			t.Error("missing scope", op)
		}
	}
	w := h.work["local"]
	for _, item := range []runtime.Rule{
		{Action: "ghost", Args: `{"action":"text","name":"a"}`},
		{Action: "uia.action", Args: `{"node":"n","action":"toggle"}`},
		{Action: "layer", Args: `{"text":"example"}`},
		{Action: "bus.deliver", Trigger: "bus.a", Args: `{"topic":"a"}`},
		{Action: "shader", Args: `{"canvas":"c1","pass":"crt"}`},
		{Action: "absent"}, {Action: "layer", Args: "{}"},
	} {
		if _, _, err := w.bindAction(t.Context(), "test", item); err == nil {
			t.Fatal("unscoped action", item)
		}
	}
	for _, args := range []string{"{}", "bad", `{"topic":"b"}`, `{"topic":"a","unscoped":true}`} {
		if _, err := runtime.DecodeAction(runtime.Rule{Trigger: "bus.a", Action: "bus.deliver", Args: args}, ""); err == nil {
			t.Fatal(args)
		}
	}
	f := &commandFeed{cancel: func() {}, done: make(chan struct{}), err: errors.New("close failed")}
	close(f.done)
	w.commands = f
	if err := w.stopCommands(); err != f.err || w.stopCommands() != nil {
		t.Fatal("feed close", err)
	}
	if _, err := w.actions()["shader.install"].Run(t.Context(), "x", runtime.Rule{Args: "xx"}, graph.Event{}); err == nil {
		t.Fatal("extra arguments accepted")
	}
}

type stubUIAProvider struct {
	closed bool
}

func (s *stubUIAProvider) ID() string               { return "uia" }
func (s *stubUIAProvider) Kind() graph.ProviderKind { return graph.UIA }
func (s *stubUIAProvider) Query(context.Context, graph.Selector) ([]graph.Node, error) {
	return nil, nil
}
func (s *stubUIAProvider) Read(context.Context, graph.CellRef) (graph.StateCell, error) {
	return graph.StateCell{}, nil
}
func (s *stubUIAProvider) Write(context.Context, graph.Write) (graph.Effect, error) {
	return graph.Effect{}, nil
}
func (s *stubUIAProvider) Invoke(context.Context, graph.Action) (graph.Effect, error) {
	return graph.Effect{}, nil
}
func (s *stubUIAProvider) Subscribe(context.Context, graph.Subscription) (<-chan graph.Event, error) {
	return nil, nil
}
func (s *stubUIAProvider) Rollback(context.Context, string) error { return nil }
func (s *stubUIAProvider) Close() error                           { s.closed = true; return nil }

func TestUIAAttachReplacesUnownedOnly(t *testing.T) {
	h := testHost(t)
	h.mu.Lock()
	w, err := h.workspace("local")
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	owned := &stubUIAProvider{}
	if err := w.graph.Register(owned); err != nil {
		t.Fatal(err)
	}
	w.owners["uia"] = "window-portal"
	if _, err := w.actions()["uia.attach"].Run(t.Context(), "other", runtime.Rule{}, graph.Event{}); err == nil || err.Error() != "UIA already attached" {
		t.Fatalf("owned UIA error = %v, want UIA already attached", err)
	}
	if owned.closed || !slices.Contains(w.graph.Providers(), "uia") {
		t.Fatal("mod-owned UIA provider was unexpectedly removed")
	}

	delete(w.owners, "uia")
	_, err = w.actions()["uia.attach"].Run(t.Context(), "window-portal", runtime.Rule{}, graph.Event{})
	if err == nil || err.Error() != "UIA needs an explicit window or process" {
		t.Fatalf("unowned UIA replacement error = %v, want UIA needs an explicit window or process", err)
	}
	if !owned.closed || slices.Contains(w.graph.Providers(), "uia") {
		t.Fatal("unowned UIA provider was not unregistered before attach")
	}
}
