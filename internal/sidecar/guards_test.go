package sidecar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"voodoo/internal/target"
)

func request(t *testing.T, info Info, method, path, body string, want int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, info.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Voodoo-Token", info.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s: HTTP %d, want %d, %s %v", method, path, resp.StatusCode, want, raw, err)
	}
	return raw
}

func TestSlotRetentionAndRecovery(t *testing.T) {
	s := startTestServer(t)
	info := s.Info()
	call := func(method, slot, body string, status int) []byte {
		t.Helper()
		return request(t, info, method, "/api/state/"+slot, body, status)
	}
	for _, tc := range []struct {
		method, slot, body string
		status             int
	}{
		{"GET", "new", "", 200}, {"GET", "bad!", "", 400}, {"GET", "app/bad!", "", 400}, {"PUT", "app/bad!", "{}", 400},
		{"DELETE", "app/bad!", "", 400}, {"POST", "app/bad!/branch", "{}", 400}, {"GET", "app/main", "", 404},
		{"PUT", "app/main", "{}", 400}, {"PUT", "app/main", `{"data":1} {}`, 400}, {"PUT", "app/main", `{"data":1,"meta":"` + strings.Repeat("x", maxMetaBytes) + `"}`, 413},
		{"DELETE", "app/main", "", 404}, {"POST", "app/main/branch", "{", 400},
		{"POST", "app/main/branch", `{"name":"main"}`, 400}, {"POST", "app/main/branch", `{"name":"alt"}`, 404},
	} {
		call(tc.method, tc.slot, tc.body, tc.status)
	}
	var first RevisionMeta
	if err := json.Unmarshal(call("PUT", "app/main", `{"data":0}`, 200), &first); err != nil {
		t.Fatal(err)
	}
	call("GET", "app/main?rev="+first.SHA256[:16], "", 200)
	call("POST", "app/main/branch", `{"name":"alt","rev":"absent"}`, 404)
	call("POST", "app/main/branch", `{"name":"alt"}`, 201)
	call("POST", "app/main/branch", `{"name":"alt"}`, 409)
	call("POST", "app/main", `{"data":0}`, 200)
	call("GET", "app/main?rev="+first.SHA256[:16], "", 404)
	for i := 1; i <= maxRevsPerSlot; i++ {
		call("PUT", "app/main", fmt.Sprintf(`{"data":%d}`, i), 200)
	}
	call("GET", "app/main?rev="+first.Rev, "", 404)
	call("GET", "app/alt", "", 200)
	var history SlotIndex
	if err := json.Unmarshal(call("GET", "app/main?history=1", "", 200), &history); err != nil || len(history.Revisions) != maxRevsPerSlot || history.Revisions[0].Seq != 3 {
		t.Fatal("retention", err)
	}
	if findRevisionIndex(SlotIndex{}, "") != -1 || findRevisionIndex(SlotIndex{Revisions: history.Revisions}, "") != maxRevsPerSlot-1 {
		t.Fatal("head fallback")
	}

	path := s.states.indexPath("app", "alt")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, damaged := range [][]byte{[]byte("{"), bytes.Replace(raw, []byte(`"app":"app"`), []byte(`"app":"other"`), 1), bytes.Replace(raw, []byte(first.SHA256), bytes.Repeat([]byte("z"), 64), 1)} {
		if err := os.WriteFile(path, damaged, 0600); err != nil {
			t.Fatal(err)
		}
		call("GET", "app/alt", "", 500)
		call("PUT", "app/alt", `{"data":1}`, 500)
		call("POST", "app/alt/branch", `{"name":"backup"}`, 500)
	}
	call("DELETE", "app/main", "", 200)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	call("GET", "app/alt", "", 200)
	blob := filepath.Join(s.states.root, "app", blobDirName, first.SHA256+blobSuffix)
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	call("GET", "app/alt", "", 404)
	for i := 1; i < maxSlotsPerApp; i++ {
		if err := os.WriteFile(s.states.indexPath("app", fmt.Sprint(i)), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	call("PUT", "app/overflow", `{"data":true}`, 507)
	call("POST", "app/alt/branch", `{"name":"overflow"}`, 507)
	data, err := gzipData(make([]byte, maxStateBytes+1))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{nil, data[:len(data)/2], data} {
		if _, err := gunzipAndVerify(bad, ""); err == nil {
			t.Fatal("bad gzip")
		}
	}
}

func TestControlIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := Ensure(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s, err := StartServer(Config{DataDir: t.TempDir(), Control: func(*Server) Control {
		return Control{
			Run: func(_ context.Context, op string, args json.RawMessage) (any, error) {
				switch op {
				case "echo":
					return args, nil
				case "invalid":
					return make(chan int), nil
				}
				return nil, os.ErrPermission
			},
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	info := s.Info()
	if other, err := StartServer(Config{Port: info.Port}); err == nil {
		other.Close()
		t.Fatal("bound an occupied port")
	}
	request(t, info, "POST", "/api/stop", "", 401)
	request(t, info, "POST", "/api/control", "{}", 401)
	for _, name := range []string{"Origin", "Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest", "Sec-Fetch-User", "Authorization"} {
		req := httptest.NewRequest("POST", "/api/control", nil)
		req.Host = info.Addr
		req.Header.Set("Authorization", "Bearer "+info.ControlToken)
		if !s.authorizedControl(req) {
			t.Fatal("local control rejected")
		}
		req.Header.Add(name, "untrusted")
		if s.authorizedControl(req) {
			t.Fatal("accepted", name)
		}
	}
	if got, err := Call(t.Context(), &info, "echo", 42); err != nil || strings.TrimSpace(string(got)) != "42" {
		t.Fatal(string(got), err)
	}
	for _, op := range []string{"denied", "invalid"} {
		if _, err := Call(t.Context(), &info, op, nil); err == nil {
			t.Fatal(op)
		}
	}
	if _, err := Call(t.Context(), nil, "echo", nil); err == nil {
		t.Fatal("missing control")
	}
	if _, err := Call(t.Context(), &info, "echo", make(chan int)); err == nil {
		t.Fatal("unsupported payload")
	}
	if _, err := Call(ctx, &info, "echo", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := SandboxTime(t.Context(), &info, "31536001"); err == nil {
		t.Fatal("offset")
	}
	if _, err := SandboxTime(ctx, &info, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if raw, err := SandboxTime(t.Context(), &info, "-31536000"); err != nil || !bytes.Contains(raw, []byte(`"offset":-31536000`)) {
		t.Fatal(string(raw), err)
	}
	stale := info
	stale.Token = "wrong"
	for _, bad := range []Info{{}, stale, {URL: ":", Token: "x"}} {
		if _, err := probeStatus(t.Context(), bad); err == nil {
			t.Fatal("accepted stale probe")
		}
	}
}

func TestSocketShutdownAndQueueBounds(t *testing.T) {
	for _, ctrl := range []bool{false, true} {
		c := newWSClient(t.Context(), 1, 1)
		if ctrl {
			c.enqueueCtrl(nil)
			c.enqueueCtrl(nil)
		} else {
			c.enqueueData(nil)
			for range wsMaxDrops {
				c.enqueueData(nil)
			}
			if c.evicted.Load() {
				t.Fatal("early eviction")
			}
			c.enqueueData(nil)
		}
		if !c.evicted.Load() || c.ctx.Err() == nil {
			t.Fatal("overfull queue")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := startTestServer(t)
	info := s.Info()
	room := info.WSURL + "/ws/room/a?peer=one&token=" + info.Token
	a := dialTestWS(t, room)
	b := dialTestWS(t, room)
	readWSJSON(t, ctx, a)
	readWSJSON(t, ctx, a)
	welcome := readWSJSON(t, ctx, b)
	if welcome["self"].(map[string]any)["id"] == "one" {
		t.Fatal("duplicate peer id")
	}
	send := func(c *websocket.Conn, msg string) {
		t.Helper()
		if err := c.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	for _, msg := range []string{"{", `{"type":"meta","meta":"` + strings.Repeat("x", maxMetaBytes) + `"}`, `{"type":"ping","ts":17}`, `{"type":"meta","meta":{"ready":true}}`, `{"type":"msg"}`} {
		send(a, msg)
	}
	if readWSJSON(t, ctx, a)["ts"] != float64(17) || readWSJSON(t, ctx, b)["type"] != "peer_meta" || readWSJSON(t, ctx, b)["data"] != nil {
		t.Fatal("control sequence")
	}
	bus := dialTestWS(t, info.WSURL+"/ws/bus?token="+info.Token)
	for _, msg := range []string{"{", "{}", `{"type":"subscribe","topic":"*"}`, `{"type":"unsubscribe","topic":"*"}`, `{"type":"subscribe","topic":"x*"}`, `{"type":"publish","topic":"x"}`} {
		send(bus, msg)
	}
	if readWSJSON(t, ctx, bus)["topic"] != "x" || s.Publish("other", "app", nil) != 0 || s.Publish("", "app", nil) != 0 || s.Publish("x", "app", json.RawMessage("{")) != 0 {
		t.Fatal("bus subscriptions")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if st := s.Status(); st.Rooms+st.RoomPeers+st.BusPeers != 0 {
		t.Fatal(st)
	}
}

func TestRelayPayloadLimits(t *testing.T) {
	for _, k := range []string{"LOCALAPPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(k, t.TempDir())
	}
	s := startTestServer(t)
	info := s.Info()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			_, _ = w.Write(make([]byte, maxRelayRespBytes+1))
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			_, _ = io.Copy(w, r.Body)
		}
	}))
	defer up.Close()
	if err := target.SaveSession(target.Session{AppID: "app", KeeperAddr: "127.0.0.1:22222", Port: 22223, ExePath: "owned.exe"}); err != nil {
		t.Fatal(err)
	}
	if !activeLoopbackBlockPorts()[22222] || validateRelayIPPort(nil, 80, info.Port, nil) == nil {
		t.Fatal("keeper guard")
	}
	for _, tc := range []struct {
		args string
		code int
	}{
		{"{", 400}, {"{}", 400}, {`{"url":"https:"}`, 400}, {`{"url":"%s","method":"bad method"}`, 400},
		{`{"url":"%s","bodyBase64":"!"}`, 400}, {`{"url":"%s/big"}`, 502}, {`{"url":"%s/loop"}`, 502},
		{`{"url":"%s","method":"POST","bodyBase64":"/w==","timeoutMs":5000}`, 200},
		{`{"url":"%s","method":"POST","body":"hello","headers":{"X-Demo":"one"}}`, 200},
	} {
		raw := request(t, info, "POST", "/api/relay", strings.Replace(tc.args, "%s", up.URL, 1), tc.code)
		if tc.code == 200 && !bytes.Contains(raw, []byte("hello")) && !bytes.Contains(raw, []byte("/w==")) {
			t.Fatal(string(raw))
		}
	}
	request(t, info, "POST", "/api/bus", "{", 400)
	request(t, info, "POST", "/api/bus", "{}", 400)
	request(t, info, "POST", "/api/bus", `{"topic":"x"}`+strings.Repeat(" ", wsReadLimit), 413)
	request(t, info, "GET", "/ws/room/!", "", 400)
	request(t, info, "GET", "/ws/room/valid", "", 426)
	request(t, info, "GET", "/ws/bus", "", 426)
}
