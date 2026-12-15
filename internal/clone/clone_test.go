package clone

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"voodoo/internal/sandbox"
	"voodoo/internal/target"
)

type stubCloneDriver struct {
	inspectRes *target.InspectResult
	evalRes    *target.EvalResult
}

func (s *stubCloneDriver) Name() string                               { return "stub" }
func (s *stubCloneDriver) Scan(context.Context) ([]target.App, error) { return nil, nil }
func (s *stubCloneDriver) Attach(context.Context, target.App, target.AttachOptions) (*target.AttachResult, error) {
	return nil, nil
}
func (s *stubCloneDriver) Inject(context.Context, target.App, target.InjectOptions) (*target.InjectResult, error) {
	return nil, nil
}
func (s *stubCloneDriver) Watch(context.Context, target.App, target.InjectOptions) error { return nil }
func (s *stubCloneDriver) Undo(context.Context, target.App, target.UndoOptions) (*target.UndoResult, error) {
	return nil, nil
}
func (s *stubCloneDriver) Inspect(context.Context, target.App, target.InspectOptions) (*target.InspectResult, error) {
	return s.inspectRes, nil
}
func (s *stubCloneDriver) Eval(context.Context, target.App, target.EvalOptions) (*target.EvalResult, error) {
	return s.evalRes, nil
}

func TestCloneSanitizationAndNoTokenLeak(t *testing.T) {
	tmpData := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, tmpData)
	}

	secretToken := "SUPERSECRET_256BIT_SIDECAR_TOKEN_DO_NOT_LEAK"
	voodooDir := target.DataDir()
	_ = os.MkdirAll(voodooDir, 0o755)
	_ = os.WriteFile(filepath.Join(voodooDir, "sidecar.json"), []byte(`{"pid":1,"addr":"127.0.0.1:17890","port":17890,"url":"http://127.0.0.1:17890","wsUrl":"ws://127.0.0.1:17890","token":"`+secretToken+`"}`), 0o600)

	probeBytes, _ := json.Marshal(cloneProbeData{
		Viewport:  [2]int{1280, 720},
		Palette:   Palette{BG: "rgb(18, 19, 22)", FG: "#ffffff", Accent: "#5865f2"},
		Regions:   []Region{{Tag: "main", Label: "main", W: 900, H: 720, WPct: 70.3, HPct: 100}},
		Resources: []string{"https://api.example.com/v1/feed?token=secret123&page=2"},
	})

	drv := &stubCloneDriver{
		inspectRes: &target.InspectResult{
			AppID: "demo",
			Port:  9222,
			Page:  target.CDPTarget{Title: "Demo", URL: "https://app.example.com/?auth=topsecret"},
			DOM: &target.DOMSummary{
				Matched: true,
				Root: &target.DOMNode{
					Tag:  "body",
					Text: "Proprietary User Message",
					Children: []*target.DOMNode{
						{Tag: "div", Attrs: map[string]string{"data-voodoo": "true"}},
						{Tag: "main", Attrs: map[string]string{"href": "https://app.example.com/?key=abc"}, Text: "Secret Body"},
					},
				},
			},
			Network: &target.NetSummary{
				Requests: []target.HTTPExchange{
					{Method: "POST", URL: "https://api.example.com/v1/sync?ticket=mysecretticket", Status: 200},
				},
				WebSockets: []string{"wss://gw.example.com/?token=wssecret"},
			},
			Runtime: &target.RuntimeSummary{
				Voodoo:  &target.VoodooState{Active: true},
				Bridges: []target.BridgeInfo{{Name: "DemoNative", Frozen: true, Keys: []string{"ping"}}},
			},
		},
		evalRes: &target.EvalResult{Type: "object", Value: probeBytes},
	}

	outDir := filepath.Join(t.TempDir(), "cloned")
	res, err := Run(context.Background(), drv, target.App{ID: "demo", Name: "Demo", Version: "1.0.0"}, Options{
		OutDir:   outDir,
		Duration: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("clone.Run failed: %v", err)
	}
	if res.Endpoints != 2 || res.Regions != 1 || res.WebSockets != 1 {
		t.Fatalf("unexpected counts: %#v", res)
	}

	for _, p := range []string{res.BlueprintPath, res.HTMLPath, res.JSPath} {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		txt := string(raw)
		if strings.Contains(txt, secretToken) {
			t.Fatalf("file %s leaked sidecar token!", p)
		}
		if strings.Contains(txt, "Proprietary User Message") || strings.Contains(txt, "Secret Body") {
			t.Fatalf("file %s leaked raw DOM text!", p)
		}
		for _, leaked := range []string{"secret123", "topsecret", "mysecretticket", "wssecret"} {
			if strings.Contains(txt, leaked) {
				t.Fatalf("file %s leaked unredacted URL param %q!", p, leaked)
			}
		}
	}

	jsBytes, _ := os.ReadFile(res.JSPath)
	lowerJS := strings.ToLower(string(jsBytes))
	for _, banned := range []string{"innerhtml", "outerhtml", "insertadjacenthtml"} {
		if strings.Contains(lowerJS, banned) {
			t.Fatalf("generated app.js contains banned %q", banned)
		}
	}

	var bp Blueprint
	bpRaw, _ := os.ReadFile(res.BlueprintPath)
	if err := json.Unmarshal(bpRaw, &bp); err != nil {
		t.Fatalf("invalid blueprint.json: %v", err)
	}
	if bp.Runtime != nil && bp.Runtime.Voodoo != nil {
		t.Fatalf("expected runtime.voodoo stripped from blueprint")
	}
}

func TestProjectionLimitsAndFragments(t *testing.T) {
	var p cloneProbeData
	normalizeProbe(&p)
	if p.Viewport != [2]int{1280, 720} || p.Palette.Accent == "" {
		t.Fatal(p)
	}
	const u = "https://example.test/items?show&pa%73s=password#access_token=secret"
	net := &target.NetSummary{Requests: []target.HTTPExchange{{URL: "file:///a"}, {URL: u}, {URL: u, Method: "get"}}, WebSockets: []string{"", "<pre-existing-ws>", "ws://127.0.0.1:9222", "wss://example.test", "wss://example.test"}}
	urls := []string{"", u, "data:text/plain,hello"}
	for i := range 65 {
		urls = append(urls, "https://example.test/"+strconv.Itoa(i))
	}
	got := mergeEndpoints(net, urls)
	if len(got) != 60 || got[0].Method != "GET" || got[0].URL != "https://example.test/items?show&pa%73s=<redacted>#access_token=<redacted>" || got[1].URL != urls[3] {
		t.Fatal(got)
	}
	for _, raw := range urls {
		net.Requests = append(net.Requests, target.HTTPExchange{URL: raw})
	}
	if len(mergeEndpoints(net, nil)) != 60 {
		t.Fatal("uncapped captures")
	}
	if ws := sanitizeWSList(net); len(ws) != 1 || ws[0] != "wss://example.test" || sanitizeWSList(nil) != nil {
		t.Fatal(ws)
	}
	if sanitizeRuntime(nil) != nil || stripDOMNode(nil) != nil {
		t.Fatal("empty projections")
	}
	node := stripDOMNode(&target.DOMNode{Attrs: map[string]string{"role": "button", "value": "private"}, Children: []*target.DOMNode{{Attrs: map[string]string{"value": "hidden"}}}})
	if len(node.Attrs) != 1 || node.Attrs["role"] != "button" || node.Children[0].Attrs != nil {
		t.Fatal(node)
	}
	if s := sandbox.RedactQuery("%zz=ok&show"); s != "%zz=ok&show" {
		t.Fatal(s)
	}
}
