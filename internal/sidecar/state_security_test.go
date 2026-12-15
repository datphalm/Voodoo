package sidecar

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func (st *stateStore) indexPath(app, slot string) string {
	return filepath.Join(st.root, app, slot+indexSuffix)
}

func TestStateRejectsTraversalAndOversizedIndices(t *testing.T) {
	s := startTestServer(t)
	info := s.Info()
	const url = "/api/state/app/slot"
	request(t, info, "PUT", url, `{"data":1}`, 200)
	index := s.states.indexPath("app", "slot")
	if err := os.Truncate(index, maxStateBytes+1); err != nil {
		t.Fatal(err)
	}
	b := request(t, info, "GET", url, "", 500)
	if bytes.Contains(b, []byte(s.states.root)) {
		t.Fatal("snapshot error contains server path")
	}
	request(t, info, "PUT", url, `{"data":2}`, 500)
	request(t, info, "DELETE", url, "", 200)
	request(t, info, "GET", "/api/state/app/..%2Fsecret", "", 403)
}

func TestStateAppLink(t *testing.T) {
	s := startTestServer(t)
	info := s.Info()
	out := t.TempDir()
	if err := os.MkdirAll(s.states.root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(s.states.root, "app")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	path := filepath.Join(out, "slot"+indexSuffix)
	if err := os.WriteFile(path, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		b := request(t, info, method, "/api/state/app/slot", `{"data":1}`, http.StatusInternalServerError)
		if bytes.Contains(b, []byte(out)) {
			t.Fatal("disclosed storage path")
		}
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "private" {
		t.Fatal("modified external file")
	}
}

func TestSidecarIgnoresMalformedMetadata(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, infoFile)
	s := startTestServer(t)
	b, _ := json.Marshal(s.Info())
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadInfo(dir); !ok {
		t.Fatal("valid metadata refused")
	}
	if err := os.Truncate(p, 17<<10); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadInfo(dir); ok {
		t.Fatal("unbounded metadata accepted")
	}
}

func TestRejectForeignLockOrStaleIdentity(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".sidecar.lock"), 0700); err != nil {
		t.Fatal(err)
	}
	if f, err := claimSidecar(dir); err == nil {
		f.Close()
		t.Fatal("claimed a nonregular lock")
	}
	s := startTestServer(t)
	other := s.Info()
	other.PID++
	if _, err := probeStatus(t.Context(), other); err == nil {
		t.Fatal("accepted stale Sidecar identity")
	}
}
