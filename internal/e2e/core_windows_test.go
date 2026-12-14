package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/shader"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
	"voodoo/internal/trace"
	"voodoo/internal/watch"
)

func (h *live) core() {
	url := h.fixture()
	h.app("trace", "start")
	var nodes []graph.Node
	if json.Unmarshal(h.app("graph", "query", "#save"), &nodes) != nil || len(nodes) != 1 {
		h.t.Fatal("missing graph button")
	}
	h.check(h.page, `(document.querySelector("#save").click(),true)`)
	h.app("graph", "write", string(nodes[0].ID), "text", "--value", `"Replayed"`)
	h.check(h.page, `document.querySelector("#save").textContent==="Replayed"`)
	h.check(h.page, `fetch("/sample.pb").then(r=>r.ok)`)
	var snap trace.TraceSession
	if err := json.Unmarshal(h.app("trace", "snapshot"), &snap); err != nil || len(snap.Hints) == 0 {
		h.t.Fatalf("missing trace hint: %v %+v", err, snap)
	}
	file := filepath.Join(h.dir, "trace.json")
	out := filepath.Join(h.dir, "wish-from-trace")
	h.app("trace", "stop", "--out", file)
	h.cli("wish", "compile", "--from-trace", file, "--out", out)
	pkg, err := modpkg.Load(h.ctx, out, nil)
	if err != nil || pkg.Validate(true) != nil || pkg.Manifest.Rules[0].Action != "graph.write" {
		h.t.Fatalf("trace did not compile to a locked write: %v", err)
	}
	h.cli("undo", "chrome", "--isolated")
	h.check(h.page, `document.querySelector("#save").textContent==="Save parcel"`)
	h.cli("apply", out, "chrome", "--tab", h.tab, "--lock", "--isolated")
	h.check(h.page, `document.querySelector("#save").textContent==="Replayed"`)
	h.cli("undo", "trace-replay", "--app", "chrome", "--isolated")
	h.check(h.page, `document.querySelector("#save").textContent==="Save parcel"`)
	h.t.Logf("trace -> wish -> locked apply -> undo, %d events and %d spans", len(snap.Events), len(snap.Spans))
	h.check(h.page, `(()=>{window.board=document.body.appendChild(document.createElement("canvas"));window.brush=board.getContext("2d");window.getCtx=HTMLCanvasElement.prototype.getContext;brush.fillRect(0,0,24,24);return true})()`)
	h.app("shader", "install")
	h.check(h.page, `(brush.fillRect(0,0,12,12),true)`)
	var canvases []shader.CanvasContextInfo
	data := h.app("shader", "inspect")
	if err = json.Unmarshal(data, &canvases); err != nil || len(canvases) != 1 || canvases[0].Kind != "2d" || canvases[0].Draws == 0 {
		h.t.Fatalf("canvas: %s", data)
	}
	patch := fmt.Sprintf(`{"canvas":%q,"mod":"e2e","pass":"xray"}`, canvases[0].ID)
	h.app("shader", "patch", "--config", patch)
	h.check(h.page, `!!board.style.filter`)
	h.app("shader", "undo", "--mod", "e2e")
	h.check(h.page, `!board.style.filter`)
	h.app("shader", "patch", "--config", patch)
	h.app("trace", "start")
	h.app("graph", "write", string(nodes[0].ID), "text", "--value", `"After crash"`)
	h.cli("apply", "../../mods/live-api-bridge", "chrome", "--tab", h.tab, "--isolated")
	h.wait(h.page, `!!document.querySelector("#voodoo-bridge-status")`)
	h.crash()
	h.cli("undo", "--recover")
	h.check(h.page, `!board.style.filter && getCtx===HTMLCanvasElement.prototype.getContext && !window.__voodoo && document.querySelector("#save").textContent==="Save parcel" && !document.querySelector("#voodoo-bridge-status") && `+noObserver)
	h.cli("undo", "--recover")
	claims, err := journal.Default().Pending(h.ctx)
	if err != nil || len(claims) > 0 {
		h.t.Fatalf("outstanding receipts after double recovery %d: %v", len(claims), err)
	}
	h.t.Log("killed owned Sidecar, recovered page mod, 2D shader, graph write and trace, verified second recovery")
	h.reattach(url)
}

