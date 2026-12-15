// Command demo launches one local driver via the repository's VDP host.
// Run from the checkout root after running the driver's build.ps1.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
)

type client struct {
	host       *vdp.Client
	ctx        context.Context
	node       graph.NodeID
	exportOnly bool
}

type args = map[string]any

func (c client) read(name string) error {
	cell, err := c.host.Read(c.ctx, graph.CellRef{Node: c.node, Name: name})
	if err == nil && !c.exportOnly {
		fmt.Printf("%s.%s = %s (revision %d)\n", c.node, name, cell.Value, cell.Revision)
	}
	return err
}
func (c client) invoke(name string, params args) (graph.Effect, error) {
	b, err := json.Marshal(params)
	if err != nil {
		return graph.Effect{}, err
	}
	effect, err := c.host.Invoke(c.ctx, graph.Action{Node: c.node, Name: name, Args: b})
	if err == nil {
		var document string
		if name == "recipe.export" && json.Unmarshal(effect.Value, &document) == nil {
			fmt.Print(document)
		} else if !c.exportOnly {
			fmt.Printf("%s %s\n", name, effect.Value)
		}
	}
	return effect, err
}
func (c client) write(name string, val any) (graph.Effect, error) {
	b, err := json.Marshal(val)
	if err != nil {
		return graph.Effect{}, err
	}
	return c.host.Write(c.ctx, graph.Write{Cell: graph.CellRef{Node: c.node, Name: name}, Value: b})
}
func (c client) rollback(effect graph.Effect) error {
	if effect.UndoID == "" {
		return errors.New("no undo receipt")
	}
	if err := c.host.Rollback(c.ctx, effect.UndoID); err != nil {
		return err
	}
	if !c.exportOnly {
		fmt.Println("Rolled back", effect.UndoID)
	}
	return nil
}

func native(c client) error {
	if err := c.read("pid"); err != nil {
		return err
	}
	if err := c.read("value"); err != nil {
		return err
	}
	patch, err := c.write("patch", 1)
	if err != nil {
		return err
	}
	if err = c.read("value"); err != nil {
		return err
	}
	if _, err = c.invoke("fault", args{"kind": "illegal"}); err != nil {
		return err
	}
	if err = c.rollback(patch); err != nil {
		return err
	}
	if err = c.read("value"); err != nil {
		return err
	}
	if _, err = c.invoke("scan", args{"mode": "exact", "value": 100}); err != nil {
		return err
	}
	doc, err := c.invoke("recipe.export", args{"score": 325})
	if err != nil {
		return err
	}
	var text string
	if err = json.Unmarshal(doc.Value, &text); err != nil {
		return err
	}
	change, err := c.invoke("recipe.apply", args{"toml": text})
	if err != nil {
		return err
	}
	if err = c.read("score"); err != nil {
		return err
	}
	if err = c.rollback(change); err != nil {
		return err
	}
	return c.read("score")
}

func run(argv []string) (err error) {
	if len(argv) >= 1 && argv[0] == "--stdio" {
		if len(argv) > 2 || len(argv) == 2 && argv[1] != "--events" {
			return errors.New("usage: demo --stdio [--events]")
		}
		return serveLamp(os.Stdin, os.Stdout, len(argv) == 2)
	}
	mode := "demo"
	if len(argv) > 0 && (argv[0] == "-export" || argv[0] == "-replay") {
		mode, argv = argv[0], argv[1:]
	}
	if len(argv) < 1 {
		return errors.New("usage: demo --stdio or demo [-export|-replay] native|net|gfx BACKEND|vm BACKEND")
	}
	name, node := argv[0], "fixture"
	var options []string
	var demo func(client) error
	switch name {
	case "net":
		if len(argv) != 1 {
			return errors.New("usage: demo net")
		}
		node = "loopback"
		demo = network
	case "vm":
		if len(argv) != 2 {
			return errors.New("usage: demo vm jvm|python|dotnet|unreal|unity")
		}
		switch argv[1] {
		case "jvm", "python", "dotnet", "unreal", "unity":
		default:
			return errors.New("unknown VM backend")
		}
		node = "root"
		options = []string{"-backend", argv[1]}
		demo = func(c client) error { return managed(c, argv[1]) }
	case "gfx":
		if len(argv) != 2 || green[argv[1]] == "" {
			return errors.New("usage: demo gfx dx11|dx12|vulkan|opengl")
		}
		node = "pipeline"
		options = []string{"-backend", argv[1]}
		demo = func(c client) error { return graphics(c, green[argv[1]]) }
	case "native":
		if len(argv) != 1 {
			return errors.New("usage: demo native")
		}
		demo = native
	default:
		return errors.New("unknown driver")
	}
	path, err := filepath.Abs(filepath.Join("drivers", name, "voodoo-driver-"+name+".exe"))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	host, err := vdp.Start(ctx, path, options...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, host.Close()) }()
	if host.ID() != name {
		return errors.New("unexpected provider")
	}
	c := client{host: host, ctx: ctx, node: graph.NodeID(node), exportOnly: mode == "-export"}
	if mode == "-replay" {
		// Only validated command-line identifiers choose the example and
		// driver. No executable or flag is derived from the document.
		path := filepath.Join("examples", "drivers", "recipes", strings.Join(argv, "-"), "mod.toml")
		return c.replay(name, path)
	}
	return demo(c)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
