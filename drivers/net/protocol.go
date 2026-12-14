package main

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The fixture exchanges one JSON object per POST or complete text frame.
const (
	maxJSONBody   = 8192
	maxHTTPHeader = 4096
)

var (
	errMessage  = errors.New("invalid loopback message")
	errJSONBody = errors.New("expected a strict JSON object of at most 8192 bytes")
)

type Rule struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
	Scope string `json:"scope"`
}

// A field has at most one rule for each protocol. Even overlapping "both"
// rules are rejected so the result never depends on evaluation order.
func validRules(rules []Rule) bool {
	if len(rules) > 16 {
		return false
	}
	used := make(map[string]uint8)
	remaining := maxJSONBody
	for _, r := range rules {
		remaining -= len(r.Field) + len(r.From) + len(r.To)
		if remaining < 0 || r.Field == "" || len(r.Field) > 128 || !utf8.ValidString(r.Field) ||
			!utf8.ValidString(r.From) || !utf8.ValidString(r.To) || strings.TrimSpace(r.Field) != r.Field ||
			strings.IndexFunc(r.Field, unicode.IsControl) >= 0 {
			return false
		}
		var scope uint8
		switch r.Scope {
		case "http":
			scope = 1
		case "ws":
			scope = 2
		case "both":
			scope = 3
		default:
			return false
		}
		if used[r.Field]&scope != 0 {
			return false
		}
		used[r.Field] |= scope
	}
	return true
}

func validBody(body []byte) bool {
	v := jsontext.Value(body)
	return len(body) <= maxJSONBody && v.Kind() == '{' && v.IsValid()
}

func makeRequest(protocol string, port int, body []byte) ([]byte, error) {
	if port < 1 || port > 65535 {
		return nil, errMessage
	}
	if !validBody(body) {
		return nil, errJSONBody
	}
	switch protocol {
	case "http":
		head := fmt.Sprintf("POST /echo HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: keep-alive\r\n\r\n", port, len(body))
		return append([]byte(head), body...), nil
	case "ws":
		var mask [4]byte
		if _, err := rand.Read(mask[:]); err != nil {
			return nil, err
		}
		return clientFrame(body, mask), nil
	default:
		return nil, errMessage
	}
}

func clientFrame(body []byte, mask [4]byte) []byte {
	frame := make([]byte, 1, len(body)+8)
	frame[0] = 0x81 // FIN, text, no extensions.
	if len(body) <= 125 {
		frame = append(frame, 0x80|byte(len(body)))
	} else {
		frame = append(frame, 0x80|126)
		frame = binary.BigEndian.AppendUint16(frame, uint16(len(body)))
	}
	frame = append(frame, mask[:]...)
	for i, b := range body {
		frame = append(frame, b^mask[i%4])
	}
	return frame
}

// HTTP records retain the byte positions of the Content-Length digits.
// A WebSocket request retains the key generated for this as-yet-unsent frame.
type message struct {
	body                   []byte
	mask                   [4]byte
	lengthStart, lengthEnd int
}

func readFrame(wire []byte, response bool) (message, error) {
	if len(wire) < 2 || wire[0] != 0x81 || (wire[1]&0x80 != 0) == response {
		return message{}, errMessage
	}
	n := int(wire[1] & 0x7f)
	b := wire[2:]
	switch n {
	case 126:
		if len(b) < 2 {
			return message{}, errMessage
		}
		n = int(binary.BigEndian.Uint16(b))
		if n < 126 {
			return message{}, errMessage
		}
		b = b[2:]
	case 127:
		return message{}, errMessage // No canonical 64-bit length fits the bound.
	}
	if n > maxJSONBody {
		return message{}, errMessage
	}
	if response {
		if len(b) != n {
			return message{}, errMessage
		}
		return message{body: b}, nil
	}
	if len(b) != 4+n {
		return message{}, errMessage
	}
	m := message{body: make([]byte, n), mask: [4]byte(b[:4])}
	for i, x := range b[4:] {
		m.body[i] = x ^ m.mask[i%4]
	}
	return m, nil
}

