package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"voodoo/internal/graph"
	"voodoo/internal/watch"
)

func sample() DashboardSnapshot {
	return DashboardSnapshot{
		Targets: []Target{
			{ID: "chrome:isolated", PID: 103, Mods: []string{"dino", "shader"}},
			{ID: "local", Drivers: []string{"audio", "sysmon"}, Mods: []string{"dino"}},
		},
		Watches: []watch.WatchState{{Rule: watch.WatchRule{Target: "chrome:isolated"}, Status: "waiting", Generation: 2, LastError: "port closed"}},
		Events:  []graph.Event{{Sequence: 9, Topic: "volume.changed", Node: "audio/1", Cell: "volume", Data: []byte("0.6")}},
		Latency: 1500 * time.Microsecond, Handles: 32, Goroutines: 8,
	}
}

func TestOnceAndRedirect(t *testing.T) {
	calls := 0
	ctrl := TopController{Snapshot: func(context.Context) (DashboardSnapshot, error) {
		calls++
		s := sample()
		s.Targets[0].ID += "\x1b]52;c;\a\x9b\r\n"
		s.Targets[1].Drivers = append(s.Targets[1].Drivers, "gfx", "native", "net", "vm")
		s.Targets[1].DriverMods = []DriverMod{
			{Driver: "gfx", Backend: "dx12", Mod: "gfx-dx12"},
			{Driver: "native", Backend: "native", Mod: "native"},
			{Driver: "vm", Backend: "unreal", Mod: "vm-unreal"},
		}
		s.Events[0].Data = []byte("private payload")
		return s, nil
	}}
	t.Setenv("TERM", "xterm")
	f, err := os.CreateTemp(t.TempDir(), "snapshot")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = ctrl.Run(t.Context(), os.Stdin, f, false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err = ctrl.Run(t.Context(), nil, &buf, true); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || !bytes.Equal(got, buf.Bytes()) {
		t.Fatalf("once and redirect differ, calls=%d", calls)
	}
	if !bytes.Contains(got, []byte("gfx/dx12, native, net, vm/unreal")) {
		t.Fatalf("missing driver backends in %q", got)
	}
	for _, want := range []string{"VOODOO", "1.5ms latency", "32 handles", "8 goroutines", "TARGETS / VDP", "chrome:isolated", "PID 103", "audio, sysmon", "WATCH", "waiting", "port closed", "MOD STACK", "shader", "BUS", "volume.changed", "audio/1.volume", "15 B"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("missing %q in\n%s", want, &buf)
		}
	}
	if strings.Contains(buf.String(), "private payload") || strings.Contains(buf.String(), "u undo") || !utf8.Valid(got) ||
		strings.IndexFunc(buf.String(), func(r rune) bool { return r != '\n' && !unicode.IsPrint(r) }) >= 0 {
		t.Fatalf("unsafe snapshot %q", got)
	}
}

func TestSelectionFollowsIdentity(t *testing.T) {
	ctx := t.Context()
	var d dashboard
	if d.key(ctx, 'j', nil) || d.key(ctx, 'u', nil) {
		t.Fatal("empty stack action")
	}
	s := sample()
	d.update(s)
	d.key(ctx, 'k', nil)
	if d.selected != 2 {
		t.Fatal("backward wrap")
	}
	d.key(ctx, 'j', nil)
	if d.selected != 0 {
		t.Fatal("forward wrap")
	}
	d.key(ctx, 'j', nil)
	slices.Reverse(s.Targets)
	d.update(s)
	want := TopAction{"chrome:isolated", "shader"}
	if d.selected != 2 || d.mods[d.selected] != want {
		t.Fatal("selection jumped")
	}
	if !d.key(ctx, 'u', func(context.Context, TopAction) error { return errors.New("offline") }) || !strings.Contains(d.message, "offline") {
		t.Fatal("lost undo error")
	}
	calls := 0
	undo := func(_ context.Context, a TopAction) error {
		calls++
		if a != want {
			t.Fatalf("undo %+v", a)
		}
		return nil
	}
	if !d.key(ctx, 'u', undo) || d.key(ctx, 'u', undo) || calls != 1 {
		t.Fatal("held key undid another mod")
	}
	d.key(ctx, 'k', nil)
	s.Targets[1].Mods = []string{"dino"}
	d.update(s)
	if d.selected != -1 || d.key(ctx, 'u', undo) || calls != 1 {
		t.Fatal("selection moved after removal")
	}
	d.key(ctx, 'j', nil)
	if d.selected != 0 || !d.key(ctx, 'r', nil) {
		t.Fatal("manual refresh or reselect failed")
	}
}

func TestDecoder(t *testing.T) {
	var keys decoder
	var got []byte
	for _, b := range []byte("\x1b[A\x1bOB\x1bu\x1b[9999999u\x1b]ukq\a\x1bPju\x1b\\\x1b[200~uqqjk\x1b[B\x1b[201~ujk\t\x03qr\nx") {
		if k := keys.read(b); k != 0 {
			got = append(got, k)
		}
	}
	if string(got) != "kjujk\t\x03qr" {
		t.Fatalf("keys %q", got)
	}
}

