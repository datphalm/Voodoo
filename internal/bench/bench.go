// Package bench exercises the same fixed workloads from the CLI and go test.
package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"voodoo/internal/branch"
	"voodoo/internal/diff"
	"voodoo/internal/expose"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/proto"
	rt "voodoo/internal/runtime"
	"voodoo/internal/trace"
	"voodoo/internal/wasm"
	"voodoo/internal/wish"
)

type operation struct {
	name string
	run  func() error
}

// A minimal module exporting a single () -> i32 function returning 42.
const getModule = "\x00asm\x01\x00\x00\x00\x01\x05\x01\x60\x00\x01\x7f\x03\x02\x01\x00\x07\x07\x01\x03get\x00\x00\x0a\x06\x01\x04\x00\x41\x2a\x0b"

func Run(ctx context.Context, n int) (report string, err error) {
	return RunMedian(ctx, n, 1)
}

type sample struct {
	count int
	nsOp  float64
}

func RunMedian(ctx context.Context, n, runs int) (report string, err error) {
	if n < 1 || n > 100000 {
		return "", errors.New("bench repetitions must be 1..100000")
	}
	if runs < 1 || runs > 25 {
		return "", errors.New("bench runs must be 1..25")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "voodoo-bench-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	ops, cleanup, err := workloads(ctx, dir)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, cleanup()) }()
	// Keep each operation's samples contiguous for the median sort.
	results := make([]sample, len(ops)*runs)
	for r := range runs {
		for i, op := range ops {
			count, elapsed, err := measure(ctx, op.run, n)
			if err != nil {
				return "", fmt.Errorf("%s (run %d): %w", op.name, r+1, err)
			}
			results[i*runs+r] = sample{count, float64(elapsed.Nanoseconds()) / float64(count)}
		}
	}
	var out strings.Builder
	if runs == 1 {
		fmt.Fprintf(&out, "# Voodoo local measurements\n\n%s · %s/%s · GOMAXPROCS=%d · `voodoo bench --n %d`\n\n", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), n)
	} else {
		fmt.Fprintf(&out, "# Voodoo local measurements\n\n%s · %s/%s · GOMAXPROCS=%d · `voodoo bench --n %d --runs %d` (%d-run median)\n\n", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), n, runs, runs)
	}
	out.WriteString("| Operation | Iterations | ns/op |\n| --- | ---: | ---: |\n")
	for i, op := range ops {
		samples := results[i*runs : (i+1)*runs]
		slices.SortFunc(samples, func(a, b sample) int {
			if a.nsOp < b.nsOp {
				return -1
			}
			if a.nsOp > b.nsOp {
				return 1
			}
			return 0
		})
		med := samples[len(samples)/2]
		fmt.Fprintf(&out, "| %s | %d | %.1f |\n", op.name, med.count, med.nsOp)
	}
	out.WriteString("\nOne warm-up per row. The iteration count doubles until at least 2 ms of measured work or 1,048,576 iterations. Setup is excluded. The WAL uses a private temporary directory and real disk sync.\n\n" +
		"Expose posts over authenticated loopback HTTP. Wish revalidates and dispatches a compiled manifest to the same local bus callback. Neither invokes a model. The baselines time one JSON snapshot poll and PNG encoding of a fixed synthetic frame. They exclude capture, polling delays, recognition and model time, so these rows do not measure end-to-end speedups.\n")
	return out.String(), nil
}

func measure(ctx context.Context, run func() error, n int) (int, time.Duration, error) {
	if err := run(); err != nil {
		return 0, 0, err
	}
	// Accumulate successive batches rather than rounding sub-tick timings to zero.
	var total time.Duration
	for count := 0; ; {
		start := time.Now()
		for i := count; i < n; i++ {
			if err := ctx.Err(); err != nil {
				return 0, 0, err
			}
			if err := run(); err != nil {
				return 0, 0, err
			}
		}
		total += time.Since(start)
		if total >= 2*time.Millisecond || n >= 1<<20 {
			if total <= 0 {
				return 0, 0, errors.New("clock did not advance")
			}
			return n, total, nil
		}
		count, n = n, min(2*n, 1<<20)
	}
}

