package graft

import (
	"encoding/binary"
	"testing"
)

func TestPackedProperties(t *testing.T) {
	p, err := properties(Options{Destination: Rect{1, 2, 300, 400}, Source: Rect{2, 3, 500, 600}, Opacity: 173, ClientOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 45 || p[0] != 31 || p[36] != 173 || binary.LittleEndian.Uint32(p[37:]) != 1 || binary.LittleEndian.Uint32(p[41:]) != 1 {
		t.Fatalf("DWM properties %x", p)
	}
	for i, n := range []uint32{1, 2, 300, 400, 2, 3, 500, 600} {
		if got := binary.LittleEndian.Uint32(p[4+4*i:]); got != n {
			t.Errorf("rect field %d: got %d, want %d", i, got, n)
		}
	}
	p, err = properties(Options{Destination: Rect{Right: 100, Bottom: 100}})
	if err != nil || p[0] != 29 || p[41] != 0 {
		t.Fatal(p, err)
	}
	for _, r := range []Rect{{Left: -1, Right: 1, Bottom: 1}, {Right: 1}, {Left: 20, Right: 4, Bottom: 5}} {
		if _, err := properties(Options{Destination: r}); err == nil {
			t.Fatal("invalid rect", r)
		}
	}
}
