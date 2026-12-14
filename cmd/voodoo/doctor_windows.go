package main

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"voodoo/internal/drivers/audio"
	"voodoo/internal/uia"
)

func platformChecks(ctx context.Context) []check {
	automation := check{"UIA", "ok", "Automation provider initialized", ""}
	if p, err := uia.New(ctx, uia.Options{}); err != nil || p.Close() != nil {
		automation = check{"UIA", "warn", "Automation provider unavailable", "Run in an interactive Windows desktop at the same privilege level as the target."}
	}
	sound := check{"WASAPI", "ok", "Audio device enumerator initialized", ""}
	if p, err := audio.New(audio.Config{}); err != nil || p.Close() != nil {
		sound = check{"WASAPI", "warn", "Audio device enumerator unavailable", "Check the Windows Audio service and output device settings."}
	}
	composition := check{"DWM", "warn", "Desktop composition unavailable", "Use Window Portal in an interactive Windows desktop session."}
	var enabled int32
	dwm := filepath.Join(os.Getenv("SystemRoot"), "System32", "dwmapi.dll")
	proc := syscall.NewLazyDLL(dwm).NewProc("DwmIsCompositionEnabled")
	if filepath.IsAbs(dwm) && proc.Find() == nil {
		hr, _, _ := proc.Call(uintptr(unsafe.Pointer(&enabled)))
		if int32(hr) >= 0 && enabled != 0 {
			composition = check{"DWM", "ok", "Desktop composition enabled", ""}
		}
	}
	return []check{automation, composition, sound}
}
