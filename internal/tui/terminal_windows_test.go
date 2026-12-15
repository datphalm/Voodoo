package tui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestWindowsConsole(t *testing.T) {
	// A private console exercises the real input queue without touching the
	// invoking terminal, Windows Terminal tab or CI runner's standard streams.
	if os.Getenv("VOODOO_TEST_TOP_CONSOLE") != "1" {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsConsole$")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
		cmd.Env = append(os.Environ(), "VOODOO_TEST_TOP_CONSOLE=1")
		if log, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("private console: %v\n%s", err, log)
		}
		return
	}
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	mode := func(f *os.File) uint32 {
		var m uint32
		if err := syscall.GetConsoleMode(syscall.Handle(f.Fd()), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	im, om := mode(in), mode(out)
	term, err := openTerminal(in, out)
	if err != nil || term == nil {
		t.Fatalf("open: %v", err)
	}
	if mode(in)&7 != 0 || mode(out)&5 != 5 {
		t.Fatal("line or echo mode active, or VT disabled")
	}
	if w, h, err := term.size(); err != nil || w <= 0 || h <= 0 {
		t.Fatalf("console %dx%d: %v", w, h, err)
	}
	queue := func(records ...inputRecord) {
		t.Helper()
		var n uint32
		ok, _, err := kernel.NewProc("WriteConsoleInputW").Call(in.Fd(), uintptr(unsafe.Pointer(&records[0])), uintptr(len(records)), uintptr(unsafe.Pointer(&n)))
		if ok == 0 || int(n) != len(records) {
			t.Fatalf("wrote %d keys: %v", n, err)
		}
	}
	queue(inputRecord{kind: 4}, inputRecord{kind: 1, char: 'u'}, inputRecord{kind: 1, down: 1, vk: 0x28}, inputRecord{kind: 1, down: 1, vk: 0x26}, inputRecord{kind: 1, down: 1, char: 'u'})
	for _, want := range []byte{'j', 'k', 'u', 0} {
		if got, err := term.key(); err != nil || got != want {
			t.Fatalf("got %d, want %d (%v)", got, want, err)
		}
	}
	if err := term.restore(); err != nil {
		t.Fatal(err)
	}
	if mode(in) != im || mode(out) != om {
		t.Fatal("terminal modes not restored")
	}
	t.Setenv("TERM", "xterm")
	queue(inputRecord{kind: 1, down: 1, char: 'r'}, inputRecord{kind: 1, down: 1, char: 'q'})
	calls := 0
	c := TopController{Snapshot: func(context.Context) (DashboardSnapshot, error) { calls++; return sample(), nil }}
	if err := c.Run(t.Context(), in, out, false); err != nil || calls != 1 || mode(in) != im || mode(out) != om {
		t.Fatalf("live mode calls=%d, err=%v", calls, err)
	}
	want := errors.New("cannot read dashboard")
	c.Snapshot = func(context.Context) (DashboardSnapshot, error) { return DashboardSnapshot{}, want }
	if err := c.Run(t.Context(), in, out, false); !errors.Is(err, want) || mode(in) != im || mode(out) != om {
		t.Fatalf("console modes after failed snapshot: %v", err)
	}
}
