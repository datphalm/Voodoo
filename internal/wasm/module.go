// Package wasm decodes WebAssembly v1 sections and instruments module bytes
// without instantiating or executing the module.
package wasm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
)

const (
	MaxModuleBytes = 10 << 20
	maxItems       = 1 << 16
	maxSections    = 4096
	magic          = "\x00asm\x01\x00\x00\x00"
)

var sectionNames = [...]string{
	"custom", "type", "import", "function", "table", "memory", "global",
	"export", "start", "element", "code", "data", "dataCount", "tag",
}

// Tags precede globals. DataCount, despite its larger ID, precedes code.
var order = [...]byte{0, 1, 2, 3, 4, 5, 7, 8, 9, 10, 12, 13, 11, 6}
var kinds = [...]string{"function", "table", "memory", "global", "tag"}

type Section struct {
	ID      byte   `json:"id"`
	Name    string `json:"name"`
	Size    int    `json:"size"`
	Offset  int    `json:"offset"`
	Entries uint32 `json:"entries,omitempty"`
	Custom  string `json:"custom,omitempty"`
}

type Export struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Index uint32 `json:"index"`
}

type Import struct {
	Module string `json:"module"`
	Export
}

type Global struct {
	Index    uint32 `json:"index"`
	Type     string `json:"type"`
	Mutable  bool   `json:"mutable"`
	Imported bool   `json:"imported,omitempty"`
	Value    string `json:"value,omitempty"`
}

type Info struct {
	Size              int       `json:"size"`
	Sections          []Section `json:"sections"`
	Imports           []Import  `json:"imports,omitempty"`
	Functions         uint32    `json:"functions"`
	ImportedFunctions uint32    `json:"importedFunctions"`
	Tables            uint32    `json:"tables"`
	Memories          uint32    `json:"memories"`
	Globals           []Global  `json:"globals,omitempty"`
	Exports           []Export  `json:"exports,omitempty"`
	Start             *uint32   `json:"start,omitempty"`
}

type Module struct {
	Info
	frames [][]byte
}

type decoder struct {
	Info
	rank                        byte
	types                       []bool
	funcs                       []uint32
	tags, code, data            uint32
	dataCount                   *uint32
	names                       map[string]bool
	literals                    []literal
	bodies                      []body
	recordBodies, recordGlobals bool
	tables                      []tableType
	memory64                    []bool
}

type tableType struct {
	ref  string
	wide bool
}

type literal struct{ start, end int }
type body struct{ sizeAt, start, codeAt, end int }

func Inspect(data []byte) (Info, error) {
	d := decoder{}
	if err := d.scan(data, nil, nil); err != nil {
		return Info{}, err
	}
	return d.Info, nil
}

// Decode retains views into data so padded encodings and custom sections
// survive round trips. The caller must not modify data while using m.
func Decode(data []byte) (*Module, error) {
	d := decoder{}
	m := new(Module)
	if err := d.scan(data, m, nil); err != nil {
		return nil, err
	}
	m.Info = d.Info
	return m, nil
}

func (m *Module) Encode() []byte {
	out := make([]byte, 0, m.Size)
	out = append(out, magic...)
	for _, frame := range m.frames {
		out = append(out, frame...)
	}
	return out
}

func (d *decoder) scan(data []byte, m *Module, w *rewriter) error {
	if len(data) > MaxModuleBytes || !bytes.HasPrefix(data, []byte(magic)) {
		return errors.New("wasm: invalid magic, version or module size")
	}
	d.Size = len(magic)
	capSections := min(14, (len(data)-d.Size)/3)
	d.Sections = make([]Section, 0, capSections)
	if m != nil {
		m.frames = make([][]byte, 0, capSections)
	}
	for d.Size < len(data) {
		src := data[d.Size:]
		r := reader{data: src, pos: 1}
		n := r.u32()
		if r.err != nil || n > uint32(len(src)-r.pos) {
			return errors.New("wasm: invalid section length")
		}
		frame := src[:r.pos+int(n)]
		if err := d.accept(frame, r.pos, w); err != nil {
			return err
		}
		if m != nil {
			m.frames = append(m.frames, frame)
		}
	}
	return d.finish(w)
}

func (d *decoder) accept(frame []byte, head int, w *rewriter) error {
	id := frame[0]
	if int(id) >= len(order) || id != 0 && order[id] <= d.rank || len(d.Sections) >= maxSections {
		return fmt.Errorf("wasm: unknown, duplicate or out-of-order section %d at %d", id, d.Size)
	}
	s := Section{ID: id, Name: sectionNames[id], Size: len(frame) - head, Offset: d.Size}
	r := reader{data: frame[head:]}
	d.parse(&r, &s)
	r.check(r.pos == len(r.data), "trailing section bytes")
	if r.err != nil {
		return fmt.Errorf("wasm: %s at %d: %w", s.Name, d.Size+head+r.pos, r.err)
	}
	if w != nil {
		if err := w.section(d, s, frame, head); err != nil {
			return err
		}
	}
	if id != 0 {
		d.rank = order[id]
	}
	d.Size += len(frame)
	d.Sections = append(d.Sections, s)
	return nil
}

