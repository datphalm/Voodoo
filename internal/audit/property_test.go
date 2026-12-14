package audit_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"voodoo/internal/branch"
	"voodoo/internal/diff"
	"voodoo/internal/journal"
	"voodoo/internal/platform/dbuswire"
	"voodoo/internal/proto"
	rt "voodoo/internal/runtime"
	"voodoo/internal/wasm"
)

const trials = 1000

func stream(seed int) *rand.Rand {
	return rand.New(rand.NewPCG(0x766f6f646f6f, uint64(seed)))
}

func TestStackConservation(t *testing.T) {
	ctx := t.Context()
	for seed := range trials {
		r := stream(seed)
		mods := make([]rt.ModMeta, 3+r.IntN(8))
		for i := range mods {
			mods[i] = rt.ModMeta{ID: fmt.Sprintf("m%d", i), Priority: int32(r.IntN(7) - 3), Schema: 3, Capabilities: []string{"dom"}}
		}
		slices.SortFunc(mods, func(a, b rt.ModMeta) int {
			if a.Priority != b.Priority {
				return int(a.Priority - b.Priority)
			}
			return int(a.ID[1]) - int(b.ID[1])
		})
		// A fresh installation omits the victim and uses a different order.
		skip := 1 + r.IntN(len(mods)-2)
		var want []byte
		for i, m := range mods {
			if i != skip {
				want = append(want, m.ID[1])
			}
		}
		var states [2][]byte
		for pass := range states {
			live := 0
			s := rt.New(ctx, rt.Host{})
			for _, i := range r.Perm(len(mods)) {
				if pass == 1 && i == skip {
					continue
				}
				m := mods[i]
				err := s.Install(ctx, rt.Manifest{Mod: m}, rt.Hook{
					Target:    "pipe",
					Transform: func(_ context.Context, b []byte) ([]byte, error) { return append(b, m.ID[1]), nil },
					Install: func(context.Context) (rt.Undo, error) {
						live++
						return func(context.Context) error { live--; return nil }, nil
					},
				})
				if err != nil {
					t.Fatalf("seed=%d install %s: %v", seed, m.ID, err)
				}
			}
			if pass == 0 {
				if err := s.UndoMod(mods[skip].ID); err != nil {
					t.Fatalf("seed=%d remove %d: %v", seed, skip, err)
				}
			}
			got, err := s.Transform(ctx, "pipe", nil)
			if err != nil || !bytes.Equal(got, want) || live != len(want) {
				t.Fatalf("seed=%d pass=%d state=%q want=%q live=%d: %v", seed, pass, got, want, live, err)
			}
			states[pass] = got
			for _, i := range r.Perm(len(mods)) {
				if i != skip {
					if err := s.UndoMod(mods[i].ID); err != nil {
						t.Fatalf("seed=%d drain: %v", seed, err)
					}
				}
			}
			if err := s.Close(); err != nil || live != 0 {
				t.Fatalf("seed=%d residual=%d: %v", seed, live, err)
			}
		}
		if !bytes.Equal(states[0], states[1]) {
			t.Fatalf("seed=%d surgical removal changed state", seed)
		}
	}
}

