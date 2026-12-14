package dbuswire

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"voodoo/internal/graph"
)

func response(serial uint32, sender, sig string, body []byte) Message {
	return Message{Type: returned, Serial: serial + 100, Body: body, fields: []field{
		{code: 5, kind: 'u', number: serial}, {code: 7, kind: 's', text: sender}, {code: 8, kind: 'g', text: sig},
	}}
}

func refs(objects ...object) []byte {
	b := make([]byte, 8)
	for _, o := range objects {
		b = appendText(pad(b, 8), binary.LittleEndian, o.bus)
		b = appendText(pad(b, 4), binary.LittleEndian, o.path)
	}
	binary.LittleEndian.PutUint32(b, uint32(len(b)-8))
	return b
}

func TestReferenceArrays(t *testing.T) {
	root := object{":1.5", rootPath}
	children := []object{root, {"", "/org/a11y/atspi/accessible/2"}, {"", "/org/a11y/atspi/null"}}
	m := response(2, "test", "a(so)", refs(children...))
	want := slices.Clone(children[:2])
	want[1].bus = root.bus
	if got, err := m.children(root.bus, 20); err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	if got, err := m.children(root.bus, 1); err != nil || !slices.Equal(got, want[:1]) {
		t.Fatal(got, err)
	}
	if _, err := (Message{}).children("", 10); err == nil {
		t.Fatal("wrong signature")
	}
	for _, bad := range [][]byte{nil, refs(root)[:5], refs(root)[:12], refs(object{"not-a-unique-name", "/"}), refs(object{"", "/bad!"}), refs(object{strings.Repeat("x", 256), "/"})} {
		m.Body = bad
		if _, err := m.children(":1.2", 10); err == nil {
			t.Fatal("accepted bad reference", bad)
		}
	}
	m.Body = refs(root, root)
	m.Body[8] = 250
	if _, err := m.children("", 10); err == nil {
		t.Fatal("invalid struct")
	}
}

