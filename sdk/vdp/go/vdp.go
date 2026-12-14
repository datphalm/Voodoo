// Package vdp serves one authenticated, synchronous VDP v1 byte stream.
package vdp

import (
	"bytes"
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

var Invalid, Unsupported = errors.New("invalid parameters"), errors.New("unsupported method")

type request struct {
	Version string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id"`
	Method  string         `json:"method"`
	Params  jsontext.Value `json:"params"`
}

func read(r io.Reader) (req request, err error) {
	var n uint32
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return req, err
	}
	if n == 0 || n > MaxFrame {
		return req, errors.New("invalid frame size")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return req, io.ErrUnexpectedEOF
	}
	err = json.Unmarshal(data, &req, json.RejectUnknownMembers(true))
	_, idErr := strconv.ParseInt(string(req.ID), 10, 64)
	if err != nil || req.Version != "2.0" || len(req.ID) > 128 || idErr != nil && req.ID.Kind() != '"' ||
		len(req.Method) == 0 || len(req.Method) > 128 || strings.TrimSpace(req.Method) != req.Method || req.Params.Kind() != '{' {
		return req, errors.New("invalid request")
	}
	return req, nil
}

func send(w io.Writer, frame Object) error {
	frame["jsonrpc"] = "2.0"
	buf := bytes.NewBuffer(make([]byte, 4))
	if err := json.MarshalWrite(buf, frame, jsontext.PreserveRawStrings(true)); err != nil {
		return err
	}
	if buf.Len()-4 > MaxFrame {
		return errors.New("reply too large")
	}
	binary.LittleEndian.PutUint32(buf.Bytes(), uint32(buf.Len()-4))
	_, err := buf.WriteTo(w)
	return err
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
			var p struct {
				Version int    `json:"version"`
				Session string `json:"session"`
				Token   string `json:"token"`
			}
			if req.Method != "vdp.hello" || json.Unmarshal(req.Params, &p, json.RejectUnknownMembers(true)) != nil ||
				p.Version != 1 || p.Session != session || subtle.ConstantTimeCompare([]byte(token), []byte(p.Token)) != 1 {
				reply["error"] = Object{"code": -32001, "message": "unauthorized session"}
				return errors.Join(errors.New("unauthorized session"), send(w, reply))
			}
			ready = true
			result = Object{"version": 1, "driver": name, "capabilities": caps}
		case req.Method == "vdp.close" && json.Unmarshal(req.Params, &struct{}{}, json.RejectUnknownMembers(true)) == nil:
			ready = false
			result, err = Object{}, restore()
		default:
			var p Object
			var check struct {
				Expected uint64 `json:"expected"`
			}
			if req.Method == "vdp.close" || json.Unmarshal(req.Params, &p) != nil ||
				req.Method == "state.write" && json.Unmarshal(req.Params, &check) != nil {
				code, err = -32602, Invalid
				break
			}
			result, err = handle(req.Method, p)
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
