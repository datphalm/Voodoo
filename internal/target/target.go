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
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl,omitempty"`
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

type InjectMode string

const (
	ModeCDP  InjectMode = "cdp"
	ModeAsar InjectMode = "asar"
)

type InjectOptions struct {
	ScriptPath string
	Mode       InjectMode
	Watch      bool
	DryRun     bool
	Sidecar    bool
	Attach     AttachOptions
}

type InjectedPage struct {
	TargetID string `json:"targetId"`
	Title    string `json:"title,omitempty"`
	URL      string `json:"url"`
	ScriptID string `json:"scriptId,omitempty"`
}

type PatchRecord struct {
	AppID         string    `json:"appId"`
	TargetPath    string    `json:"targetPath"`
	BackupPath    string    `json:"backupPath"`
	BootFilePath  string    `json:"bootFilePath,omitempty"`
	OrigSHA256    string    `json:"origSha256"`
	PatchedSHA256 string    `json:"patchedSha256"`
	ScriptPath    string    `json:"scriptPath"`
	PatchedAt     time.Time `json:"patchedAt"`
}

type AppliedMod struct {
	AppID        string     `json:"appId"`
	Isolated     bool       `json:"isolated,omitempty"`
	Mode         InjectMode `json:"mode"`
	ModID        string     `json:"modId"`
	ModName      string     `json:"modName"`
	Version      string     `json:"version,omitempty"`
	ManifestPath string     `json:"manifestPath"`
	EntryPath    string     `json:"entryPath"`
	Source       string     `json:"source,omitempty"`
	AppliedAt    time.Time  `json:"appliedAt"`
}

type InjectResult struct {
	AppID      string         `json:"appId"`
	Mode       InjectMode     `json:"mode"`
	Isolated   bool           `json:"isolated,omitempty"`
	PID        int            `json:"pid,omitempty"`
	Port       int            `json:"port,omitempty"`
	SidecarURL string         `json:"sidecarUrl,omitempty"`
	ScriptPath string         `json:"scriptPath"`
	ElapsedMs  float64        `json:"elapsedMs"`
	DryRun     bool           `json:"dryRun,omitempty"`
	Pages      []InjectedPage `json:"pages,omitempty"`
	Patch      *PatchRecord   `json:"patch,omitempty"`
}

type UndoOptions struct {
	Isolated bool
	Relaunch bool
}

type UndoResult struct {
	AppID            string `json:"appId"`
	Isolated         bool   `json:"isolated,omitempty"`
	CDPRestoredPages int    `json:"cdpRestoredPages"`
	PatchRestored    string `json:"patchRestored,omitempty"`
	OrigSHA256       string `json:"origSha256,omitempty"`
}

type InspectOptions struct {
	DOM      bool
	Globals  bool
	Modules  bool
	Net      bool
	Console  bool
	Selector string
	Depth    int
	Duration time.Duration
	Target   string
	Attach   AttachOptions
}

type DOMNode struct {
	Tag          string            `json:"tag"`
	ID           string            `json:"id,omitempty"`
	Classes      []string          `json:"classes,omitempty"`
	Attrs        map[string]string `json:"attrs,omitempty"`
	Rect         string            `json:"rect,omitempty"`
	Text         string            `json:"text,omitempty"`
	Children     []*DOMNode        `json:"children,omitempty"`
	MoreChildren int               `json:"moreChildren,omitempty"`
}

type DOMSummary struct {
	Title          string   `json:"title,omitempty"`
	URL            string   `json:"url"`
	ReadyState     string   `json:"readyState"`
	Viewport       string   `json:"viewport,omitempty"`
	TotalElements  int      `json:"totalElements"`
	Selector       string   `json:"selector"`
	Matched        bool     `json:"matched"`
	EmittedNodes   int      `json:"emittedNodes"`
	TruncatedNodes int      `json:"truncatedNodes,omitempty"`
	Root           *DOMNode `json:"root,omitempty"`
}

type VoodooState struct {
	Active     bool   `json:"active"`
	Script     string `json:"script,omitempty"`
	Rev        string `json:"rev,omitempty"`
	SidecarURL string `json:"sidecarUrl,omitempty"`
}

type BridgeInfo struct {
	Name   string   `json:"name"`
	Frozen bool     `json:"frozen,omitempty"`
	Keys   []string `json:"keys,omitempty"`
}

