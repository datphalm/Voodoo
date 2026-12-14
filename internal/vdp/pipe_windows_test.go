package vdp

import (
	"errors"
	"syscall"
	"testing"
)

func assertPipeGone(t *testing.T, pipe string) {
	t.Helper()
	path, _ := pipePath(pipe)
	handle, openErr := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OVERLAPPED, 0)
	if openErr == nil {
		syscall.CloseHandle(handle)
	}
	if !errors.Is(openErr, syscall.ERROR_FILE_NOT_FOUND) {
		t.Errorf("pipe still exists: %v", openErr)
	}
}
