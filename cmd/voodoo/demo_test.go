package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/target"
)

func TestDemo(t *testing.T) {
	isolateCLI(t)
	code, stdout, stderr := cliResult(t, "demo")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Rule on      frame.tick  ->  frame.slow") ||
		!strings.Contains(stdout, "After undo   frame.tick  ->  quiet") {
		t.Fatalf("demo returned %d, %q, %q", code, stdout, stderr)
	}
	for _, tc := range []struct{ sample, budget, want int }{
		{1, 1, 1}, {15, 16, 0}, {16, 16, 1}, {17, 16, 1}, {64, 64, 1}, {1, 64, 0},
	} {
		code, out, diagnostic := cliResult(t, "demo", "--json", fmt.Sprintf("--budget=%d", tc.budget), "--sample", fmt.Sprint(tc.sample))
		var got demoReport
		if code != 0 || diagnostic != "" || json.Unmarshal([]byte(out), &got) != nil ||
			got != (demoReport{Sample: tc.sample, Budget: tc.budget, Active: tc.want}) {
			t.Fatalf("%v returned %d, %q, %q", tc, code, out, diagnostic)
		}
	}
	for _, args := range [][]string{{"--out="}, {"--out", " "}, {"--sample", "-1"}, {"--budget", "65"}, {"--sample=0"}, {"--budget=1.5"}, {"--oops"}, {"extra"}} {
		if code, out, diagnostic := cliResult(t, append([]string{"demo"}, args...)...); code == 0 || out != "" || diagnostic == "" {
			t.Fatalf("%v returned %d, %q, %q", args, code, out, diagnostic)
		}
	}
	if _, err := os.Stat(target.DataDir()); !os.IsNotExist(err) {
		t.Error("demo created session state")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runDemo(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled demo returned %v", err)
	}
}

func TestDemoExport(t *testing.T) {
	isolateCLI(t)
	dir := filepath.Join(t.TempDir(), "my-frame-budget")
	code, out, diagnostic := cliResult(t, "demo", "--budget", "22", "--out", dir, "--json")
	var got demoReport
	if code != 0 || diagnostic != "" || json.Unmarshal([]byte(out), &got) != nil || got.Package == nil ||
		got.Package.ID != "frame-budget" || strings.Join(got.Package.Capabilities.Requested, ",") != "bus" || got.Package.SHA256 == "" {
		t.Fatalf("export returned %d, %q, %q", code, out, diagnostic)
	}
	if code, out, err := cliResult(t, "verify", dir); code != 0 || err != "" || !strings.Contains(out, got.Package.SHA256) {
		t.Fatalf("verify returned %d, %q, %q", code, out, err)
	}
	if code, _, _ := cliResult(t, "demo", "--budget", "5", "--out", dir); code == 0 {
		t.Error("overwrote package")
	}
	data, err := os.ReadFile(filepath.Join(dir, "mod.toml"))
	if err != nil || string(data) != fmt.Sprintf(frameRule, 22) {
		t.Fatalf("wrong manifest %s, %v", data, err)
	}
}
