// Package replay records explicit loopback exchanges and replays them offline.
package replay

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"voodoo/internal/target"
)

const (
	maxBody      = 8 << 20
	maxTape      = 32 << 20
	maxFile      = 48 << 20
	maxExchanges = 1024
	maxFrames    = 4096
)

type Tape struct {
	Exchanges []Exchange `json:"exchanges"`
}

type Exchange struct {
	Method          string  `json:"method"`
	Path            string  `json:"path"`
	QueryHash       string  `json:"queryHash,omitempty"`
	BodyHash        string  `json:"bodyHash,omitempty"`
	Status          int     `json:"status,omitempty"`
	ContentType     string  `json:"contentType,omitempty"`
	ContentEncoding string  `json:"contentEncoding,omitempty"`
	Body            []byte  `json:"body,omitempty"`
	Frames          []Frame `json:"frames,omitempty"`
}

// Send is from the recording client's perspective. Its payload is retained
// only as a SHA-256 digest so replay can check the conversation in order.
type Frame struct {
	Send   bool   `json:"send,omitempty"`
	Opcode int    `json:"opcode"`
	Data   []byte `json:"data,omitempty"`
	Hash   string `json:"hash,omitempty"`
}

type Rule struct {
	Method      string  `json:"method"`
	Path        string  `json:"path"`
	Status      int     `json:"status,omitempty"`
	ContentType string  `json:"contentType,omitempty"`
	Body        []byte  `json:"body"`
	Frames      []Frame `json:"frames,omitempty"`
	LatencyMS   int     `json:"latencyMs,omitempty"`
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func validHash(s string) bool {
	if s == "" {
		return true
	}
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func checkRoute(method, path string) error {
	switch method {
	case "", http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead, http.MethodOptions, "WS":
	default:
		return errors.New("unsupported replay method")
	}
	if len(path) > 4096 || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "?#\\") {
		return errors.New("invalid replay path")
	}
	u, err := url.ParseRequestURI(path)
	if err != nil || u.EscapedPath() != path {
		return errors.New("expected an escaped path without query")
	}
	return nil
}

func (e Exchange) check() (int, error) {
	if err := checkRoute(e.Method, e.Path); err != nil {
		return 0, err
	}
	if !validHash(e.QueryHash) || !validHash(e.BodyHash) {
		return 0, errors.New("invalid replay digest")
	}
	if len(e.ContentType) > 512 || strings.IndexFunc(e.ContentType, func(r rune) bool { return r < 32 || r > 126 }) >= 0 {
		return 0, errors.New("invalid content type")
	}
	switch e.ContentEncoding {
	case "", "identity", "gzip", "deflate":
	default:
		return 0, errors.New("unsupported replay encoding")
	}
	if len(e.Body) > maxBody || len(e.Frames) > maxFrames {
		return 0, errors.New("exchange exceeds replay limits")
	}
	if e.Method == "WS" {
		if len(e.Frames) == 0 || len(e.Body) != 0 || e.Status != 0 && e.Status != 101 {
			return 0, errors.New("expected WebSocket frames")
		}
	} else if len(e.Frames) != 0 || e.Status != 0 && (e.Status < 200 || e.Status > 599) {
		return 0, errors.New("invalid HTTP exchange")
	}
	size := len(e.Body) + len(e.Path) + len(e.ContentType) + len(e.Frames)*128
	for _, f := range e.Frames {
		if f.Opcode != 1 && f.Opcode != 2 || len(f.Data) > maxBody || !validHash(f.Hash) || f.Hash != "" && (!f.Send || len(f.Data) > 0) || f.Opcode == 1 && !utf8.Valid(f.Data) {
			return 0, errors.New("invalid replay frame")
		}
		size += len(f.Data)
		if size > maxTape {
			return 0, errors.New("WebSocket tape exceeds limit")
		}
	}
	return size, nil
}

func (t Tape) check() error {
	if len(t.Exchanges) == 0 || len(t.Exchanges) > maxExchanges {
		return errors.New("expected 1–1024 replay exchanges")
	}
	total, frames := 0, 0
	for i, e := range t.Exchanges {
		n, err := e.check()
		if err != nil {
			return fmt.Errorf("exchange %d: %w", i, err)
		}
		total += n
		frames += len(e.Frames)
		if total > maxTape || frames > maxFrames {
			return errors.New("tape exceeds replay limits")
		}
	}
	return nil
}

func (t Tape) Save(path string) error {
	if err := t.check(); err != nil {
		return err
	}
	// Callers can also supply captured client frames directly, bypassing Record.
	t.Exchanges = slices.Clone(t.Exchanges)
	for i, e := range t.Exchanges {
		if len(e.Frames) == 0 {
			continue
		}
		frames := slices.Clone(e.Frames)
		for j, f := range frames {
			if f.Send && f.Hash == "" {
				frames[j].Hash = digest(f.Data)
				frames[j].Data = nil
			}
		}
		t.Exchanges[i].Frames = frames
	}
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if len(b) > maxFile {
		return errors.New("tape file exceeds limit")
	}
	return target.AtomicWriteFile(path, b, 0600)
}

func Load(path string) (Tape, error) {
	f, err := os.Open(path)
	if err != nil {
		return Tape{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Tape{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return Tape{}, errors.New("expected regular tape file up to 48 MiB")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return Tape{}, err
	}
	if len(b) > maxFile {
		return Tape{}, errors.New("tape file exceeds limit")
	}
	// Arrays of nulls or mistyped scalars grow []Exchange/[]Frame before
	// encoding/json reports a type error. Bound structural separators first.
	remaining := 10*maxExchanges + 5*maxFrames
	quoted := false
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '"':
			quoted = !quoted
		case '\\':
			if quoted {
				i++
			}
		case ',':
			if !quoted {
				remaining--
				if remaining < 0 {
					return Tape{}, errors.New("too many tape entries")
				}
			}
		}
	}
	var t Tape
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return Tape{}, err
	}
	if len(bytes.TrimSpace(b[dec.InputOffset():])) != 0 {
		return Tape{}, errors.New("trailing tape data")
	}
	if err := t.check(); err != nil {
		return Tape{}, err
	}
	return t, nil
}
