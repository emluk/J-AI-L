package controller

import (
	"agentws/internal/logs"
	"agentws/internal/storage"
	"agentws/pkg/protocol"
	"encoding/json"
	"strings"
)

type UIEvent struct {
	EnvironmentID string `json:"environmentId"`
	protocol.Event
}

func (a *App) handleEvent(envID string, ev *protocol.Event) {
	// Workers may only report on workspaces assigned to them, and on sessions
	// of those workspaces.
	if ev.WorkspaceID != "" {
		ws, err := a.db.Workspace(ev.WorkspaceID)
		if err != nil || ws.EnvironmentID != envID {
			a.db.SetLastSeq(envID, ev.Seq)
			return
		}
		if ev.SessionID != "" {
			s, err := a.db.Session(ev.SessionID)
			if err != nil || s.WorkspaceID != ev.WorkspaceID {
				a.db.SetLastSeq(envID, ev.Seq)
				return
			}
		}
	}
	if _, err := a.db.InsertEvent(envID, ev); err != nil {
		a.log.Error("storing event failed", "err", err)
	}
	a.applyEvent(ev)
	a.usageEvent(envID, ev)
	if ev.Type == protocol.ContainerStarted || ev.Type == protocol.ContainerStopped || ev.Type == protocol.ContainerFailed {
		a.logs.Get(logs.Containers).Info(string(ev.Type), "workspace", ev.WorkspaceID, "payload", string(ev.Payload))
	}
	if ev.SessionID != "" && (ev.Type == protocol.SessionFailed || ev.Type == protocol.Error) {
		a.logs.Get(logs.Agent).Warn(string(ev.Type), "session", ev.SessionID, "payload", string(ev.Payload))
	}
	a.ui.Emit("agent:event", UIEvent{EnvironmentID: envID, Event: *ev})
}

func (a *App) applyEvent(ev *protocol.Event) {
	sid := ev.SessionID
	switch ev.Type {
	case protocol.SessionStarted, protocol.SessionResumed:
		var p protocol.SessionInfo
		json.Unmarshal(ev.Payload, &p)
		if protocol.ValidID(p.ProviderSessionID) {
			a.db.UpdateSessionProvider(sid, p.ProviderSessionID, p.Model)
		}
		a.db.UpdateSessionStatus(sid, "idle")
	case protocol.UserMessage:
		var p protocol.UserMsg
		json.Unmarshal(ev.Payload, &p)
		a.db.InsertMessage(ev.ID, sid, "user", p.Text)
		a.db.UpdateSessionStatus(sid, "working")
	case protocol.AssistantMessageCompleted:
		var p protocol.AssistantMessage
		json.Unmarshal(ev.Payload, &p)
		a.db.InsertMessage(sid+":"+p.MessageID, sid, "assistant", p.Text)
	case protocol.PermissionRequested:
		a.db.UpdateSessionStatus(sid, "waiting")
	case protocol.PermissionResolved:
		a.db.UpdateSessionStatus(sid, "working")
	case protocol.SessionCompleted:
		var p protocol.SessionEnd
		json.Unmarshal(ev.Payload, &p)
		if p.Reason == "exited" {
			a.db.UpdateSessionStatus(sid, "stopped")
		} else {
			a.db.UpdateSessionStatus(sid, "idle")
		}
	case protocol.SessionFailed:
		a.db.UpdateSessionStatus(sid, "failed")
	case protocol.UsageUpdated:
		var u protocol.Usage
		json.Unmarshal(ev.Payload, &u)
		if u.Cumulative {
			a.db.UpdateSessionUsage(sid, u.CostUSD, 0, u.ContextWindow)
		} else {
			a.db.UpdateSessionUsage(sid, 0, u.ContextTokens, 0)
		}
	case protocol.RemoteControlStatus:
		var p protocol.RemoteControlState
		json.Unmarshal(ev.Payload, &p)
		if p.Mode == "session" {
			break // the conversation keeps running in the app; its own events set the status
		}
		switch p.State {
		case "connecting", "connected":
			a.db.UpdateSessionStatus(sid, "remote")
		default:
			a.db.UpdateSessionStatus(sid, "stopped")
		}
	case protocol.FileCreated, protocol.FileModified, protocol.FileDeleted:
		var p protocol.FileChange
		json.Unmarshal(ev.Payload, &p)
		kind := map[protocol.EventType]string{protocol.FileCreated: "created", protocol.FileModified: "modified", protocol.FileDeleted: "deleted"}[ev.Type]
		a.db.PutArtifact(&storage.Artifact{WorkspaceID: ev.WorkspaceID, SessionID: sid, Path: p.Path, Kind: kind})
	}
}

type TermData struct {
	TermID string `json:"termId"`
	Offset int64  `json:"offset"`
	Data   []byte `json:"data"` // base64 in JSON
	Exited bool   `json:"exited"`
	Code   int    `json:"code"`
	// OpenURL: a page a program in the sandbox asked to open; validated
	// again here and only ever offered to the user.
	OpenURL string `json:"openUrl,omitempty"`
}

func (a *App) handleTerm(envID string, t *protocol.TermChunk) {
	a.mu.Lock()
	owner, ok := a.terms[t.TermID]
	if t.Exited {
		delete(a.terms, t.TermID)
	}
	a.mu.Unlock()
	// Output can arrive before the open call returns; accept unregistered
	// terminal ids, but never output for a terminal owned by another worker.
	if (ok && owner == envID) || (!ok && strings.HasPrefix(t.TermID, "term-")) {
		d := TermData{TermID: t.TermID, Offset: t.Offset, Data: t.Data, Exited: t.Exited, Code: t.Code}
		if u, err := externalURL(t.OpenURL); err == nil && t.OpenURL != "" {
			d.OpenURL = u
		}
		a.ui.Emit("term:data", d)
		return
	}
	// Build/pull progress channels.
	if strings.HasPrefix(t.TermID, "build:") || strings.HasPrefix(t.TermID, "pull:") {
		a.ui.Emit("progress", map[string]any{"environmentId": envID, "channel": t.TermID, "line": string(t.Data)})
	}
}
