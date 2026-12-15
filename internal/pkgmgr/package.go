package pkgmgr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/target"
)

const tempPrefix = ".voodoo-pkg-"

func local(name string) bool {
	return strings.TrimSpace(name) != "" && !strings.HasPrefix(strings.ReplaceAll(name, "\\", "/"), "//") &&
		!strings.Contains(strings.TrimPrefix(name, filepath.VolumeName(name)), ":")
}

func destination(name string) (string, error) {
	if !local(name) || !portable(filepath.Base(name)) {
		return "", errors.New("a new local destination is required")
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(abs)
	root, err := target.OpenLocalDir(parent, true)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if _, err := root.Lstat(filepath.Base(abs)); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = fmt.Errorf("%s: %w", name, fs.ErrExist)
		}
		return "", err
	}
	// Canonicalize system aliases and Windows short names only after the
	// component walk. Compare directory identities, not path spellings.
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	opened, err := root.Stat(".")
	if err != nil {
		return "", err
	}
	if current, err := os.Lstat(parent); err != nil || !os.SameFile(opened, current) {
		return "", errors.Join(ErrChanged, err)
	}
	return filepath.Join(parent, filepath.Base(abs)), nil
}

func Init(ctx context.Context, dir, id string) (VerifyReport, error) {
	var report VerifyReport
	if err := ctx.Err(); err != nil {
		return report, err
	}
	dest, err := destination(dir)
	if err != nil {
		return report, err
	}
	if id == "" {
		id = filepath.Base(dest)
	}
	manifest := fmt.Sprintf(`[mod]
id = %q
version = "0.1.0"
schema = 3
entry = "mod.js"
targets = ["*"]
capabilities = ["dom"]

[lock]
required = true
`, id)
	entry := `const badge = voodoo.mount(document.createElement("output"));
badge.textContent = "Voodoo connected";
badge.style.cssText = "position:fixed;bottom:16px;right:16px;z-index:2147483647;padding:8px 12px;background:#132837;color:#b8ffdf;border-radius:8px;font:14px system-ui;pointer-events:none";
`
	return initFiles(ctx, dest, map[string][]byte{"mod.toml": []byte(manifest), "mod.js": []byte(entry)})
}

// InitRule publishes a declarative example with the same lock, validation
// and exclusive destination handling as an ordinary init.
func InitRule(ctx context.Context, dir string, manifest []byte) (VerifyReport, error) {
	if err := ctx.Err(); err != nil {
		return VerifyReport{}, err
	}
	dest, err := destination(dir)
	if err != nil {
		return VerifyReport{}, err
	}
	return initFiles(ctx, dest, map[string][]byte{"mod.toml": manifest})
}

func initFiles(ctx context.Context, dest string, files map[string][]byte) (VerifyReport, error) {
	if _, err := modpkg.ParseManifest(files["mod.toml"]); err != nil {
		return VerifyReport{}, err
	}
	return publish(ctx, dest, PullOptions{}, func(tmp string) (VerifyReport, string, error) {
		for name, data := range files {
			if err := os.WriteFile(filepath.Join(tmp, name), data, 0600); err != nil {
				return VerifyReport{}, "", err
			}
		}
		if err := runtime.WriteLock(tmp); err != nil {
			return VerifyReport{}, "", err
		}
		verified, err := audit(ctx, tmp)
		return verified, verified.SHA256, err
	})
}

func Pack(ctx context.Context, dir, out string) (PackResult, error) {
	var result PackResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !local(dir) {
		return result, errors.New("pack requires a local directory")
	}
	src, err := os.Lstat(dir)
	if err != nil || !src.IsDir() {
		return result, errors.New("pack requires a local directory")
	}
	if out == "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return result, err
		}
		out = abs + ".tar.gz"
	}
	if !strings.HasSuffix(strings.ToLower(out), ".tar.gz") {
		return result, errors.New("pack output must end in .tar.gz")
	}
	dest, err := destination(out)
	if err != nil {
		return result, err
	}
	if inside(dir, dest) {
		return result, errors.New("place the archive outside the package")
	}
	tmp, err := os.MkdirTemp("", tempPrefix)
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(tmp)
	// Pack the verified snapshot, even if the source changes mid-compression.
	if _, _, err := stage(ctx, PackageRef{Source: dir}, tmp, nil, false); err != nil {
		return result, err
	}
	f, err := os.CreateTemp(filepath.Dir(dest), tempPrefix)
	if err != nil {
		return result, err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	err = writeArchive(ctx, tmp, io.MultiWriter(f, h))
	n, sizeErr := f.Seek(0, io.SeekCurrent)
	if err = errors.Join(err, sizeErr, f.Sync(), f.Close(), ctx.Err()); err != nil {
		return result, err
	}
	// Hard-link publication fails atomically if another writer won the name.
	if err := os.Link(f.Name(), dest); err != nil {
		return result, err
	}
	return PackResult{Path: dest, SHA256: hex.EncodeToString(h.Sum(nil)), Bytes: n}, nil
}

