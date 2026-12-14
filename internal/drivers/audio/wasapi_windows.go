//go:build windows

package audio

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"voodoo/internal/graph"
)

var (
	ole       = syscall.NewLazyDLL("ole32.dll")
	coInit    = ole.NewProc("CoInitializeEx")
	coUninit  = ole.NewProc("CoUninitialize")
	create    = ole.NewProc("CoCreateInstance")
	free      = ole.NewProc("CoTaskMemFree")
	kernel    = syscall.NewLazyDLL("kernel32.dll")
	strlen    = kernel.NewProc("lstrlenW")
	imageName = kernel.NewProc("QueryFullProcessImageNameW")

	clsEnumerator = syscall.GUID{Data1: 0xbcde0395, Data2: 0xe52f, Data3: 0x467c, Data4: [8]byte{0x8e, 0x3d, 0xc4, 0x57, 0x92, 0x91, 0x69, 0x2e}}
	iidEnumerator = syscall.GUID{Data1: 0xa95664d2, Data2: 0x9614, Data3: 0x4f35, Data4: [8]byte{0xa7, 0x46, 0xde, 0x8d, 0xb6, 0x36, 0x17, 0xe6}}
	iidManager    = syscall.GUID{Data1: 0x77aa99a0, Data2: 0x1bd6, Data3: 0x484f, Data4: [8]byte{0x8b, 0xc7, 0x2c, 0x65, 0x4c, 0x9a, 0x9b, 0x6f}}
	iidControl    = syscall.GUID{Data1: 0xbfb7ff88, Data2: 0x7239, Data3: 0x4fc9, Data4: [8]byte{0x8f, 0xa2, 0x07, 0xc9, 0x50, 0xbe, 0x9c, 0x6d}}
	iidVolume     = syscall.GUID{Data1: 0x87ce5498, Data2: 0x68d6, Data3: 0x44e5, Data4: [8]byte{0x92, 0x15, 0x6d, 0xa4, 0x7e, 0xf8, 0x83, 0xd8}}
	iidMeter      = syscall.GUID{Data1: 0xc02216f6, Data2: 0x8c67, Data3: 0x4b5b, Data4: [8]byte{0x9d, 0, 0xd0, 8, 0xe7, 0x3e, 0, 0x64}}
)

type object struct{ vt *[18]uintptr }

func (o *object) release() uint32 {
	n, _, _ := syscall.SyscallN(o.vt[2], uintptr(unsafe.Pointer(o)))
	return uint32(n)
}

func failure(method string, hr uintptr) error {
	return fmt.Errorf("audio: %s: HRESULT 0x%08x", method, uint32(hr))
}

// Never dispatch through a missing COM interface during device churn.
func interfaceResult(method string, hr uintptr, v *object) error {
	if int32(hr) < 0 {
		return failure(method, hr)
	}
	if v == nil {
		return fmt.Errorf("audio: %s returned no interface", method)
	}
	return nil
}

func (o *object) get(slot int, out unsafe.Pointer) int32 {
	hr, _, _ := syscall.SyscallN(o.vt[slot], uintptr(unsafe.Pointer(o)), uintptr(out))
	return int32(hr)
}

func (o *object) query(iid *syscall.GUID) (*object, error) {
	var v *object
	hr, _, _ := syscall.SyscallN(o.vt[0], uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&v)))
	if err := interfaceResult("QueryInterface", hr, v); err != nil {
		return nil, err
	}
	return v, nil
}

func (o *object) text(slot int) string {
	var s *uint16
	hr := o.get(slot, unsafe.Pointer(&s))
	if s == nil {
		return ""
	}
	defer free.Call(uintptr(unsafe.Pointer(s)))
	n, _, _ := strlen.Call(uintptr(unsafe.Pointer(s)))
	if hr < 0 || n > 32768 {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(s, n))
}

