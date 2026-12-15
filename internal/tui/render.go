package tui

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	targets = iota + 1
	watches
	stack
	bus
)

const (
	title    = "\x1b[1;96m"
	heading  = "\x1b[1;94m"
	selected = "\x1b[1;30;103m"
	muted    = "\x1b[90m"
)

type line struct{ style, text string }

type painter struct {
	prev, next    []line
	buf, row      []byte
	width, height int
	visible       bool
	noColor       bool
}

// Bound even wide glyphs to one row. Terminal controls and bidi overrides from
// provider names, bus topics or error messages must never reach the terminal.
func clip(s string, width int) (string, bool) {
	clean := true
	clipped := false
	for i, r := range s {
		width--
		if r >= 128 {
			width--
		}
		if width < 0 {
			s = s[:i]
			clipped = true
			break
		}
		if r < 32 || r >= 127 && (r == utf8.RuneError || !unicode.IsPrint(r)) {
			clean = false
		}
	}
	if !clean {
		s = strings.Map(func(r rune) rune {
			if r == utf8.RuneError || !unicode.IsPrint(r) {
				return '?'
			}
			return r
		}, s)
	}
	return s, clean && !clipped
}

func (p *painter) layout(d *dashboard, w, h int) {
	p.next = p.next[:0]
	p.visible = false
	plain := w < 0
	if plain {
		w, h = 4097, 1<<20
	}
	add := func(style, s string) bool {
		if len(p.next) >= h {
			return false
		}
		text, ok := clip(s, max(0, w-1))
		p.next = append(p.next, line{style, text})
		return ok
	}
	if w < 34 || h < 11 {
		add(title, "q quit  top")
		add(muted, "Resize to 34 x 11")
		add("", fmt.Sprintf("%d targets  %d mods", len(d.Targets), len(d.mods)))
		return
	}
	if d.help {
		add(title, "VOODOO   /   KEYS")
		add("", "Tab        Cycle panels")
		add("", "j/k        Select or scroll")
		add("", "Down/Up    Same as j/k")
		add("", "u          Undo selected mod")
		add(muted, "           Full row required")
		add("", "r          Refresh now")
		add("", "q, Ctrl+C  Quit")
		add(title, "?          Return to dashboard")
		return
	}
	if plain {
		add(title, "VOODOO   /   TOP")
	} else {
		add(title, "VOODOO   /   TOP     ? help")
	}
	p.row = append(p.row[:0], d.Latency.Round(time.Microsecond).String()...)
	p.row = append(p.row, " latency   "...)
	p.row = strconv.AppendInt(p.row, int64(d.Handles), 10)
	p.row = append(p.row, " handles   "...)
	p.row = strconv.AppendInt(p.row, int64(d.Goroutines), 10)
	p.row = append(p.row, " goroutines"...)
	add("", string(p.row))
	names := [...]string{"", "TARGETS / VDP", "WATCH", "MOD STACK", "BUS"}
	empty := [...]string{"", "  No targets. Run voodoo scan", "  No active watches", "  No mods to undo", "  Waiting for events"}
	count := [...]int{0, len(d.Targets), len(d.Watches), len(d.mods), len(d.Events)}
	rows := [bus + 1]int{}
	if plain {
		rows = count
		rows[bus] = min(12, count[bus])
	} else if d.focus != 0 {
		rows[d.focus] = h - 4
	} else {
		rows = [bus + 1]int{0, 1, 1, 1, 1}
		for free := h - 11; free > 0; {
			before := free
			for i := bus; i > 0 && free > 0; i-- {
				if rows[i] < count[i] {
					rows[i]++
					free--
				}
			}
			if before == free {
				break
			}
		}
	}
	for i := targets; i <= bus; i++ {
		if d.focus != 0 && d.focus != i {
			continue
		}
		n := count[i]
		last := max(0, n-rows[i])
		start := 0
		if i == stack {
			start = min(last, max(0, d.selected-rows[i]/2))
		} else if d.focus == i {
			d.offset = min(last, d.offset)
			start = d.offset
		} else if i == bus {
			start = last
		}
		end := min(n, start+rows[i])
		p.row = append(p.row[:0], names[i]...)
		p.row = append(p.row, "   "...)
		if last > 0 {
			p.row = strconv.AppendInt(p.row, int64(start+1), 10)
			p.row = append(p.row, '-')
			p.row = strconv.AppendInt(p.row, int64(end), 10)
			p.row = append(p.row, " / "...)
		}
		p.row = strconv.AppendInt(p.row, int64(n), 10)
		add(heading, string(p.row))
		if n == 0 {
			add(muted, empty[i])
		}
		for j := start; j < end; j++ {
			switch i {
			case targets:
				t := d.Targets[j]
				p.row = append(p.row[:0], "  "...)
				p.row = append(p.row, t.ID...)
				if t.PID > 0 {
					p.row = append(p.row, "   PID "...)
					p.row = strconv.AppendInt(p.row, int64(t.PID), 10)
				}
				if len(t.Drivers) > 0 {
					p.row = append(p.row, "   "...)
					for k, drv := range t.Drivers {
						if k > 0 {
							p.row = append(p.row, ", "...)
						}
						p.row = append(p.row, drv...)
						for _, mod := range t.DriverMods {
							if mod.Driver == drv && mod.Backend != "" && mod.Backend != drv {
								p.row = append(p.row, '/')
								p.row = append(p.row, mod.Backend...)
								break
							}
						}
					}
				}
				add("", string(p.row))
			case watches:
				s := d.Watches[j]
				p.row = append(p.row[:0], "  "...)
				p.row = append(p.row, s.Rule.Target...)
				p.row = append(p.row, "   "...)
				p.row = append(p.row, s.Status...)
				p.row = append(p.row, "   #"...)
				p.row = strconv.AppendUint(p.row, s.Generation, 10)
				if s.LastError != "" {
					p.row = append(p.row, "   "...)
					p.row = append(p.row, s.LastError...)
				}
				add("", string(p.row))
			case stack:
				a := d.mods[j]
				p.row = p.row[:0]
				highlight := !plain && j == d.selected
				if highlight {
					p.row = append(p.row, "> "...)
				} else {
					p.row = append(p.row, "  "...)
				}
				p.row = append(p.row, a.Mod...)
				p.row = append(p.row, "   @ "...)
				p.row = append(p.row, a.Target...)
				if highlight {
					p.visible = add(selected, string(p.row)) && a.Mod != "" && a.Target != ""
				} else {
					add("", string(p.row))
				}
			case bus:
				e := d.Events[j]
				p.row = append(p.row[:0], "  #"...)
				p.row = strconv.AppendUint(p.row, e.Sequence, 10)
				p.row = append(p.row, "   "...)
				p.row = append(p.row, e.Topic...)
				if e.Node != "" {
					p.row = append(p.row, "   "...)
					p.row = append(p.row, e.Node...)
				}
				if e.Cell != "" {
					p.row = append(p.row, '.')
					p.row = append(p.row, e.Cell...)
				}
				if len(e.Data) > 0 {
					p.row = append(p.row, "   "...)
					p.row = strconv.AppendInt(p.row, int64(len(e.Data)), 10)
					p.row = append(p.row, " B"...)
				}
				add("", string(p.row))
			}
		}
	}
	if !plain {
		switch {
		case d.message != "":
			add(title, d.message)
		case w < 55 && p.visible:
			add(muted, "q quit  Tab panels  j/k  u undo")
		case w < 55 && (d.focus == 0 || d.focus == stack) && len(d.mods) > 0 && d.selected >= 0:
			add(muted, "q quit  Tab panels  undo hidden")
		case w < 55:
			add(muted, "q quit  Tab panels  r refresh")
		case p.visible:
			add(muted, "q quit   j/k select   u undo   tab panels   r refresh")
		case (d.focus == 0 || d.focus == stack) && len(d.mods) > 0 && d.selected >= 0:
			add(muted, "q quit   j/k select   undo hidden")
		case d.focus == 0 || d.focus == stack:
			add(muted, "q quit   j/k select   tab panels   r refresh")
		default:
			add(muted, "q quit   j/k scroll   tab panels   r refresh")
		}
	}
}

func (p *painter) flush(out io.Writer, w, h int) error {
	buf := p.buf[:0]
	if p.width != w || p.height != h {
		buf = append(buf, "\x1b[2J"...)
		clear(p.prev)
		p.prev = p.prev[:0]
	}
	for i := 0; i < max(len(p.prev), len(p.next)); i++ {
		var l line
		if i < len(p.next) {
			l = p.next[i]
		}
		if i < len(p.prev) && p.prev[i] == l {
			continue
		}
		buf = append(buf, "\x1b["...)
		buf = strconv.AppendInt(buf, int64(i+1), 10)
		buf = append(buf, ";1H"...)
		if !p.noColor {
			buf = append(buf, l.style...)
		}
		buf = append(buf, l.text...)
		if !p.noColor {
			buf = append(buf, "\x1b[0m"...)
		}
		buf = append(buf, "\x1b[K"...)
	}
	if len(buf) > 0 {
		n, err := out.Write(buf)
		if err != nil {
			return err
		}
		if n != len(buf) {
			return io.ErrShortWrite
		}
	}
	p.width, p.height = w, h
	p.buf = buf
	clear(p.prev)
	p.prev, p.next = p.next, p.prev[:0]
	return nil
}
