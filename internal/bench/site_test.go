package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	rt "voodoo/internal/runtime"
	"voodoo/internal/trace"
)

const docs = "../../docs/"

func readSite(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(docs + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSiteIntegrity(t *testing.T) {
	markup, css, js := readSite(t, "index.html"), readSite(t, "styles.css"), readSite(t, "app.js")
	if !strings.HasPrefix(markup, "<!doctype html>") || !strings.Contains(markup, "Voodoo — Make live apps programmable.") {
		t.Fatal("missing doctype or brand")
	}
	ids := map[string]bool{}
	var refs []string
	count := map[string]int{}
	for _, s := range []string{markup, readSite(t, "assets/mark.svg")} {
		dec := xml.NewDecoder(strings.NewReader(s))
		for {
			token, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			tag, ok := token.(xml.StartElement)
			if !ok {
				continue
			}
			name := tag.Name.Local
			count[name]++
			for _, attr := range tag.Attr {
				key, value := attr.Name.Local, attr.Value
				if strings.HasPrefix(key, "on") || key == "style" {
					t.Fatalf("inline handler or style on %s", name)
				}
				switch key {
				case "id":
					if value == "" || ids[value] {
						t.Fatalf("duplicate or empty id %q", value)
					}
					ids[value] = true
				case "for", "aria-labelledby", "aria-controls", "data-copy":
					refs = append(refs, strings.Fields(value)...)
				case "src", "href":
					u, err := url.Parse(value)
					if err != nil || value == "" {
						t.Fatalf("bad URL %q", value)
					}
					if u.IsAbs() || u.Host != "" {
						if name != "a" || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
							t.Errorf("external asset or invalid link %q", value)
						}
					} else if u.Path != "" {
						if !filepath.IsLocal(u.Path) {
							t.Errorf("path escapes docs %q", value)
							continue
						}
						if info, err := os.Stat(docs + u.Path); err != nil || !info.Mode().IsRegular() {
							t.Errorf("missing link target %q", value)
						}
					} else {
						refs = append(refs, u.Fragment)
					}
				}
			}
		}
	}
	if count["html"] != 1 || count["h1"] != 1 || count["script"] != 3 || count["article"] != 4 || count["table"] != 1 {
		t.Fatal(count)
	}
	for _, match := range regexp.MustCompile("byID\\(\"([^\"]+)\"\\)").FindAllStringSubmatch(js, -1) {
		refs = append(refs, match[1])
	}
	for _, match := range regexp.MustCompile("url\\(#([^)]+)\\)").FindAllStringSubmatch(markup, -1) {
		refs = append(refs, match[1])
	}
	for _, id := range refs {
		if !ids[id] {
			t.Errorf("unknown element %q", id)
		}
	}
	scripts := js + readSite(t, "runner.js") + readSite(t, "play.js") + readSite(t, "gallery.js")
	css += readSite(t, "gallery.css")
	for _, forbidden := range []string{"@import", "url(", "https://", "http://", "innerHTML", "outerHTML", "new Function", "eval(", "fetch("} {
		if strings.Contains(css, forbidden) || strings.Contains(scripts, forbidden) {
			t.Errorf("external resource or unsafe script %q", forbidden)
		}
	}
	if strings.Count(css, "{") != strings.Count(css, "}") || !strings.Contains(css, "prefers-reduced-motion") {
		t.Fatal("unexpected stylesheet structure")
	}
}

func TestSiteScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("install Node to check the site script")
	}
	for _, file := range []string{"app.js", "play.js", "runner.js", "gallery.js", "reference.js"} {
		if out, err := exec.CommandContext(t.Context(), node, "--check", docs+file).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if out, err := exec.CommandContext(t.Context(), node, "--test", "../../site/site.test.js", "../../site/play.test.js").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestPublishedTrace(t *testing.T) {
	var recording trace.TraceSession
	if err := json.Unmarshal([]byte(readSite(t, "trace.json")), &recording); err != nil {
		t.Fatal(err)
	}
	bundle, err := trace.Compile(t.Context(), recording, "", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	m, err := modpkg.ParseManifest(bundle.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Rules) != 1 || m.Rules[0].Action != "bus.publish" || !strings.Contains(m.Rules[0].Args, "demo.ready") {
		t.Fatal("the walkthrough must produce one demo.ready rule")
	}
}

func TestPublishedPreview(t *testing.T) {
	dec := xml.NewDecoder(strings.NewReader(readSite(t, "index.html")))
	var sample string
	for sample == "" {
		token, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		tag, ok := token.(xml.StartElement)
		if !ok || tag.Name.Local != "code" {
			continue
		}
		for _, a := range tag.Attr {
			if a.Name.Local == "id" && a.Value == "manifest" {
				if err := dec.DecodeElement(&sample, &tag); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, budget := range []int{1, 16, 40, 64} {
		manifest := strings.Replace(sample, ">= 16", ">= "+strconv.Itoa(budget), 1)
		parsed, err := modpkg.ParseManifest([]byte(manifest))
		if err != nil {
			t.Fatal(err)
		}
		var sent []byte
		stack := rt.New(t.Context(), rt.Host{Publish: func(_ context.Context, topic string, payload json.RawMessage) error {
			if topic != "frame.slow" {
				t.Fatalf("sent to %s", topic)
			}
			sent = payload
			return nil
		}})
		if err := stack.Install(t.Context(), parsed); err != nil {
			t.Fatal(err)
		}
		for _, value := range []int{budget - 1, budget, budget + 1} {
			sent = nil
			data, _ := json.Marshal(map[string]int{"ms": value})
			if err := stack.Dispatch(t.Context(), graph.Event{Topic: "bus.frame.tick", Data: data}); err != nil {
				t.Fatal(err)
			}
			if (value >= budget) != bytes.Equal(sent, data) || value < budget && sent != nil {
				t.Fatalf("value=%d budget=%d got %s", value, budget, sent)
			}
		}
		if err := stack.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBrandArtwork(t *testing.T) {
	for _, name := range []string{"voodoo-logo-dark", "voodoo-logo-light", "social-preview"} {
		svg := readSite(t, "assets/"+name+".svg")
		dec := xml.NewDecoder(strings.NewReader(svg))
		for {
			token, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if tag, ok := token.(xml.StartElement); ok {
				switch tag.Name.Local {
				case "script", "foreignObject", "image":
					t.Fatalf("%s: unexpected %s", name, tag.Name.Local)
				case "animate", "animateTransform":
					if !strings.HasPrefix(name, "voodoo-logo") {
						t.Fatalf("%s: unexpected %s", name, tag.Name.Local)
					}
				}
				for _, attr := range tag.Attr {
					if strings.HasPrefix(attr.Name.Local, "on") || attr.Name.Local == "href" && !strings.HasPrefix(attr.Value, "#") {
						t.Fatalf("%s: unsafe attribute %s", name, attr.Name.Local)
					}
				}
			}
		}
		if strings.HasPrefix(name, "voodoo-logo") && !strings.Contains(svg, "<animate") {
			t.Errorf("%s must preserve SMIL wordmark animation", name)
		}
	}
	cfg, err := png.DecodeConfig(strings.NewReader(readSite(t, "assets/social-preview.png")))
	if err != nil || cfg.Width != 1280 || cfg.Height != 640 {
		t.Fatalf("social preview %dx%d: %v", cfg.Width, cfg.Height, err)
	}
}
