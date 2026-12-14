package runtime

import (
	"strings"

	"voodoo/internal/target"
)

type ModMeta struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Description  string   `json:"description,omitempty"`
	Entry        string   `json:"entry"`
	Targets      []string `json:"targets"`
	Capabilities []string `json:"capabilities,omitempty"`
	Schema       int      `json:"schema,omitempty"`
	Priority     int32    `json:"priority,omitempty"`
}

type Anchors struct {
	Selectors []string `json:"selectors,omitempty"`
	Globals   []string `json:"globals,omitempty"`
	Bridges   []string `json:"bridges,omitempty"`
}

type Manifest struct {
	Mod        ModMeta            `json:"mod"`
	Anchors    Anchors            `json:"anchors"`
	Intercepts []target.Intercept `json:"intercepts,omitempty"`
	Rules      []Rule             `json:"rules,omitempty"`
	Drivers    []DriverSpec       `json:"drivers,omitempty"`
	Expose     *ExposeSpec        `json:"expose,omitempty"`
	Layer      *LayerSpec         `json:"layer,omitempty"`
	Lock       *LockSpec          `json:"lock,omitempty"`
}

type Rule struct {
	Name      string `json:"name"`
	Trigger   string `json:"trigger"`
	Transform string `json:"transform,omitempty"`
	Predicate string `json:"predicate,omitempty"`
	Action    string `json:"action"`
	Selector  string `json:"selector,omitempty"`
	Args      string `json:"args,omitempty"`
}

type DriverSpec struct {
	Name      string   `json:"name"`
	Transport string   `json:"transport"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	Pipe      string   `json:"pipe,omitempty"`
}

type ExposeSpec struct {
	Port      uint16   `json:"port"`
	Origins   []string `json:"origins,omitempty"`
	Selectors []string `json:"selectors,omitempty"`
	Actions   []string `json:"actions,omitempty"`
	Topics    []string `json:"topics,omitempty"`
}

type LayerSpec struct {
	Dock         string `json:"dock,omitempty"`
	Frame        string `json:"frame,omitempty"`
	Target       string `json:"target"`
	Width        int32  `json:"width"`
	Height       int32  `json:"height"`
	Opacity      uint8  `json:"opacity"`
	ClickThrough bool   `json:"clickThrough"`
}

type LockSpec struct {
	Required bool `json:"required"`
}

type LockFile struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

func (m Manifest) NeedsSidecar() bool {
	if len(m.Rules) != 0 || len(m.Drivers) != 0 || m.Expose != nil || m.Layer != nil {
		return true
	}
	for _, r := range m.Intercepts {
		if r.Sandbox != "" {
			return true
		}
	}
	for _, c := range m.Mod.Capabilities {
		switch c {
		case "sidecar", "room", "bus", "state", "relay":
			return true
		}
	}
	return false
}

func (m Manifest) MatchesApp(app target.App) bool {
	for _, t := range m.Mod.Targets {
		if t == "*" {
			return true
		}
		q := strings.ToLower(strings.TrimSpace(t))
		if q == "vscode" || q == "vs-code" {
			q = "code"
		}
		if q != "" && (strings.EqualFold(app.ID, q) || strings.EqualFold(app.Name, q) || strings.EqualFold(app.Name, t)) {
			return true
		}
	}
	return false
}
