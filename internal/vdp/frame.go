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
	"sync"
	"unicode/utf8"
)

var errFrame = errors.New("vdp: invalid JSON-RPC frame")

func (e *RPCError) Error() string { return fmt.Sprintf("vdp: %d: %s", e.Code, e.Message) }

func (f Frame) validate() error {
	if f.JSONRPC != "2.0" || len(f.ID) > 128 || !utf8.ValidString(f.Method) || len(f.Method) > 128 || strings.TrimSpace(f.Method) != f.Method {
		return errFrame
	}
	if f.Result != nil && len(f.Result) == 0 {
		return errFrame
	}
	if len(f.ID) > 0 && f.ID[0] != '"' {
		if _, err := strconv.ParseInt(string(f.ID), 10, 64); err != nil {
			return errFrame
		}
	}
	if f.Method != "" {
		if f.Error != nil || f.Result != nil || len(f.Params) == 0 || f.Params[0] != '{' {
			return errFrame
		}
	} else if len(f.ID) == 0 || f.Params != nil || (f.Result == nil) == (f.Error == nil) || f.Error != nil && f.Error.Message == "" {
		return errFrame
	}
	return nil
}

// Decode the method directly from the strict decoder. Absence is allowed for
// replies, but a present method must always be a nonempty string.
type wireMethod string

func (m *wireMethod) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	tok, err := d.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != '"' {
		return errFrame
	}
	*m = wireMethod(tok.String())
	if *m == "" {
		return errFrame
	}
	return nil
}

// DecodeFrame accepts one complete UTF-8 JSON object without its size prefix.
// Use the strict decoder for duplicate keys (including nested parameters),
// exact field names, Unicode validity and the single-value requirement.
func DecodeFrame(data []byte) (Frame, error) {
	if len(data) == 0 || len(data) > MaxFrameBytes {
		return Frame{}, errFrame
	}
	// Preserve error presence separately so error:null cannot stand in
	// for an absent error.
	var wire struct {
		Frame
		Method wireMethod      `json:"method"`
		Error  json.RawMessage `json:"error"`
	}
	if decode(data, &wire) != nil {
		return Frame{}, errFrame
	}
	f := wire.Frame
	f.Method = string(wire.Method)
	if wire.Error != nil {
		var rpc struct {
			Code    *int            `json:"code"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		}
		if decode(wire.Error, &rpc) != nil || rpc.Code == nil {
			return Frame{}, errFrame
		}
		f.Error = &RPCError{Code: *rpc.Code, Message: rpc.Message, Data: rpc.Data}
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

// Only an EOF before the first header byte ends an idle session cleanly.
func readRest(r io.Reader, b []byte) error {
	_, err := io.ReadFull(r, b)
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// Most requests and replies fit in 1 KiB. Only pool transient wire bytes.
// DecodeFrame owns its fields, and a Writer may not retain its input.
const smallFrame = 1024

var frameBuffers = sync.Pool{New: func() any {
	return bytes.NewBuffer(make([]byte, 0, smallFrame))
}}

func releaseFrame(buf *bytes.Buffer) {
	if buf.Cap() == smallFrame {
		buf.Reset()
		// Even a failed read or encode can leave session data past Len.
		clear(buf.AvailableBuffer()[:smallFrame])
		frameBuffers.Put(buf)
	}
}

func readPayload(r io.Reader, prefix [4]byte) (Frame, error) {
	n := binary.LittleEndian.Uint32(prefix[:])
	if n == 0 || n > MaxFrameBytes {
		return Frame{}, errFrame
	}
	var data []byte
	if n <= smallFrame {
		buf := frameBuffers.Get().(*bytes.Buffer)
		defer releaseFrame(buf)
		data = buf.AvailableBuffer()[:n]
	} else {
		data = make([]byte, n)
	}
	if err := readRest(r, data); err != nil {
		return Frame{}, err
	}
	return DecodeFrame(data)
}

func WriteFrame(w io.Writer, f Frame) error {
	if len(f.ID) > 128 || len(f.ID) > 0 && !jsontext.Value(f.ID).IsValid() {
		return errFrame
	}
	if f.Method != "" && f.Params == nil {
		f.Params = json.RawMessage("{}")
	}
	if err := f.validate(); err != nil {
		return err
	}
	if len(f.ID)+len(f.Result)+len(f.Params) > MaxFrameBytes ||
		f.Error != nil && len(f.Error.Message)+len(f.Error.Data) > MaxFrameBytes {
		return errFrame
	}
	// IDs are bounded raw JSON. HTML escaping could expand a valid ID
	// beyond the wire limit and make the reply unreadable by its sender.
	// Reserve the prefix, common envelope and payload together. jsontext
	// keeps a quarter of the written length available in a bytes.Buffer.
	size := 56 + len(f.ID) + len(f.Method) + len(f.Params) + len(f.Result)
	if f.Error != nil {
		size += len(f.Error.Message) + len(f.Error.Data) + 32
	}
	var buf *bytes.Buffer
	if size+size/4 <= smallFrame {
		buf = frameBuffers.Get().(*bytes.Buffer)
		defer releaseFrame(buf)
		buf.WriteString("\x00\x00\x00\x00")
	} else {
		buf = bytes.NewBuffer(make([]byte, 4, size+size/4))
	}
	if err := jsonv2.MarshalWrite(buf, &f, json.DefaultOptionsV1(), jsontext.EscapeForHTML(false),
		jsontext.EscapeForJS(false), jsontext.PreserveRawStrings(true),
		jsontext.AllowDuplicateNames(false), jsontext.AllowInvalidUTF8(false)); err != nil {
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
