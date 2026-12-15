// voodoo-driver-vm reflects a selected, self-built child on private pipes.
package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	kit "voodoo/drivers/internal/driverkit"
	sdk "voodoo/sdk/vdp/go"
)

type object = kit.Object

type vmDriver struct {
	backend string
	child   *kit.Child
	target  *kit.LaunchOptions
}

func main() {
	selected := flag.String("backend", "jvm", "jvm, python, dotnet, unreal or unity")
	target := kit.LaunchFlags()
	flag.Parse()
	if flag.NArg() != 0 || !slices.Contains([]string{"jvm", "python", "dotnet", "unreal", "unity"}, *selected) {
		os.Exit(2)
	}
	if err := target.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if target.Enabled() && *selected != "jvm" && *selected != "python" {
		fmt.Fprintln(os.Stderr, "external launch requires jvm or python")
		os.Exit(2)
	}
	kit.Main("vm", &vmDriver{backend: *selected, target: target}, true)
}

func (d *vmDriver) managed() bool { return d.backend != "unreal" && d.backend != "unity" }
func (d *vmDriver) Close() error  { return errors.Join(d.child.Close(), d.target.Close()) }

func (d *vmDriver) launch() error {
	dir, err := kit.FixtureDir()
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch d.backend {
	case "jvm":
		cmd = exec.Command(filepath.Join(os.Getenv("JAVA_HOME"), "bin", "java.exe"),
			"-agentpath:"+filepath.Join(dir, "jvm-agent.dll"), "-cp", dir, "Fixture")
	case "python":
		python, err := python314()
		if err != nil {
			return err
		}
		cmd = exec.Command(python,
			"-I", "-B", "-S", filepath.Join(dir, "python_fixture.py"))
	case "dotnet":
		cmd = exec.Command(filepath.Join(os.Getenv("ProgramFiles"), "dotnet", "dotnet.exe"), filepath.Join(dir, "dotnet-fixture.dll"))
	case "unreal", "unity":
		cmd = exec.Command(filepath.Join(dir, d.backend+"-fixture.exe"))
	default:
		return sdk.Invalid
	}
	if !filepath.IsAbs(cmd.Path) {
		return fmt.Errorf("missing runtime path for %s", d.backend)
	}
	if d.target.Enabled() {
		name := "Counter.class"
		assets := []string{"Fixture.class", "Fixture$Player.class", "jvm-agent.dll"}
		if d.backend == "python" {
			name = "counter.py"
			assets = []string{"python_fixture.py", "python-adapter.dll"}
		} else if d.backend != "jvm" {
			return sdk.Invalid
		}
		path, err := d.target.Pin(filepath.Ext(name))
		if err != nil {
			return err
		}
		if filepath.Base(path) != name {
			return errors.Join(fmt.Errorf("expected %s", name), d.target.Close())
		}
		if err := d.target.PinCompanions(dir, assets...); err != nil {
			return err
		}
		// Supply a single approved file to the bridge, never the containing
		// directory as a classpath or import search root.
		if d.backend == "jvm" {
			if err := d.target.PinCompanions(dir, "jvm-agent.dll", "Fixture.class", "Fixture$Player.class"); err != nil {
				return err
			}
			// JDK 17 on Windows converts argv through the system code page.
			// A file URI preserves Unicode names as escaped UTF-8.
			path = (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(path)}).String()
		} else if err := d.target.PinCompanions(dir, "python_fixture.py", "python-adapter.dll"); err != nil {
			return err
		}
		cmd.Args = append(cmd.Args, path)
	}
	cmd.Dir = dir
	// Launch excludes inherited agent, profiler and startup hook options.
	d.child, err = kit.Launch(cmd)
	if err != nil {
		return errors.Join(err, d.target.Close())
	}
	return nil
}

func (d *vmDriver) inspect(line string) (*tree, error) {
	if d.child == nil {
		if err := d.launch(); err != nil {
			return nil, err
		}
	}
	reply, err := d.child.Call(line)
	if err != nil {
		return nil, err
	}
	if reply["pid"] != float64(d.child.PID()) {
		return nil, errors.New("fixture identity changed")
	}
	if d.target.Enabled() {
		evidence, _ := reply["evidence"].(object)
		if evidence["launch"] != true {
			return nil, errors.New("missing external VM launch evidence")
		}
	}
	return buildTree(reply, d.backend, d.managed())
}

