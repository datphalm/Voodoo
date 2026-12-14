package wasm

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Function and global indices include imports, matching the binary index spaces.
type Options struct {
	ExportMemory bool              `json:"exportMemory,omitempty"`
	MemoryName   string            `json:"memoryName,omitempty"`
	Globals      map[uint32]string `json:"globals,omitempty"`
	Count        []uint32          `json:"count,omitempty"`
	CountAll     bool              `json:"countAll,omitempty"`
}

type Change struct {
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	Before []byte `json:"before,omitempty"`
}

type Rollback struct {
	OriginalSHA256 string   `json:"originalSha256"`
	PatchedSHA256  string   `json:"patchedSha256"`
	Changes        []Change `json:"changes,omitempty"`
}

func (r *Rollback) Restore(patched []byte) ([]byte, error) {
	if r == nil || len(patched) > MaxModuleBytes {
		return nil, errors.New("wasm: patch digest mismatch")
	}
	var sumBuf [sha256.Size * 2]byte
	sum := sha256.Sum256(patched)
	hex.Encode(sumBuf[:], sum[:])
	if string(sumBuf[:]) != r.PatchedSHA256 {
		return nil, errors.New("wasm: patch digest mismatch")
	}
	size, prev := len(patched), 0
	for _, c := range r.Changes {
		if c.Offset < prev || c.Offset > len(patched) || c.Length < 0 || c.Length > len(patched)-c.Offset || len(c.Before) > MaxModuleBytes {
			return nil, errors.New("wasm: invalid restore extent")
		}
		size += len(c.Before) - c.Length
		if size > 2*MaxModuleBytes {
			return nil, errors.New("wasm: excessive restore data")
		}
		prev = c.Offset + c.Length
	}
	if size > MaxModuleBytes {
		return nil, errors.New("wasm: restored module too large")
	}
	out := make([]byte, 0, size)
	prev = 0
	for _, c := range r.Changes {
		out = append(out, patched[prev:c.Offset]...)
		out = append(out, c.Before...)
		prev = c.Offset + c.Length
	}
	out = append(out, patched[prev:]...)
	sum = sha256.Sum256(out)
	hex.Encode(sumBuf[:], sum[:])
	if string(sumBuf[:]) != r.OriginalSHA256 {
		return nil, errors.New("wasm: original digest mismatch")
	}
	return out, nil
}

type edit struct {
	start, end int
	data       []byte
}

type rewriter struct {
	Options
	dst               io.Writer
	original, patched hash.Hash
	size, sections    int
	undo              Rollback
	counters          []uint32
}

func Rewrite(data []byte, opts Options) ([]byte, *Rollback, error) {
	if len(data) > MaxModuleBytes {
		return nil, nil, errors.New("wasm: module too large")
	}
	var dst bytes.Buffer
	dst.Grow(min(MaxModuleBytes, len(data)+64))
	w, err := start(&dst, opts)
	if err != nil {
		return nil, nil, err
	}
	d := decoder{recordBodies: opts.CountAll || len(opts.Count) > 0, recordGlobals: len(opts.Globals) > 0}
	if err := d.scan(data, nil, w); err != nil {
		return nil, nil, err
	}
	return dst.Bytes(), w.rollback(), nil
}

// RewriteStream buffers at most one input section at a time. Publish dst only
// on success because later sections can invalidate earlier index references.
func RewriteStream(dst io.Writer, src io.Reader, opts Options) (*Rollback, error) {
	input := bufio.NewReader(src)
	var header [len(magic)]byte
	if _, err := io.ReadFull(input, header[:]); err != nil {
		return nil, err
	}
	if string(header[:]) != magic {
		return nil, errors.New("wasm: invalid header")
	}
	w, err := start(dst, opts)
	if err != nil {
		return nil, err
	}
	d := decoder{Info: Info{Size: len(magic)}, recordBodies: opts.CountAll || len(opts.Count) > 0, recordGlobals: len(opts.Globals) > 0}
	for {
		id, err := input.ReadByte()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		var size [5]byte
		for i := range size {
			size[i], err = input.ReadByte()
			if err != nil {
				return nil, err
			}
			if size[i]&0x80 == 0 {
				break
			}
		}
		r := reader{data: size[:]}
		n := r.u32()
		head := 1 + r.pos
		if r.err != nil || uint64(n)+uint64(d.Size+head) > MaxModuleBytes {
			return nil, errors.New("wasm: invalid section length")
		}
		frame := make([]byte, head+int(n))
		frame[0] = id
		copy(frame[1:], size[:r.pos])
		if _, err := io.ReadFull(input, frame[head:]); err != nil {
			return nil, err
		}
		if err := d.accept(frame, head, w); err != nil {
			return nil, err
		}
	}
	if err := d.finish(w); err != nil {
		return nil, err
	}
	return w.rollback(), nil
}

