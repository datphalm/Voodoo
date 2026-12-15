package runtime

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"voodoo/internal/target"
)

const (
	lockName    = "voodoo.lock"
	maxLockSize = 1 << 20
)

func WriteLock(dir string) error {
	data, err := lockData(dir, "")
	if err != nil {
		return err
	}
	return target.AtomicWriteFile(filepath.Join(dir, lockName), data, 0600)
}

func VerifyLock(dir string) error {
	return VerifyManifestLock(dir, "")
}

// VerifyManifestLock additionally binds a previously read mod.toml to the
// same directory snapshot checked against voodoo.lock. An empty digest
// checks only the on-disk package, as in VerifyLock.
func VerifyManifestLock(dir, manifestSHA256 string) error {
	f, err := os.OpenInRoot(dir, lockName)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() > maxLockSize {
		return errors.New("invalid voodoo.lock")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLockSize+1))
	if err != nil {
		return err
	}
	want, err := lockData(dir, manifestSHA256)
	if err != nil {
		return err
	}
	// Comparing canonical JSON rejects duplicate and unexpected keys.
	var got bytes.Buffer
	if len(data) > maxLockSize || json.Compact(&got, data) != nil || !bytes.Equal(got.Bytes(), bytes.TrimSpace(want)) {
		return errors.New("voodoo.lock does not match the mod directory")
	}
	return nil
}

func lockData(dir, manifestSHA256 string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	lock := LockFile{Version: 1, Files: make(map[string]string)}
	remaining := int64(128 << 20)
	entries := 0
	digest := sha256.New()
	buf := make([]byte, 32<<10)
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		entries++
		if entries > 1024 || len(name) > 512 {
			return errors.New("mod directory exceeds lock limits")
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("lock requires regular files: %q", name)
		}
		if name == lockName {
			return nil
		}
		f, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() || st.Size() > remaining {
			return fmt.Errorf("invalid or oversized mod file %q", name)
		}
		digest.Reset()
		n, err := io.CopyBuffer(digest, io.LimitReader(f, remaining+1), buf)
		if err != nil {
			return err
		}
		if n != st.Size() || n > remaining {
			return fmt.Errorf("file changed during hashing: %q", name)
		}
		remaining -= n
		lock.Files[name] = hex.EncodeToString(digest.Sum(nil))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, ok := lock.Files["mod.toml"]; !ok {
		return nil, errors.New("mod.toml required for lock")
	}
	if manifestSHA256 != "" && lock.Files["mod.toml"] != manifestSHA256 {
		return nil, errors.New("mod.toml changed during lock verification")
	}
	data, err := json.Marshal(lock)
	if err != nil {
		return nil, err
	}
	if len(data) >= maxLockSize {
		return nil, errors.New("voodoo.lock too large")
	}
	return append(data, '\n'), nil
}