// IMMDeviceCollection and IAudioSessionEnumerator both use slots 3/4 for count/item.
func (o *object) each(visit func(*object) error) error {
	var count uint32
	if hr := o.get(3, unsafe.Pointer(&count)); hr < 0 {
		return failure("GetCount", uintptr(hr))
	}
	if count > 4096 {
		return errors.New("audio: excessive collection size")
	}
	for i := range count {
		var item *object
		hr, _, _ := syscall.SyscallN(o.vt[4], uintptr(unsafe.Pointer(o)), uintptr(i), uintptr(unsafe.Pointer(&item)))
		if err := interfaceResult("GetItem", hr, item); err != nil {
			return err
		}
		err := visit(item)
		item.release()
		if err != nil {
			return err
		}
	}
	return nil
}

type channel struct {
	session
	control, volumeControl, meter *object
}

type channels map[graph.NodeID]channel

func (ch channels) release() {
	for _, c := range ch {
		c.meter.release()
		c.volumeControl.release()
		c.control.release()
	}
}

type wasapi struct {
	devices  *object
	pid      uint32
	process  syscall.Handle
	sessions channels
	samples  []session
	nextScan time.Time
	check    uint32
}

func open(pid uint32) (mixer, error) {
	hr, _, _ := coInit.Call(0, 0)
	if int32(hr) < 0 {
		return nil, failure("CoInitializeEx", hr)
	}
	w := &wasapi{pid: pid}
	hr, _, _ = create.Call(uintptr(unsafe.Pointer(&clsEnumerator)), 0, 1, uintptr(unsafe.Pointer(&iidEnumerator)), uintptr(unsafe.Pointer(&w.devices)))
	if err := interfaceResult("MMDeviceEnumerator", hr, w.devices); err != nil {
		coUninit.Call()
		return nil, err
	}
	if pid != 0 {
		h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, pid)
		if err != nil {
			w.close()
			return nil, err
		}
		w.process = h
	}
	return w, nil
}

func (w *wasapi) close() {
	w.sessions.release()
	if w.process != 0 {
		syscall.CloseHandle(w.process)
	}
	w.devices.release()
	coUninit.Call()
}

func (w *wasapi) discover() error {
	var endpoints *object
	// Enumerate all active render devices, including per-app output routes.
	hr, _, _ := syscall.SyscallN(w.devices.vt[3], uintptr(unsafe.Pointer(w.devices)), 0, 1, uintptr(unsafe.Pointer(&endpoints)))
	if err := interfaceResult("EnumAudioEndpoints", hr, endpoints); err != nil {
		return err
	}
	defer endpoints.release()
	next := make(channels)
	err := endpoints.each(func(device *object) error {
		var manager, list *object
		hr, _, _ := syscall.SyscallN(device.vt[3], uintptr(unsafe.Pointer(device)), uintptr(unsafe.Pointer(&iidManager)), 23, 0, uintptr(unsafe.Pointer(&manager)))
		if err := interfaceResult("Activate(IAudioSessionManager2)", hr, manager); err != nil {
			return err
		}
		defer manager.release()
		status := manager.get(5, unsafe.Pointer(&list))
		if err := interfaceResult("GetSessionEnumerator", uintptr(status), list); err != nil {
			return err
		}
		defer list.release()
		return list.each(func(item *object) error { return next.add(item, w.pid) })
	})
	if err != nil {
		next.release()
		return err
	}
	w.sessions.release()
	w.sessions = next
	w.nextScan = time.Now().Add(time.Second)
	return nil
}