func (d *decoder) finish(w *rewriter) error {
	if d.code != d.Functions-d.ImportedFunctions || d.dataCount != nil && d.data != *d.dataCount {
		return errors.New("wasm: function/code or data count mismatch")
	}
	if w != nil {
		return w.insert(d, 255)
	}
	return nil
}

func (d *decoder) parse(r *reader, s *Section) {
	switch s.ID {
	case 0:
		s.Custom = r.name()
		r.pos = len(r.data)
		return
	case 8:
		n := r.u32()
		r.check(n < d.Functions && d.types[d.funcs[n]], "invalid start function signature")
		d.Start = &n
		return
	case 12:
		n := r.u32()
		r.check(n <= maxItems, "too many data segments")
		d.dataCount = &n
		return
	}
	s.Entries = r.vector(maxItems)
	switch s.ID {
	case 1:
		if cap(d.types) == 0 && s.Entries > 0 {
			d.types = make([]bool, 0, s.Entries)
		}
		for range s.Entries {
			r.check(r.byte() == 0x60, "expected function type")
			params := r.vector(maxItems)
			for range params {
				r.valueType()
			}
			results := r.vector(maxItems)
			for range results {
				r.valueType()
			}
			if r.err != nil {
				return
			}
			d.types = append(d.types, params == 0 && results == 0)
		}
	case 2:
		if cap(d.Imports) == 0 && s.Entries > 0 {
			d.Imports = make([]Import, 0, s.Entries)
		}
		for range s.Entries {
			module, name, kind := r.name(), r.name(), r.byte()
			if int(kind) >= len(kinds) {
				r.check(false, "invalid import kind")
				return
			}
			index := d.count(kind)
			d.entity(r, kind, true)
			if r.err != nil {
				return
			}
			d.Imports = append(d.Imports, Import{module, Export{name, kinds[kind], index}})
		}
		d.ImportedFunctions = d.Functions
	case 3, 4, 5, 6, 13:
		kind := s.ID - 3
		if s.ID == 13 {
			kind = 4
		}
		for range s.Entries {
			d.entity(r, kind, false)
			if r.err != nil {
				return
			}
		}
	case 7:
		d.names = make(map[string]bool, s.Entries)
		if cap(d.Exports) == 0 && s.Entries > 0 {
			d.Exports = make([]Export, 0, s.Entries)
		}
		for range s.Entries {
			name, kind, index := r.name(), r.byte(), r.u32()
			r.check(!d.names[name], "duplicate export")
			r.check(int(kind) < len(kinds) && index < d.count(kind), "invalid export index")
			if r.err != nil {
				return
			}
			d.names[name] = true
			d.Exports = append(d.Exports, Export{name, kinds[kind], index})
		}
	case 9:
		for range s.Entries {
			d.element(r)
			if r.err != nil {
				return
			}
		}
	case 10:
		d.code = s.Entries
		if d.code != d.Functions-d.ImportedFunctions {
			r.check(false, "invalid code count")
			return
		}
		if d.recordBodies {
			d.bodies = make([]body, 0, d.code)
		}
		for range s.Entries {
			b := body{sizeAt: r.pos}
			n := r.u32()
			b.start = r.pos
			bodyReader := reader{data: r.take(int(n))}
			var locals uint64
			for range bodyReader.vector(maxItems) {
				locals += uint64(bodyReader.u32())
				bodyReader.valueType()
				if bodyReader.err != nil {
					break
				}
			}
			b.codeAt, b.end = b.start+bodyReader.pos, r.pos
			r.check(bodyReader.err == nil && locals <= math.MaxUint32 && b.codeAt < b.end && r.data[b.end-1] == 0x0b, "invalid function body")
			if r.err != nil {
				return
			}
			if d.recordBodies {
				d.bodies = append(d.bodies, b)
			}
		}
	case 11:
		d.data = s.Entries
		for range s.Entries {
			mode := r.u32()
			r.check(mode <= 2, "invalid data segment mode")
			if mode != 1 {
				var memory uint32
				if mode == 2 {
					memory = r.u32()
				}
				if memory >= d.Memories {
					r.check(false, "invalid data memory")
					return
				}
				d.offset(r, d.memory64[memory])
			}
			r.take(int(r.u32()))
			if r.err != nil {
				return
			}
		}
	}
}

func (d *decoder) count(kind byte) uint32 {
	return [...]uint32{d.Functions, d.Tables, d.Memories, uint32(len(d.Globals)), d.tags}[kind]
}

