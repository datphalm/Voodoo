package layer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32        = syscall.NewLazyDLL("kernel32.dll")
	user32          = syscall.NewLazyDLL("user32.dll")
	moduleHandle    = kernel32.NewProc("GetModuleHandleW")
	threadID        = kernel32.NewProc("GetCurrentThreadId")
	newEvent        = kernel32.NewProc("CreateEventW")
	setEvent        = kernel32.NewProc("SetEvent")
	setHook         = user32.NewProc("SetWinEventHook")
	unhook          = user32.NewProc("UnhookWinEvent")
	getThread       = user32.NewProc("GetWindowThreadProcessId")
	getDesktop      = user32.NewProc("GetDesktopWindow")
	getRect         = user32.NewProc("GetWindowRect")
	visible         = user32.NewProc("IsWindowVisible")
	minimized       = user32.NewProc("IsIconic")
	createWindow    = user32.NewProc("CreateWindowExW")
	destroyWindow   = user32.NewProc("DestroyWindow")
	layeredAttrs    = user32.NewProc("SetLayeredWindowAttributes")
	positionWindow  = user32.NewProc("SetWindowPos")
	getWindow       = user32.NewProc("GetWindow")
	setText         = user32.NewProc("SetWindowTextW")
	invalidate      = user32.NewProc("InvalidateRect")
	waitMessages    = user32.NewProc("MsgWaitForMultipleObjectsEx")
	peekMessage     = user32.NewProc("PeekMessageW")
	dispatchMessage = user32.NewProc("DispatchMessageW")
	dpiContext      = user32.NewProc("SetThreadDpiAwarenessContext")
	registerClass   = user32.NewProc("RegisterClassExW")
	unregisterClass = user32.NewProc("UnregisterClassW")
	enumWindows     = user32.NewProc("EnumWindows")
	getStyle        = user32.NewProc("GetWindowLongW")
)

const (
	eventForeground    = 3
	eventMinimizeStart = 0x16
	eventMinimizeEnd   = 0x17
	eventDestroy       = 0x8001
	eventShow          = 0x8002
	eventHide          = 0x8003
	eventLocation      = 0x800b
	exToolWindow       = 0x80
	exTransparent      = 0x20
	exLayered          = 0x80000
	exNoActivate       = 0x08000000
	popup              = 0x80000000
	colorKey           = 0xff00ff
	noActivate         = 0x10
	noZOrder           = 4
	showWindow         = 0x40
	hideWindow         = 0x80
)

type rect struct{ left, top, right, bottom int32 }
type message struct {
	hwnd    uintptr
	id      uint32
	wp, lp  uintptr
	time    uint32
	x, y    int32
	private uint32
}

type windowClass struct {
	size, style                              uint32
	procedure                                uintptr
	classExtra, windowExtra                  int32
	instance, icon, cursor, background, menu uintptr
	name                                     *uint16
	smallIcon                                uintptr
}

type binding struct {
	*Overlay
	target                  uintptr
	pid                     uint32
	thread                  uintptr
	destroyed, moved        bool
	width, height           int32
	source, sourceHook      uintptr
	sourceMoved, sourceGone bool
	sourceReady             bool
}

// NewCallback slots are process-lifetime resources. Reuse the same trampoline
// for all registrations. Out-of-context events run on the pump's OS thread.
var hooks sync.Map
var onEvent = syscall.NewCallback(func(hook uintptr, event uint32, hwnd uintptr, object, child int32, _, _ uint32) uintptr {
	if object != 0 || child != 0 {
		return 0
	}
	v, ok := hooks.Load(hook)
	if !ok {
		return 0
	}
	b := v.(*binding)
	if hook == b.sourceHook {
		if hwnd != b.source || b.sourceMoved && event != eventDestroy {
			return 0
		}
		switch event {
		case eventLocation, eventDestroy, eventShow, eventHide, eventMinimizeStart, eventMinimizeEnd:
		default:
			return 0
		}
		b.sourceMoved = true
		b.sourceGone = b.sourceGone || event == eventDestroy
		setEvent.Call(b.wake)
		return 0
	}
	if hwnd != b.target {
		return 0
	}
	switch event {
	case eventDestroy:
		b.destroyed = true
	case eventLocation, eventForeground, eventMinimizeStart, eventMinimizeEnd, eventShow, eventHide:
		if b.moved {
			return 0
		}
		b.moved = true
	default:
		return 0
	}
	setEvent.Call(b.wake)
	return 0
})

