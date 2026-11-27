// Package wsl connects to a worker inside a dedicated WSL2 distribution
// through `wsl.exe --exec aw-worker dial-stdio`.
package wsl

import (
	"agentws/internal/transport"

	"agentws/pkg/protocol"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
)

type cmdConn struct {
	cmd *exec.Cmd
	io.Reader
	io.WriteCloser
}

func (c *cmdConn) Close() error {
	c.WriteCloser.Close()
	if c.cmd.Process != nil {
		c.cmd.Process.Kill()
	}
	return c.cmd.Wait()
}

var distroName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Dialer starts `aw-worker dial-stdio` inside a dedicated WSL distribution.
type Dialer struct {
	Distro string
	User   string
	Worker string // path of aw-worker inside the distro
}

func (d Dialer) Describe() string { return "wsl:" + d.Distro }

func (d Dialer) Dial(ctx context.Context) (*protocol.Conn, error) {
	if !distroName.MatchString(d.Distro) || (d.User != "" && !distroName.MatchString(d.User)) {
		return nil, transport.Permanent(errors.New("invalid WSL distribution or user name"))
	}
	worker := d.Worker
	if worker == "" {
		worker = "aw-worker"
	}
	args := []string{"-d", d.Distro}
	if d.User != "" {
		args = append(args, "-u", d.User)
	}
	args = append(args, "--exec", worker, "dial-stdio")
	cmd := exec.Command("wsl.exe", args...)
	cmd.Env = minimalEnv()
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	cc := &cmdConn{cmd: cmd, Reader: out, WriteCloser: in}
	return protocol.NewConnSplit(cc, cc, cc), nil
}

func minimalEnv() []string {
	var env []string
	for _, k := range []string{"SystemRoot", "PATH", "TEMP", "TMP", "USERPROFILE", "LOCALAPPDATA"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// ---- SSH ------------------------------------------------------------------
