package driverkit

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"strings"
	"unicode/utf8"

	sdk "voodoo/sdk/vdp/go"
)

// Recipe identifies one trusted adapter and reversible action. The caller
// defines this descriptor in code. Only the action arguments come from VDP.
type Recipe struct {
	ID, Driver, Node, Action string
	Options                  []string
}

func (r Recipe) prefix() string {
	opts := ""
	if len(r.Options) > 0 {
		encoded, _ := json.Marshal(r.Options)
		opts = "args = " + string(encoded) + "\n"
	}
	return fmt.Sprintf("[mod]\nid = %q\nname = %q\nversion = \"1.0.0\"\nschema = 3\ntargets = [\"local\"]\ncapabilities = [\"vdp\"]\n\n"+
		"[drivers.%s]\ntransport = \"stdio\"\ncommand = \"voodoo-driver-%s.exe\"\n%s\n"+
		"[rules.replay]\ntrigger = \"apply\"\naction = \"vdp.invoke\"\nargs = '",
		r.ID, r.ID, r.Driver, r.Driver, opts)
}

// Export keeps the literal TOML string on one line even for GLSL, quotes,
// Unicode and apostrophes. encoding/json sorts string map keys.
func (r Recipe) Export(args Object) (string, error) {
	b, err := json.Marshal(Object{"driver": r.Driver, "node": r.Node, "name": r.Action, "args": args})
	if err != nil {
		return "", err
	}
	body := strings.NewReplacer("'", "\\u0027", "\u007f", "\\u007f").Replace(string(b))
	doc := r.prefix() + body + "'\n"
	// Reserve the additional CR bytes of a Windows checkout.
	if len(doc)+strings.Count(doc, "\n") > 64<<10 {
		return "", sdk.Invalid
	}
	return doc, nil
}

// Parse accepts just this canonical document and CRLF checkouts. Never
// execute commands or select a program, target, or path from imported TOML.
func (r Recipe) Parse(doc string) (Object, error) {
	if len(doc) > 64<<10 || !utf8.ValidString(doc) {
		return nil, sdk.Invalid
	}
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	body, ok := strings.CutPrefix(doc, r.prefix())
	if !ok {
		return nil, sdk.Invalid
	}
	body, ok = strings.CutSuffix(body, "'\n")
	if !ok {
		return nil, sdk.Invalid
	}
	var record Object
	if jsonv2.Unmarshal([]byte(body), &record) != nil {
		return nil, sdk.Invalid
	}
	args, ok := record["args"].(Object)
	if !ok {
		return nil, sdk.Invalid
	}
	exact, err := r.Export(args)
	if err != nil || exact != doc {
		return nil, sdk.Invalid
	}
	return args, nil
}
