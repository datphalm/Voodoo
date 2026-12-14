package main

import (
	"strings"
	"testing"

	"voodoo/internal/modpkg"
	rt "voodoo/internal/runtime"
)

func TestShaderDocuments(t *testing.T) {
	gfx := graphics{backend: "opengl"}
	src := "#version 330 core\n// 'quoted' and \"quoted\" ☀\nout vec4 color; void main(){color=vec4(0,1,0,1);}\n"
	if !sourceOK(src) {
		t.Fatal("valid source rejected")
	}
	for _, invalid := range []string{"", "#include \"local\"", "#version 450\n #  include \"local\"", "bad\x00shader", "shader\\\n", strings.Repeat("a", 16385)} {
		if sourceOK(invalid) {
			t.Fatalf("accepted %q", invalid[:min(len(invalid), 32)])
		}
	}
	spec := gfx.recipe()
	recipe, err := spec.Export(object{"source": src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := spec.Export(object{"source": strings.Repeat("'", 16384)}); err == nil {
		t.Fatal("oversized escaped manifest accepted")
	}
	manifest, err := modpkg.ParseManifest([]byte(recipe))
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Validate(manifest); err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{recipe, strings.ReplaceAll(recipe, "\n", "\r\n")} {
		args, err := spec.Parse(doc)
		if err != nil || args["source"] != src {
			t.Fatal("recipe lost GLSL text", err)
		}
	}
	for _, doc := range []string{recipe + "# extra\n", strings.Replace(recipe, "recipe.apply", "shader.push", 1), strings.Replace(recipe, "-backend", "-other", 1)} {
		if _, err := spec.Parse(doc); err == nil {
			t.Fatal("accepted modified driver spec")
		}
	}
	gfx.backend = "vulkan"
	if _, err := gfx.recipe().Parse(recipe); err == nil {
		t.Fatal("accepted different backend")
	}
}
