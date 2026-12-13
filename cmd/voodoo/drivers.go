package main

import (
	"context"

	"voodoo/internal/target"
)

type drivers map[target.Kind]target.Driver

func (drivers) Name() string { return "voodoo" }

func (d drivers) Scan(ctx context.Context) ([]target.App, error) {
	var browser []target.App
	var browserErr error
	done := make(chan struct{})
	go func() { browser, browserErr = d[target.KindChromium].Scan(ctx); close(done) }()
	apps, err := d[target.KindElectron].Scan(ctx)
	<-done
	if err != nil {
		return nil, err
	}
	return append(apps, browser...), browserErr
}

func (d drivers) Attach(ctx context.Context, a target.App, o target.AttachOptions) (*target.AttachResult, error) {
	return d[a.Kind].Attach(ctx, a, o)
}
func (d drivers) Inject(ctx context.Context, a target.App, o target.InjectOptions) (*target.InjectResult, error) {
	return d[a.Kind].Inject(ctx, a, o)
}
func (d drivers) Watch(ctx context.Context, a target.App, o target.InjectOptions) error {
	return d[a.Kind].Watch(ctx, a, o)
}
func (d drivers) Undo(ctx context.Context, a target.App, o target.UndoOptions) (*target.UndoResult, error) {
	return d[a.Kind].Undo(ctx, a, o)
}
func (d drivers) Inspect(ctx context.Context, a target.App, o target.InspectOptions) (*target.InspectResult, error) {
	return d[a.Kind].Inspect(ctx, a, o)
}
func (d drivers) Eval(ctx context.Context, a target.App, o target.EvalOptions) (*target.EvalResult, error) {
	return d[a.Kind].Eval(ctx, a, o)
}
