package fsclip

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
)

type stamp struct {
	Identity string `json:"identity"`
	SHA256   string `json:"sha256"`
}

type recovery struct {
	Key              string      `json:"key"`
	Path             string      `json:"path,omitempty"`
	Mode             os.FileMode `json:"mode,omitempty"`
	Original, Result stamp
	Protected        []byte `json:"protected,omitempty"`
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (d *Driver) prepare(ctx context.Context, id graph.NodeID, prev sample, data string) (*recovery, error) {
	if !d.owned {
		return nil, nil
	}
	r := &recovery{Key: rand.Text()}
	if id == "clipboard" {
		text, _ := json.Marshal([2]string{prev.data, data})
		var err error
		r.Protected, err = protect(text, false)
		if err != nil {
			return nil, err
		}
	} else {
		r.Path = filepath.Join(d.files.root.Name(), strings.TrimPrefix(string(id), "file/"))
		r.Mode = prev.mode
		r.Original = prev.stamp
		r.Result.SHA256 = digest([]byte(data))
	}
	return r, r.record(ctx)
}

func (r *recovery) record(ctx context.Context) error {
	raw, _ := json.Marshal(r)
	return journal.Default().Claim(ctx, journal.ResourceClaim{ID: r.Key, Kind: "fsclip", Receipt: raw})
}

func (r *recovery) release() error {
	if r == nil {
		return nil
	}
	return journal.Default().Release(context.Background(), r.Key)
}

// Claims are authenticated by the enclosing WAL. The filenames of the two
// private siblings derive only from the random claim key.
func Recover(ctx context.Context, data json.RawMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var r recovery
	if json.Unmarshal(data, &r) != nil || len(r.Key) != 26 || !graph.ValidProviderID(r.Key) {
		return errors.New("fsclip: invalid receipt")
	}
	if len(r.Protected) > 0 {
		plain, err := protect(r.Protected, true)
		if err != nil {
			return err
		}
		var pair []string
		if json.Unmarshal(plain, &pair) != nil || len(pair) != 2 || len(pair[0]) > maxClipboard {
			return errChanged
		}
		current, err := clipboardText(nil, "")
		if err != nil {
			return err
		}
		if !current.text {
			return errChanged
		}
		if current.data == pair[0] {
			return nil
		}
		if current.data != pair[1] {
			return errChanged
		}
		_, err = clipboardText(&current, pair[0])
		return err
	}
	if !filepath.IsAbs(r.Path) || r.Path != filepath.Clean(r.Path) || r.Original.Identity == "" {
		return errChanged
	}
	root, err := os.OpenRoot(filepath.Dir(r.Path))
	if err != nil {
		return err
	}
	defer root.Close()
	return r.restore(&files{root: root})
}

func (r *recovery) restore(f *files) error {
	name := filepath.Base(r.Path)
	saved, tmp := ".voodoo-"+r.Key+".prev", ".voodoo-"+r.Key+".next"
	current, err := f.read(name)
	if err != nil {
		return err
	}
	prev, err := f.read(saved)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Older receipts do not carry a mode. For new claims neither a user
	// permission change nor a modified backup may be overwritten.
	if r.Mode != 0 && (current.mode != r.Mode || err == nil && prev.mode != r.Mode) {
		return errChanged
	}
	if err == nil && prev.stamp != r.Original {
		return errChanged
	}
	switch current.stamp {
	case r.Result:
		if err != nil {
			return err
		}
		return f.root.Rename(saved, name)
	case r.Original:
		if err == nil {
			if err := f.root.Remove(saved); err != nil {
				return err
			}
		}
		stage, err := f.read(tmp)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		// A crash can interrupt staging before any bytes have been written.
		if r.Result.Identity == "" && len(stage.data) != 0 || r.Result.Identity != "" && stage.Identity != r.Result.Identity {
			return errChanged
		}
		return f.root.Remove(tmp)
	default:
		return errChanged
	}
}
