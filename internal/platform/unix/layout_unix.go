//go:build darwin || linux

package unix

import (
	"os"
	"path/filepath"
	"strings"
)

func helper(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return strings.Contains(name, ".so") || strings.Contains(name, "helper") || strings.Contains(name, "crashpad") || strings.Contains(name, "sandbox")
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

// Prefer a known entry point; auxiliary helpers are not valid browser targets.
func ElectronLayout(root, hintExe string) (exe, res string, ok bool) {
	root = filepath.Clean(root)
	bin := root
	res = filepath.Join(root, "resources")
	if filepath.Base(root) == "MacOS" && filepath.Base(filepath.Dir(root)) == "Contents" {
		root = filepath.Dir(root)
	}
	if strings.HasSuffix(root, ".app") {
		root = filepath.Join(root, "Contents")
	}
	if filepath.Base(root) == "Contents" {
		bin = filepath.Join(root, "MacOS")
		res = filepath.Join(root, "Resources")
	}
	present := false
	for _, file := range []string{"app.asar", "electron.asar", filepath.Join("app", "package.json")} {
		if info, err := os.Stat(filepath.Join(res, file)); err == nil && info.Mode().IsRegular() {
			present = true
			break
		}
	}
	if !present {
		return "", "", false
	}
	if filepath.Dir(hintExe) == bin && !helper(hintExe) && executable(hintExe) {
		return hintExe, res, true
	}
	name := filepath.Base(root)
	if bin != root {
		name = strings.TrimSuffix(filepath.Base(filepath.Dir(root)), ".app")
	}
	for _, candidate := range []string{name, strings.ToLower(name), strings.ReplaceAll(strings.ToLower(name), " ", "-"), "Electron"} {
		path := filepath.Join(bin, candidate)
		if executable(path) {
			return path, res, true
		}
	}
	entries, _ := os.ReadDir(bin)
	var best int64
	for _, entry := range entries {
		name := entry.Name()
		if helper(name) {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 && info.Size() > best {
			best = info.Size()
			exe = filepath.Join(bin, name)
		}
	}
	return exe, res, exe != ""
}
