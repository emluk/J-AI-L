// Package ssh connects to a remote worker over SSH with pinned host keys and
// without agent forwarding.
package ssh

import (
	"agentws/internal/transport"

	"agentws/pkg/protocol"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

type Config struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	Auth       string `json:"auth"` // agent | key | password
	KeyPath    string `json:"keyPath,omitempty"`
	WorkerPath string `json:"workerPath,omitempty"`
}

// HostKeyError is returned when the server's key is not yet trusted.
type HostKeyError struct {
	Host        string
	Fingerprint string
	Key         ssh.PublicKey
	Mismatch    bool
}

func (e *HostKeyError) Error() string {
	if e.Mismatch {
		return fmt.Sprintf("HOST KEY MISMATCH for %s (%s): the server identity changed; refusing to connect", e.Host, e.Fingerprint)
	}
	return fmt.Sprintf("unknown host key for %s: %s", e.Host, e.Fingerprint)
}

type Dialer struct {
	Cfg        Config
	KnownHosts string // app-managed known_hosts file
	// Secret returns the password or key passphrase from secure storage.
	Secret func() (string, error)
	// HostKey, when set, replaces known_hosts verification (used for
	// provisioned VMs whose key was recorded at installation time).
	HostKey ssh.HostKeyCallback

	mu     sync.Mutex
	client *ssh.Client
}

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9.\-:\[\]]{1,253}$`)
var userPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func (c Config) Validate() error {
	if !hostPattern.MatchString(c.Host) {
		return errors.New("invalid host name")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("invalid port")
	}
	if !userPattern.MatchString(c.User) {
		return errors.New("invalid user name")
	}
	switch c.Auth {
	case "agent", "password":
	case "key":
		if c.KeyPath == "" {
			return errors.New("key path required")
		}
	default:
		return errors.New("auth must be agent, key or password")
	}
	if c.WorkerPath != "" && !regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`).MatchString(c.WorkerPath) {
		return errors.New("invalid worker path")
	}
	return nil
}

func (d *Dialer) Describe() string {
	return fmt.Sprintf("ssh:%s@%s:%d", d.Cfg.User, d.Cfg.Host, d.Cfg.Port)
}

func (d *Dialer) addr() string { return net.JoinHostPort(d.Cfg.Host, strconv.Itoa(d.Cfg.Port)) }

func (d *Dialer) verifier() ssh.HostKeyCallback {
	if d.HostKey != nil {
		return d.HostKey
	}
	return d.hostKeyCallback()
}

func (d *Dialer) hostKeyCallback() ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if _, err := os.Stat(d.KnownHosts); os.IsNotExist(err) {
			return &HostKeyError{Host: hostname, Fingerprint: ssh.FingerprintSHA256(key), Key: key}
		}
		cb, err := knownhosts.New(d.KnownHosts)
		if err != nil {
			return err
		}
		err = cb(hostname, remote, key)
		var ke *knownhosts.KeyError
		if errors.As(err, &ke) {
			return &HostKeyError{Host: hostname, Fingerprint: ssh.FingerprintSHA256(key), Key: key, Mismatch: len(ke.Want) > 0}
		}
		return err
	}
}

