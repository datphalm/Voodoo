// voodoo-driver-gfx owns one cooperative offscreen pipeline per session.
package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	kit "voodoo/drivers/internal/driverkit"
	sdk "voodoo/sdk/vdp/go"
)

type object = kit.Object

type graphics struct {
	backend       string
	child         *kit.Child
	explicitLayer bool
	launch        *kit.LaunchOptions
	preview       *previewLayer
}

func main() {
	backend := flag.String("backend", "dx11", "dx11, dx12, vulkan or opengl")
	explicit := flag.Bool("vk-explicit", false, "activate the Vulkan layer by name on loaders without VK_IMPLICIT_LAYER_PATH")
	launch := kit.LaunchFlags()
	flag.Parse()
	if launch.Validate() != nil || launch.Enabled() && *backend != "dx11" && *backend != "vulkan" {
		fmt.Fprintln(os.Stderr, "launch requires an approved DX11 or Vulkan executable and its SHA-256")
		os.Exit(2)
	}
	if flag.NArg() != 0 || !slices.Contains([]string{"dx11", "dx12", "vulkan", "opengl"}, *backend) || *explicit && *backend != "vulkan" {
		os.Exit(2)
	}
	kit.Main("gfx", &graphics{backend: *backend, explicitLayer: *explicit, launch: launch}, true)
}

func (d *graphics) Close() error {
	return errors.Join(d.child.Close(), d.preview.close(), d.launch.Close())
}

// Layer discovery is confined to the child's environment. In implicit mode
// neither an explicit layer name nor an enabling flag is passed to the loader.
func layerEnvironment(env []string, dir string, explicit bool) []string {
	env = slices.DeleteFunc(env, func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "VK_LAYER_PATH", "VK_ADD_LAYER_PATH", "VK_INSTANCE_LAYERS",
			"VK_IMPLICIT_LAYER_PATH", "VK_ADD_IMPLICIT_LAYER_PATH",
			"VK_LOADER_LAYERS_ENABLE", "VK_LOADER_LAYERS_DISABLE", "VK_LOADER_LAYERS_ALLOW",
			"VOODOO_FIXTURE_DISABLE":
			return true
		}
		return false
	})
	if explicit {
		return append(env, "VK_LAYER_PATH="+dir, "VK_INSTANCE_LAYERS=VK_LAYER_VOODOO_live")
	}
	return append(env, "VK_IMPLICIT_LAYER_PATH="+dir)
}

func (d *graphics) call(line string) (object, error) {
	if d.child == nil {
		dir, err := kit.FixtureDir()
		if err != nil {
			return nil, err
		}
		switch {
		case d.launch.Enabled() && d.backend == "dx11":
			d.child, err = d.launchDX11(dir)
		case d.launch.Enabled() && d.backend == "vulkan":
			d.child, d.preview, err = d.launchPreview(dir)
			if err != nil {
				return nil, errors.Join(err, d.launch.Close())
			}
		default:
			cmd := exec.Command(filepath.Join(dir, d.backend+"-fixture.exe"))
			cmd.Dir = dir
			if d.backend == "vulkan" {
				cmd.Env = layerEnvironment(cmd.Environ(), dir, d.explicitLayer)
			}
			d.child, err = kit.Launch(cmd)
		}
		if err != nil {
			return nil, err
		}
	}
	if d.preview != nil {
		return d.preview.draw(d.child, line)
	}
	result, err := d.child.Call(line)
	if err != nil {
		return nil, err
	}
	if result["pid"] != float64(d.child.PID()) {
		return nil, errors.New("graphics fixture identity mismatch")
	}
	return result, nil
}

func (d *graphics) Snapshot() ([]kit.Node, error) {
	stats, err := d.call("status")
	if err != nil {
		return nil, err
	}
	cells := object{"backend": d.backend, "stats": stats}
	for _, key := range []string{"pid", "pixel", "wireframe", "depth", "frames", "shaderId", "handles", "pipelineId"} {
		if v, ok := stats[key]; ok {
			cells[key] = v
		}
	}
	return []kit.Node{{ID: "pipeline", Role: "pipeline", Name: d.backend + " framebuffer", Cells: cells,
		Writable: []string{"wireframe"}, Actions: []string{"shader.push", "recipe.export", "recipe.apply"}, Reversible: []string{"shader.push", "recipe.apply"}}}, nil
}

func (d *graphics) recipe() kit.Recipe {
	opts := []string{"-backend", d.backend}
	if d.explicitLayer {
		opts = append(opts, "-vk-explicit")
	}
	return kit.Recipe{Driver: "gfx", ID: "gfx-" + d.backend, Node: "pipeline", Action: "recipe.apply", Options: opts}
}