type BundlerInfo struct {
	Kind       string   `json:"kind"`
	Global     string   `json:"global,omitempty"`
	Chunks     int      `json:"chunks,omitempty"`
	Modules    int      `json:"modules,omitempty"`
	Root       string   `json:"root,omitempty"`
	Components []string `json:"components,omitempty"`
	Detail     string   `json:"detail,omitempty"`
}

type GlobalEntry struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Preview string `json:"preview,omitempty"`
}

type RuntimeSummary struct {
	NodeIntegration    bool          `json:"nodeIntegration,omitempty"`
	Voodoo             *VoodooState  `json:"voodoo,omitempty"`
	Bridges            []BridgeInfo  `json:"bridges,omitempty"`
	Bundlers           []BundlerInfo `json:"bundlers,omitempty"`
	TotalCustomGlobals int           `json:"totalCustomGlobals,omitempty"`
	Globals            []GlobalEntry `json:"globals,omitempty"`
}

type HTTPExchange struct {
	Method          string            `json:"method"`
	URL             string            `json:"url"`
	Type            string            `json:"type,omitempty"`
	Status          int               `json:"status,omitempty"`
	MimeType        string            `json:"mimeType,omitempty"`
	DurationMs      float64           `json:"durationMs,omitempty"`
	EncodedBytes    int64             `json:"encodedBytes,omitempty"`
	Error           string            `json:"error,omitempty"`
	ReqHeaders      map[string]string `json:"reqHeaders,omitempty"`
	RespHeaders     map[string]string `json:"respHeaders,omitempty"`
	PostDataPreview string            `json:"postDataPreview,omitempty"`
	BodyPreview     string            `json:"bodyPreview,omitempty"`
}

type WSFrame struct {
	Direction    string `json:"direction"`
	URL          string `json:"url"`
	Opcode       int    `json:"opcode"`
	PayloadBytes int    `json:"payloadBytes"`
	Preview      string `json:"preview,omitempty"`
	Time         string `json:"time,omitempty"`
}

type NetSummary struct {
	DurationMs    int64          `json:"durationMs"`
	TotalRequests int            `json:"totalRequests"`
	IgnoredStatic int            `json:"ignoredStatic,omitempty"`
	Requests      []HTTPExchange `json:"requests,omitempty"`
	TotalWSFrames int            `json:"totalWsFrames"`
	WebSockets    []string       `json:"webSockets,omitempty"`
	WSFrames      []WSFrame      `json:"wsFrames,omitempty"`
}

type ConsoleEntry struct {
	Level  string `json:"level"`
	Text   string `json:"text"`
	Source string `json:"source,omitempty"`
	Time   string `json:"time,omitempty"`
}

type ConsoleSummary struct {
	DurationMs   int64          `json:"durationMs"`
	TotalEntries int            `json:"totalEntries"`
	Entries      []ConsoleEntry `json:"entries,omitempty"`
}

type InspectResult struct {
	AppID      string          `json:"appId"`
	Isolated   bool            `json:"isolated,omitempty"`
	PID        int             `json:"pid,omitempty"`
	Port       int             `json:"port"`
	Page       CDPTarget       `json:"page"`
	OtherPages []CDPTarget     `json:"otherPages,omitempty"`
	ElapsedMs  float64         `json:"elapsedMs"`
	DOM        *DOMSummary     `json:"dom,omitempty"`
	Runtime    *RuntimeSummary `json:"runtime,omitempty"`
	Network    *NetSummary     `json:"network,omitempty"`
	Console    *ConsoleSummary `json:"console,omitempty"`
}

type EvalOptions struct {
	Expression string
	Target     string
	Attach     AttachOptions
}

