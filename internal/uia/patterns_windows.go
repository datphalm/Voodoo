package uia

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"voodoo/internal/graph"
)

type pattern struct {
	id  uintptr
	iid syscall.GUID
}

var (
	invokePattern    = pattern{10000, syscall.GUID{Data1: 0xfb377fbe, Data2: 0x8ea6, Data3: 0x46d5, Data4: [8]byte{0x9c, 0x73, 0x64, 0x99, 0x64, 0x2d, 0x30, 0x59}}}
	selectionPattern = pattern{10001, syscall.GUID{Data1: 0x5ed5202e, Data2: 0xb2ac, Data3: 0x47a6, Data4: [8]byte{0xb6, 0x38, 0x4b, 0x0b, 0xf1, 0x40, 0xd7, 0x8e}}}
	valuePattern     = pattern{10002, syscall.GUID{Data1: 0xa94cd8b1, Data2: 0x0844, Data3: 0x4cd6, Data4: [8]byte{0x9d, 0x2d, 0x64, 0x05, 0x37, 0xab, 0x39, 0xe9}}}
	itemPattern      = pattern{10010, syscall.GUID{Data1: 0xa8efa66a, Data2: 0x0fda, Data3: 0x421a, Data4: [8]byte{0x91, 0x94, 0x38, 0x02, 0x1f, 0x35, 0x78, 0xea}}}
	togglePattern    = pattern{10015, syscall.GUID{Data1: 0x94cf8058, Data2: 0x9b8d, Data3: 0x4ab9, Data4: [8]byte{0x8b, 0xfd, 0x4c, 0xd0, 0xa3, 0x3c, 0x8c, 0x70}}}
	clearVariant     = automation.NewProc("VariantClear")
	windowStyle      = user.NewProc("GetWindowLongW")
)

func (e *object) pattern(p *pattern) (*object, error) {
	var out *object
	// GetCurrentPatternAs requests the actual pattern vtable, not IUnknown.
	hr, _, _ := syscall.SyscallN(e.vt[14], uintptr(unsafe.Pointer(e)), p.id, uintptr(unsafe.Pointer(&p.iid)), uintptr(unsafe.Pointer(&out)))
	if int32(hr) < 0 || out == nil {
		out.release()
		return nil, fmt.Errorf("UIA pattern %d unavailable: 0x%08x", p.id, uint32(hr))
	}
	return out, nil
}

