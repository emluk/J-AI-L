//go:build !linux

package worker

import (
	"errors"
	"net"
)

func peerUID(c *net.UnixConn) (int, error) {
	return -1, errors.New("peer credential checks are only implemented on Linux")
}
