package proto

import (
	"encoding/binary"
	"errors"
	"unicode"
	"unicode/utf8"
)

var errField = errors.New("invalid or truncated Protobuf field")

func message(src []byte, depth int, budget *int) (Value, error) {
	if depth > maxDepth {
		return Value{}, errLimit
	}
	msg := Value{Kind: "message", raw: src, payload: len(src)}
	for len(src) > 0 {
		if *budget <= 0 {
			return Value{}, errLimit
		}
		*budget--
		start := src
		key, k := binary.Uvarint(src)
		if k <= 0 || key>>3 == 0 || key>>3 >= 1<<29 {
			return Value{}, errField
		}
		src = src[k:]
		var field Value
		switch key & 7 {
		case 0:
			n, w := binary.Uvarint(src)
			if w <= 0 {
				return Value{}, errField
			}
			field.Kind, field.Value = "varint", n
			src = src[w:]
		case 1:
			if len(src) < 8 {
				return Value{}, errField
			}
			field.Kind, field.Value = "fixed64", binary.LittleEndian.Uint64(src)
			src = src[8:]
		case 2:
			size, w := binary.Uvarint(src)
			if w <= 0 || size > uint64(len(src)-w) {
				return Value{}, errField
			}
			payload := src[w : w+int(size)]
			src = src[w+int(size):]
			// Length-delimited data is ambiguous. Prefer printable text and
			// accept a nested message only if every byte parses as a field.
			if printable(payload) {
				field.Kind, field.Value = "string", string(payload)
				break
			}
			if len(payload) > 1 {
				nested, err := message(payload, depth+1, budget)
				if err == nil {
					field = nested
					break
				}
				if err == errLimit {
					return Value{}, err
				}
			}
			field.Kind, field.Value = "bytes", payload
		case 5:
			if len(src) < 4 {
				return Value{}, errField
			}
			field.Kind, field.Value = "fixed32", uint64(binary.LittleEndian.Uint32(src))
			src = src[4:]
		default:
			return Value{}, errField
		}
		field.Tag = uint32(key >> 3)
		field.raw = start[:len(start)-len(src)]
		msg.Children = append(msg.Children, field)
	}
	return msg, nil
}

func printable(data []byte) bool {
	for len(data) > 0 {
		r, n := utf8.DecodeRune(data)
		if r == utf8.RuneError && n == 1 || !unicode.IsPrint(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
		data = data[n:]
	}
	return true
}

func encodeField(v *Value, next any) []byte {
	_, k := binary.Uvarint(v.raw)
	dst := append([]byte(nil), v.raw[:k]...)
	switch v.Kind {
	case "varint":
		return binary.AppendUvarint(dst, next.(uint64))
	case "fixed32":
		return binary.LittleEndian.AppendUint32(dst, uint32(next.(uint64)))
	case "fixed64":
		return binary.LittleEndian.AppendUint64(dst, next.(uint64))
	case "string":
		s := next.(string)
		return append(appendLength(dst, v.raw, uint64(len(s))), s...)
	default:
		b := next.([]byte)
		return append(appendLength(dst, v.raw, uint64(len(b))), b...)
	}
}

func appendLength(dst, raw []byte, size uint64) []byte {
	_, k := binary.Uvarint(raw)
	prev, w := binary.Uvarint(raw[k:])
	if prev == size {
		return append(dst, raw[k:k+w]...)
	}
	return binary.AppendUvarint(dst, size)
}