func TestPanelsAndResize(t *testing.T) {
	s := sample()
	for i := range 25 {
		s.Targets = append(s.Targets, Target{ID: fmt.Sprintf("app%d", i)})
		s.Events = append(s.Events, graph.Event{Sequence: uint64(i + 10), Topic: "focus"})
	}
	var d dashboard
	d.update(s)
	var p painter
	for _, size := range [][2]int{{0, 0}, {1, 1}, {2, 12}, {34, 10}, {34, 11}, {80, 30}, {90, 18}, {200, 11}} {
		w, h := size[0], size[1]
		p.layout(&d, w, h)
		if len(p.next) > h || (h < 11 && p.visible) {
			t.Fatalf("unsafe viewport %dx%d: %v", w, h, p.next)
		}
		for _, l := range p.next {
			if len(l.text) > max(w-1, 0) {
				t.Fatalf("overflow %dx%d: %q", w, h, l.text)
			}
		}
	}
	if !p.visible || !slices.Contains(p.next, line{"", "  #34   focus"}) {
		t.Fatalf("newest event missing %v", p.next)
	}
	d.key(t.Context(), '\t', nil)
	for range 100 {
		d.key(t.Context(), 'j', nil)
	}
	p.layout(&d, 90, 12)
	if p.visible || !slices.Contains(p.next, line{"", "  app24"}) {
		t.Fatal("scroll did not reach end")
	}
	offset := d.offset
	d.key(t.Context(), 'k', nil)
	if d.offset != offset-1 {
		t.Fatal("scroll up")
	}
	for range 4 {
		d.key(t.Context(), '\t', nil)
	}
	d.mods[0].Mod = strings.Repeat("x", 64)
	p.layout(&d, 40, 20)
	if p.visible || d.focus != 0 {
		t.Fatal("clipped undo was armed")
	}
	d.mods[0].Mod = "a\u202eb"
	p.layout(&d, 80, 20)
	if p.visible {
		t.Fatal("bidi-spoofed undo was armed")
	}
	if got, ok := clip("α車\x1b\n\xff", 7); ok || got != "α車??" {
		t.Fatalf("clip %q, %t", got, ok)
	}
	if got, ok := clip("é車", 3); ok || got != "é" {
		t.Fatalf("split glyph %q", got)
	}
}

func TestTerminalSession(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	var out bytes.Buffer
	var calls, undos, restored int
	c := TopController{Snapshot: func(context.Context) (DashboardSnapshot, error) {
		calls++
		return sample(), nil
	}, Undo: func(_ context.Context, a TopAction) error {
		if a != (TopAction{"chrome:isolated", "shader"}) {
			t.Fatalf("unexpected undo %+v", a)
		}
		undos++
		return nil
	}}
	steps := []struct {
		width int
		key   byte
	}{{80, 0}, {80, 'j'}, {33, 'u'}, {80, 'u'}, {80, 'u'}, {80, 'u'}, {80, 'q'}}
	term := terminal{
		size:    func() (int, int, error) { return steps[0].width, 16, nil },
		key:     func() (byte, error) { k := steps[0].key; steps = steps[1:]; return k, nil },
		restore: func() error { restored++; return nil },
	}
	if err := c.live(t.Context(), &out, &term); err != nil {
		t.Fatal(err)
	}
	if calls < 2 || undos != 1 || restored != 1 || !strings.HasPrefix(out.String(), enter) || !strings.HasSuffix(out.String(), leave) ||
		!strings.Contains(out.String(), "Removed shader") || !strings.Contains(out.String(), "Resize to") {
		t.Fatalf("calls=%d undo=%d restore=%d, output=%q", calls, undos, restored, &out)
	}
}

func TestMonochromeResizeAndInterrupt(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var out bytes.Buffer
	steps := []int{80, 23, 90, 90}
	restored := 0
	term := terminal{
		size: func() (int, int, error) { return steps[0], 15, nil },
		key: func() (byte, error) {
			steps = steps[1:]
			if len(steps) == 0 {
				return 3, nil // Ctrl+C in raw mode
			}
			return 0, nil
		},
		restore: func() error { restored++; return nil },
	}
	c := TopController{Snapshot: func(context.Context) (DashboardSnapshot, error) { return sample(), nil }}
	if err := c.live(t.Context(), &out, &term); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if restored != 1 || !strings.HasPrefix(s, enter) || !strings.HasSuffix(s, restoreScreen) ||
		strings.Count(s, "\x1b[2J") != 3 || strings.Count(s, "> dino") != 2 || !strings.Contains(s, "Resize") {
		t.Fatalf("incomplete repaint or restore %q", s)
	}
	for _, sgr := range []string{title, heading, selected, muted, "\x1b[0m"} {
		if strings.Contains(s, sgr) {
			t.Fatalf("NO_COLOR leaked %q", sgr)
		}
	}
}