func (e *object) available(property uintptr) bool {
	// A VARIANT has an 8-byte prefix and a union large enough for two pointers.
	var v struct {
		tag      uint16
		reserved [3]uint16
		data     [2]uintptr
	}
	hr, _, _ := syscall.SyscallN(e.vt[12], uintptr(unsafe.Pointer(e)), property, uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 {
		return false
	}
	if v.tag != 11 {
		clearVariant.Call(uintptr(unsafe.Pointer(&v)))
		return false
	}
	return int16(v.data[0]) != 0
}

func (e *object) describePatterns(n *graph.Node, write bool, budget *int) {
	write = write && string(n.Attributes["enabled"]) == "true" && stableID(n.ID)
	cell := func(name string, v any, writable bool) {
		value, _ := json.Marshal(v)
		n.Attributes[name] = value
		n.Cells = append(n.Cells, graph.StateCell{Name: name, Value: value, Writable: writable})
	}
	if write && e.available(30031) {
		n.Actions = append(n.Actions, graph.ActionSpec{Name: "invoke"})
	}
	if *budget > 0 && e.available(30043) && e.number(35) == 0 {
		if p, err := e.pattern(&valuePattern); err == nil {
			if v, err := p.currentValue(); err == nil && len(v) <= *budget {
				*budget -= len(v)
				writable := write && p.number(5) == 0
				cell("value", v, writable)
				if writable {
					n.Actions = append(n.Actions, graph.ActionSpec{Name: "set-value", Reversible: true})
				}
			}
			p.release()
		}
	}
	if e.available(30041) {
		if p, err := e.pattern(&togglePattern); err == nil {
			if v := p.number(4); v >= 0 && v <= 2 {
				cell("toggle", v, false)
				if write {
					n.Actions = append(n.Actions, graph.ActionSpec{Name: "toggle", Reversible: true})
				}
			}
			p.release()
		}
	}
	if e.available(30036) {
		if p, err := e.pattern(&itemPattern); err == nil {
			if v := p.number(6); v >= 0 {
				cell("selected", v != 0, false)
				if write {
					n.Actions = append(n.Actions, graph.ActionSpec{Name: "select", Reversible: true}, graph.ActionSpec{Name: "remove-from-selection", Reversible: true})
				}
			}
			p.release()
		}
	}
}

const maxValue = 64 << 10

func (p *object) currentValue() (string, error) {
	var b *uint16
	hr := p.get(4, unsafe.Pointer(&b))
	if b != nil {
		defer freeString.Call(uintptr(unsafe.Pointer(b)))
	}
	if hr < 0 {
		return "", fmt.Errorf("UIA CurrentValue: 0x%08x", uint32(hr))
	}
	if b == nil {
		return "", nil
	}
	n, _, _ := stringLen.Call(uintptr(unsafe.Pointer(b)))
	if n > maxValue {
		return "", errors.New("UIA value exceeds rollback limit")
	}
	units := unsafe.Slice(b, n)
	// SetValue takes LPCWSTR. An embedded NUL or unmatched surrogate would
	// make restoring the original BSTR lossy.
	for i := 0; i < len(units); i++ {
		u := units[i]
		if u == 0 {
			return "", errors.New("UIA value contains NUL")
		}
		if utf16.IsSurrogate(rune(u)) {
			if i+1 == len(units) || utf16.DecodeRune(rune(u), rune(units[i+1])) == utf8.RuneError {
				return "", errors.New("invalid UIA UTF-16")
			}
			i++
		}
	}
	return string(utf16.Decode(units)), nil
}

func decodeValue(raw json.RawMessage) (string, error) {
	var text string
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' || len(raw) > 6*maxValue+2 || !utf8.Valid(raw) || json.Unmarshal(raw, &text) != nil || strings.ContainsRune(text, 0) || len(text) > maxValue {
		return "", errors.New("UIA set-value requires a JSON string up to 64 KiB without NUL")
	}
	return text, nil
}

func (p *object) setValue(raw json.RawMessage) error {
	text, err := decodeValue(raw)
	if err != nil {
		return err
	}
	if p.number(5) != 0 {
		return ErrReadOnly
	}
	buf, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	hr, _, _ := syscall.SyscallN(p.vt[3], uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(buf)))
	if int32(hr) < 0 {
		return fmt.Errorf("UIA SetValue: 0x%08x", uint32(hr))
	}
	return nil
}

func (p *object) call(slot int) error {
	hr, _, _ := syscall.SyscallN(p.vt[slot], uintptr(unsafe.Pointer(p)))
	if int32(hr) < 0 {
		return fmt.Errorf("UIA control action: 0x%08x", uint32(hr))
	}
	return nil
}

func (p *object) container(pid uint32) (*object, error) {
	var container *object
	if p.get(7, unsafe.Pointer(&container)) < 0 || container == nil || uint32(container.number(20)) != pid {
		container.release()
		return nil, errors.New("UIA selection container unavailable")
	}
	return container, nil
}

// Select may displace siblings. A single IsSelected bit cannot restore them.
func (p *object) selection(pid uint32) ([]graph.NodeID, error) {
	container, err := p.container(pid)
	if err != nil {
		return nil, err
	}
	defer container.release()
	group, err := container.pattern(&selectionPattern)
	if err != nil {
		return nil, err
	}
	defer group.release()
	var items *object
	if group.get(3, unsafe.Pointer(&items)) < 0 || items == nil {
		items.release()
		return nil, errors.New("UIA selection unavailable")
	}
	defer items.release()
	count := items.number(3)
	if count < 0 || count > 64 {
		return nil, errors.New("UIA selection outside rollback bounds")
	}
	ids := make([]graph.NodeID, 0, count)
	for i := range count {
		var e *object
		hr, _, _ := syscall.SyscallN(items.vt[4], uintptr(unsafe.Pointer(items)), uintptr(i), uintptr(unsafe.Pointer(&e)))
		if int32(hr) < 0 || e == nil || uint32(e.number(20)) != pid {
			e.release()
			return nil, errors.New("UIA selection owner unavailable")
		}
		id := e.id("")
		e.release()
		if !stableID(id) {
			return nil, errors.New("UIA selection has no runtime ID")
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}
