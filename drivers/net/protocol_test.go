package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func payload(protocol string, wire []byte, response bool) ([]byte, error) {
	m, err := parseMessage(protocol, wire, response)
	return m.body, err
}

func BenchmarkTransformRequest(b *testing.B) {
	body := []byte(`{"name":"item","details":{"qty":42},"note":"` + strings.Repeat("x", 2048) + `"}`)
	rules := []Rule{{"name", "item", "replacement", "both"}}
	for _, protocol := range []string{"http", "chunked", "ws", "ws-fragmented"} {
		b.Run(protocol, func(b *testing.B) {
			wire, err := makeRequest(protocol, 1234, body)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(wire)))
			for b.Loop() {
				if _, changed, err := transformRequest(protocol, wire, rules); err != nil || !changed {
					b.Fatalf("changed=%t, %v", changed, err)
				}
			}
		})
	}
}

func TestTransformBufferOwnership(t *testing.T) {
	padding := strings.Repeat("a", 2048)
	from := []byte(`{"name":"\\","note":"` + padding + `"}`)
	to := []byte(`{"name":"<雪>","note":"` + padding + `"}`)
	rules := []Rule{{"name", "\\", "<雪>", "both"}}
	for _, protocol := range []string{"http", "chunked", "ws", "ws-fragmented"} {
		wire, err := makeRequest(protocol, 1234, from)
		if err != nil {
			t.Fatal(err)
		}
		saved := bytes.Clone(wire)
		var out []byte
		n := testing.AllocsPerRun(20, func() {
			var changed bool
			out, changed, err = transformRequest(protocol, wire, rules)
			if err != nil || !changed {
				t.Fatalf("%s changed=%v, %v", protocol, changed, err)
			}
		})
		if n > 32 || !bytes.Equal(wire, saved) {
			t.Fatalf("%s used %.0f allocations or modified input", protocol, n)
		}
		clear(wire)
		got, err := payload(protocol, out, false)
		if err != nil || !bytes.Equal(got, to) {
			t.Fatalf("%s lost independently rewritable bytes: %v", protocol, err)
		}
	}
}

func TestRuleScopes(t *testing.T) {
	a, b := Rule{"name", "a", "b", "http"}, Rule{"name", "a", "c", "ws"}
	all := Rule{"name", "a", "d", "both"}
	if !validRules(nil) || !validRules([]Rule{a, b}) {
		t.Fatal("independent scopes rejected")
	}
	for i, rules := range [][]Rule{
		{a, a}, {b, all}, {all, a}, {{"", "a", "b", "ws"}}, {{"name", "a", "b", "udp"}},
		{{"a\r\nb", "a", "b", "both"}}, {{"id", "a", "\xff", "http"}},
		{{" ", "a", "b", "http"}}, {{strings.Repeat("x", 129), "a", "b", "both"}},
		{{"id", "a", strings.Repeat("b", 8192), "ws"}},
	} {
		if validRules(rules) {
			t.Errorf("invalid rule set %d", i)
		}
	}
	var many []Rule
	for i := range 17 {
		many = append(many, Rule{fmt.Sprintf("k%d", i), "a", "b", "both"})
	}
	if !validRules(many[:16]) || validRules(many) {
		t.Fatal("wrong rule count limit")
	}
}

