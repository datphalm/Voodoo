package graft

import (
	"encoding/binary"
	"errors"
	"os"
	"sync"
	"sync/atomic"
)

type Rect struct {
	Left   int32 `json:"left"`
	Top    int32 `json:"top"`
	Right  int32 `json:"right"`
	Bottom int32 `json:"bottom"`
}

type Options struct {
	Destination Rect   `json:"destination"`
	Source      Rect   `json:"source"`
	Opacity     uint8  `json:"opacity"`
	ClientOnly  bool   `json:"clientOnly"`
	Fit         string `json:"fit,omitempty"`
}

var registrations atomic.Int64

// Active counts successfully registered thumbnails still owned by this process.
func Active() int64 { return registrations.Load() }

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
	registrations.Add(1)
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

// A fixed destination can still need a new crop after a source resize.
func (t *Thumbnail) Refresh() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.handle == 0 || t.options.Destination != (Rect{}) && t.options.Fit == "" {
		return nil
	}
	return t.apply(t.options)
}

func (t *Thumbnail) apply(opts Options) error {
	if t.handle == 0 {
		return os.ErrClosed
	}
	if opts.Fit != "" && (opts.Fit != "cover" || opts.Source != (Rect{})) {
		return errors.New("graft fit must be cover with no fixed source rectangle")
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
	registrations.Add(-1)
	return nil
}

func (r Rect) valid() bool {
	return r.Left >= 0 && r.Top >= 0 && r.Right > r.Left && r.Bottom > r.Top
}

// Restrict the source in whole pixels. DWM scales both axes into Destination.
func cover(src, dst Rect) (Rect, error) {
	if !src.valid() || !dst.valid() {
		return Rect{}, errors.New("graft needs nonempty window bounds")
	}
	sw, sh := int64(src.Right-src.Left), int64(src.Bottom-src.Top)
	dw, dh := int64(dst.Right-dst.Left), int64(dst.Bottom-dst.Top)
	if sw*dh > sh*dw {
		width := max(int64(1), (sh*dw+dh/2)/dh)
		src.Left += int32((sw - width) / 2)
		src.Right = src.Left + int32(width)
	} else {
		height := max(int64(1), (sw*dh+dw/2)/dw)
		src.Top += int32((sh - height) / 2)
		src.Bottom = src.Top + int32(height)
	}
	return src, nil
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
		if !r.valid() {
			return b, errors.New("graft requires nonempty, nonnegative rectangles")
		}
		for j, n := range [4]int32{r.Left, r.Top, r.Right, r.Bottom} {
			binary.LittleEndian.PutUint32(b[4+16*i+4*j:], uint32(n))
		}
	}
	return b, nil
}
