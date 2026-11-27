package sessions

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agentws/internal/terminal"
	"agentws/internal/workspace"
	"agentws/pkg/protocol"
)

// API keys live in the worker state directory (mode 0600) and are passed to
// agent processes as environment variables. They must be treated as exposed
// to the agent.

func (m *Manager) keyPath(profile string) (string, error) {
	p := strings.ToLower(profile)
	if !workspace.ValidID(p) {
		return "", protocol.NewError(protocol.ErrBadRequest, "invalid profile id")
	}
	return filepath.Join(m.stateDir, "auth", p+".key"), nil
}

func (m *Manager) readAPIKey(profile string) (string, error) {
	kp, err := m.keyPath(profile)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(kp)
	return strings.TrimSpace(string(b)), err
}

func (m *Manager) SetAPIKey(p protocol.AuthParams) error {
	kp, err := m.keyPath(p.Profile.ID)
	if err != nil {
		return err
	}
	if p.APIKey == "" {
		os.Remove(kp)
		return nil
	}
	if strings.ContainsAny(p.APIKey, " \n\r\t") || len(p.APIKey) > 512 {
		return protocol.NewError(protocol.ErrBadRequest, "malformed API key")
	}
	return os.WriteFile(kp, []byte(p.APIKey), 0o600)
}

const credentialsFile = `"${CLAUDE_CONFIG_DIR:-$HOME/.claude}/.credentials.json"`

func (m *Manager) AuthStatus(ctx context.Context, p protocol.AuthParams) (*protocol.AuthStatus, error) {
	if key, _ := m.readAPIKey(p.Profile.ID); key != "" {
		return &protocol.AuthStatus{Authenticated: true, Method: "apikey", Detail: "API key stored on the worker"}, nil
	}
	name, err := m.ws.AgentContainer(ctx, p.WorkspaceID)
	if err != nil {
		return &protocol.AuthStatus{Method: "unknown", Detail: "start the workspace to check subscription login"}, nil
	}
	so, _, code, err := m.dk.Run(ctx, name, []string{"sh", "-c", `[ -s ` + credentialsFile + ` ] && echo oauth || echo none`}, "", nil, nil)
	if err != nil || code != 0 {
		return nil, fmt.Errorf("checking credentials failed: %v", err)
	}
	if strings.TrimSpace(so) == "oauth" {
		return &protocol.AuthStatus{Authenticated: true, Method: "oauth", Detail: "Subscription credentials stored in volume " + m.ws.AuthVolume(p.Profile)}, nil
	}
	return &protocol.AuthStatus{Method: "none", Detail: "Not logged in"}, nil
}

func (m *Manager) Logout(ctx context.Context, p protocol.AuthParams) error {
	if err := m.SetAPIKey(protocol.AuthParams{Profile: p.Profile}); err != nil {
		return err
	}
	name, err := m.ws.AgentContainer(ctx, p.WorkspaceID)
	if err != nil {
		return err
	}
	_, se, code, err := m.dk.Run(ctx, name, []string{"sh", "-c", `rm -f ` + credentialsFile}, "", nil, nil)
	if err != nil || code != 0 {
		return fmt.Errorf("logout failed: %v %s", err, se)
	}
	return nil
}

// Login opens a terminal running the agent's own login flow; credentials
// persist in the profile's volume.
func (m *Manager) Login(ctx context.Context, p protocol.AuthParams) (*protocol.TermOpenResult, error) {
	if _, err := m.ensureAgent(ctx, p.WorkspaceID); err != nil {
		return nil, err
	}
	return m.terms.Open(ctx, terminal.Options{WorkspaceID: p.WorkspaceID, Target: "agent", Kind: "login", Title: "Claude login",
		Command: []string{"claude", "/login"}, Cols: 120, Rows: 32})
}
