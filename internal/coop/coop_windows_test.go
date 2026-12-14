package coop

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/graph"
	"voodoo/internal/relay"
	"voodoo/internal/testdata/winfixture"
)

func TestEditorRelay(t *testing.T) {
	host, editor, writer := winfixture.Editor(t)
	setText := func(v string) {
		t.Helper()
		p, _ := syscall.UTF16PtrFromString(v)
		if ok, _, err := user.NewProc("SetWindowTextW").Call(editor, uintptr(unsafe.Pointer(p))); ok == 0 {
			t.Fatal(err)
		}
	}
	// This covers three UIA sessions plus edit, conflict and rollback round
	// trips. Allow cold Windows COM initialization under concurrent race suites.
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	token := rand.Text() + rand.Text()
	room, err := relay.Listen(relay.Config{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	cfg := Config{Writer: writer, HWND: host, URL: room.URL(), Token: token, Code: relay.NewCode(), Name: "Noa"}
	bad := cfg
	bad.Code = "?"
	if s, err := Start(ctx, bad); err == nil {
		s.Close()
		t.Fatal("invalid room")
	}
	other := cfg
	other.HWND = editor
	if s, err := Start(ctx, other); err == nil {
		s.Close()
		t.Fatal("cross-window editor selected")
	}
	s, err := Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	status := s.Status()
	if !status.Connected || status.PeerID == "" || status.HWND == 0 {
		t.Fatal(status)
	}
	guest, err := relay.Join(ctx, cfg.URL, cfg.Code, relay.RoomToken(token, cfg.Code))
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	receive := func(event string) json.RawMessage {
		t.Helper()
		for {
			msg, err := guest.Read(ctx)
			if err != nil {
				t.Fatalf("read %s: %v", event, err)
			}
			if msg.From == status.PeerID && msg.Event == event {
				return msg.Data
			}
		}
	}
	send := func(event string, v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		if err := guest.Send(ctx, event, b); err != nil {
			t.Fatal(err)
		}
	}
	same := func(want string) {
		t.Helper()
		_, got, err := s.read(ctx)
		if err != nil || got != want {
			t.Fatalf("got %q want %q (%v)", got, want, err)
		}
	}
	var initial struct{ Hash, Text string }
	if json.Unmarshal(receive("note.state"), &initial) != nil || initial.Hash != digest("A note Ω") || initial.Text != "A note Ω" {
		t.Fatal(initial)
	}
	send("note.cursor", pointer{"Mira", .23, .55, true})
	send("note.cursor", pointer{"Mira", .88, .47, true})
	send("note.state", map[string]string{"hash": initial.Hash})
	send("note.edit", map[string]string{"base": initial.Hash})
	send("note.edit", map[string]any{"base": initial.Hash, "text": nil})
	send("note.edit", map[string]string{"base": initial.Hash, "text": "X\x00Y"})
	send("note.edit", map[string]string{"base": initial.Hash, "text": strings.Repeat("é", 4097)})
	send("note.edit", map[string]string{"base": digest("stale"), "text": "no"})
	receive("note.conflict")
	if !s.Status().Conflict || s.Status().Peers != 1 {
		t.Fatal(s.Status())
	}
	same(initial.Text)
	base := initial.Hash
	for _, v := range []string{"Shared with Mira", "Shared with Mira", "Tandem ✦"} {
		send("note.edit", edit{base, &v})
		ack := receive("note.ack")
		if !strings.Contains(string(ack), digest(v)) {
			t.Fatal(string(ack))
		}
		base = digest(v)
		same(v)
	}
	if s.Status().Conflict || s.Status().Edits != 2 {
		t.Fatal(s.Status())
	}
	setText("local change")
	var out edit
	if err := json.Unmarshal(receive("note.edit"), &out); err != nil || out.Text == nil || *out.Text != "local change" || out.Base != base {
		t.Fatal(out, err)
	}
	guest.Close()
	for end := time.Now().Add(2 * time.Second); s.Status().Peers != 0 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if s.Status().Peers != 0 {
		t.Fatal("guest survived leave")
	}
	if err := s.Close(); err == nil {
		t.Fatal("external edit silently overwritten")
	}
	same("local change")
	setText("Tandem ✦")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	same(initial.Text)
	if s.Status().Connected {
		t.Fatal("session still open")
	}
	if ok, _, _ := user.NewProc("IsWindow").Call(status.HWND); ok != 0 {
		t.Fatal("overlay survived close")
	}
	if _, _, visible := caret(0); visible {
		t.Fatal("unscoped caret")
	}
	t.Logf("authorized edit + loopback room: %+v. Refused concurrent edit and restored both owned changes on retry.", s.Status())
}

func TestSelectDocumentAndLimits(t *testing.T) {
	mk := func(id, role string) graph.Node {
		return graph.Node{ID: graph.NodeID(id), Role: role, Parent: "root", Cells: []graph.StateCell{{Name: "value", Value: []byte(`"note"`), Writable: true}}}
	}
	root := graph.Node{ID: "root", Attributes: graph.AttributeMap{"hwnd": []byte("11")}}
	edit := mk("id1", "edit")
	doc := mk("id2", "document")
	protected := mk("id3", "document")
	protected.Attributes = graph.AttributeMap{"protected": []byte("true")}
	if ref, v, err := document([]graph.Node{root, edit, doc, protected}, 11); err != nil || ref.Node != doc.ID || v != "note" {
		t.Fatal(ref, v, err)
	}
	if _, _, err := document([]graph.Node{root, doc, mk("id4", "document")}, 11); err == nil {
		t.Fatal("ambiguous document")
	}
	if _, _, err := document([]graph.Node{root, edit}, 22); err == nil {
		t.Fatal("wrong target")
	}
	for _, bad := range []string{"", " ", "a\u202eb", "\n", strings.Repeat("a", 25)} {
		if validName(bad) {
			t.Fatal("unsafe name")
		}
	}
	if validText(strings.Repeat("a", 8193)) || validText("nul\x00") {
		t.Fatal("invalid document")
	}
	if s, err := Start(t.Context(), Config{}); err == nil {
		s.Close()
		t.Fatal("unscoped start")
	}
	s := Session{}
	for i := range 8 {
		if s.peer(fmt.Sprint(i), false) == nil {
			t.Fatal(i)
		}
	}
	if s.peer("overflow", false) != nil {
		t.Fatal("cursor limit")
	}
	s.peer("1", true)
	if s.roster.Count != 7 {
		t.Fatal("roster gap")
	}
	for _, f := range []relay.Frame{{Type: "welcome"}, {Type: "msg", Event: "note.cursor", Data: []byte(`{"name":"a","x":5}`)}, {Type: "msg", Event: "note.edit", Data: []byte(`{}`)}, {Type: "msg", Event: "invalid"}} {
		if err := s.receive(t.Context(), f); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRoomStopsOnLossOfAuthorizedDocument(t *testing.T) {
	host, _, writer := winfixture.Editor(t)
	room, err := relay.Listen(relay.Config{Token: rand.Text() + rand.Text()})
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cfg := Config{Writer: writer, HWND: host, Name: "Guest", URL: room.URL(), Code: relay.NewCode(), Token: rand.Text() + rand.Text()}
	if _, err := Start(ctx, cfg); err == nil {
		t.Fatal("cancelled session")
	}
	if _, err := Start(t.Context(), cfg); err == nil {
		t.Fatal("joined with a foreign token")
	}
	if err := room.Close(); err != nil {
		t.Fatal(err)
	}
	room, err = relay.Listen(relay.Config{Token: cfg.Token})
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	cfg.URL = room.URL()
	s, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-time.After(4 * time.Second):
		t.Fatal("stale editor retained")
	}
	st := s.Status()
	if st.Connected || st.Failure == "" || st.Edits != 0 {
		t.Fatal(st)
	}
	if ok, _, _ := user.NewProc("IsWindow").Call(st.HWND); ok != 0 {
		t.Fatal("orphaned overlay")
	}
}
