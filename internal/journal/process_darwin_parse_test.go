package journal

import (
	"errors"
	"os"
	"testing"
)

func TestParseDarwinPS(t *testing.T) {
	id, err := parseDarwinPS("  4210 S+   Mon Dec 14 10:56:13 2026\n", true, 4210)
	if err != nil || id != "4210:Mon Dec 14 10:56:13 2026" {
		t.Fatalf("unexpected running identity: id=%q err=%v", id, err)
	}
	if id2, err := parseDarwinPS("  4210 S+   Mon Dec 14 10:56:13 2026\n", false, 9999); err != nil || id2 != id {
		t.Fatalf("checkParent=false failed: id=%q err=%v", id2, err)
	}
	if _, err := parseDarwinPS("  4210 S+   Mon Dec 14 10:56:13 2026\n", true, 9999); err == nil || errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("expected non-child error, got %v", err)
	}
	for _, raw := range []string{"", "   \n", "  4210 Z+   Mon Dec 14 10:56:13 2026\n", "  4210 Z    Mon Dec 14 10:56:13 2026\n"} {
		if _, err := parseDarwinPS(raw, false, 4210); !errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("expected ErrProcessDone for %q, got %v", raw, err)
		}
	}
	for _, bad := range []string{"bad", "abc S+ Mon", "-1 S+ Mon"} {
		if _, err := parseDarwinPS(bad, false, 4210); err == nil || errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("expected parse error for %q, got %v", bad, err)
		}
	}
}
