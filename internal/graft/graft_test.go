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

func TestCenterCrop(t *testing.T) {
	wide := Rect{8, 40, 344, 229}
	for _, tc := range []struct{ src, dst, want Rect }{
		{Rect{0, 0, 640, 450}, wide, Rect{0, 45, 640, 405}},
		{Rect{10, 20, 1010, 380}, wide, Rect{190, 20, 830, 380}},
		{Rect{0, 0, 1920, 1080}, wide, Rect{0, 0, 1920, 1080}},
		{Rect{0, 0, 1, 1}, Rect{0, 0, 1, 1 << 30}, Rect{0, 0, 1, 1}},
		{Rect{0, 0, 1 << 30, 1 << 30}, Rect{0, 0, 1 << 30, 1 << 29}, Rect{0, 1 << 28, 1 << 30, 3 << 28}},
	} {
		got, err := cover(tc.src, tc.dst)
		if err != nil || got != tc.want {
			t.Fatalf("%+v: got %+v, %v", tc, got, err)
		}
	}
	for _, bad := range []Rect{{}, {Left: -1, Right: 10, Bottom: 10}, {Right: 2, Top: 8, Bottom: 4}} {
		if _, err := cover(bad, wide); err == nil {
			t.Fatal("invalid source", bad)
		}
		if _, err := cover(wide, bad); err == nil {
			t.Fatal("invalid destination", bad)
		}
	}
}
