package fsclip

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"voodoo/internal/graph"
)

// Replace all clipboard entry points. Data buffers still use real movable
// Win32 memory and the write path owns a real, message-only STATIC window.
type board struct {
	h                              uintptr
	sequence                       uintptr
	open, closed                   int
	mixed, noText, busy, denyEmpty bool
	failWrites                     int
}

func privateBoard(t *testing.T, initial string) *board {
	t.Helper()
	seq, open, close, enum, get, empty, set := getSequence, openClipboard, closeClipboard, enumFormats, getClipboard, emptyClipboard, setClipboard
	b := &board{sequence: 1}
	zero := syscall.Errno(0)
	free := func() {
		if b.h == 0 {
			return
		}
		flags, _, _ := kernel.NewProc("GlobalFlags").Call(b.h)
		if flags&0xff != 0 || flags == 0x8000 {
			t.Errorf("unreleased or invalid memory, flags %x", flags)
		}
		if h, _, err := globalFree.Call(b.h); h != 0 {
			t.Error(err)
		}
		b.h = 0
	}
	t.Cleanup(func() {
		getSequence, openClipboard, closeClipboard, enumFormats, getClipboard, emptyClipboard, setClipboard = seq, open, close, enum, get, empty, set
		free()
		if b.open != b.closed {
			t.Errorf("open %d close %d", b.open, b.closed)
		}
	})
	getSequence = func(...uintptr) (uintptr, uintptr, error) { return b.sequence, 0, zero }
	openClipboard = func(...uintptr) (uintptr, uintptr, error) {
		if b.busy {
			return 0, 0, syscall.ERROR_ACCESS_DENIED
		}
		b.open++
		return 1, 0, zero
	}
	closeClipboard = func(...uintptr) (uintptr, uintptr, error) { b.closed++; return 1, 0, zero }
	enumFormats = func(args ...uintptr) (uintptr, uintptr, error) {
		switch args[0] {
		case 0:
			if !b.noText {
				return unicodeText, 0, zero
			}
		case unicodeText:
			return 16, 0, zero
		case 16:
			if b.mixed {
				return 2, 0, zero
			}
		}
		return 0, 0, zero
	}
	getClipboard = func(...uintptr) (uintptr, uintptr, error) { return b.h, 0, zero }
	emptyClipboard = func(...uintptr) (uintptr, uintptr, error) {
		if b.denyEmpty {
			return 0, 0, syscall.ERROR_ACCESS_DENIED
		}
		free()
		b.sequence++
		return 1, 0, zero
	}
	setClipboard = func(args ...uintptr) (uintptr, uintptr, error) {
		if b.failWrites > 0 {
			b.failWrites--
			return 0, 0, syscall.ERROR_ACCESS_DENIED
		}
		if b.h != 0 || args[0] != unicodeText || args[1] == 0 {
			t.Error("bad handle transfer")
		}
		b.h = args[1]
		b.sequence++
		return b.h, 0, zero
	}
	var err error
	b.h, err = allocateText(initial)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestClipboardTransactions(t *testing.T) {
	const initial = "Tiếng Việt 🎵\r\n"
	b := privateBoard(t, initial)
	d, err := New("", true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := t.Context()
	ref := graph.CellRef{Node: "clipboard", Name: "text"}
	nodes, err := d.Query(ctx, graph.Selector{CSS: "clipboard"})
	if err != nil || len(nodes) != 1 || len(nodes[0].Cells) != 2 || !nodes[0].Cells[0].Writable || nodes[0].Cells[1].Name != "sequence" {
		t.Fatal(nodes, err)
	}
	original, _ := json.Marshal(initial)
	check := func() {
		t.Helper()
		c, err := d.Read(ctx, ref)
		if err != nil || string(c.Value) != string(original) {
			t.Fatal(c, err)
		}
	}
	check()
	if b.open != 1 {
		t.Fatal("same sequence reread")
	}
	a := mutate(t, d, "clipboard", "A")
	later := mutate(t, d, "clipboard", "🐳")
	if err := d.Rollback(ctx, later.UndoID); err != nil {
		t.Fatal(err)
	}
	if err := d.Rollback(ctx, a.UndoID); err != nil {
		t.Fatal(err)
	}
	check()
	w := graph.Write{Cell: ref, Value: json.RawMessage(`"new"`)}
	b.denyEmpty = true
	if _, err := d.Write(ctx, w); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatal(err)
	}
	b.denyEmpty = false
	b.failWrites = 1
	if _, err := d.Write(ctx, w); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatal(err)
	}
	check()
	b.mixed = true
	b.sequence++
	if _, err := d.Write(ctx, w); err == nil {
		t.Fatal("discarded non-text formats")
	}
	b.noText = true
	b.sequence++
	if _, err := d.Read(ctx, ref); err == nil {
		t.Fatal("non-text clipboard")
	}
	b.noText, b.mixed, b.busy = false, false, true
	b.sequence++
	if _, err := d.Read(ctx, ref); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatal(err)
	}
	b.busy = false
	check()
	fx := mutate(t, d, "clipboard", "temporary")
	b.sequence++
	if err := d.Rollback(ctx, fx.UndoID); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	if err := d.Close(); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
}