func TestBranchConservation(t *testing.T) {
	ctx := t.Context()
	for seed := range trials {
		r := stream(seed)
		// The reference history is a vector of independent full values per branch.
		values := [][]string{{"0"}}
		names := []string{"main"}
		head := func(i int) string { return values[i][len(values[i])-1] }
		current := 0
		live, want := "0", "0"
		d, err := branch.New(ctx, branch.Hooks{
			Capture: func(context.Context) (diff.Snapshot, error) {
				return diff.Snapshot{diff.Globals: {"value": json.RawMessage(live)}}, nil
			},
			Restore: func(_ context.Context, s diff.Snapshot) error { live = string(s[diff.Globals]["value"]); return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		save := func() {
			if want != head(current) {
				values[current] = append(values[current], want)
			}
		}
		for step := range 1000 {
			pick := r.IntN(len(names))
			op := r.IntN(16)
			switch {
			case op == 0 && len(names) < 64:
				save()
				current = len(names)
				values = append(values, []string{want})
				names = append(names, "b"+strconv.Itoa(current))
				err = d.Fork(ctx, names[current])
			case op < 4:
				if pick != current {
					save()
					current = pick
					want = head(pick)
				}
				err = d.Checkout(ctx, names[pick])
			case op < 9:
				want = strconv.FormatUint(r.Uint64(), 10)
				if op == 4 {
					want = "null"
				}
				live = want
			case op < 11:
				save()
				err = d.Checkpoint(ctx)
			case op < 14:
				h := values[current]
				if want == head(current) && len(h) > 1 {
					values[current] = h[:len(h)-1]
				}
				want = head(current)
				err = d.Rewind(ctx)
			default:
				var changes []diff.Change
				changes, err = d.Diff(names[current], names[pick])
				a, b := head(current), head(pick)
				if (a == b && len(changes) != 0) || (a != b && (len(changes) != 1 || changes[0].Layer != diff.Globals || changes[0].Key != "value" || string(changes[0].Before) != a || string(changes[0].After) != b)) {
					t.Fatalf("seed=%d step=%d diff %s -> %s: %v", seed, step, a, b, changes)
				}
			}
			if err != nil || live != want || d.Current() != names[current] {
				t.Fatalf("seed=%d step=%d op=%d got=%s@%s want=%s@%s: %v", seed, step, op, live, d.Current(), want, names[current], err)
			}
		}
		for i, name := range names {
			s, err := d.Snapshot(name)
			if err != nil || string(s[diff.Globals]["value"]) != head(i) {
				t.Fatalf("seed=%d ghost write on %s: %v", seed, name, err)
			}
		}
	}
}

func TestWALCrashConservation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	log := filepath.Join(dir, "journal.jsonl")
	store := journal.WALStore{Dir: dir}
	for seed := range trials {
		r := stream(seed)
		check := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatalf("seed=%d: %v", seed, err)
			}
		}
		paths := make([]string, 2+r.IntN(5))
		ids := make([]string, len(paths))
		released := make([]bool, len(paths))
		for i := range paths {
			paths[i] = filepath.Join(dir, "owned-"+strconv.Itoa(i))
			check(os.WriteFile(paths[i], []byte(strconv.Itoa(seed)), 0600))
			id, err := store.TrackFile(ctx, []string{"lock", "temp"}[r.IntN(2)], paths[i])
			check(err)
			ids[i] = id
		}
		order := r.Perm(len(paths))
		n := r.IntN(len(paths))
		for _, i := range order[:n] {
			check(store.Release(ctx, ids[i]))
			released[i] = true
		}
		// Tear an authentic release mid-write. The prior committed claim still owns the file.
		before, err := os.Stat(log)
		check(err)
		check(store.Release(ctx, ids[order[n]]))
		after, err := os.Stat(log)
		check(err)
		cut := before.Size() + 1 + r.Int64N(after.Size()-before.Size()-2)
		check(os.Truncate(log, cut))
		if seed%2 == 0 {
			// A valid append after a crash must never coalesce with the damaged line.
			check(store.Claim(ctx, journal.ResourceClaim{ID: "discard", Kind: "probe"}))
			check(store.Release(ctx, "discard"))
		}
		report, err := store.Recover(ctx)
		check(err)
		if report.Corrupt != 1 || len(report.Recovered) != len(paths)-n || len(report.Failed) != 0 {
			t.Fatalf("seed=%d offset=%d released=%d: %+v", seed, cut, n, report)
		}
		for i, path := range paths {
			b, err := os.ReadFile(path)
			if released[i] {
				if err != nil || string(b) != strconv.Itoa(seed) {
					t.Fatalf("seed=%d removed unowned file %d", seed, i)
				}
				check(os.Remove(path))
			} else if !errors.Is(err, os.ErrNotExist) || !slices.Contains(report.Recovered, ids[i]) {
				t.Fatalf("seed=%d missed orphan %d: %v", seed, i, err)
			}
		}
		again, err := store.Recover(ctx)
		check(err)
		if len(again.Recovered) != 0 || again.Corrupt != 0 || len(again.Failed) != 0 {
			t.Fatalf("seed=%d second recovery: %+v", seed, again)
		}
	}
}

