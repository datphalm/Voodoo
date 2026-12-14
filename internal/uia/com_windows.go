package uia

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"voodoo/internal/graph"
)

var (
	ole          = syscall.NewLazyDLL("ole32.dll")
	initialize   = ole.NewProc("CoInitializeEx")
	uninitialize = ole.NewProc("CoUninitialize")
	create       = ole.NewProc("CoCreateInstance")
	automation   = syscall.NewLazyDLL("oleaut32.dll")
	freeString   = automation.NewProc("SysFreeString")
	stringLen    = automation.NewProc("SysStringLen")
	destroyArray = automation.NewProc("SafeArrayDestroy")
	getLower     = automation.NewProc("SafeArrayGetLBound")
	getUpper     = automation.NewProc("SafeArrayGetUBound")
	lockArray    = automation.NewProc("SafeArrayAccessData")
	unlockArray  = automation.NewProc("SafeArrayUnaccessData")
	user         = syscall.NewLazyDLL("user32.dll")
	windowPID    = user.NewProc("GetWindowThreadProcessId")
	enumWindows  = user.NewProc("EnumWindows")
	visible      = user.NewProc("IsWindowVisible")

	clsid = syscall.GUID{Data1: 0xff48dba4, Data2: 0x60ef, Data3: 0x4201, Data4: [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e}}
	iid   = syscall.GUID{Data1: 0x30cbe57d, Data2: 0xd9d0, Data3: 0x452a, Data4: [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee}}
	comMu sync.Mutex
)

// UIAutomationClient.h slots include IUnknown. All pointers live on the owning MTA thread.
type object struct{ vt *[85]uintptr }

func (o *object) release() uint32 {
	if o == nil {
		return 0
	}
	n, _, _ := syscall.SyscallN(o.vt[2], uintptr(unsafe.Pointer(o)))
	return uint32(n)
}

func (o *object) get(slot int, out unsafe.Pointer) int32 {
	hr, _, _ := syscall.SyscallN(o.vt[slot], uintptr(unsafe.Pointer(o)), uintptr(out))
	return int32(hr)
}

func (o *object) text(slot int) string {
	var b *uint16
	hr := o.get(slot, unsafe.Pointer(&b))
	if b == nil {
		return ""
	}
	defer freeString.Call(uintptr(unsafe.Pointer(b)))
	if hr < 0 {
		return ""
	}
	n, _, _ := stringLen.Call(uintptr(unsafe.Pointer(b)))
	return string(utf16.Decode(unsafe.Slice(b, min(n, 512))))
}

func (o *object) number(slot int) int32 {
	var n int32
	if o.get(slot, unsafe.Pointer(&n)) < 0 {
		return -1
	}
	return n
}

// Runtime IDs may contain negative components and are valid only while the element exists.
func (o *object) id(fallback graph.NodeID) graph.NodeID {
	var a unsafe.Pointer
	hr := o.get(4, unsafe.Pointer(&a))
	if a == nil {
		return fallback
	}
	defer destroyArray.Call(uintptr(a))
	if hr < 0 {
		return fallback
	}
	var lo, hi int32
	h1, _, _ := getLower.Call(uintptr(a), 1, uintptr(unsafe.Pointer(&lo)))
	h2, _, _ := getUpper.Call(uintptr(a), 1, uintptr(unsafe.Pointer(&hi)))
	n := int64(hi) - int64(lo) + 1
	if int32(h1) < 0 || int32(h2) < 0 || n < 1 || n > 64 {
		return fallback
	}
	var data *int32
	h, _, _ := lockArray.Call(uintptr(a), uintptr(unsafe.Pointer(&data)))
	if int32(h) < 0 {
		return fallback
	}
	defer unlockArray.Call(uintptr(a))
	if data == nil {
		return fallback
	}
	b := make([]byte, 0, n*5)
	for _, x := range unsafe.Slice(data, n) {
		if len(b) > 0 {
			b = append(b, '.')
		}
		b = strconv.AppendInt(b, int64(x), 10)
	}
	return graph.NodeID(b)
}

type apartment struct {
	client, walker, cache *object
}

func connect(opts Options) (backend, error) {
	if opts.HWND != 0 && opts.PID == 0 {
		windowPID.Call(opts.HWND, uintptr(unsafe.Pointer(&opts.PID)))
		if opts.PID == 0 {
			return backend{}, fmt.Errorf("invalid UIA HWND %#x", opts.HWND)
		}
	}
	c := &controls{opts: opts}
	if opts.ReadValues {
		var err error
		c.started, err = processStart(opts.PID)
		if err != nil {
			return backend{}, err
		}
	}
	if err := c.open(opts.ReadValues); err != nil {
		return backend{}, err
	}
	return backend{snapshot: c.snapshot, change: c.change, release: c.finish}, nil
}

