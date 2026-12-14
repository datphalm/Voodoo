package branch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"voodoo/internal/diff"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestBrowserBranchGraph(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("installed Node is needed for the JavaScript runtime test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--input-type=module", "-e", `
        import {createInterface} from 'node:readline';
        function makeStorage() {
          const map = new Map();
          return {
            get length() { return map.size; },
            key(i) { return [...map.keys()][i] ?? null; },
            getItem(k) { const key = String(k); return map.has(key) ? map.get(key) : null; },
            setItem(k, v) { map.set(String(k), String(v)); },
            removeItem(k) { map.delete(String(k)); },
            clear() { map.clear(); },
          };
        }
        for (const name of ['localStorage', 'sessionStorage']) {
          Object.defineProperty(globalThis, name, {value: makeStorage(), configurable: true, writable: true});
        }
        for await (const line of createInterface({input:process.stdin})) {
          try { console.log(JSON.stringify({value: await eval(JSON.parse(line))})); }
          catch(e) { console.log(JSON.stringify({error:String(e)})); }
        }`)
	stdin, err := cmd.StdinPipe()
	must(t, err)
	stdout, err := cmd.StdoutPipe()
	must(t, err)
	var log bytes.Buffer
	cmd.Stderr = &log
	must(t, cmd.Start())
	defer func() {
		stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("Node: %s (%v)", log.String(), err)
		}
	}()
	enc := json.NewEncoder(stdin)
	in := bufio.NewReader(stdout)
	eval := func(ctx context.Context, source string) (json.RawMessage, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := enc.Encode(source); err != nil {
			return nil, err
		}
		data, err := in.ReadBytes('\n')
		if err != nil {
			return nil, err
		}
		var msg struct {
			Value json.RawMessage
			Error string
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			return nil, err
		}
		if msg.Error != "" {
			return nil, errors.New(msg.Error)
		}
		return msg.Value, nil
	}
	run := func(src string) string { t.Helper(); v, err := eval(ctx, src); must(t, err); return string(v) }
	run(`globalThis.memory = new WebAssembly.Memory({initial:1});
        globalThis.flag = {score:1, label:"café 😃", nested:{n:[1,2,3]}};
        localStorage.setItem("project","initial");localStorage.setItem("untracked","kept");
        new Uint8Array(memory.buffer)[40]=12`)
	browser := diff.Browser{Eval: eval, Globals: []string{"flag", "missing"}, LocalStorage: []string{"project", "created"}, WASM: []diff.Watch{{Memory: "memory", Offset: 40, Length: 32}}}
	dag, err := New(ctx, Hooks{Capture: browser.Capture, Restore: browser.Restore})
	must(t, err)
	initial, err := dag.Snapshot("main")
	must(t, err)
	checks := map[string]diff.Snapshot{"main": initial}
	save := func(name string) { t.Helper(); s, err := browser.Capture(ctx); must(t, err); checks[name] = s }
	verify := func(name string) {
		t.Helper()
		got, err := browser.Capture(ctx)
		must(t, err)
		if changes := diff.Compare(checks[name], got); len(changes) != 0 || dag.Current() != name {
			t.Fatalf("expected %s, actual %s, diff %+v", name, dag.Current(), changes)
		}
	}
	must(t, dag.Fork(ctx, "A"))
	run(`flag.score=2; localStorage.setItem("project","A"); new Uint8Array(memory.buffer)[40]=22`)
	save("A")
	must(t, dag.Fork(ctx, "A1"))
	run(`flag.nested.n.push(4); globalThis.missing=null; localStorage.removeItem("project");localStorage.setItem("created","yes");new Uint8Array(memory.buffer)[41]=33`)
	save("A1")
	must(t, dag.Checkout(ctx, "main"))
	verify("main")
	must(t, dag.Fork(ctx, "B"))
	run(`delete globalThis.flag; localStorage.setItem("project","B");new Uint8Array(memory.buffer)[40]=44;localStorage.setItem("untracked","changed")`)
	save("B")
	must(t, dag.Checkpoint(ctx))
	info := dag.List()
	if len(info) != 4 || info[0].Name != "main" || info[1].Parent != "main" || info[2].Parent != "A" || info[3].Parent != "main" || !info[3].Current {
		t.Fatalf("%+v", info)
	}
	changes, err := dag.Diff("A1", "B")
	must(t, err)
	if len(changes) != 5 {
		t.Fatalf("wrong delta %v", changes)
	}
	for _, name := range []string{"A", "B", "main", "A1", "A", "B", "A1"} {
		must(t, dag.Checkout(ctx, name))
		verify(name)
	}
	if run(`localStorage.getItem("untracked")`) != `"changed"` {
		t.Fatal("untracked storage modified")
	}
	run(`flag.score=99`)
	must(t, dag.Rewind(ctx))
	verify("A1")
	must(t, dag.Rewind(ctx))
	if run(`flag.score`) != "2" || run(`"missing" in globalThis`) != "false" {
		t.Fatal("rewind differed from fork point")
	}
	must(t, dag.Reset(ctx))
	verify("main")
	if len(dag.List()) != 1 {
		t.Fatal("reset retained branches")
	}
	bad := initial.Clone()
	must(t, bad.Set(diff.Page, "origin", "other"))
	if browser.Restore(ctx, bad) == nil {
		t.Fatal("cross-origin restore accepted")
	}
	verify("main")
	for _, src := range []string{
		`flag={x:NaN}`, `flag={when:new Date()}`, `flag="x".repeat(20000)`, `flag={};flag.x=flag;true`,
		`Object.defineProperty(globalThis,"flag",{get(){throw Error("unexpected getter")},configurable:true});true`,
	} {
		run(src)
		if _, err := browser.Capture(ctx); err == nil {
			t.Fatalf("lossy capture for %s", src)
		}
	}
	run(`Object.defineProperty(globalThis,"flag",{value:{score:7},configurable:true,writable:true,enumerable:true}); delete globalThis.localStorage; true`)
	if snap, err := browser.Capture(ctx); err != nil || len(snap[diff.LocalStorage]) != 0 {
		t.Fatalf("capture without localStorage failed: %+v %v", snap, err)
	}
}

