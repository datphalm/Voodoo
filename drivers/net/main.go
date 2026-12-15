// voodoo-driver-net traces only its own disposable, certificate-pinned echo
// clients. VDP exposes no endpoint, certificate, PID or raw frame arguments.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"

	kit "voodoo/drivers/internal/driverkit"
	sdk "voodoo/sdk/vdp/go"
)

type network struct {
	loop    loopback
	h2      h2Client
	rules   []Rule
	tracing bool
	trace   []object
}

var recipe = kit.Recipe{ID: "net-loopback", Driver: "net", Node: "loopback", Action: "recipe.apply"}

func main() {
	launch := kit.LaunchFlags()
	flag.Parse()
	if flag.NArg() != 0 || launch.Validate() != nil {
		fmt.Fprintln(os.Stderr, "launch requires an approved host executable and its SHA-256")
		os.Exit(2)
	}
	kit.Main("net", &network{loop: loopback{host: launch}, rules: []Rule{}, tracing: true, trace: []object{}}, true)
}

func (d *network) Close() error {
	clear(d.trace)
	clear(d.rules)
	return errors.Join(d.h2.close(), d.loop.close())
}

func (d *network) Snapshot() ([]kit.Node, error) {
	if err := d.loop.start(); err != nil {
		return nil, err
	}
	server, clients, err := d.loop.status()
	if err != nil {
		return nil, err
	}
	return []kit.Node{{ID: "loopback", Name: "Pinned loopback TLS", Role: "stream",
		Cells:      object{"server": server, "clients": clients, "rules": d.rules, "tracing": d.tracing, "trace": d.trace},
		Writable:   []string{"rules", "tracing"},
		Actions:    []string{"exchange", "batch", "pin.reject", "rule.add", "rule.remove", "recipe.export", "recipe.apply"},
		Reversible: []string{"rule.add", "rule.remove", "recipe.apply"}}}, nil
}

func parseRule(m object) (Rule, bool) {
	field, f := m["field"].(string)
	from, a := m["from"].(string)
	to, b := m["to"].(string)
	scope, p := m["scope"].(string)
	return Rule{Field: field, From: from, To: to, Scope: scope}, f && a && b && p && len(m) == 4
}

func parseRules(v any) ([]Rule, bool) {
	list, ok := v.([]any)
	if !ok || len(list) > 16 {
		return nil, false
	}
	rules := make([]Rule, 0, len(list))
	for _, r := range list {
		m, _ := r.(object)
		next, ok := parseRule(m)
		if !ok {
			return nil, false
		}
		rules = append(rules, next)
	}
	return rules, validRules(rules)
}

// The serialized SDK dispatcher swaps immutable slices only between batches.
// Each inverse owns the previous rules and never restarts a TLS connection.
func (d *network) set(s *kit.Session, rules []Rule) (object, error) {
	if !validRules(rules) {
		return nil, sdk.Invalid
	}
	previous := d.rules
	return s.Change("loopback", "rules", func() (any, error) {
		d.rules = rules
		return rules, nil
	}, func() error {
		if !slices.Equal(d.rules, rules) {
			return errors.New("rules changed outside this receipt")
		}
		d.rules = previous
		return nil
	})
}

func (d *network) Write(s *kit.Session, node, name string, value any) (object, error) {
	if node != "loopback" {
		return nil, sdk.Invalid
	}
	switch name {
	case "rules":
		if rules, ok := parseRules(value); ok {
			return d.set(s, rules)
		}
	case "tracing":
		if on, ok := value.(bool); ok {
			return s.Assign(node, name, on, func() (any, error) { return d.tracing, nil }, func(v any) error {
				d.tracing = v.(bool)
				return nil
			})
		}
	}
	return nil, sdk.Invalid
}