func (o *Overlay) signal() error {
	if ok, _, err := setEvent.Call(o.wake); ok == 0 {
		return fmt.Errorf("SetEvent: %w", err)
	}
	return nil
}

func (o *Overlay) run(ctx context.Context, target uintptr, opts Options, ready chan struct{}) (err error) {
	// Retire the thread with this goroutine. Returning a GUI thread to the Go
	// scheduler would keep its USER queue and hidden thread resources alive.
	runtime.LockOSThread()
	if dpiContext.Find() == nil {
		// Per-monitor v2 keeps GetWindowRect and SetWindowPos in physical pixels.
		dpiContext.Call(^uintptr(3))
	}
	if desktop, _, _ := getDesktop.Call(); target == desktop {
		return errors.New("overlay requires an application window")
	}
	b := &binding{Overlay: o, target: target}
	b.thread, _, _ = getThread.Call(target, uintptr(unsafe.Pointer(&b.pid)))
	if b.thread == 0 || b.pid == 0 {
		return errors.New("overlay target window not found")
	}

	wake, _, e := newEvent.Call(0, 0, 0, 0)
	if wake == 0 {
		return fmt.Errorf("CreateEventW: %w", e)
	}
	o.wake = wake
	defer func() {
		o.mu.Lock()
		o.wake = 0
		o.mu.Unlock()
		err = errors.Join(err, syscall.CloseHandle(syscall.Handle(wake)))
	}()

	tid, _, _ := threadID.Call()
	name, _ := syscall.UTF16PtrFromString(fmt.Sprintf("VoodooLayer.%d", tid))
	module, _, _ := moduleHandle.Call(0)
	class := windowClass{procedure: windowProc, instance: module, name: name}
	class.size = uint32(unsafe.Sizeof(class))
	if atom, _, e := registerClass.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return fmt.Errorf("RegisterClassExW: %w", e)
	}
	defer func() {
		if ok, _, e := unregisterClass.Call(uintptr(unsafe.Pointer(name)), module); ok == 0 {
			err = errors.Join(err, fmt.Errorf("UnregisterClassW: %w", e))
		}
	}()
	text, _ := syscall.UTF16PtrFromString(opts.Text)
	const style = exToolWindow | exTransparent | exLayered | exNoActivate
	hwnd, _, e := createWindow.Call(style, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(text)), popup, 0, 0, 0, 0, 0, 0, module, 0)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %w", e)
	}
	o.hwnd = hwnd
	defer func() {
		o.mu.Lock()
		o.stopping = true
		mirror := o.mirror
		o.mu.Unlock()
		if mirror != nil {
			err = errors.Join(err, mirror.Close())
		}
		if ok, _, e := destroyWindow.Call(hwnd); ok == 0 {
			err = errors.Join(err, fmt.Errorf("DestroyWindow: %w", e))
		}
	}()
	var hud presenceSurface
	if opts.presence {
		defer hud.close()
	} else if ok, _, e := layeredAttrs.Call(hwnd, colorKey, uintptr(opts.Opacity), 3); ok == 0 {
		return fmt.Errorf("SetLayeredWindowAttributes: %w", e)
	}
	if opts.PaintFrame != nil || opts.presence {
		frames.Store(hwnd, opts)
		defer frames.Delete(hwnd)
	}
	defer func() { err = errors.Join(err, b.unwatchSource()) }()
	for _, events := range [][2]uintptr{{eventDestroy, eventHide}, {eventLocation, eventLocation}, {eventForeground, eventForeground}, {eventMinimizeStart, eventMinimizeEnd}} {
		hook, _, e := setHook.Call(events[0], events[1], 0, onEvent, uintptr(b.pid), b.thread, 0)
		if hook == 0 {
			return fmt.Errorf("SetWinEventHook: %w", e)
		}
		hooks.Store(hook, b)
		defer func() {
			hooks.Delete(hook)
			if ok, _, e := unhook.Call(hook); ok == 0 {
				err = errors.Join(err, fmt.Errorf("UnhookWinEvent: %w", e))
			}
		}()
	}
	if err = b.layout(opts); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = o.stop() })
	defer stop()
	ready <- struct{}{}

	const qsAllInput = 0x04ff
	const inputAvailable = 4
	var msg message
	var due time.Time
	for {
		wait := uintptr(0xffffffff)
		if !due.IsZero() {
			wait = uintptr(max(0, (time.Until(due)+time.Millisecond-1)/time.Millisecond))
		}
		result, _, e := waitMessages.Call(1, uintptr(unsafe.Pointer(&wake)), wait, qsAllInput, inputAvailable)
		if uint32(result) > 1 && result != 258 {
			return fmt.Errorf("MsgWaitForMultipleObjectsEx: %w", e)
		}
		if result == 0 {
			o.mu.Lock()
			stopping, next := o.stopping, o.text
			o.mu.Unlock()
			if stopping || b.destroyed {
				return nil
			}
			if err := b.syncSource(); err != nil {
				return err
			}
			if opts.presence && due.IsZero() {
				due = time.Now()
			}
			if next != opts.Text {
				text, _ := syscall.UTF16PtrFromString(next)
				if ok, _, e := setText.Call(hwnd, uintptr(unsafe.Pointer(text))); ok == 0 {
					return fmt.Errorf("SetWindowTextW: %w", e)
				}
				invalidate.Call(hwnd, 0, 0)
				opts.Text = next
			}
			if b.moved {
				b.moved = false
				if err = b.layout(opts); err != nil {
					if errors.Is(err, os.ErrClosed) || errors.Is(err, syscall.Errno(1400)) {
						return nil
					}
					return err
				}
			}
		}
		if !due.IsZero() && !time.Now().Before(due) {
			o.mu.Lock()
			state := *o.hud
			o.mu.Unlock()
			moving, drawErr := hud.draw(hwnd, b.width, b.height, state)
			if drawErr != nil {
				return drawErr
			}
			if moving {
				due = due.Add(time.Second / 60)
				if due.Before(time.Now()) {
					due = time.Now().Add(time.Second / 60)
				}
			} else {
				due = time.Time{}
			}
		}
		// Bound one turn even under continuous input so cancellation wins.
		for range 64 {
			ok, _, _ := peekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 1)
			if ok == 0 {
				break
			}
			if msg.id == 0x12 || (msg.hwnd == hwnd && msg.id == 0x10) {
				return nil
			}
			dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
}