func start(dst io.Writer, opts Options) (*rewriter, error) {
	if len(opts.Count) > maxItems || len(opts.Globals) > maxItems || opts.CountAll && len(opts.Count) != 0 ||
		len(opts.MemoryName) > 1<<16 || !utf8.ValidString(opts.MemoryName) || opts.MemoryName != "" && !opts.ExportMemory {
		return nil, errors.New("wasm: invalid rewrite options")
	}
	w := &rewriter{Options: opts, dst: dst, original: sha256.New(), patched: sha256.New()}
	w.original.Write([]byte(magic))
	return w, w.emit([]byte(magic))
}

func (w *rewriter) rollback() *Rollback {
	w.undo.OriginalSHA256 = hex.EncodeToString(w.original.Sum(nil))
	w.undo.PatchedSHA256 = hex.EncodeToString(w.patched.Sum(nil))
	return &w.undo
}

func (w *rewriter) emit(data []byte) error {
	if len(data) > MaxModuleBytes-w.size || w.sections > maxSections {
		return errors.New("wasm: rewrite exceeds module limits")
	}
	n, err := w.dst.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	w.size += n
	w.patched.Write(data)
	return nil
}

func (w *rewriter) section(d *decoder, s Section, frame []byte, head int) error {
	w.original.Write(frame)
	w.sections++
	if s.ID != 0 {
		if err := w.insert(d, order[s.ID]); err != nil {
			return err
		}
	}
	switch s.ID {
	case 0:
		if (s.Custom == "linking" || strings.HasPrefix(s.Custom, "reloc.")) && (w.ExportMemory || len(w.Globals) > 0 || len(w.Count) > 0 || w.CountAll) {
			return errors.New("wasm: cannot instrument a relocatable object")
		}
	case 6:
		return w.globals(d, frame, head)
	case 7:
		return w.exports(d, frame, head)
	case 10:
		if len(w.counters) > 0 {
			return w.code(d, frame, head)
		}
	}
	return w.emit(frame)
}

func (w *rewriter) insert(d *decoder, next byte) error {
	if d.rank < order[6] && next > order[6] {
		if err := w.globals(d, nil, 0); err != nil {
			return err
		}
	}
	if d.rank < order[7] && next > order[7] {
		return w.exports(d, nil, 0)
	}
	return nil
}

func (w *rewriter) globals(d *decoder, frame []byte, head int) error {
	if !w.CountAll && len(w.Count) == 0 && len(w.Globals) == 0 {
		return w.apply(6, frame, head, nil)
	}
	for index := range w.Globals {
		if index >= uint32(len(d.Globals)) || d.Globals[index].Value == "" {
			return fmt.Errorf("wasm: global %d is not a defined numeric constant", index)
		}
	}
	if w.CountAll {
		if d.Functions == d.ImportedFunctions {
			return errors.New("wasm: no local functions to count")
		}
		w.counters = make([]uint32, 0, d.Functions-d.ImportedFunctions)
		for i := d.ImportedFunctions; i < d.Functions; i++ {
			w.counters = append(w.counters, i)
		}
	} else {
		w.counters = slices.Clone(w.Count)
		slices.Sort(w.counters)
		for i, n := range w.counters {
			if n < d.ImportedFunctions || n >= d.Functions || i != 0 && n == w.counters[i-1] {
				return fmt.Errorf("wasm: invalid or duplicate local function index %d", n)
			}
		}
	}
	if len(d.Globals)+len(w.counters) > maxItems {
		return errors.New("wasm: too many counter globals")
	}
	changes := make([]edit, 0, len(w.Globals)+2)
	if len(w.counters) > 0 {
		changes = append(changes, extendVector(frame[head:], len(w.counters)))
	}
	for _, g := range d.Globals {
		value, ok := w.Globals[g.Index]
		if !ok {
			continue
		}
		if len(value) > 128 {
			return errors.New("wasm: global constant too long")
		}
		encoded, err := encodeConstant(g.Type, value)
		if err != nil {
			return fmt.Errorf("wasm: global %d: %w", g.Index, err)
		}
		span := d.literals[g.Index]
		changes = append(changes, edit{span.start, span.end, encoded})
	}
	if len(w.counters) > 0 {
		// Append mutable i64s so existing global indices and imports stay fixed.
		globals := bytes.Repeat([]byte{0x7e, 1, 0x42, 0, 0x0b}, len(w.counters))
		changes = append(changes, edit{len(frame) - head, len(frame) - head, globals})
	}
	return w.apply(6, frame, head, changes)
}

