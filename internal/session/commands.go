package session

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"voodoo/internal/graph"
	"voodoo/internal/uia"
)

type commandFeed struct {
	owner  string
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// Only the final line of a single, explicitly selected value cell is parsed.
// Never forward a document, title or unrecognized input to page code.
func commandLine(text string) string {
	text = strings.TrimRight(text, "\r\n")
	if i := strings.LastIndexAny(text, "\r\n"); i >= 0 {
		text = text[i+1:]
	}
	return strings.ToLower(strings.TrimSpace(text))
}

func sceneCommand(text string) string {
	// Explicit drawing mode transmits exactly 49 pixel states. Refuse
	// incomplete drawings, extra prose and any other characters.
	if strings.HasPrefix(text, "draw") {
		if len(text) > 72 {
			return ""
		}
		// RichEdit reports bare CR through UI Automation.
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		if len(lines) != 8 || lines[0] != "draw" {
			return ""
		}
		for _, row := range lines[1:] {
			if len(row) != 7 || strings.Trim(row, ".#") != "" {
				return ""
			}
		}
		mask := strings.Join(lines[1:], "")
		if !strings.Contains(mask, "#") {
			return ""
		}
		return "draw:" + mask
	}
	switch word := commandLine(text); word {
	case "wire", "dust", "heart", "voodoo", "home":
		return word
	}
	return ""
}

func runnerCommand(text string) string {
	text = commandLine(text)
	switch text {
	case "night", "bird", "rewind":
		return text
	}
	name, arg, ok := strings.Cut(text, " ")
	if !ok || len(arg) > 8 {
		return ""
	}
	if name == "speed" {
		if !strings.HasSuffix(arg, "x") {
			return ""
		}
		arg = strings.TrimSuffix(arg, "x")
	} else if name != "gravity" {
		return ""
	}
	if arg == "" || arg[0] == '.' || arg[len(arg)-1] == '.' || strings.Trim(arg, "0123456789.") != "" {
		return ""
	}
	n, err := strconv.ParseFloat(arg, 64)
	if err != nil || name == "speed" && (n < .25 || n > 4) || name == "gravity" && (n < .2 || n > 2) {
		return ""
	}
	return text
}

func (w *workspace) startCommands(ctx context.Context, r Request) (any, error) {
	// Keep the recognized vocabulary, destination and owning mod together.
	// A page cannot request a different topic or supply its own dictionary.
	owner, topic, parse := "dino-multiverse", "runner.command", runnerCommand
	switch r.Name {
	case "", "runner":
	case "scene":
		if r.HWND == 0 || r.Target != "chrome:isolated" {
			return nil, errors.New("scene commands need a window handle and isolated Chrome")
		}
		owner, topic, parse = "scene-director", "scene.command", sceneCommand
	default:
		return nil, errors.New("unknown command set")
	}
	if r.PID < 2 || r.Action != "values" || w.page == nil || r.Tab != w.page.Target.ID || w.packages[owner] == nil || w.commands != nil || !strings.HasPrefix(string(r.Node), "uia/") {
		return nil, errors.New("apply " + owner + " to this tab and select one authorized UIA value cell")
	}
	p, err := uia.New(ctx, uia.Options{PID: r.PID, HWND: r.HWND, Depth: 12, Limit: 512, ReadValues: true})
	if err != nil {
		return nil, err
	}
	ref := graph.CellRef{Node: graph.NodeID(strings.TrimPrefix(string(r.Node), "uia/")), Name: "value"}
	if _, err := p.Read(ctx, ref); err != nil {
		return nil, errors.Join(err, p.Close())
	}
	life, cancel := context.WithCancel(w.ctx)
	ch, err := p.Subscribe(life, graph.Subscription{Cells: []graph.CellRef{ref}})
	if err != nil {
		cancel()
		return nil, errors.Join(err, p.Close())
	}
	f := &commandFeed{owner: owner, cancel: cancel, done: make(chan struct{})}
	w.commands = f
	go func() {
		defer close(f.done)
		defer func() { f.err = p.Close() }()
		var last string
		var lastLine int
		for {
			select {
			case <-life.Done():
				return
			case e, ok := <-ch:
				if !ok {
					return
				}
				if e.Diff == nil {
					continue
				}
				for _, n := range e.Diff.Updated {
					if n.ID != ref.Node {
						continue
					}
					for _, c := range n.Cells {
						if c.Name == ref.Name {
							var text string
							if len(c.Value) > 16<<10 || json.Unmarshal(c.Value, &text) != nil {
								continue
							}
							text = strings.TrimRight(text, "\r\n")
							line := strings.LastIndexAny(text, "\r\n")
							cmd := parse(text)
							if cmd == last && line == lastLine {
								continue
							}
							last, lastLine = cmd, line
							if cmd != "" {
								if err := w.publish(life, topic, raw(cmd)); err != nil {
									w.report(err)
								}
							}
						}
					}
				}
			}
		}
	}()
	return map[string]any{"listening": true, "node": r.Node, "pid": r.PID}, nil
}

func (w *workspace) stopCommands() error {
	if f := w.commands; f != nil {
		f.cancel()
		<-f.done
		w.commands = nil
		return f.err
	}
	return nil
}
