package macvm

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	gossh "golang.org/x/crypto/ssh"
)

func TestParseSSHConfig(t *testing.T) {
	out := `Host lima-agent-workspace
  IdentityFile "/Users/me/.lima/_config/user"
  User me
  Hostname 127.0.0.1
  Port 60022
  ForwardAgent no
`
	p, err := ParseSSHConfig(out)
	if err != nil || p.Port != 60022 || p.User != "me" || p.IdentityFile != "/Users/me/.lima/_config/user" {
		t.Fatal(p, err)
	}
	if _, err := ParseSSHConfig("Hostname 10.0.0.5\nPort 22\nUser x\nIdentityFile /k\n"); err == nil {
		t.Fatal("non-loopback endpoint must be rejected")
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	key, _ := gossh.NewPublicKey(pub)
	if PinnedHostKey("")("", nil, key) == nil {
		t.Fatal("empty fingerprint must never verify")
	}
	if PinnedHostKey(gossh.FingerprintSHA256(key))("", nil, key) != nil {
		t.Fatal("pinned key must verify")
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	okey, _ := gossh.NewPublicKey(other)
	if PinnedHostKey(gossh.FingerprintSHA256(key))("", nil, okey) == nil {
		t.Fatal("different key must be rejected")
	}
}
