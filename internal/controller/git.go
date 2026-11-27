package controller

import (
	"agentws/pkg/protocol"
	"time"
)

func (a *App) GitStatus(workspaceID string) (*protocol.GitStatus, error) {
	var r protocol.GitStatus
	err := a.workspaceCall(workspaceID, time.Minute, protocol.MGitStatus, protocol.WorkspaceRef{WorkspaceID: workspaceID}, &r)
	return &r, err
}

func (a *App) GitLog(workspaceID string) ([]protocol.GitCommitInfo, error) {
	var r []protocol.GitCommitInfo
	err := a.workspaceCall(workspaceID, time.Minute, protocol.MGitLog, protocol.WorkspaceRef{WorkspaceID: workspaceID}, &r)
	return r, err
}

func (a *App) GitDiff(workspaceID, p string, staged bool) (*protocol.GitDiffResult, error) {
	var r protocol.GitDiffResult
	err := a.workspaceCall(workspaceID, time.Minute, protocol.MGitDiff, protocol.GitDiffParams{WorkspaceID: workspaceID, Path: p, Staged: staged}, &r)
	return &r, err
}

func (a *App) GitStage(workspaceID string, paths []string, unstage bool) error {
	return a.workspaceCall(workspaceID, time.Minute, protocol.MGitStage, protocol.GitStageParams{WorkspaceID: workspaceID, Paths: paths, Unstage: unstage}, nil)
}

func (a *App) GitCommit(workspaceID, message string) error {
	return a.workspaceCall(workspaceID, time.Minute, protocol.MGitCommit, protocol.GitCommitParams{WorkspaceID: workspaceID, Message: message}, nil)
}

func (a *App) GitCreateBranch(workspaceID, name string, checkout bool) error {
	return a.workspaceCall(workspaceID, time.Minute, protocol.MGitBranch, protocol.GitBranchParams{WorkspaceID: workspaceID, Name: name, Checkout: checkout}, nil)
}
