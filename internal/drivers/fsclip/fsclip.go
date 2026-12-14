package fsclip

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"voodoo/internal/graph"
)

type sample struct {
	data string
	stamp
	mode           os.FileMode
	sequence       uint32
	text, writable bool
	revision       uint64
}

type receipt struct {
	id            string
	node          graph.NodeID
	before, after sample
	wal           *recovery
}

type Driver struct {
	mu                 sync.Mutex
	files              files
	clip, write, owned bool
	current            map[graph.NodeID]sample
	revision, sequence uint64
	undo               []receipt
	saved              int
	watchers           map[*watch]struct{}
	cancel             context.CancelFunc
	wg                 sync.WaitGroup
	close              sync.Once
	closeErr           error
}

func New(path string, clipboard, write bool) (*Driver, error) {
	if path == "" && !clipboard {
		return nil, errors.New("fsclip: specify --path or --clipboard")
	}
	if clipboard && !clipboardSupported {
		return nil, errors.New("fsclip: clipboard requires Windows")
	}
	d := &Driver{clip: clipboard, write: write, owned: os.Getenv("VOODOO_VDP_OWNED") == "1", watchers: make(map[*watch]struct{})}
	if path != "" {
		if err := d.files.open(path); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (*Driver) ID() string               { return "fsclip" }
func (*Driver) Kind() graph.ProviderKind { return graph.VDP }

func (d *Driver) refresh(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.watchers == nil {
		return graph.ErrClosed
	}
	next := make(map[graph.NodeID]sample, len(d.current))
	if d.files.root != nil {
		if err := d.files.scan(next); err != nil {
			return err
		}
	}
	if d.clip {
		prev, ok := d.current["clipboard"]
		if !ok || prev.sequence == 0 || clipSequence() != prev.sequence {
			var err error
			prev, err = clipboardText(nil, "")
			if err != nil {
				return err
			}
		}
		next["clipboard"] = prev
	}
	for id, s := range next {
		prev, ok := d.current[id]
		s.revision = prev.revision
		if !ok || s != prev {
			d.revision++
			s.revision = d.revision
		}
		next[id] = s
	}
	d.current = next
	return nil
}

func (d *Driver) node(id graph.NodeID, s sample) graph.Node {
	n := graph.Node{ID: id, Provider: d.ID(), Kind: d.Kind(), Revision: s.revision}
	if s.text {
		raw, _ := json.Marshal(s.data)
		n.Cells = append(n.Cells, graph.StateCell{Name: "text", Value: raw, Writable: d.write && s.writable, Revision: s.revision})
	}
	if id == "clipboard" {
		n.Role, n.Name = "clipboard", "Clipboard"
		n.Cells = append(n.Cells, graph.StateCell{Name: "sequence", Value: strconv.AppendUint(nil, uint64(s.sequence), 10), Revision: s.revision})
	} else {
		n.Role, n.Name = "file", strings.TrimPrefix(string(id), "file/")
		hash, _ := json.Marshal(s.SHA256)
		n.Cells = append(n.Cells, graph.StateCell{Name: "sha256", Value: hash, Revision: s.revision})
	}
	return n
}

func (d *Driver) Query(ctx context.Context, q graph.Selector) ([]graph.Node, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.refresh(ctx); err != nil {
		return nil, err
	}
	out := make([]graph.Node, 0, len(d.current))
	for _, id := range slices.Sorted(maps.Keys(d.current)) {
		out = append(out, d.node(id, d.current[id]))
	}
	return graph.Filter(out, q)
}

func (d *Driver) Read(ctx context.Context, ref graph.CellRef) (graph.StateCell, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.refresh(ctx); err != nil {
		return graph.StateCell{}, err
	}
	if s, ok := d.current[ref.Node]; ok {
		for _, cell := range d.node(ref.Node, s).Cells {
			if cell.Name == ref.Name {
				return cell, nil
			}
		}
	}
	return graph.StateCell{}, errors.New("fsclip: unknown cell")
}

func (*Driver) Invoke(context.Context, graph.Action) (graph.Effect, error) {
	return graph.Effect{}, graph.ErrUnsupported
}

func (d *Driver) replace(ctx context.Context, id graph.NodeID, before sample, data string, r *recovery) (sample, error) {
	var after sample
	var err error
	if id == "clipboard" {
		after, err = clipboardText(&before, data)
	} else {
		after, err = d.files.replace(ctx, id, before, data, r)
	}
	if err != nil {
		return sample{}, err
	}
	return d.applied(id, after), nil
}

func (d *Driver) applied(id graph.NodeID, after sample) sample {
	d.revision++
	after.revision = d.revision
	d.current[id] = after
	d.emit(id, after)
	return after
}

func (d *Driver) Write(ctx context.Context, w graph.Write) (graph.Effect, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var data *string
	if !d.write {
		return graph.Effect{}, graph.ErrUnsupported
	}
	if w.Cell.Name != "text" || !utf8.Valid(w.Value) || json.Unmarshal(w.Value, &data) != nil || data == nil || strings.IndexByte(*data, 0) >= 0 {
		return graph.Effect{}, errors.New("fsclip: expected authorized text write")
	}
	if err := d.refresh(ctx); err != nil {
		return graph.Effect{}, err
	}
	id := w.Cell.Node
	prev := d.current[id]
	if !prev.writable {
		return graph.Effect{}, errors.New("fsclip: not a writable text source")
	}
	if w.Expected != nil && *w.Expected != prev.revision {
		return graph.Effect{}, errChanged
	}
	limit := maxClipboard
	if id != "clipboard" {
		limit = maxFilesBytes
		for other, s := range d.current {
			if other != id && other != "clipboard" {
				limit -= len(s.data)
			}
		}
	}
	size := len(prev.data) + len(*data)
	if len(*data) > limit || len(d.undo) >= 4096 || d.saved+size > 4<<20 {
		return graph.Effect{}, errors.New("fsclip: write or rollback history exceeds limits")
	}
	r, err := d.prepare(ctx, id, prev, *data)
	if err != nil {
		return graph.Effect{}, err
	}
	after, err := d.replace(ctx, id, prev, *data, r)
	if err != nil {
		// A failed SetClipboardData can also fail while restoring its backup.
		// Retain the claim unless the old text is verifiably present.
		if r != nil && id == "clipboard" {
			current, readErr := clipboardText(nil, "")
			if readErr != nil || !current.text || current.data != prev.data {
				return graph.Effect{}, err
			}
		}
		return graph.Effect{}, errors.Join(err, r.release())
	}
	token := strconv.FormatUint(after.revision, 10)
	d.undo = append(d.undo, receipt{token, id, prev, after, r})
	d.saved += size
	value, _ := json.Marshal(*data)
	return graph.Effect{Value: value, UndoID: token}, nil
}

func (d *Driver) Rollback(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for i := len(d.undo) - 1; i >= 0; i-- {
		if d.undo[i].id != id {
			continue
		}
		for _, later := range d.undo[i+1:] {
			if later.node == d.undo[i].node {
				return errors.New("fsclip: roll back later writes first")
			}
		}
		return d.restore(i)
	}
	return errors.New("fsclip: unknown rollback receipt")
}

func (d *Driver) restore(i int) error {
	r := d.undo[i]
	var restored sample
	if r.wal != nil && r.node != "clipboard" {
		if err := r.wal.restore(&d.files); err != nil {
			return err
		}
		delete(d.files.backups, ".voodoo-"+r.wal.Key+".prev")
		restored = d.applied(r.node, r.before)
	} else {
		var err error
		restored, err = d.replace(context.Background(), r.node, r.after, r.before.data, nil)
		if err != nil {
			return err
		}
	}
	// Restoring in memory changes the clipboard sequence or file identity.
	// Advance only a receipt that was contiguous with the restored write.
	if r.node == "clipboard" || r.wal == nil {
		for j := i - 1; j >= 0; j-- {
			if d.undo[j].node == r.node {
				if d.undo[j].after.sequence == r.before.sequence && d.undo[j].after.stamp == r.before.stamp {
					d.undo[j].after = restored
				}
				break
			}
		}
	}
	d.undo = slices.Delete(d.undo, i, i+1)
	d.saved -= len(r.before.data) + len(r.after.data)
	return r.wal.release()
}

func (d *Driver) Close() error {
	d.close.Do(func() {
		d.mu.Lock()
		for w := range d.watchers {
			d.drop(w)
		}
		d.watchers = nil
		failed := make(map[graph.NodeID]bool)
		for i := len(d.undo) - 1; i >= 0; i-- {
			id := d.undo[i].node
			if !failed[id] {
				if err := d.restore(i); err != nil {
					failed[id] = true
					d.closeErr = errors.Join(d.closeErr, err)
				}
			}
		}
		d.undo, d.current = nil, nil
		if d.files.root != nil {
			d.closeErr = errors.Join(d.closeErr, d.files.root.Close())
		}
		d.mu.Unlock()
		d.wg.Wait()
	})
	return d.closeErr
}