func (a *apartment) open(patterns bool) error {
	comMu.Lock()
	defer comMu.Unlock()
	// COINIT_MULTITHREADED is zero. S_FALSE still owns one CoUninitialize.
	hr, _, _ := initialize.Call(0, 0)
	if int32(hr) < 0 {
		return fmt.Errorf("CoInitializeEx: 0x%08x", uint32(hr))
	}
	hr, _, _ = create.Call(uintptr(unsafe.Pointer(&clsid)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&a.client)))
	if int32(hr) < 0 || a.client == nil {
		a.closeLocked()
		return fmt.Errorf("CoCreateInstance(CUIAutomation): 0x%08x", uint32(hr))
	}
	if a.client.get(14, unsafe.Pointer(&a.walker)) < 0 || a.walker == nil ||
		a.client.get(20, unsafe.Pointer(&a.cache)) < 0 || a.cache == nil {
		a.closeLocked()
		return fmt.Errorf("UIA control walker or cache unavailable")
	}
	// Fetch the property set in the same call that navigates to each control.
	properties := [...]uintptr{30000, 30001, 30002, 30003, 30005, 30008, 30010, 30011, 30012, 30019, 30020, 30022, 30024, 30031, 30036, 30041, 30043}
	for _, prop := range properties {
		if !patterns && prop >= 30031 {
			break
		}
		hr, _, _ = syscall.SyscallN(a.cache.vt[3], uintptr(unsafe.Pointer(a.cache)), prop)
		if int32(hr) < 0 {
			a.closeLocked()
			return fmt.Errorf("UIA cache property %d: 0x%08x", prop, uint32(hr))
		}
	}
	return nil
}

func (a *apartment) closeLocked() {
	a.cache.release()
	a.walker.release()
	a.client.release()
	uninitialize.Call()
}

func (a *apartment) close() {
	comMu.Lock()
	defer comMu.Unlock()
	a.closeLocked()
}

func (a *apartment) root(hwnd uintptr) (*object, error) {
	var e *object
	var hr uintptr
	if hwnd == 0 {
		hr, _, _ = syscall.SyscallN(a.client.vt[9], uintptr(unsafe.Pointer(a.client)), uintptr(unsafe.Pointer(a.cache)), uintptr(unsafe.Pointer(&e)))
	} else {
		hr, _, _ = syscall.SyscallN(a.client.vt[10], uintptr(unsafe.Pointer(a.client)), hwnd, uintptr(unsafe.Pointer(a.cache)), uintptr(unsafe.Pointer(&e)))
	}
	if int32(hr) < 0 || e == nil {
		e.release()
		return nil, fmt.Errorf("UIA root for HWND %#x: 0x%08x", hwnd, uint32(hr))
	}
	return e, nil
}

func (a *apartment) navigate(slot int, from *object) *object {
	var e *object
	hr, _, _ := syscall.SyscallN(a.walker.vt[slot], uintptr(unsafe.Pointer(a.walker)), uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(a.cache)), uintptr(unsafe.Pointer(&e)))
	if int32(hr) < 0 {
		e.release()
		return nil
	}
	return e
}

var roles = strings.Fields("button calendar checkbox combobox edit hyperlink image listitem list menu menubar menuitem progressbar radiobutton scrollbar slider spinner statusbar tab tabitem text toolbar tooltip tree treeitem custom group thumb datagrid dataitem document splitbutton window pane header headeritem table titlebar separator semanticzoom appbar")

func describe(e *object, id string, parent, node graph.NodeID) graph.Node {
	kind := e.number(53) - 50000
	role := "control"
	if kind >= 0 && kind < int32(len(roles)) {
		role = roles[kind]
	}
	n := graph.Node{ID: node, Parent: parent, Provider: id, Kind: graph.UIA, Role: role, Attributes: make(graph.AttributeMap)}
	if e.number(67) == 0 {
		n.Name = e.text(55)
	} else {
		n.Attributes["protected"] = json.RawMessage("true")
	}
	attr := func(k string, v any) { n.Attributes[k], _ = json.Marshal(v) }
	attr("pid", e.number(52))
	var hwnd uintptr
	if e.get(68, unsafe.Pointer(&hwnd)) >= 0 && hwnd != 0 {
		attr("hwnd", hwnd)
	}
	var rect [4]int32
	if e.get(75, unsafe.Pointer(&rect)) >= 0 {
		attr("bounds", rect)
	}
	for _, p := range []struct {
		name string
		slot int
	}{{"automationId", 61}, {"class", 62}, {"framework", 72}} {
		if v := e.text(p.slot); v != "" {
			attr(p.name, v)
		}
	}
	name, _ := json.Marshal(n.Name)
	n.Cells = []graph.StateCell{{Name: "name", Value: name}}
	for _, p := range []struct {
		name string
		slot int
	}{{"focused", 58}, {"enabled", 60}, {"offscreen", 70}} {
		if v := e.number(p.slot); v >= 0 {
			attr(p.name, v != 0)
			n.Cells = append(n.Cells, graph.StateCell{Name: p.name, Value: n.Attributes[p.name]})
		}
	}
	n.Actions = []graph.ActionSpec{{Name: "inspect"}}
	return n
}

