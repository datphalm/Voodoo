// Package driverkit shares only session and fixture plumbing between the four
// standalone programs. Each driver selects and owns its own child executables.
package driverkit

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	json "encoding/json/v2"
	sdk "voodoo/sdk/vdp/go"
)

// FixtureDir is fixed relative to the trusted driver, never supplied over VDP.
func FixtureDir() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "testdata", "fixture"), nil
}

// Child exchanges one line per request, on the SDK dispatch thread only.
type Child struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Scanner
}

// ChildEnv supplies runtime discovery, temporary storage and explicitly
// selected Vulkan layers. Fixtures and shader compilers need no authority
// from the parent session or the developer's unrelated tools.
func ChildEnv(env []string) []string {
	clean := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR",
			"USERPROFILE", "HOME", "LOCALAPPDATA", "APPDATA", "PROGRAMDATA",
			"PROGRAMFILES", "PROGRAMFILES(X86)", "COMMONPROGRAMFILES", "SYSTEMDRIVE",
			"PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS", "LANG", "LC_ALL",
			"JAVA_HOME", "DOTNET_ROOT", "VULKAN_SDK", "GORACE",
			"VK_LAYER_PATH", "VK_INSTANCE_LAYERS", "VK_IMPLICIT_LAYER_PATH":
			clean = append(clean, kv)
		}
	}
	return clean
}

func Launch(cmd *exec.Cmd) (*Child, error) {
	return LaunchWithLayer(cmd, "")
}

// LaunchWithLayer adds only explicitly inherited pipe handles for the
// process-local Vulkan layer. Never inherit a caller-supplied channel.
func LaunchWithLayer(cmd *exec.Cmd, handles string) (*Child, error) {
	cmd.Env = ChildEnv(cmd.Environ())
	if handles != "" {
		cmd.Env = append(cmd.Env, "VOODOO_VK_PIPES="+handles)
	}
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 4096), sdk.MaxFrame)
	return &Child{cmd, in, scan}, nil
}

func (c *Child) PID() int { return c.cmd.Process.Pid }

// Call rejects embedded delimiters. A timeout or corrupt reply invalidates
// the channel permanently so the next call cannot consume a stale response.
func (c *Child) Call(line string) (Object, error) {
	if line == "" || len(line) >= sdk.MaxFrame || strings.ContainsAny(line, "\x00\r\n") {
		return nil, sdk.Invalid
	}
	if c == nil || c.in == nil {
		return nil, io.ErrClosedPipe
	}
	p := c.cmd.Process
	timer := time.AfterFunc(4500*time.Millisecond, func() { _ = p.Kill() })
	defer timer.Stop()
	var reply Object
	_, err := io.WriteString(c.in, line+"\n")
	if err == nil {
		if c.out.Scan() {
			err = json.Unmarshal(c.out.Bytes(), &reply)
			if err == nil && reply == nil {
				err = errors.New("empty fixture response")
			}
		} else {
			err = c.out.Err()
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
		}
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("fixture %d: %w", p.Pid, err), c.Close())
	}
	if msg, ok := reply["error"]; ok {
		return nil, fmt.Errorf("fixture %d: %v", p.Pid, msg)
	}
	return reply, nil
}

// Close allows normal EOF cleanup first. Wait also runs on the kill path.
func (c *Child) Close() error {
	if c == nil || c.in == nil {
		return nil
	}
	p := c.cmd.Process
	timer := time.AfterFunc(1500*time.Millisecond, func() { _ = p.Kill() })
	defer timer.Stop()
	err := c.in.Close()
	c.in = nil
	return errors.Join(err, c.cmd.Wait())
}
