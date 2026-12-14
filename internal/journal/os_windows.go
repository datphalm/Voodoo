//go:build windows

package journal

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

var lockFile = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func tryLock(f *os.File) (bool, error) {
	var at syscall.Overlapped
	const exclusiveNowait = 3
	ok, _, err := lockFile.Call(f.Fd(), exclusiveNowait, 0, 1, 0, uintptr(unsafe.Pointer(&at)))
	if ok != 0 {
		return true, nil
	}
	if errors.Is(err, syscall.Errno(33)) { // ERROR_LOCK_VIOLATION
		return false, nil
	}
	return false, err
}

func privateDir(st os.FileInfo) bool {
	return st.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

func checkPrivate(f *os.File) error {
	_, err := fileInfo(f)
	return err
}

func fileInfo(f *os.File) (syscall.ByHandleFileInformation, error) {
	var info syscall.ByHandleFileInformation
	err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info)
	if err == nil && (info.NumberOfLinks != 1 || info.FileAttributes&(syscall.FILE_ATTRIBUTE_REPARSE_POINT|syscall.FILE_ATTRIBUTE_DIRECTORY) != 0) {
		err = errors.New("journal: expected a private regular file")
	}
	return info, err
}

func fileIdentity(root *os.Root, name string, _ os.FileInfo) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := fileInfo(f)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x:%x%08x:%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.Nanoseconds()), nil
}

func gone(err error) bool {
	return errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.Errno(87)) // OpenProcess: ERROR_INVALID_PARAMETER
}

func processIdentity(p *os.Process, checkParent bool) (string, error) {
	var stamp string
	var err error
	handleErr := p.WithHandle(func(raw uintptr) {
		h := syscall.Handle(raw)
		var creation, exit, kernel, user syscall.Filetime
		if err = syscall.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
			return
		}
		if exit != (syscall.Filetime{}) {
			err = os.ErrProcessDone
			return
		}
		stamp = strconv.FormatInt(creation.Nanoseconds(), 16)
	})
	if handleErr != nil {
		return "", handleErr
	}
	if err != nil || !checkParent {
		return stamp, err
	}
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(snap)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = syscall.Process32First(snap, &pe); err == nil; err = syscall.Process32Next(snap, &pe) {
		if int(pe.ProcessID) == p.Pid {
			if int(pe.ParentProcessID) != os.Getpid() {
				return "", errors.New("journal: process is not an owned child")
			}
			return stamp, nil
		}
	}
	if errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
		err = os.ErrProcessDone
	}
	return "", err
}
