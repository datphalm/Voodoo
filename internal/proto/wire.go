// Package proto inspects schemaless Protobuf and MessagePack payloads.
package proto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	MaxBytes = 8 << 20
	maxDepth = 48
	maxNodes = 32768
)

var errLimit = errors.New("wire payload exceeds byte, depth or node limit")

type Document struct {
	Format   string `json:"format"`
	Encoding string `json:"encoding"`
	Root     Value  `json:"root"`
	source   []byte
	size     int
}

// Map children alternate keys and values, including duplicate and non-string keys.
// Raw spans preserve non-minimal widths, arbitrary byte strings and NaN payloads.
type Value struct {
	Tag      uint32  `json:"tag,omitempty"`
	Kind     string  `json:"kind"`
	Value    any     `json:"value,omitempty"`
	Ext      *int8   `json:"ext,omitempty"`
	Children []Value `json:"children,omitempty"`
	raw      []byte
	dirty    bool
	payload  int
}

func Decode(format, encoding string, data []byte) (*Document, error) {
	if len(data) > MaxBytes {
		return nil, errLimit
	}
	format = strings.ToLower(format)
	switch format {
	case "protobuf", "proto":
		format = "protobuf"
	case "messagepack", "msgpack":
		format = "msgpack"
	default:
		return nil, fmt.Errorf("unknown wire format %q", format)
	}
	source := bytes.Clone(data)
	body, encoding, err := openFrame(encoding, source)
	if err != nil {
		return nil, err
	}
	d := &Document{Format: format, Encoding: encoding, source: source, size: len(body)}
	budget := maxNodes
	if format == "protobuf" {
		d.Root, err = message(body, 0, &budget)
	} else {
		budget--
		d.Root, err = unpack(body, 0, &budget)
		if err == nil && len(d.Root.raw) != len(body) {
			return nil, errors.New("trailing MessagePack bytes")
		}
	}
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (d *Document) Encode() ([]byte, error) {
	if !d.Root.dirty {
		return bytes.Clone(d.source), nil
	}
	body := d.Root.appendTo(make([]byte, 0, d.size))
	return Wrap(d.Encoding, body)
}

func (v *Value) appendTo(dst []byte) []byte {
	if !v.dirty || len(v.Children) == 0 {
		return append(dst, v.raw...)
	}
	if v.Kind != "message" {
		dst = append(dst, v.raw[:packHeader(v.raw[0])]...)
	} else if v.Tag != 0 {
		_, k := binary.Uvarint(v.raw)
		dst = appendLength(append(dst, v.raw[:k]...), v.raw, uint64(v.payload))
	}
	for i := range v.Children {
		dst = v.Children[i].appendTo(dst)
	}
	return dst
}

// Set replaces one leaf. Paths use dotted Protobuf field tags (4[1].2 selects
// the second tag 4), or map keys and zero-based array indices for MessagePack.
// Slash-prefixed JSON pointers also address keys containing dots or slashes.
// Use @N for the Nth map entry if there is no literal key with that spelling.
func (d *Document) Set(path string, value json.RawMessage) error {
	if len(value) > MaxBytes || len(path) > 4096 {
		return errLimit
	}
	var parts []string
	if strings.HasPrefix(path, "/") {
		parts = strings.Split(path[1:], "/")
		for i := range parts {
			parts[i] = strings.ReplaceAll(strings.ReplaceAll(parts[i], "~1", "/"), "~0", "~")
		}
	} else if path != "" && path != "$" {
		parts = strings.Split(path, ".")
	}
	if len(parts) > maxDepth+1 {
		return errLimit
	}
	v := &d.Root
	var parents [maxDepth + 1]*Value
	for i, part := range parts {
		parents[i] = v
		v = v.child(part)
		if v == nil {
			return fmt.Errorf("wire path %q not found", path)
		}
	}
	if len(v.Children) != 0 || len(v.raw) == 0 {
		return errors.New("expected a scalar leaf")
	}
	if bytes.Equal(bytes.TrimSpace(value), []byte("null")) && v.Kind != "nil" {
		return errors.New("null cannot replace a typed leaf")
	}
	next, err := v.scalar(value)
	if err != nil {
		return err
	}
	var raw []byte
	if d.Format == "protobuf" {
		raw = encodeField(v, next)
	} else {
		raw, err = encodePack(v, next)
	}
	if err != nil {
		return err
	}
	if v.Kind == "varint" && v.Value == next || bytes.Equal(v.raw, raw) {
		return nil
	}
	// Propagate changed varint widths before committing the edit. This also
	// lets Encode write the whole tree in one pass, without moving subtrees.
	delta := len(raw) - len(v.raw)
	var payloads [maxDepth + 1]int
	for i := len(parts) - 1; i >= 0; i-- {
		p := parents[i]
		if p.Tag == 0 {
			continue
		}
		payloads[i] = p.payload + delta
		var prefix [binary.MaxVarintLen64]byte
		width := func(n int) int { return len(appendLength(prefix[:0], p.raw, uint64(n))) }
		delta += width(payloads[i]) - width(p.payload)
	}
	if d.size+delta > MaxBytes {
		return errLimit
	}
	d.size += delta
	v.Value, v.raw, v.dirty = next, raw, true
	for i, parent := range parents[:len(parts)] {
		parent.dirty = true
		parent.payload = payloads[i]
	}
	return nil
}

func (v *Value) child(part string) *Value {
	switch v.Kind {
	case "message":
		tag, occurrence, bracket := strings.Cut(part, "[")
		id, err := strconv.ParseUint(tag, 10, 29)
		if err != nil || id == 0 {
			return nil
		}
		n := 0
		if bracket {
			index, ok := strings.CutSuffix(occurrence, "]")
			if !ok {
				return nil
			}
			n, err = strconv.Atoi(index)
			if err != nil || n < 0 {
				return nil
			}
		}
		for i := range v.Children {
			if uint64(v.Children[i].Tag) == id {
				if n == 0 {
					return &v.Children[i]
				}
				n--
			}
		}
	case "array":
		i, err := strconv.Atoi(part)
		if err == nil && i >= 0 && i < len(v.Children) {
			return &v.Children[i]
		}
	case "map":
		for i := 0; i+1 < len(v.Children); i += 2 {
			key := &v.Children[i]
			if key.Kind == "string" && key.Value == part {
				return &v.Children[i+1]
			}
		}
		if n, ok := strings.CutPrefix(part, "@"); ok {
			i, err := strconv.Atoi(n)
			if err == nil && i >= 0 && i < len(v.Children)/2 {
				return &v.Children[2*i+1]
			}
		}
	}
	return nil
}

func (v *Value) scalar(b json.RawMessage) (any, error) {
	switch v.Kind {
	case "uint", "varint", "fixed64":
		var n uint64
		err := json.Unmarshal(b, &n)
		return n, err
	case "fixed32":
		var n uint32
		err := json.Unmarshal(b, &n)
		return uint64(n), err
	case "int":
		var n int64
		err := json.Unmarshal(b, &n)
		return n, err
	case "float32":
		var n float32
		err := json.Unmarshal(b, &n)
		return n, err
	case "float64":
		var n float64
		err := json.Unmarshal(b, &n)
		return n, err
	case "string":
		var s string
		err := json.Unmarshal(b, &s)
		return s, err
	case "bytes", "binary", "ext":
		var data []byte
		err := json.Unmarshal(b, &data)
		return data, err
	case "bool":
		var flag bool
		err := json.Unmarshal(b, &flag)
		return flag, err
	case "nil":
		if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
			return nil, nil
		}
	}
	return nil, fmt.Errorf("cannot replace %s with requested scalar", v.Kind)
}

func Edit(format, encoding string, data []byte, path string, value json.RawMessage) ([]byte, error) {
	doc, err := Decode(format, encoding, data)
	if err != nil {
		return nil, err
	}
	if err = doc.Set(path, value); err != nil {
		return nil, err
	}
	return doc.Encode()
}
