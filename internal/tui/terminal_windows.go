package tui

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel     = syscall.NewLazyDLL("kernel32.dll")
	setMode    = kernel.NewProc("SetConsoleMode")
	screenInfo = kernel.NewProc("GetConsoleScreenBufferInfo")
	readInput  = kernel.NewProc("ReadConsoleInputW")
)

// INPUT_RECORD has two bytes of padding before its KEY_EVENT_RECORD union.
type inputRecord struct {
	kind, pad              uint16
	down                   int32
	repeat, vk, scan, char uint16
	control                uint32
}

func consoleMode(f *os.File, mode uint32) error {
	if ok, _, err := setMode.Call(f.Fd(), uintptr(mode)); ok == 0 {
		return err
	}
	return nil
}

func openTerminal(in, out *os.File) (*terminal, error) {
	var im, om uint32
	if syscall.GetConsoleMode(syscall.Handle(in.Fd()), &im) != nil || syscall.GetConsoleMode(syscall.Handle(out.Fd()), &om) != nil {
		return nil, nil
	}
	const processedOutput, vtOutput = 1, 4
	if err := consoleMode(out, om|processedOutput|vtOutput); err != nil {
		return nil, nil // Older consoles lack virtual terminal support.
	}
	const processed, lineInput, echo, vtInput = 1, 2, 4, 512
	if err := consoleMode(in, im&^(processed|lineInput|echo|vtInput)); err != nil {
		return nil, errors.Join(err, consoleMode(out, om))
	}
	var keys decoder
	return &terminal{
		restore: func() error { return errors.Join(consoleMode(in, im), consoleMode(out, om)) },
		size: func() (int, int, error) {
			var s struct {
				size, cursor             [2]int16
				attributes               uint16
				left, top, right, bottom int16
				maximum                  [2]int16
			}
			if ok, _, err := screenInfo.Call(out.Fd(), uintptr(unsafe.Pointer(&s))); ok == 0 {
				return 0, 0, err
			}
			return int(s.right) - int(s.left) + 1, int(s.bottom) - int(s.top) + 1, nil
		},
		key: func() (byte, error) {
			for range 32 {
				event, err := syscall.WaitForSingleObject(syscall.Handle(in.Fd()), 0)
				if err != nil || event == syscall.WAIT_TIMEOUT {
					return 0, err
				}
				var r inputRecord
				var n uint32
				if ok, _, err := readInput.Call(in.Fd(), uintptr(unsafe.Pointer(&r)), 1, uintptr(unsafe.Pointer(&n))); ok == 0 {
					return 0, err
				}
				if r.kind != 1 || r.down == 0 {
					continue
				}
				switch r.vk {
				case 0x26:
					return 'k', nil
				case 0x28:
					return 'j', nil
				}
				if r.char > 0 && r.char < 128 {
					if k := keys.read(byte(r.char)); k != 0 {
						return k, nil
					}
				}
			}
			return 0, nil
		},
	}, nil
}
