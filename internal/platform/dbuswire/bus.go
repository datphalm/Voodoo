package dbuswire

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	busName = "org.freedesktop.DBus"
	busPath = "/org/freedesktop/DBus"
)

// A connection belongs to one UIA worker, which serializes snapshots.
type Bus struct {
	conn   net.Conn
	reader *bufio.Reader
	serial uint32
}

func (b *Bus) Close() error { return b.conn.Close() }

func unixAddress(s string) (string, error) {
	for entry := range strings.SplitSeq(s, ";") {
		args, ok := strings.CutPrefix(entry, "unix:")
		if !ok {
			continue
		}
		var endpoint string
		for pair := range strings.SplitSeq(args, ",") {
			key, raw, ok := strings.Cut(pair, "=")
			if !ok || (key != "path" && key != "abstract") {
				continue
			}
			value, err := url.PathUnescape(raw)
			if err != nil || value == "" || strings.ContainsRune(value, 0) || endpoint != "" {
				return "", errWire
			}
			if key == "abstract" {
				endpoint = "@" + value
			} else if path.IsAbs(value) {
				endpoint = value
			} else {
				return "", errWire
			}
		}
		if endpoint != "" {
			return endpoint, nil
		}
	}
	return "", errors.New("D-Bus requires a local Unix socket address")
}

type dialUnixFunc func(ctx context.Context, path string) (net.Conn, error)

func dialUnix(ctx context.Context, path string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", path)
}

func Dial(ctx context.Context, session, accessibility string, uid int) (*Bus, error) {
	return dial(ctx, session, accessibility, uid, dialUnix)
}

func dial(ctx context.Context, session, accessibility string, uid int, open dialUnixFunc) (*Bus, error) {
	if accessibility == "" {
		if session == "" {
			dir := os.Getenv("XDG_RUNTIME_DIR")
			if !path.IsAbs(dir) {
				dir = fmt.Sprintf("/run/user/%d", uid)
			}
			// A path can itself contain D-Bus address delimiters.
			session = "unix:path=" + url.PathEscape(path.Join(dir, "bus"))
		}
		b, err := connect(ctx, session, uid, open)
		if err != nil {
			return nil, fmt.Errorf("session bus: %w", err)
		}
		m, err := b.call(ctx, "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Bus", "GetAddress")
		b.Close()
		if err != nil {
			return nil, fmt.Errorf("AT-SPI address: %w", err)
		}
		if accessibility, err = m.stringValue("s"); err != nil {
			return nil, err
		}
	}
	return connect(ctx, accessibility, uid, open)
}

func connect(ctx context.Context, address string, uid int, open dialUnixFunc) (*Bus, error) {
	path, err := unixAddress(address)
	if err != nil {
		return nil, err
	}
	c, err := open(ctx, path)
	if err != nil {
		return nil, err
	}
	b := &Bus{conn: c, reader: bufio.NewReader(c)}
	if err := b.auth(ctx, uid); err != nil {
		c.Close()
		return nil, err
	}
	return b, nil
}

func (b *Bus) deadline(ctx context.Context) func() {
	until := time.Now().Add(3 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(until) {
		until = d
	}
	_ = b.conn.SetDeadline(until)
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = b.conn.SetDeadline(time.Now())
		close(done)
	})
	return func() {
		if !stop() {
			<-done
		}
	}
}

func (b *Bus) auth(ctx context.Context, uid int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	clear := b.deadline(ctx)
	defer clear()
	// EXTERNAL encodes the decimal Unix UID as hexadecimal ASCII bytes.
	if _, err := fmt.Fprintf(b.conn, "\x00AUTH EXTERNAL %x\r\n", strconv.Itoa(uid)); err != nil {
		return err
	}
	line, err := b.reader.ReadSlice('\n')
	if err != nil {
		return err
	}
	if len(line) != 37 || string(line[:3]) != "OK " || string(line[35:]) != "\r\n" {
		return errors.New("D-Bus EXTERNAL authentication failed")
	}
	var guid [16]byte
	if _, err := hex.Decode(guid[:], line[3:35]); err != nil {
		return errWire
	}
	if _, err := io.WriteString(b.conn, "BEGIN\r\n"); err != nil {
		return err
	}
	m, err := b.call(ctx, busName, busPath, busName, "Hello")
	if err != nil {
		return err
	}
	id, err := m.stringValue("s")
	if err != nil || !strings.HasPrefix(id, ":") {
		return errWire
	}
	return nil
}

type remoteError string

func (e remoteError) Error() string { return "D-Bus: " + string(e) }

func (b *Bus) call(ctx context.Context, to, path, iface, member string, args ...string) (Message, error) {
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	b.serial++
	if b.serial == 0 {
		b.serial++
	}
	m, err := NewCall(b.serial, to, path, iface, member, args...)
	if err != nil {
		return Message{}, err
	}
	data, err := m.MarshalBinary()
	if err != nil {
		return Message{}, err
	}
	defer b.deadline(ctx)()
	if _, err := b.conn.Write(data); err != nil {
		return Message{}, err
	}
	for range 128 {
		reply, err := Read(b.reader)
		if ctx.Err() != nil {
			return Message{}, ctx.Err()
		}
		if err != nil {
			return Message{}, err
		}
		if reply.header(5).number != m.Serial {
			continue
		}
		sender := reply.header(7).text
		// The bus itself can report a vanished destination. A different
		// application cannot report errors for a unique destination.
		known := to == busName || strings.HasPrefix(to, ":")
		busError := reply.Type == failure && sender == busName
		if sender == "" || known && sender != to && !busError {
			return Message{}, errWire
		}
		if reply.Type == failure {
			return Message{}, remoteError(reply.header(4).text)
		}
		if reply.Type != returned {
			return Message{}, errWire
		}
		return reply, nil
	}
	return Message{}, errors.New("D-Bus reply limit exceeded")
}

func (m Message) stringValue(signature string) (string, error) {
	if m.header(8).text != signature {
		return "", errWire
	}
	r := reader{data: m.Body, order: m.order()}
	if signature == "v" {
		if s, ok := r.text('g'); !ok || s != "s" {
			return "", errWire
		}
	}
	s, ok := r.text('s')
	if !ok || r.pos != len(r.data) {
		return "", errWire
	}
	return s, nil
}
