package target

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestDataDirIgnoresRelativeConfigRoots(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, "voodoo")
	switch runtime.GOOS {
	case "windows":
		t.Setenv("LOCALAPPDATA", "relative")
		t.Setenv("APPDATA", root)
	case "linux":
		t.Setenv("XDG_CONFIG_HOME", "relative")
		t.Setenv("HOME", root)
		want = filepath.Join(root, ".config", "voodoo")
	case "darwin":
		t.Setenv("HOME", "relative")
		t.Setenv("TMPDIR", root)
	default:
		t.Skip("unsupported platform")
	}
	if got := DataDir(); got != want {
		t.Fatalf("relative config selected %q, want %q", got, want)
	}
	for _, key := range []string{"LOCALAPPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, root)
	}
	want = filepath.Join(root, "voodoo")
	if runtime.GOOS == "darwin" {
		want = filepath.Join(root, "Library", "Application Support", "voodoo")
	}
	if got := DataDir(); got != want {
		t.Fatalf("absolute config selected %q, want %q", got, want)
	}
}
