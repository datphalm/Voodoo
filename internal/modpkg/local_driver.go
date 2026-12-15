package modpkg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"

	"voodoo/internal/graph"
	"voodoo/internal/runtime"
	"voodoo/internal/target"
)

// DriverPackage describes one validated, reversible operation. Command is
// a logical name only. The host resolves it in its own trusted installation.
type DriverPackage struct {
	*LoadedMod
	Spec   runtime.DriverSpec
	Action graph.Action
	SHA256 string
}

// LoadLocalDriver never resolves URLs or cached IDs and does not read script
// entries or intercept bodies. Open each path component without following links
// and hash exactly the bounded bytes we parse.
func LoadLocalDriver(ctx context.Context, source string, locked bool) (*DriverPackage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	volume := filepath.VolumeName(source)
	if strings.TrimSpace(source) == "" || len(volume) > 2 || strings.HasPrefix(strings.ReplaceAll(source, "\\", "/"), "//") ||
		strings.Contains(source[len(volume):], ":") || volume != "" && !filepath.IsAbs(source) {
		return nil, errors.New("expected a local driver directory or mod.toml")
	}
	path, err := filepath.Abs(source)
	if err != nil {
		return nil, err
	}
	if len(filepath.VolumeName(path)) > 2 {
		return nil, errors.New("driver manifest requires a local volume")
	}
	if filepath.Base(path) != "mod.toml" {
		path = filepath.Join(path, "mod.toml")
	}
	dir := filepath.Dir(path)
	openDir := dir
	if goruntime.GOOS == "darwin" {
		for _, alias := range []string{"/var", "/tmp", "/etc"} {
			if openDir == alias || strings.HasPrefix(openDir, alias+"/") {
				openDir = "/private" + openDir
				break
			}
		}
	}
	base := filepath.VolumeName(openDir) + string(os.PathSeparator)
	rel, err := filepath.Rel(base, openDir)
	if err != nil {
		return nil, err
	}
	root, err := target.OpenPrivateDir(base, rel, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := target.ReadPrivate(root, "mod.toml", maxManifestBytes)
	if err != nil {
		return nil, err
	}
	m, err := ParseManifest(data)
	if err != nil {
		return nil, err
	}
	pkg := &LoadedMod{Manifest: m, Dir: dir, ManifestPath: path, Source: path}
	d, action, err := LocalDriver(pkg)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if err := pkg.validate(locked, digest); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &DriverPackage{LoadedMod: pkg, Spec: d, Action: action, SHA256: digest}, nil
}

// LocalDriverBackend accepts the exact command line produced by the fixture
// exporters. No executable path, user-supplied target or loader flag is valid.
func LocalDriverBackend(d runtime.DriverSpec) (string, error) {
	if d.Transport != "stdio" || d.Pipe != "" || d.Command != "voodoo-driver-"+d.Name+".exe" {
		return "", errors.New("expected the approved stdio driver command")
	}
	switch d.Name {
	case "native", "net":
		if len(d.Args) == 0 {
			return d.Name, nil
		}
	case "gfx", "vm":
		if slices.Equal(d.Args, []string{"-backend", "vulkan", "-vk-explicit"}) && d.Name == "gfx" {
			return "vulkan", nil
		}
		if len(d.Args) == 2 && d.Args[0] == "-backend" {
			backend := d.Args[1]
			if d.Name == "gfx" && slices.Contains([]string{"dx11", "dx12", "vulkan", "opengl"}, backend) ||
				d.Name == "vm" && slices.Contains([]string{"jvm", "python", "dotnet", "unreal", "unity"}, backend) {
				return backend, nil
			}
		}
	}
	return "", errors.New("unapproved local driver or backend options")
}

// LocalDriverNode names the only endpoint on each provider that accepts a
// locally installed recipe. The live driver validates backend-specific values.
func LocalDriverNode(driver string) string {
	switch driver {
	case "native":
		return "fixture"
	case "gfx":
		return "pipeline"
	case "vm":
		return "root"
	case "net":
		return "loopback"
	}
	return ""
}

// LocalDriver checks the manifest's authority independently of the path and
// lock checks in LoadLocalDriver. The wish compiler uses the same policy.
func LocalDriver(pkg *LoadedMod) (runtime.DriverSpec, graph.Action, error) {
	var d runtime.DriverSpec
	var action graph.Action
	if pkg == nil || pkg.Cached || pkg.EntryPath != "" {
		return d, action, errors.New("expected a local declarative driver package")
	}
	m := pkg.Manifest
	if m.Mod.Schema != 3 || !isValidModID(m.Mod.ID) || m.Mod.Entry != "" ||
		!slices.Equal(m.Mod.Targets, []string{"local"}) || !slices.Equal(m.Mod.Capabilities, []string{"vdp"}) ||
		len(m.Drivers) != 1 || len(m.Rules) != 1 || len(m.Intercepts) != 0 || m.Layer != nil || m.Expose != nil ||
		len(m.Anchors.Bridges)+len(m.Anchors.Globals)+len(m.Anchors.Selectors) != 0 {
		return d, action, errors.New("expected one local schema 3 driver and one vdp-only recipe")
	}
	if _, err := LocalDriverBackend(m.Drivers[0]); err != nil {
		return d, action, err
	}
	r := m.Rules[0]
	if r.Trigger != "apply" || r.Action != "vdp.invoke" || r.Selector != "" || r.Transform != "" || r.Predicate != "" {
		return d, action, errors.New("local driver requires an unconditional vdp.invoke apply rule")
	}
	var args struct {
		Driver string          `json:"driver"`
		Node   string          `json:"node"`
		Name   string          `json:"name"`
		Args   json.RawMessage `json:"args"`
	}
	if err := jsonv2.Unmarshal([]byte(r.Args), &args, jsonv2.RejectUnknownMembers(true)); err != nil ||
		args.Driver != m.Drivers[0].Name || args.Node != LocalDriverNode(args.Driver) ||
		args.Name != "recipe.apply" || !recipeArgs(args.Driver, args.Args) {
		return d, action, errors.New("expected a matching driver, recipe.apply endpoint and arguments")
	}
	return m.Drivers[0], graph.Action{Node: graph.NodeID(args.Driver + "/" + args.Node), Name: args.Name, Args: args.Args}, nil
}

// Restrict the payload to direct recipe inputs. In particular, a recipe cannot
// contain a second serialized document, an address, or a destination endpoint.
func recipeArgs(driver string, raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if jsonv2.Unmarshal(raw, &fields) != nil {
		return false
	}
	var text string
	switch driver {
	case "native":
		var score *int32
		return len(fields) == 2 && jsonv2.Unmarshal(fields["score"], &score) == nil && score != nil &&
			jsonv2.Unmarshal(fields["pattern"], &text) == nil && text == "56 44 50 31 ?? ?? ?? ?? 53 43 4F 52"
	case "gfx":
		if len(fields) != 1 || jsonv2.Unmarshal(fields["source"], &text) != nil || len(text) > 16384 || strings.ContainsAny(text, "\x00\\") {
			return false
		}
		text = strings.TrimSpace(text)
		if strings.HasPrefix(text, "#version ") {
			version, rest, _ := strings.Cut(text, "\n")
			if strings.Contains(version[1:], "#") {
				return false
			}
			text = rest
		}
		return text != "" && !strings.Contains(text, "#")
	case "vm":
		if len(fields) != 2 || jsonv2.Unmarshal(fields["path"], &text) != nil ||
			!strings.HasPrefix(text, "/root/") || len(text) > 512 || !filepath.IsLocal(text[1:]) ||
			strings.ContainsAny(text, ".\\:\x00\r\n") {
			return false
		}
		value := fields["value"]
		return len(value) > 0 && string(value) != "null"
	case "net":
		var rules []struct {
			Field string  `json:"field"`
			From  *string `json:"from"`
			To    *string `json:"to"`
			Scope string  `json:"scope"`
		}
		if len(fields) != 1 || jsonv2.Unmarshal(fields["rules"], &rules, jsonv2.RejectUnknownMembers(true)) != nil || rules == nil || len(rules) > 16 {
			return false
		}
		for _, rule := range rules {
			if rule.Field == "" || rule.From == nil || rule.To == nil || !slices.Contains([]string{"ws", "http", "both"}, rule.Scope) {
				return false
			}
		}
		return true
	}
	return false
}
