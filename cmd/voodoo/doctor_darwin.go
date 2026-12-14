package main

import (
	"bytes"
	"context"
	"os/exec"
	"time"
)

func platformChecks(ctx context.Context) []check {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Use the same JXA host as the AX adapter. AXIsProcessTrusted is
	// non-prompting and does not inspect windows or request Automation.
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e",
		"ObjC.import('ApplicationServices'); $.AXIsProcessTrusted()").Output()
	access := check{"AX", "ok", "Accessibility trust reported by osascript. Automation is app-specific.", ""}
	if err != nil || !bytes.Equal(bytes.TrimSpace(out), []byte("true")) {
		access = check{"AX", "warn", "Accessibility trust unconfirmed", "Check Accessibility and Automation for your terminal in System Settings > Privacy & Security."}
	}
	return []check{access, windowsOnly()}
}
