//go:build linux || darwin

package main

func windowsOnly() check {
	return check{"DWM / WASAPI", "unsupported", "Window Portal and native audio require Windows", ""}
}

func fixtureChecks() []check {
	return []check{fixturePlatform()}
}
