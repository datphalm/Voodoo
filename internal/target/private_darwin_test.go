package target

import (
	"os"
	"testing"
)

func TestDarwinSystemDirectories(t *testing.T) {
	for _, path := range []string{"/var", "/tmp", "/etc"} {
		t.Run(path[1:], func(t *testing.T) {
			root, err := OpenLocalDir(path, false)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			st, err := root.Stat(".")
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.Stat(path)
			if err != nil || !os.SameFile(st, want) {
				t.Fatal(path, err)
			}
		})
	}
}
