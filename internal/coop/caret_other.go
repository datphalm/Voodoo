//go:build !windows

package coop

func caret(uintptr) (float64, float64, bool) { return 0, 0, false }
