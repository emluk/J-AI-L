package controller

import (
	"agentws/pkg/protocol"
	"errors"
	"fmt"
	"time"
)

func (a *App) ListContainers(workspaceID string) ([]protocol.ContainerInfo, error) {
	var r []protocol.ContainerInfo
	err := a.workspaceCall(workspaceID, time.Minute, protocol.MContainerList, protocol.WorkspaceRef{WorkspaceID: workspaceID}, &r)
	return r, err
}

func (a *App) ContainerAction(workspaceID, containerID, action string) error {
	switch action {
	case "start", "stop", "restart":
	case "remove":
		if !a.ui.Confirm("Remove container", "Remove container "+shortID(containerID)+"?\n\nData not stored in a volume or bind mount is lost.") {
			return errCancelled
		}
	default:
		return errors.New("invalid action")
	}
	return a.workspaceCall(workspaceID, 2*time.Minute, protocol.MContainerAction,
		protocol.ContainerActionParams{WorkspaceID: workspaceID, ContainerID: containerID, Action: action}, nil)
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func (a *App) StopAllServices(workspaceID string) error {
	w, err := a.workspace(workspaceID)
	if err != nil {
		return err
	}
	if !a.ui.Confirm("Stop all services", fmt.Sprintf("Stop every container of %q, including the agent and development services?", w.Name)) {
		return errCancelled
	}
	return a.workspaceCall(workspaceID, 5*time.Minute, protocol.MContainerStopAll, protocol.WorkspaceRef{WorkspaceID: workspaceID}, nil)
}

func (a *App) ContainerLogs(workspaceID, containerID string, tail int) (string, error) {
	var r string
	err := a.workspaceCall(workspaceID, time.Minute, protocol.MContainerLogs, protocol.ContainerLogsParams{WorkspaceID: workspaceID, ContainerID: containerID, Tail: tail}, &r)
	return r, err
}

func (a *App) Compose(workspaceID, file string, up bool) (string, error) {
	m := protocol.MComposeDown
	if up {
		m = protocol.MComposeUp
	}
	var r map[string]string
	err := a.workspaceCall(workspaceID, 21*time.Minute, m, protocol.ComposeParams{WorkspaceID: workspaceID, File: file}, &r)
	return r["output"], err
}
