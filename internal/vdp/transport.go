package vdp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	timeout          = 5 * time.Second
	maxSubscriptions = 64
	envSession       = "VOODOO_VDP_SESSION"
	envToken         = "VOODOO_VDP_TOKEN"
)

func NewSession() (Hello, error) {
	var b [48]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Hello{}, err
	}
	return Hello{Version: Version, Session: hex.EncodeToString(b[:16]), Token: hex.EncodeToString(b[16:])}, nil
}

func (h Hello) validate() error {
	if h.Version != Version || !utf8.ValidString(h.Session) || !utf8.ValidString(h.Token) || len(h.Session) == 0 || len(h.Session) > 128 || len(h.Token) < 16 || len(h.Token) > 512 ||
		strings.ContainsAny(h.Session+h.Token, "\x00\r\n") {
		return errors.New("vdp: invalid v1 session credentials")
	}
	return nil
}

func SessionFromEnv() (Hello, error) {
	h := Hello{Version: Version, Session: os.Getenv(envSession), Token: os.Getenv(envToken)}
	if err := h.validate(); err != nil {
		return Hello{}, err
	}
	return h, nil
}

type stream struct {
	r       io.ReadCloser
	w       io.WriteCloser
	once    sync.Once
	gate    chan struct{}
	closing bool
}

func newStream(r io.ReadCloser, w io.WriteCloser) *stream {
	return &stream{r: r, w: w, gate: make(chan struct{}, 1)}
}

func (s *stream) close() {
	s.once.Do(func() {
		s.r.Close()
		s.w.Close()
	})
}

// Established sessions may stay idle. A partial frame must finish promptly.
func (s *stream) read() (Frame, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(s.r, prefix[:1]); err != nil {
		return Frame{}, err
	}
	timer := time.AfterFunc(timeout, s.close)
	defer timer.Stop()
	if err := readRest(s.r, prefix[1:]); err != nil {
		return Frame{}, err
	}
	return readPayload(s.r, prefix)
}

func (s *stream) send(ctx context.Context, f Frame) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case s.gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.gate }()
	if err := ctx.Err(); err != nil {
		return err
	}
	// A late unsubscribe must not break the pipe while the reader is
	// waiting for the final rollback acknowledgement.
	if s.closing {
		return io.ErrClosedPipe
	}
	s.closing = f.Method == MethodClose && decode(f.Params, &struct{}{}) == nil
	stop := context.AfterFunc(ctx, s.close)
	err := WriteFrame(s.w, f)
	if !stop() {
		return ctx.Err()
	}
	if err != nil {
		s.close()
	}
	return err
}

func decode(data json.RawMessage, v any) error {
	return jsonv2.Unmarshal(data, v, jsonv2.RejectUnknownMembers(true))
}
