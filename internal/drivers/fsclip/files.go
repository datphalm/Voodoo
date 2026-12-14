package fsclip

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"voodoo/internal/graph"
)

// Leave room in a 1 MiB VDP frame for JSON escaping, metadata and clipboard.
const (
	maxEntries    = 64
	maxFilesBytes = 80 << 10
	maxClipboard  = 32 << 10
)

var (
	errChanged = errors.New("fsclip: source changed")
	errSize    = errors.New("fsclip: file watch exceeds 64 entries or 80 KiB")
)

type files struct {
	root    *os.Root
	single  string
	backups map[string]bool
}

func (f *files) open(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	f.backups = make(map[string]bool)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		path, f.single = filepath.Split(path)
	} else if !info.IsDir() {
		return errors.New("fsclip: expected an existing regular file or directory")
	}
	f.root, err = os.OpenRoot(path)
	return err
}

func (f *files) scan(out map[graph.NodeID]sample) error {
	names := []string{f.single}
	if f.single == "" {
		dir, err := f.root.Open(".")
		if err != nil {
			return err
		}
		entries, err := dir.ReadDir(maxEntries + len(f.backups) + 1)
		dir.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if len(entries) > maxEntries+len(f.backups) {
			return errSize
		}
		names = names[:0]
		for _, entry := range entries {
			if !f.backups[entry.Name()] && entry.Type().IsRegular() {
				if len(names) == maxEntries {
					return errSize
				}
				names = append(names, entry.Name())
			}
		}
	}
	size := 0
	for _, name := range names {
		if !utf8.ValidString(name) {
			return errors.New("fsclip: non-UTF-8 file name")
		}
		s, err := f.read(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		size += len(s.data)
		if size > maxFilesBytes {
			return errSize
		}
		out[graph.NodeID("file/"+name)] = s
	}
	return nil
}

func (f *files) read(name string) (sample, error) {
	info, err := f.root.Lstat(name)
	if err != nil {
		return sample{}, err
	}
	if !info.Mode().IsRegular() {
		return sample{}, errChanged
	}
	if info.Size() > maxFilesBytes {
		return sample{}, errSize
	}
	file, err := f.root.Open(name)
	if err != nil {
		return sample{}, err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil {
		return sample{}, err
	}
	if !os.SameFile(info, actual) {
		return sample{}, errChanged
	}
	identity, err := fileID(file)
	if err != nil {
		return sample{}, err
	}
	data := make([]byte, info.Size()+1)
	n, err := file.ReadAt(data, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return sample{}, err
	}
	if n+1 != len(data) {
		return sample{}, errChanged
	}
	data = data[:n]
	text := utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
	return sample{data: string(data), stamp: stamp{identity, digest(data)}, mode: actual.Mode().Perm(), text: text, writable: text && actual.Mode().Perm()&0222 != 0}, nil
}

// Stage in the same directory. Recheck the original immediately before the
// rename, and never truncate an open file, a hard link or a symlink target.
func (f *files) replace(ctx context.Context, id graph.NodeID, before sample, data string, r *recovery) (sample, error) {
	name := strings.TrimPrefix(string(id), "file/")
	var key string
	if r != nil {
		key = r.Key
	} else {
		key = rand.Text()
	}
	saved, tmp := ".voodoo-"+key+".prev", ".voodoo-"+key+".next"
	file, err := f.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return sample{}, err
	}
	defer func() {
		if tmp != "" {
			f.root.Remove(tmp)
		}
	}()
	identity, err := fileID(file)
	if err == nil && r != nil {
		r.Result.Identity = identity
		err = r.record(ctx)
	}
	if err == nil {
		_, err = file.WriteString(data)
	}
	// Keep partial contents private, then restore the source permissions
	// explicitly. A Unix umask can change the mode requested at creation.
	if err == nil {
		err = file.Chmod(before.mode)
	}
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return sample{}, err
	}
	stage, err := f.read(tmp)
	if err != nil || stage.Identity != identity || stage.data != data || stage.mode != before.mode {
		return sample{}, errChanged
	}
	if r != nil {
		if err := f.root.Link(name, saved); err != nil {
			return sample{}, err
		}
		defer func() {
			if tmp != "" {
				f.root.Remove(saved)
			}
		}()
		linked, err := f.read(saved)
		if err != nil || linked.stamp != before.stamp || linked.mode != before.mode {
			return sample{}, errChanged
		}
	}
	now, err := f.read(name)
	if err != nil {
		return sample{}, err
	}
	if now.stamp != before.stamp || now.mode != before.mode {
		return sample{}, errChanged
	}
	if err := ctx.Err(); err != nil {
		return sample{}, err
	}
	if err := f.root.Rename(tmp, name); err != nil {
		return sample{}, err
	}
	tmp = ""
	if r != nil {
		f.backups[saved] = true
	}
	return stage, nil
}