func TestMergeAndConflict(t *testing.T) {
	ctx := t.Context()
	live := diff.Snapshot{}
	must(t, live.Set(diff.Globals, "shared", strings.Repeat("v", 1<<16)))
	must(t, live.Set(diff.LocalStorage, "deleted", "old"))
	must(t, live.Set(diff.Bus, "event", 1))
	d, err := New(ctx, Hooks{
		Capture: func(context.Context) (diff.Snapshot, error) { return live, nil },
		Restore: func(_ context.Context, s diff.Snapshot) error {
			if s[diff.Bus] != nil {
				t.Fatal("read-only layer was restored")
			}
			s[diff.Bus] = live[diff.Bus]
			live = s
			return nil
		},
		ReadOnly: []diff.Layer{diff.Bus},
	})
	must(t, err)
	must(t, d.Fork(ctx, "A"))
	must(t, live.Set(diff.Globals, "a", true))
	delete(live[diff.LocalStorage], "deleted")
	must(t, live.Set(diff.Bus, "event", 2))
	must(t, d.Checkout(ctx, "main"))
	if i := d.List()[1]; i.Bytes > 100 || i.Changes != 3 {
		t.Fatalf("unchanged 64 KiB payload duplicated: %+v", i)
	}
	must(t, live.Set(diff.Globals, "b", 2))
	must(t, live.Set(diff.Bus, "event", 3))
	must(t, d.Merge(ctx, "A"))
	if string(live[diff.Globals]["a"]) != "true" || string(live[diff.Globals]["b"]) != "2" || live[diff.LocalStorage]["deleted"] != nil || string(live[diff.Bus]["event"]) != "3" {
		t.Fatal("merge lost data")
	}
	if info := d.List()[0]; len(info.Parents) != 2 || info.MergedFrom != "A" {
		t.Fatal(info)
	}
	must(t, d.Checkout(ctx, "A"))
	must(t, live.Set(diff.Globals, "a", false))
	must(t, d.Checkout(ctx, "main"))
	must(t, d.Merge(ctx, "A"))
	if string(live[diff.Globals]["a"]) != "false" {
		t.Fatal("second merge failed")
	}
	must(t, d.Checkout(ctx, "A"))
	must(t, live.Set(diff.Globals, "a", 3))
	must(t, d.Checkout(ctx, "main"))
	must(t, live.Set(diff.Globals, "a", 4))
	before := d.List()
	if err := d.Merge(ctx, "A"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, d.List()) || string(live[diff.Globals]["a"]) != "4" {
		t.Fatal("conflict changed state")
	}
	if err := d.Fork(ctx, "A"); err == nil {
		t.Fatal("accepted duplicate branch")
	}
	if err := d.Fork(ctx, "../scope"); err == nil {
		t.Fatal("accepted invalid branch")
	}
}