func (b *binding) layout(opts Options) error {
	var pid uint32
	tid, _, _ := getThread.Call(b.target, uintptr(unsafe.Pointer(&pid)))
	if tid != b.thread || pid != b.pid {
		return fmt.Errorf("overlay target changed: %w", os.ErrClosed)
	}
	var r rect
	if ok, _, e := getRect.Call(b.target, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return fmt.Errorf("GetWindowRect: %w", e)
	}
	width, height := opts.Width, opts.Height
	if width == 0 {
		width = r.right - r.left
	}
	if height == 0 {
		height = r.bottom - r.top
	}
	if width < 0 || height < 0 || width > 16384 || height > 16384 || int64(width)*int64(height) > 64<<20 {
		return errors.New("overlay extent exceeds bounds")
	}
	flags := uintptr(noActivate)
	var prev uintptr
	vis, _, _ := visible.Call(b.target)
	mini, _, _ := minimized.Call(b.target)
	// Keep a portal off screen while a source is hidden, minimized, closed or
	// has an empty client area. An ordinary text layer needs no source.
	if vis != 0 && mini == 0 && (opts.Frame != "portal" || (b.sourceReady && r.right > r.left && r.bottom > r.top)) {
		flags |= showWindow
		// Insert immediately above the target without going globally topmost.
		prev, _, _ = getWindow.Call(b.target, 3)
		if prev == b.hwnd {
			flags |= noZOrder
		}
	} else {
		// A hidden layer needs geometry only. Its host's Z-order predecessor
		// can belong to another process or disappear before SetWindowPos.
		flags |= hideWindow | noZOrder
	}
	x, y := r.left+opts.X, r.top+opts.Y
	if opts.Dock == "bottom-right" {
		x = max(r.left, r.right-width-20) + opts.X
		y = max(r.top, r.bottom-height-20) + opts.Y
	}
	if ok, _, e := positionWindow.Call(b.hwnd, prev, uintptr(x), uintptr(y), uintptr(width), uintptr(height), flags); ok == 0 {
		return fmt.Errorf("SetWindowPos: %w", e)
	}
	if mini != 0 || width == 0 || height == 0 || (width == b.width && height == b.height) {
		return nil
	}
	b.width, b.height = width, height
	if opts.Frame == "portal" && !b.sourceReady {
		return nil
	}
	b.mu.Lock()
	mirror := b.mirror
	b.mu.Unlock()
	if mirror != nil {
		return mirror.Refresh()
	}
	return nil
}

