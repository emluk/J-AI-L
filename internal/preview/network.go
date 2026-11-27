// Package preview discovers development previews (published ports of
// workspace containers) and exposes them beyond loopback on request.
//
// Containers publish preview ports on 127.0.0.1 only. To reach a preview from
// another device (e.g. a phone) the worker runs TCP forwarders on the host's
// addresses within a scope the user chose: LAN, VPN, or both ("private").
// The VPN product does not matter (WireGuard-based meshes, ZeroTier, OpenVPN
// tun…): interfaces are classified from kernel information, and the scope is
// re-resolved continuously, so connecting or switching networks needs no
// change in the application.
package preview

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- interface classification ------------------------------------------------

type Interface struct {
	Name      string
	Class     string // loopback | lan | vpn | container | public
	Kind      string // ethernet | wifi | wireguard | tun | bridge | virtual | loopback
	Up        bool
	Addresses []netip.Addr
}

var (
	cgnat = netip.MustParsePrefix("100.64.0.0/10") // used by most mesh VPNs
	ula   = netip.MustParsePrefix("fc00::/7")
)

var containerPrefixes = []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "podman", "lxc", "lxd", "vnet", "tap"}
var vpnPrefixes = []string{"wt", "wg", "tailscale", "zt", "tun", "utun", "nb", "ts", "ipsec", "ppp"}

// SysInfo is the kernel information used for classification (abstracted for
// tests).
type SysInfo struct {
	Loopback  bool
	Up        bool
	DevType   string // DEVTYPE from uevent, e.g. "wireguard", "bridge", "wlan"
	Tun       bool   // tun_flags present
	Wireless  bool
	Physical  bool // has a backing device
	Addresses []netip.Addr
}

// Classify assigns a class and kind to an interface.
func Classify(name string, si SysInfo) Interface {
	it := Interface{Name: name, Up: si.Up, Addresses: si.Addresses}
	lname := strings.ToLower(name)
	switch {
	case si.Loopback:
		it.Class, it.Kind = "loopback", "loopback"
		return it
	case si.DevType == "wireguard":
		it.Kind = "wireguard"
	case si.Tun:
		it.Kind = "tun"
	case si.DevType == "bridge":
		it.Kind = "bridge"
	case si.Wireless || si.DevType == "wlan":
		it.Kind = "wifi"
	case si.Physical:
		it.Kind = "ethernet"
	default:
		it.Kind = "virtual"
	}
	if hasPrefix(lname, containerPrefixes) && it.Kind != "wireguard" && it.Kind != "tun" {
		it.Class = "container"
		return it
	}
	if it.Kind == "wireguard" || it.Kind == "tun" || hasPrefix(lname, vpnPrefixes) {
		it.Class = "vpn"
		return it
	}
	for _, a := range si.Addresses {
		if cgnat.Contains(a) {
			it.Class = "vpn"
			return it
		}
	}
	if it.Kind == "bridge" {
		it.Class = "container"
		return it
	}
	it.Class = "public"
	for _, a := range si.Addresses {
		if IsPrivate(a) {
			it.Class = "lan"
			break
		}
	}
	return it
}

func hasPrefix(s string, ps []string) bool {
	for _, p := range ps {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// IsPrivate reports RFC 1918, CGNAT and IPv6 unique-local addresses.
func IsPrivate(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsPrivate() || cgnat.Contains(a) || ula.Contains(a)
}

// Label is a human-readable, product-neutral description.
func (i Interface) Label() string {
	kind := map[string]string{"wireguard": "WireGuard", "tun": "VPN tunnel", "wifi": "Wi-Fi", "ethernet": "Ethernet",
		"loopback": "Loopback", "bridge": "Bridge", "virtual": "Virtual"}[i.Kind]
	return fmt.Sprintf("%s (%s)", kind, i.Name)
}

// Interfaces lists and classifies the host's network interfaces.
func Interfaces() ([]Interface, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]Interface, 0, len(ifs))
	for _, ni := range ifs {
		si := SysInfo{Loopback: ni.Flags&net.FlagLoopback != 0, Up: ni.Flags&net.FlagUp != 0}
		base := filepath.Join("/sys/class/net", ni.Name)
		if b, err := os.ReadFile(filepath.Join(base, "uevent")); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(l, "DEVTYPE="); ok {
					si.DevType = v
				}
			}
		}
		_, err := os.Stat(filepath.Join(base, "tun_flags"))
		si.Tun = err == nil
		_, err = os.Stat(filepath.Join(base, "wireless"))
		si.Wireless = err == nil
		_, err = os.Stat(filepath.Join(base, "device"))
		si.Physical = err == nil
		addrs, _ := ni.Addrs()
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && !p.Addr().IsLinkLocalUnicast() {
				si.Addresses = append(si.Addresses, p.Addr())
			}
		}
		out = append(out, Classify(ni.Name, si))
	}
	return out, nil
}

