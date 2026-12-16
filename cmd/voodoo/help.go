package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Use only validated command names for suggestions. Never echo a full
// command line, which can include driver credentials or request bodies.
func printFailure(w io.Writer, cmd string, args []string, err error) {
	name := "voodoo " + cmd
	if len(args) > 0 && validOperation(cmd, args[0]) {
		name += " " + args[0]
	}
	reason := err.Error()
	if strings.HasPrefix(reason, "usage: ") {
		fmt.Fprintf(w, "%s: invalid arguments\n%s\n", name, reason)
		return
	}
	fmt.Fprintf(w, "%s: %s\n", name, reason)
	switch {
	case strings.Contains(reason, "(see voodoo "), cmd == "_keep", errors.Is(err, context.Canceled):
		return
	case errors.Is(err, os.ErrNotExist):
		fmt.Fprintln(w, "Check the input path and retry with the full path to an existing file or directory.")
	case errors.Is(err, os.ErrPermission):
		fmt.Fprintln(w, "Check file and directory permissions for your account. Run voodoo doctor to check the data directory.")
	case errors.Is(err, context.DeadlineExceeded):
		fmt.Fprintln(w, "Run voodoo sidecar status and voodoo doctor to check availability before retrying.")
	case reason == "no active session" && cmd == "trace":
		fmt.Fprintln(w, "Start a recording with voodoo trace start before taking a snapshot or stopping it.")
	case reason == "no active session" && cmd == "diff":
		fmt.Fprintln(w, "Capture named snapshots first with voodoo diff capture <name>.")
	case reason == "no active session" && cmd == "vdp":
		fmt.Fprintln(w, "Run voodoo vdp list to check which drivers are connected.")
	case reason == "no active session":
		fmt.Fprintln(w, "Run voodoo top --once to check active targets and mods.")
	case strings.HasPrefix(reason, "no connected target "):
		fmt.Fprintln(w, "Run voodoo scan, then voodoo attach <app> --isolated for the intended app.")
	case cmd == "wish" && strings.Contains(reason, "locked mod.toml"):
		fmt.Fprintln(w, "Review the wish and recompile it with voodoo wish compile <wish.json> --out <new-dir>.")
	default:
		fmt.Fprintf(w, "Run %s --help for usage and options.\n", name)
	}
}

// Keep operands separate from flags. Help uses the same flag definitions as
// parsing and the same runtime operations as dispatch.
var operands = map[string]string{
	"scan": "", "attach": "<app-or-path>", "inject": "<app-or-path> <script.js>",
	"apply": "<dir-or-toml-or-url> [app]", "heal": "<mod-path-or-id> [app]",
	"inspect": "<app-or-path>", "clone": "<app-or-path>", "undo": "[app-or-mod-id]",
	"watch":   "<app-or-path> <script.js> | start <app> <package>... | status [app] | remove <app> <mod-id> | stop <app>",
	"sidecar": "[start|stop|status]", "doctor": "", "top": "", "version": "",
	"init": "<dir>", "pack": "<dir>", "verify": "<source>", "pull": "<source> <dest>", "bench": "",
}

