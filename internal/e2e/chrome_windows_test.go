package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/sidecar"
	"voodoo/internal/vdp"
)

func (h *live) chrome() {
	url := h.fixture()
	for _, i := range []int{3, 1, 2} {
		id := fmt.Sprintf("stack-%d", i)
		dir := filepath.Join(h.dir, id)
		manifest := fmt.Sprintf(`[mod]
id="%s"
schema=3
priority=%d
entry="mod.js"
capabilities=["dom","net:127.0.0.1"]
[anchors]
selectors=["#save"]
globals=["calc.quote"]
[intercept.append]
url="%s/stack"
resource_type="Fetch"
replace_from="$"
replace_to="%d$"
`, id, i, url, i)
		if i == 3 {
			manifest += fmt.Sprintf(`[rules.wasm]
trigger="fetch.response"
action="wasm.rewrite"
args='{"url":"%s/probe.wasm","options":{"globals":{"0":"42"},"exportMemory":true,"countAll":true}}'
[rules.proto]
trigger="fetch.response"
action="proto.edit"
args='{"url":"%s/sample.pb","format":"protobuf","path":"1","value":42}'
`, url, url)
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			h.t.Fatal(err)
		}
		entry := filepath.Join(dir, "mod.js")
		script := fmt.Sprintf(`voodoo.patch(window,"label",next=>()=>next()+"%d")`, i)
		if err := os.WriteFile(filepath.Join(dir, "mod.toml"), []byte(manifest), 0600); err != nil {
			h.t.Fatal(err)
		}
		if err := os.WriteFile(entry, []byte(script), 0600); err != nil {
			h.t.Fatal(err)
		}
		if err := runtime.WriteLock(dir); err != nil {
			h.t.Fatal(err)
		}
		h.cli("apply", dir, "chrome", "--isolated", "--tab", h.tab, "--lock")
		if i == 2 {
			if err := os.WriteFile(entry, []byte("throw Error('modified')"), 0600); err != nil {
				h.t.Fatal(err)
			}
			out, err := exec.CommandContext(h.ctx, h.exe, "apply", dir, "chrome", "--isolated", "--tab", h.tab, "--lock").CombinedOutput()
			if err == nil || !bytes.Contains(out, []byte("voodoo.lock")) {
				h.t.Fatalf("altered lock: %v %s", err, out)
			}
			if err := runtime.WriteLock(dir); err != nil {
				h.t.Fatal(err)
			}
			out, err = exec.CommandContext(h.ctx, h.exe, "apply", dir, "chrome", "--isolated", "--tab", h.tab, "--lock").CombinedOutput()
			if err == nil || !bytes.Contains(out, []byte("modified")) {
				h.t.Fatalf("failed replacement: %v %s", err, out)
			}
		}
	}
	h.check(h.page, `fetch("/stack").then(r=>r.text()).then(v=>v==="123$" && label()==="123")`)
	h.cli("undo", "stack-2", "--app", "chrome", "--isolated")
	h.check(h.page, `fetch("/stack").then(r=>r.text()).then(v=>v==="13$" && label()==="13" && __voodoo.mods.size===2)`)
	h.check(h.page, `(()=>{document.getElementById("save").id="submit";calc.q=function q(a){return Math.round(a*1.25)+7};delete calc.quote;return true})()`)
	var report modpkg.HealReport
	raw := h.cli("heal", filepath.Join(h.dir, "stack-1"), "chrome", "--deep", "--isolated", "--tab", h.tab, "--duration", "100ms")
	if json.Unmarshal(raw, &report) != nil || report.MissingCount != 2 || len(report.Checks) != 2 {
		h.t.Fatalf("missing anchors: %s", raw)
	}
	for _, check := range report.Checks {
		if want := map[string]string{"#save": "#submit", "calc.quote": "calc.q"}[check.Target]; want == "" || check.Structural != want {
			h.t.Fatalf("anchor %+v, want %s", check, want)
		}
	}
	h.check(h.page, `(setTimeout(()=>location.reload(),0),true)`)
	h.wait(h.page, `!!document.getElementById("save") && typeof label==="function" && label()==="13" &&
		performance.getEntriesByType("paint").length>0 && document.elementFromPoint(18,16)?.id==="probe"`)
	h.app("ghost", "click", "--x", "18", "--y", "16")
	h.wait(h.page, `document.activeElement.id==="probe"`)
	h.app("ghost", "text", "input probe")
	h.wait(h.page, `document.getElementById("probe").value==="input probe"`)
	h.t.Log("three locked mods, selective removal, deep DOM/JS anchors, reload and CDP input passed")
	h.branches()
	h.studio()
}