func Verify(ctx context.Context, ref PackageRef) (VerifyReport, error) {
	if err := ctx.Err(); err != nil {
		return VerifyReport{}, err
	}
	tmp, err := os.MkdirTemp("", tempPrefix)
	if err != nil {
		return VerifyReport{}, err
	}
	defer os.RemoveAll(tmp)
	report, _, err := stage(ctx, ref, tmp, nil, false)
	return report, err
}

func stage(ctx context.Context, ref PackageRef, dir string, tr http.RoundTripper, durable bool) (VerifyReport, string, error) {
	var report VerifyReport
	if err := ctx.Err(); err != nil {
		return report, "", err
	}
	if ref.SHA256 != "" {
		var digest [sha256.Size]byte
		if len(ref.SHA256) != hex.EncodedLen(len(digest)) {
			return report, "", errors.New("SHA-256 must be 64 hexadecimal characters")
		}
		if _, err := hex.Decode(digest[:], []byte(ref.SHA256)); err != nil {
			return report, "", err
		}
	}
	dst, err := os.OpenRoot(dir)
	if err != nil {
		return report, "", err
	}
	defer dst.Close()
	in := intake{root: dst, names: make(map[string]string), left: maxPayload, durable: durable}
	archive, err := readSource(ctx, ref.Source, dir, tr, in.put)
	if err != nil {
		return report, "", err
	}
	report, err = audit(ctx, dir)
	if err != nil {
		return VerifyReport{}, "", err
	}
	tree := report.SHA256
	if archive != "" {
		report.SHA256 = archive
	}
	if ref.SHA256 != "" && !strings.EqualFold(report.SHA256, ref.SHA256) {
		return VerifyReport{}, "", errors.New("package SHA-256 mismatch")
	}
	return report, tree, nil
}

func inside(dir, name string) bool {
	src, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return true
	}
	src, err = filepath.Abs(src)
	if err != nil {
		return true
	}
	rel, err := filepath.Rel(src, name)
	return err == nil && filepath.IsLocal(rel)
}

func readSource(ctx context.Context, source, dir string, tr http.RoundTripper, put fileSink) (string, error) {
	gh := strings.HasPrefix(source, "gh:")
	var r io.ReadCloser
	var err error
	if gh {
		r, err = fetch(ctx, source, tr)
	} else {
		if !local(source) {
			return "", errors.New("expected local directory, .tar.gz or gh:owner/repo[@ref]")
		}
		st, err := os.Lstat(source)
		if err != nil {
			return "", err
		}
		if st.IsDir() {
			if inside(source, dir) {
				return "", errors.New("cannot install a package inside itself")
			}
			return "", walk(ctx, source, put)
		}
		if !st.Mode().IsRegular() || st.Size() > maxCompressed || !strings.HasSuffix(strings.ToLower(source), ".tar.gz") {
			return "", errors.New("expected a regular .tar.gz within the archive size limit")
		}
		f, err := os.Open(source)
		if err != nil {
			return "", err
		}
		r = f
	}
	if err != nil {
		return "", err
	}
	defer r.Close()
	return unpack(ctx, r, gh, put)
}

func audit(ctx context.Context, dir string) (VerifyReport, error) {
	var report VerifyReport
	if err := ctx.Err(); err != nil {
		return report, err
	}
	loaded, err := modpkg.Load(ctx, dir, nil)
	if err != nil {
		return report, err
	}
	if err := loaded.Validate(true); err != nil {
		return report, err
	}
	digest, err := treeDigest(ctx, dir)
	if err != nil {
		return report, err
	}
	m := loaded.Manifest.Mod
	caps := CapabilityPreview{Requested: m.Capabilities, Entry: m.Entry}
	if m.Schema == 0 {
		caps.Requested = append(caps.Requested, "dom")
	}
	slices.Sort(caps.Requested)
	for _, c := range caps.Requested {
		if host, ok := strings.CutPrefix(c, "net:"); ok {
			caps.Hosts = append(caps.Hosts, host)
		} else if c == "net" {
			caps.Hosts = append(caps.Hosts, "*")
		}
	}
	return VerifyReport{ID: m.ID, Version: m.Version, Targets: m.Targets, Capabilities: caps, SHA256: digest}, nil
}

// The verified lock covers files. Include empty directories too so undo
// preserves a directory the user added after installation.
func treeDigest(ctx context.Context, dir string) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			io.WriteString(h, name+"\x00")
		} else if !d.Type().IsRegular() {
			return fmt.Errorf("unsupported package path %q", name)
		}
		return ctx.Err()
	})
	if err != nil {
		return "", err
	}
	lock, err := os.OpenInRoot(dir, "voodoo.lock")
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if _, err := io.Copy(h, io.LimitReader(lock, 1<<20)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
