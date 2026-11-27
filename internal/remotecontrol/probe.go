package remotecontrol

import (
	"context"
	"strings"

	"agentws/internal/docker"
)

// DockerProber checks `claude --help` inside the agent container for the
// --remote-control option of the installed version.
func DockerProber(dk *docker.Client) Prober {
	return func(ctx context.Context, container string) (bool, string) {
		ver, _, _, _ := dk.Run(ctx, container, []string{"claude", "--version"}, "", nil, nil)
		ver = strings.TrimSpace(ver)
		help, se, code, err := dk.Run(ctx, container, []string{"claude", "--help"}, "", nil, nil)
		if err != nil || code != 0 {
			return false, "could not run claude --help: " + strings.TrimSpace(se)
		}
		if strings.Contains(help, "--remote-control") {
			return true, "Claude Code " + ver
		}
		return false, "Claude Code " + ver + " does not offer --remote-control; update the agent image"
	}
}