type selection struct {
	pid       uint32
	hwnd      uintptr
	ambiguous bool
}

var collectWindow = syscall.NewCallback(func(hwnd uintptr, s *selection) uintptr {
	var pid uint32
	getThread.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if s.pid != pid {
		return 1
	}
	if v, _, _ := visible.Call(hwnd); v == 0 {
		return 1
	}
	if owner, _, _ := getWindow.Call(hwnd, 4); owner != 0 {
		return 1
	}
	if style, _, _ := getStyle.Call(hwnd, ^uintptr(19)); style&exToolWindow != 0 {
		return 1
	}
	if s.hwnd != 0 {
		s.ambiguous = true
		return 0
	}
	s.hwnd = hwnd
	return 1
})

func WindowForPID(pid int) (uintptr, error) {
	if pid < 1 || uint64(pid) > 0xffffffff {
		return 0, errors.New("invalid process ID")
	}
	s := selection{pid: uint32(pid)}
	ok, _, err := enumWindows.Call(collectWindow, uintptr(unsafe.Pointer(&s)))
	if s.ambiguous {
		return 0, fmt.Errorf("multiple top-level windows for PID %d, select an HWND", pid)
	}
	if ok == 0 {
		return 0, fmt.Errorf("EnumWindows: %w", err)
	}
	if s.hwnd == 0 {
		return 0, fmt.Errorf("no visible top-level window for PID %d", pid)
	}
	return s.hwnd, nil
}

func (b *binding) unwatchSource() error {
	b.setSourceReady(false)
	if b.sourceHook != 0 {
		if ok, _, err := unhook.Call(b.sourceHook); ok == 0 {
			return fmt.Errorf("release source hook: %w", err)
		}
		hooks.Delete(b.sourceHook)
	}
	b.sourceHook, b.source = 0, 0
	b.sourceGone, b.sourceMoved = false, false
	return nil
}

func (b *binding) setSourceReady(ready bool) {
	if b.sourceReady != ready {
		b.sourceReady = ready
		b.moved = true
	}
}

func (b *binding) syncSource() error {
	b.mu.Lock()
	src, m := b.mirrorSource, b.mirror
	b.mu.Unlock()
	if m == nil || m.Closed() {
		return b.unwatchSource()
	}
	if b.source != src {
		if err := b.unwatchSource(); err != nil {
			return err
		}
		var pid uint32
		thread, _, _ := getThread.Call(src, uintptr(unsafe.Pointer(&pid)))
		if thread == 0 || pid == 0 {
			return m.Close()
		}
		hook, _, err := setHook.Call(eventMinimizeStart, eventLocation, 0, onEvent, uintptr(pid), thread, 0)
		if hook == 0 {
			return fmt.Errorf("thumbnail source hook: %w", err)
		}
		b.sourceHook, b.source = hook, src
		hooks.Store(hook, b)
		b.sourceMoved = true
	}
	if b.sourceGone {
		return errors.Join(b.unwatchSource(), m.Close())
	}
	if !b.sourceMoved {
		return nil
	}
	b.sourceMoved = false
	var client rect
	vis, _, _ := visible.Call(src)
	mini, _, _ := minimized.Call(src)
	if ok, _, _ := getClientRect.Call(src, uintptr(unsafe.Pointer(&client))); ok == 0 {
		return errors.Join(b.unwatchSource(), m.Close())
	}
	b.setSourceReady(vis != 0 && mini == 0 && client.right > 0 && client.bottom > 0)
	if !b.sourceReady {
		return nil
	}
	if err := m.Refresh(); err != nil && !errors.Is(err, os.ErrClosed) {
		if thread, _, _ := getThread.Call(src, 0); thread == 0 {
			return errors.Join(b.unwatchSource(), m.Close())
		}
		return err
	}
	return nil
}
