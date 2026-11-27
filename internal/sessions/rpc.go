package sessions

import (
	"context"

	"agentws/internal/rpc"
	"agentws/pkg/protocol"
)

// Register exposes session and authentication operations.
func (m *Manager) Register(r *rpc.Router) {
	rpc.Handle(r, protocol.MSessionStart, func(_ context.Context, p protocol.SessionStartParams) (any, error) { return m.Start(p) })
	rpc.Handle(r, protocol.MSessionPrompt, func(_ context.Context, p protocol.PromptParams) (any, error) { return nil, m.Prompt(p) })
	rpc.Handle(r, protocol.MSessionCancel, func(_ context.Context, p protocol.SessionRef) (any, error) { return nil, m.Cancel(p.SessionID) })
	rpc.Handle(r, protocol.MSessionStop, func(_ context.Context, p protocol.SessionRef) (any, error) { return nil, m.Stop(p.SessionID) })
	rpc.Handle(r, protocol.MSessionMode, func(_ context.Context, p protocol.PermissionModeParams) (any, error) { return nil, m.SetMode(p) })
	rpc.Handle(r, protocol.MSessionModel, func(_ context.Context, p protocol.SessionModelParams) (any, error) { return nil, m.SetModel(p) })
	rpc.Handle(r, protocol.MSessionEffort, func(_ context.Context, p protocol.SessionEffortParams) (any, error) { return nil, m.SetEffort(p) })
	rpc.Handle(r, protocol.MPermissionResp, func(_ context.Context, p protocol.PermissionResponse) (any, error) {
		return nil, m.RespondPermission(p)
	})
	rpc.Handle(r, protocol.MAuthStatus, func(ctx context.Context, p protocol.AuthParams) (any, error) { return m.AuthStatus(ctx, p) })
	rpc.Handle(r, protocol.MAuthAPIKey, func(_ context.Context, p protocol.AuthParams) (any, error) { return nil, m.SetAPIKey(p) })
	rpc.Handle(r, protocol.MAuthLogout, func(ctx context.Context, p protocol.AuthParams) (any, error) { return nil, m.Logout(ctx, p) })
	rpc.Handle(r, protocol.MAuthLogin, func(ctx context.Context, p protocol.AuthParams) (any, error) { return m.Login(ctx, p) })
}
