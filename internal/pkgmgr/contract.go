package pkgmgr

type PackageRef struct {
	Source string `json:"source"`
	SHA256 string `json:"sha256,omitempty"`
}

type PackResult struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type PullOptions struct {
	Dest          string              `json:"dest"`
	BeforeStage   func(Receipt) error `json:"-"`
	BeforeInstall func(Receipt) error `json:"-"`
	Abort         func() error        `json:"-"`
}

type Receipt struct {
	Path     string `json:"path"`
	Stage    string `json:"stage"`
	Identity string `json:"identity"`
	SHA256   string `json:"sha256"`
}

type VerifyReport struct {
	ID           string            `json:"id"`
	Version      string            `json:"version"`
	Targets      []string          `json:"targets"`
	Capabilities CapabilityPreview `json:"capabilities"`
	SHA256       string            `json:"sha256,omitempty"`
}

type CapabilityPreview struct {
	Requested []string `json:"requested"`
	Hosts     []string `json:"hosts,omitempty"`
	Entry     string   `json:"entry,omitempty"`
}