func (ch channels) add(item *object, pid uint32) error {
	control, err := item.query(&iidControl)
	if err != nil {
		return err
	}
	defer control.release()
	var s session
	hr := control.get(14, unsafe.Pointer(&s.pid))
	if hr < 0 {
		return failure("GetProcessId", uintptr(hr))
	}
	if pid != 0 && s.pid != pid {
		return nil
	}
	s.shared = hr != 0 || s.pid == 0
	var state uint32
	if hr = control.get(3, unsafe.Pointer(&state)); hr < 0 {
		return failure("GetState", uintptr(hr))
	}
	if state == 2 {
		return nil
	}
	instance := control.text(13)
	if instance == "" {
		return errors.New("audio: session instance ID unavailable")
	}
	// Instance strings can contain user paths. Use their digest as the opaque identity.
	digest := sha256.Sum256([]byte(instance))
	s.id = graph.NodeID(hex.EncodeToString(digest[:16]))
	if _, exists := ch[s.id]; exists {
		return nil
	}
	if len(ch) >= 256 {
		return errors.New("audio: too many sessions")
	}
	s.name = control.text(4)
	if s.name == "" || strings.HasPrefix(s.name, "@") || len(s.name) > 256 {
		s.name = processName(s.pid)
	}
	v, err := item.query(&iidVolume)
	if err != nil {
		return err
	}
	m, err := item.query(&iidMeter)
	if err != nil {
		v.release()
		return err
	}
	syscall.SyscallN(control.vt[1], uintptr(unsafe.Pointer(control)))
	ch[s.id] = channel{s, control, v, m}
	return nil
}

func processName(pid uint32) string {
	if pid == 0 {
		return "System sounds"
	}
	const queryLimitedInformation = 0x1000
	if h, err := syscall.OpenProcess(queryLimitedInformation, false, pid); err == nil {
		defer syscall.CloseHandle(h)
		var buf [1024]uint16
		n := uint32(len(buf))
		if ok, _, _ := imageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); ok != 0 {
			return filepath.Base(syscall.UTF16ToString(buf[:n]))
		}
	}
	return fmt.Sprintf("PID %d", pid)
}

func (w *wasapi) sample() ([]session, error) {
	// An endpoint can disappear between GetSession and GetPeakValue.
rescan:
	for attempt := 0; attempt < 2; attempt++ {
		if attempt != 0 || !time.Now().Before(w.nextScan) {
			if err := w.discover(); err != nil {
				return nil, err
			}
		}
		w.samples = w.samples[:0]
		for _, c := range w.sessions {
			s := c.session
			var mute uint32
			if c.meter.get(3, unsafe.Pointer(&s.peak)) < 0 || c.volumeControl.get(4, unsafe.Pointer(&s.volume)) < 0 || c.volumeControl.get(6, unsafe.Pointer(&mute)) < 0 {
				continue rescan
			}
			s.mute = mute != 0
			w.samples = append(w.samples, s)
		}
		return w.samples, nil
	}
	return nil, errors.New("audio: session invalidated while sampling")
}

func (w *wasapi) set(ref graph.CellRef, before, after uint32) error {
	c, ok := w.sessions[ref.Node]
	if !ok || w.process == 0 || c.shared || (ref.Name != "mute" && ref.Name != "volume") {
		return errConflict
	}
	// Deny PID reuse, multi-process sessions and stale controls.
	if state, err := syscall.WaitForSingleObject(w.process, 0); err != nil || state != syscall.WAIT_TIMEOUT {
		return errConflict
	}
	if c.control.get(14, unsafe.Pointer(&w.check)) != 0 || w.check != w.pid {
		return errConflict
	}
	slot := 3
	if ref.Name == "mute" {
		slot = 5
	}
	if c.volumeControl.get(slot+1, unsafe.Pointer(&w.check)) < 0 || w.check != before {
		return errConflict
	}
	// Windows/amd64 SyscallN mirrors DX into XMM1 for SetMasterVolume's float.
	if slot == 3 && runtime.GOARCH != "amd64" && runtime.GOARCH != "386" {
		return graph.ErrUnsupported
	}
	hr, _, _ := syscall.SyscallN(c.volumeControl.vt[slot], uintptr(unsafe.Pointer(c.volumeControl)), uintptr(after), 0)
	if int32(hr) < 0 {
		return failure("ISimpleAudioVolume", hr)
	}
	return nil
}
