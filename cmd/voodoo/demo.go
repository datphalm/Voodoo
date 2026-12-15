package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/pkgmgr"
	rt "voodoo/internal/runtime"
)

// Keep this example in sync with the editable rule in docs/index.html.
const frameRule = `[mod]
id = "frame-budget"
version = "1.0.0"
schema = 3
targets = ["local"]
capabilities = ["bus"]

[rules.alert]
trigger = "bus.frame.tick"
predicate = "data.ms >= %d"
action = "bus.publish"
args = '{"topic":"frame.slow"}'

[lock]
required = true
`

type demoReport struct {
	Sample  int                  `json:"sampleMs"`
	Budget  int                  `json:"budgetMs"`
	Before  int                  `json:"before"`
	Active  int                  `json:"active"`
	After   int                  `json:"afterUndo"`
	Package *pkgmgr.VerifyReport `json:"package,omitempty"`
}

func runDemo(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	sample := fs.Int("sample", 24, "sample frame time in milliseconds (1..64)")
	budget := fs.Int("budget", 16, "alert threshold in milliseconds (1..64)")
	out := fs.String("out", "", "save the tested rule and lock to a new directory")
	asJSON := fs.Bool("json", false, "emit observed alert counts as JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *sample < 1 || *sample > 64 || *budget < 1 || *budget > 64 {
		return errors.New("usage: voodoo demo [--sample 1..64] [--budget 1..64] [--out DIR] [--json]")
	}
	var save bool
	fs.Visit(func(f *flag.Flag) { save = save || f.Name == "out" })
	if save && strings.TrimSpace(*out) == "" {
		return errors.New("--out needs a new directory")
	}
	r := demoReport{Sample: *sample, Budget: *budget}
	manifest := []byte(fmt.Sprintf(frameRule, r.Budget))
	if err := r.run(ctx, manifest); err != nil {
		return err
	}
	if save {
		report, err := pkgmgr.InitRule(ctx, *out, manifest)
		if err != nil {
			return err
		}
		r.Package = &report
	}
	if *asJSON {
		return writeJSON(r)
	}
	fmt.Printf("Frame alert  /  local demo\nSample %d ms  |  Alert threshold %d ms\n\n", r.Sample, r.Budget)
	for i, n := range []int{r.Before, r.Active, r.After} {
		label := []string{"Before", "Rule on", "After undo"}[i]
		outcome := "quiet"
		if n > 0 {
			outcome = "frame.slow"
		}
		fmt.Printf("  %-11s  frame.tick  ->  %s\n", label, outcome)
	}
	if r.Active == 0 {
		fmt.Printf("\nBelow threshold. Try the boundary with voodoo demo --sample %d --budget %d\n", r.Budget, r.Budget)
	} else {
		fmt.Println("\nUndo stopped the next alert. No app was opened.")
	}
	if r.Package != nil {
		fmt.Printf("Saved mod.toml and voodoo.lock in %s\n", *out)
	} else {
		fmt.Printf("Save this rule with voodoo demo --budget %d --out frame-budget\n", r.Budget)
	}
	return nil
}

// Observe the real dispatcher at all three stages. The only host callback
// counts publications in this process and never forwards them to a session.
func (r *demoReport) run(ctx context.Context, manifest []byte) (err error) {
	m, err := modpkg.ParseManifest(manifest)
	if err != nil {
		return err
	}
	payload := json.RawMessage(fmt.Sprintf(`{"ms":%d}`, r.Sample))
	alerts := 0
	stack := rt.New(ctx, rt.Host{Publish: func(_ context.Context, topic string, data json.RawMessage) error {
		if topic != "frame.slow" || string(data) != string(payload) {
			return errors.New("unexpected frame alert")
		}
		alerts++
		return nil
	}})
	defer func() { err = errors.Join(err, stack.Close()) }()
	observe := func(result *int) error {
		alerts = 0
		if err := stack.Dispatch(ctx, graph.Event{Topic: "bus.frame.tick", Data: payload}); err != nil {
			return err
		}
		*result = alerts
		return nil
	}
	if err := observe(&r.Before); err != nil {
		return err
	}
	if err := stack.Install(ctx, m); err != nil {
		return err
	}
	if err := observe(&r.Active); err != nil {
		return err
	}
	if err := stack.UndoMod(m.Mod.ID); err != nil {
		return err
	}
	if err := observe(&r.After); err != nil {
		return err
	}
	want := 0
	if r.Sample >= r.Budget {
		want = 1
	}
	if r.Before != 0 || r.Active != want || r.After != 0 {
		return fmt.Errorf("unexpected alert counts %d / %d / %d", r.Before, r.Active, r.After)
	}
	return ctx.Err()
}
