package main

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The fixture exchanges one JSON object per POST or reassembled WS message.
const (
	maxJSONBody   = 8192
	maxHTTPHeader = 4096
	maxFragments  = 64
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
	switch streamProtocol(protocol) {
	case "http":
		head := fmt.Appendf(nil, "POST /echo HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nContent-Type: application/json\r\n", port)
		if protocol == "chunked" {
			head = append(head, "Transfer-Encoding: chunked\r\nConnection: keep-alive\r\n\r\n"...)
			return appendChunks(head, body), nil
		}
		head = fmt.Appendf(head, "Content-Length: %d\r\nConnection: keep-alive\r\n\r\n", len(body))
		return append(head, body...), nil
	case "ws":
		n := 1
		if strings.HasSuffix(protocol, "-fragmented") {
			n = min(3, len(body))
		}
		masks := make([][4]byte, n)
		for i := range masks {
			if _, err := rand.Read(masks[i][:]); err != nil {
				return nil, err
			}
		}
		return clientFrames(body, wsOpcode(protocol), masks), nil
	default:
		return nil, errMessage
	}
}

// Wire formats share the connection (and rule scope) of their protocol.
func streamProtocol(protocol string) string {
	switch protocol {
	case "http", "chunked":
		return "http"
	case "ws", "ws-fragmented", "ws-binary", "ws-binary-fragmented":
		return "ws"
	}
	return ""
}

// lengths holds observed chunk or frame payload lengths. Only unsent WS
// messages retain their mask keys, one key per client frame.
type message struct {
	body                   []byte
	lengths                []int
	masks                  [][4]byte
	opcode                 byte
	lengthStart, lengthEnd int
}

func wsOpcode(protocol string) byte {
	if strings.HasPrefix(protocol, "ws-binary") {
		return 2
	}
	return 1
}

func clientFrames(body []byte, opcode byte, masks [][4]byte) []byte {
	wire := make([]byte, 0, len(body)+8*len(masks))
	for i, mask := range masks {
		remaining := len(masks) - i
		n := len(body) / remaining
		if remaining == 1 {
			opcode |= 0x80 // FIN
		}
		wire = append(wire, opcode)
		opcode = 0 // continuation
		if n <= 125 {
			wire = append(wire, 0x80|byte(n))
		} else {
			wire = append(wire, 0x80|126)
			wire = binary.BigEndian.AppendUint16(wire, uint16(n))
		}
		wire = append(wire, mask[:]...)
		for j, b := range body[:n] {
			wire = append(wire, b^mask[j%4])
		}
		body = body[n:]
	}
	return wire
}

// Read one uncompressed data message, accepting only continuation frames
// after the initial opcode. UTF-8 validation is for the reassembled JSON.
func readFrames(wire []byte, response bool, opcode byte) (message, error) {
	m := message{opcode: opcode}
	for range maxFragments {
		if len(wire) < 2 || wire[0]&0x7f != opcode || (wire[1]&0x80 != 0) == response {
			return message{}, errMessage
		}
		final := wire[0]&0x80 != 0
		n := int(wire[1] & 0x7f)
		wire = wire[2:]
		switch n {
		case 126:
			if len(wire) < 2 || binary.BigEndian.Uint16(wire) < 126 {
				return message{}, errMessage
			}
			n = int(binary.BigEndian.Uint16(wire))
			wire = wire[2:]
		case 127:
			return message{}, errMessage // No canonical 64-bit length fits the bound.
		}
		if n > maxJSONBody-len(m.body) {
			return message{}, errMessage
		}
		m.lengths = append(m.lengths, n)
		if !final && len(m.lengths) == 1 {
			// The complete wire bounds the reassembled body, including
			// continuations. Never reserve beyond the decoded size limit.
			m.body = make([]byte, 0, min(len(wire), maxJSONBody))
		}
		if response {
			if len(wire) < n {
				return message{}, errMessage
			}
			if final && len(m.lengths) == 1 {
				m.body = wire[:n]
			} else {
				m.body = append(m.body, wire[:n]...)
			}
		} else {
			if len(wire) < 4+n {
				return message{}, errMessage
			}
			mask := [4]byte(wire[:4])
			m.masks = append(m.masks, mask)
			wire = wire[4:]
			if final && len(m.lengths) == 1 {
				m.body = make([]byte, 0, n)
			}
			for j, b := range wire[:n] {
				m.body = append(m.body, b^mask[j%4])
			}
		}
		wire = wire[n:]
		if final {
			if len(wire) != 0 {
				return message{}, errMessage
			}
			return m, nil
		}
		opcode = 0
	}
	return message{}, errMessage
}

