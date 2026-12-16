package main

import (
	"strings"
	"testing"
)

func TestUIACommandSetScope(t *testing.T) {
	isolateCLI(t)
	for _, tc := range []struct{ args, want string }{
		{"query --command-set scene", "--commands"},
		{"tree --commands uia/42.1 --command-set invalid", "known set"},
		{"query --commands uia/42.1 --command-set scene --app chrome --isolated", "--hwnd"},
		{"tree --commands uia/42.1 --command-set scene --hwnd 1 --app chrome", "--isolated"},
		{"query --commands uia/42.1 --command-set scene --hwnd 1 --app code --isolated", "--app chrome"},
		{"query --commands uia/42.1 --command-set scene --hwnd 1 --app chrome --isolated --values", "--pid"},
		{"query --commands uia/42.1 --command-set runner", "--values"},
		{"tree --commands uia/42.1", "--values"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			err := runV3(t.Context(), "uia", strings.Fields(tc.args))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}
