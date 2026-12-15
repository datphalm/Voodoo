//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	kit "voodoo/drivers/internal/driverkit"
)

func (d *graphics) launchPreview(dir string) (*kit.Child, *previewLayer, error) {
	path, err := d.launch.Pin(".exe")
	if err != nil {
		return nil, nil, err
	}
	if err = d.launch.PinCompanions(dir, "VK_LAYER_VOODOO_live.dll", "VK_LAYER_VOODOO_live.json"); err != nil {
		return nil, nil, err
	}
	if err = d.launch.PinCompanions(filepath.Dir(path), "preview.vert.spv", "preview.frag.spv"); err != nil {
		return nil, nil, err
	}
	in, send, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer in.Close()
	recv, out, err := os.Pipe()
	if err != nil {
		send.Close()
		return nil, nil, err
	}
	defer out.Close()
	p := &previewLayer{request: send, response: recv, states: []previewState{{}}}
	cmd := exec.Command(path)
	cmd.Dir = filepath.Dir(path)
	cmd.Env = layerEnvironment(cmd.Environ(), dir, true)
	cmd.Env = append(cmd.Env, "VK_IMPLICIT_LAYER_PATH="+dir)
	handles := []syscall.Handle{syscall.Handle(in.Fd()), syscall.Handle(out.Fd())}
	for _, h := range handles {
		if err := syscall.SetHandleInformation(h, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
			p.close()
			return nil, nil, err
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: handles, HideWindow: true}
	child, err := kit.LaunchWithLayer(cmd, fmt.Sprintf("%d %d", handles[0], handles[1]))
	if err != nil {
		p.close()
		return nil, nil, err
	}
	return child, p, nil
}
