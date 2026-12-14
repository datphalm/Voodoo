package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"voodoo/internal/graph"
)

// Read the affected live cell, and for TLS also send the same request over
// four persistent connections. Compare the state before and after undo.
func (c client) replay(name, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	doc, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return err
	}
	if len(doc) > 65536 {
		return errors.New("recipe exceeds 64 KiB")
	}
	fmt.Println("Replaying", path)
	if name == "net" {
		err = c.read("server")
	} else {
		err = c.read("pid")
	}
	if err != nil {
		return err
	}
	ref := graph.CellRef{Node: c.node}
	switch name {
	case "gfx":
		ref.Name = "pixel"
	case "vm":
		ref.Node = "player"
		ref.Name = "score"
	case "native":
		ref.Name = "score"
	case "net":
		ref.Name = "rules"
	}
	observe := func(phase string) ([]byte, error) {
		cell, err := c.host.Read(c.ctx, ref)
		if err != nil {
			return nil, err
		}
		fmt.Printf("%s %s.%s = %s\n", phase, ref.Node, ref.Name, cell.Value)
		if name == "net" {
			_, err = c.invoke("batch", args{"body": "{\"message\":\"hello\"}"})
		}
		return cell.Value, err
	}
	before, err := observe("Before")
	if err != nil {
		return err
	}
	effect, err := c.invoke("recipe.apply", args{"toml": string(doc)})
	if err != nil {
		return err
	}
	active, err := observe("Applied")
	if err != nil {
		return err
	}
	if err = c.rollback(effect); err != nil {
		return err
	}
	restored, err := observe("Restored")
	if err != nil {
		return err
	}
	if !bytes.Equal(before, restored) || bytes.Equal(before, active) {
		return errors.New("example must change the live cell and restore its exact value")
	}
	return nil
}
