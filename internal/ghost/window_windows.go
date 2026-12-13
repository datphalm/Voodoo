package ghost

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	user32      = syscall.NewLazyDLL("user32.dll")
	getThread   = user32.NewProc("GetWindowThreadProcessId")
	getDesktop  = user32.NewProc("GetDesktopWindow")
	postMessage = user32.NewProc("PostMessageW")
	mapVK       = user32.NewProc("MapVirtualKeyW")
	clientRect  = user32.NewProc("GetClientRect")
	isUnicode   = user32.NewProc("IsWindowUnicode")
)

func NewWindow(hwnd uintptr) (*Window, error) {
	desktop, _, _ := getDesktop.Call()
	if hwnd == 0 || hwnd == 0xffff || hwnd == desktop || hwnd > 0xffffffff {
		return nil, errors.New("ghost requires an explicit, live window")
	}
	w := &Window{hwnd: hwnd}
	w.thread, _, _ = getThread.Call(hwnd, uintptr(unsafe.Pointer(&w.pid)))
	if w.thread == 0 || w.pid == 0 {
		return nil, errors.New("ghost window not found")
	}
	return w, nil
}

func (w *Window) post(message, wp, lp uintptr) error {
	var pid uint32
	thread, _, _ := getThread.Call(w.hwnd, uintptr(unsafe.Pointer(&pid)))
	if thread == 0 || thread != w.thread || pid != w.pid {
		return errors.New("ghost target closed or changed")
	}
	if ok, _, err := postMessage.Call(w.hwnd, message, wp, lp); ok == 0 {
		return fmt.Errorf("PostMessageW: %w", err)
	}
	return nil
}

func (w *Window) Click(ctx context.Context, x, y int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var r [4]int32
	if ok, _, err := clientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return fmt.Errorf("GetClientRect: %w", err)
	}
	if x < 0 || y < 0 || x > 32767 || y > 32767 || x >= int(r[2]) || y >= int(r[3]) {
		return errors.New("click outside client area")
	}
	point := uintptr(x) | uintptr(y)<<16
	const down, up, leftButton = 0x0201, 0x0202, 1
	if err := w.post(down, leftButton, point); err != nil {
		return err
	}
	return w.post(up, 0, point)
}

func (w *Window) Key(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	k, err := lookup(name)
	if err != nil {
		return err
	}
	// MAPVK_VK_TO_VSC_EX includes the E0/E1 prefix for extended keys.
	scan, _, _ := mapVK.Call(uintptr(k.vk), 4)
	lp := uintptr(1) | (scan&0xff)<<16
	if scan&0xff00 != 0 {
		lp |= 1 << 24
	}
	const down, up, release = 0x0100, 0x0101, 3 << 30
	if err := w.post(down, uintptr(k.vk), lp); err != nil {
		return err
	}
	return w.post(up, uintptr(k.vk), lp|release)
}

func (w *Window) Text(ctx context.Context, s string) error {
	if err := validText(s); err != nil {
		return err
	}
	if ok, _, _ := isUnicode.Call(w.hwnd); ok == 0 {
		return errors.New("text requires a Unicode window")
	}
	const wmChar = 0x0102
	for _, r := range s {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r > 0xffff {
			hi, lo := utf16.EncodeRune(r)
			if err := w.post(wmChar, uintptr(hi), 1); err != nil {
				return err
			}
			r = lo
		}
		if err := w.post(wmChar, uintptr(r), 1); err != nil {
			return err
		}
	}
	return nil
}
