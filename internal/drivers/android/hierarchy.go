package android

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	"voodoo/internal/graph"
)

type element struct {
	graph.Node
	x, y    int
	checked bool
}

var (
	boundsPattern = regexp.MustCompile(`^\[([0-9]{1,5}),([0-9]{1,5})\]\[([0-9]{1,5}),([0-9]{1,5})\]$`)
	resourceName  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.]{0,127}$`)
	className     = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.$]{0,159}$`)
	errHierarchy  = errors.New("android: malformed or excessive UI hierarchy")
)

func center(bounds string) (int, int, bool) {
	m := boundsPattern.FindStringSubmatch(bounds)
	if m == nil {
		return 0, 0, false
	}
	x1, _ := strconv.Atoi(m[1])
	y1, _ := strconv.Atoi(m[2])
	x2, _ := strconv.Atoi(m[3])
	y2, _ := strconv.Atoi(m[4])
	return (x1 + x2) / 2, (y1 + y2) / 2, x1 < x2 && y1 < y2 && x2 <= 32768 && y2 <= 32768
}

func quoted(value string) json.RawMessage {
	b, _ := json.Marshal(value)
	return b
}

func node(id, parent graph.NodeID, role, name string) graph.Node {
	return graph.Node{ID: id, Parent: parent, Provider: "android", Kind: graph.VDP, Role: role, Name: name}
}

func (d *Driver) parseUI(data []byte) ([]element, error) {
	if len(data) > maxDump {
		return nil, errHierarchy
	}
	for tag := range bytes.SplitSeq(data, []byte{'<'}) {
		if len(tag) > 16<<10 || bytes.Count(tag, []byte{'='}) > 128 {
			return nil, errHierarchy
		}
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var result []element
	var parents []graph.NodeID
	ids := make(map[graph.NodeID]int)
	ended := false
	for {
		tok, err := dec.Token()
		if err == io.EOF && ended {
			return result, nil
		}
		if err != nil {
			return nil, errHierarchy
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if ended || t.Name.Space != "" || len(parents) >= 64 {
				return nil, errHierarchy
			}
			if len(parents) == 0 {
				if t.Name.Local != "hierarchy" {
					return nil, errHierarchy
				}
				parents = append(parents, graph.NodeID("device/"+d.serial))
				continue
			}
			if t.Name.Local != "node" || len(result) >= 800 || len(t.Attr) > 64 {
				return nil, errHierarchy
			}
			parent := parents[len(parents)-1]
			parents = append(parents, "")
			if parent == "" {
				continue
			}
			attrs := make(map[string]string, len(t.Attr))
			for _, a := range t.Attr {
				if _, exists := attrs[a.Name.Local]; exists || a.Name.Space != "" {
					return nil, errHierarchy
				}
				attrs[a.Name.Local] = a.Value
			}
			// UI text and content descriptions may contain personal data.
			if attrs["package"] != d.pkg || attrs["password"] != "false" {
				continue
			}
			class := attrs["class"]
			if !className.MatchString(class) || strings.HasSuffix(class, ".") {
				continue
			}
			role := strings.ToLower(class[strings.LastIndexByte(class, '.')+1:])
			name, valid := strings.CutPrefix(attrs["resource-id"], d.pkg+":id/")
			valid = valid && resourceName.MatchString(name)
			id := graph.NodeID("ordinal/" + strconv.Itoa(len(result)))
			unique := valid
			if valid {
				stable := graph.NodeID("ui/" + name)
				if index, exists := ids[stable]; exists {
					// Recycled list rows often share an ID. None of them is a safe tap target.
					result[index].Actions = nil
					if len(result[index].Cells) > 0 {
						result[index].Cells[0].Writable = false
					}
					unique = false
				} else {
					id = stable
					ids[id] = len(result)
				}
			} else {
				name = role
			}
			e := element{Node: node(id, parent, role, name)}
			e.Attributes = graph.AttributeMap{"class": quoted(class)}
			if valid {
				e.Attributes["id"] = quoted(name)
			}
			x, y, inBounds := center(attrs["bounds"])
			if inBounds {
				e.Attributes["bounds"] = quoted(attrs["bounds"])
			}
			if attrs["checkable"] == "true" && (attrs["checked"] == "true" || attrs["checked"] == "false") {
				e.checked = attrs["checked"] == "true"
				writable := d.input && unique && inBounds && attrs["enabled"] == "true" && attrs["clickable"] == "true" &&
					(class == "android.widget.CheckBox" || class == "android.widget.Switch" || class == "android.widget.ToggleButton")
				e.Cells = []graph.StateCell{{Name: "checked", Value: json.RawMessage(attrs["checked"]), Writable: writable}}
				if writable {
					e.x, e.y = x, y
					e.Actions = []graph.ActionSpec{{Name: "toggle", Reversible: true}}
				}
			}
			parents[len(parents)-1] = id
			result = append(result, e)
		case xml.EndElement:
			parents = parents[:len(parents)-1]
			ended = len(parents) == 0
		case xml.CharData:
			s := strings.TrimSpace(string(t))
			if s != "" && !(ended && (s == "UI hierchary dumped to: /dev/tty" || s == "UI hierarchy dumped to: /dev/tty")) {
				return nil, errHierarchy
			}
		case xml.ProcInst:
			if t.Target != "xml" || ended || len(parents) != 0 {
				return nil, errHierarchy
			}
		default:
			return nil, errHierarchy
		}
	}
}
