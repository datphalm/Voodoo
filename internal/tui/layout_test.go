package tui

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestEmptyAndCompactLayout(t *testing.T) {
	var d dashboard
	var p painter
	for w := 0; w <= 64; w++ {
		for h := 0; h <= 14; h++ {
			p.layout(&d, w, h)
			if len(p.next) > h || p.visible {
				t.Fatalf("unsafe empty layout at %dx%d", w, h)
			}
			var screen strings.Builder
			for _, row := range p.next {
				if _, fits := clip(row.text, max(0, w-1)); !fits {
					t.Fatalf("row overflow at %dx%d: %q", w, h, row.text)
				}
				screen.WriteString(row.text + "\n")
			}
			if w > 1 && h > 0 && !strings.Contains(screen.String(), "q") {
				t.Fatalf("missing quit key at %dx%d", w, h)
			}
			if w >= 34 && h >= 11 {
				for _, want := range []string{"? help", "voodoo scan", "No active watches", "No mods to undo", "Waiting for events"} {
					if !strings.Contains(screen.String(), want) {
						t.Errorf("missing %q on %dx%d", want, w, h)
					}
				}
			}
		}
	}
}

func TestHelpHidesAndDisarmsSelection(t *testing.T) {
	var d dashboard
	d.update(sample())
	var keys decoder
	var p painter
	ctx := t.Context()
	for _, b := range []byte("\x1b[200~?\x1b[201~") {
		if k := keys.read(b); k != 0 {
			t.Fatalf("paste dispatched %q", k)
		}
	}
	d.key(ctx, keys.read('?'), nil)
	p.layout(&d, 34, 11)
	if !d.help || p.visible || !strings.Contains(p.next[len(p.next)-1].text, "Return") {
		t.Fatalf("help inaccessible: %v", p.next)
	}
	for _, k := range []byte{'j', '\t', 'u'} {
		d.key(ctx, k, func(context.Context, TopAction) error {
			t.Fatal("undo from help")
			return nil
		})
	}
	d.key(ctx, '?', nil)
	p.layout(&d, 34, 11)
	if !p.visible || d.selected != 0 || d.focus != 0 || !strings.Contains(p.next[len(p.next)-1].text, "u undo") {
		t.Fatalf("unexpected selection or footer: %v", p.next)
	}
}

func TestRestoreAfterShortExit(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	want := errors.New("restore failed")
	restored := 0
	term := terminal{
		size:    func() (int, int, error) { return 34, 11, nil },
		key:     func() (byte, error) { return 'q', nil },
		restore: func() error { restored++; return want },
	}
	err := (TopController{}).live(t.Context(), &limitedWriter{left: len(enter) + len(leave) - 1}, &term)
	if restored != 1 || !errors.Is(err, want) || !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("restore count %d, err %v", restored, err)
	}
}
