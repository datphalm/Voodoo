//go:build windows

// Package filepin holds local Windows launch components against replacement.
package filepin

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type Set struct{ files []*os.File }

func (s *Set) Close() error {
	var err error
	for i := len(s.files) - 1; i >= 0; i-- {
		err = errors.Join(err, s.files[i].Close())
	}
	s.files = nil
	return err
}

func (s *Set) Open(path string, directory bool) error {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	share := uint32(syscall.FILE_SHARE_READ)
	flags := uint32(syscall.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		flags |= syscall.FILE_FLAG_BACKUP_SEMANTICS
		share |= syscall.FILE_SHARE_WRITE
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, share, nil, syscall.OPEN_EXISTING, flags, 0)
	if err != nil {
		return &os.PathError{Op: "pin local component", Path: path, Err: err}
	}
	var info syscall.ByHandleFileInformation
	if err = syscall.GetFileInformationByHandle(h, &info); err == nil &&
		(info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory ||
			!directory && info.NumberOfLinks != 1) {
		err = errors.New("unexpected file type or link in local bundle")
	}
	if err != nil {
		_ = syscall.CloseHandle(h)
		return err
	}
	s.files = append(s.files, os.NewFile(uintptr(h), path))
	return nil
}

// Dir requires a drive-qualified path. Pin every ancestor before descending.
func (s *Set) Dir(path string) error {
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || strings.Contains(path[2:], ":") {
		return errors.New("expected a drive-qualified local directory")
	}
	path = filepath.Clean(path)
	dir := path[:3]
	for component := range strings.SplitSeq(path[3:], string(filepath.Separator)) {
		if component != "" {
			dir = filepath.Join(dir, component)
			if err := s.Open(dir, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Set) Target(path string) (*os.File, error) {
	if err := s.Dir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if err := s.Open(path, false); err != nil {
		return nil, err
	}
	return s.files[len(s.files)-1], nil
}