// Accept the private fixture's HTTP/1.1 subset. Reject folded headers,
// duplicate framing, transfer codings and concatenated messages before
// interpreting any JSON. Header names are matched case-insensitively.
func readHTTP(wire []byte, response bool) (message, error) {
	if len(wire) > maxHTTPHeader+maxJSONBody {
		return message{}, errMessage
	}
	head, body, ok := bytes.Cut(wire, []byte("\r\n\r\n"))
	if !ok || len(head)+4 > maxHTTPHeader || len(body) > maxJSONBody {
		return message{}, errMessage
	}
	start, headers, ok := strings.Cut(string(head), "\r\n")
	if !ok || response && start != "HTTP/1.1 200 OK" || !response && start != "POST /echo HTTP/1.1" {
		return message{}, errMessage
	}
	m := message{body: body}
	seen := map[string]bool{}
	offset := len(start) + 2
	for line := range strings.SplitSeq(headers, "\r\n") {
		name, raw, ok := strings.Cut(line, ":")
		if !ok || name == "" || strings.IndexFunc(line, func(c rune) bool { return c < 32 && c != '\t' || c > 126 }) >= 0 {
			return message{}, errMessage
		}
		name = strings.ToLower(name)
		if seen[name] {
			return message{}, errMessage
		}
		seen[name] = true
		value := strings.Trim(raw, " \t")
		switch name {
		case "content-length":
			if value != strconv.Itoa(len(body)) {
				return message{}, errMessage
			}
			m.lengthStart = offset + len(name) + 1 + strings.Index(raw, value)
			m.lengthEnd = m.lengthStart + len(value)
		case "host":
			port, ok := strings.CutPrefix(value, "127.0.0.1:")
			p, err := strconv.ParseUint(port, 10, 16)
			if response || !ok || err != nil || p == 0 || strconv.FormatUint(p, 10) != port {
				return message{}, errMessage
			}
		case "content-type":
			if !strings.EqualFold(value, "application/json") && !strings.EqualFold(value, "application/json; charset=utf-8") {
				return message{}, errMessage
			}
		case "connection":
			if !strings.EqualFold(value, "keep-alive") {
				return message{}, errMessage
			}
		case "date":
			if !response {
				return message{}, errMessage
			}
		default:
			return message{}, errMessage
		}
		offset += len(line) + 2
	}
	if !seen["content-length"] || !response && (!seen["host"] || !seen["content-type"]) {
		return message{}, errMessage
	}
	return m, nil
}

func parseMessage(protocol string, wire []byte, response bool) (message, error) {
	var m message
	var err error
	switch protocol {
	case "http":
		m, err = readHTTP(wire, response)
	case "ws":
		m, err = readFrame(wire, response)
	default:
		return message{}, errMessage
	}
	if err != nil {
		return message{}, err
	}
	if !validBody(m.body) {
		return message{}, errJSONBody
	}
	return m, nil
}

func payload(protocol string, wire []byte, response bool) ([]byte, error) {
	m, err := parseMessage(protocol, wire, response)
	return m.body, err
}

// Splice only matched string literals. This preserves key order, whitespace,
// escape spelling, nested objects and numbers too large for a float64.
func rewriteBody(protocol string, body []byte, rules []Rule) ([]byte, bool, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(body))
	if _, err := dec.ReadToken(); err != nil {
		return nil, false, errJSONBody
	}
	var out []byte
	cursor := 0
	for dec.PeekKind() != '}' {
		name, err := dec.ReadToken()
		if err != nil {
			return nil, false, errJSONBody
		}
		field := name.String()
		raw, err := dec.ReadValue()
		if err != nil {
			return nil, false, errJSONBody
		}
		if raw.Kind() != '"' {
			continue
		}
		for _, r := range rules {
			if field != r.Field || r.Scope != "both" && r.Scope != protocol || r.From == r.To {
				continue
			}
			var original string
			if json.Unmarshal(raw, &original) != nil {
				return nil, false, errJSONBody
			}
			if original != r.From {
				continue
			}
			encoded, err := json.Marshal(r.To)
			if err != nil {
				return nil, false, errJSONBody
			}
			end := int(dec.InputOffset())
			out = append(out, body[cursor:end-len(raw)]...)
			out = append(out, encoded...)
			cursor = end
			break
		}
	}
	if cursor == 0 {
		return body, false, nil
	}
	out = append(out, body[cursor:]...)
	if !validBody(out) {
		return nil, false, errJSONBody
	}
	return out, true, nil
}

func transformRequest(protocol string, wire []byte, rules []Rule) (out []byte, changed bool, err error) {
	if !validRules(rules) {
		return nil, false, errors.New("invalid loopback rules")
	}
	m, err := parseMessage(protocol, wire, false)
	if err != nil {
		return nil, false, err
	}
	if len(rules) == 0 {
		return wire, false, nil
	}
	body, changed, err := rewriteBody(protocol, m.body, rules)
	if err != nil {
		return nil, false, err
	}
	if !changed {
		return wire, false, nil
	}
	if protocol == "ws" {
		return clientFrame(body, m.mask), true, nil
	}
	head := wire[:len(wire)-len(m.body)]
	out = append(out, head[:m.lengthStart]...)
	out = strconv.AppendInt(out, int64(len(body)), 10)
	out = append(out, head[m.lengthEnd:]...)
	if len(out) > maxHTTPHeader {
		return nil, false, errMessage
	}
	return append(out, body...), true, nil
}
