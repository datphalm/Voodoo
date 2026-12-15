package target

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const Version = "2.0.0"

type Kind string

const (
	KindElectron Kind = "electron"
	KindChromium Kind = "chromium"
)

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

func (a App) RequiresIsolation() bool {
	switch a.Kind {
	case KindChromium:
		return a.ActivePort == 0
	case KindElectron:
		exe := filepath.Base(a.ExePath)
		return a.ID == "discord" || a.ID == "obsidian" || strings.EqualFold(exe, "Discord.exe") || strings.EqualFold(exe, "Obsidian.exe")
	}
	return false
}

type AttachOptions struct {
	Tab       string
	URL       string
	Port      int
	Relaunch  bool
	Isolated  bool
	Timeout   time.Duration
	ExtraArgs []string
}

type CDPTarget struct {
	OpenerID             string `json:"openerId,omitempty"`
	CanAccessOpener      bool   `json:"canAccessOpener,omitempty"`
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
	SourceHWND uintptr
	Mod        *AppliedMod
	Locked     bool
	Intercepts []Intercept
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
	BootSHA256    string    `json:"bootSha256,omitempty"`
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
	Managed    bool              `json:"managed,omitempty"`
	Endpoints  map[string]string `json:"endpoints,omitempty"`
	AppID      string            `json:"appId"`
	Mode       InjectMode        `json:"mode"`
	Isolated   bool              `json:"isolated,omitempty"`
	PID        int               `json:"pid,omitempty"`
	Port       int               `json:"port,omitempty"`
	SidecarURL string            `json:"sidecarUrl,omitempty"`
	ScriptPath string            `json:"scriptPath"`
	ElapsedMs  float64           `json:"elapsedMs"`
	DryRun     bool              `json:"dryRun,omitempty"`
	Pages      []InjectedPage    `json:"pages,omitempty"`
	Patch      *PatchRecord      `json:"patch,omitempty"`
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
	Managed      bool      `json:"managed,omitempty"`
	AppID        string    `json:"appId"`
	PID          int       `json:"pid"`
	Port         int       `json:"port"`
	BrowserWSURL string    `json:"browserWsUrl,omitempty"`
	ExePath      string    `json:"exePath"`
	UserDataDir  string    `json:"userDataDir,omitempty"`
	Isolated     bool      `json:"isolated,omitempty"`
	TabID        string    `json:"tabId,omitempty"`
	KeeperPID    int       `json:"keeperPid,omitempty"`
	KeeperClaim  string    `json:"keeperClaim,omitempty"`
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
		if dir := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(dir) {
			return filepath.Join(dir, "voodoo")
		}
	}
	if dir, err := os.UserConfigDir(); err == nil && filepath.IsAbs(dir) {
		return filepath.Join(dir, "voodoo")
	}
	// A relative XDG_CONFIG_HOME is invalid. Use the XDG default instead
	// of moving session and journal state into a shared temporary folder.
	if home := os.Getenv("HOME"); runtime.GOOS == "linux" && filepath.IsAbs(home) {
		return filepath.Join(home, ".config", "voodoo")
	}
	return filepath.Join(os.TempDir(), "voodoo")
}

func SessionKey(appID string, isolated bool) string {
	if isolated {
		return appID + ":isolated"
	}
	return appID
}

func LoadSessions() map[string]Session { return loadRecords[Session]("sessions.json") }

func SaveSession(s Session) error {
	return editRecords("sessions.json", func(sessions map[string]Session) (bool, error) {
		key := SessionKey(s.AppID, s.Isolated)
		prev, ok := sessions[key]
		if ok && s.KeeperAddr == "" && prev.PID == s.PID && prev.Port == s.Port && prev.BrowserWSURL == s.BrowserWSURL && prev.ExePath == s.ExePath && prev.UserDataDir == s.UserDataDir {
			return false, nil
		}
		s.UpdatedAt = time.Now().UTC()
		sessions[key] = s
		return true, nil
	})
}

func (k Session) RegisterKeeper() error {
	return editRecords("sessions.json", func(sessions map[string]Session) (bool, error) {
		key := SessionKey(k.AppID, k.Isolated)
		s, ok := sessions[key]
		if !ok || s.BrowserWSURL != k.BrowserWSURL {
			return false, os.ErrNotExist
		}
		if s.KeeperToken != "" && (s.KeeperToken != k.KeeperToken || s.KeeperClaim != k.KeeperClaim) {
			return false, os.ErrExist
		}
		s.KeeperPID, s.KeeperAddr, s.KeeperToken, s.KeeperClaim = k.KeeperPID, k.KeeperAddr, k.KeeperToken, k.KeeperClaim
		s.ScriptPath, s.TabID, s.Managed = k.ScriptPath, k.TabID, k.Managed
		s.UpdatedAt = time.Now().UTC()
		sessions[key] = s
		return true, nil
	})
}

