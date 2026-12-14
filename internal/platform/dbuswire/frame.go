// Package dbuswire implements the D-Bus v1 framing and value subset used by AT-SPI.
package dbuswire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	call     = 1
	returned = 2
	failure  = 3
	signal   = 4

	maxHeader = 64 << 10
	maxBody   = 4 << 20
)

var errWire = errors.New("invalid or unsupported D-Bus message")

type byteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

type field struct {
	code, kind byte
	text       string
	number     uint32
}

type Message struct {
	Type, Flags byte
	Serial      uint32
	BigEndian   bool
	Body        []byte
	fields      []field
}

func (m Message) order() byteOrder {
	if m.BigEndian {
		return binary.BigEndian
	}
	return binary.LittleEndian
}

func (m Message) header(code byte) field {
	for _, f := range m.fields {
		if f.code == code {
			return f
		}
	}
	return field{}
}

func (m Message) valid() bool {
	if m.Serial == 0 || len(m.Body) > maxBody || (len(m.Body) > 0) != (m.header(8).text != "") {
		return false
	}
	switch m.Type {
	case call, signal:
		return m.header(1).text != "" && m.header(3).text != "" && (m.Type != signal || m.header(2).text != "")
	case returned, failure:
		return m.header(5).number != 0 && (m.Type != failure || m.header(4).text != "")
	}
	return false
}