const probe = `(async()=>{
	const {instance:{exports:e}}=await WebAssembly.instantiate(await fetch("/probe.wasm").then(r=>r.arrayBuffer()));
	const bytes=new Uint8Array(await fetch("/sample.pb").then(r=>r.arrayBuffer()));
	return [e.get(),!!e.memory,Number(e["voodoo.count.0"]?.value??0),bytes[1]].join(",")
})()`

const noObserver = `!Object.getOwnPropertySymbols(window).some(k=>Symbol.keyFor(k)?.startsWith("__voodooGraph"))`
const restored = `sample().then(v=>v==="7,7,7,7" && label()==="" && !window.__voodoo && ` + noObserver + `)`

func (h *live) branches() {
	h.check(h.page, `(async()=>{
		window.units=7;localStorage.setItem("units","7");window.memory=new WebAssembly.Memory({initial:1});
		new Uint8Array(memory.buffer)[3]=7;
		window.db=await new Promise((resolve,reject)=>{
			const req=indexedDB.open("warehouse",1);
			req.onupgradeneeded=()=>req.result.createObjectStore("stock");
			req.onsuccess=()=>resolve(req.result);req.onerror=()=>reject(req.error)
		});
		window.store=n=>new Promise((resolve,reject)=>{
			const tx=db.transaction("stock","readwrite");tx.objectStore("stock").put(n,"units");
			tx.oncomplete=()=>resolve(true); tx.onabort=()=>reject(tx.error)
		});
		window.sample=()=>new Promise((resolve,reject)=>{
			const req=db.transaction("stock").objectStore("stock").get("units");
			req.onsuccess=()=>resolve([units,localStorage.units,new Uint8Array(memory.buffer)[3],req.result].join(","));
			req.onerror=()=>reject(req.error)
		});
		return store(7)
	})()`)
	const scope = `{"globals":["units"],"localStorage":["units"],"indexedDB":[{"database":"warehouse","store":"stock"}],"wasm":[{"memory":"memory","offset":3,"length":1}]}`
	h.app("branch", "list", "--scope", scope)
	h.app("diff", "capture", "baseline", "--scope", scope)
	h.app("branch", "fork", "blue")
	h.check(h.page, `(units=23, localStorage.units="23", new Uint8Array(memory.buffer)[3]=23,store(23))`)
	h.app("diff", "capture", "edited", "--scope", scope)
	var changes []struct{ Layer string }
	if err := json.Unmarshal(h.app("diff", "compare", "baseline", "edited"), &changes); err != nil {
		h.t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range changes {
		seen[c.Layer] = true
	}
	for _, layer := range []string{"globals", "localStorage", "indexedDB", "wasm"} {
		if !seen[layer] {
			h.t.Fatalf("missing %s diff", layer)
		}
	}
	for _, name := range []string{"main", "blue"} {
		h.app("branch", "checkout", name)
		h.check(h.page, `sample().then(v=>v==="`+map[string]string{"main": "7,7,7,7", "blue": "23,23,23,23"}[name]+`")`)
	}
	h.t.Log("globals, localStorage, IndexedDB and WASM restored on both branches")
}

func (h *live) studio() {
	hello, err := vdp.NewSession()
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Setenv("VOODOO_VDP_SESSION", hello.Session)
	h.t.Setenv("VOODOO_VDP_TOKEN", hello.Token)
	name := vdp.PipePrefix + hello.Session
	cmd := exec.CommandContext(h.ctx, filepath.Join(filepath.Dir(h.exe), "driver.exe"), "--pipe", name)
	if err := cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	h.driver = cmd
	h.cli("vdp", "connect", "--pipe", name)
	var st struct{ URL, Token string }
	if err := json.Unmarshal(h.cli("studio", "start"), &st); err != nil || st.Token == "" {
		h.t.Fatal("Studio credentials unavailable")
	}
	p := h.open(st.URL)
	defer p.Close()
	h.wait(p, `!!document.querySelector("#login") && document.readyState==="complete"`)
	token, _ := json.Marshal(st.Token)
	h.check(p, `(document.querySelector("#token").value=`+string(token)+`,document.querySelector("#login").requestSubmit(),true)`)
	h.wait(p, `document.querySelector("#status").textContent==="Live" && document.querySelector("#targets").children.length===2`)
	h.cli("graph", "invoke", "test-driver/workspace/counter", "increment")
	h.wait(p, `document.querySelector("#bus-log").textContent.includes("state.changed")`)
	h.check(p, `(()=>{const s=document.querySelector("#scope");s.value="local";s.dispatchEvent(new Event("change"));document.querySelector("[data-panel=graph]").click();return true})()`)
	h.wait(p, `!!document.querySelector('#nodes [title="test-driver/workspace/counter"]')`)
	h.check(p, `(document.querySelector('#nodes [title="test-driver/workspace/counter"]').click(),document.querySelector("#node-info").textContent.includes("test-driver/workspace/counter"))`)
	h.check(p, `(()=>{const s=document.querySelector("#scope");s.value="chrome:isolated";s.dispatchEvent(new Event("change"));document.querySelector("[data-panel=wire]").click();return true})()`)
	h.check(h.page, probe+`.then(v=>v==="42,true,1,42")`)
	h.wait(p, `document.querySelector("#frames").options.length===3`)
	for _, kind := range []string{"wasm", "protobuf"} {
		h.check(p, fmt.Sprintf(`(()=>{const s=document.querySelector("#frames");s.value=[...s.options].find(o=>o.text.includes("%s")).value;s.dispatchEvent(new Event("change"));document.querySelector("#decode").requestSubmit();return true})()`, kind))
		h.wait(p, `!!document.querySelector("#decoded .json") && !!document.querySelector("#dump").textContent`)
	}
	h.check(p, `(document.querySelector("[data-panel=branches]").click(),true)`)
	h.wait(p, `document.querySelectorAll("#dag g").length===2 && !!document.querySelector("#branch-list button")`)
	h.check(p, `(document.querySelector("#branch-list button").click(),document.querySelector("#accept").click(),true)`)
	h.wait(p, `document.querySelector("#feedback").textContent==="Branch checked out"`)
	h.check(h.page, `sample().then(v=>v==="7,7,7,7")`)
	h.check(p, `(document.querySelector("[data-panel=mods]").click(),true)`)
	h.wait(p, `document.querySelectorAll("#mod-list button").length===2`)
	h.check(p, `(document.querySelector("#mod-list button").click(),document.querySelector("#accept").click(),true)`)
	h.wait(p, `document.querySelectorAll("#mod-list button").length===1`)
	h.check(h.page, `label()==="3"`)
	h.cli("undo", "stack-3", "--app", "chrome", "--isolated")
	h.check(h.page, probe+`.then(v=>v==="7,false,0,21")`)
	h.check(h.page, `label()==="" && !window.__voodoo`)
	h.check(h.page, `(units=55,localStorage.units="55",new Uint8Array(memory.buffer)[3]=55,store(55))`)
	h.cli("undo", "chrome", "--isolated")
	h.check(h.page, restored)
	if !bytes.Contains(h.cli("vdp", "list"), []byte("test-driver")) || !bytes.Contains(h.cli("studio", "status"), []byte(st.URL)) {
		h.t.Fatal("targeted undo closed independent local resources")
	}
	h.app("branch", "list", "--scope", `{"globals":["units"]}`)
	h.check(h.page, `(units=91,true)`)
	h.check(p, `(document.querySelector("[data-panel=mcp]").click(),true)`)
	mcp := exec.CommandContext(h.ctx, h.exe, "mcp")
	mcp.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"doctor_report","arguments":{}}}`)
	if out, err := mcp.Output(); err != nil || !json.Valid(out) || bytes.Contains(out, []byte(`"isError":true`)) {
		h.t.Fatal("MCP doctor failed")
	}
	h.wait(p, `document.querySelector("#mcp-log").textContent.includes("doctor_report")`)
	sc, _ := sidecar.Active(h.ctx)
	if sc == nil {
		h.t.Fatal("Sidecar missing")
	}
	file := filepath.Join(h.dir, "doctor.json")
	h.cli("doctor", "--out", file)
	report, err := os.ReadFile(file)
	if err != nil || !json.Valid(report) {
		h.t.Fatal("doctor bundle unreadable")
	}
	for _, secret := range []string{sc.Token, sc.ControlToken, st.Token, hello.Token} {
		if bytes.Contains(report, []byte(secret)) {
			h.t.Fatal("doctor leaked a credential")
		}
	}
	h.t.Log("VDP pipe, all six Studio panels, two live binary transforms, rollback and doctor passed")
}
