package workspace

import (
	"context"

	"agentws/internal/rpc"
	"agentws/pkg/protocol"
)

// Register exposes workspace, container and template operations.
func (m *Manager) Register(r *rpc.Router) {
	rpc.Handle(r, protocol.MEnvStats, func(ctx context.Context, _ rpc.Empty) (any, error) { return m.Stats(ctx) })
	rpc.Handle(r, protocol.MTemplateList, func(ctx context.Context, _ rpc.Empty) (any, error) { return m.Templates(ctx) })
	rpc.Handle(r, protocol.MTemplateSave, func(_ context.Context, p protocol.Template) (any, error) { return nil, m.SaveTemplate(p) })
	rpc.Handle(r, protocol.MTemplateBuild, func(_ context.Context, p protocol.TemplateBuildParams) (any, error) {
		return nil, m.BuildTemplateAsync(p.Name, p.NoCache)
	})
	rpc.Handle(r, protocol.MImagePull, func(_ context.Context, p protocol.ImagePullParams) (any, error) { return nil, m.PullImage(p.Ref) })

	rpc.Handle(r, protocol.MWorkspaceUpsert, func(ctx context.Context, p protocol.WorkspaceSpec) (any, error) { return m.Upsert(ctx, p) })
	rpc.Handle(r, protocol.MWorkspaceDelete, func(ctx context.Context, p protocol.WorkspaceDeleteParams) (any, error) { return nil, m.Delete(ctx, p) })
	rpc.Handle(r, protocol.MWorkspaceStart, func(_ context.Context, p protocol.WorkspaceRef) (any, error) { return m.Start(p.WorkspaceID) })
	rpc.Handle(r, protocol.MWorkspaceStop, func(_ context.Context, p protocol.WorkspaceRef) (any, error) { return nil, m.Stop(p.WorkspaceID) })
	rpc.Handle(r, protocol.MWorkspaceRebuild, func(_ context.Context, p protocol.WorkspaceRef) (any, error) { return m.Rebuild(p.WorkspaceID) })
	rpc.Handle(r, protocol.MWorkspaceStatus, func(ctx context.Context, p protocol.WorkspaceRef) (any, error) { return m.Status(ctx, p.WorkspaceID) })
	rpc.Handle(r, protocol.MWorkspaceClone, func(ctx context.Context, p protocol.CloneParams) (any, error) { return m.Clone(ctx, p) })
	rpc.Handle(r, protocol.MWorkspaceProjects, func(_ context.Context, _ rpc.Empty) (any, error) { return m.Projects() })

	rpc.Handle(r, protocol.MContainerList, func(ctx context.Context, p protocol.WorkspaceRef) (any, error) {
		return m.ListContainers(ctx, p.WorkspaceID)
	})
	rpc.Handle(r, protocol.MContainerAction, func(ctx context.Context, p protocol.ContainerActionParams) (any, error) {
		return nil, m.ContainerAction(ctx, p)
	})
	rpc.Handle(r, protocol.MContainerStopAll, func(ctx context.Context, p protocol.WorkspaceRef) (any, error) { return m.StopAll(ctx, p.WorkspaceID) })
	rpc.Handle(r, protocol.MContainerLogs, func(ctx context.Context, p protocol.ContainerLogsParams) (any, error) { return m.ContainerLogs(ctx, p) })
	rpc.Handle(r, protocol.MComposeUp, func(ctx context.Context, p protocol.ComposeParams) (any, error) { return m.Compose(ctx, p, true) })
	rpc.Handle(r, protocol.MComposeDown, func(ctx context.Context, p protocol.ComposeParams) (any, error) { return m.Compose(ctx, p, false) })
}