func TestClipboardFailures(t *testing.T) {
	wal := owned(t)
	b := privateBoard(t, "original")
	d, err := New("", true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := t.Context()
	w := graph.Write{Cell: graph.CellRef{Node: "clipboard", Name: "text"}, Value: json.RawMessage(`"new"`)}
	b.failWrites = 1
	if _, err := d.Write(ctx, w); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatal(err)
	}
	pending(t, wal, 0)
	b.failWrites = 2
	if _, err := d.Write(ctx, w); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatal(err)
	}
	pending(t, wal, 1)
	if _, err := protect(nil, true); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	enumFormats = func(...uintptr) (uintptr, uintptr, error) { return 0, 0, syscall.ERROR_ACCESS_DENIED }
	if _, err := clipboardText(nil, ""); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatal(err)
	}
}

func TestClipboardCodec(t *testing.T) {
	if _, err := allocateText("bad\x00data"); err == nil {
		t.Fatal("embedded NUL")
	}
	for _, s := range []string{"", "a", "😀に", "\ufffd", strings.Repeat("t", maxClipboard), strings.Repeat("é", maxClipboard/2+1), strings.Repeat("t", maxClipboard+10)} {
		t.Run("roundtrip", func(t *testing.T) {
			privateBoard(t, s)
			got, err := clipboardText(nil, "")
			if err != nil || got.text != (len(s) <= maxClipboard) || got.text && got.data != s {
				t.Fatalf("source %d, got %d bytes, text %t %v", len(s), len(got.data), got.text, err)
			}
		})
	}
	b := privateBoard(t, "test")
	if err := memory(b.h, []uint16{0xd800, 0}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := clipboardText(nil, ""); err == nil {
		t.Fatal("invalid surrogate")
	}
	n, _, _ := globalSize.Call(b.h)
	buf := make([]uint16, n/2)
	for i := range buf {
		buf[i] = 'x'
	}
	if err := memory(b.h, buf, true); err != nil {
		t.Fatal(err)
	}
	if _, err := clipboardText(nil, ""); err == nil {
		t.Fatal("missing terminator")
	}
}

func TestProtectedClipboardRecovery(t *testing.T) {
	const initial = "private-confidential-" + "☕"
	ctx := t.Context()
	wal := owned(t)
	b := privateBoard(t, initial)
	d, err := New("", true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	mutate(t, d, "clipboard", "private-new-contents")
	mutate(t, d, "clipboard", "private-nested")
	claims := pending(t, wal, 2)
	payload, err := os.ReadFile(filepath.Join(wal.Dir, "journal.jsonl"))
	if err != nil || strings.Contains(string(payload), "private-") {
		t.Fatal("plaintext clipboard content", err)
	}
	d.undo = nil
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	b.mixed = true
	if _, err := wal.Recover(ctx); !errors.Is(err, errChanged) {
		t.Fatal("mixed clipboard overwritten", err)
	}
	pending(t, wal, 2)
	b.mixed = false
	if report, err := wal.Recover(ctx); err != nil || len(report.Recovered) != 2 {
		t.Fatal(report, err)
	}
	if err := Recover(ctx, claims[0].Receipt); err != nil {
		t.Fatal(err)
	}
	current, err := clipboardText(nil, "")
	if err != nil || current.data != initial {
		t.Fatal("wrong restored clipboard", err)
	}
	var r recovery
	if err := json.Unmarshal(claims[0].Receipt, &r); err != nil {
		t.Fatal(err)
	}
	r.Protected[len(r.Protected)/2] ^= 0xff
	data, _ := json.Marshal(r)
	if err := Recover(ctx, data); err == nil {
		t.Fatal("corrupt encrypted receipt")
	}
}

func TestClipboardHandleBalance(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	b := privateBoard(t, "initial")
	d, err := New("", true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	proc, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	handles := kernel.NewProc("GetProcessHandleCount")
	gui := user.NewProc("GetGuiResources")
	count := func() [3]uintptr {
		var n uint32
		if ok, _, err := handles.Call(uintptr(proc), uintptr(unsafe.Pointer(&n))); ok == 0 {
			t.Fatal(err)
		}
		gdi, _, _ := gui.Call(uintptr(proc), 0)
		u, _, _ := gui.Call(uintptr(proc), 1)
		return [3]uintptr{uintptr(n), gdi, u}
	}
	roundtrip := func() {
		fx := mutate(t, d, "clipboard", "scratch")
		if err := d.Rollback(t.Context(), fx.UndoID); err != nil {
			t.Fatal(err)
		}
	}
	// Force worker creation before sampling. Each new runtime thread owns
	// several kernel handles, even when the clipboard is idle.
	cold := count()
	for range 4 {
		for range 16 {
			roundtrip()
		}
		runtime.GC()
	}
	before := count()
	t.Logf("initial process/GDI/USER %v, warmed %v", cold, before)
	for range 64 {
		roundtrip()
	}
	after := count()
	t.Logf("64 write/rollback cycles, process/GDI/USER %v -> %v, open/close %d/%d", before, after, b.open, b.closed)
	if after[0] > before[0]+2 || after[1] > before[1] || after[2] > before[2] || b.open != b.closed {
		t.Fatal("clipboard lifetime drift")
	}
}
