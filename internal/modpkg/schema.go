package modpkg

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"voodoo/internal/runtime"
	"voodoo/internal/vdp"
)

func decodeSection(m *Manifest, key string, value any) error {
	tbl, ok := value.(map[string]any)
	if !ok {
		return errors.New("expected a section")
	}
	section, name, named := strings.Cut(key, ".")
	if (section == "rules" || section == "drivers") != named || named && !isValidModID(name) {
		return errors.New("invalid section name")
	}
	// TOML keys are case sensitive. JSON's integer range checks also reject
	// overflowing ports, dimensions and opacity without narrowing first.
	decode := func(dst any, fields string) error {
		for k := range tbl {
			if k == "" || strings.ContainsAny(k, " \r\n\t") || !strings.Contains(" "+fields+" ", " "+k+" ") {
				return fmt.Errorf("unknown key %q", k)
			}
		}
		if v, exists := tbl["click_through"]; exists {
			tbl["clickThrough"] = v
			delete(tbl, "click_through")
		}
		b, err := json.Marshal(tbl)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, dst)
	}
	switch section {
	case "rules":
		if len(m.Rules) >= 128 {
			return errors.New("too many rules")
		}
		r := runtime.Rule{Name: name}
		if err := decode(&r, "trigger transform predicate action selector args"); err != nil {
			return err
		}
		if strings.TrimSpace(r.Trigger) == "" || strings.TrimSpace(r.Action) == "" || r.Args != "" && !json.Valid([]byte(r.Args)) {
			return errors.New("expected trigger, action and optional JSON args")
		}
		m.Rules = append(m.Rules, r)
	case "drivers":
		if len(m.Drivers) >= 16 {
			return errors.New("too many drivers")
		}
		d := runtime.DriverSpec{Name: name}
		if err := decode(&d, "transport command args pipe"); err != nil {
			return err
		}
		switch d.Transport {
		case "stdio":
			if strings.TrimSpace(d.Command) == "" || d.Pipe != "" {
				return errors.New("stdio requires command only")
			}
		case "pipe":
			suffix, ok := strings.CutPrefix(d.Pipe, vdp.PipePrefix)
			if !ok || !isValidModID(suffix) || d.Command != "" || len(d.Args) != 0 {
				return errors.New("invalid local VDP pipe")
			}
		default:
			return errors.New("transport must be stdio or pipe")
		}
		m.Drivers = append(m.Drivers, d)
	case "expose":
		m.Expose = &runtime.ExposeSpec{}
		return decode(m.Expose, "port origins selectors actions topics")
	case "layer":
		m.Layer = &runtime.LayerSpec{Opacity: 255, ClickThrough: true}
		if err := decode(m.Layer, "target width height opacity click_through dock frame"); err != nil {
			return err
		}
		if m.Layer.Dock != "" && m.Layer.Dock != "bottom-right" || m.Layer.Frame != "" && m.Layer.Frame != "portal" {
			return errors.New("unknown layer dock or frame")
		}
		if m.Layer.Width < 0 || m.Layer.Height < 0 || m.Layer.Width > 16384 || m.Layer.Height > 16384 {
			return errors.New("invalid layer dimensions")
		}
	case "lock":
		m.Lock = &runtime.LockSpec{}
		return decode(m.Lock, "required")
	default:
		return errors.New("unsupported top-level key or section")
	}
	return nil
}