func appendChunks(dst, body []byte) []byte {
	for remaining := min(3, len(body)); remaining > 0; remaining-- {
		n := len(body) / remaining
		dst = strconv.AppendInt(dst, int64(n), 16)
		dst = append(dst, "\r\n"...)
		dst = append(dst, body[:n]...)
		dst = append(dst, "\r\n"...)
		body = body[n:]
	}
	return append(dst, "0\r\n\r\n"...)
}

// This fixture advertises no trailers or chunk extensions. Bound the total
// decoded payload and chunk count before appending any fragment.
func readChunks(wire []byte) (message, error) {
	var m message
	for {
		size, rest, found := bytes.Cut(wire, []byte("\r\n"))
		if !found || len(size) == 0 || len(size) > 4 {
			return message{}, errMessage
		}
		n64, err := strconv.ParseUint(string(size), 16, 16)
		n := int(n64)
		if err != nil || n > maxJSONBody-len(m.body) || len(rest) < n+2 || rest[n] != '\r' || rest[n+1] != '\n' {
			return message{}, errMessage
		}
		if n == 0 {
			if len(rest) != 2 {
				return message{}, errMessage
			}
			return m, nil
		}
		if len(m.lengths) >= maxFragments {
			return message{}, errMessage
		}
		if len(m.lengths) == 0 {
			m.body = make([]byte, 0, min(len(rest), maxJSONBody))
		}
		m.body = append(m.body, rest[:n]...)
		m.lengths = append(m.lengths, n)
		wire = rest[n+2:]
	}
}

// Accept the private fixture's HTTP/1.1 subset. Reject folded headers,
// duplicate or conflicting framing and concatenated messages before
// interpreting any JSON. Header names are matched case-insensitively.
func readHTTP(wire []byte, response, chunked bool) (message, error) {
	if len(wire) > maxHTTPHeader+maxJSONBody+8*maxFragments+6 {
		return message{}, errMessage
	}
	head, body, ok := bytes.Cut(wire, []byte("\r\n\r\n"))
	if !ok || len(head)+4 > maxHTTPHeader {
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
		case "transfer-encoding":
			if !chunked || !strings.EqualFold(value, "chunked") {
				return message{}, errMessage
			}
		case "content-length":
			if len(body) > maxJSONBody || value != strconv.Itoa(len(body)) {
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
	if seen["content-length"] == seen["transfer-encoding"] || !response && (!seen["host"] || !seen["content-type"] || chunked != seen["transfer-encoding"]) {
		return message{}, errMessage
	}
	if seen["transfer-encoding"] {
		return readChunks(body)
	}
	return m, nil
}

func parseMessage(protocol string, wire []byte, response bool) (message, error) {
	var m message
	var err error
	switch streamProtocol(protocol) {
	case "http":
		m, err = readHTTP(wire, response, protocol == "chunked")
	case "ws":
		m, err = readFrames(wire, response, wsOpcode(protocol))
		if err == nil && !response && (len(m.lengths) > 1) != strings.HasSuffix(protocol, "-fragmented") {
			return message{}, errMessage
		}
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
	// A bytes.Buffer lets jsontext read the already validated body in place.
	// Splices always go to a separate slice, even when replacements shrink.
	dec := jsontext.NewDecoder(bytes.NewBuffer(body))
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
			var scratch [64]byte
			original, err := jsontext.AppendUnquote(scratch[:0], raw)
			if err != nil {
				return nil, false, errJSONBody
			}
			if string(original) != r.From {
				continue
			}
			if out == nil {
				out = make([]byte, 0, min(maxJSONBody, len(body)-len(raw)+len(r.To)+2))
			}
			end := int(dec.InputOffset())
			out = append(out, body[cursor:end-len(raw)]...)
			out, err = jsontext.AppendQuote(out, r.To)
			if err != nil || len(out) > maxJSONBody {
				return nil, false, errJSONBody
			}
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
	body, changed, err := rewriteBody(streamProtocol(protocol), m.body, rules)
	if err != nil {
		return nil, false, err
	}
	if !changed {
		return wire, false, nil
	}
	if m.opcode != 0 {
		return clientFrames(body, m.opcode, m.masks), true, nil
	}
	if protocol == "chunked" {
		head, _, _ := bytes.Cut(wire, []byte("\r\n\r\n"))
		// Three chunks of at most four hex digits and the terminator.
		out = make([]byte, len(head)+4, len(head)+4+len(body)+3*8+5)
		copy(out, wire)
		return appendChunks(out, body), true, nil
	}
	head := wire[:len(wire)-len(m.body)]
	out = make([]byte, 0, len(head)+len(body)+4)
	out = append(out, head[:m.lengthStart]...)
	out = strconv.AppendInt(out, int64(len(body)), 10)
	out = append(out, head[m.lengthEnd:]...)
	if len(out) > maxHTTPHeader {
		return nil, false, errMessage
	}
	return append(out, body...), true, nil
}
