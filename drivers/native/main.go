// voodoo-driver-native serves a single disposable, cooperative Windows fixture.
package main

import (
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	kit "voodoo/drivers/internal/driverkit"
	sdk "voodoo/sdk/vdp/go"
)

type object = kit.Object
type native struct {
	child  *kit.Child
	launch *kit.LaunchOptions
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--mcp" {
		if err := runScannerMCP(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	launch := kit.LaunchFlags()
	flag.Parse()
	if flag.NArg() != 0 || launch.Validate() != nil {
		fmt.Fprintln(os.Stderr, "launch requires an approved host executable and its SHA-256")
		os.Exit(2)
	}
	kit.Main("native", &native{launch: launch}, true)
}

func (d *native) Close() error { return errors.Join(d.child.Close(), d.launch.Close()) }

func (d *native) start(dir string) (*kit.Child, error) {
	if d.launch.Enabled() {
		return d.launch.StartPlugin(dir, "voodoo-native-rt.dll")
	}
	cmd := exec.Command(filepath.Join(dir, "native-fixture.exe"))
	cmd.Dir = dir
	return kit.Launch(cmd)
}

func (d *native) call(line string) (object, error) {
	if d.child == nil {
		dir, err := kit.FixtureDir()
		if err != nil {
			return nil, err
		}
		d.child, err = d.start(dir)
		if err != nil {
			return nil, err
		}
		p, err := d.child.Call("ping")
		if err != nil {
			return nil, err
		}
		if p["pid"] != float64(d.child.PID()) {
			return nil, errors.Join(errors.New("fixture identity mismatch"), d.child.Close())
		}
	}
	return d.child.Call(line)
}

func (d *native) Snapshot() ([]kit.Node, error) {
	if d.launch.Enabled() {
		state, err := d.call("state")
		if err != nil {
			return nil, err
		}
		if _, ok := int32Value(state["score"]); !ok || state["pid"] != float64(d.child.PID()) {
			return nil, errors.New("invalid extension state")
		}
		return []kit.Node{{ID: "fixture", Name: "Host score", Role: "fixture",
			Cells:    object{"pid": state["pid"], "handles": state["handles"], "score": state["score"]},
			Writable: []string{"score"}}}, nil
	}
	cells := object{}
	for _, cmd := range []string{"ping", "state", "patch", "time", "input"} {
		reply, err := d.call(cmd)
		if err != nil {
			// GetCursorPos can fail on a locked desktop. Other cells remain usable.
			if cmd == "input" && strings.Contains(err.Error(), "GetCursorPos failed") {
				cells["input"] = object{"available": false, "error": err.Error()}
				continue
			}
			return nil, err
		}
		switch cmd {
		case "ping":
			cells["pid"], cells["handles"] = reply["pid"], reply["handles"]
		case "state":
			cells["score"], cells["address"] = reply["score"], reply["address"]
		case "patch":
			cells["patch"], cells["value"], cells["guarded"] = reply["mode"], reply["value"], reply["guarded"]
			cells["walRecords"] = reply["walRecords"]
		case "time":
			cells["scale"], cells["paused"], cells["time"] = reply["scale"], reply["paused"], reply
		case "input":
			cells["input"] = reply
		}
	}
	return []kit.Node{{ID: "fixture", Name: "Native fixture", Role: "fixture", Cells: cells,
		Writable:   []string{"patch", "score", "scale", "paused"},
		Actions:    []string{"input", "sleep", "step", "fault", "scan", "scan.verify", "recipe.export", "recipe.apply"},
		Reversible: []string{"recipe.apply"}}}, nil
}

func int32Value(v any) (int, bool) {
	n, ok := v.(float64)
	return int(n), ok && n >= math.MinInt32 && n <= math.MaxInt32 && math.Trunc(n) == n
}

func command(name string, v any) (string, error) {
	switch name {
	case "patch":
		if v == float64(0) {
			return "patch 0", nil
		}
		if v == float64(1) {
			return "patch 1", nil
		}
	case "score":
		if n, ok := int32Value(v); ok {
			return "state " + strconv.Itoa(n), nil
		}
	case "scale":
		if n, ok := v.(float64); ok && n >= 0.25 && n <= 4 {
			return "scale " + strconv.FormatFloat(n, 'f', -1, 64), nil
		}
	case "paused":
		if v == true {
			return "pause 1", nil
		}
		if v == false {
			return "pause 0", nil
		}
	}
	return "", sdk.Invalid
}

func (d *native) Write(s *kit.Session, node, name string, value any) (object, error) {
	if node != "fixture" || d.launch.Enabled() && name != "score" {
		return nil, sdk.Invalid
	}
	if _, err := command(name, value); err != nil {
		return nil, err
	}
	query, key := "time", name
	switch name {
	case "patch":
		query, key = "patch", "mode"
	case "score":
		query = "state"
	}
	get := func() (any, error) {
		reply, err := d.call(query)
		return reply[key], err
	}
	set := func(v any) error {
		line, err := command(name, v)
		if err != nil {
			return err
		}
		reply, err := d.call(line)
		if err == nil && reply[key] != v {
			return errors.New("fixture failed to confirm " + name)
		}
		if err == nil {
			switch name {
			case "patch":
				s.Touch(node, "value", "guarded", "walRecords")
			case "scale", "paused":
				s.Touch(node, "time")
			}
		}
		return err
	}
	return s.Assign(node, name, value, get, set)
}

func (d *native) recipe(s *kit.Session, name string, args object) (object, error) {
	score, ok := int32Value(args["score"])
	if name == "recipe.export" {
		if !ok || len(args) != 1 {
			return nil, sdk.Invalid
		}
		sig, err := d.call("signature")
		if err != nil {
			return nil, err
		}
		pattern, _ := sig["pattern"].(string)
		if sig["verified"] != true {
			return nil, errors.New("unverified score chain")
		}
		recipe, err := exportRecipe(pattern, score)
		return kit.Value(recipe), err
	}
	pattern, _ := args["pattern"].(string)
	if text, has := args["toml"].(string); has && len(args) == 1 {
		var err error
		pattern, score, err = parseRecipe(text)
		if err != nil {
			return nil, err
		}
	} else if !ok || len(args) != 2 || pattern != scoreSignature {
		return nil, sdk.Invalid
	}
	sig, err := d.call("verify " + pattern)
	if err != nil {
		return nil, err
	}
	if sig["verified"] != true || sig["pattern"] != pattern || sig["matches"] != float64(1) {
		return nil, errors.New("ambiguous score chain")
	}
	return d.Write(s, "fixture", "score", float64(score))
}

func (d *native) Invoke(s *kit.Session, node, name string, args object) (object, error) {
	if node != "fixture" || d.launch.Enabled() {
		return nil, sdk.Invalid
	}
	var line string
	switch name {
	case "recipe.export", "recipe.apply":
		return d.recipe(s, name, args)
	case "scan.verify", "signature": // Original VDP spelling retained for Wave 1 callers.
		if len(args) == 0 {
			line = "signature"
		}
	case "scan":
		mode, _ := args["mode"].(string)
		switch mode {
		case "exact":
			if n, ok := int32Value(args["value"]); ok && len(args) == 2 {
				line = "scan exact " + strconv.Itoa(n)
			}
		case "changed", "unchanged", "increased", "decreased":
			if len(args) == 1 {
				line = "scan " + mode
			}
		}
	case "input":
		event, _ := args["event"].(string)
		if len(args) == 1 && (event == "keydown" || event == "keyup" || event == "click" || event == "reset") {
			line = "input " + event
		}
	case "step", "sleep":
		n, ok := int32Value(args["ms"])
		if !ok || len(args) != 1 || n < 1 || n > 3600000 || name == "sleep" && n > 1000 {
			return nil, sdk.Invalid
		}
		now, err := d.call("time")
		if err != nil {
			return nil, err
		}
		if now["paused"] == (name == "step") {
			line = name + " " + strconv.Itoa(n)
		}
	case "fault":
		kind, _ := args["kind"].(string)
		if len(args) == 1 && (kind == "access" || kind == "illegal") {
			line = "fault " + kind
		}
	}
	if line == "" {
		return nil, sdk.Invalid
	}
	reply, err := d.call(line)
	if err != nil {
		return nil, err
	}
	switch name {
	case "fault":
		if reply["recovered"] != true || reply["bytesRestored"] != true {
			return nil, errors.New("failed to recover fixture")
		}
		s.Touch(node, "walRecords")
		err = s.Emit(node, "patch", "native.rollback", reply)
	case "input":
		s.Touch(node, "input")
		err = s.Emit(node, "input", "native.input", reply)
	case "step", "sleep":
		s.Touch(node, "time")
	}
	return kit.Value(reply), err
}
