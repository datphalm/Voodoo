//go:build darwin || linux

package tui

import (
	"os"
	"syscall"
	"unsafe"
)

func ioctl(f *os.File, op uintptr, p unsafe.Pointer) error {
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), op, uintptr(p))
	if err != 0 {
		return err
	}
	return nil
}

func openTerminal(in, out *os.File) (*terminal, error) {
	var old syscall.Termios
	size := func() (int, int, error) {
		var winsize [4]uint16
		err := ioctl(out, syscall.TIOCGWINSZ, unsafe.Pointer(&winsize))
		return int(winsize[1]), int(winsize[0]), err
	}
	if _, _, err := size(); err != nil || ioctl(in, getAttr, unsafe.Pointer(&old)) != nil {
		return nil, nil
	}
	raw := old
	raw.Iflag &^= syscall.IXON | syscall.ICRNL
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	// Poll with the frame clock instead of leaving a goroutine in a blocking read.
	raw.Cc[syscall.VMIN], raw.Cc[syscall.VTIME] = 0, 0
	if err := ioctl(in, setAttr, unsafe.Pointer(&raw)); err != nil {
		return nil, err
	}
	var keys decoder
	return &terminal{
		size:    size,
		restore: func() error { return ioctl(in, setAttr, unsafe.Pointer(&old)) },
		key: func() (byte, error) {
			var b [1]byte
			for range 32 {
				n, err := syscall.Read(int(in.Fd()), b[:])
				if err == syscall.EINTR || err == syscall.EAGAIN {
					return 0, nil
				}
				if err != nil || n == 0 {
					return 0, err
				}
				if k := keys.read(b[0]); k != 0 {
					return k, nil
				}
			}
			return 0, nil
		},
	}, nil
}
