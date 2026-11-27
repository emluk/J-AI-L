package controller

import (
	"agentws/internal/logs"
	"context"
	"errors"
	"fmt"
	"net"
)

// portForwarder is implemented by transports that can forward a worker port
// to desktop loopback (SSH workers and the macOS VM).
type portForwarder interface {
	Forward(ctx context.Context, port int) (net.Listener, error)
}

func (a *App) forwarder(envID string) portForwarder {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ec := a.envs[envID]; ec != nil {
		if f, ok := ec.dialer.(portForwarder); ok {
			return f
		}
	}
	return nil
}

type Forward struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	RemotePort  int    `json:"remotePort"`
	LocalAddr   string `json:"localAddr"`
	ln          net.Listener
}

// ForwardPort exposes a development port of a remote worker on the desktop's
// loopback interface after explicit confirmation.
func (a *App) ForwardPort(workspaceID string, remotePort int) (*Forward, error) {
	w, err := a.workspace(workspaceID)
	if err != nil {
		return nil, err
	}
	fw := a.forwarder(w.EnvironmentID)
	if fw == nil {
		return nil, errors.New("port forwarding is only needed for SSH and VM workers; local ports are published on 127.0.0.1")
	}
	// Reuse an existing forward of the same port.
	a.mu.Lock()
	for _, f := range a.forwards {
		if f.WorkspaceID == workspaceID && f.RemotePort == remotePort {
			a.mu.Unlock()
			return f, nil
		}
	}
	a.mu.Unlock()
	if !a.ui.Confirm("Forward port", fmt.Sprintf("Forward port %d of the remote worker to 127.0.0.1 on this computer?", remotePort)) {
		return nil, errCancelled
	}
	ln, err := fw.Forward(a.ctx, remotePort)
	if err != nil {
		return nil, err
	}
	f := &Forward{ID: newID("fwd-", 4), WorkspaceID: workspaceID, RemotePort: remotePort, LocalAddr: ln.Addr().String(), ln: ln}
	a.mu.Lock()
	a.forwards[f.ID] = f
	a.mu.Unlock()
	a.logs.Get(logs.Connection).Info("port forward", "workspace", workspaceID, "remote", remotePort, "local", f.LocalAddr)
	return f, nil
}

func (a *App) ListForwards() []Forward {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []Forward{}
	for _, f := range a.forwards {
		out = append(out, *f)
	}
	return out
}

func (a *App) StopForward(id string) error {
	a.mu.Lock()
	f, ok := a.forwards[id]
	delete(a.forwards, id)
	a.mu.Unlock()
	if ok {
		f.ln.Close()
	}
	return nil
}