var operationArgs = map[string]string{
	"watch.start": "<app> <package>...", "watch.status": "[app]", "watch.remove": "<app> <mod-id>", "watch.stop": "<app>",
	"vdp.connect": "(--command <executable> [-- args...] | --pipe <path>)", "vdp.disconnect": "<driver-id>",
	"graph.query": "[selector]", "graph.read": "<node> <cell>", "graph.write": "<node> <cell> --value JSON",
	"graph.invoke": "<node> <action> [--value JSON]", "branch.checkout": "<branch>", "branch.fork": "<name>",
	"branch.merge": "<branch>", "branch.diff": "<from> <to>", "diff.compare": "<from> <to>",
	"diff.capture": "<name>", "diff.drop": "<name>", "ghost.key": "<key>", "ghost.text": "<text>",
	"ghost.click": "--x N --y N", "replay.record": "<url> --out <file>", "replay.serve": "<file>",
	"wish.compile": "(<wish.json> | --from-trace <trace.json>) --out <dir>", "wish.verify": "<locked-dir>",
	"relay.join": "--url <endpoint> --code <code>", "uia.query": "[selector]",
	"shader.patch": "--config JSON", "graft.attach": "--source HWND",
	"proto.inspect": "<file>", "proto.edit": "<file> --path <field> --value JSON --out <new-file>",
	"wasm.inspect": "<file>", "wasm.export-memory": "<file> --out <new-file>",
	"wasm.set-global": "<file> --index N --value <literal> --out <new-file>",
	"wasm.count":      "<file> (--index N | --all) --out <new-file>", "wasm.restore": "<file> --rollback <file> --out <new-file>",
}

var examples = map[string]string{
	"demo": "demo --sample 24 --budget 16 --out frame-budget",
	"scan": "scan --json", "attach": "attach chrome --isolated", "inject": "inject chrome ./example.js --dry-run",
	"apply": "apply ./mods/canvas-companion chrome --dry-run", "watch": "watch status --json",
	"undo": "undo --mod canvas-companion --app chrome", "inspect": "inspect chrome --dom --depth 2",
	"heal": "heal ./mods/canvas-companion chrome --prompt", "clone": "clone chrome --out ./snapshot",
	"sidecar": "sidecar status --json", "doctor": "doctor --json", "version": "version --json",
	"top": "top --once", "bench": "bench --n 1000 --runs 3", "init": "init ./my-mod",
	"pack": "pack ./my-mod --out ./my-mod.tar.gz", "verify": "verify ./my-mod", "pull": "pull ./my-mod.tar.gz ./copy",
	"vdp": "vdp list", "graph": "graph query --kind cdp", "branch": "branch list", "diff": "diff compare before after",
	"trace": "trace snapshot --out trace.json", "shader": "shader inspect --app chrome",
	"expose": "expose status", "studio": "studio status", "layer": "layer list", "graft": "graft list",
	"ghost": "ghost key Enter --app chrome", "uia": "uia tree --depth 1", "relay": "relay status",
	"replay": "replay serve tape.json", "wish": "wish compile --from-trace trace.json --out ./wish",
	"wasm": "wasm inspect module.wasm", "proto": "proto inspect message.bin --format protobuf",
}

