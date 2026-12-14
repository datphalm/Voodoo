//go:build windows

package coop

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"voodoo/internal/relay"
	"voodoo/internal/runtime"
)

func powershellBin() string {
	if path, err := exec.LookPath("pwsh"); err == nil {
		return path
	}
	if path, err := exec.LookPath("powershell.exe"); err == nil {
		return path
	}
	return "powershell"
}

func TestLauncherPeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	secret := rand.Text() + rand.Text()
	room, err := relay.Listen(relay.Config{Token: secret})
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	code := relay.NewCode()
	token := relay.RoomToken(secret, code)
	primary, err := relay.Join(ctx, room.URL(), code, token)
	if err != nil {
		t.Fatal(err)
	}
	defer primary.Close()
	if err := runtime.VerifyLock("../../mods/notepad-multiplayer"); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../scripts/demos/demo-notepad-coop.ps1")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(script), "\r\n", "\n")
	segment := func(start, end string) string {
		t.Helper()
		_, body, ok := strings.Cut(source, start)
		if !ok {
			t.Fatal("missing", start)
		}
		body, _, ok = strings.Cut(body, end)
		if !ok {
			t.Fatal("missing", end)
		}
		return start + body
	}
	// Execute the actual launcher's remote peer without opening a desktop app.
	body := "$ErrorActionPreference='Stop'\n$Seconds=2\n$roomInfo=$env:NOTE_ROOM | ConvertFrom-Json\n" + segment("function Send-NoteFrame", "$mod =") + segment("$note = @(", "$pad = ") + segment("if ($roomInfo.url", "    }\n    $status =") + "$peer.Dispose()\n$deadline.Dispose()\n"
	file := filepath.Join(t.TempDir(), "peer.ps1")
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	invitation, _ := json.Marshal(map[string]string{"url": room.URL(), "code": code, "roomToken": token})
	cmd := exec.CommandContext(ctx, powershellBin(), "-NoProfile", "-NonInteractive", "-File", file)
	cmd.Env = append(os.Environ(), "NOTE_ROOM="+string(invitation))
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
		if t.Failed() {
			t.Log(output.String())
		}
	}()
	note := "FIELD NOTES     /     FRIDAY\r\n\r\n01   Record the opening shot\r\n02   Check the room mix\r\n03   Pick a closing line\r\n\r\nMira  /  joining the edit…"
	count := 0
	for {
		f, err := primary.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if f.Type == "join" {
			packet, _ := json.Marshal(map[string]string{"hash": digest(note), "text": note})
			if err := primary.SendTo(ctx, f.PeerID, "note.state", packet); err != nil {
				t.Fatal(err)
			}
		}
		if f.Event == "note.cursor" {
			count++
		}
		if f.Event == "note.edit" {
			var msg edit
			if json.Unmarshal(f.Data, &msg) != nil || msg.Text == nil || msg.Base != digest(note) || !strings.Contains(*msg.Text, "The runtime is yours.") {
				t.Fatal("unexpected edit")
			}
			ack, _ := json.Marshal(map[string]string{"hash": digest(*msg.Text)})
			if err := primary.SendTo(ctx, f.From, "note.ack", ack); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if count < 2 {
		t.Fatalf("expected moving cursor, got %d frames", count)
	}
	t.Logf("real PowerShell peer sent %d cursor frames before its acknowledged edit", count)
}
