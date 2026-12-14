// Package vdp serves one authenticated, synchronous VDP v1 byte stream.
package vdp

import (
	"crypto/subtle"
	"encoding/binary"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

const MaxFrame = 1 << 20

type Object = map[string]any
type Handler func(method string, params Object) (any, error)

var Invalid = errors.New("invalid parameters")
var Unsupported = errors.New("unsupported method")

type request struct {
	Version string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id"`
	Method  string         `json:"method"`
	Params  Object         `json:"params"`
}

func read(r io.Reader) (request, error) {
	var req request
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return req, err
	}
	n := binary.LittleEndian.Uint32(header[:])
	if n == 0 || n > MaxFrame {
		return req, errors.New("invalid frame size")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return req, io.ErrUnexpectedEOF
	}
	if err := json.Unmarshal(data, &req, json.RejectUnknownMembers(true)); err != nil {
		return req, err
	}
	_, err := strconv.ParseInt(string(req.ID), 10, 64)
	if req.Version != "2.0" || len(req.ID) > 128 || err != nil && req.ID.Kind() != '"' ||
		len(req.Method) == 0 || len(req.Method) > 128 || strings.TrimSpace(req.Method) != req.Method || req.Params == nil {
		return req, errors.New("invalid request")
	}
	return req, nil
}

func send(w io.Writer, frame Object) error {
	frame["jsonrpc"] = "2.0"
	b, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if len(b) > MaxFrame {
		return errors.New("reply too large")
	}
	h := binary.LittleEndian.AppendUint32(nil, uint32(len(b)))
	for _, part := range [][]byte{h, b} {
		n, err := w.Write(part)
		if err != nil {
			return err
		}
		if n != len(part) {
			return io.ErrShortWrite
		}
	}
	return nil
}

// Emit runs on the handler's goroutine so replies and notifications cannot interleave.
func Emit(w io.Writer, subscription string, event Object) error {
	return send(w, Object{"method": "event.emit", "params": Object{"subscription": subscription, "event": event}})
}

// Serve calls restore once after authentication, including on EOF or a failed reply.
// The handler owns receipt storage and reverses outstanding writes in restore.
func Serve(r io.Reader, w io.Writer, name string, methods []string, handle Handler, restore func() error) (err error) {
	if handle == nil || restore == nil || name == "" {
		return Invalid
	}
	// A broken stdout pipe must reach deferred rollback on Unix.
	if w == os.Stdout {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGPIPE)
		defer signal.Stop(sig)
	}
	session, token := os.Getenv("VOODOO_VDP_SESSION"), os.Getenv("VOODOO_VDP_TOKEN")
	if len(session) == 0 || len(session) > 128 || len(token) < 16 || len(token) > 512 || strings.ContainsAny(session+token, "\r\n") {
		return errors.New("invalid credentials")
	}
	caps := make([]Object, 0, len(methods))
	for _, method := range methods {
		caps = append(caps, Object{"name": method, "version": 1})
	}
	ready := false
	defer func() {
		if ready {
			err = errors.Join(err, restore())
		}
	}()
	for {
		req, err := read(r)
		if err == io.EOF && ready {
			return nil
		}
		if err != nil {
			return err
		}
		reply := Object{"id": req.ID}
		code := -32000
		var result any
		switch {
		case !ready:
			p := req.Params
			supplied, _ := p["token"].(string)
			if req.Method != "vdp.hello" || len(p) != 3 || p["version"] != float64(1) || p["session"] != session ||
				subtle.ConstantTimeCompare([]byte(token), []byte(supplied)) != 1 {
				reply["error"] = Object{"code": -32001, "message": "unauthorized session"}
				return errors.Join(errors.New("unauthorized session"), send(w, reply))
			}
			ready = true
			result = Object{"version": 1, "driver": name, "capabilities": caps}
		case req.Method == "vdp.close":
			ready = false
			result, err = Object{}, restore()
		default:
			result, err = handle(req.Method, req.Params)
			if errors.Is(err, Invalid) {
				code = -32602
			}
			if errors.Is(err, Unsupported) {
				code = -32601
			}
		}
		if err != nil {
			reply["error"] = Object{"code": code, "message": err.Error()}
		} else {
			reply["result"] = result
		}
		if e := send(w, reply); e != nil || !ready {
			return errors.Join(e, err)
		}
	}
}

// Journal records one stack of dependent effects. Save the inverse before mutating.
type Journal struct {
	next  uint64
	items []receipt
}
type receipt struct {
	id   string
	undo func() error
}

func (j *Journal) Save(undo func() error) (string, error) {
	if undo == nil {
		return "", Invalid
	}
	if len(j.items) >= 4096 {
		return "", errors.New("rollback journal full")
	}
	j.next++
	id := strconv.FormatUint(j.next, 10)
	j.items = append(j.items, receipt{id, undo})
	return id, nil
}

func (j *Journal) Rollback(id string) (Object, error) {
	n := len(j.items) - 1
	if n < 0 || j.items[n].id != id {
		return nil, Invalid
	}
	if err := j.items[n].undo(); err != nil {
		return nil, err
	}
	j.items[n] = receipt{}
	j.items = j.items[:n]
	return Object{"restored": true}, nil
}

func (j *Journal) Restore() error {
	for len(j.items) > 0 {
		if _, err := j.Rollback(j.items[len(j.items)-1].id); err != nil {
			return err
		}
	}
	return nil
}