func validPath(s string) bool {
	if s == "/" {
		return true
	}
	if len(s) < 2 || s[0] != '/' || s[len(s)-1] == '/' || strings.Contains(s, "//") {
		return false
	}
	for _, c := range s[1:] {
		if !(c == '/' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func safeString(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func NewCall(serial uint32, destination, path, iface, member string, args ...string) (Message, error) {
	m := Message{Type: call, Serial: serial}
	if serial == 0 || len(args) > 255 || !validPath(path) || len(path) > maxHeader/2 {
		return Message{}, errWire
	}
	for _, s := range []string{destination, iface, member} {
		if len(s) < 1 || len(s) > 255 || !safeString(s) {
			return Message{}, errWire
		}
	}
	m.fields = []field{
		{code: 1, kind: 'o', text: path},
		{code: 2, kind: 's', text: iface},
		{code: 3, kind: 's', text: member},
		{code: 6, kind: 's', text: destination},
	}
	if len(args) != 0 {
		m.fields = append(m.fields, field{code: 8, kind: 'g', text: strings.Repeat("s", len(args))})
	}
	for _, s := range args {
		if align(len(m.Body), 4)+len(s)+5 > maxBody || !safeString(s) {
			return Message{}, errWire
		}
		m.Body = appendText(pad(m.Body, 4), binary.LittleEndian, s)
	}
	return m, nil
}

func align(n, boundary int) int { return (n + boundary - 1) & -boundary }

func pad(buf []byte, boundary int) []byte {
	return append(buf, make([]byte, (-len(buf))&(boundary-1))...)
}

func appendText(buf []byte, order byteOrder, s string) []byte {
	buf = order.AppendUint32(buf, uint32(len(s)))
	buf = append(buf, s...)
	return append(buf, 0)
}

func (m Message) MarshalBinary() ([]byte, error) {
	if !m.valid() {
		return nil, errWire
	}
	order := m.order()
	out := make([]byte, 16, 128+len(m.Body))
	out[0], out[1], out[2], out[3] = 'l', m.Type, m.Flags, 1
	if m.BigEndian {
		out[0] = 'B'
	}
	order.PutUint32(out[4:], uint32(len(m.Body)))
	order.PutUint32(out[8:], m.Serial)
	for _, f := range m.fields {
		out = append(pad(out, 8), f.code, 1, f.kind, 0)
		switch f.kind {
		case 'u':
			out = order.AppendUint32(out, f.number)
		case 'g':
			out = append(out, byte(len(f.text)))
			out = append(out, f.text...)
			out = append(out, 0)
		default:
			out = appendText(out, order, f.text)
		}
	}
	if len(out)-16 > maxHeader {
		return nil, errWire
	}
	order.PutUint32(out[12:], uint32(len(out)-16))
	return append(pad(out, 8), m.Body...), nil
}

type reader struct {
	data  []byte
	pos   int
	order byteOrder
}

func (r *reader) skip(boundary int) bool {
	end := align(r.pos, boundary)
	if end > len(r.data) {
		return false
	}
	for _, v := range r.data[r.pos:end] {
		if v != 0 {
			return false
		}
	}
	r.pos = end
	return true
}

func (r *reader) uint32() (uint32, bool) {
	if !r.skip(4) || len(r.data)-r.pos < 4 {
		return 0, false
	}
	n := r.order.Uint32(r.data[r.pos:])
	r.pos += 4
	return n, true
}

func (r *reader) text(kind byte) (string, bool) {
	var n uint32
	if kind == 'g' {
		if r.pos >= len(r.data) {
			return "", false
		}
		n = uint32(r.data[r.pos])
		r.pos++
	} else {
		var ok bool
		if n, ok = r.uint32(); !ok {
			return "", false
		}
	}
	if n >= uint32(len(r.data)-r.pos) || r.data[r.pos+int(n)] != 0 {
		return "", false
	}
	raw := r.data[r.pos : r.pos+int(n)]
	r.pos += int(n) + 1
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "", false
	}
	s := string(raw)
	return s, kind != 'o' || validPath(s)
}

func sizes(data []byte) (header, total int, err error) {
	if len(data) < 16 || data[0] != 'l' && data[0] != 'B' || data[3] != 1 {
		return 0, 0, errWire
	}
	order := Message{BigEndian: data[0] == 'B'}.order()
	h, b := order.Uint32(data[12:]), order.Uint32(data[4:])
	if h > maxHeader || b > maxBody {
		return 0, 0, errWire
	}
	return 16 + int(h), 16 + align(int(h), 8) + int(b), nil
}

// Parse borrows the body from data. Header array entries are 8-byte aligned
// structs whose variants contain a single primitive value.
func Parse(data []byte) (Message, error) {
	end, total, err := sizes(data)
	if err != nil || total != len(data) {
		return Message{}, errWire
	}
	m := Message{BigEndian: data[0] == 'B', Type: data[1], Flags: data[2]}
	r := reader{data: data[:end], pos: 16, order: m.order()}
	m.Serial = r.order.Uint32(data[8:])
	var seen [256]bool
	for r.pos < end {
		if !r.skip(8) || end-r.pos < 4 {
			return Message{}, errWire
		}
		h := data[r.pos : r.pos+4]
		f := field{code: h[0], kind: h[2]}
		const types = "\x00osssussgu"
		if h[1] != 1 || h[3] != 0 || f.code == 0 || seen[f.code] || int(f.code) < len(types) && types[f.code] != f.kind {
			return Message{}, errWire
		}
		seen[f.code] = true
		r.pos += 4
		var ok bool
		switch f.kind {
		case 'u':
			f.number, ok = r.uint32()
			if f.code == 9 && f.number != 0 {
				return Message{}, errWire
			}
		case 's', 'o', 'g':
			f.text, ok = r.text(f.kind)
		}
		if !ok {
			return Message{}, errWire
		}
		m.fields = append(m.fields, f)
	}
	r.data = data
	if !r.skip(8) {
		return Message{}, errWire
	}
	m.Body = data[r.pos:]
	if !m.valid() {
		return Message{}, errWire
	}
	return m, nil
}

func Read(r io.Reader) (Message, error) {
	var header [16]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Message{}, err
	}
	_, total, err := sizes(header[:])
	if err != nil {
		return Message{}, err
	}
	buf := make([]byte, total)
	copy(buf, header[:])
	if _, err := io.ReadFull(r, buf[16:]); err != nil {
		return Message{}, err
	}
	return Parse(buf)
}