func commandHelp(w io.Writer, fs *flag.FlagSet, sub string) {
	cmd := fs.Name()
	fmt.Fprintln(w, "Usage:")
	if ops := commandOperations(cmd); ops != "" && (cmd != "watch" || fs.Lookup("pid") != nil) {
		for _, op := range strings.Fields(ops) {
			if sub != "" && sub != op {
				continue
			}
			args := operationArgs[cmd+"."+op]
			if cmd == "uia" && op != "query" && op != "tree" {
				args = "(--pid PID | --hwnd HWND) (<node> | --selector CSS)"
				if op == "set-value" {
					args += " --value <text>"
				}
			}
			fmt.Fprintf(w, "  voodoo %s %s [options]\n", cmd, strings.TrimSpace(op+" "+args))
		}
	} else {
		fmt.Fprintf(w, "  voodoo %s [options]\n", strings.TrimSpace(cmd+" "+operands[cmd]))
	}
	switch cmd {
	case "demo":
		fmt.Fprintln(w, "Try a frame time alert in memory. Each frame at or above the budget triggers frame.slow.")
		fmt.Fprintln(w, "Compare the same event before install, with the rule, and after undo. No live app or sidecar.")
	case "doctor":
		fmt.Fprintln(w, "Check local capabilities without starting a session. Redirected output is JSON.")
		fmt.Fprintln(w, "Check PATH, the install receipt, data access, drivers and optional runtimes.")
		fmt.Fprintln(w, "Use --human for a checklist in a pipe or --out FILE for a private JSON report.")
	case "top":
		fmt.Fprintln(w, "See connected VDP drivers, active backends, per-target mods and recent bus topics.")
		fmt.Fprintln(w, "Tab cycles panels. Use j/k or arrows to select, u to undo, r to refresh, ? for help and q to quit.")
	case "studio":
		fmt.Fprintln(w, "Use voodoo studio start and enter the printed token in the local Studio page.")
		fmt.Fprintln(w, "Open Drivers to inspect native, gfx, vm and net objects, preview pixels and rules, or undo one driver mod.")
	case "vdp":
		fmt.Fprintln(w, "Use voodoo vdp list to see connected drivers. Only connect a trusted driver executable or pipe.")
	case "graph":
		fmt.Fprintln(w, "Use voodoo graph query --kind vdp to find provider-scoped node IDs.")
	case "wish":
		fmt.Fprintln(w, "Verification replays the locked action. Published bus events cannot be recalled.")
	case "undo":
		fmt.Fprintln(w, "With no target this undoes all sessions. Use --recover only for orphaned resources.")
	case "watch":
		if fs.Lookup("pid") == nil {
			fmt.Fprintln(w, "Use voodoo watch start --help for supervisor flags.")
		}
	case "relay":
		fmt.Fprintln(w, "Provide VOODOO_RELAY_TOKEN in the environment when joining. Keep room credentials private.")
	case "uia":
		fmt.Fprintln(w, "Value access and control actions require Windows and an authorized target.")
	case "attach", "inject", "apply", "inspect", "clone", "heal":
		fmt.Fprintln(w, "Pass application arguments after --.")
	}
	fmt.Fprintln(w, "\nOptions:")
	fs.VisitAll(func(f *flag.Flag) {
		if sub != "" && !appliesTo(cmd, sub, f.Name) {
			return
		}
		name, usage := flag.UnquoteUsage(f)
		label := strings.TrimSpace("--" + f.Name + " " + name)
		if f.DefValue != "" && f.DefValue != "0" && f.DefValue != "0s" && f.DefValue != "false" && f.DefValue != "-1" {
			usage += " (default " + f.DefValue + ")"
		}
		fmt.Fprintf(w, "  %-23s %s\n", label, usage)
	})
	fmt.Fprintln(w, "  -h, --help              show this help")
	if ex := examples[cmd]; ex != "" && (sub == "" || strings.HasPrefix(ex+" ", cmd+" "+sub+" ")) {
		fmt.Fprintln(w, "\nExample:\n  voodoo "+ex)
	}
}

// Compound commands share a FlagSet. Limit detailed help to options the
// selected operation consumes. Unlisted flags are common to the group.
var optionScopes = map[string]string{
	"sidecar.port": "start", "sidecar.foreground": "start",
	"watch.tab": "start", "watch.pid": "start", "watch.port": "start", "watch.lock": "start",
	"studio.port": "start", "vdp.command": "connect", "vdp.pipe": "connect",
	"trace.config": "start", "trace.out": "snapshot stop", "trace.format": "snapshot stop",
	"wish.from-trace": "compile", "wish.event": "compile", "wish.id": "compile", "wish.out": "compile",
	"relay.addr": "serve", "relay.cert": "serve", "relay.key": "serve", "relay.credentials": "status",
	"relay.url": "join", "relay.code": "join", "relay.room": "join",
	"wasm.all": "count", "wasm.name": "export-memory", "wasm.value": "set-global", "wasm.index": "set-global count",
	"wasm.out": "export-memory set-global count restore", "wasm.rollback": "export-memory set-global count restore",
	"proto.out": "edit", "proto.value": "edit", "proto.path": "edit",
	"graph.selector": "query watch", "graph.attributes": "query watch", "graph.provider": "query watch", "graph.kind": "query watch",
	"graph.value": "write invoke", "graph.expected": "write", "graph.duration": "watch", "graph.limit": "watch",
	"shader.reload": "install", "shader.mod": "undo", "shader.config": "patch",
	"ghost.x": "click", "ghost.y": "click", "replay.method": "record", "replay.body": "record",
	"replay.out": "record", "replay.port": "serve", "replay.config": "record serve",
	"uia.value": "set-value", "uia.commands": "tree query", "uia.command-set": "tree query", "uia.allow-mod": "tree query",
	"uia.values": "tree query", "uia.limit": "tree query", "uia.depth": "tree query", "uia.attributes": "query tree",
	"graft.source": "attach", "graft.config": "attach", "graft.pid": "attach", "graft.hwnd": "attach",
	"layer.pid": "attach", "layer.hwnd": "attach", "layer.config": "attach",
	"expose.credentials": "status", "expose.port": "start", "expose.config": "start", "diff.scope": "capture",
}

