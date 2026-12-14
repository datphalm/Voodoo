package shader

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"time"
)

//go:embed instrument.js
var bootstrap string

const api = "globalThis[Symbol.for('voodoo.shader.v1')]"

func (s *ShaderInstrumentor) Install(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.install(ctx)
}

func (s *ShaderInstrumentor) install(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.Eval == nil || s.AddInit == nil || s.RemoveInit == nil {
		return errors.New("shader instrumentation requires a pinned CDP page")
	}
	if s.installed && s.initID != "" {
		return nil
	}
	if s.initID == "" {
		id, err := s.AddInit(ctx, bootstrap)
		if err != nil {
			return err
		}
		if id == "" {
			return errors.New("missing shader init script ID")
		}
		s.initID = id
	}
	s.installed = true
	err := ack(s.Eval(ctx, bootstrap))
	if err == nil && s.Call != nil {
		err = s.discover(ctx)
	}
	if err != nil {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return errors.Join(err, s.close(clean))
	}
	return nil
}

// Calling getContext on an uninitialized canvas irreversibly selects its mode.
// Query live objects once, then let the page hooks track future contexts.
func (s *ShaderInstrumentor) discover(ctx context.Context) (err error) {
	group := "shader-" + rand.Text()
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		err = errors.Join(err, s.Call(clean, "Runtime.releaseObjectGroup", map[string]string{"objectGroup": group}, nil))
	}()
	type object struct{ ObjectID string }
	for _, name := range []string{"WebGL2RenderingContext", "WebGLRenderingContext", "CanvasRenderingContext2D"} {
		var expr struct{ Result object }
		if err := s.Call(ctx, "Runtime.evaluate", map[string]string{
			"expression": "globalThis." + name + "?.prototype", "objectGroup": group,
		}, &expr); err != nil {
			return err
		}
		if expr.Result.ObjectID == "" {
			continue
		}
		var items struct{ Objects object }
		if err := s.Call(ctx, "Runtime.queryObjects", map[string]string{
			"prototypeObjectId": expr.Result.ObjectID, "objectGroup": group,
		}, &items); err != nil {
			return err
		}
		var result struct{ ExceptionDetails json.RawMessage }
		if err := s.Call(ctx, "Runtime.callFunctionOn", map[string]string{
			"objectId": items.Objects.ObjectID, "objectGroup": group,
			"functionDeclaration": "function(){" + api + ".discover(this)}",
		}, &result); err != nil {
			return err
		}
		if result.ExceptionDetails != nil {
			return errors.New("could not enumerate canvas contexts")
		}
	}
	return nil
}

func (s *ShaderInstrumentor) Inspect(ctx context.Context) ([]CanvasContextInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.install(ctx); err != nil {
		return nil, err
	}
	data, err := s.Eval(ctx, api+".inspect()")
	if err != nil {
		return nil, err
	}
	if len(data) > 8<<20 {
		return nil, errors.New("shader inventory exceeds 8 MiB")
	}
	var out []CanvasContextInfo
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("missing shader inventory")
	}
	return out, nil
}

func (s *ShaderInstrumentor) Apply(ctx context.Context, p ShaderPatch) error {
	if err := ValidatePatch(p); err != nil {
		return err
	}
	args, err := json.Marshal(p)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.install(ctx); err != nil {
		return err
	}
	return ack(s.Eval(ctx, api+".apply("+string(args)+")"))
}

func (s *ShaderInstrumentor) Undo(ctx context.Context, mod string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mod == "" {
		return s.close(ctx)
	}
	if !s.installed {
		return nil
	}
	id, _ := json.Marshal(mod)
	return ack(s.Eval(ctx, api+".undo("+string(id)+")"))
}

func (s *ShaderInstrumentor) Close(ctx context.Context) error {
	return s.Undo(ctx, "")
}

func (s *ShaderInstrumentor) close(ctx context.Context) error {
	if !s.installed && s.initID == "" {
		return nil
	}
	var err error
	if s.initID != "" {
		err = s.RemoveInit(ctx, s.initID)
		if err == nil {
			s.initID = ""
		}
	}
	restore := Recover(ctx, s.Eval)
	s.installed = restore != nil
	return errors.Join(err, restore)
}

// CDP drops its init scripts on disconnect, but the current document survives.
func Recover(ctx context.Context, eval func(context.Context, string) (json.RawMessage, error)) error {
	if eval == nil {
		return errors.New("missing shader recovery page")
	}
	return ack(eval(ctx, api+"?.close() ?? true"))
}

func ack(result json.RawMessage, err error) error {
	if err != nil {
		return err
	}
	if string(result) != "true" {
		return errors.New("shader operation was not acknowledged")
	}
	return nil
}