func (d *decoder) entity(r *reader, kind byte, imported bool) {
	r.check(d.count(kind) < maxItems, "too many declarations")
	switch kind {
	case 0:
		d.funcs = append(d.funcs, d.typeIndex(r))
		d.Functions++
	case 1:
		d.tables = append(d.tables, tableType{r.refType(), r.limits(false)})
		d.Tables++
	case 2:
		d.memory64 = append(d.memory64, r.limits(true))
		d.Memories++
	case 3:
		g := Global{Index: uint32(len(d.Globals)), Type: r.valueType(), Imported: imported}
		mut := r.byte()
		r.check(mut <= 1, "invalid global mutability")
		g.Mutable = mut == 1
		start := r.pos
		if !imported {
			typ, value := d.constant(r)
			r.check(typ == g.Type, "global initializer type mismatch")
			g.Value = value
		}
		d.Globals = append(d.Globals, g)
		if d.recordGlobals {
			d.literals = append(d.literals, literal{start, r.pos})
		}
	case 4:
		r.check(r.byte() == 0, "invalid tag attribute")
		d.typeIndex(r)
		d.tags++
	}
}

func (d *decoder) typeIndex(r *reader) uint32 {
	n := r.u32()
	r.check(n < uint32(len(d.types)), "invalid type index")
	return n
}

func (r *reader) limits(memory bool) bool {
	flags := r.u32()
	r.check(flags <= 7 && (flags&2 == 0 || memory && flags&1 != 0), "invalid limits flags")
	bits, max := uint(32), uint64(math.MaxUint32)
	if flags&4 != 0 {
		bits, max = 64, math.MaxUint64
	}
	min := r.leb(bits, false)
	if memory {
		max = max>>16 + 1
	}
	if flags&1 != 0 {
		limit := r.leb(bits, false)
		r.check(limit <= max, "limit too large")
		max = limit
	}
	r.check(min <= max, "minimum exceeds maximum")
	return bits == 64
}

func (r *reader) refType() string {
	typ := r.valueType()
	r.check(typ == "funcref" || typ == "externref", "unknown reference type")
	return typ
}

func (r *reader) valueType() string {
	switch r.byte() {
	case 0x7f:
		return "i32"
	case 0x7e:
		return "i64"
	case 0x7d:
		return "f32"
	case 0x7c:
		return "f64"
	case 0x7b:
		return "v128"
	case 0x70:
		return "funcref"
	case 0x6f:
		return "externref"
	default:
		r.check(false, "unknown value type")
		return ""
	}
}

func (d *decoder) constant(r *reader) (typ, value string) {
	switch r.byte() {
	case 0x41:
		typ, value = "i32", strconv.FormatInt(int64(r.leb(32, true)), 10)
	case 0x42:
		typ, value = "i64", strconv.FormatInt(int64(r.leb(64, true)), 10)
	case 0x43:
		if b := r.take(4); b != nil {
			typ, value = "f32", strconv.FormatFloat(float64(math.Float32frombits(binary.LittleEndian.Uint32(b))), 'g', -1, 32)
		}
	case 0x44:
		if b := r.take(8); b != nil {
			typ, value = "f64", strconv.FormatFloat(math.Float64frombits(binary.LittleEndian.Uint64(b)), 'g', -1, 64)
		}
	case 0x23:
		i := r.u32()
		if i < uint32(len(d.Globals)) && d.Globals[i].Imported && !d.Globals[i].Mutable {
			typ = d.Globals[i].Type
		} else {
			r.check(false, "invalid constant global reference")
		}
	case 0xd0:
		typ = r.refType()
	case 0xd2:
		r.check(r.u32() < d.Functions, "invalid function reference")
		typ = "funcref"
	case 0xfd:
		r.check(r.u32() == 12, "invalid vector constant")
		r.take(16)
		typ = "v128"
	default:
		r.check(false, "unsupported constant expression")
	}
	r.check(r.byte() == 0x0b, "expected end of constant expression")
	return
}

func (d *decoder) offset(r *reader, wide bool) {
	typ, _ := d.constant(r)
	r.check(typ == "i32" && !wide || typ == "i64" && wide, "invalid segment offset type")
}

func (d *decoder) element(r *reader) {
	flags := r.u32()
	r.check(flags <= 7, "invalid element segment flags")
	var table uint32
	if flags&1 == 0 {
		if flags&2 != 0 {
			table = r.u32()
		}
		if table >= d.Tables {
			r.check(false, "invalid element table")
			return
		}
		d.offset(r, d.tables[table].wide)
	}
	typ := "funcref"
	if flags&3 != 0 {
		if flags&4 != 0 {
			typ = r.refType()
		} else {
			r.check(r.byte() == 0, "expected function element kind")
		}
	}
	r.check(flags&1 != 0 || d.tables[table].ref == typ, "invalid table element type")
	for range r.vector(MaxModuleBytes) {
		if flags&4 != 0 {
			t, _ := d.constant(r)
			r.check(t == typ, "invalid element expression")
		} else {
			r.check(r.u32() < d.Functions, "invalid element function")
		}
		if r.err != nil {
			return
		}
	}
}
