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

func TestTOMLStringsAndMalformedBoundaries(t *testing.T) {
	src := `"k" = "\"\\\/\b\f\n\r\t\u03BB" # escaped
'quoted key' = 'literal'`
	got, err := ParseTOML([]byte(src))
	if err != nil || got["k"] != "\"\\/\b\f\n\r\tλ" || got["quoted key"] != "literal" {
		t.Fatal(got, err)
	}
	for _, s := range []string{"\xff", "k=1\n[k]", "=1", "k=1\nk=2", "key 1", "[bad", "key=", "key='\n'", "key=\"\x00\"", `k="x\`, `k="\u0`, `k="\uD800"`, `k="\v"`, "k=[", "k=[1]", "k=['unfinished", "k=['x'", "k=['x' 'y']"} {
		if _, err := ParseTOML([]byte(s)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestManifestLimitsAndSectionTypes(t *testing.T) {
	const head = "[mod]\nid='m'\n"
	for _, s := range []string{"", "anchors=0\n" + head, "k=0\n" + head, strings.Repeat(" ", maxManifestBytes+1), "[mod]\nid=17", "[mod]\nid='m space'", "[mod]\nid='..'"} {
		if _, err := ParseManifest([]byte(s)); err == nil {
			t.Errorf("accepted invalid manifest of size %d", len(s))
		}
	}
	for _, tail := range []string{"priority=0", "schema=4", "priority=2147483648", "targets=true", "bad='x'", "entry='a//b.js'", "entry='a.css'", "[anchors]\nfoo=[]", "[anchors]\nselectors=1", "[unknown]", "[rules.r]\nargs=['x']", "[drivers.d]\nargs=true", "[drivers.d]\ntransport='socket'", "[drivers.d]\ntransport='pipe'\npipe='remote'", "[layer]\nwidth=16385", "[layer]\nframe='desktop'", "[layer]\nopacity=256", "[intercept.i]\nregex=1"} {
		if _, err := ParseManifest([]byte(head + tail)); err == nil {
			t.Errorf("accepted %q", tail)
		}
	}
	for _, tc := range []struct {
		limit   int
		section string
	}{
		{128, "[rules.n%d]\ntrigger='apply'\naction='a'\n"},
		{16, "[drivers.n%d]\ntransport='stdio'\ncommand='worker'\n"},
		{64, "[intercept.n%d]\nurl='https://example.test/a'\nresource_type='Fetch'\nbody='x'\n"},
	} {
		var b strings.Builder
		b.WriteString(head + "schema=3\n")
		for i := range tc.limit {
			fmt.Fprintf(&b, tc.section, i)
		}
		if _, err := ParseManifest([]byte(b.String())); err != nil {
			t.Fatal(tc.limit, err)
		}
		fmt.Fprintf(&b, tc.section, tc.limit)
		if _, err := ParseManifest([]byte(b.String())); err == nil {
			t.Fatal("accepted limit + 1", tc.limit)
		}
	}
}
