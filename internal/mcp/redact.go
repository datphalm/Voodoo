package mcp

import (
	"bytes"
	"encoding/hex"
	"encoding/json"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/sandbox"
	"voodoo/internal/target"
)

// Driver diagnostics can contain private data even without credential-like
// names. Keep the public cell schema and its revision for graph consumers.
func driverGraph(data json.RawMessage) ([]graph.Node, error) {
	var nodes []graph.Node
	if err := json.Unmarshal(data, &nodes); err != nil {
		return nil, err
	}
	nodes = graph.PublicDriverNodes(nodes)
	for _, n := range nodes {
		if n.Kind != graph.VDP {
			continue
		}
		for i, cell := range n.Cells {
			switch n.Provider + "." + cell.Name {
			case "native.address", "net.clients", "net.server", "net.rules", "net.trace", "vm.evidence":
				n.Cells[i].Value = json.RawMessage(`"[redacted]"`)
			}
		}
	}
	return nodes, nil
}

// Chromium's tab selector looks like a secret to the general scrubber.
// Restore it only from the driver's typed result at the exact CDP fields.
// In particular a page can return arbitrary nested objects named page or id.
func redactedResult(result any) ([]byte, error) {
	raw, err := sandbox.Doctor(result)
	if err != nil {
		return nil, err
	}
	switch result.(type) {
	case *target.AttachResult, *target.InspectResult, *target.EvalResult, *modpkg.HealReport, *target.InjectResult, *modpkg.ApplyResult:
	default:
		return raw, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if doc == nil {
		return raw, nil
	}

	page := func(dst any, t target.CDPTarget) {
		if t.Type == "page" || t.Type == "webview" {
			restoreTabID(dst, "id", t.ID)
		}
	}
	pages := func(dst any, targets []target.CDPTarget) {
		items, _ := dst.([]any)
		if len(items) != len(targets) {
			return
		}
		for i, t := range targets {
			page(items[i], t)
		}
	}
	injection := func(dst any, r *target.InjectResult) {
		m, _ := dst.(map[string]any)
		items, _ := m["pages"].([]any)
		if r == nil || len(items) != len(r.Pages) {
			return
		}
		for i, p := range r.Pages {
			restoreTabID(items[i], "targetId", p.TargetID)
		}
	}
	switch r := result.(type) {
	case *target.AttachResult:
		pages(doc["targets"], r.Targets)
	case *target.InspectResult:
		page(doc["page"], r.Page)
		pages(doc["otherPages"], r.OtherPages)
	case *target.EvalResult:
		page(doc["page"], r.Page)
	case *modpkg.HealReport:
		page(doc["page"], r.Page)
	case *target.InjectResult:
		injection(doc, r)
	case *modpkg.ApplyResult:
		if targets, ok := doc["targets"].([]any); ok && len(targets) == len(r.Targets) {
			for i, t := range r.Targets {
				injection(targets[i], t)
			}
		}
	}
	return json.Marshal(doc)
}

func restoreTabID(dst any, key, id string) {
	if len(id) != 32 {
		return
	}
	var decoded [16]byte
	if _, err := hex.Decode(decoded[:], []byte(id)); err != nil {
		return
	}
	if m, ok := dst.(map[string]any); ok {
		m[key] = id
	}
}
