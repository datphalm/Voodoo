package vdp

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"voodoo/internal/graph"
)

var (
	kernel           = syscall.NewLazyDLL("kernel32.dll")
	createPipe       = kernel.NewProc("CreateNamedPipeW")
	connectPipe      = kernel.NewProc("ConnectNamedPipe")
	overlappedResult = kernel.NewProc("GetOverlappedResult")
	convertSDDL      = syscall.NewLazyDLL("advapi32.dll").NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
)

func stdioStream() (*stream, error) {
	return newStream(os.Stdin, os.Stdout), nil
}

func pipePath(name string) (*uint16, error) {
	suffix, ok := strings.CutPrefix(name, PipePrefix)
	if !ok || !graph.ValidProviderID(suffix) {
		return nil, errors.New("vdp: invalid local pipe name")
	}
	return syscall.UTF16PtrFromString(name)
}

// Go's Windows poller advances one file offset under separate read and write
// locks, even on byte pipes. Give each direction its own file descriptor.
func pipeStream(h syscall.Handle) (*stream, error) {
	process, err := syscall.GetCurrentProcess()
	var writer syscall.Handle
	if err == nil {
		err = syscall.DuplicateHandle(process, h, process, &writer, 0, false, syscall.DUPLICATE_SAME_ACCESS)
	}
	if err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	return newStream(os.NewFile(uintptr(h), "VDP reader"), os.NewFile(uintptr(writer), "VDP writer")), nil
}

func DialPipe(ctx context.Context, name string, h Hello) (*Client, error) {
	if err := h.validate(); err != nil {
		return nil, err
	}
	path, err := pipePath(name)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	const anonymousSQOS = 0x00100000 // SECURITY_SQOS_PRESENT | SECURITY_ANONYMOUS
	for delay := 5 * time.Millisecond; ; delay = min(delay*2, 100*time.Millisecond) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		handle, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OVERLAPPED|anonymousSQOS, 0)
		if err == nil {
			s, err := pipeStream(handle)
			if err != nil {
				return nil, err
			}
			return connect(ctx, s, h, nil)
		}
		if err != syscall.ERROR_FILE_NOT_FOUND && err != syscall.Errno(231) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

func createLocalPipe(path *uint16) (syscall.Handle, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return 0, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return 0, err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return 0, err
	}
	dacl, err := syscall.UTF16PtrFromString("D:P(A;;GA;;;" + sid + ")")
	if err != nil {
		return 0, err
	}
	var sa syscall.SecurityAttributes
	sa.Length = uint32(unsafe.Sizeof(sa))
	if ok, _, err := convertSDDL.Call(uintptr(unsafe.Pointer(dacl)), 1, uintptr(unsafe.Pointer(&sa.SecurityDescriptor)), 0); ok == 0 {
		return 0, err
	}
	defer syscall.LocalFree(syscall.Handle(sa.SecurityDescriptor))
	const duplex, firstInstance, rejectRemote = 3, 0x80000, 8
	h, _, err := createPipe.Call(uintptr(unsafe.Pointer(path)), duplex|firstInstance|syscall.FILE_FLAG_OVERLAPPED, rejectRemote, 1, 65536, 65536, 0, uintptr(unsafe.Pointer(&sa)))
	if syscall.Handle(h) == syscall.InvalidHandle {
		return 0, err
	}
	return syscall.Handle(h), nil
}

func accept(ctx context.Context, h syscall.Handle) error {
	// Connect is the sole outstanding operation before os.NewFile registers
	// the handle with IOCP. Keep OVERLAPPED pinned until cancellation drains.
	var op syscall.Overlapped
	var pin runtime.Pinner
	pin.Pin(&op)
	defer pin.Unpin()
	ok, _, err := connectPipe.Call(uintptr(h), uintptr(unsafe.Pointer(&op)))
	if ok != 0 || err == syscall.Errno(535) { // ERROR_PIPE_CONNECTED
		return nil
	}
	if err != syscall.ERROR_IO_PENDING {
		return err
	}
	drained := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = syscall.CancelIoEx(h, &op)
		close(drained)
	})
	var n uint32
	ok, _, err = overlappedResult.Call(uintptr(h), uintptr(unsafe.Pointer(&op)), uintptr(unsafe.Pointer(&n)), 1)
	if !stop() {
		<-drained
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if ok == 0 {
		return err
	}
	return nil
}

func ServePipe(ctx context.Context, name string, h Hello, p graph.GraphProvider, caps []Capability) (err error) {
	if p == nil {
		return errors.New("vdp: missing provider")
	}
	defer closeProvider(p, &err)
	if err := h.validate(); err != nil {
		return err
	}
	path, err := pipePath(name)
	if err != nil {
		return err
	}
	handle, err := createLocalPipe(path)
	if err != nil {
		return err
	}
	if err := accept(ctx, handle); err != nil {
		syscall.CloseHandle(handle)
		return err
	}
	s, err := pipeStream(handle)
	if err != nil {
		return err
	}
	return serve(ctx, s, h, p, caps)
}
