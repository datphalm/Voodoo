package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"voodoo/internal/drivers/audio"
	"voodoo/internal/session"
	"voodoo/internal/uia"
)

func platformChecks(ctx context.Context) []check {
	automation := check{"UIA", "ok", "Automation provider initialized", ""}
	if p, err := uia.New(ctx, uia.Options{}); err != nil || p.Close() != nil {
		automation = check{"UIA", "warn", "Automation provider unavailable", "Run in an interactive Windows desktop at the same privilege level as the target."}
	}
	sound := check{"WASAPI", "ok", "Audio device enumerator initialized", ""}
	if p, err := audio.New(audio.Config{}); err != nil || p.Close() != nil {
		sound = check{"WASAPI", "warn", "Audio device enumerator unavailable", "Check the Windows Audio service and output device settings."}
	}
	composition := check{"DWM", "warn", "Desktop composition unavailable", "Use Window Portal in an interactive Windows desktop session."}
	var enabled int32
	dwm := filepath.Join(systemFolder(), "dwmapi.dll")
	proc := syscall.NewLazyDLL(dwm).NewProc("DwmIsCompositionEnabled")
	if filepath.IsAbs(dwm) && proc.Find() == nil {
		hr, _, _ := proc.Call(uintptr(unsafe.Pointer(&enabled)))
		if int32(hr) >= 0 && enabled != 0 {
			composition = check{"DWM", "ok", "Desktop composition enabled", ""}
		}
	}
	return []check{automation, composition, sound}
}

// Resolve DLLs through Windows itself. A caller can override SystemRoot and
// LOCALAPPDATA, including when isolating a sidecar's data for a test.
func systemFolder() string {
	var path [syscall.MAX_PATH]uint16
	get := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")
	n, _, _ := get.Call(uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	if n == 0 || n >= uintptr(len(path)) {
		return ""
	}
	return syscall.UTF16ToString(path[:n])
}

func pythonFiles(system string) bool {
	if !localPath(system) {
		return false
	}
	get := syscall.NewLazyDLL(filepath.Join(system, "shell32.dll")).NewProc("SHGetFolderPathW")
	if get.Find() != nil {
		return false
	}
	const localAppData = 0x001c
	var path [syscall.MAX_PATH]uint16
	hr, _, _ := get.Call(0, localAppData, 0, 0, uintptr(unsafe.Pointer(&path[0])))
	dir := filepath.Join(syscall.UTF16ToString(path[:]), "Programs", "Python", "Python314")
	return hr == 0 && runtimeFiles(dir, "python.exe", "python314.dll", "include/Python.h")
}

func runtimeFiles(dir string, names ...string) bool {
	if !localPath(dir) {
		return false
	}
	for _, name := range names {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
	}
	return true
}

func coreCLRFiles(dir string) bool {
	if !runtimeFiles(dir, "dotnet.exe") {
		return false
	}
	shared := filepath.Join(dir, "shared", "Microsoft.NETCore.App")
	versions, _ := os.ReadDir(shared)
	for _, entry := range versions {
		v := entry.Name()
		if entry.IsDir() && (strings.HasPrefix(v, "8.0.") || strings.HasPrefix(v, "10.0.")) &&
			runtimeFiles(filepath.Join(shared, v), "coreclr.dll", "System.Private.CoreLib.dll") {
			return true
		}
	}
	return false
}

func fixtureChecks() []check {
	if runtime.GOARCH != "amd64" {
		return []check{fixturePlatform()}
	}
	const msys = "C:/msys64/ucrt64"
	system := systemFolder()
	glslc := runtimeFiles(os.Getenv("VULKAN_SDK"), "Bin/glslc.exe") || runtimeFiles(msys, "bin/glslc.exe")
	checks := []check{
		optionalFiles("MSYS2 UCRT64", runtimeFiles(msys, "bin/gcc.exe", "bin/g++.exe", "bin/objdump.exe"), "Install the UCRT64 GCC and binutils packages."),
		optionalFiles("OpenSSL 3", runtimeFiles(msys, "bin/libssl-3-x64.dll", "bin/libcrypto-3-x64.dll", "include/openssl/ssl.h"), "Install the UCRT64 OpenSSL development package."),
		optionalFiles("DirectX WARP", runtimeFiles(system, "d3d11.dll", "d3d12.dll", "dxgi.dll", "d3dcompiler_47.dll", "d3d10warp.dll"), "Check Windows DirectX runtime files."),
		optionalFiles("OpenGL", runtimeFiles(system, "opengl32.dll"), "Check the Windows OpenGL loader."),
		optionalFiles("Vulkan", glslc && runtimeFiles(system, "vulkan-1.dll"), "Check the Vulkan loader and glslc in VULKAN_SDK or UCRT64."),
		optionalFiles("JVM", runtimeFiles(os.Getenv("JAVA_HOME"), "bin/java.exe", "bin/javac.exe", "include/jvmti.h", "include/jni.h", "include/win32/jni_md.h"), "Point JAVA_HOME at a JDK 17 or newer with JVMTI headers."),
		optionalFiles("CPython 3.14", pythonFiles(system), "Install the per-user CPython 3.14 runtime and headers."),
		optionalFiles("CoreCLR", coreCLRFiles(filepath.Join(os.Getenv("ProgramFiles"), "dotnet")), "Install .NET 8 or 10 for Windows x64."),
	}
	for _, group := range []struct {
		id       string
		backends []string
	}{
		{"native", []string{"native"}},
		{"gfx", []string{"dx11", "dx12", "opengl", "vulkan"}},
		{"vm", []string{"jvm", "python", "dotnet", "unreal", "unity"}},
		{"net", []string{"net"}},
	} {
		var missing []string
		for _, backend := range group.backends {
			if session.CheckLocalDriver(group.id, backend) != nil {
				missing = append(missing, backend)
			}
		}
		c := check{"Fixture " + group.id, "ok", "Bundle files accessible (not launched)", ""}
		if len(missing) != 0 {
			c.Status, c.Detail = "idle", "Missing or inaccessible files for "+strings.Join(missing, ", ")
			c.Fix = "Build the fixture and set VOODOO_DRIVER_DIR to the absolute local drivers directory."
		}
		checks = append(checks, c)
	}
	return checks
}
