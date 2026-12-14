//go:build !windows

package fsclip

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func fileID(file *os.File) (string, error) {
	st, err := file.Stat()
	if err != nil {
		return "", err
	}
	s := st.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x:%x", s.Dev, s.Ino), nil
}

func protect([]byte, bool) ([]byte, error) { return nil, errors.ErrUnsupported }

const clipboardSupported = false

func clipSequence() uint32                          { return 0 }
func clipboardText(*sample, string) (sample, error) { return sample{}, errors.ErrUnsupported }
