package runtime

import (
	"encoding/json"
	"testing"

	"voodoo/internal/graph"
)

func TestPredicateDomains(t *testing.T) {
	for _, src := range []string{"==1", "a:b == 1", " .x == 1", "x. == 0", "x..y != 2", "a = 1", "a ! 2", "x == 'a'b'", "a=={}", "a==[]", "a < null", "a >= true", "a > \"x\"", "a == 2e"} {
		if _, err := parseCondition(src); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
	e := graph.Event{Topic: "state.changed", Node: "win/edit", Cell: "value", Data: json.RawMessage(`{"Config":{"k-2":1.25,"max":9223372036854775807,"n":null},"ok":true}`)}
	for _, tc := range []struct {
		src  string
		want bool
	}{
		{"", true}, {"topic == 'state.changed'", true}, {"node == \"win/edit\"", true}, {"cell != 'count'", true},
		{"node.value != null", false}, {"data.Config.k-2 > 1.2", true}, {"Config.k-2 <= 1.25", true},
		{"Config.max == 9223372036854775807", true}, {"Config.max != 9223372036854775806", true},
		{"Config.max < 9223372036854775808", true}, {"Config.max >= 9223372036854775808", false},
		{"Config.max > 1e400", false}, {"ok == 1", false}, {"ok == true", true}, {"ok.child == null", false},
		{"Config.n == null", true}, {"Config.missing == null", false}, {"Config != null", false},
	} {
		p, err := parseCondition(tc.src)
		if err != nil || p.matches(e) != tc.want {
			t.Errorf("%q: want %v, parse error %v", tc.src, tc.want, err)
		}
	}
	p, err := parseCondition("data < -9223372036854775808")
	if err != nil || !p.matches(graph.Event{Data: json.RawMessage("-9223372036854775809")}) || p.matches(graph.Event{Data: json.RawMessage("{")}) {
		t.Fatal("negative integer or truncated event", err)
	}
}
