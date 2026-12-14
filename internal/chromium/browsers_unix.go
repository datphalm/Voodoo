//go:build darwin || linux

package chromium

import (
	"voodoo/internal/platform/unix"
	"voodoo/internal/target"
)

func browserList() []browser {
	var all []browser
	for _, b := range unix.Browsers() {
		all = append(all, browser{b.ID, b.Name, b.Path})
	}
	return all
}

func installedBrowsers(browsers []browser) []target.App {
	var apps []target.App
	for _, b := range browsers {
		if b.path != "" {
			apps = append(apps, browserApp(b.id, b.name, b.path))
		}
	}
	return apps
}

func browserID(path string) string { return unix.BrowserID(path) }

func sameBrowser(a, b string) bool { return browserID(a) != "" && browserID(a) == browserID(b) }