type EvalResult struct {
	AppID     string          `json:"appId"`
	Isolated  bool            `json:"isolated,omitempty"`
	PID       int             `json:"pid,omitempty"`
	Port      int             `json:"port"`
	Page      CDPTarget       `json:"page"`
	Type      string          `json:"type"`
	Value     json.RawMessage `json:"value,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
	ElapsedMs float64         `json:"elapsedMs"`
}

type Session struct {
	AppID        string    `json:"appId"`
	PID          int       `json:"pid"`
	Port         int       `json:"port"`
	BrowserWSURL string    `json:"browserWsUrl,omitempty"`
	ExePath      string    `json:"exePath"`
	UserDataDir  string    `json:"userDataDir,omitempty"`
	Isolated     bool      `json:"isolated,omitempty"`
	KeeperPID    int       `json:"keeperPid,omitempty"`
	KeeperAddr   string    `json:"keeperAddr,omitempty"`
	KeeperToken  string    `json:"keeperToken,omitempty"`
	ScriptPath   string    `json:"scriptPath,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type Driver interface {
	Name() string
	Scan(ctx context.Context) ([]App, error)
	Attach(ctx context.Context, app App, opts AttachOptions) (*AttachResult, error)
	Inject(ctx context.Context, app App, opts InjectOptions) (*InjectResult, error)
	Watch(ctx context.Context, app App, opts InjectOptions) error
	Undo(ctx context.Context, app App, opts UndoOptions) (*UndoResult, error)
	Inspect(ctx context.Context, app App, opts InspectOptions) (*InspectResult, error)
	Eval(ctx context.Context, app App, opts EvalOptions) (*EvalResult, error)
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
	return loadJSONMap[Session](filepath.Join(DataDir(), "sessions.json"))
}

func SaveSession(s Session) error {
	sessions := LoadSessions()
	key := SessionKey(s.AppID, s.Isolated)
	if s.KeeperAddr == "" {
		if prev, ok := sessions[key]; ok && prev.PID == s.PID && prev.Port == s.Port && prev.KeeperAddr != "" {
			s.KeeperPID = prev.KeeperPID
			s.KeeperAddr = prev.KeeperAddr
			s.KeeperToken = prev.KeeperToken
			if s.ScriptPath == "" {
				s.ScriptPath = prev.ScriptPath
			}
		}
	}
	s.UpdatedAt = time.Now().UTC()
	sessions[key] = s
	return saveJSONMap(filepath.Join(DataDir(), "sessions.json"), sessions)
}

func UpdateSessionKeeper(appID string, isolated bool, pid int, addr, token, script string) error {
	sessions := LoadSessions()
	key := SessionKey(appID, isolated)
	s, ok := sessions[key]
	if !ok {
		return os.ErrNotExist
	}
	s.KeeperPID = pid
	s.KeeperAddr = addr
	s.KeeperToken = token
	s.ScriptPath = script
	s.UpdatedAt = time.Now().UTC()
	sessions[key] = s
	return saveJSONMap(filepath.Join(DataDir(), "sessions.json"), sessions)
}

func LoadPatches() map[string]PatchRecord {
	return loadJSONMap[PatchRecord](filepath.Join(DataDir(), "patches.json"))
}

func SavePatch(p PatchRecord) error {
	patches := LoadPatches()
	p.PatchedAt = time.Now().UTC()
	patches[p.AppID] = p
	return saveJSONMap(filepath.Join(DataDir(), "patches.json"), patches)
}

func DeletePatch(appID string) error {
	path := filepath.Join(DataDir(), "patches.json")
	patches := LoadPatches()
	if _, ok := patches[appID]; !ok {
		return nil
	}
	delete(patches, appID)
	return saveJSONMap(path, patches)
}

func LoadAppliedMods() map[string]AppliedMod {
	return loadJSONMap[AppliedMod](filepath.Join(DataDir(), "applied.json"))
}

func SaveAppliedMod(m AppliedMod) error {
	applied := LoadAppliedMods()
	if m.Mode == ModeAsar {
		m.Isolated = false
	}
	m.AppliedAt = time.Now().UTC()
	applied[SessionKey(m.AppID, m.Isolated)] = m
	return saveJSONMap(filepath.Join(DataDir(), "applied.json"), applied)
}

func DeleteAppliedMod(appID string, isolated bool) error {
	path := filepath.Join(DataDir(), "applied.json")
	applied := LoadAppliedMods()
	key := SessionKey(appID, isolated)
	if _, ok := applied[key]; !ok {
		return nil
	}
	delete(applied, key)
	return saveJSONMap(path, applied)
}

func loadJSONMap[T any](path string) map[string]T {
	out := map[string]T{}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return out
	}
	if json.Unmarshal(data, &out) != nil {
		return map[string]T{}
	}
	return out
}

func saveJSONMap[T any](path string, m map[string]T) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(path, data, 0o600)
}

func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".voodoo.tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