// ---- address policy -----------------------------------------------------------

// ErrNoNetwork means the scope currently has no usable address (e.g. the VPN
// is disconnected). Exposures wait in this state and resume automatically.
var ErrNoNetwork = errors.New("no LAN or VPN connection in this scope right now")

// ScopeAddresses returns the addresses a preview is exposed on for a scope
// ("private", "lan" or "vpn"): every private (RFC 1918, CGNAT, unique-local)
// address of an up interface of a matching class. Loopback, container bridges
// and public addresses are never included.
func ScopeAddresses(ifaces []Interface, scope string) []ScopedAddr {
	var out []ScopedAddr
	for _, it := range ifaces {
		if !it.Up || !inScope(scope, it.Class) {
			continue
		}
		for _, a := range it.Addresses {
			if IsPrivate(a) {
				out = append(out, ScopedAddr{Addr: a, Class: it.Class, Label: it.Label()})
			}
		}
	}
	return out
}

// ScopedAddr is one address within an exposure scope.
type ScopedAddr struct {
	Addr  netip.Addr
	Class string
	Label string
}

func inScope(scope, class string) bool {
	switch scope {
	case "private":
		return class == "lan" || class == "vpn"
	case "lan", "vpn":
		return class == scope
	}
	return false
}

// ---- ports --------------------------------------------------------------------

// PortFree reports whether a TCP port can be bound on addr.
func PortFree(addr netip.Addr, port int) bool {
	ln, err := net.Listen("tcp", net.JoinHostPort(addr.String(), strconv.Itoa(port)))
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

// SuggestPort returns want if free, otherwise the nearest free port above it
// (up to 200 tries), otherwise 0.
func SuggestPort(want int, free func(int) bool) int {
	if want < 1024 || want > 65535 {
		want = 8000
	}
	for p := want; p < want+200 && p <= 65535; p++ {
		if free(p) {
			return p
		}
	}
	return 0
}

// ---- forwarder ----------------------------------------------------------------

// Forwarder accepts connections on a listen address and proxies them to a
// target resolved at accept time (so a restarted container's new port is
// followed). It is plain TCP, so HTTP, WebSocket and hot reload all work.
type Forwarder struct {
	ln     net.Listener
	target func() (string, error)
	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
}

func Listen(addr netip.Addr, port int, target func() (string, error)) (*Forwarder, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(addr.String(), strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	f := &Forwarder{ln: ln, target: target, conns: map[net.Conn]struct{}{}}
	go f.serve()
	return f, nil
}

func (f *Forwarder) Addr() net.Addr { return f.ln.Addr() }

func (f *Forwarder) serve() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.handle(c)
	}
}

func (f *Forwarder) track(c net.Conn, add bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if add {
		if f.closed {
			return false
		}
		f.conns[c] = struct{}{}
	} else {
		delete(f.conns, c)
	}
	return true
}

func (f *Forwarder) handle(c net.Conn) {
	defer c.Close()
	if !f.track(c, true) {
		return
	}
	defer f.track(c, false)
	dst, err := f.target()
	if err != nil {
		return
	}
	u, err := net.DialTimeout("tcp", dst, 5*time.Second)
	if err != nil {
		return
	}
	defer u.Close()
	f.track(u, true)
	defer f.track(u, false)
	done := make(chan struct{}, 2)
	go func() { io.Copy(u, c); closeWrite(u); done <- struct{}{} }()
	go func() { io.Copy(c, u); closeWrite(c); done <- struct{}{} }()
	<-done
	<-done
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		cw.CloseWrite()
	}
}

// Close stops listening and drops active connections.
func (f *Forwarder) Close() error {
	f.mu.Lock()
	f.closed = true
	for c := range f.conns {
		c.Close()
	}
	f.mu.Unlock()
	return f.ln.Close()
}
