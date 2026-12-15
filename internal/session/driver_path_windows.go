//go:build windows

package session

import (
	"errors"
	"os"
	"path/filepath"

	"voodoo/internal/filepin"
)

// CheckLocalDriver tests the same bundle components as recipe startup, without
// starting a process. It grants no authority to a later launch, which re-pins
// everything independently.
func CheckLocalDriver(id, backend string) error {
	_, release, err := trustedDriver(id, backend)
	if err == nil {
		release()
	}
	return err
}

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
	var pins filepin.Set
	release := func() { _ = pins.Close() }
	root := filepath.Clean(base)
	if err := pins.Dir(base); err != nil {
		release()
		return "", nil, err
	}
	pin := pins.Open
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
	case "native", "dx11", "dx12", "opengl", "unity", "unreal":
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