func TestTransformPreservesUnmatchedBytes(t *testing.T) {
	before := []byte(" \n" + `{ "\u006eame" : "\u0061" , "nested": {"name":"a"}, "x":1e+500, "n":null, "z":"old"}` + "\r\n")
	rules := []Rule{
		{"name", "a", "Đèn ✨", "http"}, {"name", "a", "socket", "ws"},
		{"z", "old", "a\"\r\nb", "both"}, {"n", "", "not a string", "both"},
	}
	for _, proto := range []string{"http", "ws"} {
		t.Run(proto, func(t *testing.T) {
			wire, err := makeRequest(proto, 1234, before)
			if err != nil {
				t.Fatal(err)
			}
			snapshot := bytes.Clone(wire)
			for _, noop := range [][]Rule{nil, {{"name", "different", "b", "both"}}, {{"name", "a", "a", "both"}}, {{"n", "", "b", "both"}}} {
				got, changed, err := transformRequest(proto, wire, noop)
				if err != nil || changed || !bytes.Equal(got, snapshot) {
					t.Fatalf("passthrough changed bytes: %v %v", changed, err)
				}
			}
			edited, changed, err := transformRequest(proto, wire, rules)
			if err != nil || !changed || !bytes.Equal(wire, snapshot) {
				t.Fatalf("bad transform: %v, %v", changed, err)
			}
			first := "socket"
			if proto == "http" {
				first = "Đèn ✨"
			}
			want := strings.Replace(string(before), `\u0061`, first, 1)
			want = strings.Replace(want, `"old"`, `"a\"\r\nb"`, 1)
			got, err := payload(proto, edited, false)
			if err != nil || string(got) != want {
				t.Fatalf("got %q want %q: %v", got, want, err)
			}
			again, changed, err := transformRequest(proto, wire, rules)
			if err != nil || !changed || !bytes.Equal(edited, again) {
				t.Fatal("non-deterministic rewrite")
			}
		})
	}
}

func sizedJSON(n int) []byte {
	return []byte(`{"x":"` + strings.Repeat("r", n-8) + `"}`)
}

func TestLoopbackBoundaries(t *testing.T) {
	for _, pair := range [][2]int{{8, 125}, {125, 126}, {126, 125}, {8, 8192}, {8192, 8}} {
		from, to := pair[0], pair[1]
		for _, proto := range []string{"http", "ws"} {
			t.Run(fmt.Sprintf("%s-%d-%d", proto, from, to), func(t *testing.T) {
				wire, err := makeRequest(proto, 65535, sizedJSON(from))
				if err != nil {
					t.Fatal(err)
				}
				r := Rule{"x", strings.Repeat("r", from-8), strings.Repeat("r", to-8), "both"}
				wire, changed, err := transformRequest(proto, wire, []Rule{r})
				if err != nil || !changed {
					t.Fatalf("rewrite %v %v", changed, err)
				}
				want := sizedJSON(to)
				var response []byte
				if proto == "http" {
					// Check Content-Length, host, path and actual read length with
					// the independent Go HTTP implementation used by the server.
					req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(wire)))
					if err != nil {
						t.Fatal(err)
					}
					body, err := io.ReadAll(req.Body)
					req.Body.Close()
					if err != nil || req.Host != "127.0.0.1:65535" || req.RequestURI != "/echo" || req.Method != "POST" || req.ContentLength != int64(to) || !bytes.Equal(body, want) {
						t.Fatal("wrong HTTP framing", err)
					}
					response = fmt.Appendf(nil, "HTTP/1.1 200 OK\r\nDate: Sat, 11 Jul 2026 13:00:00 GMT\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", to, want)
				} else {
					h := 2
					if wire[0] != 0x81 || wire[1]&0x80 == 0 {
						t.Fatal("expected final masked text frame")
					}
					if to > 125 {
						if wire[1] != 0xfe || int(binary.BigEndian.Uint16(wire[2:])) != to {
							t.Fatal("expected extended length")
						}
						h = 4
					} else if int(wire[1]&0x7f) != to {
						t.Fatal("expected short length")
					}
					if len(wire) != h+4+to {
						t.Fatal("bad wire size")
					}
					for i, b := range want {
						if b != wire[h+4+i]^wire[h+i%4] {
							t.Fatalf("wrong mask at byte %d", i)
						}
					}
					response = append(bytes.Clone(wire[:h]), want...)
					response[1] &= 0x7f
				}
				got, err := payload(proto, response, true)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("reply mismatch %v", err)
				}
				for _, bad := range [][]byte{response[:len(response)-1], append(bytes.Clone(response), 'x'), wire} {
					if _, err := payload(proto, bad, true); err == nil {
						t.Fatal("accepted invalid reply")
					}
				}
			})
		}
	}
}

