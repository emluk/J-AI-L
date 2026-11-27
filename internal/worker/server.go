package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"

	"agentws/pkg/protocol"
)

type clientConn struct {
	c   *protocol.Conn
	ctx context.Context
}

// ListenAndServe serves the Unix socket until ctx is cancelled. Connections
// are authorized by peer UID (SO_PEERCRED) in addition to socket permissions.
func (w *Worker) ListenAndServe(ctx context.Context) error {
	os.Remove(w.cfg.Socket)
	if err := os.MkdirAll(filepath.Dir(w.cfg.Socket), 0o750); err != nil {
		return err
	}
	ln, err := net.Listen("unix", w.cfg.Socket)
	if err != nil {
		return err
	}
	defer ln.Close()
	mode := os.FileMode(0o600)
	if w.cfg.SocketMode != 0 {
		mode = w.cfg.SocketMode
	}
	if w.cfg.SocketGroup != "" {
		g, err := user.LookupGroup(w.cfg.SocketGroup)
		if err != nil {
			return fmt.Errorf("socket group: %w", err)
		}
		gid, _ := strconv.Atoi(g.Gid)
		if err := os.Chown(w.cfg.Socket, -1, gid); err != nil {
			return fmt.Errorf("chown socket: %w", err)
		}
		mode = 0o660
	}
	if err := os.Chmod(w.cfg.Socket, mode); err != nil {
		return err
	}
	w.log.Info("worker listening", "socket", w.cfg.Socket, "version", Version)
	w.Run(ctx)
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				w.Shutdown()
				return nil
			}
			w.log.Warn("accept failed", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		uid, err := peerUID(c.(*net.UnixConn))
		if err != nil || !w.uidAllowed(uid) {
			w.log.Warn("rejected connection from unauthorized peer", "uid", uid, "err", err)
			c.Close()
			continue
		}
		go w.ServeConn(ctx, protocol.NewConn(c))
	}
}

func (w *Worker) uidAllowed(uid int) bool {
	if uid == os.Getuid() {
		return true
	}
	for _, u := range w.cfg.AllowedUIDs {
		if u == uid {
			return true
		}
	}
	return false
}

// ServeConn handles one controller connection (socket or stdio).
func (w *Worker) ServeConn(parent context.Context, c *protocol.Conn) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cc := &clientConn{c: c, ctx: ctx}
	w.mu.Lock()
	w.conns[cc] = struct{}{}
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.conns, cc)
		w.mu.Unlock()
		c.Close()
	}()
	for {
		f, err := c.Read()
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				w.log.Warn("connection read failed", "err", err)
			}
			return
		}
		if f.T == protocol.FrameRequest {
			go w.dispatch(cc, f)
		}
	}
}

func (w *Worker) dispatch(cc *clientConn, f *protocol.Frame) {
	res := &protocol.Frame{T: protocol.FrameResponse, V: protocol.Version, ID: f.ID}
	start := time.Now()
	out, err := w.router.Call(cc.ctx, f.Method, f.Params)
	if err != nil {
		res.Error = protocol.AsRPCError(err)
		w.log.Info("rpc failed", "method", f.Method, "code", res.Error.Code, "err", res.Error.Message, "ms", time.Since(start).Milliseconds())
	} else {
		if out == nil {
			out = struct{}{}
		}
		if res.Result, err = marshal(out); err != nil {
			res.Error = protocol.AsRPCError(err)
		}
	}
	if err := cc.c.Write(res); err != nil {
		w.log.Warn("write response failed", "err", err)
	}
}

func (w *Worker) broadcast(f *protocol.Frame) {
	w.mu.Lock()
	conns := make([]*clientConn, 0, len(w.conns))
	for c := range w.conns {
		conns = append(conns, c)
	}
	w.mu.Unlock()
	for _, c := range conns {
		c.c.Write(f)
	}
}