// Only the fixture chooses a socket address, certificate and wire bytes.
// An empty endpoint is reserved for the original four-connection batch.
func parseEndpoint(args object) (endpoint, bool) {
	backend, _ := args["backend"].(string)
	protocol, _ := args["protocol"].(string)
	if len(args) != 3 {
		return endpoint{}, false
	}
	e := endpoint{backend, protocol}
	if protocol == "h2" {
		return e, backend == "go"
	}
	return e, (backend == "schannel" || backend == "openssl") && streamProtocol(protocol) != ""
}

func (d *network) traffic(target endpoint, body string) ([]object, error) {
	if target.protocol != "h2" {
		return d.loop.traffic(target, body, d.rules)
	}
	result, err := d.h2.exchange(d.loop.port, d.loop.pin, body, d.rules)
	if err != nil {
		return nil, err
	}
	return []object{result}, nil
}

func (d *network) Invoke(s *kit.Session, node, name string, args object) (object, error) {
	if node != "loopback" {
		return nil, sdk.Invalid
	}
	switch name {
	case "rule.add":
		r, ok := parseRule(args)
		if !ok {
			return nil, sdk.Invalid
		}
		return d.set(s, append(slices.Clone(d.rules), r))
	case "rule.remove":
		i, ok := args["index"].(float64)
		if !ok || len(args) != 1 || i < 0 || i >= float64(len(d.rules)) || i != float64(int(i)) {
			return nil, sdk.Invalid
		}
		return d.set(s, slices.Delete(slices.Clone(d.rules), int(i), int(i)+1))
	case "recipe.export":
		if len(args) != 0 {
			return nil, sdk.Invalid
		}
		// Use map-shaped arguments on both export and import for identical
		// canonical key order through the strict document decoder.
		values := make([]object, 0, len(d.rules))
		for _, r := range d.rules {
			values = append(values, object{"field": r.Field, "from": r.From, "to": r.To, "scope": r.Scope})
		}
		text, err := recipe.Export(object{"rules": values})
		return kit.Value(text), err
	case "recipe.apply":
		if doc, ok := args["toml"].(string); ok && len(args) == 1 {
			var err error
			args, err = recipe.Parse(doc)
			if err != nil {
				return nil, err
			}
		}
		if len(args) != 1 {
			return nil, sdk.Invalid
		}
		return d.Write(s, node, "rules", args["rules"])
	case "pin.reject":
		backend, _ := args["backend"].(string)
		if len(args) != 1 || backend != "schannel" && backend != "openssl" {
			return nil, sdk.Invalid
		}
		if err := d.loop.start(); err != nil {
			return nil, err
		}
		out, err := d.loop.reject(backend)
		if err == nil {
			s.Touch(node, "server")
		}
		return out, err
	case "batch", "exchange":
		body, ok := args["body"].(string)
		if !ok || !validBody([]byte(body)) {
			return nil, sdk.Invalid
		}
		var target endpoint
		if name == "exchange" {
			target, ok = parseEndpoint(args)
			if !ok {
				return nil, sdk.Invalid
			}
		} else if len(args) != 1 {
			return nil, sdk.Invalid
		}
		if err := d.loop.start(); err != nil {
			return nil, err
		}
		results, err := d.traffic(target, body)
		if err != nil {
			return nil, err
		}
		s.Touch(node, "server")
		if target.protocol != "h2" {
			s.Touch(node, "clients")
		}
		if d.tracing {
			// Limit the retained trace to four exchanges so even maximal
			// escaped JSON bodies fit the VDP one-megabyte frame ceiling.
			for _, result := range results {
				if len(d.trace) == 4 {
					d.trace = slices.Delete(d.trace, 0, 1)
				}
				d.trace = append(d.trace, result)
				s.Touch(node, "trace")
				if err := s.Emit(node, "trace", "net.trace", result); err != nil {
					return nil, err
				}
			}
		}
		if name == "exchange" {
			return kit.Value(results[0]), nil
		}
		return kit.Value(results), nil
	}
	return nil, sdk.Invalid
}
