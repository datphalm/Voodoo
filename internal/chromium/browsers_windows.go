package chromium

import (
	"os"
	"path/filepath"
	"strings"

	"voodoo/internal/target"
)

var browsers = []browser{
	{"chrome", "Google Chrome", `Google\Chrome\Application\chrome.exe`},
	{"edge", "Microsoft Edge", `Microsoft\Edge\Application\msedge.exe`},
	{"brave", "Brave", `BraveSoftware\Brave-Browser\Application\brave.exe`},
}

func browserList() []browser { return browsers }

func installedBrowsers(browsers []browser) []target.App {
	var apps []target.App
	for _, b := range browsers {
		if filepath.IsAbs(b.path) {
			apps = append(apps, browserApp(b.id, b.name, b.path))
			continue
		}
		for _, v := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
			root := os.Getenv(v)
			if !filepath.IsAbs(root) {
				continue
			}
			path := filepath.Join(root, b.path)
			if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
				apps = append(apps, browserApp(b.id, b.name, path))
				break
			}
		}
	}
	return apps
}
func browserID(path string) string {
	for _, b := range browsers {
		if strings.EqualFold(filepath.Base(path), filepath.Base(b.path)) {
			return b.id
		}
	}
	return ""
}

func sameBrowser(a, b string) bool { return strings.EqualFold(a, b) }