func encodeConstant(typ, value string) ([]byte, error) {
	bits := 32
	if typ == "i64" || typ == "f64" {
		bits = 64
	}
	var out []byte
	if typ == "i32" || typ == "i64" {
		n, err := strconv.ParseInt(value, 10, bits)
		if err != nil {
			return nil, err
		}
		op := byte(0x41)
		if bits == 64 {
			op = 0x42
		}
		out = sleb([]byte{op}, n)
	} else {
		n, err := strconv.ParseFloat(value, bits)
		if err != nil {
			return nil, err
		}
		if bits == 32 {
			out = binary.LittleEndian.AppendUint32([]byte{0x43}, math.Float32bits(float32(n)))
		} else {
			out = binary.LittleEndian.AppendUint64([]byte{0x44}, math.Float64bits(n))
		}
	}
	return append(out, 0x0b), nil
}

func extendVector(payload []byte, n int) edit {
	r := reader{data: payload}
	var count uint32
	if len(payload) != 0 {
		count = r.u32()
	}
	return edit{0, r.pos, uleb(nil, count+uint32(n))}
}

func (w *rewriter) exports(d *decoder, frame []byte, head int) error {
	var extra []byte
	n := 0
	add := func(name string, kind byte, index uint32) error {
		if d.names[name] || name == w.MemoryName && kind == 3 {
			return fmt.Errorf("wasm: export %q already in use", name)
		}
		extra = uleb(extra, uint32(len(name)))
		extra = append(extra, name...)
		extra = uleb(append(extra, kind), index)
		n++
		return nil
	}
	if w.ExportMemory {
		if d.Memories == 0 {
			return errors.New("wasm: no memory to export")
		}
		present := slices.ContainsFunc(d.Exports, func(e Export) bool {
			return e.Kind == "memory" && e.Index == 0 && (w.MemoryName == "" || w.MemoryName == e.Name)
		})
		if !present {
			name := w.MemoryName
			if name == "" {
				name = "memory"
			}
			if err := add(name, 2, 0); err != nil {
				return err
			}
		}
	}
	for i, index := range w.counters {
		name := "voodoo.count." + strconv.FormatUint(uint64(index), 10)
		if err := add(name, 3, uint32(len(d.Globals)+i)); err != nil {
			return err
		}
	}
	if len(d.Exports)+n > maxItems {
		return errors.New("wasm: too many exports")
	}
	if n == 0 {
		return w.apply(7, frame, head, nil)
	}
	end := len(frame) - head
	return w.apply(7, frame, head, []edit{extendVector(frame[head:], n), {end, end, extra}})
}

func (w *rewriter) code(d *decoder, frame []byte, head int) error {
	edits := make([]edit, 0, 2*len(w.counters))
	// 3-byte global indices, 4-byte body length and 5 opcode/immediate bytes.
	buf := make([]byte, 0, 15*len(w.counters))
	for i, index := range w.counters {
		b := d.bodies[index-d.ImportedFunctions]
		global := uint32(len(d.Globals) + i)
		// global.get, i64.const 1, i64.add, global.set. No stack effect.
		start := len(buf)
		buf = uleb(append(buf, 0x23), global)
		buf = uleb(append(buf, 0x42, 1, 0x7c, 0x24), global)
		end := len(buf)
		buf = uleb(buf, uint32(b.end-b.start+end-start))
		edits = append(edits, edit{b.sizeAt, b.start, buf[end:]}, edit{b.codeAt, b.codeAt, buf[start:end]})
	}
	return w.apply(10, frame, head, edits)
}

func (w *rewriter) apply(id byte, frame []byte, head int, edits []edit) error {
	if len(edits) == 0 {
		if len(frame) == 0 {
			return nil
		}
		return w.emit(frame)
	}
	if len(frame) == 0 {
		w.sections++
	}
	payload := frame[head:]
	n := len(payload)
	for _, e := range edits {
		n += len(e.data) - (e.end - e.start)
	}
	if n > MaxModuleBytes-w.size {
		return errors.New("wasm: section exceeds module limit")
	}
	header := frame[:head]
	if n != len(payload) {
		header = uleb([]byte{id}, uint32(n))
	}
	var out []byte
	if dst, ok := w.dst.(*bytes.Buffer); ok {
		dst.Grow(len(header) + n)
		out = dst.AvailableBuffer()
	} else {
		out = make([]byte, 0, len(header)+n)
	}
	w.undo.Changes = slices.Grow(w.undo.Changes, 1+len(edits))
	replace := func(before, after []byte) {
		if !bytes.Equal(before, after) {
			w.undo.Changes = append(w.undo.Changes, Change{w.size + len(out), len(after), bytes.Clone(before)})
		}
		out = append(out, after...)
	}
	replace(frame[:head], header)
	prev := 0
	for _, e := range edits {
		out = append(out, payload[prev:e.start]...)
		replace(payload[e.start:e.end], e.data)
		prev = e.end
	}
	out = append(out, payload[prev:]...)
	return w.emit(out)
}
