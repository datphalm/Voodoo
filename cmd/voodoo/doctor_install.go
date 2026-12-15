package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"voodoo/internal/target"
)

func pathCheck(exe string) check {
	path, err := exec.LookPath("voodoo")
	if err != nil || !localPath(path) {
		return check{"PATH", "warn", "Cannot resolve voodoo on PATH", "Add the directory containing voodoo to PATH and reopen your terminal."}
	}
	running, err := os.Stat(exe)
	found, lookupErr := os.Stat(path)
	if err != nil || lookupErr != nil || !os.SameFile(running, found) {
		return check{"PATH", "warn", "PATH selects a different copy of voodoo", "Move the intended bin directory first on PATH and run voodoo version."}
	}
	return check{"PATH", "ok", "Resolves to the running CLI", ""}
}

// These are the only layouts owned by install.sh and install.ps1. Receipt
// content never supplies a path, even on case-insensitive filesystems.
func installNames(windows bool) []string {
	names := []string{"voodoo"}
	for _, id := range []string{"android", "audio", "fsclip", "sysmon", "native", "gfx", "vm", "net"} {
		names = append(names, "voodoo-driver-"+id)
	}
	if windows {
		for i := range names {
			names[i] += ".exe"
		}
	}
	return names
}

func parseReceipt(data []byte, windows bool) ([]string, bool) {
	names := installNames(windows)
	var hashes []string
	if windows {
		var r struct {
			Schema    int               `json:"schema"`
			PathAdded *bool             `json:"pathAdded"`
			Files     map[string]string `json:"files"`
		}
		if json.Unmarshal(data, &r, json.RejectUnknownMembers(true)) != nil || r.PathAdded == nil {
			return nil, false
		}
		switch r.Schema {
		case 1:
			names = names[:5]
		case 2:
		default:
			return nil, false
		}
		if len(r.Files) != len(names) {
			return nil, false
		}
		for _, name := range names {
			hashes = append(hashes, r.Files[name])
		}
	} else {
		lines, ok := strings.CutSuffix(string(data), "\n")
		if !ok {
			return nil, false
		}
		for line := range strings.SplitSeq(lines, "\n") {
			hash, name, ok := strings.Cut(line, "  ")
			if !ok || len(hashes) >= len(names) || name != names[len(hashes)] {
				return nil, false
			}
			hashes = append(hashes, hash)
		}
		if len(hashes) != 5 && len(hashes) != len(names) {
			return nil, false
		}
	}
	for _, hash := range hashes {
		if len(hash) != 2*sha256.Size {
			return nil, false
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return nil, false
		}
	}
	return hashes, true
}

func matchesDigest(root *os.Root, name, digest string) bool {
	const limit = 128 << 20
	f, err := target.OpenPrivateFile(root, name, limit)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, limit+1))
	return err == nil && n > 0 && n <= limit && strings.EqualFold(hex.EncodeToString(h.Sum(nil)), digest)
}

func receiptCheck(exe string) check {
	const name = "Install receipt"
	bad := check{name, "error", "Unsafe or unreadable installation directory", "Check the bin directory permissions and remove redirects before verifying the installation."}
	root, err := target.OpenLocalDir(filepath.Dir(exe), false)
	if err != nil {
		return bad
	}
	defer root.Close()
	windows := runtime.GOOS == "windows"
	receipt := ".voodoo-install.sha256"
	if windows {
		receipt = ".voodoo-install.json"
	}
	data, err := target.ReadPrivate(root, receipt, 16<<10)
	if errors.Is(err, os.ErrNotExist) {
		return check{name, "idle", "No installer receipt. SHA256 unchecked", "For manual installs, compare the download with SHA256SUMS from the release."}
	}
	bad.Detail = "Invalid or unreadable installer receipt"
	bad.Fix = "Check the original release against SHA256SUMS and reinstall into a clean directory."
	hashes, valid := parseReceipt(data, windows)
	if err != nil || !valid {
		return bad
	}
	names := installNames(windows)
	cli, err := root.Lstat(names[0])
	running, statErr := os.Stat(exe)
	if err != nil || statErr != nil || !os.SameFile(cli, running) {
		bad.Detail = "Receipt does not cover the running CLI"
		return bad
	}
	var failed []string
	for i, digest := range hashes {
		if !matchesDigest(root, names[i], digest) {
			failed = append(failed, names[i])
		}
	}
	if len(failed) != 0 {
		bad.Detail = "Missing, unreadable or SHA256 mismatch for " + strings.Join(failed, ", ")
		return bad
	}
	return check{name, "ok", fmt.Sprintf("SHA256 matches the receipt for the CLI and %d drivers", len(hashes)-1), ""}
}

// Config, saved sessions and the journal share target.DataDir. If it does
// not yet exist, test access to the nearest parent without creating files.
func dataCheck(path string) check {
	const name = "Config / data"
	bad := check{name, "error", "Directory is unavailable or redirected", "Use a local config directory without symlinks or junctions and rerun voodoo doctor."}
	for dir := path; ; dir = filepath.Dir(dir) {
		root, err := target.OpenLocalDir(dir, false)
		if errors.Is(err, os.ErrNotExist) && dir != filepath.Dir(dir) {
			continue
		}
		if err != nil {
			return bad
		}
		defer root.Close()
		info, err := root.Stat(".")
		if err != nil || !directoryAccess(dir, info, dir == path) {
			bad.Detail = "Directory permissions need attention"
			bad.Fix = "Give your account read, write and traversal access. On Unix, use owner-only mode 0700 for the voodoo directory."
			return bad
		}
		if dir != path {
			return check{name, "idle", "No data directory yet. Parent is accessible", ""}
		}
		return check{name, "ok", "Local directory with read, write and traversal access", ""}
	}
}
