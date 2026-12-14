package android

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
)

type checkpoint struct {
	Address  string       `json:"address"`
	Serial   string       `json:"serial"`
	Package  string       `json:"package"`
	Node     graph.NodeID `json:"node"`
	Parent   graph.NodeID `json:"parent"`
	Role     string       `json:"role"`
	Before   *bool        `json:"before"`
	Expected *bool        `json:"expected"`
}

func (d *Driver) prepare(ctx context.Context, r *receipt) error {
	if os.Getenv("VOODOO_VDP_OWNED") != "1" {
		return nil
	}
	// One durable baseline per control. Replaying several dependent toggles
	// independently after a partial recovery would undo the wrong transition.
	for _, previous := range d.pending {
		if previous.node == r.node {
			if previous.parent != r.parent || previous.role != r.role {
				return errors.New("android: control identity changed")
			}
			return nil
		}
	}
	expected := !r.before
	data, _ := json.Marshal(checkpoint{d.address, d.serial, d.pkg, r.node, r.parent, r.role, &r.before, &expected})
	r.claim = rand.Text()
	return journal.Default().Claim(ctx, journal.ResourceClaim{ID: r.claim, Kind: "android", Receipt: data})
}

func Recover(ctx context.Context, data json.RawMessage) error {
	var c checkpoint
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if len(data) > 2048 || !json.Valid(data) || dec.Decode(&c) != nil ||
		c.Before == nil || c.Expected == nil || *c.Before == *c.Expected ||
		!strings.HasPrefix(string(c.Node), "ui/") || !resourceName.MatchString(string(c.Node[3:])) ||
		c.Parent == "" || len(c.Parent) > 160 || c.Role != "checkbox" && c.Role != "switch" && c.Role != "togglebutton" {
		return errors.New("android: invalid recovery receipt")
	}
	d, err := New(c.Address, c.Serial, c.Package, true)
	if err != nil {
		return err
	}
	if _, err = d.devices(ctx); err != nil {
		return err
	}
	return d.restoreControl(ctx, receipt{node: c.Node, parent: c.Parent, role: c.Role, before: *c.Before})
}
