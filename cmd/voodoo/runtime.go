package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/proto"
	"voodoo/internal/replay"
	"voodoo/internal/runtime"
	"voodoo/internal/session"
	"voodoo/internal/target"
	"voodoo/internal/trace"
	"voodoo/internal/vdp"
	"voodoo/internal/wasm"
	"voodoo/internal/wish"
)

var operations = map[string]string{
	"trace": "start snapshot stop", "shader": "install inspect patch undo",
	"graph": "query read write invoke watch", "vdp": "connect list disconnect",
	"branch": "list fork checkout checkpoint rewind diff merge", "diff": "capture compare drop",
	"expose": "start status stop", "studio": "start status stop", "layer": "attach list detach", "graft": "attach list detach",
	"ghost": "click key text", "uia": "tree query invoke set-value toggle select remove-from-selection", "relay": "serve join leave status", "replay": "record serve stop",
	"wish": "compile verify", "wasm": "inspect export-memory set-global count restore", "proto": "inspect edit",
}

func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("expected regular file of at most %d bytes", limit)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("file exceeded size limit")
	}
	return b, err
}

func marshal(v any) json.RawMessage { data, _ := json.Marshal(v); return data }

func inputJSON(text string) (json.RawMessage, error) {
	b := []byte(text)
	if strings.HasPrefix(text, "@") {
		var err error
		b, err = readBounded(text[1:], 16<<20)
		if err != nil {
			return nil, err
		}
	}
	if !jsontext.Value(b).IsValid() {
		return nil, errors.New("expected JSON or @file.json with valid UTF-8 and unique field names")
	}
	return b, nil
}