type handles struct {
	pid     uint32
	windows []uintptr
}

var collectWindow = syscall.NewCallback(func(hwnd uintptr, h *handles) uintptr {
	var pid uint32
	windowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == h.pid {
		if ok, _, _ := visible.Call(hwnd); ok != 0 {
			h.windows = append(h.windows, hwnd)
			if len(h.windows) >= 256 {
				return 0
			}
		}
	}
	return 1
})

func (o Options) windows() ([]uintptr, error) {
	if o.HWND != 0 {
		var pid uint32
		windowPID.Call(o.HWND, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 || o.PID != 0 && o.PID != pid {
			return nil, fmt.Errorf("HWND %#x unavailable or owner changed", o.HWND)
		}
		return []uintptr{o.HWND}, nil
	}
	if o.PID == 0 {
		return []uintptr{0}, nil
	}
	h := handles{pid: o.PID}
	enumWindows.Call(collectWindow, uintptr(unsafe.Pointer(&h)))
	if len(h.windows) == 0 {
		return nil, fmt.Errorf("no visible windows for PID %d", o.PID)
	}
	return h.windows, nil
}

func (c *controls) snapshot(ctx, stop context.Context, focus graph.NodeID) ([]graph.Node, error) {
	if c.opts.ReadValues {
		if err := c.checkOwner(); err != nil {
			return nil, err
		}
	}
	size := min(c.opts.Limit, 32)
	if focus != "" {
		size = 1
	}
	nodes := make([]graph.Node, 0, size)
	budget := 1 << 20
	err := c.walk(ctx, stop, c.opts, func(_ uintptr, e *object, parent, id graph.NodeID) bool {
		if focus != "" && focus != id {
			return false
		}
		n := describe(e, c.opts.ID, parent, id)
		if c.opts.ReadValues && n.Attributes["protected"] == nil {
			e.describePatterns(&n, c.opts.AllowWrite, &budget)
		}
		nodes = append(nodes, n)
		return focus != ""
	})
	if err != nil {
		return nil, err
	}
	return nodes, nil
}

func (a *apartment) walk(ctx, stop context.Context, o Options, visit func(uintptr, *object, graph.NodeID, graph.NodeID) bool) error {
	windows, err := o.windows()
	if err != nil {
		return err
	}
	remaining := o.Limit
	seen := make(map[graph.NodeID]struct{})
	var hwnd uintptr
	var walk func(*object, graph.NodeID, graph.NodeID, int)
	walk = func(e *object, parent, fallback graph.NodeID, depth int) {
		remaining--
		if o.PID != 0 && uint32(e.number(52)) != o.PID {
			return
		}
		id := e.id(fallback)
		if _, duplicate := seen[id]; duplicate {
			return
		}
		seen[id] = struct{}{}
		if visit(hwnd, e, parent, id) {
			remaining = 0
			return
		}
		if depth >= o.Depth || remaining == 0 || ctx.Err() != nil || stop.Err() != nil {
			return
		}
		child := a.navigate(10, e)
		for i := 0; child != nil; i++ {
			walk(child, id, id+"~"+graph.NodeID(strconv.Itoa(i)), depth+1)
			var next *object
			if remaining > 0 && ctx.Err() == nil && stop.Err() == nil {
				next = a.navigate(12, child)
			}
			child.release()
			child = next
		}
	}
	var last error
	for _, hwnd = range windows {
		if remaining == 0 || ctx.Err() != nil || stop.Err() != nil {
			break
		}
		root, err := a.root(hwnd)
		if err != nil {
			last = err
			continue
		}
		walk(root, "", graph.NodeID(fmt.Sprintf("w%x", hwnd)), 0)
		root.release()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if stop.Err() != nil {
		return stop.Err()
	}
	if len(seen) == 0 {
		if last != nil {
			return last
		}
		return fmt.Errorf("UIA target is no longer available")
	}
	return nil
}
