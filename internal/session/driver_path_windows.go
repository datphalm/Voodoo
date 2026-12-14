//go:build windows

package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// trustedDriver resolves a fixed provider name in a host-selected bundle.
// Hold non-delete-sharing handles on every component through startup. Open
// reparse points themselves so junctions cannot redirect the trust root.
func trustedDriver(id, backend string) (string, func(), error) {
	switch id {
	case "native", "gfx", "vm", "net":
	default:
		return "", nil, errors.New("unknown local driver")
	}
	base, configured := os.LookupEnv("VOODOO_DRIVER_DIR")
	if !configured {
		exe, err := os.Executable()
		if err != nil {
			return "", nil, err
		}
		base = filepath.Dir(exe)
	}
	if !filepath.IsAbs(base) || len(filepath.VolumeName(base)) != 2 || strings.Contains(base[2:], ":") {
		return "", nil, errors.New("expected an absolute local VOODOO_DRIVER_DIR")
	}
	base = filepath.Clean(base)
	var handles []syscall.Handle
	release := func() {
		for _, h := range handles {
			_ = syscall.CloseHandle(h)
		}
	}
	pin := func(path string, directory bool) error {
		name, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		share := uint32(syscall.FILE_SHARE_READ)
		flags := uint32(syscall.FILE_FLAG_OPEN_REPARSE_POINT)
		if directory {
			flags |= syscall.FILE_FLAG_BACKUP_SEMANTICS
			share |= syscall.FILE_SHARE_WRITE
		}
		h, err := syscall.CreateFile(name, syscall.GENERIC_READ, share, nil, syscall.OPEN_EXISTING, flags, 0)
		if err != nil {
			return &os.PathError{Op: "open driver bundle", Path: path, Err: err}
		}
		handles = append(handles, h)
		var info syscall.ByHandleFileInformation
		if err = syscall.GetFileInformationByHandle(h, &info); err != nil {
			return err
		}
		if info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory ||
			!directory && info.NumberOfLinks != 1 {
			return fmt.Errorf("unexpected file type or link in trusted driver bundle: %s", path)
		}
		return nil
	}
	root := base[:3]
	for component := range strings.SplitSeq(base[3:], string(filepath.Separator)) {
		if component != "" {
			root = filepath.Join(root, component)
			if err := pin(root, true); err != nil {
				release()
				return "", nil, err
			}
		}
	}
	sub := filepath.Join(root, id)
	if err := pin(sub, true); err == nil {
		root = sub
	} else if !errors.Is(err, os.ErrNotExist) {
		release()
		return "", nil, err
	}
	path := filepath.Join(root, "voodoo-driver-"+id+".exe")
	if err := pin(path, false); err != nil {
		release()
		return "", nil, err
	}
	if err := pinDriverFixtures(root, backend, pin); err != nil {
		release()
		return "", nil, err
	}
	return path, release, nil
}

// Fixture children and runtime libraries are direct children of the same
// bundle. A link there would defeat pinning the driver executable alone.
func pinDriverFixtures(root, backend string, pin func(string, bool) error) error {
	for _, dir := range []string{"testdata", "fixture"} {
		root = filepath.Join(root, dir)
		if err := pin(root, true); err != nil {
			return err
		}
	}
	// Backend was validated by modpkg.LocalDriverBackend. Ignore unrelated
	// backend builds and transient test trees sharing the installation.
	var files []string
	switch backend {
	case "native", "dx11", "opengl", "unity", "unreal":
		files = []string{backend + "-fixture.exe"}
	case "vulkan":
		files = []string{"vulkan-fixture.exe", "VK_LAYER_VOODOO_live.dll", "VK_LAYER_VOODOO_live.json", "vk.vert.spv", "vk.frag.spv"}
	case "jvm":
		files = []string{"Fixture.class", "Fixture$Player.class", "jvm-agent.dll"}
	case "python":
		files = []string{"python_fixture.py", "python-adapter.dll"}
	case "dotnet":
		files = []string{"dotnet-fixture.dll", "dotnet-fixture.runtimeconfig.json"}
	case "net":
		files = []string{"server-fixture.exe", "schannel-fixture.exe", "openssl-fixture.exe"}
	default:
		return errors.New("unknown local driver backend")
	}
	for _, file := range files {
		if err := pin(filepath.Join(root, file), false); err != nil {
			return err
		}
	}
	return nil
}
