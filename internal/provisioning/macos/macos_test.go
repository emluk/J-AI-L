package macos

import (
	"strings"
	"testing"
)

func TestLimaConfigIsolation(t *testing.T) {
	c := LimaConfig("arm64", "https://example.invalid/debian.qcow2", strings.Repeat("a", 64), 4, 8, 64)
	for _, want := range []string{"vmType: vz", "mounts: []", "forwardAgent: false", "loadDotSSHPubKeys: false", "ignore: true", "guestPortRange: [1, 65535]", "digest: \"sha256:"} {
		if !strings.Contains(c, want) {
			t.Errorf("missing %q", want)
		}
	}
	if !strings.Contains(LimaConfig("amd64", "u", "x", 2, 4, 32), "vmType: qemu") {
		t.Error("Intel Macs use QEMU")
	}
}