// TrustHostKey pins a host key after the user verified its fingerprint.
func TrustHostKey(knownHostsFile, host string, port int, key ssh.PublicKey, expectFingerprint string) error {
	if subtle.ConstantTimeCompare([]byte(ssh.FingerprintSHA256(key)), []byte(expectFingerprint)) != 1 {
		return errors.New("fingerprint mismatch")
	}
	if err := os.MkdirAll(filepath.Dir(knownHostsFile), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(knownHostsFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	addr := knownhosts.Normalize(net.JoinHostPort(host, strconv.Itoa(port)))
	_, err = fmt.Fprintln(f, knownhosts.Line([]string{addr}, key))
	return err
}

func (d *Dialer) authMethods() ([]ssh.AuthMethod, error) {
	switch d.Cfg.Auth {
	case "agent":
		// The desktop's own agent authenticates the desktop to the server.
		// Agent *forwarding* to the remote host is never requested.
		sock := os.Getenv("SSH_AUTH_SOCK")
		if sock == "" {
			return nil, transport.Permanent(errors.New("SSH_AUTH_SOCK is not set; choose key or password authentication"))
		}
		ac, err := net.Dial("unix", sock)
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeysCallback(agent.NewClient(ac).Signers)}, nil
	case "key":
		pem, err := os.ReadFile(d.Cfg.KeyPath)
		if err != nil {
			return nil, transport.Permanent(err)
		}
		signer, err := ssh.ParsePrivateKey(pem)
		var pp *ssh.PassphraseMissingError
		if errors.As(err, &pp) && d.Secret != nil {
			pass, serr := d.Secret()
			if serr != nil {
				return nil, transport.Permanent(fmt.Errorf("key passphrase unavailable: %w", serr))
			}
			signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(pass))
		}
		if err != nil {
			return nil, transport.Permanent(err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	case "password":
		return []ssh.AuthMethod{ssh.PasswordCallback(func() (string, error) {
			if d.Secret == nil {
				return "", errors.New("no password stored")
			}
			return d.Secret()
		})}, nil
	}
	return nil, transport.Permanent(errors.New("unsupported auth method"))
}

func (d *Dialer) sshClient(ctx context.Context) (*ssh.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client != nil {
		if _, _, err := d.client.SendRequest("keepalive@agentws", true, nil); err == nil {
			return d.client, nil
		}
		d.client.Close()
		d.client = nil
	}
	if err := d.Cfg.Validate(); err != nil {
		return nil, transport.Permanent(err)
	}
	auth, err := d.authMethods()
	if err != nil {
		return nil, err
	}
	cfg := &ssh.ClientConfig{User: d.Cfg.User, Auth: auth, HostKeyCallback: d.verifier(), Timeout: 20 * time.Second}
	var nd net.Dialer
	raw, err := nd.DialContext(ctx, "tcp", d.addr())
	if err != nil {
		return nil, err
	}
	sc, chans, reqs, err := ssh.NewClientConn(raw, d.addr(), cfg)
	if err != nil {
		raw.Close()
		var hk *HostKeyError
		if errors.As(err, &hk) {
			return nil, transport.Permanent(hk)
		}
		return nil, err
	}
	d.client = ssh.NewClient(sc, chans, reqs)
	return d.client, nil
}

type sshConn struct {
	sess *ssh.Session
	io.Reader
	io.WriteCloser
}

func (c *sshConn) Close() error {
	c.WriteCloser.Close()
	return c.sess.Close()
}

func (d *Dialer) Dial(ctx context.Context) (*protocol.Conn, error) {
	client, err := d.sshClient(ctx)
	if err != nil {
		return nil, err
	}
	sess, err := client.NewSession()
	if err != nil {
		d.mu.Lock()
		client.Close()
		d.client = nil
		d.mu.Unlock()
		return nil, err
	}
	in, err := sess.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := sess.StdoutPipe()
	if err != nil {
		return nil, err
	}
	worker := d.Cfg.WorkerPath
	if worker == "" {
		worker = "aw-worker"
	}
	// No PTY, no agent forwarding, no X11, no environment passthrough.
	if err := sess.Start(worker + " dial-stdio"); err != nil {
		sess.Close()
		return nil, err
	}
	c := &sshConn{sess: sess, Reader: out, WriteCloser: in}
	return protocol.NewConnSplit(c, c, c), nil
}

// Forward exposes an approved remote port on 127.0.0.1 of the desktop.
func (d *Dialer) Forward(ctx context.Context, remotePort int) (net.Listener, error) {
	if remotePort < 1 || remotePort > 65535 {
		return nil, errors.New("invalid port")
	}
	client, err := d.sshClient(ctx)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			lc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer lc.Close()
				rc, err := client.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(remotePort)))
				if err != nil {
					return
				}
				defer rc.Close()
				go io.Copy(rc, lc)
				io.Copy(lc, rc)
			}()
		}
	}()
	return ln, nil
}

func (d *Dialer) CloseClient() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client != nil {
		d.client.Close()
		d.client = nil
	}
}