func (h *live) crash() {
	h.t.Helper()
	info, _ := sidecar.Active(h.ctx)
	if info == nil || info.PID <= 0 || !strings.EqualFold(filepath.Clean(target.DataDir()), filepath.Join(h.dir, "voodoo")) {
		h.t.Fatal("no isolated Sidecar to crash")
	}
	processes, err := cdp.Processes()
	if err != nil {
		h.t.Fatal(err)
	}
	for _, p := range processes {
		if p.PID == info.PID && strings.EqualFold(p.ExePath, h.exe) {
			child, err := os.FindProcess(info.PID)
			if err != nil {
				h.t.Fatal(err)
			}
			defer child.Release()
			if err := child.Kill(); err != nil {
				h.t.Fatal(err)
			}
			for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
				if cdp.CommandLine(info.PID) == "" {
					return
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
	}
	h.t.Fatal("owned Sidecar did not exit")
}

func (h *live) reattach(url string) {
	dir := filepath.Join(h.dir, "watched")
	if err := os.Mkdir(dir, 0700); err != nil {
		h.t.Fatal(err)
	}
	for path, data := range map[string]string{"mod.toml": "[mod]\nid='probe'\nschema=3\ntargets=['chrome']\nentry='mod.js'\ncapabilities=['dom']\n", "mod.js": `voodoo.patch(window,"label",next=>()=>next()+"!")`} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0600); err != nil {
			h.t.Fatal(err)
		}
	}
	if err := runtime.WriteLock(dir); err != nil {
		h.t.Fatal(err)
	}
	h.cli("watch", "start", "chrome", dir, "--isolated", "--lock", "--tab", url)
	waitWatch := func(want uint64) {
		h.t.Helper()
		var states []watch.WatchState
		for until := time.Now().Add(15 * time.Second); time.Now().Before(until); {
			if err := json.Unmarshal(h.cli("watch", "status"), &states); err != nil {
				h.t.Fatal(err)
			}
			if len(states) == 1 && states[0].Status == "attached" && states[0].Generation == want {
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
		h.t.Fatalf("watch did not reach generation %d: %+v", want, states)
	}
	waitWatch(1)
	h.check(h.page, `label()==="!"`)
	s := target.LoadSessions()["chrome:isolated"]
	if !s.Isolated || s.UserDataDir != cdp.ProfileDir("chrome") || cdp.ListenerPID(s.Port) != s.PID || cdp.FlagValue(cdp.CommandLine(s.PID), "--user-data-dir=") != s.UserDataDir {
		h.t.Fatal("refusing to kill an unverified browser")
	}
	_ = h.page.Close()
	h.page = nil
	proc, err := os.FindProcess(s.PID)
	if err != nil {
		h.t.Fatal(err)
	}
	defer proc.Release()
	if err = proc.Kill(); err != nil {
		h.t.Fatal(err)
	}
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until) && cdp.CommandLine(s.PID) != ""; {
		time.Sleep(50 * time.Millisecond)
	}
	if cdp.CommandLine(s.PID) != "" {
		h.t.Fatal("isolated Chrome still running")
	}
	h.page = h.open(url + "/")
	h.tab = h.page.Target.ID
	h.wait(h.page, `typeof label==="function"`)
	waitWatch(2)
	h.check(h.page, `label()==="!"`)
	h.cli("undo", "--mod", "probe", "--app", "chrome", "--isolated")
	h.check(h.page, `!window.__voodoo && label()===""`)
	h.t.Log("watch restored one locked mod after isolated Chrome termination, no duplicate injection")
}
