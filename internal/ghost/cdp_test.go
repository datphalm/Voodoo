package ghost_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/cdp"
	"voodoo/internal/ghost"
)

func TestCDPDispatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	interrupted, interrupt := context.WithCancel(ctx)
	defer interrupt()
	type frame struct {
		ID                int64
		SessionID, Method string
		Params            struct {
			Type, Key, Code, Text, Button                    string
			X, Y, Buttons, ClickCount, WindowsVirtualKeyCode int
		}
	}
	messages := make(chan frame, 7)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var f frame
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Error(err)
				return
			}
			select {
			case messages <- f:
			case <-ctx.Done():
				return
			}
			if f.Params.Key == "Enter" && f.Params.Type == "keyDown" {
				interrupt()
				continue
			}
			if err := conn.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf(`{"id":%d,"result":{}}`, f.ID))); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	client, err := cdp.DialCDP(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var d ghost.Dispatcher = ghost.CDP{Session: "selected", Call: client.Call}
	if d.Click(ctx, -1, 10) == nil || d.Text(ctx, strings.Repeat("x", 4097)) == nil || d.Key(ctx, "unknown") == nil {
		t.Fatal("invalid input reached CDP")
	}
	if err = d.Click(ctx, 10, 20); err != nil {
		t.Fatal(err)
	}
	if err = d.Key(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err = d.Text(ctx, "A🌱"); err != nil {
		t.Fatal(err)
	}
	if err = d.Key(interrupted, "Enter"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled press", err)
	}
	for i, want := range []string{"mousePressed", "mouseReleased", "keyDown", "keyUp", "", "keyDown", "keyUp"} {
		select {
		case f := <-messages:
			p := f.Params
			if f.SessionID != "selected" || p.Type != want {
				t.Fatalf("event %d: %+v", i, f)
			}
			switch i {
			case 0, 1:
				if f.Method != "Input.dispatchMouseEvent" || p.X != 10 || p.Y != 20 || p.ClickCount != 1 || p.Button != "left" || p.Buttons != 1-i {
					t.Fatal(f)
				}
			case 2, 3:
				if f.Method != "Input.dispatchKeyEvent" || p.WindowsVirtualKeyCode != 65 || p.Key != "a" || p.Code != "KeyA" {
					t.Fatal(f)
				}
			case 4:
				if f.Method != "Input.insertText" || p.Text != "A🌱" {
					t.Fatal(f)
				}
			case 5, 6:
				if f.Method != "Input.dispatchKeyEvent" || p.Key != "Enter" {
					t.Fatal(f)
				}
			}
		case <-ctx.Done():
			t.Fatal("missing CDP event", want)
		}
	}
}
