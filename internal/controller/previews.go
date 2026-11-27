package controller

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"time"

	"agentws/internal/logs"
	"agentws/internal/storage"
	"agentws/pkg/protocol"
)

func (a *App) ListPreviews(workspaceID string) ([]protocol.Preview, error) {
	var r []protocol.Preview
	err := a.workspaceCall(workspaceID, time.Minute, protocol.MPreviewList, protocol.WorkspaceRef{WorkspaceID: workspaceID}, &r)
	return r, err
}

func (a *App) ListNetworkInterfaces(workspaceID string) ([]protocol.NetInterface, error) {
	var r []protocol.NetInterface
	err := a.workspaceCall(workspaceID, time.Minute, protocol.MPreviewInterfaces, nil, &r)
	return r, err
}

// CheckPreviewPort reports whether a port is free on every address of a scope.
func (a *App) CheckPreviewPort(workspaceID, mode string, port int) (*protocol.PortCheck, error) {
	var r protocol.PortCheck
	err := a.workspaceCall(workspaceID, time.Minute, protocol.MPreviewCheckPort, protocol.PortCheckParams{Mode: mode, Port: port}, &r)
	return &r, err
}

func (a *App) DiagnosePreview(workspaceID, previewID string) ([]protocol.CheckResult, error) {
	var r []protocol.CheckResult
	err := a.workspaceCall(workspaceID, time.Minute, protocol.MPreviewDiagnose, protocol.PreviewRef{WorkspaceID: workspaceID, PreviewID: previewID}, &r)
	return r, err
}

type ExposeRequest struct {
	Mode string `json:"mode"` // local | private | lan | vpn
	Port int    `json:"port"`
}

var scopeText = map[string]string{
	"private": "your local network and your VPN",
	"lan":     "your local network",
	"vpn":     "your VPN",
}

// ExposePreview changes a preview's exposure after native confirmation and
// records the approval; the worker is reconciled against these records.
func (a *App) ExposePreview(workspaceID, previewID string, r ExposeRequest) (*protocol.Preview, error) {
	if !protocol.ValidID(previewID) {
		return nil, errors.New("invalid preview id")
	}
	if r.Mode != "local" && !protocol.ExposureScopes[r.Mode] {
		return nil, errors.New("invalid exposure mode")
	}
	pvs, err := a.ListPreviews(workspaceID)
	if err != nil {
		return nil, err
	}
	var pv *protocol.Preview
	for i := range pvs {
		if pvs[i].ID == previewID {
			pv = &pvs[i]
		}
	}
	if pv == nil {
		return nil, errors.New("preview not found")
	}
	p := protocol.ExposeParams{WorkspaceID: workspaceID, PreviewID: previewID, Mode: r.Mode, Port: r.Port, AllowSensitive: pv.Sensitive}
	if r.Mode != "local" {
		msg := fmt.Sprintf("Share %s (port %d) on %s?\n\nThe preview has no authentication: anyone who can reach this computer there can use it. "+
			"It follows your connections automatically — joining another network or connecting a VPN makes it reachable there too, until you set it back to local.", pv.Service, pv.InternalPort, scopeText[r.Mode])
		if r.Mode != "lan" {
			msg += "\nOn the VPN, who can reach it is decided by your VPN's access policy, not only your phone."
		}
		if r.Mode != "vpn" {
			msg += "\nOn a local network, everyone on it can reach it."
		}
		if pv.Sensitive {
			msg += "\n\n⚠ This looks like a database or admin service. Only continue with synthetic data and development credentials."
		}
		if !a.ui.Confirm("Share preview", msg) {
			return nil, errCancelled
		}
	}
	var out protocol.Preview
	if err := a.workspaceCall(workspaceID, time.Minute, protocol.MPreviewExpose, p, &out); err != nil {
		return nil, err
	}
	if r.Mode == "local" {
		a.db.DeleteExposure(workspaceID, previewID)
	} else {
		port := p.Port
		if out.Exposure != nil {
			port = out.Exposure.Port // the worker fills in the default (the host port)
		}
		a.db.PutExposure(&storage.PreviewExposure{WorkspaceID: workspaceID, PreviewID: previewID, Service: pv.Service, Mode: r.Mode,
			Port: port, AllowSensitive: pv.Sensitive})
	}
	a.logs.Get(logs.Connection).Info("preview exposure changed", "workspace", workspaceID, "preview", previewID, "mode", r.Mode)
	return &out, nil
}

// reconcilePreviews enforces the approved exposures on a (re)connected
// worker: exposures the user did not approve are withdrawn, approved ones
// missing on the worker (e.g. after a worker reset) are restored.
func (a *App) reconcilePreviews(envID string) {
	wss, err := a.db.Workspaces()
	if err != nil {
		return
	}
	log := a.logs.Get(logs.Connection)
	for _, w := range wss {
		if w.EnvironmentID != envID || w.Archived {
			continue
		}
		approved, _ := a.db.Exposures(w.ID)
		byID := map[string]storage.PreviewExposure{}
		for _, e := range approved {
			byID[e.PreviewID] = e
		}
		pvs, err := a.ListPreviews(w.ID)
		if err != nil {
			continue
		}
		for _, pv := range pvs {
			e, ok := byID[pv.ID]
			switch {
			case pv.Exposure != nil && !ok:
				log.Warn("withdrawing unapproved preview exposure", "workspace", w.ID, "preview", pv.ID)
				a.workspaceCall(w.ID, time.Minute, protocol.MPreviewExpose, protocol.ExposeParams{WorkspaceID: w.ID, PreviewID: pv.ID, Mode: "local"}, nil)
			case ok && (pv.Exposure == nil || pv.Exposure.Mode != e.Mode || pv.Exposure.Port != e.Port):
				a.workspaceCall(w.ID, time.Minute, protocol.MPreviewExpose, protocol.ExposeParams{WorkspaceID: w.ID, PreviewID: pv.ID, Mode: e.Mode,
					Port: e.Port, AllowSensitive: e.AllowSensitive}, nil)
			}
		}
	}
}

// previewURL builds a browser URL for a preview address. Only http and
// loopback or private addresses are accepted.
func previewURL(host string, port int) (string, error) {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "", errors.New("invalid preview address")
	}
	if !addr.IsLoopback() && !addr.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(addr) {
		return "", errors.New("previews are only opened on loopback or private addresses")
	}
	if port < 1 || port > 65535 {
		return "", errors.New("invalid port")
	}
	u := url.URL{Scheme: "http", Host: net.JoinHostPort(addr.String(), strconv.Itoa(port)), Path: "/"}
	return u.String(), nil
}

// OpenPreview opens a preview in the external browser. Local workers are
// opened on loopback; remote and VM workers through an approved SSH forward.
func (a *App) OpenPreview(workspaceID, previewID string) (string, error) {
	pvs, err := a.ListPreviews(workspaceID)
	if err != nil {
		return "", err
	}
	for _, pv := range pvs {
		if pv.ID != previewID {
			continue
		}
		w, _ := a.workspace(workspaceID)
		host, port := "127.0.0.1", pv.HostPort
		if a.forwarder(w.EnvironmentID) != nil {
			f, err := a.ForwardPort(workspaceID, pv.HostPort)
			if err != nil {
				return "", err
			}
			h, p, _ := net.SplitHostPort(f.LocalAddr)
			host = h
			port, _ = strconv.Atoi(p)
		}
		u, err := previewURL(host, port)
		if err != nil {
			return "", err
		}
		a.ui.OpenURL(u)
		return u, nil
	}
	return "", errors.New("preview not found")
}
