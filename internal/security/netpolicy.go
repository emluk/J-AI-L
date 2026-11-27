package security

import (
	"fmt"
	"net"
	"strings"
)

// NFTablesRules renders host firewall rules that filter all traffic created
// by the worker account. Rootless Docker's user-mode networking (slirp4netns
// or pasta) runs as the worker uid, so these rules apply to every container
// of that daemon and cannot be changed through the Docker socket.
func NFTablesRules(uid int, allowLAN, allowInternet bool, allow []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `#!/usr/sbin/nft -f
# Agent Workspace network policy for uid %d.
# Install as root, e.g. /etc/nftables.d/agentws.nft, and include it from /etc/nftables.conf.
table inet agentws
delete table inet agentws
table inet agentws {
	set private4 { type ipv4_addr; flags interval; elements = { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16, 100.64.0.0/10 } }
	set private6 { type ipv6_addr; flags interval; elements = { fc00::/7, fe80::/10 } }
	chain output {
		type filter hook output priority filter; policy accept;
		meta skuid != %d accept
		ct state established,related accept
		oif "lo" accept comment "loopback; rootlesskit isolates container loopback by default"
		udp dport 53 accept
		tcp dport 53 accept
`, uid, uid)
	for _, a := range allow {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		ip, _, err := net.ParseCIDR(a)
		if err != nil {
			ip = net.ParseIP(a)
		}
		if ip == nil {
			continue
		}
		fam := "ip"
		if ip.To4() == nil {
			fam = "ip6"
		}
		fmt.Fprintf(&b, "\t\t%s daddr %s accept\n", fam, a)
	}
	if !allowLAN {
		b.WriteString("\t\tip daddr @private4 counter reject comment \"LAN access disabled\"\n")
		b.WriteString("\t\tip6 daddr @private6 counter reject comment \"LAN access disabled\"\n")
	}
	if !allowInternet {
		b.WriteString("\t\tcounter reject comment \"internet access disabled\"\n")
	}
	b.WriteString("\t}\n}\n")
	return b.String()
}