// Permit one self-contained fragment shader. No file includes or replacement
// vertex stages, and no invocation of a shell with shader text.
func sourceOK(src string) bool {
	if len(src) > 16384 || strings.ContainsAny(src, "\x00\\") {
		return false
	}
	src = strings.TrimSpace(src)
	if strings.HasPrefix(src, "#version ") {
		var version string
		version, src, _ = strings.Cut(src, "\n")
		if strings.Contains(version[1:], "#") {
			return false
		}
	}
	return src != "" && !strings.Contains(src, "#")
}

func compileFragment(src string) ([]byte, error) {
	dir, err := kit.FixtureDir()
	if err != nil {
		return nil, err
	}
	compiler := filepath.Join(os.Getenv("VULKAN_SDK"), "Bin", "glslc.exe")
	if _, err = os.Stat(compiler); err != nil || !filepath.IsAbs(compiler) {
		compiler = "C:/msys64/ucrt64/bin/glslc.exe"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, compiler, "--target-env=vulkan1.0", "-fshader-stage=frag", "-o", "-", "-")
	cmd.Dir = dir
	cmd.Env = kit.ChildEnv(cmd.Environ())
	cmd.Stdin = strings.NewReader(src)
	var logs bytes.Buffer
	cmd.Stderr = &logs
	spv, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("glslc: %w: %.2048s", err, logs.String())
	}
	if len(spv) < 20 || len(spv) > 128<<10 || len(spv)%4 != 0 || !bytes.HasPrefix(spv, []byte{3, 2, 35, 7}) {
		return nil, errors.New("unexpected SPIR-V output")
	}
	return spv, nil
}

func samePipeline(a, b object) bool {
	// Frame counts change at every read. Resource IDs and stack depth do not.
	for _, k := range []string{"pid", "shaderId", "pipelineId", "rasterizerId", "wireframe", "depth"} {
		if !reflect.DeepEqual(a[k], b[k]) {
			return false
		}
	}
	return true
}

// The C/C++ child retains the actual COM, Vk or GL objects before the bind.
// The parent binds its receipt to that same child's stack and verifies both
// resource identity and rendered pixels after restoration.
func (d *graphics) change(s *kit.Session, cell, line string) (object, error) {
	before, err := d.call("status")
	if err != nil {
		return nil, err
	}
	var active object
	touch := func() { s.Touch("pipeline", "pixel", "stats", "depth", "pipelineId") }
	return s.ChangeEvent("pipeline", cell, "gfx.swap", func() (any, error) {
		var err error
		active, err = d.call(line)
		if err != nil {
			return nil, err
		}
		touch()
		if cell == "wireframe" {
			return active["wireframe"], nil
		}
		return active, nil
	}, func() error {
		current, err := d.call("status")
		if err != nil {
			return err
		}
		if !samePipeline(active, current) {
			return errors.New("graphics pipeline changed outside this receipt")
		}
		restored, err := d.call("undo")
		if err != nil {
			return err
		}
		if !samePipeline(before, restored) || !reflect.DeepEqual(before["pixel"], restored["pixel"]) ||
			before["frameHash"] != restored["frameHash"] {
			return errors.New("pipeline restoration mismatch")
		}
		touch()
		return nil
	})
}

func (d *graphics) Write(s *kit.Session, node, name string, v any) (object, error) {
	wire, ok := v.(bool)
	if node != "pipeline" || name != "wireframe" || !ok {
		return nil, sdk.Invalid
	}
	line := "wire 0"
	if wire {
		line = "wire 1"
	}
	return d.change(s, name, line)
}

func (d *graphics) Invoke(s *kit.Session, node, name string, args object) (object, error) {
	if node != "pipeline" || len(args) != 1 {
		return nil, sdk.Invalid
	}
	switch name {
	case "recipe.apply":
		if doc, ok := args["toml"].(string); ok {
			var err error
			args, err = d.recipe().Parse(doc)
			if err != nil {
				return nil, err
			}
		}
	case "shader.push", "recipe.export":
	default:
		return nil, sdk.Invalid
	}
	src, ok := args["source"].(string)
	if !ok || len(args) != 1 || !sourceOK(src) {
		return nil, sdk.Invalid
	}
	if name == "recipe.export" {
		doc, err := d.recipe().Export(args)
		return kit.Value(doc), err
	}
	payload := []byte(src)
	if d.backend == "vulkan" {
		var err error
		payload, err = compileFragment(src)
		if err != nil {
			return nil, err
		}
	}
	return d.change(s, "shaderId", "shader "+hex.EncodeToString(payload))
}
