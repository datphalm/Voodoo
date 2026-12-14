package pkgmgr

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

const (
	maxEntries    = 1023      // The lockfile walk includes the root in its 1024 entries.
	maxPayload    = 129 << 20 // 128 MiB of content and a 1 MiB lockfile.
	maxTar        = maxPayload + 4<<20
	maxCompressed = maxTar + 1<<20
)

func portable(name string) bool {
	if len(name) > 512 || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:<>\"|?*") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if len(part) > 255 || strings.HasSuffix(part, " ") || strings.HasSuffix(part, ".") {
			return false
		}
		base, _, _ := strings.Cut(part, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		switch base {
		case "CON", "NUL", "PRN", "AUX", "CLOCK$", "CONIN$", "CONOUT$":
			return false
		}
		if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
			switch base[3:] {
			case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
				return false
			}
		}
	}
	return true
}

type fileSink func(name string, size int64, src io.Reader) error // nil source denotes a directory

func walk(ctx context.Context, dir string, visit fileSink) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !portable(name) || (!d.IsDir() && !d.Type().IsRegular()) {
			return fmt.Errorf("unsupported package path %q", name)
		}
		if d.IsDir() {
			return visit(name, 0, nil)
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
		if !st.Mode().IsRegular() {
			return fmt.Errorf("not a regular file: %q", name)
		}
		return visit(name, st.Size(), f)
	})
}

type intake struct {
	root    *os.Root
	names   map[string]string
	left    int64
	durable bool
}

func (in *intake) put(name string, size int64, src io.Reader) error {
	if size < 0 || size > in.left {
		return errors.New("package exceeds expanded size limit")
	}
	in.left -= size
	// Count implicit parent directories too. Reject case aliases on every OS.
	for p := name; p != "."; p = path.Dir(p) {
		key := strings.ToUpper(p)
		if prior, ok := in.names[key]; ok {
			if prior != p || p == name {
				return fmt.Errorf("duplicate or ambiguous package path %q", name)
			}
			break
		}
		if len(in.names) >= maxEntries {
			return errors.New("too many package entries")
		}
		in.names[key] = p
	}
	if src == nil {
		return in.root.MkdirAll(filepath.FromSlash(name), 0700)
	}
	if err := in.root.MkdirAll(filepath.FromSlash(path.Dir(name)), 0700); err != nil {
		return err
	}
	f, err := in.root.OpenFile(filepath.FromSlash(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(src, size+1))
	if err == nil && n != size {
		err = fmt.Errorf("file size changed for %q", name)
	}
	if err == nil && in.durable {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func writeArchive(ctx context.Context, dir string, w io.Writer) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	err := walk(ctx, dir, func(name string, size int64, src io.Reader) error {
		h := &tar.Header{Name: name, Size: size, Mode: 0600, Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if src == nil {
			h.Name, h.Mode, h.Typeflag = name+"/", 0700, tar.TypeDir
		}
		if err := tw.WriteHeader(h); err != nil || src == nil {
			return err
		}
		_, err := io.CopyN(tw, src, size)
		return err
	})
	return errors.Join(err, tw.Close(), gz.Close())
}

func unpack(ctx context.Context, r io.Reader, github bool, put fileSink) (string, error) {
	h := sha256.New()
	limited := &io.LimitedReader{R: r, N: maxCompressed + 1}
	compressed := bufio.NewReader(io.TeeReader(limited, h))
	gz, err := gzip.NewReader(compressed)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	gz.Multistream(false)
	// The expanded stream includes PAX metadata and padding, not just files.
	raw := &io.LimitedReader{R: gz, N: maxTar + 1}
	tr := tar.NewReader(raw)
	var prefix string
	for count := 0; ; count++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		entry, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if count >= maxEntries+2 {
			return "", errors.New("too many archive entries")
		}
		if github && count == 0 && entry.Typeflag == tar.TypeXGlobalHeader {
			continue // git archive embeds its commit ID in a global PAX header.
		}
		name := entry.Name
		if entry.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		if github {
			top, rest, _ := strings.Cut(name, "/")
			if prefix == "" {
				if !portable(top) {
					return "", errors.New("invalid GitHub archive root")
				}
				prefix = top
			}
			if top != prefix {
				return "", errors.New("multiple GitHub archive roots")
			}
			if rest == "" && entry.Typeflag == tar.TypeDir {
				continue
			}
			name = rest
		}
		if !portable(name) || entry.Linkname != "" {
			return "", fmt.Errorf("unsafe archive path %q", name)
		}
		var src io.Reader
		switch entry.Typeflag {
		case tar.TypeReg:
			src = tr
		case tar.TypeDir:
			if entry.Size != 0 {
				return "", errors.New("invalid directory entry")
			}
		default:
			return "", fmt.Errorf("unsupported archive entry %q", name)
		}
		if err := put(name, entry.Size, src); err != nil {
			return "", err
		}
	}
	// Read through gzip's checksum and permit only zero tar record padding.
	padding, err := io.ReadAll(io.LimitReader(raw, 65537))
	if err != nil {
		return "", err
	}
	if _, err := compressed.ReadByte(); err != io.EOF || len(padding) > 65536 || len(bytes.Trim(padding, "\x00")) != 0 || raw.N == 0 || limited.N == 0 {
		return "", errors.New("oversized archive or trailing data")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
