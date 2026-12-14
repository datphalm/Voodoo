package unix

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestBrowserID(t *testing.T) {
	for path, want := range map[string]string{
		"/opt/google/chrome/chrome":                                    "chrome",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome": "chrome",
		"/usr/lib/chromium/chrome":                                     "chromium",
		"chromium-browser":                                             "chromium",
		"/opt/microsoft/msedge/msedge":                                 "edge",
		"brave-browser-stable":                                         "brave",
		"chrome_crashpad_handler":                                      "",
	} {
		if got := BrowserID(path); got != want {
			t.Errorf("%q => %q, want %q", path, got, want)
		}
	}
}

func TestProcessTables(t *testing.T) {
	raw := []byte("  PID COMM\n  1 /sbin/launchd\n  1301\t/Applications/Google Chrome.app/Contents/MacOS/Google Chrome\n001 fake\n\n0 /test\n-1 /bad\nxx /bad\n5\n")
	want := []Process{{1, "/sbin/launchd"}, {1301, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}}
	if got := parsePS(raw); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	for in, want := range map[string]string{
		"app\x00--type=renderer\x00": "app --type=renderer",
		"my app\x00--user-data-dir=/tmp/Personal Profile\x00--remote-debugging-port=9222\x00": "\"my app\" \"--user-data-dir=/tmp/Personal Profile\" --remote-debugging-port=9222",
		"app\x00--bogus=\"A\x00": "",
	} {
		if got := commandArgs([]byte(in)); got != want {
			t.Fatal(got)
		}
	}
	for in, want := range map[string]string{
		"app --type=renderer\n": "app --type=renderer",
		"App --user-data-dir=/Users/A/Library/Application Support --type=renderer": "App \"--user-data-dir=/Users/A/Library/Application Support\" --type=renderer",
		"App --user-data-dir=/Users/A/Library/Application Support about:blank":     "App \"--user-data-dir=/Users/A/Library/Application Support\"",
	} {
		if got := psCommandLine([]byte(in)); got != want {
			t.Fatal(got)
		}
	}
}

func TestLoopbackOwners(t *testing.T) {
	rows := "  sl  local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n" +
		"0: 0100007F:2406 00000000:0000 0A 0:0 00:0 0 501 0 1092\n" +
		"1: 0100007F:2407 0100007F:4430 01 0:0 00:0 0 501 0 1093\n" +
		"2: 00000000:2408 00000000:0000 0A 0:0 00:0 0 501 0 1094\n" +
		"3: 0100007F:ZZZZ 00000000:0000 0A 0:0 00:0 0 501 0 1095\n" +
		"4: 0100007F:0000 00000000:0000 0A 0:0 00:0 0 501 0 1096\n" +
		"5: 0100007F:2409 00000000:0000 0A 0:0 00:0 0 501 0 0\n"
	if got := tcpInodes(strings.NewReader(rows)); !maps.Equal(got, map[string]int{"socket:[1092]": 9222}) {
		t.Fatal(got)
	}
	raw := []byte("p301\nn127.0.0.1:9222 (LISTEN)\nn*:9224\nn127.0.0.1:0\nn127.0.0.1:70000\nn[::1]:9225\np302\nn127.0.0.1:9223\np303\nn127.0.0.1:9223\npbad\nn127.0.0.1:9226\n")
	if got := parseLsof(raw); !maps.Equal(got, map[int]int{9222: 301, 9223: 0}) {
		t.Fatal(got)
	}
}
