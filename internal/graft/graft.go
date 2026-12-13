package graft

import (
	"encoding/binary"
	"errors"
	"os"
	"sync"
)

type Rect struct {
	Left   int32 `json:"left"`
	Top    int32 `json:"top"`
	Right  int32 `json:"right"`
	Bottom int32 `json:"bottom"`
}

type Options struct {
	Destination Rect  `json:"destination"`
	Source      Rect  `json:"source"`
	Opacity     uint8 `json:"opacity"`
	ClientOnly  bool  `json:"clientOnly"`
}

type Thumbnail struct {
	mu                          sync.Mutex
	destination, source, handle uintptr
	cropped                     bool
	options                     Options
}

func Attach(destination, source uintptr, opts Options) (*Thumbnail, error) {
	if destination == 0 || source == 0 || destination == source {
		return nil, errors.New("graft requires two distinct top-level windows")
	}
	t := &Thumbnail{destination: destination, source: source}
	if err := t.register(); err != nil {
		return nil, err
	}
	if err := t.Update(opts); err != nil {
		return nil, errors.Join(err, t.Close())
	}
	return t, nil
}

func (t *Thumbnail) Update(opts Options) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.apply(opts)
}

func (t *Thumbnail) Closed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.handle == 0
}

// Refresh follows a resized destination unless a fixed rectangle was specified.
func (t *Thumbnail) Refresh() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.handle == 0 || t.options.Destination != (Rect{}) {
		return nil
	}
	return t.apply(t.options)
}

func (t *Thumbnail) apply(opts Options) error {
	if t.handle == 0 {
		return os.ErrClosed
	}
	original := opts
	if err := t.resolve(&opts); err != nil {
		return err
	}
	data, err := properties(opts)
	if err != nil {
		return err
	}
	if err := t.update(&data); err != nil {
		return err
	}
	t.cropped = opts.Source != (Rect{})
	t.options = original
	return nil
}

func (t *Thumbnail) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.handle == 0 {
		return nil
	}
	if err := t.unregister(); err != nil {
		return err
	}
	t.handle = 0
	return nil
}

// dwmapi.h uses pshpack1 even on amd64. The BOOLs begin at offsets 37 and 41.
func properties(o Options) ([45]byte, error) {
	var b [45]byte
	const destination, source, opacity, visible, clientOnly = 1, 2, 4, 8, 16
	b[0] = destination | opacity | visible | clientOnly
	b[36], b[37] = o.Opacity, 1
	if o.ClientOnly {
		b[41] = 1
	}
	for i, r := range [2]Rect{o.Destination, o.Source} {
		if i == 1 {
			if r == (Rect{}) {
				break
			}
			b[0] |= source
		}
		if r.Left < 0 || r.Top < 0 || r.Right <= r.Left || r.Bottom <= r.Top {
			return b, errors.New("graft requires nonempty, nonnegative rectangles")
		}
		for j, n := range [4]int32{r.Left, r.Top, r.Right, r.Bottom} {
			binary.LittleEndian.PutUint32(b[4+16*i+4*j:], uint32(n))
		}
	}
	return b, nil
}
