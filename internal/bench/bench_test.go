package bench

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(key, dir)
	}
	got, err := Run(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	rows := make(map[string]bool)
	for _, line := range strings.Split(got, "\n") {
		if !strings.HasPrefix(line, "| ") || strings.HasPrefix(line, "| ---") || strings.HasPrefix(line, "| Operation") {
			continue
		}
		fields := strings.Split(line, "|")
		if len(fields) != 5 {
			t.Fatalf("malformed row %q", line)
		}
		n, err := strconv.Atoi(strings.TrimSpace(fields[2]))
		if err != nil || n < 1 || n > 1<<20 {
			t.Fatal(line)
		}
		ns, err := strconv.ParseFloat(strings.TrimSpace(fields[3]), 64)
		if err != nil || !(ns > 0) {
			t.Fatal(line)
		}
		rows[strings.TrimSpace(fields[1])] = true
	}
	if len(rows) != 16 {
		t.Fatal(got)
	}
	for _, label := range []string{"Graph selector", "3 mods", "Stack remove + reinstall", "5 mods", "10 mods", "Branch checkout", "Branch diff", "WAL append + recover", "WASM decode", "WASM instrument", "Protobuf", "Trace snapshot", "Expose dispatch", "Wish verify", "Polling baseline", "Screenshot baseline", "ns/op"} {
		if !strings.Contains(got, label) {
			t.Errorf("missing %q", label)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatalf("temporary files: %v, %v", entries, err)
	}
}

func TestRunMedian(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(key, dir)
	}
	for _, runs := range []int{0, -1, 26} {
		if _, err := RunMedian(t.Context(), 1, runs); err == nil {
			t.Fatalf("accepted runs=%d", runs)
		}
	}
	got, err := RunMedian(t.Context(), 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "3-run median") || !strings.Contains(got, "Graph selector") {
		t.Fatalf("unexpected median report: %s", got)
	}
}

func TestMeasurementFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, n := range []int{-1, 0, 100001} {
		if _, err := Run(ctx, n); err == nil {
			t.Fatalf("accepted n=%d", n)
		}
	}
	calls := 0
	fail := errors.New("failed op")
	for _, stop := range []int{1, 2} {
		calls = 0
		if _, _, err := measure(ctx, func() error {
			calls++
			if calls == stop {
				return fail
			}
			return nil
		}, 1); !errors.Is(err, fail) {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	n, elapsed, err := measure(ctx, func() error { calls++; return nil }, 2)
	if err != nil || n < 2 || elapsed <= 0 {
		t.Fatal(n, elapsed, err)
	}
	if _, _, err := measure(ctx, func() error { cancel(); return nil }, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Run(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, _, err := workloads(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestInterruptedWorkloads(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	ops, cleanup, err := workloads(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	for _, op := range ops {
		if strings.HasPrefix(op.name, "Stack ") || strings.HasPrefix(op.name, "Branch checkout") || strings.HasPrefix(op.name, "WAL ") || strings.HasPrefix(op.name, "Expose ") || strings.HasPrefix(op.name, "Wish ") {
			if err := op.run(); err == nil {
				t.Errorf("%s kept running", op.name)
			}
		}
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(key, dir+string(os.PathSeparator)+"missing")
	}
	if _, err := Run(t.Context(), 1); err == nil {
		t.Fatal("invalid temporary directory accepted")
	}
}

func BenchmarkRuntime(b *testing.B) {
	ops, cleanup, err := workloads(b.Context(), b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := cleanup(); err != nil {
			b.Error(err)
		}
	})
	for _, op := range ops {
		b.Run(op.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := op.run(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
