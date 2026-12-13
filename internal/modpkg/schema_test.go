package modpkg

import (
	"fmt"
	"strings"
	"testing"

	"voodoo/internal/runtime"
)

func TestCapabilityLimit(t *testing.T) {
	var caps []string
	for i := range 257 {
		caps = append(caps, fmt.Sprintf("'net:host%d.test'", i))
	}
	parse := func() error {
		_, err := ParseManifest([]byte("[mod]\nid='limit'\nschema=3\ncapabilities=[" + strings.Join(caps, ",") + "]"))
		return err
	}
	if parse() == nil {
		t.Fatal("accepted 257 distinct grants")
	}
	caps[256] = caps[0]
	if err := parse(); err != nil {
		t.Fatal(err)
	}
}

func TestSchema3(t *testing.T) {
	const src = `[mod]
id = "sample"
schema = 3
priority = -1_000
capabilities = ["graph","net:example.test","bus","vdp","layer"]
[rules.z]
trigger = "graph.changed"
action = "bus.publish"
args = '{"topic":"workspace.changed"}'
[rules.a]
trigger = "bus.open"
action = "graph.invoke"
[drivers.worker]
transport = "stdio"
command = "worker.exe"
args = ["run"]
[drivers.native]
transport = "pipe"
pipe = '\\.\pipe\voodoo-vdp-native'
[layer]
opacity = 123
width = +400
click_through = false
[expose]
port = 8080
selectors = ["button"]
[lock]
required = true
`
	m, err := ParseManifest([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if m.Mod.Entry != "" || m.Mod.Priority != -1000 || m.Rules[0].Name != "a" || m.Drivers[0].Name != "native" || m.Expose.Port != 8080 || m.Layer.ClickThrough || m.Layer.Width != 400 || !m.Lock.Required || !m.NeedsSidecar() {
		t.Fatalf("%+v", m)
	}
	for _, bad := range []string{"port = 65536", "port = 0123", "port = 1__0", "port = 1_", "port = -1", "port = true", "Port = 1", "port = 9223372036854775808"} {
		if _, err := ParseManifest([]byte(strings.Replace(src, "port = 8080", bad, 1))); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, bad := range []string{"[rules.]", "[.rules]", "[rules..x]", "[rules.z]", "[rules.x]\naction='x'", "[drivers.x]\ntransport='stdio'", "[lock.x]"} {
		if _, err := ParseManifest([]byte(src + bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, bad := range []string{"net", "net:*", "net:bad.example/path", "net:evil@host", "net:a..b", "net:example.test:1", "unknown"} {
		if _, err := ParseManifest([]byte(strings.Replace(src, "net:example.test", bad, 1))); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestResourcePreflight(t *testing.T) {
	for _, test := range []struct {
		action, caps, trigger string
		valid                 bool
	}{
		{"uia.attach", "graph", "apply", true},
		{"branch.start", "graph", "apply", false},
		{"relay.serve", "room", "apply", false},
		{"replay.serve", "net:127.0.0.1", "timer:1s", false},
		{"graft.attach", "layer", "apply", false},
		{"unknown", "graph", "apply", false},
	} {
		m := LoadedMod{Manifest: Manifest{Mod: ModMeta{Schema: 3, ID: "preflight", Capabilities: []string{test.caps}}, Rules: []runtime.Rule{{Name: "resource", Trigger: test.trigger, Action: test.action}}}}
		if err := m.Validate(false); (err == nil) != test.valid {
			t.Errorf("%s: %v", test.action, err)
		}
	}
}