func TestParallelMessageTransform(t *testing.T) {
	rules := []Rule{{"x", "a", "長い名前", "both"}}
	for _, proto := range []string{"http", "ws"} {
		wire, err := makeRequest(proto, 65535, []byte(`{"x":"a"}`))
		if err != nil {
			t.Fatal(err)
		}
		for worker := range 8 {
			t.Run(fmt.Sprintf("%s-%d", proto, worker), func(t *testing.T) {
				t.Parallel()
				for range 64 {
					edited, changed, err := transformRequest(proto, wire, rules)
					if err != nil || !changed {
						t.Fatal(err)
					}
					got, err := payload(proto, edited, false)
					if err != nil || string(got) != `{"x":"長い名前"}` {
						t.Fatalf("wrong UTF-8 body %q: %v", got, err)
					}
				}
			})
		}
	}
}

func TestRejectMalformedMessages(t *testing.T) {
	for _, body := range [][]byte{
		nil, []byte("null"), []byte("[]"), []byte("{}{}"), []byte(`{"a":"\ud800"}`),
		[]byte(`{"a":"x","\u0061":"y"}`), []byte(`{"a":{"n":0,"n":1}}`),
		[]byte("{\"a\":\"\xff\"}"), sizedJSON(8193),
	} {
		for _, proto := range []string{"http", "ws"} {
			if _, err := makeRequest(proto, 1234, body); err == nil {
				t.Errorf("accepted invalid body of %d bytes", len(body))
			}
		}
	}
	for _, port := range []int{-1, 0, 65536} {
		if _, err := makeRequest("http", port, []byte("{}")); err == nil {
			t.Error("accepted bad port", port)
		}
	}
	httpWire, err := makeRequest("http", 3456, []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	for _, replace := range [][2]string{
		{"127.0.0.1", "localhost"}, {"3456", "0"}, {"3456", "65536"}, {"POST", "GET"}, {"/echo", "/other"},
		{"Content-Length: 2", "Content-Length: 02"}, {"Length: 2", "Length: 3"},
		{"Length: 2", "Length: 2\r\ncontent-length: 2"}, {"Host: ", "Host : "},
		{"Content-Length:", "Transfer-Encoding: chunked\r\nContent-Length:"}, {"application/json", "text/plain"},
		{"keep-alive", "keep-alive\nX: 0"}, {"keep-alive", "keep-alive\r\n X: 0"},
		{"\r\n", "\n"}, {"\r\n\r\n", " \r\n"}, {"{}", "{}{}"},
	} {
		w := []byte(strings.Replace(string(httpWire), replace[0], replace[1], 1))
		if _, _, err := transformRequest("http", w, nil); err == nil {
			t.Error("accepted", replace)
		}
	}
	for _, w := range [][]byte{
		nil, {0x81}, {0x81, 126}, {0x81, 126, 0, 2, '{', '}'}, {0x81, 127, 0, 0, 0, 0, 0, 0, 0, 2, '{', '}'},
		{0x01, 2, '{', '}'}, {0x82, 2, '{', '}'}, {0xc1, 2, '{', '}'}, {0x81, 0x82, 0, 0, 0, 0, '{', '}'},
	} {
		if _, err := payload("ws", w, true); err == nil {
			t.Errorf("accepted malformed frame %x", w)
		}
	}
	for _, proto := range []string{"http", "ws"} {
		wire, err := makeRequest(proto, 1, []byte(`{"x":""}`))
		if err != nil {
			t.Fatal(err)
		}
		for i := range wire {
			if _, _, err := transformRequest(proto, wire[:i], nil); err == nil {
				t.Fatalf("accepted %s prefix of length %d", proto, i)
			}
		}
		rule := Rule{"x", "", strings.Repeat("\n", 4096), "both"}
		if out, changed, err := transformRequest(proto, wire, []Rule{rule}); err == nil || changed || out != nil {
			t.Fatal("accepted oversized expanded JSON")
		}
	}
}
