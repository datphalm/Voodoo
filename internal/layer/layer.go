package layer

import (
	"context"
	"errors"
	"strings"
	"sync"
	"unicode/utf8"

	"voodoo/internal/graft"
)

type Options struct {
	X, Y, Width, Height int32
	Opacity             uint8
	Text                string
	Dock, Frame         string
	PaintFrame          func(uintptr, int32, int32, string) `json:"-"`
	presence            bool
}

type Overlay struct {
	hwnd uintptr
	done chan struct{}
	err  error

	mu           sync.Mutex
	wake         uintptr
	stopping     bool
	text         string
	mirror       *graft.Thumbnail
	mirrorSource uintptr
	hud          *Presence
}

func validText(text string) bool {
	return len(text) <= 1024 && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func Attach(ctx context.Context, target uintptr, opts Options) (*Overlay, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if target == 0 || target == 0xffff || uint64(target) > 0xffffffff || !validText(opts.Text) || opts.Width < 0 || opts.Height < 0 || opts.Width > 16384 || opts.Height > 16384 {
		return nil, errors.New("invalid overlay window, size or text")
	}
	if opts.Dock != "" && opts.Dock != "bottom-right" || opts.Frame != "" && opts.Frame != "portal" || (opts.Frame != "") != (opts.PaintFrame != nil) {
		return nil, errors.New("unsupported layer dock or frame")
	}
	o := &Overlay{done: make(chan struct{}), text: opts.Text}
	if opts.presence {
		o.hud = &Presence{}
	}
	ready := make(chan struct{})
	go func() {
		o.err = o.run(ctx, target, opts, ready)
		close(o.done)
	}()
	select {
	case <-ready:
		return o, nil
	case <-o.done:
		return nil, o.err
	}
}

func (o *Overlay) HWND() uintptr         { return o.hwnd }
func (o *Overlay) Done() <-chan struct{} { return o.done }

// Rapid status updates coalesce before the next paint.
func (o *Overlay) SetText(text string) error {
	if !validText(text) {
		return errors.New("overlay text must be at most 1024 UTF-8 bytes without NUL")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stopping || o.wake == 0 {
		return errors.New("overlay closed")
	}
	if o.text == text {
		return nil
	}
	o.text = text
	return o.signal()
}

// Graft owns one DWM relationship and unregisters it before releasing the HWND.
func (o *Overlay) Graft(source uintptr, opts graft.Options) (*graft.Thumbnail, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stopping || o.wake == 0 {
		return nil, errors.New("overlay closed")
	}
	if o.hud != nil {
		return nil, errors.New("presence overlay cannot host a thumbnail")
	}
	if o.mirror != nil && !o.mirror.Closed() {
		return nil, errors.New("overlay already has a thumbnail")
	}
	t, err := graft.Attach(o.hwnd, source, opts)
	if err == nil {
		o.mirror, o.mirrorSource = t, source
		if err = o.signal(); err != nil {
			return nil, errors.Join(err, t.Close())
		}
	}
	return t, err
}

func (o *Overlay) stop() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stopping || o.wake == 0 {
		return nil
	}
	if err := o.signal(); err != nil {
		return err
	}
	o.stopping = true
	return nil
}

func (o *Overlay) Close() error {
	if err := o.stop(); err != nil {
		return err
	}
	<-o.done
	return o.err
}