func TestShortEnterRestoresTerminal(t *testing.T) {
	restored := false
	term := terminal{restore: func() error { restored = true; return nil }}
	err := (TopController{}).live(t.Context(), &limitedWriter{left: len(enter) - 1}, &term)
	if !errors.Is(err, io.ErrShortWrite) || !restored {
		t.Fatalf("short enter: err=%v restored=%t", err, restored)
	}
}

type writeFailure struct{ err error }

func (w writeFailure) Write([]byte) (int, error) { return 0, w.err }

func TestCleanupOnFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	errDemo := errors.New("snapshot")
	c := TopController{Snapshot: func(context.Context) (DashboardSnapshot, error) { return DashboardSnapshot{}, errDemo }}
	if !errors.Is(c.Run(ctx, nil, io.Discard, false), context.Canceled) || !errors.Is(c.Run(t.Context(), nil, io.Discard, true), errDemo) ||
		(TopController{}).Run(t.Context(), nil, io.Discard, true) == nil {
		t.Fatal("invalid input accepted")
	}
	errRestore := errors.New("restore")
	for _, step := range []string{"enter", "size", "key", "snapshot", "flush", "cancel"} {
		t.Run(step, func(t *testing.T) {
			c := c
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var restored int
			term := terminal{size: func() (int, int, error) {
				if step == "size" {
					return 0, 0, errDemo
				}
				return 80, 16, nil
			},
				key: func() (byte, error) {
					if step == "key" {
						return 0, errDemo
					}
					return 0, nil
				},
				restore: func() error { restored++; return errRestore }}
			var out io.Writer = io.Discard
			want := errDemo
			if step == "enter" {
				out = writeFailure{errDemo}
			}
			if step == "flush" || step == "cancel" {
				c.Snapshot = func(context.Context) (DashboardSnapshot, error) {
					if step == "cancel" {
						cancel()
					}
					return DashboardSnapshot{}, nil
				}
				if step == "flush" {
					out = &limitedWriter{left: len(enter)}
					want = io.ErrShortWrite
				} else {
					want = context.Canceled
				}
				if !errors.Is(c.Run(t.Context(), nil, writeFailure{errDemo}, true), errDemo) {
					t.Fatal("lost write error")
				}
			}
			err := c.live(ctx, out, &term)
			if !errors.Is(err, want) || !errors.Is(err, errRestore) || restored != 1 {
				t.Fatalf("err=%v restored=%d", err, restored)
			}
		})
	}
}

type limitedWriter struct{ left int }

func (w *limitedWriter) Write(b []byte) (int, error) {
	n := min(len(b), w.left)
	w.left -= n
	return n, nil
}

func TestPainter(t *testing.T) {
	var p painter
	var screen [4]string
	paint := func(width int, lines ...line) string {
		t.Helper()
		var out bytes.Buffer
		p.next = append(p.next, lines...)
		if err := p.flush(&out, width, len(screen)); err != nil {
			t.Fatal(err)
		}
		stream := out.String()
		if strings.HasPrefix(stream, "\x1b[2J") {
			clear(screen[:])
			stream = stream[4:]
		}
		for stream != "" {
			var row int
			if _, err := fmt.Sscanf(stream, "\x1b[%d;1H", &row); err != nil || row < 1 || row > len(screen) {
				t.Fatalf("invalid cursor %q", stream)
			}
			_, stream, _ = strings.Cut(stream, ";1H")
			var ok bool
			screen[row-1], stream, ok = strings.Cut(stream, "\x1b[0m\x1b[K")
			if !ok {
				t.Fatal("missing reset or stale suffix cleanup")
			}
		}
		for i, text := range screen {
			want := ""
			if i < len(lines) {
				want = lines[i].style + lines[i].text
			}
			if text != want {
				t.Fatalf("row %d, got %q, want %q", i, text, want)
			}
		}
		return out.String()
	}
	a, b, c := line{heading, "MOD STACK"}, line{selected, "shader"}, line{"", "dino"}
	paint(80, a, b, c)
	if paint(80, a, b, c) != "" {
		t.Fatal("unchanged frame wrote bytes")
	}
	if got := paint(80, a, c); strings.Contains(got, "MOD STACK") || !strings.Contains(got, "\x1b[3;1H") {
		t.Fatal("diff failed to erase a stale row")
	}
	if got := paint(40, a, c); !strings.HasPrefix(got, "\x1b[2J") {
		t.Fatal("resize did not repaint")
	}
	p.next = append(p.next, b)
	if !errors.Is(p.flush(writeFailure{io.ErrClosedPipe}, 40, 4), io.ErrClosedPipe) {
		t.Fatal("lost painter failure")
	}
}

func BenchmarkTopDiff(b *testing.B) {
	var d dashboard
	d.update(sample())
	var p painter
	p.layout(&d, 100, 30)
	p.flush(io.Discard, 100, 30)
	b.ReportAllocs()
	for b.Loop() {
		d.Events[0].Sequence++
		p.layout(&d, 100, 30)
		if err := p.flush(io.Discard, 100, 30); err != nil {
			b.Fatal(err)
		}
	}
}
