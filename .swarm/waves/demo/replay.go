package main

import (
	"bytes"
	"encoding/json"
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
	initial, target := "100", "325"
	switch name {
	case "gfx":
		ref.Name = "pixel"
		initial, target = "[255,0,0,255]", "[0,255,0,255]"
	case "vm":
		ref.Node = "player"
		ref.Name = "score"
	case "native":
		ref.Name = "score"
	case "net":
		ref.Name = "rules"
		initial, target = "[]", ""
	}
	peers := make(map[string]int)
	observe := func(phase string, applied bool) ([]byte, error) {
		cell, err := c.host.Read(c.ctx, ref)
		if err != nil {
			return nil, err
		}
		fmt.Printf("%s %s.%s = %s\n", phase, ref.Node, ref.Name, cell.Value)
		expected := initial
		if applied {
			expected = target
		}
		if expected != "" && string(cell.Value) != expected {
			return nil, fmt.Errorf("%s: expected %s.%s = %s", phase, ref.Node, ref.Name, expected)
		}
		if name == "net" {
			err = c.checkEchoes(peers, applied)
		}
		return cell.Value, err
	}
	before, err := observe("Before", false)
	if err != nil {
		return err
	}
	effect, err := c.invoke("recipe.apply", args{"toml": string(doc)})
	if err != nil {
		return err
	}
	active, err := observe("Applied", true)
	if err != nil {
		return err
	}
	if err = c.rollback(effect); err != nil {
		return err
	}
	restored, err := observe("Restored", false)
	if err != nil {
		return err
	}
	if !bytes.Equal(before, restored) || bytes.Equal(before, active) {
		return errors.New("example must change the live cell and restore its exact value")
	}
	return nil
}

// The checked-in loopback example must change all four real echoes and
// restore passthrough on the same clients. A rule readback alone is insufficient.
func (c client) checkEchoes(peers map[string]int, applied bool) error {
	const original = `{"message":"hello"}`
	want := original
	if applied {
		want = `{"message":"hello from VDP"}`
	}
	effect, err := c.invoke("batch", args{"body": original})
	if err != nil {
		return err
	}
	var rows []struct {
		Backend, Protocol, Original, Sent, Received string
		PID                                         int
		Changed                                     bool
	}
	if err := json.Unmarshal(effect.Value, &rows); err != nil {
		return err
	}
	missing := map[string]bool{"schannel/http": true, "schannel/ws": true, "openssl/http": true, "openssl/ws": true}
	for _, row := range rows {
		key := row.Backend + "/" + row.Protocol
		if !missing[key] || row.PID < 2 || peers[key] != 0 && peers[key] != row.PID ||
			row.Original != original || row.Changed != applied || row.Sent != want || row.Received != want {
			return fmt.Errorf("unexpected replay echo for %s (PID %d)", key, row.PID)
		}
		peers[key] = row.PID
		delete(missing, key)
	}
	if len(missing) != 0 {
		return errors.New("incomplete loopback replay")
	}
	return nil
}
