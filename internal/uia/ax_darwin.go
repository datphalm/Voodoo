package uia

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"time"

	"voodoo/internal/graph"
)

//go:embed ax.js
var axScript string

func open(opts Options) (func(context.Context, context.Context) ([]graph.Node, error), func(), error) {
	if opts.HWND != 0 {
		return nil, nil, errors.New("macOS accessibility requires a PID instead of HWND")
	}
	life, close := context.WithCancel(context.Background())
	return func(ctx, stop context.Context) ([]graph.Node, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		defer context.AfterFunc(stop, cancel)()
		defer context.AfterFunc(life, cancel)()
		cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", axScript, strconv.FormatUint(uint64(opts.PID), 10), strconv.Itoa(opts.Depth), strconv.Itoa(opts.Limit))
		data, err := cmd.Output()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, fmt.Errorf("macOS System Events query failed. Check Accessibility and Automation permissions for the calling app in System Settings > Privacy & Security (%w)", err)
		}
		var nodes []graph.Node
		if len(data) > 16<<20 || json.Unmarshal(data, &nodes) != nil || len(nodes) > opts.Limit {
			return nil, errors.New("invalid accessibility response")
		}
		if len(nodes) == 0 && opts.PID != 0 {
			return nil, fmt.Errorf("no visible windows for PID %d", opts.PID)
		}
		for i := range nodes {
			n := &nodes[i]
			n.Kind, n.Provider = graph.UIA, opts.ID
			name, _ := json.Marshal(n.Name)
			n.Cells = []graph.StateCell{{Name: "name", Value: name}}
			n.Actions = []graph.ActionSpec{{Name: "inspect"}}
		}
		return nodes, nil
	}, close, nil
}
