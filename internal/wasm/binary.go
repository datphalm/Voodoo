package wasm

import (
	"encoding/binary"
	"errors"
	"unicode/utf8"
)

type reader struct {
	data []byte
	pos  int
	err  error
}

func (r *reader) check(ok bool, reason string) {
	if !ok && r.err == nil {
		r.err = errors.New(reason)
	}
}

func (r *reader) take(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.data)-r.pos {
		r.check(false, "truncated payload")
		return nil
	}
	r.pos += n
	return r.data[r.pos-n : r.pos]
}

func (r *reader) byte() byte {
	if r.err != nil || r.pos == len(r.data) {
		r.check(false, "unexpected end of payload")
		return 0
	}
	b := r.data[r.pos]
	r.pos++
	return b
}

// Wasm permits padded LEBs, but bits beyond the width must match the sign.
func (r *reader) leb(bits uint, signed bool) uint64 {
	var v uint64
	for shift := uint(0); shift < bits; shift += 7 {
		b := r.byte()
		v |= uint64(b&0x7f) << shift
		if b&0x80 != 0 {
			continue
		}
		if width := bits - shift; width < 7 {
			if signed {
				width--
			}
			high := b >> width
			r.check(high == 0 || signed && high == 0x7f>>width, "LEB128 overflow")
		}
		if signed && b&0x40 != 0 {
			v |= ^uint64(0) << (shift + 7)
		}
		return v
	}
	r.check(false, "unterminated LEB128")
	return 0
}

func (r *reader) u32() uint32 { return uint32(r.leb(32, false)) }

func (r *reader) vector(limit uint32) uint32 {
	n := r.u32()
	r.check(n <= limit && n <= uint32(len(r.data)-r.pos), "invalid vector count")
	if r.err != nil {
		return 0
	}
	return n
}

func (r *reader) name() string {
	b := r.take(int(r.vector(1 << 16)))
	r.check(utf8.Valid(b), "invalid UTF-8 name")
	return string(b)
}

func uleb(dst []byte, n uint32) []byte {
	return binary.AppendUvarint(dst, uint64(n))
}

func sleb(dst []byte, n int64) []byte {
	for {
		b := byte(n) & 0x7f
		n >>= 7
		if n == 0 && b&0x40 == 0 || n == -1 && b&0x40 != 0 {
			return append(dst, b)
		}
		dst = append(dst, b|0x80)
	}
}