func TestRewindAndResetBoundaries(t *testing.T) {
	ctx := t.Context()
	live := diff.Snapshot{}
	must(t, live.Set(diff.Globals, "step", 0))
	d, err := New(ctx, Hooks{
		Capture: func(context.Context) (diff.Snapshot, error) { return live, nil },
		Restore: func(_ context.Context, s diff.Snapshot) error { live = s; return nil },
	})
	must(t, err)
	for step := 1; step <= 3; step++ {
		must(t, live.Set(diff.Globals, "step", step))
		must(t, d.Checkpoint(ctx))
	}
	must(t, d.Rewind(ctx))
	if got := string(live[diff.Globals]["step"]); got != "2" {
		t.Fatalf("rewind skipped the previous checkpoint: %s", got)
	}
	for i := range 127 {
		must(t, d.Fork(ctx, fmt.Sprintf("b%d", i)))
	}
	if err := d.Fork(ctx, "overflow"); !errors.Is(err, ErrLimit) || d.Current() != "b126" || len(d.List()) != 128 {
		t.Fatalf("branch limit: %v, current %q, heads %d", err, d.Current(), len(d.List()))
	}
	must(t, d.Reset(ctx))
	if got := string(live[diff.Globals]["step"]); got != "0" || d.Current() != "main" || len(d.List()) != 1 {
		t.Fatalf("reset left step %s on %q", got, d.Current())
	}
}

func TestResetAfterDriverDisconnect(t *testing.T) {
	ctx := t.Context()
	live := diff.Snapshot{diff.Globals: {"units": json.RawMessage("7")}, diff.VDP: {"count": json.RawMessage("1")}}
	d, err := New(ctx, Hooks{
		Capture: func(context.Context) (diff.Snapshot, error) { return live, nil },
		Restore: func(context.Context, diff.Snapshot) error { return errors.New("driver already closed") },
	})
	must(t, err)
	must(t, d.Fork(ctx, "blue"))
	delete(live, diff.VDP)
	must(t, live.Set(diff.Globals, "units", 23))
	must(t, d.ResetWith(ctx, Hooks{
		ReadOnly: []diff.Layer{diff.VDP},
		Capture:  func(context.Context) (diff.Snapshot, error) { return live, nil },
		Restore:  func(_ context.Context, s diff.Snapshot) error { live = s; return nil },
	}))
	if len(live) != 1 || string(live[diff.Globals]["units"]) != "7" || d.Current() != "main" {
		t.Fatalf("partial reset crossed provider ownership: %v", live)
	}
}

