package vdp

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

var errFrame = errors.New("vdp: invalid JSON-RPC frame")

func (e *RPCError) Error() string { return fmt.Sprintf("vdp: %d: %s", e.Code, e.Message) }

func (f Frame) validate() error {
	if f.JSONRPC != "2.0" || len(f.ID) > 128 || len(f.Method) > 128 || strings.TrimSpace(f.Method) != f.Method {
		return errFrame
	}
	if len(f.ID) > 0 && f.ID[0] != '"' {
		if _, err := strconv.ParseInt(string(f.ID), 10, 64); err != nil {
			return errFrame
		}
	}
	if f.Method != "" {
		if f.Error != nil || f.Result != nil || len(f.Params) > 0 && f.Params[0] != '{' && f.Params[0] != '[' {
			return errFrame
		}
	} else if len(f.ID) == 0 || f.Params != nil || (f.Result == nil) == (f.Error == nil) || f.Error != nil && f.Error.Message == "" {
		return errFrame
	}
	return nil
}

// DecodeFrame accepts one complete UTF-8 JSON object without its size prefix.
// A key is consumed only once so parser-dependent aliases cannot shadow it.
func DecodeFrame(data []byte) (Frame, error) {
	if len(data) == 0 || len(data) > MaxFrameBytes || !utf8.Valid(data) {
		return Frame{}, errFrame
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return Frame{}, errFrame
	}
	var f Frame
	var seen uint8
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return Frame{}, errFrame
		}
		var field any
		var bit uint8
		switch key {
		case "jsonrpc":
			field, bit = &f.JSONRPC, 1
		case "id":
			field, bit = &f.ID, 2
		case "method":
			field, bit = &f.Method, 4
		case "params":
			field, bit = &f.Params, 8
		case "result":
			field, bit = &f.Result, 16
		case "error":
			field, bit = &f.Error, 32
		default:
			return Frame{}, errFrame
		}
		if seen&bit != 0 || dec.Decode(field) != nil {
			return Frame{}, errFrame
		}
		seen |= bit
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') || len(bytes.Trim(data[dec.InputOffset():], " \t\r\n")) != 0 ||
		seen&4 != 0 && f.Method == "" || seen&32 != 0 && f.Error == nil {
		return Frame{}, errFrame
	}
	if err := f.validate(); err != nil {
		return Frame{}, err
	}
	return f, nil
}

func ReadFrame(r io.Reader) (Frame, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return Frame{}, err
	}
	return readPayload(r, prefix)
}

func readPayload(r io.Reader, prefix [4]byte) (Frame, error) {
	n := binary.LittleEndian.Uint32(prefix[:])
	if n == 0 || n > MaxFrameBytes {
		return Frame{}, errFrame
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return Frame{}, err
	}
	return DecodeFrame(data)
}

func WriteFrame(w io.Writer, f Frame) error {
	if err := f.validate(); err != nil {
		return err
	}
	if len(f.ID)+len(f.Result)+len(f.Params) > MaxFrameBytes {
		return errFrame
	}
	// IDs are bounded raw JSON. HTML escaping could expand a valid ID
	// beyond the wire limit and make the reply unreadable by its sender.
	var buf bytes.Buffer
	buf.Write([]byte{0, 0, 0, 0})
	if err := jsonv2.MarshalWrite(&buf, &f, json.DefaultOptionsV1(), jsontext.EscapeForHTML(false), jsontext.EscapeForJS(false)); err != nil {
		return err
	}
	data := buf.Bytes()
	if len(data)-4 > MaxFrameBytes {
		return errFrame
	}
	binary.LittleEndian.PutUint32(data, uint32(len(data)-4))
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