func TestBinaryConservation(t *testing.T) {
	for seed := range trials {
		r := stream(seed)
		payload := make([]byte, r.IntN(513))
		for i := range payload {
			payload[i] = byte(r.Uint32())
		}
		check := func(name string, err error) {
			t.Helper()
			if err != nil {
				t.Fatalf("seed=%d codec=%s: %v", seed, name, err)
			}
		}
		p := binary.AppendUvarint([]byte{8}, r.Uint64())
		p = append(p, 8, 0x81, 0, 18)
		p = binary.AppendUvarint(p, uint64(len(payload)))
		p = append(p, payload...)
		p = binary.LittleEndian.AppendUint32(append(p, 29), r.Uint32())
		p = binary.LittleEndian.AppendUint64(append(p, 33), r.Uint64())
		m := binary.BigEndian.AppendUint64([]byte{0x93, 0xcf}, r.Uint64())
		m = binary.BigEndian.AppendUint64(append(m, 0xcb), r.Uint64())
		m = binary.BigEndian.AppendUint16(append(m, 0xc5), uint16(len(payload)))
		m = append(m, payload...)
		for _, wire := range []struct {
			name  string
			frame []byte
		}{{"protobuf", p}, {"msgpack", m}} {
			orig := bytes.Clone(wire.frame)
			doc, err := proto.Decode(wire.name, "identity", wire.frame)
			check(wire.name, err)
			b, err := doc.Encode()
			check(wire.name, err)
			if !bytes.Equal(b, orig) || !bytes.Equal(wire.frame, orig) {
				t.Fatalf("seed=%d %s bytes changed", seed, wire.name)
			}
		}
		src := binary.AppendUvarint([]byte{0, 'a', 's', 'm', 1, 0, 0, 0, 0}, uint64(2+len(payload)))
		src = append(src, 1, 'x')
		src = append(src, payload...)
		src = append(src, 1, 4, 1, 0x60, 0, 0, 3, 2, 1, 0, 10, 4, 1, 2, 0, 11)
		orig := bytes.Clone(src)
		mod, err := wasm.Decode(src)
		check("wasm", err)
		if !bytes.Equal(mod.Encode(), orig) {
			t.Fatalf("seed=%d WASM framing changed", seed)
		}
		patched, undo, err := wasm.Rewrite(src, wasm.Options{CountAll: true})
		check("WASM rewrite", err)
		restored, err := undo.Restore(patched)
		check("WASM rollback", err)
		if bytes.Equal(patched, orig) || !bytes.Equal(restored, orig) || !bytes.Equal(src, orig) {
			t.Fatalf("seed=%d invalid WASM rollback", seed)
		}
		call, err := dbuswire.NewCall(r.Uint32()|1, ":1.2", "/org/a11y/atspi/accessible/root", "org.freedesktop.DBus.Properties", "Get", "org.a11y.atspi.Accessible", fmt.Sprintf("Nốt%X", payload))
		check("D-Bus call", err)
		frame, err := call.MarshalBinary()
		check("D-Bus frame", err)
		parsed, err := dbuswire.Parse(bytes.Clone(frame))
		check("D-Bus parse", err)
		round, err := parsed.MarshalBinary()
		check("D-Bus encode", err)
		if !bytes.Equal(frame, round) {
			t.Fatalf("seed=%d D-Bus bytes changed", seed)
		}
	}
}
