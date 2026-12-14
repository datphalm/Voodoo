package chromium

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"voodoo/internal/target"
)

func TestResolveRequiresExplicitDirectoryForLocalExecutable(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(key, root)
	}
	t.Setenv("PATH", filepath.Join(root, "bin"))
	name := "chrome"
	installed := filepath.Join(root, "bin", "google-chrome")
	switch runtime.GOOS {
	case "windows":
		name = "chrome.exe"
		installed = filepath.Join(root, "Google", "Chrome", "Application", name)
	case "darwin":
		installed = filepath.Join(root, "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome")
	}
	if err := os.MkdirAll(filepath.Dir(installed), 0700); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(root, name)
	for _, path := range []string{local, installed} {
		if err := os.WriteFile(path, []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	app, matched, err := Resolve(t.Context(), name)
	if err != nil || !matched || app.ID != "chrome" || app.ExePath == local || !filepath.IsAbs(app.ExePath) {
		t.Fatalf("resolved bare name to %q: %v", app.ExePath, err)
	}
	// Explicit paths must work even without an installed browser on PATH.
	t.Setenv("PATH", "")
	app, matched, err = Resolve(t.Context(), local)
	if err != nil || !matched || app.ExePath != local {
		t.Fatalf("resolved explicit path to %q: %v", app.ExePath, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(local, 0600); err != nil {
			t.Fatal(err)
		}
		if _, matched, err := Resolve(t.Context(), local); !matched || err == nil {
			t.Error("accepted a non-executable path")
		}
	}
}

func TestProfilePathCase(t *testing.T) {
	if samePath("Profiles/Chrome", "profiles/chrome") != (runtime.GOOS == "windows") {
		t.Fatal("incorrect platform case comparison")
	}
	if !samePath("profiles/chrome", "profiles/chrome") || samePath("profiles/alias/../chrome", "profiles/chrome") {
		t.Fatal("accepted an ambiguous profile path")
	}
}

func TestAttachRefusesForeignProfileBeforeCreation(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "LOCALAPPDATA"} {
		t.Setenv(key, root)
	}
	exe := "chrome"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	app := browserApp("chrome", "Google Chrome", filepath.Join(root, exe))
	app.UserDataDir = filepath.Join(root, "personal")
	// A reserved flag also prevents launching in the event of a regression.
	_, err := New().Attach(t.Context(), app, target.AttachOptions{ExtraArgs: []string{"--remote-debugging-port=2"}})
	if err == nil || !strings.Contains(err.Error(), "profile") {
		t.Fatalf("expected profile error, got %v", err)
	}
	if _, err := os.Stat(app.UserDataDir); !os.IsNotExist(err) {
		t.Fatalf("unexpected profile creation: %v", err)
	}
}
