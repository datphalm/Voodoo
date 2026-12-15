package main

import kit "voodoo/drivers/internal/driverkit"

func (d *graphics) launchDX11(dir string) (*kit.Child, error) {
	return d.launch.StartPlugin(dir, "voodoo-gfx-dx11-rt.dll")
}
