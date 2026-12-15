package main

import (
	"crypto/tls"
	"encoding/binary"
	"errors"
	"sync"
)

const (
	h2Preface    = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
	h2FrameLimit = 16 << 10
)

var errH2Frame = errors.New("invalid HTTP/2 fixture frame")

// Observe plaintext between the driver-owned TLS session and net/http. The
// transport has a background reader and may send control frames at any time.
type h2Wire struct {
	*tls.Conn
	mu             sync.Mutex
	sent, received h2Direction
}

func (w *h2Wire) Read(b []byte) (int, error) {
	n, err := w.Conn.Read(b)
	w.mu.Lock()
	defer w.mu.Unlock()
	if e := w.received.feed(b[:n]); e != nil {
		return 0, e
	}
	return n, err
}

func (w *h2Wire) Write(b []byte) (int, error) {
	w.mu.Lock()
	err := w.sent.feed(b)
	w.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return w.Conn.Write(b)
}

func (w *h2Wire) take() (h2Message, h2Message) {
	w.mu.Lock()
	defer w.mu.Unlock()
	sent, received := w.sent.msg, w.received.msg
	w.sent.msg, w.received.msg = h2Message{}, h2Message{}
	return sent, received
}

type h2Direction struct {
	preface string
	pending []byte
	msg     h2Message
}

// A TLS read may split a nine-byte frame header or contain multiple frames.
// Keep an incomplete control frame across exchanges. The fixture peer and
// local transport both keep data and header blocks below 16 KiB.
func (d *h2Direction) feed(b []byte) error {
	if len(d.preface) != 0 {
		n := min(len(b), len(d.preface))
		if string(b[:n]) != d.preface[:n] {
			return errH2Frame
		}
		d.preface, b = d.preface[n:], b[n:]
	}
	for len(b) > 0 {
		if len(d.pending) < 9 {
			n := min(9-len(d.pending), len(b))
			d.pending = append(d.pending, b[:n]...)
			b = b[n:]
			if len(d.pending) < 9 {
				return nil
			}
		}
		size := int(binary.BigEndian.Uint32(d.pending) >> 8)
		if size > h2FrameLimit {
			return errH2Frame
		}
		n := min(size+9-len(d.pending), len(b))
		d.pending = append(d.pending, b[:n]...)
		b = b[n:]
		if len(d.pending) < size+9 {
			return nil
		}
		if err := d.msg.observe(d.pending[3], d.pending[4], binary.BigEndian.Uint32(d.pending[5:9]), d.pending[9:]); err != nil {
			return err
		}
		d.pending = d.pending[:0]
	}
	return nil
}

type h2Frame struct {
	Type     string `json:"type"`
	StreamID uint32 `json:"streamID"`
	Flags    byte   `json:"flags"`
	Length   int    `json:"length"`
}

type h2Message struct {
	id                uint32
	frames            []h2Frame
	size, headerBytes int
	data              []byte
	continuation, end bool
}

// Observe only the fixture's POST/echo subset: a single header block and
// unpadded DATA without trailers. net/http interprets control frames, validates
// the compressed header block and owns the HPACK table across exchanges.
func (m *h2Message) observe(kind, flags byte, id uint32, payload []byte) error {
	const (
		data         = 0
		headers      = 1
		continuation = 9
		endStream    = 1
		endHeaders   = 4
	)
	if (kind == continuation) != m.continuation {
		return errH2Frame
	}
	if kind != headers && kind != data && kind != continuation {
		return nil
	}
	if m.end || len(m.frames) >= 64 || id&1 == 0 || id > 0x7fffffff || m.id != 0 && m.id != id {
		return errH2Frame
	}
	var label string
	switch kind {
	case headers, continuation:
		if flags&^endHeaders != 0 || kind == headers && m.id != 0 || len(payload) > maxHTTPHeader-m.headerBytes {
			return errH2Frame
		}
		label = "HEADERS"
		if kind == continuation {
			label = "CONTINUATION"
		}
		m.id = id
		m.headerBytes += len(payload)
		m.continuation = flags&endHeaders == 0
	case data:
		if flags&^endStream != 0 || m.headerBytes == 0 || len(payload) > maxJSONBody-len(m.data) {
			return errH2Frame
		}
		label = "DATA"
		m.end = flags&endStream != 0
		m.data = append(m.data, payload...)
	}
	m.frames = append(m.frames, h2Frame{label, id, flags, len(payload)})
	m.size += len(payload) + 9
	return nil
}
