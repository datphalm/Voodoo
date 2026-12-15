//go:build windows

package sidecar

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/testdata/junction"
)

func TestStateAppJunction(t *testing.T) {
	s := startTestServer(t)
	outside := junction.New(t, filepath.Join(s.states.root, "app"))
	path := filepath.Join(outside, "slot"+indexSuffix)
	if err := os.WriteFile(path, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		b := request(t, s.Info(), method, "/api/state/app/slot", `{"data":1}`, http.StatusInternalServerError)
		if bytes.Contains(b, []byte("preserve")) || bytes.Contains(b, []byte(outside)) {
			t.Fatal("exposed state outside root")
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != "preserve" {
			t.Fatal("external state changed", err)
		}
		if files, err := os.ReadDir(outside); err != nil || len(files) != 1 {
			t.Fatal("unexpected external files", err)
		}
	}
}
