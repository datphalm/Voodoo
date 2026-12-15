package target

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// OpenLocalDir walks from the volume root when even the parent of a
// user-selected directory must be checked. Only Darwin's system aliases
// are translated. Never resolve a link in a user-controlled component.
func OpenLocalDir(path string, create bool) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(filepath.VolumeName(path)) > 2 {
		return nil, errors.New("expected a clean absolute local directory")
	}
	if runtime.GOOS == "darwin" {
		for _, alias := range []string{"/var", "/tmp", "/etc"} {
			if path == alias || strings.HasPrefix(path, alias+"/") {
				path = "/private" + path
				break
			}
		}
	}
	base := filepath.VolumeName(path) + string(os.PathSeparator)
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return nil, err
	}
	return OpenPrivateDir(base, rel, create)
}

// OpenPrivateDir opens a state/cache directory one component at a time.
// Refuse links even within the data directory: one app may not alias another.
func OpenPrivateDir(base, rel string, create bool) (*os.Root, error) {
	if !filepath.IsLocal(rel) || !fs.ValidPath(filepath.ToSlash(rel)) {
		return nil, errors.New("invalid private directory")
	}
	if create {
		if err := os.MkdirAll(base, 0700); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(base)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || isReparsePoint(info) {
		return nil, errors.New("expected a non-link data directory")
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	if err := checkDir(root, info); err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if name == "." {
			break
		}
		info, err = root.Lstat(name)
		if create && errors.Is(err, fs.ErrNotExist) {
			if err = root.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				root.Close()
				return nil, err
			}
			info, err = root.Lstat(name)
		}
		if err != nil {
			root.Close()
			return nil, err
		}
		if !info.IsDir() || isReparsePoint(info) {
			root.Close()
			return nil, errors.New("expected a non-link private directory")
		}
		child, err := root.OpenRoot(name)
		root.Close()
		if err != nil {
			return nil, err
		}
		if err = checkDir(child, info); err != nil {
			return nil, err
		}
		root = child
	}
	return root, nil
}

func checkDir(root *os.Root, info os.FileInfo) error {
	if actual, err := root.Stat("."); err != nil || !os.SameFile(info, actual) {
		root.Close()
		return errors.New("private directory changed while opening")
	}
	return nil
}

func privateName(name string) bool {
	return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, "/\\:")
}

// OpenPrivateFile verifies a bounded regular file and returns the same handle
// to the caller. Bound subsequent reads too, since the file may grow.
func OpenPrivateFile(root *os.Root, name string, limit int64) (*os.File, error) {
	if !privateName(name) {
		return nil, errors.New("invalid private filename")
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || isReparsePoint(info) || info.Size() > limit {
		return nil, errors.New("invalid or oversized private file")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || actual.Size() > limit {
		f.Close()
		return nil, errors.New("private file changed while opening")
	}
	return f, nil
}

// ReadPrivate reads a bounded regular file via the same handle it verifies.
func ReadPrivate(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := OpenPrivateFile(root, name, limit)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(b) > int(limit) {
		return nil, errors.New("oversized private file")
	}
	return b, err
}

// WritePrivate replaces a single regular file without following links or
// truncating an existing file. Rename is relative to the open directory.
func WritePrivate(root *os.Root, name string, data []byte) error {
	if !privateName(name) {
		return errors.New("invalid private filename")
	}
	if info, err := root.Lstat(name); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("expected regular private file")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := ".voodoo-" + rand.Text() + ".tmp"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		err = root.Rename(tmp, name)
		if err == nil || runtime.GOOS != "windows" || attempt == 3 {
			return err
		}
		time.Sleep(15 * time.Millisecond)
	}
}
