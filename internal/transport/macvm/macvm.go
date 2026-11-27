// Package macvm connects to a worker inside the dedicated Lima Linux VM on
// macOS. It reuses the SSH transport with the VM's loopback SSH endpoint and
// key, and verifies the VM host key fingerprint recorded during provisioning
// (no trust-on-first-use, no agent forwarding, no host mounts).
package macvm

import (
	"bufio"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	gossh "golang.org/x/crypto/ssh"

	"agentws/internal/transport"
	"agentws/internal/transport/ssh"
	"agentws/pkg/protocol"
)

var instanceName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

type Config struct {
	Instance      string `json:"instance"`      // Lima instance, e.g. "agent-workspace"
	Limactl       string `json:"limactl"`       // trusted path to limactl (installed by the provisioner)
	HostKeySHA256 string `json:"hostKeySha256"` // pinned guest host key fingerprint
	WorkerPath    string `json:"workerPath"`    // aw-worker inside the guest
}

// SSHParams are the connection details from `limactl show-ssh`.
type SSHParams struct {
	Host, User, IdentityFile string
	Port                     int
}

// ParseSSHConfig parses `limactl show-ssh --format=config` output.
func ParseSSHConfig(out string) (SSHParams, error) {
	var p SSHParams
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		v := strings.Trim(strings.Join(f[1:], " "), `"`)
		switch strings.ToLower(f[0]) {
		case "hostname":
			p.Host = v
		case "port":
			p.Port, _ = strconv.Atoi(v)
		case "user":
			p.User = v
		case "identityfile":
			if p.IdentityFile == "" {
				p.IdentityFile = v
			}
		}
	}
	if ip := net.ParseIP(p.Host); ip == nil || !ip.IsLoopback() {
		return p, errors.New("the Lima SSH endpoint must be on loopback")
	}
	if p.Port <= 0 || p.User == "" || p.IdentityFile == "" {
		return p, errors.New("incomplete Lima SSH configuration")
	}
	return p, nil
}

// PinnedHostKey verifies the guest host key against a recorded fingerprint.
func PinnedHostKey(fingerprint string) gossh.HostKeyCallback {
	return func(_ string, _ net.Addr, key gossh.PublicKey) error {
		if fingerprint == "" || subtle.ConstantTimeCompare([]byte(gossh.FingerprintSHA256(key)), []byte(fingerprint)) != 1 {
			return &transport.PermanentError{Err: fmt.Errorf("VM host key %s does not match the provisioned key; run Setup → Repair", gossh.FingerprintSHA256(key))}
		}
		return nil
	}
}

type Dialer struct {
	Cfg Config
	ssh *ssh.Dialer
}

func (d *Dialer) Describe() string { return "macvm:" + d.Cfg.Instance }

func (d *Dialer) dialer(ctx context.Context) (*ssh.Dialer, error) {
	if d.ssh != nil {
		return d.ssh, nil
	}
	if !instanceName.MatchString(d.Cfg.Instance) || !strings.HasPrefix(d.Cfg.Limactl, "/") {
		return nil, &transport.PermanentError{Err: errors.New("invalid VM configuration")}
	}
	out, err := exec.CommandContext(ctx, d.Cfg.Limactl, "show-ssh", "--format=config", d.Cfg.Instance).Output()
	if err != nil {
		return nil, fmt.Errorf("VM %s is not running or limactl failed: %w", d.Cfg.Instance, err)
	}
	p, err := ParseSSHConfig(string(out))
	if err != nil {
		return nil, &transport.PermanentError{Err: err}
	}
	d.ssh = &ssh.Dialer{
		Cfg:     ssh.Config{Host: p.Host, Port: p.Port, User: p.User, Auth: "key", KeyPath: p.IdentityFile, WorkerPath: d.Cfg.WorkerPath},
		HostKey: PinnedHostKey(d.Cfg.HostKeySHA256),
	}
	return d.ssh, nil
}

func (d *Dialer) Dial(ctx context.Context) (*protocol.Conn, error) {
	sd, err := d.dialer(ctx)
	if err != nil {
		return nil, err
	}
	return sd.Dial(ctx)
}

// Forward exposes an approved guest port on desktop loopback.
func (d *Dialer) Forward(ctx context.Context, port int) (net.Listener, error) {
	sd, err := d.dialer(ctx)
	if err != nil {
		return nil, err
	}
	return sd.Forward(ctx, port)
}
