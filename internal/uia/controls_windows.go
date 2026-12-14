package uia

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"voodoo/internal/graph"
)

type controls struct {
	apartment
	opts    Options
	started uint64
	pending []Receipt
	bytes   int
}

func processStart(pid uint32) (uint64, error) {
	h, err := syscall.OpenProcess(0x1000, false, pid) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(h)
	var born, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &born, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	return uint64(born.HighDateTime)<<32 | uint64(born.LowDateTime), nil
}

func (c *controls) checkOwner() error {
	born, err := processStart(c.opts.PID)
	if err != nil {
		return err
	}
	if born != c.started {
		return errors.New("UIA process identity changed")
	}
	return nil
}

func stableID(id graph.NodeID) bool {
	// Fallback IDs encode tree positions. They can be reused after a reorder.
	return id != "" && id[0] != 'w' && !strings.ContainsRune(string(id), '~')
}

type control struct {
	*object
	hwnd       uintptr
	threeState bool
}

func (c *controls) bind(ctx context.Context, hwnd uintptr, id graph.NodeID, action string) (control, error) {
	var spec *pattern
	switch action {
	case "invoke":
		spec = &invokePattern
	case "set-value":
		spec = &valuePattern
	case "toggle":
		spec = &togglePattern
	case "select", "remove-from-selection":
		spec = &itemPattern
	default:
		return control{}, errors.New("unknown UIA action")
	}
	if !stableID(id) {
		return control{}, errors.New("UIA action requires a runtime ID")
	}
	if err := c.checkOwner(); err != nil {
		return control{}, err
	}
	o := c.opts
	if hwnd != 0 {
		if o.HWND != 0 && o.HWND != hwnd {
			return control{}, errors.New("UIA window outside scope")
		}
		o.HWND = hwnd
	}
	var p control
	var failure error
	err := c.walk(ctx, ctx, o, func(root uintptr, e *object, _, node graph.NodeID) bool {
		if node != id {
			return false
		}
		if uint32(e.number(20)) != o.PID || e.number(35) != 0 || e.number(28) != 1 {
			failure = errors.New("UIA control disabled, protected or outside scope")
			return true
		}
		p.hwnd = root
		p.object, failure = e.pattern(spec)
		if action == "toggle" && failure == nil {
			var h uintptr
			if e.get(36, unsafe.Pointer(&h)) >= 0 && h != 0 {
				style, _, _ := windowStyle.Call(h, 0xfffffff0) // GWL_STYLE
				p.threeState = style&15 == 5 || style&15 == 6
			}
		}
		return true
	})
	if err != nil {
		p.object.release()
		return control{}, err
	}
	if failure != nil {
		return control{}, failure
	}
	if p.object == nil {
		return control{}, fmt.Errorf("UIA node %q not found in scope", id)
	}
	return p, nil
}

