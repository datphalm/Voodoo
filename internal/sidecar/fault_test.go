package sidecar_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/session"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

func faultControlHost(t *testing.T) *sidecar.Server {
	t.Helper()
	profile := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, profile)
	}
	sc, err := sidecar.StartServer(sidecar.Config{DataDir: target.DataDir(), Control: session.New})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sc.Close(); err != nil {
			t.Errorf("closing sidecar after request completion: %v", err)
		}
	})
	return sc
}

const faultControlList = `{"Op":"vdp.list","Args":{"target":"local"}}`

func rejectFaultBody(t *testing.T, ctx context.Context, info sidecar.Info, input string, status int) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, info.URL+"/api/control", strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+info.ControlToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var rejected struct{ Error string }
	if err := json.NewDecoder(res.Body).Decode(&rejected); err != nil || res.StatusCode != status || rejected.Error == "" {
		t.Fatalf("expected HTTP %d rejection, received %d: %v", status, res.StatusCode, err)
	}
	if _, err := io.Copy(io.Discard, res.Body); err != nil {
		t.Fatal(err)
	}
}

func TestFaultControlDisconnect(t *testing.T) {
	sc := faultControlHost(t)
	info := sc.Info()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const body = faultControlList
	healthy := func() {
		t.Helper()
		data, err := sidecar.Call(ctx, &info, "vdp.list", session.Request{Target: "local"})
		if err != nil || strings.TrimSpace(string(data)) != "[]" {
			t.Fatalf("control did not recover with an empty provider list: %q %v", data, err)
		}
	}
	healthy()
	for _, tc := range []struct {
		name, input string
		status      int
	}{
		{"truncated", body[:len(body)-1], http.StatusBadRequest},
		{"trailing", body + " {}", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rejectFaultBody(t, ctx, info, tc.input, tc.status)
		})
		healthy()
	}
	// 100 Continue proves authentication and entry into the request-body
	// reader. A complete JSON value alone does not finish the HTTP frame.
	for range 4 {
		func() {
			conn, err := new(net.Dialer).DialContext(ctx, "tcp4", info.Addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			deadline, _ := ctx.Deadline()
			if err := conn.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			_, err = fmt.Fprintf(conn, "POST /api/control HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nExpect: 100-continue\r\nContent-Length: %d\r\n\r\n", info.Addr, info.ControlToken, len(body)+1)
			if err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(conn)
			reply, err := http.ReadResponse(reader, nil)
			if err != nil {
				t.Fatal(err)
			}
			reply.Body.Close()
			if reply.StatusCode != http.StatusContinue {
				t.Fatalf("before body: HTTP %d", reply.StatusCode)
			}
			if _, err = io.WriteString(conn, body); err != nil {
				t.Fatal(err)
			}
			if err = conn.(*net.TCPConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			reply, err = http.ReadResponse(reader, nil)
			if err != nil {
				t.Fatal(err)
			}
			reply.Body.Close()
			if reply.StatusCode != http.StatusBadRequest {
				t.Fatalf("short transfer: HTTP %d", reply.StatusCode)
			}
		}()
		healthy()
	}
	waitPeers := func(want int) {
		t.Helper()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			s := sc.Status()
			if s.Rooms == want && s.RoomPeers == want && s.BusPeers == want && s.BusTopics == want {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("want %d peers on both sockets, got %+v", want, s)
			case <-tick.C:
			}
		}
	}
	for range 8 {
		func() {
			dial := func(route string) *websocket.Conn {
				t.Helper()
				header := make(http.Header)
				header.Set("X-Voodoo-Token", info.Token)
				conn, _, err := websocket.Dial(ctx, info.WSURL+route, &websocket.DialOptions{HTTPHeader: header})
				if err != nil {
					t.Fatal(err)
				}
				return conn
			}
			bus := dial("/ws/bus")
			defer bus.CloseNow()
			room := dial("/ws/room/fault?peer=owned")
			defer room.CloseNow()
			_, data, err := room.Read(ctx)
			var welcome struct {
				Type string
				Self struct{ ID string }
			}
			if err != nil || json.Unmarshal(data, &welcome) != nil || welcome.Type != "welcome" || welcome.Self.ID != "owned" {
				t.Fatalf("room enrollment: %s %v", data, err)
			}
			if err := bus.Write(ctx, websocket.MessageText, []byte("{\"type\":\"subscribe\",\"topic\":\"test\"}")); err != nil {
				t.Fatal(err)
			}
			waitPeers(1)
			if sc.Publish("test", "local", json.RawMessage("42")) != 1 {
				t.Fatal("bus publication not delivered")
			}
			_, data, err = bus.Read(ctx)
			var event struct {
				Topic string
				Data  int
			}
			if err != nil || json.Unmarshal(data, &event) != nil || event.Topic != "test" || event.Data != 42 {
				t.Fatalf("bad event: %s %v", data, err)
			}
			// CloseNow deliberately omits the WebSocket close handshake.
		}()
		waitPeers(0)
	}
	healthy()
}