func TestCompensatingRestore(t *testing.T) {
	for _, mode := range []string{"partial", "cancel", "verification", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			live := diff.Snapshot{diff.Globals: {"key": json.RawMessage("1")}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			var d *DAG
			var err error
			d, err = New(ctx, Hooks{
				Capture: func(context.Context) (diff.Snapshot, error) { return live, nil },
				Restore: func(ctx context.Context, s diff.Snapshot) error {
					if d.Current() != "A" {
						t.Fatal(d.Current())
					}
					calls++
					live = s
					if err := ctx.Err(); err != nil {
						return err
					}
					if calls == 1 {
						switch mode {
						case "cancel":
							cancel()
						case "partial", "rollback":
							return errors.New("partial")
						case "verification":
							live[diff.Globals]["key"][0] = '5'
						}
					} else if mode == "rollback" {
						return errors.New("fail")
					}
					return nil
				},
			})
			must(t, err)
			must(t, d.Fork(ctx, "A"))
			live[diff.Globals]["key"][0] = '2'
			before := d.List()
			err = d.Checkout(ctx, "main")
			if err == nil || calls != 2 || string(live[diff.Globals]["key"]) != "2" || !reflect.DeepEqual(before, d.List()) {
				t.Fatalf("restore error %v calls %d", err, calls)
			}
			if mode == "verification" && !errors.Is(err, ErrVerification) {
				t.Fatal(err)
			}
			if mode == "rollback" && !strings.Contains(err.Error(), "rollback failed") {
				t.Fatal(err)
			}
			original, err := d.Snapshot("main")
			must(t, err)
			if string(original[diff.Globals]["key"]) != "1" {
				t.Fatal("callback mutated saved data")
			}
		})
	}
}

func TestConcurrentReaders(t *testing.T) {
	ctx := t.Context()
	live := diff.Snapshot{diff.VDP: {"a": json.RawMessage("0")}}
	d, err := New(ctx, Hooks{Capture: func(context.Context) (diff.Snapshot, error) { return live, nil }, Restore: func(_ context.Context, s diff.Snapshot) error { live = s; return nil }})
	must(t, err)
	must(t, d.Fork(ctx, "A"))
	must(t, live.Set(diff.VDP, "a", 2))
	must(t, d.Checkpoint(ctx))
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Go(func() {
			for j := 0; j < 64; j++ {
				list := d.List()
				if len(list) != 2 || list[0].Current == list[1].Current {
					t.Error(list)
					return
				}
				got, err := d.Snapshot("main")
				if err != nil || string(got[diff.VDP]["a"]) != "0" {
					t.Error(err, got)
					return
				}
				got[diff.VDP]["a"][0] = '7'
				changes, err := d.Diff("main", "A")
				if err != nil || len(changes) != 1 || string(changes[0].After) != "2" {
					t.Error(err, changes)
					return
				}
				changes[0].After[0] = '8'
			}
		})
	}
	for i := 0; i < 32; i++ {
		must(t, d.Checkout(ctx, "main"))
		must(t, d.Checkout(ctx, "A"))
	}
	wg.Wait()
}

func BenchmarkCheckout(b *testing.B) {
	live := diff.Snapshot{}
	for i := 0; i < 128; i++ {
		if err := live.Set(diff.LocalStorage, fmt.Sprint(i), i); err != nil {
			b.Fatal(err)
		}
	}
	d, err := New(b.Context(), Hooks{Capture: func(context.Context) (diff.Snapshot, error) { return live, nil }, Restore: func(_ context.Context, s diff.Snapshot) error { live = s; return nil }})
	if err != nil {
		b.Fatal(err)
	}
	if err = d.Fork(b.Context(), "A"); err != nil {
		b.Fatal(err)
	}
	if err = live.Set(diff.LocalStorage, "1", 2); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err = d.Checkout(b.Context(), "main"); err != nil {
			b.Fatal(err)
		}
		if err = d.Checkout(b.Context(), "A"); err != nil {
			b.Fatal(err)
		}
	}
}
