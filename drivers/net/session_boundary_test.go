package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	kit "voodoo/drivers/internal/driverkit"
	"voodoo/internal/vdp"
)

// Exercise the real SDK and the driver's error logger without starting any
// echo fixtures. No request here needs a network adapter or an open port.
func TestDriverSessionBoundary(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "driver.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("build net driver: %v: %s", err, out)
	}
	const session = "fixture-session-identifier"
	const token = "fixture-only-private-credential"
	const marker = "never-print-this-value"
	request := func(id int, method, params string) string {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`, id, method, params)
		return string(binary.LittleEndian.AppendUint32(nil, uint32(len(body)))) + body
	}
	params := fmt.Sprintf(`{"version":1,"session":%q,"token":%q}`, session, token)
	hello := request(1, vdp.MethodHello, params)
	closeFrame := request(3, vdp.MethodClose, "{}")
	for _, tc := range []struct {
		name, wire string
		exit       int
		codes      []int
	}{
		{"valid", hello + closeFrame, 0, []int{0, 0}},
		{"foreign-session", request(1, vdp.MethodHello, strings.Replace(params, session, marker, 1)) + hello, 1, []int{-32001}},
		{"foreign-token", request(1, vdp.MethodHello, strings.Replace(params, token, marker, 1)) + hello, 1, []int{-32001}},
		{"unknown-member", request(1, vdp.MethodHello, params[:len(params)-1]+`,"extra":"`+marker+`"}`), 1, []int{-32001}},
		{"wrong-case", request(1, vdp.MethodHello, strings.Replace(params, "session\"", "Session\"", 1)), 1, []int{-32001}},
		{"duplicate", request(1, vdp.MethodHello, params[:len(params)-1]+`,"\u0074oken":"`+marker+`"}`), 1, nil},
		{"truncated", hello[:len(hello)-1], 1, nil},
		{"duplicate-nested", hello + request(2, vdp.MethodSubscribe, `{"id":"s","filter":{"selector":{"css":"*","\u0063ss":"`+marker+`"}}}`), 1, []int{0}},
		{"unexpected-type", hello + request(2, vdp.MethodSubscribe, `{"id":"s","filter":{"selector":{"css":["`+marker+`"]}}}`) + closeFrame, 0, []int{0, -32602, 0}},
		{"invalid-selector", hello + request(2, vdp.MethodSubscribe, `{"id":"s","filter":{"selector":{"css":"[`+marker+`"}}}`) + closeFrame, 0, []int{0, -32602, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe)
			cmd.Env = append(kit.ChildEnv(cmd.Environ()), "VOODOO_VDP_SESSION="+session, "VOODOO_VDP_TOKEN="+token)
			var out, logs bytes.Buffer
			cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(tc.wire), &out, &logs
			err := cmd.Run()
			if ctx.Err() != nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.exit || (err != nil) != (tc.exit != 0) {
				t.Fatalf("expected driver exit %d, got %v", tc.exit, err)
			}
			if (logs.Len() != 0) != (tc.exit != 0) {
				t.Fatal("unexpected stderr presence")
			}
			for _, private := range []string{session, token, marker} {
				if bytes.Contains(out.Bytes(), []byte(private)) || bytes.Contains(logs.Bytes(), []byte(private)) {
					t.Fatal("credential or untrusted field escaped into a reply or log")
				}
			}
			for i, code := range tc.codes {
				frame, err := vdp.ReadFrame(&out)
				if err != nil || (frame.Error != nil) != (code != 0) || frame.Error != nil && frame.Error.Code != code {
					t.Fatalf("reply %d did not match code %d: %v", i, code, err)
				}
			}
			if out.Len() != 0 {
				t.Fatalf("%d extra reply bytes", out.Len())
			}
		})
	}
}