func workloads(ctx context.Context, dir string) (ops []operation, cleanup func() error, err error) {
	var closers []func() error
	cleanup = func() error {
		var joined error
		for i := len(closers) - 1; i >= 0; i-- {
			joined = errors.Join(joined, closers[i]())
		}
		return joined
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, cleanup())
		}
	}()
	add := func(name string, run func() error) { ops = append(ops, operation{name, run}) }
	nodes := make([]graph.Node, 128)
	for i := range nodes {
		role := "input"
		if i%4 == 0 {
			role = "button"
		}
		nodes[i] = graph.Node{ID: graph.NodeID(fmt.Sprintf("cdp/%03d", i)), Provider: "cdp", Kind: graph.CDP, Role: role}
	}
	query := graph.Selector{CSS: "button[kind=cdp]"}
	selectButtons := func(items []graph.Node) error {
		hits, err := graph.Filter(items, query)
		if err == nil && len(hits) != 32 {
			return errors.New("expected 32 buttons")
		}
		return err
	}
	add("Graph selector · 128 nodes", func() error { return selectButtons(nodes) })
	for _, size := range []int{3, 5, 10} {
		stack := rt.New(ctx, rt.Host{})
		closers = append(closers, stack.Close)
		// Install in reverse priority order so composition must honor the sort.
		for i := size - 1; i >= 0; i-- {
			m := rt.Manifest{Mod: rt.ModMeta{ID: fmt.Sprint("mod-", i), Priority: int32(i), Schema: 3, Capabilities: []string{"dom"}}}
			hook := rt.Hook{Target: "price", Transform: func(_ context.Context, b []byte) ([]byte, error) {
				if b[0] != byte(i) {
					return nil, errors.New("incorrect stack order")
				}
				b[0]++
				return b, nil
			}}
			if err = stack.Install(ctx, m, hook); err != nil {
				return
			}
			if size == 5 && i == 2 {
				add("Stack remove + reinstall · middle of 5", func() error {
					if err := stack.UndoMod(m.Mod.ID); err != nil {
						return err
					}
					return stack.Install(ctx, m, hook)
				})
			}
		}
		body := make([]byte, 64)
		add(fmt.Sprintf("Stack transform · %d mods", size), func() error {
			b, err := stack.Transform(ctx, "price", body)
			if err == nil && (b[0] != byte(size) || body[0] != 0) {
				return errors.New("stack changed its input or lost a transform")
			}
			return err
		})
	}
	state := diff.Snapshot{diff.Globals: make(map[string]json.RawMessage, 64)}
	for i := range 64 {
		state[diff.Globals][fmt.Sprint(i)] = json.RawMessage("0")
	}
	dag, err := branch.New(ctx, branch.Hooks{
		Capture: func(context.Context) (diff.Snapshot, error) { return state, nil },
		Restore: func(_ context.Context, s diff.Snapshot) error { state = s; return nil },
	})
	if err != nil {
		return
	}
	if err = dag.Fork(ctx, "variant"); err != nil {
		return
	}
	state[diff.Globals]["0"] = json.RawMessage("1")
	if err = dag.Checkpoint(ctx); err != nil {
		return
	}
	add("Branch checkout · 64 globals", func() error {
		dest := "main"
		if dag.Current() == "main" {
			dest = "variant"
		}
		return dag.Checkout(ctx, dest)
	})
	add("Branch diff · 1 of 64 changed", func() error {
		changes, err := dag.Diff("main", "variant")
		if err == nil && len(changes) != 1 {
			return errors.New("expected one changed global")
		}
		return err
	})
	value := 0
	wal := journal.WALStore{Dir: dir, Restore: func(_ context.Context, c journal.ResourceClaim) error {
		return json.Unmarshal(c.Receipt, &value)
	}}
	claim := journal.ResourceClaim{ID: "price", Kind: "bench", Receipt: json.RawMessage("42")}
	add("WAL append + recover · 1 synced claim", func() error {
		if err := wal.Claim(ctx, claim); err != nil {
			return err
		}
		value = 99
		report, err := wal.Recover(ctx)
		if err == nil && (value != 42 || len(report.Recovered) != 1 || report.Recovered[0] != claim.ID) {
			return errors.New("WAL did not restore the claim")
		}
		return err
	})
	module := []byte(getModule)
	add("WASM decode · 1 function", func() error {
		m, err := wasm.Decode(module)
		if err == nil && m.Functions != 1 {
			return errors.New("WASM lost its function")
		}
		return err
	})
	add("WASM instrument + restore · 1 counter", func() error {
		patched, undo, err := wasm.Rewrite(module, wasm.Options{CountAll: true})
		if err != nil {
			return err
		}
		restored, err := undo.Restore(patched)
		if err == nil && (bytes.Equal(patched, module) || !bytes.Equal(restored, module)) {
			return errors.New("WASM patch did not round-trip")
		}
		return err
	})
	wire := []byte{8, 0x96, 1, 18, 3, 'f', 'o', 'o', 8, 0x81, 0}
	add("Protobuf lossless round trip · 3 fields", func() error {
		d, err := proto.Decode("protobuf", "identity", wire)
		if err != nil {
			return err
		}
		encoded, err := d.Encode()
		if err == nil && !bytes.Equal(wire, encoded) {
			return errors.New("protobuf bytes changed")
		}
		return err
	})
	rec, err := trace.New("bench", trace.TraceFilter{Capacity: 96})
	if err != nil {
		return
	}
	closers = append(closers, rec.Close)
	for i := range 32 {
		at := time.Unix(int64(i+1), 0)
		rec.Record(trace.TraceEvent{At: at, Source: "input", Topic: "input.click"})
		rec.Record(trace.TraceEvent{At: at.Add(time.Millisecond), Source: "graph", Topic: "graph.write", Node: "cdp/000"})
		rec.Record(trace.TraceEvent{At: at.Add(2 * time.Millisecond), Source: "wire", Topic: "wire.protobuf"})
	}
	add("Trace snapshot + correlate · 96 events", func() error {
		snap := rec.Snapshot()
		if len(snap.Spans) != 32 || len(snap.Spans[31].Edges) != 2 {
			return errors.New("trace lost a causal link")
		}
		return nil
	})

	const topic = "bench.update"
	publish := func(_ context.Context, name string, data json.RawMessage) error {
		if name != topic || string(data) != "42" {
			return errors.New("unexpected bus message")
		}
		return nil
	}
	bundle, err := wish.Compile(ctx, wish.Spec{ID: "bench", Target: "local", Action: "bus.publish", Topic: topic, Value: json.RawMessage("42")}, nil)
	if err != nil {
		return
	}
	add("Wish verify + dispatch · in process", func() error { return wish.Verify(ctx, bundle.Manifest, nil, publish) })
	g := graph.NewRegistry(nil)
	closers = append(closers, g.Close)
	server, err := expose.Start(ctx, expose.Config{Graph: g, Publish: publish, Spec: rt.ExposeSpec{Actions: []string{"bus.publish"}, Topics: []string{topic}}})
	if err != nil {
		return
	}
	closers = append(closers, server.Close)
	client := http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	closers = append(closers, func() error { client.CloseIdleConnections(); return nil })
	endpoint, auth := server.URL()+"/bus/publish", "Bearer "+server.Token()
	add("Expose dispatch · loopback HTTP", func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(`{"topic":"bench.update","data":42}`))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		_, readErr := io.Copy(io.Discard, resp.Body)
		err = errors.Join(readErr, resp.Body.Close())
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("expose returned %s", resp.Status)
		}
		return err
	})
	snapshot, _ := json.Marshal(nodes)
	add("Polling baseline · JSON decode + selector", func() error {
		var polled []graph.Node
		if err := json.Unmarshal(snapshot, &polled); err != nil {
			return err
		}
		return selectButtons(polled)
	})
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for i := 0; i < len(img.Pix); i += 4 {
		x, y := i/4%640, i/img.Stride
		p := img.Pix[i : i+4]
		p[0], p[1], p[2], p[3] = byte(x/4), byte(y/2), byte(x/32^y/32), 255
	}
	add("Screenshot baseline · 640 × 360 PNG encode", func() error { return png.Encode(io.Discard, img) })
	return
}
