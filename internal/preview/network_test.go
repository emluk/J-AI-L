package preview

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func addrs(s ...string) []netip.Addr {
	var out []netip.Addr
	for _, x := range s {
		out = append(out, netip.MustParseAddr(x))
	}
	return out
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name  string
		si    SysInfo
		class string
		kind  string
	}{
		{"lo", SysInfo{Loopback: true, Addresses: addrs("127.0.0.1")}, "loopback", "loopback"},
		{"wlan0", SysInfo{Wireless: true, Physical: true, Addresses: addrs("192.168.1.20")}, "lan", "wifi"},
		{"enp3s0", SysInfo{Physical: true, Addresses: addrs("10.0.0.5")}, "lan", "ethernet"},
		{"wt0", SysInfo{DevType: "wireguard", Addresses: addrs("100.92.10.4")}, "vpn", "wireguard"}, // NetBird
		{"tailscale0", SysInfo{Tun: true, Addresses: addrs("100.64.12.34")}, "vpn", "tun"},          // Tailscale
		{"wg0", SysInfo{DevType: "wireguard", Addresses: addrs("10.8.0.2")}, "vpn", "wireguard"},    // wg-quick
		{"ztabcdef", SysInfo{Tun: true, Addresses: addrs("172.24.0.9")}, "vpn", "tun"},              // ZeroTier
		{"custom-mesh", SysInfo{Addresses: addrs("100.100.1.1")}, "vpn", "virtual"},                 // unknown overlay in CGNAT
		{"docker0", SysInfo{DevType: "bridge", Addresses: addrs("172.17.0.1")}, "container", "bridge"},
		{"veth12ab", SysInfo{Addresses: addrs()}, "container", "virtual"},
		{"eth0", SysInfo{Physical: true, Addresses: addrs("203.0.113.7")}, "public", "ethernet"},
	}
	for _, c := range cases {
		got := Classify(c.name, c.si)
		if got.Class != c.class || got.Kind != c.kind {
			t.Errorf("%s: got %s/%s want %s/%s", c.name, got.Class, got.Kind, c.class, c.kind)
		}
	}
}

func TestScopeAddresses(t *testing.T) {
	ifs := []Interface{
		Classify("lo", SysInfo{Loopback: true, Up: true, Addresses: addrs("127.0.0.1")}),
		Classify("wlan0", SysInfo{Wireless: true, Physical: true, Up: true, Addresses: addrs("192.168.1.20", "fd00::20")}),
		Classify("wt0", SysInfo{DevType: "wireguard", Up: true, Addresses: addrs("100.92.10.4")}),
		Classify("zt0", SysInfo{Tun: true, Up: false, Addresses: addrs("172.24.0.9")}), // down: skipped
		Classify("docker0", SysInfo{DevType: "bridge", Up: true, Addresses: addrs("172.17.0.1")}),
		Classify("eth1", SysInfo{Physical: true, Up: true, Addresses: addrs("203.0.113.7")}), // public
		Classify("eth2", SysInfo{Physical: true, Up: true, Addresses: addrs("10.0.0.5", "198.51.100.1")}),
	}
	got := func(scope string) string {
		var s []string
		for _, sa := range ScopeAddresses(ifs, scope) {
			s = append(s, sa.Addr.String())
		}
		return strings.Join(s, " ")
	}
	cases := map[string]string{
		"private": "192.168.1.20 fd00::20 100.92.10.4 10.0.0.5",
		"lan":     "192.168.1.20 fd00::20 10.0.0.5",
		"vpn":     "100.92.10.4",
		"local":   "",
		"bogus":   "",
	}
	for scope, want := range cases {
		if g := got(scope); g != want {
			t.Errorf("%s: got %q want %q", scope, g, want)
		}
	}
}

func TestSuggestPort(t *testing.T) {
	busy := map[int]bool{3000: true, 3001: true}
	free := func(p int) bool { return !busy[p] }
	if p := SuggestPort(3000, free); p != 3002 {
		t.Fatalf("got %d", p)
	}
	if p := SuggestPort(5173, free); p != 5173 {
		t.Fatalf("got %d", p)
	}
	if p := SuggestPort(80, free); p != 8000 {
		t.Fatalf("privileged port must be remapped, got %d", p)
	}
	if p := SuggestPort(4000, func(int) bool { return false }); p != 0 {
		t.Fatalf("got %d", p)
	}
}

func TestForwarder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "preview ok") }))
	defer srv.Close()
	target := strings.TrimPrefix(srv.URL, "http://")
	f, err := Listen(netip.MustParseAddr("127.0.0.1"), 0, func() (string, error) { return target, nil })
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get("http://" + f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "preview ok" {
		t.Fatalf("body %q", b)
	}
	addr := f.Addr().String()
	f.Close()
	if c, err := net.Dial("tcp", addr); err == nil {
		c.Close()
		t.Fatal("forwarder still listening after Close")
	}
	if !PortFree(netip.MustParseAddr("127.0.0.1"), f.Addr().(*net.TCPAddr).Port) {
		t.Fatal("port not released")
	}
}
