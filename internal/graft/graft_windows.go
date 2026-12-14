package graft

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	dwm        = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "dwmapi.dll"))
	register   = dwm.NewProc("DwmRegisterThumbnail")
	update     = dwm.NewProc("DwmUpdateThumbnailProperties")
	unregister = dwm.NewProc("DwmUnregisterThumbnail")
	querySize  = dwm.NewProc("DwmQueryThumbnailSourceSize")
	user32     = syscall.NewLazyDLL("user32.dll")
	getPID     = user32.NewProc("GetWindowThreadProcessId")
	clientRect = user32.NewProc("GetClientRect")
	dpiContext = user32.NewProc("SetThreadDpiAwarenessContext")
)

func (t *Thumbnail) register() error {
	var pid uint32
	getPID.Call(t.destination, uintptr(unsafe.Pointer(&pid)))
	if pid != uint32(os.Getpid()) {
		return errors.New("graft destination must belong to this process")
	}
	if !filepath.IsAbs(dwm.Name) {
		return errors.New("Windows system directory not set")
	}
	if err := register.Find(); err != nil {
		return err
	}
	var handle uintptr
	hr, _, _ := register.Call(t.destination, t.source, uintptr(unsafe.Pointer(&handle)))
	if hr != 0 || handle == 0 {
		return fmt.Errorf("DwmRegisterThumbnail: HRESULT %#x", uint32(hr))
	}
	t.handle = handle
	return nil
}

func (t *Thumbnail) resolve(opts *Options) error {
	// Initial registration can run on a CLI worker while later updates run
	// on the per-monitor-aware overlay thread. DWM always consumes pixels.
	if dpiContext.Find() == nil {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if old, _, _ := dpiContext.Call(^uintptr(3)); old != 0 {
			defer dpiContext.Call(old)
		}
	}
	if opts.Destination == (Rect{}) {
		if ok, _, err := clientRect.Call(t.destination, uintptr(unsafe.Pointer(&opts.Destination))); ok == 0 {
			return fmt.Errorf("destination GetClientRect: %w", err)
		}
	}
	// Omitting DWM_TNP_RECTSOURCE would retain a previous crop.
	if opts.Source == (Rect{}) && (t.cropped || opts.Fit == "cover") {
		if opts.ClientOnly {
			if ok, _, err := clientRect.Call(t.source, uintptr(unsafe.Pointer(&opts.Source))); ok == 0 {
				return fmt.Errorf("source GetClientRect: %w", err)
			}
		} else {
			var size [2]int32
			if hr, _, _ := querySize.Call(t.handle, uintptr(unsafe.Pointer(&size))); hr != 0 {
				return fmt.Errorf("DwmQueryThumbnailSourceSize: HRESULT %#x", uint32(hr))
			}
			opts.Source = Rect{Right: size[0], Bottom: size[1]}
		}
	}
	if opts.Fit == "cover" {
		var err error
		opts.Source, err = cover(opts.Source, opts.Destination)
		return err
	}
	return nil
}

func (t *Thumbnail) update(data *[45]byte) error {
	if hr, _, _ := update.Call(t.handle, uintptr(unsafe.Pointer(data))); hr != 0 {
		return fmt.Errorf("DwmUpdateThumbnailProperties: HRESULT %#x", uint32(hr))
	}
	return nil
}

func (t *Thumbnail) unregister() error {
	// DWM can discard the relationship first if either HWND was destroyed.
	if hr, _, _ := unregister.Call(t.handle); hr != 0 {
		if uint32(hr) == 0x80070057 {
			for _, hwnd := range []uintptr{t.source, t.destination} {
				if tid, _, _ := getPID.Call(hwnd, 0); tid == 0 {
					return nil
				}
			}
		}
		return fmt.Errorf("DwmUnregisterThumbnail: HRESULT %#x", uint32(hr))
	}
	return nil
}
