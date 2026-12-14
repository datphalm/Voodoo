package android

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"voodoo/internal/graph"
)

const (
	DefaultAddress = "127.0.0.1:5037"
	maxDump        = 2 << 20
)

var (
	serialName  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	packageName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z_0-9]*(\.[a-zA-Z][a-zA-Z_0-9]*)+$`)
)

func New(address, serial, pkg string, input bool) (*Driver, error) {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || endpoint.Addr().String() != "127.0.0.1" || endpoint.Port() == 0 {
		return nil, errors.New("android: ADB must be 127.0.0.1:port")
	}
	if serial != "" || pkg != "" || input {
		if !serialName.MatchString(serial) || len(pkg) > 180 || !packageName.MatchString(pkg) {
			return nil, errors.New("android: supply an authorized --serial and --package")
		}
	}
	return &Driver{address: endpoint.String(), serial: serial, pkg: pkg, input: input}, nil
}

func readBlock(r io.Reader) ([]byte, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, err
	}
	n, err := strconv.ParseUint(string(prefix[:]), 16, 16)
	if err != nil {
		return nil, errors.New("android: malformed ADB length")
	}
	data := make([]byte, n)
	_, err = io.ReadFull(r, data)
	return data, err
}

func request(rw io.ReadWriter, service string) error {
	if _, err := fmt.Fprintf(rw, "%04x%s", len(service), service); err != nil {
		return err
	}
	var status [4]byte
	if _, err := io.ReadFull(rw, status[:]); err != nil {
		return err
	}
	switch string(status[:]) {
	case "OKAY":
		return nil
	case "FAIL":
		if _, err := readBlock(rw); err != nil {
			return err
		}
		return errors.New("android: ADB service rejected, check device authorization")
	default:
		return errors.New("android: malformed ADB status")
	}
}

// Host replies use a second length prefix. A selected transport switches
// the same socket to an unframed byte stream until EOF.
func (d *Driver) exchange(ctx context.Context, service string) ([]byte, error) {
	if d.serial == "" && service != "host:devices" {
		return nil, graph.ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", d.address)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("android: cannot reach local ADB server. Run adb start-server or check --adb: %w", err)
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if service == "host:devices" {
		if err := request(c, service); err != nil {
			return nil, err
		}
		return readBlock(c)
	}
	if err := request(c, "host:transport:"+d.serial); err != nil {
		return nil, err
	}
	if err := request(c, service); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(c, maxDump+1))
	if len(data) > maxDump {
		return nil, errors.New("android: oversized ADB response")
	}
	return data, err
}

func (d *Driver) devices(ctx context.Context) ([]graph.Node, error) {
	data, err := d.exchange(ctx, "host:devices")
	if err != nil {
		return nil, err
	}
	nodes := []graph.Node{}
	seen := make(map[string]bool)
	for line := range strings.Lines(string(data)) {
		serial, state, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || !serialName.MatchString(serial) || seen[serial] || len(state) > 64 || len(seen) >= 256 {
			return nil, errors.New("android: invalid device list")
		}
		seen[serial] = true
		if d.serial != "" && d.serial != serial {
			continue
		}
		if d.serial != "" && state != "device" {
			return nil, errors.New("android: selected device is not ready")
		}
		n := node("device/"+graph.NodeID(serial), "", "device", serial)
		n.Attributes = graph.AttributeMap{"state": quoted(state)}
		nodes = append(nodes, n)
	}
	if d.serial != "" && len(nodes) == 0 {
		return nil, errors.New("android: selected device not found. Check --serial against adb devices")
	}
	return nodes, nil
}

// Only advertise abstract WebView sockets belonging to the selected package.
// Access to /proc/net/unix is optional on recent Android builds.
func (d *Driver) webviews(ctx context.Context, parent graph.NodeID) []graph.Node {
	pids, err := d.exchange(ctx, "shell:pidof "+d.pkg)
	if err != nil || len(pids) > 512 {
		return nil
	}
	wanted := make(map[string]bool)
	for _, pid := range strings.Fields(string(pids)) {
		if n, err := strconv.ParseUint(pid, 10, 31); err == nil && n > 0 {
			wanted["@webview_devtools_remote_"+pid] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	data, err := d.exchange(ctx, "shell:cat /proc/net/unix")
	if err != nil {
		return nil
	}
	var views []graph.Node
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		if len(line) > 4096 || !bytes.Contains(line, []byte("@webview_devtools_remote_")) {
			continue
		}
		fields := bytes.Fields(line)
		if len(fields) != 8 || !wanted[string(fields[7])] {
			continue
		}
		name := string(fields[7][1:])
		delete(wanted, string(fields[7]))
		n := node(graph.NodeID(name), parent, "webview", name)
		n.Attributes = graph.AttributeMap{"socket": quoted("localabstract:" + name)}
		views = append(views, n)
	}
	return views
}
