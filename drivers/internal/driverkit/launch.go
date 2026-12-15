package driverkit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"strings"
)

// LaunchOptions are supplied by the local operator at process startup.
// Neither the wire protocol nor an exported recipe accepts these fields.
type LaunchOptions struct {
	path, digest string
	pins         launchPins
	verified     bool
}

func LaunchFlags() *LaunchOptions {
	o := &LaunchOptions{}
	flag.StringVar(&o.path, "launch", "", "absolute local developer test target")
	flag.StringVar(&o.digest, "allow-sha256", "", "approved SHA-256 of the launch target")
	return o
}

func (o *LaunchOptions) Enabled() bool {
	return o != nil && (o.path != "" || o.digest != "")
}

func (o *LaunchOptions) Validate() error {
	if !o.Enabled() {
		return nil
	}
	path := filepath.FromSlash(o.path)
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || filepath.Clean(path) != path ||
		strings.ContainsAny(path[2:], ":\r\n\x00") || strings.HasSuffix(path, " ") || strings.HasSuffix(path, ".") {
		return errors.New("launch requires an absolute, canonical local file")
	}
	if decoded, err := hex.DecodeString(o.digest); err != nil || len(decoded) != sha256.Size {
		return errors.New("launch requires a reviewed SHA-256 digest")
	}
	return nil
}

func (o *LaunchOptions) Pin(extension string) (string, error) {
	if !o.Enabled() || !strings.EqualFold(filepath.Ext(o.path), extension) {
		return "", errors.New("target does not match selected runtime")
	}
	if err := o.Validate(); err != nil {
		return "", err
	}
	path := filepath.FromSlash(o.path)
	if o.verified {
		return path, nil
	}
	f, err := o.pins.Target(path)
	if err != nil {
		return "", errors.Join(err, o.Close())
	}
	const limit = 128 << 20
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, limit+1))
	want, _ := hex.DecodeString(o.digest)
	if err != nil || n == 0 || n > limit || !bytes.Equal(hash.Sum(nil), want) {
		return "", errors.Join(errors.New("target size or SHA-256 mismatch"), err, o.Close())
	}
	o.verified = true
	return path, nil
}

// PinCompanions holds a fixed list of runtime assets for a verified launch.
// The operator approves the target digest. Companions are trusted local
// build outputs, not files selected by the wire protocol.
func (o *LaunchOptions) PinCompanions(dir string, files ...string) error {
	if !o.Enabled() || !o.verified {
		return errors.New("verify launch target before pinning runtime assets")
	}
	for _, name := range files {
		if !filepath.IsLocal(name) || filepath.Base(name) != name {
			return errors.Join(errors.New("invalid runtime asset"), o.Close())
		}
		if _, err := o.pins.Target(filepath.Join(dir, name)); err != nil {
			return errors.Join(err, o.Close())
		}
	}
	return nil
}

func (o *LaunchOptions) Close() error {
	if o == nil {
		return nil
	}
	o.verified = false
	return o.pins.Close()
}