func runV3(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	var r session.Request
	var app, config, scope, value, attrs, kind, pipe, command, out, format, encoding, path, addr, cert, key, code, room, url, method, text string
	var pid, hwnd, source, event uint64
	var fromTrace, modID, commands, commandSet string
	var values, reload, human bool
	var index int
	var x, y, depth int
	var duration time.Duration
	var isolated, credentials, all bool
	asJSON := fs.Bool("json", false, "write structured JSON output")
	if cmd != "doctor" && cmd != "wasm" && cmd != "proto" && cmd != "studio" {
		fs.StringVar(&app, "app", "", "attached app ID (default local providers)")
		fs.StringVar(&r.Tab, "tab", "", "unique page ID or title/URL fragment")
		fs.BoolVar(&isolated, "isolated", false, "select isolated target")
	}
	switch cmd {
	case "doctor", "wasm", "proto", "wish", "replay", "trace":
		fs.StringVar(&out, "out", "", "write result to this path")
	}
	switch cmd {
	case "doctor":
		fs.BoolVar(&human, "human", false, "print the checklist even when redirected")
	case "trace":
		fs.StringVar(&format, "format", "json", "json or mermaid")
		fs.StringVar(&config, "config", "", "trace filter JSON or @file")
	case "shader":
		fs.StringVar(&config, "config", "", "shader patch JSON or @file")
		fs.StringVar(&r.Name, "mod", "", "remove patches belonging to this mod")
		fs.BoolVar(&reload, "reload", false, "reload after installing early hooks")
	case "wish":
		fs.StringVar(&fromTrace, "from-trace", "", "compile a recorded JSON trace file")
		fs.Uint64Var(&event, "event", 0, "trace event ID (default latest replayable action)")
		fs.StringVar(&modID, "id", "", "compiled trace mod ID")
	case "wasm", "proto":
		fs.StringVar(&value, "value", "", "global literal or JSON wire value")
		if cmd == "wasm" {
			fs.IntVar(&index, "index", -1, "absolute global or function index")
			fs.BoolVar(&all, "all", false, "instrument every defined function")
			fs.StringVar(&r.Name, "name", "memory", "memory export name")
			fs.StringVar(&path, "rollback", "", "rollback metadata path")
		} else {
			fs.StringVar(&format, "format", "protobuf", "protobuf or msgpack")
			fs.StringVar(&encoding, "encoding", "auto", "identity, gzip, zlib, deflate, permessage-deflate or auto")
			fs.StringVar(&path, "path", "", "field path, e.g. 1.2 or items.0")
		}
	case "graph", "uia":
		fs.StringVar(&r.Selector, "selector", "", "CSS-like graph selector")
		fs.StringVar(&attrs, "attributes", "", "JSON object or @file")
		fs.IntVar(&r.Limit, "limit", 0, "bounded event or node count")
		if cmd == "graph" {
			fs.StringVar(&kind, "kind", "", "cdp, uia or vdp")
			fs.StringVar(&r.Provider, "provider", "", "provider ID")
			fs.StringVar(&value, "value", "", "JSON cell value or action arguments")
			fs.DurationVar(&duration, "duration", 5*time.Second, "watch interval (up to 30s)")
			fs.Func("expected", "expected cell revision", func(s string) error { n, err := strconv.ParseUint(s, 10, 64); r.Expected = &n; return err })
		} else {
			fs.IntVar(&depth, "depth", 0, "UIA tree depth")
			fs.StringVar(&commands, "commands", "", "forward recognized commands from one authorized UIA node")
			fs.StringVar(&commandSet, "command-set", "", "with --commands, use runner (default) or scene")
			fs.StringVar(&modID, "allow-mod", "", "authorize one named mod to use reversible actions on this UIA scope")
			fs.BoolVar(&values, "values", false, "include unprotected values for the authorized HWND or PID")
			fs.StringVar(&text, "value", "", "literal text for set-value")
		}
	case "vdp":
		fs.StringVar(&pipe, "pipe", "", "local VDP pipe, with VOODOO_VDP_SESSION and VOODOO_VDP_TOKEN")
		fs.StringVar(&command, "command", "", "local driver executable, arguments follow --")
	case "branch", "diff":
		fs.StringVar(&scope, "scope", "", "JSON watch configuration or @file")
	case "relay":
		fs.BoolVar(&credentials, "credentials", false, "include a scoped room token in status")
		fs.StringVar(&addr, "addr", "127.0.0.1:0", "numeric listen address")
		fs.StringVar(&cert, "cert", "", "TLS certificate file")
		fs.StringVar(&key, "key", "", "TLS key file")
		fs.StringVar(&url, "url", "", "relay endpoint")
		fs.StringVar(&code, "code", "", "six-character room code")
		fs.StringVar(&room, "room", "", "local Sidecar room")
	case "ghost":
		fs.IntVar(&x, "x", 0, "client X coordinate")
		fs.IntVar(&y, "y", 0, "client Y coordinate")
	case "replay":
		fs.StringVar(&method, "method", "", "HTTP method")
		fs.StringVar(&text, "body", "", "HTTP request body")
	case "expose":
		fs.BoolVar(&credentials, "credentials", false, "include local bearer credential in status")
	}
	switch cmd {
	case "layer", "uia", "graft", "ghost":
		fs.Uint64Var(&hwnd, "hwnd", 0, "target HWND (decimal or 0x...)")
		if cmd != "ghost" {
			fs.Uint64Var(&pid, "pid", 0, "target process ID")
		}
		if cmd == "graft" {
			fs.Uint64Var(&source, "source", 0, "source HWND")
		}
	}
	switch cmd {
	case "studio", "replay", "expose":
		fs.IntVar(&r.Port, "port", 0, "loopback port (default automatic)")
	}
	switch cmd {
	case "layer", "graft", "expose", "replay":
		fs.StringVar(&config, "config", "", "JSON options or @file")
	}
	mainArgs, extra := splitPassthrough(args)
	if err := parseFlags(fs, mainArgs); err != nil {
		return err
	}
	if cmd == "doctor" {
		if human && (*asJSON || out != "") {
			return errors.New("--human requires terminal-style output. Omit --json and --out, or use voodoo doctor --json")
		}
		if fs.NArg() != 0 || len(extra) != 0 {
			return errors.New("usage: voodoo doctor [--human | --json [--out report.json]]")
		}
		return runDoctor(ctx, *asJSON, human, out)
	}
	sub := fs.Arg(0)
	if sub == "" && (cmd == "studio" || cmd == "expose") {
		sub = "start"
	}
	if !validOperation(cmd, sub) {
		return fmt.Errorf("usage: voodoo %s <%s> [options]", cmd, strings.ReplaceAll(operations[cmd], " ", "|"))
	}
	op := cmd + "." + sub
	if commandSet != "" {
		if commands == "" || (op != "uia.query" && op != "uia.tree") || (commandSet != "runner" && commandSet != "scene") {
			return errors.New("--command-set needs uia query or tree with --commands and a known set (runner or scene)")
		}
		if commandSet == "scene" && (hwnd == 0 || app != "chrome" || !isolated) {
			return errors.New("scene commands need --hwnd, --app chrome and --isolated")
		}
	}
	if len(extra) != 0 && op != "vdp.connect" {
		return errors.New("only vdp connect accepts driver arguments")
	}
	if cmd == "wasm" || cmd == "proto" {
		if fs.NArg() != 2 {
			return fmt.Errorf("usage: voodoo %s %s <file> [options]", cmd, sub)
		}
		return binaryFile(op, fs.Arg(1), out, format, encoding, path, value, r.Name, index, all)
	}
	if pid > 1<<32-1 || hwnd > 1<<32-1 || source > 1<<32-1 {
		return errors.New("invalid PID or HWND")
	}
	r.Target = session.TargetKey(app, isolated)
	r.PID, r.HWND, r.Source = uint32(pid), uintptr(hwnd), uintptr(source)
	var err error
	if cmd == "trace" && (format != "json" && format != "mermaid" || sub == "start" && (out != "" || format != "json")) {
		return errors.New("use json or mermaid with trace snapshot or stop")
	}
	if reload {
		if op != "shader.install" {
			return errors.New("--reload requires shader install")
		}
		r.Action = "reload"
	}
	if fromTrace != "" {
		if op != "wish.compile" || fs.NArg() != 1 || out == "" {
			return errors.New("usage: wish compile --from-trace FILE --out DIR")
		}
		data, err := readBounded(fromTrace, 32<<20)
		if err != nil {
			return err
		}
		if !jsontext.Value(data).IsValid() {
			return errors.New("trace must be valid UTF-8 JSON with unique field names")
		}
		var recording trace.TraceSession
		if err = json.Unmarshal(data, &recording); err != nil {
			return err
		}
		bundle, err := trace.Compile(ctx, recording, modID, app, event)
		if err != nil {
			return err
		}
		return writeWish(out, bundle)
	}
	if config != "" {
		if r.Config, err = inputJSON(config); err != nil {
			return err
		}
	}
	if scope != "" {
		b, err := inputJSON(scope)
		if err != nil {
			return err
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		if err := d.Decode(&r.Scope); err != nil {
			return err
		}
	}
	if value != "" {
		if r.Value, err = inputJSON(value); err != nil {
			return err
		}
	}
	if attrs != "" {
		b, err := inputJSON(attrs)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(b, &r.Attrs); err != nil {
			return err
		}
	}
	r.Kind = graph.ProviderKind(kind)
	if err := bindOperands(fs, op, &r, text); err != nil {
		return err
	}
	switch op {
	case "graph.watch":
		if duration < time.Millisecond || duration > 30*time.Second {
			return errors.New("graph watch duration must be 1ms..30s")
		}
		r.DurationMS = int(duration.Milliseconds())
	case "uia.query", "uia.tree":
		r.Name = modID
		if commands != "" {
			if !values || r.PID == 0 || r.Selector != "" || modID != "" || app == "" || r.Tab == "" {
				return errors.New("--commands needs --values, explicit --pid, --app and --tab")
			}
			op = "uia.commands"
			r.Node = graph.NodeID(commands)
			r.Name = commandSet
		}
		if values {
			r.Action = "values"
		}
		r.Config = marshal(map[string]any{"Depth": depth})
	case "vdp.connect":
		if (pipe == "") == (command == "") || (pipe != "" && len(extra) > 0) {
			return errors.New("vdp connect requires --command <driver> [-- args...] or --pipe <path>")
		}
		d := session.DriverRequest{Pipe: pipe, Command: command, Args: extra}
		if pipe != "" {
			if d.Hello, err = vdp.SessionFromEnv(); err != nil {
				return err
			}
		}
		if command != "" && !filepath.IsAbs(command) && strings.ContainsAny(command, "/\\") {
			d.Command, err = filepath.Abs(command)
			if err != nil {
				return err
			}
		}
		r.Config = marshal(d)
	case "expose.status", "relay.status":
		if credentials {
			r.Action = "credentials"
		}
	case "replay.record":
		if out == "" {
			return errors.New("record requires --out tape.json")
		}
		req := replay.Request{Method: method, URL: r.Name, Body: []byte(text)}
		if len(r.Config) != 0 {
			if err = json.Unmarshal(r.Config, &req.Frames); err != nil {
				return err
			}
		}
		ex, err := replay.Record(ctx, req)
		if err != nil {
			return err
		}
		tape := replay.Tape{Exchanges: []replay.Exchange{ex}}
		if err := tape.Save(out); err != nil {
			return err
		}
		return writeJSON(map[string]any{"file": out, "method": ex.Method, "status": ex.Status})
	case "replay.serve":
		tape, err := replay.Load(r.Name)
		if err != nil {
			return err
		}
		c := session.ReplayConfig{Tape: tape}
		if len(r.Config) != 0 {
			if err = json.Unmarshal(r.Config, &c.Rules); err != nil {
				return err
			}
		}
		r.Config = marshal(c)
		op = "replay.start"
	case "relay.serve", "relay.join":
		if cert != "" {
			cert, err = filepath.Abs(cert)
			if err != nil {
				return err
			}
		}
		if key != "" {
			key, err = filepath.Abs(key)
			if err != nil {
				return err
			}
		}
		r.Config = marshal(session.RelayConfig{Token: os.Getenv("VOODOO_RELAY_TOKEN"), URL: url, Code: code, Room: room, Addr: addr, CertFile: cert, KeyFile: key})
	case "ghost.click", "ghost.key", "ghost.text":
		r.Action = sub
		r.Config = marshal(map[string]int{"x": x, "y": y})
		if hwnd != 0 {
			op = "ghost.window"
		} else {
			op = "ghost.cdp"
		}
	case "wish.compile":
		if out == "" {
			return errors.New("wish compile requires --out <directory>")
		}
		b, err := readBounded(r.Name, 8<<20)
		if err != nil {
			return err
		}
		if !jsontext.Value(b).IsValid() {
			return errors.New("wish must be valid UTF-8 JSON with unique field names")
		}
		r.Config = b
	case "wish.verify":
		b, err := lockedWish(ctx, r.Name)
		if err != nil {
			return err
		}
		r.Value = marshal(string(b))
	}
	data, err := session.Do(ctx, op, r)
	if err != nil {
		return err
	}
	if op == "trace.snapshot" || op == "trace.stop" {
		return writeTrace(data, format, out, *asJSON)
	}
	if op == "wish.compile" {
		var result struct{ Manifest string }
		if err := json.Unmarshal(data, &result); err != nil {
			return err
		}
		return writeWish(out, &wish.Bundle{Manifest: []byte(result.Manifest)})
	}
	return writeJSON(data)
}

func bindOperands(fs *flag.FlagSet, op string, r *session.Request, text string) error {
	cmd, sub, _ := strings.Cut(op, ".")
	switch op {
	case "graph.read", "graph.write", "graph.invoke", "branch.diff", "diff.compare":
		if fs.NArg() != 3 {
			return fmt.Errorf("%s %s requires two arguments. Use voodoo %s %s %s", cmd, sub, cmd, sub, operationArgs[op])
		}
		if op == "branch.diff" || op == "diff.compare" {
			r.From, r.To = fs.Arg(1), fs.Arg(2)
			return nil
		}
		if op == "graph.write" && len(r.Value) == 0 {
			return errors.New("graph write requires --value JSON")
		}
		r.Node, r.Name = graph.NodeID(fs.Arg(1)), fs.Arg(2)
	case "diff.capture", "diff.drop", "branch.checkout", "branch.fork", "branch.merge", "vdp.disconnect", "ghost.key", "ghost.text", "replay.record", "replay.serve", "wish.compile", "wish.verify":
		if fs.NArg() != 2 {
			return fmt.Errorf("%s %s requires one argument. Use voodoo %s %s %s", cmd, sub, cmd, sub, operationArgs[op])
		}
		r.Name = fs.Arg(1)
	case "uia.invoke", "uia.set-value", "uia.toggle", "uia.select", "uia.remove-from-selection":
		if r.PID == 0 && r.HWND == 0 || fs.NArg() > 2 || (fs.NArg() == 2) == (r.Selector != "") {
			return errors.New("UIA action requires --pid or --hwnd and a node ID or --selector")
		}
		r.Node = graph.NodeID(fs.Arg(1))
		if op == "uia.set-value" {
			supplied := false
			fs.Visit(func(f *flag.Flag) {
				if f.Name == "value" {
					supplied = true
				}
			})
			if !supplied {
				return errors.New("set-value requires --value")
			}
			r.Value = marshal(text)
		}
	case "graph.query", "uia.query":
		if fs.NArg() > 2 || fs.NArg() == 2 && r.Selector != "" {
			return errors.New("supply a single selector")
		}
		if fs.NArg() == 2 {
			r.Selector = fs.Arg(1)
		}
	default:
		if fs.NArg() > 1 {
			return fmt.Errorf("unexpected argument %q", fs.Arg(1))
		}
	}
	return nil
}

func writeSession(ctx context.Context, op string, r session.Request) error {
	data, err := session.Do(ctx, op, r)
	if err != nil {
		return err
	}
	return writeJSON(data)
}

func writeTrace(data json.RawMessage, format, out string, asJSON bool) error {
	if format != "mermaid" {
		return writeReport(out, data)
	}
	var recording trace.TraceSession
	if err := json.Unmarshal(data, &recording); err != nil {
		return err
	}
	graph := recording.Mermaid()
	if out != "" {
		if err := target.AtomicWriteFile(out, []byte(graph), 0600); err != nil {
			return err
		}
		if asJSON {
			return writeJSON(map[string]string{"file": out})
		}
		return nil
	}
	if asJSON {
		return writeJSON(map[string]string{"mermaid": graph})
	}
	_, err := fmt.Println(graph)
	return err
}

// Verification can dispatch a bus event or temporarily change live state.
// Check the package and bind the bytes we send to the compiled manifest hash.
func lockedWish(ctx context.Context, source string) ([]byte, error) {
	m, err := modpkg.Load(ctx, source, nil)
	if err != nil {
		return nil, err
	}
	if err := m.Validate(true); err != nil {
		return nil, fmt.Errorf("wish verify requires an intact compiled package: %w", err)
	}
	data, err := readBounded(filepath.Join(m.Dir, "voodoo.lock"), 1<<20)
	if err != nil {
		return nil, err
	}
	var lock runtime.LockFile
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	manifest, err := readBounded(m.ManifestPath, 64<<10)
	if err != nil {
		return nil, err
	}
	if lock.Files["mod.toml"] != fmt.Sprintf("%x", sha256.Sum256(manifest)) {
		return nil, errors.New("wish manifest differs from the locked mod.toml")
	}
	return manifest, nil
}

func writeWish(out string, bundle *wish.Bundle) error {
	if err := bundle.Write(out); err != nil {
		return err
	}
	if err := runtime.WriteLock(out); err != nil {
		return err
	}
	return writeJSON(map[string]string{"manifest": filepath.Join(out, "mod.toml"), "lock": filepath.Join(out, "voodoo.lock")})
}

func binaryFile(op, file, out, format, encoding, path, value, name string, index int, all bool) error {
	b, err := readBounded(file, wasm.MaxModuleBytes)
	if err != nil {
		return err
	}
	if op == "wasm.inspect" || op == "proto.inspect" {
		if op == "wasm.inspect" {
			format = "wasm"
		}
		info, err := session.Inspect(format, encoding, b)
		if err != nil {
			return err
		}
		return writeJSON(info)
	}
	if out == "" {
		return errors.New("transforms require --out <new-file>")
	}
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		return errors.New("output must be a new file")
	}
	var edited []byte
	var undo *wasm.Rollback
	switch op {
	case "proto.edit":
		v, err := inputJSON(value)
		if err != nil {
			return err
		}
		edited, err = proto.Edit(format, encoding, b, path, v)
		if err != nil {
			return err
		}
	case "wasm.restore":
		meta, err := readBounded(path, 32<<20)
		if err != nil {
			return err
		}
		var rollback wasm.Rollback
		if err = json.Unmarshal(meta, &rollback); err != nil {
			return err
		}
		edited, err = rollback.Restore(b)
		if err != nil {
			return err
		}
	default:
		var opts wasm.Options
		if op != "wasm.export-memory" && !(op == "wasm.count" && all) && (index < 0 || int64(index) > 1<<32-1) {
			return errors.New("valid --index required")
		}
		switch op {
		case "wasm.export-memory":
			opts.ExportMemory = true
			opts.MemoryName = name
		case "wasm.set-global":
			opts.Globals = map[uint32]string{uint32(index): value}
		case "wasm.count":
			opts.CountAll = all
			if !all {
				opts.Count = []uint32{uint32(index)}
			}
		}
		edited, undo, err = wasm.Rewrite(b, opts)
		if err != nil {
			return err
		}
	}
	result := map[string]any{"file": out, "bytes": len(edited)}
	if undo != nil {
		if path == "" {
			path = out + ".rollback.json"
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return errors.New("rollback path already exists")
		}
		a, err := filepath.Abs(out)
		if err != nil {
			return err
		}
		b, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if strings.EqualFold(a, b) {
			return errors.New("rollback and output must differ")
		}
		if err := target.AtomicWriteFile(path, marshal(undo), 0600); err != nil {
			return err
		}
		result["rollback"] = path
	}
	if err := target.AtomicWriteFile(out, edited, 0600); err != nil {
		if undo != nil {
			return errors.Join(err, os.Remove(path))
		}
		return err
	}
	return writeJSON(result)
}