func (d *vmDriver) Snapshot() ([]kit.Node, error) {
	t, err := d.inspect("status")
	if err != nil {
		return nil, err
	}
	return t.nodes, nil
}

func (d *vmDriver) recipe() kit.Recipe {
	return kit.Recipe{ID: "vm-" + d.backend, Driver: "vm", Node: "root", Action: "recipe.apply", Options: []string{"-backend", d.backend}}
}

func (d *vmDriver) Write(s *kit.Session, node, name string, v any) (object, error) {
	if !identifier(node) || !identifier(name) {
		return nil, sdk.Invalid
	}
	t, err := d.inspect("status")
	if err != nil {
		return nil, err
	}
	f, ok := t.fields[key{node, name}]
	if !ok {
		return nil, sdk.Invalid
	}
	return d.change(s, f, v)
}

// Resolve again at every operation, including rollback after a collection.
// No receipt contains a native pointer, JNI reference, or GC address.
func (d *vmDriver) change(s *kit.Session, f field, v any) (object, error) {
	desired, ok := f.literal(v)
	if !ok {
		return nil, sdk.Invalid
	}
	prior, ok := f.literal(f.value)
	if !ok {
		return nil, errors.New("invalid fixture preimage")
	}
	set := func(text string) (any, error) {
		t, err := d.inspect("set " + f.node + " " + f.name + " " + text)
		if err != nil {
			return nil, err
		}
		actual := t.fields[f.key]
		observed, ok := actual.literal(actual.value)
		if !ok || actual.path != f.path || observed != text {
			return nil, errors.New("VM field readback mismatch")
		}
		return actual.value, nil
	}
	return s.ChangeEvent(f.node, f.name, "vm.mutate", func() (any, error) {
		return set(desired)
	}, func() error {
		t, err := d.inspect("status")
		if err != nil {
			return err
		}
		current := t.fields[f.key]
		actual, ok := current.literal(current.value)
		if !ok || current.path != f.path || actual != desired {
			return errors.New("VM field changed outside receipt")
		}
		_, err = set(prior)
		return err
	})
}

func (d *vmDriver) Invoke(s *kit.Session, node, name string, args object) (object, error) {
	if node != "root" {
		return nil, sdk.Invalid
	}
	switch name {
	case "gc":
		if !d.managed() || len(args) != 0 {
			return nil, sdk.Invalid
		}
		t, err := d.inspect("gc")
		if err != nil {
			return nil, err
		}
		s.Touch("root", "collections", "evidence")
		return kit.Value(object{"collections": t.root["collections"], "evidence": t.root["evidence"]}), nil
	case "lookup":
		if len(args) != 1 {
			return nil, sdk.Invalid
		}
	case "recipe.apply":
		if doc, ok := args["toml"].(string); ok && len(args) == 1 {
			var err error
			args, err = d.recipe().Parse(doc)
			if err != nil {
				return nil, err
			}
		}
	case "recipe.export":
	default:
		return nil, sdk.Invalid
	}
	path, ok := args["path"].(string)
	if !ok || len(path) > 512 || !strings.HasPrefix(path, "/root/") {
		return nil, sdk.Invalid
	}
	t, err := d.inspect("status")
	if err != nil {
		return nil, err
	}
	f, found := t.paths[path]
	if !found {
		return nil, sdk.Invalid
	}
	if name == "lookup" {
		return kit.Value(object{"path": path, "node": f.node, "name": f.name, "value": f.value, "type": f.kind, "writable": f.writable}), nil
	}
	value, exists := args["value"]
	if !exists || len(args) != 2 {
		return nil, sdk.Invalid
	}
	if _, ok := f.literal(value); !ok {
		return nil, sdk.Invalid
	}
	if name == "recipe.export" {
		doc, err := d.recipe().Export(args)
		return kit.Value(doc), err
	}
	return d.change(s, f, value)
}
