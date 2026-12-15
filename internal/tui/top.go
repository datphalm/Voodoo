package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"
)

type terminal struct {
	size    func() (int, int, error)
	key     func() (byte, error)
	restore func() error
}

type decoder struct {
	escape, csi, paste, control bool
	code                        int
}

// Arrow and bracketed-paste sequences can span multiple input polls. Pasted
// text, Alt chords and terminal replies must not dispatch an undo key.
func (d *decoder) read(b byte) byte {
	switch {
	case b == 3:
		return b
	case d.control:
		d.control = b != 7 && !(d.escape && b == '\\')
		d.escape = b == 27
	case b == 27:
		d.escape, d.csi, d.code = true, false, 0
	case d.escape:
		d.escape, d.csi = false, b == '[' || b == 'O'
		d.control = b == ']' || b == 'P' || b == '^' || b == '_' || b == 'X'
	case d.csi:
		if b >= '0' && b <= '9' {
			d.code = min(1000, d.code*10+int(b-'0'))
		} else if b >= 0x40 && b <= 0x7e {
			d.csi = false
			if b == '~' && (d.code == 200 || d.code == 201) {
				d.paste = d.code == 200
			}
			if !d.paste {
				if b == 'A' {
					return 'k'
				}
				if b == 'B' {
					return 'j'
				}
			}
		}
	case !d.paste:
		switch b {
		case 'j', 'k', 'u', 'q', 'r', '?', '\t':
			return b
		}
	}
	return 0
}

type dashboard struct {
	DashboardSnapshot
	mods     []TopAction
	selected int
	message  string
	focus    int
	offset   int
	help     bool
}

func (d *dashboard) update(s DashboardSnapshot) {
	var active TopAction
	if d.selected >= 0 && d.selected < len(d.mods) {
		active = d.mods[d.selected]
	}
	d.DashboardSnapshot = s
	prev := d.mods
	d.mods = prev[:0]
	for _, t := range s.Targets {
		for _, m := range t.Mods {
			d.mods = append(d.mods, TopAction{Target: t.ID, Mod: m})
		}
	}
	if len(d.mods) < len(prev) {
		clear(prev[len(d.mods):])
	}
	// A reorder or an external undo must never move selection to a different mod.
	if active != (TopAction{}) {
		d.selected = slices.Index(d.mods, active)
		if d.selected < 0 {
			d.message = "Selection removed. Use j/k to select."
		}
	}
}

func (d *dashboard) key(ctx context.Context, k byte, undo func(context.Context, TopAction) error) (refresh bool) {
	if k == '?' {
		d.help = !d.help
		return false
	}
	if d.help {
		return false
	}
	switch k {
	case 'j', 'k':
		d.message = ""
		if d.focus > 0 && d.focus != stack {
			if k == 'j' {
				d.offset++
			} else {
				d.offset = max(0, d.offset-1)
			}
			return false
		}
		n := len(d.mods)
		if n == 0 {
			return false
		}
		if k == 'j' {
			d.selected = (d.selected + 1) % n
		} else {
			d.selected = (max(d.selected, 0) + n - 1) % n
		}
	case 'u':
		if d.selected < 0 || d.selected >= len(d.mods) || undo == nil {
			return false
		}
		a := d.mods[d.selected]
		if err := undo(ctx, a); err != nil {
			d.message = "Undo failed: " + err.Error()
		} else {
			d.message = "Removed " + a.Mod + " from " + a.Target + ". Use j/k to select."
			d.selected = -1
		}
		return true
	case 'r':
		d.message = ""
		return true
	case '\t':
		d.message = ""
		d.focus = (d.focus + 1) % (bus + 1)
		d.offset = 0
	}
	return false
}

// Run uses a plain snapshot when either stream is redirected.
func (c TopController) Run(ctx context.Context, in *os.File, out io.Writer, once bool) error {
	if c.Snapshot == nil || out == nil {
		return errors.New("top requires a snapshot source and output")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if f, ok := out.(*os.File); !once && ok && in != nil && os.Getenv("TERM") != "dumb" {
		t, err := openTerminal(in, f)
		if err != nil {
			return err
		}
		if t != nil {
			return c.live(ctx, out, t)
		}
	}
	s, err := c.Snapshot(ctx)
	if err != nil {
		return err
	}
	var d dashboard
	d.update(s)
	var p painter
	p.layout(&d, -1, -1)
	for _, line := range p.next {
		if _, err := fmt.Fprintln(out, line.text); err != nil {
			return err
		}
	}
	return nil
}

const (
	enter         = "\x1b[?1049h\x1b[?25l\x1b[?2004h"
	restoreScreen = "\x1b[?2004l\x1b[?25h\x1b[?1049l"
	leave         = "\x1b[0m" + restoreScreen
)

func terminalSequence(out io.Writer, seq string) error {
	n, err := io.WriteString(out, seq)
	if err == nil && n != len(seq) {
		return io.ErrShortWrite
	}
	return err
}

func (c TopController) live(ctx context.Context, out io.Writer, term *terminal) (err error) {
	p := painter{noColor: os.Getenv("NO_COLOR") != ""}
	exit := leave
	if p.noColor {
		exit = restoreScreen
	}
	// Restore console modes even if the writer fails while leaving the
	// alternate screen. Keep VT output enabled until after that write.
	defer func() { err = errors.Join(err, term.restore()) }()
	defer func() { err = errors.Join(err, terminalSequence(out, exit)) }()
	if err := terminalSequence(out, enter); err != nil {
		return err
	}

	var d dashboard
	var next time.Time
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		w, h, err := term.size()
		if err != nil {
			return err
		}
		k, err := term.key()
		if err != nil {
			return err
		}
		if k == 'q' || k == 3 {
			return nil
		}
		// Never undo from a hidden, clipped or stale row during resize.
		if k == 'u' && (!p.visible || w != p.width || h != p.height) {
			k = 0
		}
		refresh := d.key(ctx, k, c.Undo) || !time.Now().Before(next)
		if refresh {
			poll, cancel := context.WithTimeout(ctx, 3*time.Second)
			s, err := c.Snapshot(poll)
			cancel()
			if err != nil {
				return err
			}
			d.update(s)
			next = time.Now().Add(time.Second)
		}
		if refresh || k != 0 || w != p.width || h != p.height {
			p.layout(&d, w, h)
			if err := p.flush(out, w, h); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
