package shader

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestGLSL(t *testing.T) {
	for _, source := range []string{
		"#version 300 es\nprecision highp float;\nout vec4 col;\nvoid main() {col=vec4(1.);}",
		"void /* frag */ main(void) { /* } */ float a[2]; // (\n }",
	} {
		if err := ValidateGLSL(source); err != nil {
			t.Fatal(err)
		}
	}
	for _, source := range []string{
		"", "//void main(){}", "/* void main() {} */", "void main();", "void main() {{",
		"void main() { (] }", "int main(){}", "void main2(){}", "void main(){}/*", "void main(){}\x00",
		strings.Repeat("(", 257), strings.Repeat("a", 256<<10+1), "\xff", "void main(){}}",
	} {
		if ValidateGLSL(source) == nil {
			t.Fatalf("accepted %q", source)
		}
	}
}

func TestPatchValidation(t *testing.T) {
	p := ShaderPatch{Mod: "a", Canvas: "c", Program: "p", Uniform: "color"}
	for _, v := range []string{"true", "0", "[1,0.4,0,1]", "-3.2e-8"} {
		p.Value = json.RawMessage(v)
		if err := ValidatePatch(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []string{"null", "{}", "[]", "[[1]]", "1e99", "", `"hello"`, "1e999", "[" + strings.Repeat("0,", 4096) + "0]"} {
		p.Value = json.RawMessage(v)
		if ValidatePatch(p) == nil {
			t.Fatalf("accepted invalid uniform %q", v)
		}
	}
	for _, p := range []ShaderPatch{
		{}, {Mod: "bad\nname", Canvas: "c", Pass: "crt"}, {Mod: "a", Canvas: "c", Pass: "unknown"},
		{Mod: "a", Canvas: "c", Pass: "tint", Program: "p"}, {Mod: "a", Canvas: "c", Fragment: "void main(){}"},
		{Mod: "a", Canvas: "c", Program: "p", Fragment: "void main(){}", Uniform: "texture"},
	} {
		if ValidatePatch(p) == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	if err := ValidatePatch(ShaderPatch{Mod: "a", Canvas: "c", Program: "p", Fragment: "void main(){}"}); err != nil {
		t.Fatal(err)
	}
}

func instrument() *ShaderInstrumentor {
	return &ShaderInstrumentor{
		AddInit:    func(context.Context, string) (string, error) { return "script", nil },
		RemoveInit: func(context.Context, string) error { return nil },
		Eval:       func(context.Context, string) (json.RawMessage, error) { return json.RawMessage("true"), nil },
	}
}

func TestController(t *testing.T) {
	ctx := t.Context()
	s := instrument()
	var calls, added, removed, restored int
	var group string
	s.AddInit = func(_ context.Context, script string) (string, error) {
		if script != bootstrap {
			t.Fatal("wrong init source")
		}
		added++
		return "script", nil
	}
	s.RemoveInit = func(_ context.Context, id string) error {
		if id != "script" {
			t.Fatalf("removed script %q", id)
		}
		removed++
		return nil
	}
	s.Call = func(_ context.Context, method string, params, out any) error {
		args := params.(map[string]string)
		if group == "" {
			group = args["objectGroup"]
		}
		if group == "" || group != args["objectGroup"] {
			t.Error("inconsistent CDP object group")
		}
		calls++
		switch method {
		case "Runtime.evaluate":
			return json.Unmarshal([]byte("{\"result\":{\"objectId\":\"proto\"}}"), out)
		case "Runtime.queryObjects":
			if args["prototypeObjectId"] != "proto" {
				t.Error(args)
			}
			return json.Unmarshal([]byte("{\"objects\":{\"objectId\":\"objects\"}}"), out)
		case "Runtime.callFunctionOn":
			if args["objectId"] != "objects" || !strings.Contains(args["functionDeclaration"], ".discover(") {
				t.Error(args)
			}
		case "Runtime.releaseObjectGroup":
		default:
			t.Fatal(method)
		}
		return nil
	}
	p := ShaderPatch{Mod: "a\");alert(1);//", Canvas: "c", Pass: "crt"}
	s.Eval = func(_ context.Context, expr string) (json.RawMessage, error) {
		switch {
		case expr == bootstrap:
		case expr == api+".inspect()":
			return json.Marshal([]CanvasContextInfo{{ID: "c", Kind: "webgl2", Draws: 37}})
		case strings.HasPrefix(expr, api+".apply("):
			var patch ShaderPatch
			if json.Unmarshal([]byte(expr[len(api+".apply("):len(expr)-1]), &patch) != nil || patch.Mod != p.Mod {
				t.Fatal("unquoted patch")
			}
		case strings.HasPrefix(expr, api+".undo("):
			var mod string
			if json.Unmarshal([]byte(expr[len(api+".undo("):len(expr)-1]), &mod) != nil || mod != p.Mod {
				t.Fatal("unquoted undo")
			}
		case strings.Contains(expr, "?.close()"):
			restored++
		default:
			t.Fatalf("unexpected evaluation %q", expr)
		}
		return json.RawMessage("true"), nil
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if err := s.Install(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if contexts, err := s.Inspect(ctx); err != nil || len(contexts) != 1 || contexts[0].Draws != 37 {
		t.Fatal(contexts, err)
	}
	if err := s.Apply(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.Undo(ctx, p.Mod); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if added != 1 || removed != 1 || restored != 1 || calls != 10 {
		t.Fatal(added, removed, restored, calls)
	}
}

func TestRecoverAndDiscoveryErrors(t *testing.T) {
	ctx := t.Context()
	fail := errors.New("disconnected")
	for _, method := range []string{"Runtime.evaluate", "Runtime.queryObjects", "Runtime.callFunctionOn", "Runtime.releaseObjectGroup", "exception"} {
		s := instrument()
		released := false
		s.Call = func(_ context.Context, m string, params, out any) error {
			if m == "Runtime.releaseObjectGroup" {
				released = true
			}
			if m == method {
				return fail
			}
			if m == "Runtime.evaluate" {
				return json.Unmarshal([]byte("{\"result\":{\"objectId\":\"p\"}}"), out)
			}
			if m == "Runtime.callFunctionOn" && method == "exception" {
				return json.Unmarshal([]byte("{\"exceptionDetails\":{}}"), out)
			}
			return nil
		}
		if err := s.Install(ctx); err == nil || !released || s.installed || s.initID != "" {
			t.Error(method, err, released, s)
		}
	}
	s := instrument()
	s.Call = func(context.Context, string, any, any) error { return nil }
	if err := s.Install(ctx); err != nil {
		t.Fatal(err)
	}
	s.RemoveInit = func(context.Context, string) error { return fail }
	if !errors.Is(s.Close(ctx), fail) || s.initID == "" {
		t.Fatal("lost pending init removal")
	}
	s.RemoveInit = instrument().RemoveInit
	s.Eval = func(context.Context, string) (json.RawMessage, error) { return nil, fail }
	if !errors.Is(s.Close(ctx), fail) {
		t.Fatal("lost recovery error")
	}
	s.Eval = instrument().Eval
	if err := s.Close(ctx); err != nil || s.installed {
		t.Fatal(err)
	}
	if Recover(ctx, nil) == nil {
		t.Fatal("accepted missing page")
	}
}

func TestInvalidPage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := instrument()
	if !errors.Is(s.Install(ctx), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	ctx = t.Context()
	if new(ShaderInstrumentor).Install(ctx) == nil {
		t.Fatal("missing callbacks")
	}
	if err := s.Undo(ctx, "unknown"); err != nil {
		t.Fatal(err)
	}
	if s.Apply(ctx, ShaderPatch{}) == nil || s.installed {
		t.Fatal("invalid patch installed")
	}
	s.AddInit = func(context.Context, string) (string, error) { return "", nil }
	if s.Install(ctx) == nil {
		t.Fatal("accepted empty script ID")
	}
	s.AddInit = func(context.Context, string) (string, error) { return "", errors.ErrUnsupported }
	if _, err := s.Inspect(ctx); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal(err)
	}
	s.AddInit = instrument().AddInit
	s.Eval = func(context.Context, string) (json.RawMessage, error) { return nil, nil }
	if s.Install(ctx) == nil {
		t.Fatal("ignored missing acknowledgement")
	}
	s = instrument()
	if err := s.Install(ctx); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"null", "{", "[]" + strings.Repeat(" ", 8<<20)} {
		s.Eval = func(context.Context, string) (json.RawMessage, error) { return json.RawMessage(v), nil }
		if _, err := s.Inspect(ctx); err == nil {
			t.Fatal("invalid inventory accepted")
		}
	}
	s.Eval = func(context.Context, string) (json.RawMessage, error) { return nil, errors.ErrUnsupported }
	if _, err := s.Inspect(ctx); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestPayloadRollback(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, script := range []string{"testdata/rollback.js", "testdata/passes.js"} {
		if out, err := exec.CommandContext(ctx, node, script).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
	}
}

func FuzzGLSL(f *testing.F) {
	for _, src := range []string{"void main(){}", "void main(){gl_FragColor=vec4(1.);}", "#version 300 es\nvoid main(void){/*}*/}", "/*", "void main(){[)]}"} {
		f.Add(src)
	}
	f.Fuzz(func(t *testing.T, source string) {
		err := ValidateGLSL(source)
		p := ShaderPatch{Mod: "f", Canvas: "c", Program: "p", Fragment: source}
		if (ValidatePatch(p) == nil) != (err == nil) {
			t.Fatal("fragment validation disagrees")
		}
		if err != nil {
			return
		}
		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var got ShaderPatch
		if json.Unmarshal(data, &got) != nil || got.Fragment != source || ValidatePatch(got) != nil {
			t.Fatal("patch round trip")
		}
	})
}
