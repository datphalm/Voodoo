//go:build windows && amd64 && voodoo_stress

package sidecar_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"voodoo/internal/session"
	"voodoo/internal/sidecar"
)

// A transport may start a second connection and then reuse its first one.
// Keep the speculative connection open with no request until shutdown.
func TestFaultControlIdleShutdown(t *testing.T) {
	sc := faultControlHost(t)
	info := sc.Info()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp4", info.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// A completed request on another connection puts the first handshake
	// ahead of an observed accept without polling or delaying the caller.
	data, err := sidecar.Call(ctx, &info, "vdp.list", session.Request{Target: "local"})
	if err != nil || strings.TrimSpace(string(data)) != "[]" {
		t.Fatalf("control readiness: %q %v", data, err)
	}
	if err := sc.Close(); err != nil {
		t.Errorf("idle connection blocked shutdown: %v", err)
	}
	select {
	case <-sc.Done():
	default:
		t.Fatal("close did not signal completion")
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if n, err := conn.Read(b[:]); n != 0 || !(errors.Is(err, io.EOF) || errors.Is(err, syscall.WSAECONNRESET)) {
		t.Fatalf("speculative connection still readable or stuck: n=%d err=%v", n, err)
	}
}

// A fully consumed 413 must not prevent a clean immediate shutdown.
// Keep this case independent of the duration of other socket tests.
func TestFaultControlOversizeShutdown(t *testing.T) {
	sc := faultControlHost(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	body := faultControlList + strings.Repeat(" ", (32<<20)+1-len(faultControlList))
	rejectFaultBody(t, ctx, sc.Info(), body, http.StatusRequestEntityTooLarge)
	t.Log("read complete HTTP 413 for authenticated 32 MiB + 1 body")
	// faultControlHost cleanup checks Close synchronously.
}
