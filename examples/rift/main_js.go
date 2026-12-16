//go:build js && wasm

// Browser adapter for the actual Voodoo branch engine. Only two independent
// scene properties are watched here. The desktop driver watches Blender RNA.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"syscall/js"

	"voodoo/internal/branch"
	"voodoo/internal/diff"
)

func main() {
	ctx := context.Background()
	var dag *branch.DAG
	type view struct {
		Angle int  `json:"angle"`
		Night bool `json:"night"`
	}
	readScene := func(s diff.Snapshot) (view, error) {
		var next view
		if json.Unmarshal(s[diff.Page]["bend"], &next.Angle) != nil ||
			json.Unmarshal(s[diff.Page]["night"], &next.Night) != nil {
			return view{}, errors.New("invalid scene")
		}
		return next, nil
	}
	var scene view
	var count int
	initScene := func() error {
		scene = view{}
		count = 0
		var err error
		dag, err = branch.New(ctx, branch.Hooks{
			Capture: func(ctx context.Context) (diff.Snapshot, error) {
				return diff.Snapshot{diff.Page: {
					"bend":  json.RawMessage(strconv.Itoa(scene.Angle)),
					"night": json.RawMessage(strconv.FormatBool(scene.Night)),
				}}, nil
			},
			Restore: func(ctx context.Context, s diff.Snapshot) error {
				next, err := readScene(s)
				if err != nil {
					return err
				}
				scene = next
				return nil
			},
		})
		if err != nil {
			return err
		}
		for _, item := range []struct {
			name string
			v    view
		}{
			{"orbit", view{360, false}}, {"opposite", view{-180, false}}, {"night", view{0, true}},
		} {
			if err = dag.Checkout(ctx, "main"); err != nil {
				return err
			}
			if err = dag.Fork(ctx, item.name); err != nil {
				return err
			}
			scene = item.v
		}
		if err = dag.Fork(ctx, "fusion"); err != nil {
			return err
		}
		return nil
	}
	run := func(op, arg string) error {
		switch op {
		case "reset":
			return initScene()
		case "checkout":
			return dag.Checkout(ctx, arg)
		case "fork":
			count++
			return dag.Fork(ctx, "take-"+strconv.Itoa(count))
		case "merge":
			return dag.Merge(ctx, arg)
		case "rewind":
			return dag.Rewind(ctx)
		case "angle":
			n, err := strconv.Atoi(arg)
			if err != nil || n < -360 || n > 360 {
				return errors.New("invalid angle")
			}
			previous := scene
			scene.Angle = n
			if err = dag.Checkpoint(ctx); err != nil {
				scene = previous
			}
			return err
		case "light":
			scene.Night = !scene.Night
			if err := dag.Checkpoint(ctx); err != nil {
				scene.Night = !scene.Night
				return err
			}
			return nil
		}
		return errors.New("invalid command")
	}
	if err := initScene(); err != nil {
		panic(err)
	}
	js.Global().Set("riftCommand", js.FuncOf(func(this js.Value, args []js.Value) any {
		var err error
		// Read the source tip without checking it out or mutating the live view.
		if len(args) == 2 && args[0].String() == "preview" {
			s, err := dag.Snapshot(args[1].String())
			if err != nil {
				return "null"
			}
			source, err := readScene(s)
			if err != nil {
				return "null"
			}
			b, _ := json.Marshal(source)
			return string(b)
		}
		if len(args) == 2 && args[0].String() != "list" {
			err = run(args[0].String(), args[1].String())
		}
		reply := map[string]any{"branches": dag.List(), "current": dag.Current(), "scene": scene}
		if err != nil {
			reply["error"] = err.Error()
			reply["conflict"] = errors.Is(err, branch.ErrConflict)
		}
		b, _ := json.Marshal(reply)
		return string(b)
	}))
	select {}
}
