package fsclip

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

func fileID(file *os.File) (string, error) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &info); err != nil {
		return "", err
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return "", errChanged
	}
	return fmt.Sprintf("%x:%x%08x:%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.Nanoseconds()), nil
}

type blob struct {
	size uint32
	data *byte
}

func protect(data []byte, decode bool) ([]byte, error) {
	if len(data) == 0 || len(data) > 1<<20 {
		return nil, errChanged
	}
	crypt := seal
	if decode {
		crypt = unseal
	}
	in := blob{uint32(len(data)), &data[0]}
	var out blob
	const forbidUI = 1
	ok, _, err := crypt.Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, forbidUI, uintptr(unsafe.Pointer(&out)))
	if ok == 0 {
		return nil, err
	}
	defer syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(out.data))))
	return bytes.Clone(unsafe.Slice(out.data, out.size)), nil
}

const clipboardSupported = true
const unicodeText = 13

var (
	crypt32        = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "crypt32.dll"))
	seal           = crypt32.NewProc("CryptProtectData")
	unseal         = crypt32.NewProc("CryptUnprotectData")
	kernel         = syscall.NewLazyDLL("kernel32.dll")
	globalAlloc    = kernel.NewProc("GlobalAlloc")
	globalFree     = kernel.NewProc("GlobalFree")
	globalSize     = kernel.NewProc("GlobalSize")
	globalLock     = kernel.NewProc("GlobalLock")
	globalUnlock   = kernel.NewProc("GlobalUnlock")
	moveMemory     = kernel.NewProc("RtlMoveMemory")
	user           = syscall.NewLazyDLL("user32.dll")
	createWindow   = user.NewProc("CreateWindowExW")
	destroyWindow  = user.NewProc("DestroyWindow")
	getSequence    = user.NewProc("GetClipboardSequenceNumber").Call
	openClipboard  = user.NewProc("OpenClipboard").Call
	closeClipboard = user.NewProc("CloseClipboard").Call
	enumFormats    = user.NewProc("EnumClipboardFormats").Call
	getClipboard   = user.NewProc("GetClipboardData").Call
	emptyClipboard = user.NewProc("EmptyClipboard").Call
	setClipboard   = user.NewProc("SetClipboardData").Call
)

func clipSequence() uint32 {
	n, _, _ := getSequence()
	return uint32(n)
}

func memory(h uintptr, buf []uint16, write bool) error {
	p, _, err := globalLock.Call(h)
	if p == 0 {
		return err
	}
	if write {
		moveMemory.Call(p, uintptr(unsafe.Pointer(&buf[0])), uintptr(2*len(buf)))
	} else {
		moveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), p, uintptr(2*len(buf)))
	}
	// FALSE also signals successful release of the last lock.
	if ok, _, err := globalUnlock.Call(h); ok == 0 && err != syscall.Errno(0) {
		return err
	}
	return nil
}

func allocateText(data string) (uintptr, error) {
	buf, err := syscall.UTF16FromString(data)
	if err != nil {
		return 0, err
	}
	const movableZeroed = 0x42
	h, _, err := globalAlloc.Call(movableZeroed, uintptr(2*len(buf)))
	if h == 0 {
		return 0, err
	}
	if err := memory(h, buf, true); err != nil {
		globalFree.Call(h)
		return 0, err
	}
	return h, nil
}

func readClipboard() (sample, error) {
	s := sample{sequence: clipSequence()}
	var format uintptr
	plain := true
	for {
		next, _, err := enumFormats(format)
		if next == 0 {
			if err != syscall.Errno(0) {
				return sample{}, err
			}
			break
		}
		format = next
		switch format {
		case unicodeText:
			s.text = true
		case 1, 7, 16: // CF_TEXT, CF_OEMTEXT and CF_LOCALE are synthesized by Windows.
		default:
			plain = false
		}
	}
	if !s.text {
		return s, nil
	}
	h, _, err := getClipboard(unicodeText)
	if h == 0 {
		return sample{}, err
	}
	size, _, _ := globalSize.Call(h)
	if size < 2 || size > 2*(maxClipboard+8) || size%2 != 0 {
		return sample{sequence: s.sequence}, nil
	}
	buf := make([]uint16, size/2)
	if err := memory(h, buf, false); err != nil {
		return sample{}, err
	}
	end := slices.Index(buf, uint16(0))
	if end < 0 {
		return sample{}, errors.New("fsclip: unterminated clipboard text")
	}
	runes := utf16.Decode(buf[:end])
	if !slices.Equal(utf16.Encode(runes), buf[:end]) {
		return sample{}, errors.New("fsclip: malformed UTF-16")
	}
	s.data = string(runes)
	s.sequence = clipSequence()
	if len(s.data) > maxClipboard {
		return sample{sequence: s.sequence}, nil
	}
	s.writable = plain && s.sequence != 0
	return s, nil
}

func clipboardText(before *sample, data string) (sample, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var hwnd uintptr
	if before != nil {
		// EmptyClipboard needs an owning HWND for SetClipboardData to succeed.
		class, _ := syscall.UTF16PtrFromString("STATIC")
		var err error
		hwnd, _, err = createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, ^uintptr(2), 0, 0, 0)
		if hwnd == 0 {
			return sample{}, err
		}
		defer destroyWindow.Call(hwnd)
	}
	if ok, _, err := openClipboard(hwnd); ok == 0 {
		return sample{}, err
	}
	defer closeClipboard()
	current, err := readClipboard()
	if err != nil || before == nil {
		return current, err
	}
	if !current.writable || current.sequence != before.sequence || current.data != before.data {
		return sample{}, errChanged
	}
	next, err := allocateText(data)
	if err != nil {
		return sample{}, err
	}
	// Allocate both handles before clearing. Ownership passes to Windows
	// only on a successful SetClipboardData.
	backup, err := allocateText(current.data)
	if err != nil {
		globalFree.Call(next)
		return sample{}, err
	}
	if ok, _, err := emptyClipboard(); ok == 0 {
		globalFree.Call(next)
		globalFree.Call(backup)
		return sample{}, err
	}
	if ok, _, err := setClipboard(unicodeText, next); ok == 0 {
		globalFree.Call(next)
		if restored, _, restoreErr := setClipboard(unicodeText, backup); restored == 0 {
			globalFree.Call(backup)
			return sample{}, errors.Join(err, restoreErr)
		}
		return sample{}, err
	}
	globalFree.Call(backup)
	current.data, current.sequence = data, clipSequence()
	return current, nil
}
