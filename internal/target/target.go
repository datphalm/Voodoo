package target

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

type Kind string

const KindElectron Kind = "electron"

type FuseState uint8

const (
	FuseUnknown FuseState = iota
	FuseDisabled
	FuseEnabled
	FuseRemoved
	FuseInherit
)

func (s FuseState) String() string {
	switch s {
	case FuseDisabled:
		return "disabled"
	case FuseEnabled:
		return "enabled"
	case FuseRemoved:
		return "removed"
	case FuseInherit:
		return "inherit"
	default:
		return "unknown"
	}
}

func (s FuseState) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

type FuseProfile struct {
	Present                     bool      `json:"present"`
	Version                     uint8     `json:"version,omitempty"`
	Raw                         string    `json:"raw,omitempty"`
	RunAsNode                   FuseState `json:"runAsNode"`
	CookieEncryption            FuseState `json:"cookieEncryption"`
	NodeOptions                 FuseState `json:"nodeOptions"`
	NodeCliInspect              FuseState `json:"nodeCliInspect"`
	AsarIntegrity               FuseState `json:"asarIntegrity"`
	OnlyLoadAppFromAsar         FuseState `json:"onlyLoadAppFromAsar"`
	BrowserV8Snapshot           FuseState `json:"browserV8Snapshot"`
	GrantFileProtocolPrivileges FuseState `json:"grantFileProtocolPrivileges"`
	WasmTrapHandlers            FuseState `json:"wasmTrapHandlers,omitempty"`
}

type ProcInfo struct {
	PID      int  `json:"pid"`
	IsMain   bool `json:"isMain"`
	Isolated bool `json:"isolated,omitempty"`
	CDPPort  int  `json:"cdpPort,omitempty"`
}

type App struct {
	ID                     string      `json:"id"`
	Name                   string      `json:"name"`
	Kind                   Kind        `json:"kind"`
	Version                string      `json:"version,omitempty"`
	ExePath                string      `json:"exePath"`
	ResourcesDir           string      `json:"resourcesDir,omitempty"`
	AsarPath               string      `json:"asarPath,omitempty"`
	UserDataDir            string      `json:"userDataDir,omitempty"`
	HasUnpackedApp         bool        `json:"hasUnpackedApp,omitempty"`
	HasAsarIntegrityHeader bool        `json:"hasAsarIntegrityHeader,omitempty"`
	Fuses                  FuseProfile `json:"fuses"`
	Vectors                []string    `json:"vectors"`
	Running                []ProcInfo  `json:"running,omitempty"`
	ActivePort             int         `json:"activePort,omitempty"`
}

type AttachOptions struct {
	Port      int
	Relaunch  bool
	Isolated  bool
	Timeout   time.Duration
	ExtraArgs []string
}

type CDPTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type AttachResult struct {
	AppID           string      `json:"appId"`
	ExePath         string      `json:"exePath"`
	PID             int         `json:"pid,omitempty"`
	Port            int         `json:"port"`
	Reused          bool        `json:"reused"`
	Isolated        bool        `json:"isolated,omitempty"`
	UserDataDir     string      `json:"userDataDir,omitempty"`
	Browser         string      `json:"browser,omitempty"`
	ProtocolVersion string      `json:"protocolVersion,omitempty"`
	V8Version       string      `json:"v8Version,omitempty"`
	BrowserWSURL    string      `json:"browserWsUrl,omitempty"`
	Targets         []CDPTarget `json:"targets"`
}

type Session struct {
	AppID        string    `json:"appId"`
	PID          int       `json:"pid"`
	Port         int       `json:"port"`
	BrowserWSURL string    `json:"browserWsUrl,omitempty"`
	ExePath      string    `json:"exePath"`
	UserDataDir  string    `json:"userDataDir,omitempty"`
	Isolated     bool      `json:"isolated,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type Driver interface {
	Name() string
	Scan(ctx context.Context) ([]App, error)
	Attach(ctx context.Context, app App, opts AttachOptions) (*AttachResult, error)
}

func DataDir() string {
	if runtime.GOOS == "windows" {
		if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
			return filepath.Join(dir, "voodoo")
		}
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "voodoo")
	}
	return filepath.Join(os.TempDir(), "voodoo")
}

func SessionKey(appID string, isolated bool) string {
	if isolated {
		return appID + ":isolated"
	}
	return appID
}

func LoadSessions() map[string]Session {
	sessions := map[string]Session{}
	data, err := os.ReadFile(filepath.Join(DataDir(), "sessions.json"))
	if err != nil || len(data) == 0 {
		return sessions
	}
	if json.Unmarshal(data, &sessions) != nil {
		return map[string]Session{}
	}
	return sessions
}

func SaveSession(s Session) error {
	path := filepath.Join(DataDir(), "sessions.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	sessions := LoadSessions()
	s.UpdatedAt = time.Now().UTC()
	sessions[SessionKey(s.AppID, s.Isolated)] = s
	data, err := json.MarshalIndent(sessions, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
