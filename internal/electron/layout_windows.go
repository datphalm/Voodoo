package electron

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func resourcesPath(dir string) string { return filepath.Join(dir, "resources") }

func resolveSingleRoot(root string, hint installHint) (resolvedLayout, bool) {
	directRes := filepath.Join(root, "resources")
	if hasElectronResources(directRes) {
		if exe := pickMainExe(root, hint.Exe); exe != "" {
			return resolvedLayout{RootDir: root, ExePath: exe, ResDir: directRes, Hint: hint}, true
		}
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return resolvedLayout{}, false
	}

	var versionDirs []string
	for _, ent := range entries {
		if !ent.IsDir() || shouldIgnoreDir(ent.Name()) {
			continue
		}
		sub := filepath.Join(root, ent.Name())
		if hasElectronResources(filepath.Join(sub, "resources")) {
			versionDirs = append(versionDirs, sub)
		}
	}
	if len(versionDirs) == 0 {
		return resolvedLayout{}, false
	}

	sort.Slice(versionDirs, func(i, j int) bool {
		return CompareVersion(filepath.Base(versionDirs[i]), filepath.Base(versionDirs[j])) > 0
	})

	for _, bestSub := range versionDirs {
		resDir := filepath.Join(bestSub, "resources")
		// Squirrel layout keeps the real runtime binary inside the versioned folder.
		if exe := pickMainExe(bestSub, ""); exe != "" {
			return resolvedLayout{RootDir: root, ExePath: exe, ResDir: resDir, Hint: hint}, true
		}
		// Split layout (e.g. VS Code) keeps the binary in root and resources in a commit dir.
		if exe := pickMainExe(root, hint.Exe); exe != "" {
			return resolvedLayout{RootDir: root, ExePath: exe, ResDir: resDir, Hint: hint}, true
		}
	}
	return resolvedLayout{}, false
}

func pickMainExe(dir, hintExe string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	hintBase := strings.ToLower(filepath.Base(hintExe))

	bestPath := ""
	var bestScore int64
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".exe") || isHelperExe(lower) {
			continue
		}
		info, err := ent.Info()
		// Real Electron runtime binaries statically link Chromium/V8 (>15 MB), filtering tiny stubs.
		if err != nil || info.Size() < 15*1024*1024 {
			continue
		}
		score := info.Size()
		if hintExe != "" && lower == hintBase {
			score += 1 << 40
		}
		if strings.EqualFold(strings.TrimSuffix(name, filepath.Ext(name)), filepath.Base(dir)) {
			score += 1 << 39
		}
		if score > bestScore {
			bestScore = score
			bestPath = filepath.Join(dir, name)
		}
	}
	return bestPath
}

func isHelperExe(lower string) bool {
	switch lower {
	case "update.exe", "squirrel.exe", "elevate.exe", "updater_bootstrap.exe", "updater_launcher.exe":
		return true
	}
	return strings.HasPrefix(lower, "unins") ||
		strings.Contains(lower, "crashpad") ||
		strings.HasSuffix(lower, "launcher.exe")
}
