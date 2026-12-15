package pkgmgr

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"voodoo/internal/testdata/junction"
)

func TestDestinationWindowsAliases(t *testing.T) {
	base := filepath.Join(t.TempDir(), "Long Package Directory")
	check(t, os.Mkdir(base, 0700))
	alias := filepath.Join(t.TempDir(), "linked")
	outside := junction.New(t, alias)
	if _, err := Init(t.Context(), filepath.Join(alias, "child", "demo"), "demo"); err == nil {
		t.Fatal("accepted junction")
	}
	junction.Empty(t, outside)
	name, err := syscall.UTF16PtrFromString(base)
	check(t, err)
	buf := make([]uint16, 32768)
	n, err := syscall.GetShortPathName(name, &buf[0], uint32(len(buf)))
	check(t, err)
	if n == 0 || n >= uint32(len(buf)) {
		t.Fatal(n)
	}
	// Short names can be disabled per volume. In that case Windows
	// returns the long spelling and the case-insensitive check still runs.
	short := syscall.UTF16ToString(buf[:n])
	for i, parent := range []string{short, strings.ToUpper(base)} {
		id := []string{"first", "second"}[i]
		_, err := Init(t.Context(), filepath.Join(parent, id), id)
		check(t, err)
		if _, err := os.Stat(filepath.Join(base, id, "voodoo.lock")); err != nil {
			t.Fatal(err)
		}
	}
}