func (k Session) ClearKeeper() {
	_ = editRecords("sessions.json", func(sessions map[string]Session) (bool, error) {
		key := SessionKey(k.AppID, k.Isolated)
		s := sessions[key]
		if k.KeeperToken == "" || s.KeeperToken != k.KeeperToken || s.KeeperClaim != k.KeeperClaim {
			return false, nil
		}
		s.KeeperPID, s.KeeperAddr, s.KeeperToken, s.KeeperClaim, s.ScriptPath, s.TabID, s.Managed = 0, "", "", "", "", "", false
		s.UpdatedAt = time.Now().UTC()
		sessions[key] = s
		return true, nil
	})
}

func LoadPatches() map[string]PatchRecord { return loadRecords[PatchRecord]("patches.json") }

func SavePatch(p PatchRecord) error {
	p.PatchedAt = time.Now().UTC()
	return setRecord("patches.json", p.AppID, &p)
}

func DeletePatch(appID string) error {
	return setRecord[PatchRecord]("patches.json", appID, nil)
}

func LoadAppliedMods() map[string]AppliedMod { return loadRecords[AppliedMod]("applied.json") }

func SaveAppliedMod(m AppliedMod) error {
	if m.Mode == ModeAsar {
		m.Isolated = false
	}
	m.AppliedAt = time.Now().UTC()
	return editRecords("applied.json", func(records map[string]AppliedMod) (bool, error) {
		key := SessionKey(m.AppID, m.Isolated)
		if m.Mode == ModeCDP {
			for k, old := range records {
				if old.AppID == m.AppID && old.Isolated == m.Isolated && old.ModID == m.ModID && old.Mode == m.Mode {
					records[k] = m
					return true, nil
				}
			}
			if _, ok := records[key]; ok {
				key += ":" + m.ModID
			}
		}
		records[key] = m
		return true, nil
	})
}

func DeleteAppliedMod(appID string, isolated bool) error {
	return DeleteModRecord(appID, isolated, "")
}

func DeleteModRecord(appID string, isolated bool, modID string) error {
	return editRecords("applied.json", func(records map[string]AppliedMod) (bool, error) {
		changed := false
		for k, r := range records {
			if r.AppID == appID && r.Isolated == isolated && (modID == "" || r.ModID == modID) {
				delete(records, k)
				changed = true
			}
		}
		return changed, nil
	})
}

func setRecord[T any](name, key string, value *T) error {
	return editRecords(name, func(m map[string]T) (bool, error) {
		if value == nil {
			_, ok := m[key]
			delete(m, key)
			return ok, nil
		}
		m[key] = *value
		return true, nil
	})
}

func loadRecords[T any](name string) map[string]T {
	m, _ := records[T](name, nil)
	return m
}

func editRecords[T any](name string, edit func(map[string]T) (bool, error)) error {
	_, err := records(name, edit)
	return err
}

// Lock a stable file across read-modify-rename. On Windows an open reader can also block rename.
func records[T any](name string, edit func(map[string]T) (bool, error)) (map[string]T, error) {
	dir := DataDir()
	flags := os.O_RDONLY
	if edit != nil {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		flags = os.O_CREATE | os.O_RDWR
	}
	f, err := os.OpenFile(filepath.Join(dir, ".records.lock"), flags, 0600)
	if err == nil {
		defer f.Close()
		if err := lockRecords(f, edit != nil); err != nil {
			return nil, err
		}
	} else if edit != nil || !os.IsNotExist(err) {
		return nil, err
	}
	path := filepath.Join(dir, name)
	m := map[string]T{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &m); err != nil || m == nil {
			return nil, &os.PathError{Op: "decode", Path: path, Err: os.ErrInvalid}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if edit == nil {
		return m, nil
	}
	if changed, err := edit(m); err != nil || !changed {
		return nil, err
	}
	data, err = json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return nil, AtomicWriteFile(path, data, 0600)
}

func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".voodoo-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(perm); err == nil {
		_, err = f.Write(data)
	}
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	for attempt := 0; ; attempt++ {
		err = os.Rename(f.Name(), path)
		if err == nil || runtime.GOOS != "windows" || attempt == 3 {
			return err
		}
		// A reader without FILE_SHARE_DELETE can briefly prevent replacement.
		time.Sleep(15 * time.Millisecond)
	}
}
