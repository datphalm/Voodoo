package session

import (
	"errors"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/runtime"
)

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