func TestBusAddressAndCancel(t *testing.T) {
	for raw, want := range map[string]string{
		"unix:path=/run/user/1000/bus,guid=test":                "/run/user/1000/bus",
		"tcp:host=127.0.0.1;unix:guid=x,abstract=/tmp/dbus-abc": "@/tmp/dbus-abc",
		"unix:path=/dir%20name/%2c":                             "/dir name/,",
	} {
		if got, err := unixAddress(raw); err != nil || got != want {
			t.Fatal(raw, got, err)
		}
	}
	for _, bad := range []string{"unix:path=%", "unix:path=/tmp/%00", "unix:path=relative", "tcp:host=remote", "unix:abstract="} {
		if _, err := Dial(t.Context(), bad, "", 1000); err == nil {
			t.Fatal("dialed", bad)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Dial(ctx, "", "unix:path=/nonexistent", 1000); err == nil {
		t.Fatal("dialed after cancellation")
	}
	if _, err := Dial(ctx, "", "", 1000); err == nil {
		t.Fatal("session after cancellation")
	}
	left, right := net.Pipe()
	defer right.Close()
	b := &Bus{conn: left, reader: bufio.NewReader(left), serial: ^uint32(0)}
	defer b.Close()
	if err := b.auth(ctx, 1000); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := b.Tree(ctx, "uia", 1, 1, 2); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := b.Tree(t.Context(), "uia", 1, 33, 2); err == nil {
		t.Fatal("invalid depth")
	}
	if _, err := b.call(t.Context(), busName, "invalid", busName, "Hello"); err == nil {
		t.Fatal("invalid call")
	}
	ctx, cancel = context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := Read(right); cancel(); done <- err }()
	if _, err := b.call(ctx, busName, busPath, busName, "Hello"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSessionBusRuntimeDirectory(t *testing.T) {
	for _, tc := range []struct{ dir, session, explicit, want string }{
		{"/run/user/501", "", "", "/run/user/501/bus"},
		{"/runtime with spaces/percent%,semi;colon", "", "", "/runtime with spaces/percent%,semi;colon/bus"},
		{"relative", "", "", "/run/user/42/bus"},
		{"", "", "", "/run/user/42/bus"},
		{"/runtime", "unix:path=/explicit/session", "", "/explicit/session"},
		{"/runtime", "unix:path=/explicit/session", "unix:abstract=atspi", "@atspi"},
	} {
		t.Setenv("XDG_RUNTIME_DIR", tc.dir)
		var got string
		_, err := dial(t.Context(), tc.session, tc.explicit, 42, func(_ context.Context, path string) (net.Conn, error) {
			got = path
			return nil, io.EOF
		})
		if !errors.Is(err, io.EOF) || got != tc.want {
			t.Errorf("dir %q: dialed %q, want %q (%v)", tc.dir, got, tc.want, err)
		}
	}
}

func TestBusAddressRequiresSingleEndpoint(t *testing.T) {
	for _, bad := range []string{"unix:path=/tmp/a,abstract=b", "unix:abstract=x,path=/tmp/b", "unix:path=/a,path=/b", "unix:abstract=x,abstract=y"} {
		if _, err := unixAddress(bad); err == nil {
			t.Errorf("accepted ambiguous address %q", bad)
		}
	}
}

func TestAuthRejectsBadServer(t *testing.T) {
	for _, answer := range []string{"REJECTED EXTERNAL\r\n", "OK zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz\r\n", ""} {
		left, right := net.Pipe()
		b := &Bus{conn: left, reader: bufio.NewReader(left)}
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer right.Close()
			_, _ = bufio.NewReader(right).ReadString('\n')
			_, _ = io.WriteString(right, answer)
		}()
		if err := b.auth(t.Context(), 1000); err == nil {
			t.Fatal("accepted", answer)
		}
		b.Close()
		<-done
	}
}

func respond(c net.Conn, m Message) error {
	data, err := m.MarshalBinary()
	if err != nil {
		return err
	}
	_, err = c.Write(data)
	return err
}

func serveTree(c net.Conn, address string) error {
	defer c.Close()
	rd := bufio.NewReader(c)
	if s, err := rd.ReadString('\n'); err != nil || s != "\x00AUTH EXTERNAL 31303030\r\n" {
		return fmt.Errorf("auth %q: %w", s, err)
	}
	if _, err := io.WriteString(c, "OK 0123456789abcdef0123456789abcdef\r\n"); err != nil {
		return err
	}
	if s, err := rd.ReadString('\n'); err != nil || s != "BEGIN\r\n" {
		return fmt.Errorf("begin %q: %w", s, err)
	}
	for {
		msg, err := Read(rd)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		to, path, member := msg.header(6).text, msg.header(1).text, msg.header(3).text
		if to == ":1.99" {
			return errors.New("target PID scope escaped")
		}
		body := func(s string) []byte { return appendText(nil, binary.LittleEndian, s) }
		var data []byte
		sig := "s"
		switch member {
		case "Hello":
			if msg.Serial != 1 || to != busName || path != busPath {
				return errWire
			}
			unrelated := response(17, busName, "s", body("unrelated"))
			if err := respond(c, unrelated); err != nil {
				return err
			}
			data = body(":1.1")
		case "GetAddress":
			data = body(address)
		case "GetChildren":
			sig = "a(so)"
			switch {
			case to == registry:
				data = refs(object{":1.99", rootPath}, object{":1.42", rootPath})
			case path == rootPath:
				data = refs(object{"", "/save"}, object{"", "/secret"}, object{"", "/editor"}, object{"", "/disappeared"}, object{"", rootPath})
			default:
				data = refs()
			}
		case "GetConnectionUnixProcessID":
			sig = "u"
			pid := uint32(42)
			who, err := msg.stringValue("s")
			if err != nil {
				return err
			}
			if who == ":1.99" {
				pid = 99
			}
			data = binary.LittleEndian.AppendUint32(nil, pid)
		case "GetRoleName":
			roles := map[string]string{rootPath: "frame", "/save": "push button", "/secret": "password text", "/editor": "entry"}
			if path == "/disappeared" {
				m := response(msg.Serial, to, "s", body("gone"))
				m.Type = failure
				m.fields = append(m.fields, field{code: 4, kind: 's', text: "org.freedesktop.DBus.Error.UnknownObject"})
				if err := respond(c, m); err != nil {
					return err
				}
				continue
			}
			data = body(roles[path])
		case "Get":
			if path == "/secret" {
				return errors.New("read protected name")
			}
			if !bytes.Equal(msg.Body, appendText(pad(body(accessible), 4), binary.LittleEndian, "Name")) {
				return errWire
			}
			sig = "v"
			names := map[string]string{rootPath: "Document", "/save": "Save", "/editor": strings.Repeat("界", 700)}
			data = append([]byte{1, 's', 0, 0}, body(names[path])...)
		default:
			return fmt.Errorf("unexpected member %s", member)
		}
		if err := respond(c, response(msg.Serial, to, sig, data)); err != nil {
			return err
		}
	}
}

func TestWireToAccessibleTree(t *testing.T) {
	const (
		sessionPath = "/voodoo/session"
		a11yPath    = "/voodoo/a11y"
		sessionAddr = "unix:path=" + sessionPath
		a11yAddr    = "unix:path=" + a11yPath
	)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 2)
	var dialed []string
	open := func(_ context.Context, path string) (net.Conn, error) {
		dialed = append(dialed, path)
		client, server := net.Pipe()
		go func() {
			done <- serveTree(server, a11yAddr)
		}()
		return client, nil
	}
	bus, err := dial(ctx, sessionAddr, "", 1000, open)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		bus.Close()
		for range len(dialed) {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}()
	if !slices.Equal(dialed, []string{sessionPath, a11yPath}) {
		t.Fatalf("unexpected dial sequence: %v", dialed)
	}
	nodes, err := bus.Tree(ctx, "uia", 42, 5, 32)
	if err != nil || len(nodes) != 4 {
		t.Fatalf("tree: %+v %v", nodes, err)
	}
	if n := nodes[0]; n.Parent != "" || n.Role != "window" || n.Name != "Document" || n.Kind != graph.UIA || n.Provider != "uia" || string(n.Attributes["pid"]) != "42" {
		t.Fatal(n)
	}
	if n := nodes[1]; n.Parent != nodes[0].ID || n.Role != "button" || n.Name != "Save" || string(n.Cells[0].Value) != "\"Save\"" {
		t.Fatal(n)
	}
	if n := nodes[2]; n.Name != "" || string(n.Attributes["protected"]) != "true" {
		t.Fatal(n)
	}
	if n := nodes[3]; n.Role != "edit" || len(n.Name) != 2046 || !utf8.ValidString(n.Name) {
		t.Fatal(n)
	}
	if nodes, err := bus.Tree(ctx, "uia", 42, 0, 8); err != nil || len(nodes) != 1 {
		t.Fatal(nodes, err)
	}
	if nodes, err := bus.Tree(ctx, "uia", 42, 2, 2); err != nil || len(nodes) != 2 {
		t.Fatal(nodes, err)
	}
	if _, err := bus.Tree(ctx, "uia", 88, 2, 8); err == nil {
		t.Fatal("missing PID accepted")
	}
}

func TestErrorReplySource(t *testing.T) {
	for _, sender := range []string{":1.2", ":1.3", busName, ""} {
		left, right := net.Pipe()
		bus := &Bus{conn: left, reader: bufio.NewReader(left)}
		done := make(chan error, 1)
		go func() {
			defer right.Close()
			if _, err := Read(right); err != nil {
				done <- err
				return
			}
			reply := response(1, sender, "", nil)
			reply.Type = failure
			reply.fields = append(reply.fields, field{code: 4, kind: 's', text: "org.freedesktop.DBus.Error.UnknownObject"})
			done <- respond(right, reply)
		}()
		_, err := bus.call(t.Context(), ":1.2", rootPath, accessible, "GetChildren")
		bus.Close()
		if sendErr := <-done; sendErr != nil {
			t.Fatal(sendErr)
		}
		var remote remoteError
		if sender == ":1.2" || sender == busName {
			if !errors.As(err, &remote) {
				t.Errorf("rejected valid error from %q: %v", sender, err)
			}
		} else if !errors.Is(err, errWire) {
			t.Errorf("untrusted error from %q: %v", sender, err)
		}
	}
}

func TestUnexpectedReplies(t *testing.T) {
	for _, test := range []struct {
		name  string
		reply Message
		query func(context.Context, *Bus) error
	}{
		{"spoofed PID", response(1, ":1.0", "u", binary.LittleEndian.AppendUint32(nil, 42)), func(ctx context.Context, b *Bus) error { _, err := b.processID(ctx, ":1.5"); return err }},
		{"wrong PID type", response(1, busName, "s", appendText(nil, binary.LittleEndian, "42")), func(ctx context.Context, b *Bus) error { _, err := b.processID(ctx, ":1.5"); return err }},
		{"role too long", response(1, ":1.5", "s", appendText(nil, binary.LittleEndian, strings.Repeat("a", 257))), func(ctx context.Context, b *Bus) error {
			_, err := b.describe(ctx, object{":1.5", rootPath}, "uia", "", 42)
			return err
		}},
		{"malformed root", response(1, registry, "a(so)", []byte{1, 0, 0, 0}), func(ctx context.Context, b *Bus) error { _, err := b.Tree(ctx, "uia", 42, 1, 16); return err }},
		{"invalid reply serial", response(2, busName, "u", []byte{1, 2, 3, 4}), func(ctx context.Context, b *Bus) error { _, err := b.processID(ctx, ":1.5"); return err }},
	} {
		t.Run(test.name, func(t *testing.T) {
			left, right := net.Pipe()
			bus := &Bus{conn: left, reader: bufio.NewReader(left)}
			defer bus.Close()
			done := make(chan error, 1)
			go func() {
				defer right.Close()
				if _, err := Read(right); err != nil {
					done <- err
					return
				}
				done <- respond(right, test.reply)
			}()
			if err := test.query(t.Context(), bus); err == nil {
				t.Fatal("accepted unexpected response")
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
