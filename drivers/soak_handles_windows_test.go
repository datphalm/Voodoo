//go:build windows && amd64 && voodoo_stress

package drivers_test

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	soakKernel  = syscall.NewLazyDLL("kernel32.dll")
	soakCapture = soakKernel.NewProc("PssCaptureSnapshot")
	soakRelease = soakKernel.NewProc("PssFreeSnapshot")
	soakMarker  = soakKernel.NewProc("PssWalkMarkerCreate")
	soakFree    = soakKernel.NewProc("PssWalkMarkerFree")
	soakWalk    = soakKernel.NewProc("PssWalkSnapshot")
)

// Capture only this test host. Read the object types without retaining the
// object names or raw handles. PSS owns each pointer until the next walk step.
func soakHandleTypes() (map[string]int, error) {
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		return nil, err
	}
	var snapshot, marker uintptr
	const (
		capture = 4 | 8 // PSS_CAPTURE_HANDLES | PSS_CAPTURE_HANDLE_NAME_INFORMATION
		walk    = 2     // PSS_WALK_HANDLES
		noMore  = 259   // ERROR_NO_MORE_ITEMS
	)
	if code, _, _ := soakCapture.Call(uintptr(self), capture, 0, uintptr(unsafe.Pointer(&snapshot))); code != 0 {
		return nil, fmt.Errorf("capture handles: %w", syscall.Errno(code))
	}
	defer soakRelease.Call(uintptr(self), snapshot)
	if code, _, _ := soakMarker.Call(0, uintptr(unsafe.Pointer(&marker))); code != 0 {
		return nil, fmt.Errorf("marker create: %w", syscall.Errno(code))
	}
	defer soakFree.Call(marker)
	types := map[string]int{}
	for {
		var e struct { // PSS_HANDLE_ENTRY on amd64
			Handle            syscall.Handle
			Flags, ObjectType uint32
			CaptureTime       syscall.Filetime
			BasicInfo         [6]uint32
			Created           syscall.Filetime
			TypeNameLength    uint16
			TypeName          *uint16
			ObjectNameLength  uint16
			ObjectName        *uint16
			TypeSpecific      [48]byte
		}
		code, _, _ := soakWalk.Call(snapshot, walk, marker, uintptr(unsafe.Pointer(&e)), unsafe.Sizeof(e))
		if code == noMore {
			break
		}
		if code != 0 {
			return nil, fmt.Errorf("walk handles: %w", syscall.Errno(code))
		}
		if e.TypeNameLength%2 != 0 || e.TypeNameLength > 512 || (e.TypeNameLength > 0 && e.TypeName == nil) {
			return nil, fmt.Errorf("invalid type length %d", e.TypeNameLength)
		}
		types[syscall.UTF16ToString(unsafe.Slice(e.TypeName, int(e.TypeNameLength/2)))]++
	}
	return types, nil
}