func (p control) state(r Receipt) (json.RawMessage, error) {
	switch r.Action {
	case "set-value":
		v, err := p.currentValue()
		if err != nil {
			return nil, err
		}
		if len(v) > maxValue {
			return nil, errors.New("UIA value exceeds rollback limit")
		}
		return json.Marshal(v)
	case "toggle":
		n := p.number(4)
		if n < 0 || n > 2 {
			return nil, errors.New("invalid UIA toggle state")
		}
		return json.RawMessage{'0' + byte(n)}, nil
	case "select", "remove-from-selection":
		ids, err := p.selection(r.PID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(ids)
	}
	return nil, errors.New("UIA action has no reversible state")
}

func (p control) nextToggle(state byte) json.RawMessage {
	if state == '0' || state == '1' && p.threeState {
		return json.RawMessage{state + 1}
	}
	return json.RawMessage{'0'}
}

func (p control) desired(r Receipt, args json.RawMessage) (json.RawMessage, error) {
	switch r.Action {
	case "set-value":
		if p.number(5) != 0 {
			return nil, ErrReadOnly
		}
		v, err := decodeValue(args)
		if err != nil {
			return nil, err
		}
		return json.Marshal(v)
	case "toggle":
		return p.nextToggle(r.Before[0]), nil
	case "select":
		return json.Marshal([]graph.NodeID{r.Node})
	default:
		var ids []graph.NodeID
		if err := json.Unmarshal(r.Before, &ids); err != nil {
			return nil, err
		}
		return json.Marshal(slices.DeleteFunc(ids, func(id graph.NodeID) bool { return id == r.Node }))
	}
}

func (c *controls) selection(ctx context.Context, p control, r Receipt, apply bool) error {
	var ids []graph.NodeID
	if err := json.Unmarshal(r.Before, &ids); err != nil || ids == nil || len(ids) > 64 {
		return errors.New("invalid UIA selection receipt")
	}
	if len(ids) == 0 {
		if apply {
			return p.call(5)
		}
		return nil
	}
	owner, err := p.container(r.PID)
	if err != nil {
		return err
	}
	group := owner.id("")
	owner.release()
	if !stableID(group) {
		return errors.New("UIA selection container lacks a runtime ID")
	}
	items := make([]control, 0, len(ids))
	for _, id := range ids {
		item, err := c.bind(ctx, r.HWND, id, "select")
		if err != nil {
			return err
		}
		defer item.release()
		parent, err := item.container(r.PID)
		if err != nil {
			return err
		}
		same := parent.id("") == group
		parent.release()
		if !same {
			return errors.New("UIA selection container changed")
		}
		items = append(items, item)
	}
	if apply {
		for i, item := range items {
			if err := item.call(3 + min(i, 1)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *controls) change(ctx context.Context, m mutation) (graph.Effect, error) {
	if err := ctx.Err(); err != nil {
		return graph.Effect{}, err
	}
	if m.restore != nil {
		return graph.Effect{}, c.restore(ctx, *m.restore)
	}
	if m.undo != "" {
		i := slices.IndexFunc(c.pending, func(r Receipt) bool { return r.ID == m.undo })
		if i < 0 {
			return graph.Effect{}, errors.New("unknown UIA receipt")
		}
		return graph.Effect{}, c.undo(ctx, i)
	}
	a := m.action
	p, err := c.bind(ctx, 0, a.Node, a.Name)
	if err != nil {
		return graph.Effect{}, err
	}
	defer p.release()
	if len(a.Args) > 0 && a.Name != "set-value" && string(a.Args) != "null" && string(a.Args) != "{}" {
		return graph.Effect{}, errors.New("unexpected arguments for UIA control action")
	}
	if a.Name == "invoke" {
		if err := ctx.Err(); err != nil {
			return graph.Effect{}, err
		}
		return graph.Effect{}, p.call(3)
	}
	r := Receipt{ID: rand.Text(), PID: c.opts.PID, HWND: p.hwnd, ProcessStart: c.started, Node: a.Node, Action: a.Name}
	r.Before, err = p.state(r)
	if err != nil {
		return graph.Effect{}, err
	}
	if m.want != nil && !bytes.Equal(m.want, r.Before) {
		return graph.Effect{}, errors.New("UIA revision conflict")
	}
	r.After, err = p.desired(r, a.Args)
	if err != nil {
		return graph.Effect{}, err
	}
	// A prior selection can include siblings outside a child HWND scope.
	if isSelection(a.Name) && !bytes.Equal(r.Before, r.After) {
		if err := c.selection(ctx, p, r, false); err != nil {
			return graph.Effect{}, err
		}
	}
	size := len(r.Before) + len(r.After)
	if len(c.pending) >= 1024 || c.bytes+size > 8<<20 {
		return graph.Effect{}, errors.New("UIA receipt limit reached")
	}
	if j := c.opts.Journal; j != nil {
		if err := ctx.Err(); err != nil {
			return graph.Effect{}, err
		}
		if err := j.Claim(ctx, r); err != nil {
			return graph.Effect{}, err
		}
	}
	c.pending = append(c.pending, r)
	c.bytes += size
	if !bytes.Equal(r.Before, r.After) {
		var attempted bool
		now, err := p.state(r)
		if err == nil && !bytes.Equal(now, r.Before) {
			err = errors.New("UIA value changed before mutation")
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			attempted = true
			switch r.Action {
			case "set-value":
				err = p.setValue(r.After)
			case "remove-from-selection":
				err = p.call(5)
			default:
				err = p.call(3)
			}
			if err == nil {
				err = p.verify(r, r.After)
			}
		}
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			// Never roll back an external edit made during the WAL sync.
			i := len(c.pending) - 1
			if !attempted {
				return graph.Effect{}, errors.Join(err, c.discard(cleanup, i))
			}
			return graph.Effect{}, errors.Join(err, c.undo(cleanup, i))
		}
	}
	return graph.Effect{Value: bytes.Clone(r.After), UndoID: r.ID}, nil
}

func (p control) verify(r Receipt, want json.RawMessage) error {
	// Win32 proxy providers may post a message and return before its handler runs.
	for attempt := 0; ; attempt++ {
		v, err := p.state(r)
		if err != nil {
			return err
		}
		if bytes.Equal(v, want) {
			return nil
		}
		if attempt == 5 {
			return errors.New("UIA control did not reach the requested state")
		}
		time.Sleep(time.Millisecond << attempt)
	}
}

func (c *controls) undo(ctx context.Context, i int) error {
	r := c.pending[i]
	for _, newer := range c.pending[i+1:] {
		if newer.Node == r.Node || newer.HWND == r.HWND && isSelection(newer.Action) && isSelection(r.Action) {
			return errors.New("UIA controls must unwind in reverse order")
		}
	}
	if err := c.restore(ctx, r); err != nil {
		return fmt.Errorf("UIA rollback %s %s: %w", r.Action, r.ID, err)
	}
	return c.discard(ctx, i)
}

func isSelection(action string) bool {
	return action == "select" || action == "remove-from-selection"
}

func (c *controls) discard(ctx context.Context, i int) error {
	r := c.pending[i]
	if j := c.opts.Journal; j != nil {
		if err := j.Release(ctx, r.ID); err != nil {
			// The value is already restored or was never written. Retry
			// only the release if the journal temporarily failed.
			c.pending[i].After = r.Before
			c.bytes += len(r.Before) - len(r.After)
			return err
		}
	}
	c.bytes -= len(r.Before) + len(r.After)
	c.pending = slices.Delete(c.pending, i, i+1)
	return nil
}

func (c *controls) restore(ctx context.Context, r Receipt) error {
	if r.PID != c.opts.PID || r.ProcessStart != c.started || r.HWND == 0 || r.Action == "invoke" {
		return errors.New("UIA rollback ownership mismatch or irreversible action")
	}
	if bytes.Equal(r.Before, r.After) {
		return nil
	}
	var owner uint32
	windowPID.Call(r.HWND, uintptr(unsafe.Pointer(&owner)))
	if owner == 0 {
		return nil
	}
	p, err := c.bind(ctx, r.HWND, r.Node, r.Action)
	if err != nil {
		return err
	}
	defer p.release()
	now, err := p.state(r)
	if err != nil {
		return err
	}
	if bytes.Equal(now, r.Before) {
		return nil
	}
	if !bytes.Equal(now, r.After) {
		return errors.New("UIA state changed since mutation, refusing rollback")
	}
	switch r.Action {
	case "set-value":
		err = p.setValue(r.Before)
	case "toggle":
		if len(r.Before) != 1 || r.Before[0] < '0' || r.Before[0] > '2' {
			return errors.New("invalid UIA toggle receipt")
		}
		next := p.nextToggle(now[0])
		if err = p.call(3); err == nil && !bytes.Equal(next, r.Before) {
			if err = p.verify(r, next); err == nil {
				err = p.call(3)
			}
		}
	case "select", "remove-from-selection":
		err = c.selection(ctx, p, r, true)
	}
	if err != nil {
		return err
	}
	return p.verify(r, r.Before)
}

func (c *controls) finish() error {
	defer c.close()
	if len(c.pending) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var failures []error
	for i := len(c.pending) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		if err := c.undo(ctx, i); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func Recover(ctx context.Context, r Receipt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.PID == 0 || r.ProcessStart == 0 || r.HWND == 0 || r.ID == "" || !stableID(r.Node) || !json.Valid(r.Before) || !json.Valid(r.After) {
		return errors.New("invalid UIA receipt")
	}
	var owner uint32
	windowPID.Call(r.HWND, uintptr(unsafe.Pointer(&owner)))
	if owner == 0 {
		return nil
	}
	if owner != r.PID {
		return errors.New("UIA recovery window changed owner")
	}
	p, err := New(ctx, Options{PID: r.PID, HWND: r.HWND, Depth: 32, Limit: 4096, AllowWrite: true})
	if err != nil {
		return err
	}
	_, err = p.mutate(ctx, mutation{restore: &r})
	return errors.Join(err, p.Close())
}