func appliesTo(cmd, op, name string) bool {
	ops := optionScopes[cmd+"."+name]
	return ops == "" || strings.Contains(" "+ops+" ", " "+op+" ")
}

// Go's flag parser stops at the first operand. Move complete options first,
// never letting a missing value consume a previously supplied target.
func parseFlags(fs *flag.FlagSet, args []string) error {
	var flags, pos []string
	bad := func(err error) error {
		return fmt.Errorf("%w (see voodoo %s --help)", err, fs.Name())
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			pos = append(pos, arg)
			continue
		}
		name, _, explicit := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-"), "=")
		if (name == "h" || name == "help") && !explicit {
			sub := ""
			if len(pos) != 0 && commandOperations(fs.Name()) != "" && (fs.Name() != "watch" || fs.Lookup("pid") != nil) {
				sub = pos[0]
				if !validOperation(fs.Name(), sub) {
					return bad(fmt.Errorf("unknown %s operation %q", fs.Name(), sub))
				}
			}
			commandHelp(os.Stdout, fs, sub)
			return flag.ErrHelp
		}
		f := fs.Lookup(name)
		if f == nil {
			return bad(fmt.Errorf("unknown option --%s", name))
		}
		flags = append(flags, arg)
		b, ok := f.Value.(interface{ IsBoolFlag() bool })
		if explicit || ok && b.IsBoolFlag() {
			continue
		}
		i++
		if i == len(args) || strings.HasPrefix(args[i], "--") || args[i] == "-h" {
			return bad(fmt.Errorf("--%s needs a value (use --%s=VALUE for a literal flag)", name, name))
		}
		flags = append(flags, args[i])
	}
	fs.SetOutput(io.Discard)
	if err := fs.Parse(append(append(flags, "--"), pos...)); err != nil {
		return bad(err)
	}
	if f := fs.Lookup("port"); f != nil {
		if n := f.Value.(flag.Getter).Get().(int); n < 0 || n > 65535 {
			return bad(fmt.Errorf("port must be 0..65535"))
		}
	}
	if f := fs.Lookup("timeout"); f != nil && f.Value.(flag.Getter).Get().(time.Duration) <= 0 {
		return bad(fmt.Errorf("timeout must be positive"))
	}
	if fs.Name() == "undo" {
		var invalid error
		fs.Visit(func(f *flag.Flag) {
			if (f.Name == "app" || f.Name == "mod") && strings.TrimSpace(f.Value.String()) == "" {
				invalid = bad(fmt.Errorf("--%s needs a nonempty value", f.Name))
			}
		})
		if invalid != nil {
			return invalid
		}
	}
	return nil
}

func validOperation(cmd, op string) bool {
	return op != "" && !strings.ContainsAny(op, " \t\n") && strings.Contains(" "+commandOperations(cmd)+" ", " "+op+" ")
}

func commandOperations(cmd string) string {
	switch cmd {
	case "watch":
		return "start status remove stop"
	case "sidecar":
		return "start status stop"
	}
	return operations[cmd]
}
