package ghost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type Dispatcher interface {
	Click(ctx context.Context, x, y int) error
	Key(ctx context.Context, key string) error
	Text(ctx context.Context, text string) error
}

type Window struct {
	hwnd, thread uintptr
	pid          uint32
}

type CDP struct {
	Session string
	Call    func(context.Context, string, string, any, any) error
}

var _ Dispatcher = (*Window)(nil)
var _ Dispatcher = CDP{}

type keySpec struct {
	key, code string
	vk        uint32
}

var special = map[string]uint32{
	"Backspace": 8, "Tab": 9, "Enter": 13, "Escape": 27, "Space": 32,
	"PageUp": 33, "PageDown": 34, "End": 35, "Home": 36, "ArrowLeft": 37,
	"ArrowUp": 38, "ArrowRight": 39, "ArrowDown": 40, "Insert": 45, "Delete": 46,
}

func lookup(name string) (keySpec, error) {
	if vk, ok := special[name]; ok {
		code := name
		if name == "Space" {
			name = " "
		}
		return keySpec{name, code, vk}, nil
	}
	if len(name) == 1 {
		upper := strings.ToUpper(name)
		switch {
		case upper[0] >= 'A' && upper[0] <= 'Z':
			return keySpec{name, "Key" + upper, uint32(upper[0])}, nil
		case name[0] >= '0' && name[0] <= '9':
			return keySpec{name, "Digit" + name, uint32(name[0])}, nil
		}
	}
	return keySpec{}, fmt.Errorf("unsupported key %q", name)
}

func validText(s string) error {
	if s == "" || len(s) > 4096 || !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0 {
		return errors.New("text must be 1–4096 UTF-8 bytes without NUL")
	}
	return nil
}

func (c CDP) dispatch(ctx context.Context, method string, args map[string]any) error {
	if c.Call == nil || c.Session == "" {
		return errors.New("ghost requires an attached CDP page session")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.Call(ctx, c.Session, method, args, nil)
}

func (c CDP) pair(ctx context.Context, method string, down, up map[string]any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := c.dispatch(ctx, method, down)
	if err != nil && ctx.Err() == nil {
		return err
	}
	// Cancellation can arrive after CDP sent the press but before its reply.
	release, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	return errors.Join(err, c.dispatch(release, method, up))
}

func (c CDP) Click(ctx context.Context, x, y int) error {
	if x < 0 || y < 0 || x > 32767 || y > 32767 {
		return errors.New("invalid click position")
	}
	event := func(kind string, buttons int) map[string]any {
		return map[string]any{"type": kind, "x": x, "y": y, "button": "left", "buttons": buttons, "clickCount": 1}
	}
	return c.pair(ctx, "Input.dispatchMouseEvent", event("mousePressed", 1), event("mouseReleased", 0))
}

func (c CDP) Key(ctx context.Context, name string) error {
	k, err := lookup(name)
	if err != nil {
		return err
	}
	event := func(kind string) map[string]any {
		return map[string]any{"type": kind, "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "nativeVirtualKeyCode": k.vk}
	}
	down := event("keyDown")
	if len(k.key) == 1 {
		down["text"] = k.key
	} else if k.key == "Enter" {
		down["text"] = "\r"
	}
	return c.pair(ctx, "Input.dispatchKeyEvent", down, event("keyUp"))
}

func (c CDP) Text(ctx context.Context, s string) error {
	if err := validText(s); err != nil {
		return err
	}
	return c.dispatch(ctx, "Input.insertText", map[string]any{"text": s})
}
