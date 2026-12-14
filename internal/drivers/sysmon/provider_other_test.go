//go:build !windows

package sysmon

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestUnsupported(t *testing.T) {
	if p, err := New(os.Getpid(), time.Second); p != nil || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal("expected explicit Windows requirement", err)
	}
}
