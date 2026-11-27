// Package unix connects to a local worker over its Unix socket.
package unix

import (
	"agentws/pkg/protocol"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
)

// ---- local Unix socket ----------------------------------------------------

type Dialer struct{ Path string }

func (d Dialer) Describe() string { return "unix:" + d.Path }

func (d Dialer) Dial(ctx context.Context) (*protocol.Conn, error) {
	var nd net.Dialer
	c, err := nd.DialContext(ctx, "unix", d.Path)
	if err != nil {
		hint := ""
		if errors.Is(err, os.ErrPermission) {
			hint = " (is your user in the worker's socket group?)"
		} else if errors.Is(err, os.ErrNotExist) {
			hint = " (is the worker service running?)"
		}
		return nil, fmt.Errorf("%w%s", err, hint)
	}
	return protocol.NewConn(c), nil
}

// ---- command transport (WSL) ------------------------------------------------
