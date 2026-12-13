package proto

import (
	"encoding/binary"
	"errors"
	"math"
	"strconv"
	"unicode/utf8"
)

var errPack = errors.New("invalid or truncated MessagePack value")

func unpack(src []byte, depth int, budget *int) (Value, error) {
	if depth > maxDepth {
		return Value{}, errLimit
	}
	if len(src) == 0 {
		return Value{}, errPack
	}
	code := src[0]
	data := src[1:]
	var v Value
	switch {
	case code <= 0x7f:
		v.Kind, v.Value = "uint", uint64(code)
	case code >= 0xe0:
		v.Kind, v.Value = "int", int64(int8(code))
	case code == 0xc0:
		v.Kind = "nil"
	case code == 0xc1:
		return Value{}, errPack
	case code == 0xc2 || code == 0xc3:
		v.Kind, v.Value = "bool", code == 0xc3
	case code == 0xca || code == 0xcb:
		width := 4 << int(code-0xca)
		if len(data) < width {
			return Value{}, errPack
		}
		var f float64
		if width == 4 {
			v.Kind = "float32"
			f = float64(math.Float32frombits(binary.BigEndian.Uint32(data)))
		} else {
			v.Kind = "float64"
			f = math.Float64frombits(binary.BigEndian.Uint64(data))
		}
		v.Value = f
		if math.IsNaN(f) || math.IsInf(f, 0) {
			v.Value = strconv.FormatFloat(f, 'g', -1, 64)
		}
		data = data[width:]
	case code >= 0xcc && code <= 0xd3:
		width := 1 << (code & 3)
		if len(data) < width {
			return Value{}, errPack
		}
		n := big(data[:width])
		if code <= 0xcf {
			v.Kind, v.Value = "uint", n
		} else {
			shift := 64 - width*8
			v.Kind, v.Value = "int", int64(n<<shift)>>shift
		}
		data = data[width:]
	default:
		var size uint64
		switch {
		case code < 0xa0:
			size = uint64(code & 15)
		case code < 0xc0:
			size = uint64(code & 31)
		case code >= 0xd4 && code <= 0xd8:
			size = 1 << (code - 0xd4)
		default:
			w := packHeader(code) - 1
			if w == 0 || len(data) < w {
				return Value{}, errPack
			}
			size = big(data[:w])
			data = data[w:]
		}
		switch {
		case code < 0xa0 || code >= 0xdc:
			v.Kind = "array"
			if code < 0x90 || code >= 0xde {
				v.Kind = "map"
				size *= 2
			}
			if size > uint64(len(data)) {
				return Value{}, errPack
			}
			if size > uint64(*budget) {
				return Value{}, errLimit
			}
			// Reserve sibling slots before descending so nested headers cannot
			// multiply the node budget before a short read.
			*budget -= int(size)
			v.Children = make([]Value, int(size))
			for i := range v.Children {
				child, err := unpack(data, depth+1, budget)
				if err != nil {
					return Value{}, err
				}
				v.Children[i] = child
				data = data[len(child.raw):]
			}
		default:
			switch {
			case code < 0xc0 || code >= 0xd9:
				v.Kind = "string"
			case code >= 0xc4 && code <= 0xc6:
				v.Kind = "binary"
			default:
				if len(data) == 0 {
					return Value{}, errPack
				}
				ext := int8(data[0])
				v.Kind, v.Ext = "ext", &ext
				data = data[1:]
			}
			if size > uint64(len(data)) {
				return Value{}, errPack
			}
			payload := data[:size]
			v.Value = payload
			if v.Kind == "string" && utf8.Valid(payload) {
				v.Value = string(payload)
			}
			data = data[size:]
		}
	}
	v.raw = src[:len(src)-len(data)]
	return v, nil
}

func big(b []byte) uint64 {
	var n uint64
	for _, c := range b {
		n = n<<8 | uint64(c)
	}
	return n
}

func packHeader(code byte) int {
	switch code {
	case 0xc4, 0xc7, 0xd9:
		return 2
	case 0xc5, 0xc8, 0xda, 0xdc, 0xde:
		return 3
	case 0xc6, 0xc9, 0xdb, 0xdd, 0xdf:
		return 5
	}
	return 1
}

func encodePack(v *Value, next any) ([]byte, error) {
	code := v.raw[0]
	switch v.Kind {
	case "nil":
		return []byte{0xc0}, nil
	case "bool":
		if next.(bool) {
			return []byte{0xc3}, nil
		}
		return []byte{0xc2}, nil
	case "int", "uint":
		marker := byte(0xcc)
		var bits uint64
		var needed uint64
		if v.Kind == "int" {
			n := next.(int64)
			if code >= 0xe0 && n >= -32 && n < 0 {
				return []byte{byte(n)}, nil
			}
			marker = 0xd0
			bits = uint64(n)
			needed = uint64(n^(n>>63)) << 1
		} else {
			bits = next.(uint64)
			if code <= 0x7f && bits < 128 {
				return []byte{byte(bits)}, nil
			}
			needed = bits
		}
		shift := byte(0)
		if code >= 0xcc && code <= 0xd3 {
			shift = code & 3
		}
		for shift < 3 && needed >= 1<<(8<<shift) {
			shift++
		}
		return sized(marker+shift, 1<<shift, bits), nil
	case "float32":
		return binary.BigEndian.AppendUint32([]byte{code}, math.Float32bits(next.(float32))), nil
	case "float64":
		return binary.BigEndian.AppendUint64([]byte{code}, math.Float64bits(next.(float64))), nil
	case "string":
		s := next.(string)
		if code < 0xc0 && len(s) < 32 {
			return append([]byte{0xa0 | byte(len(s))}, s...), nil
		}
		return append(lengthMarker(code, 0xd9, len(s)), s...), nil
	case "binary":
		b := next.([]byte)
		return append(lengthMarker(code, 0xc4, len(b)), b...), nil
	case "ext":
		b := next.([]byte)
		h := []byte{code}
		if code < 0xd4 || code > 0xd8 || len(b) != 1<<(code-0xd4) {
			h = lengthMarker(code, 0xc7, len(b))
		}
		return append(append(h, byte(*v.Ext)), b...), nil
	}
	return nil, errPack
}

func lengthMarker(code, base byte, n int) []byte {
	shift := byte(0)
	if code >= base && code <= base+2 {
		shift = code - base
	}
	for shift < 2 && n >= 1<<(8<<shift) {
		shift++
	}
	return sized(base+shift, 1<<shift, uint64(n))
}

func sized(marker byte, width int, n uint64) []byte {
	b := make([]byte, width+1)
	b[0] = marker
	for i := width; i > 0; i-- {
		b[i] = byte(n)
		n >>= 8
	}
	return b
}
