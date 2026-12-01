package agentlog

import (
	"os"
	"path/filepath"
	"strings"
)

// Root is a directory holding one agent's usage files.
type Root struct {
	Agent string `json:"agent"`
	Dir   string `json:"dir"`
	// Installation identifies the agent installation the root belongs to
	// (its configuration directory), stable across restarts.
	Installation string `json:"installation"`
	Exists       bool   `json:"exists"`
	Manual       bool   `json:"manual,omitempty"`
}

// Env abstracts the process environment for discovery (tests).
type Env struct {
	Home    string
	Getenv  func(string) string
	DirStat func(string) bool
}

// HostEnv returns the environment of the current desktop user.
func HostEnv() Env {
	h, _ := os.UserHomeDir()
	return Env{Home: h, Getenv: os.Getenv, DirStat: isDir}
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// Discover finds the usage directories of the supported agents installed for
// the user. Only the agents' documented locations are inspected; the file
// system is never searched. Agent-specific environment variables
// (CLAUDE_CONFIG_DIR, CODEX_HOME, XDG_CONFIG_HOME) are respected.
func Discover(e Env) []Root {
	if e.Getenv == nil {
		e.Getenv = func(string) string { return "" }
	}
	if e.DirStat == nil {
		e.DirStat = isDir
	}
	var out []Root
	seen := map[string]bool{}
	add := func(agent, install, dir string) {
		dir = filepath.Clean(dir)
		if !filepath.IsAbs(dir) || seen[dir] {
			return
		}
		seen[dir] = true
		out = append(out, Root{Agent: agent, Dir: dir, Installation: install, Exists: e.DirStat(dir)})
	}
	// Claude Code: CLAUDE_CONFIG_DIR (may list several directories separated by
	// commas), otherwise ~/.claude and the XDG location used by newer versions.
	var claudeDirs []string
	if v := e.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		for _, d := range strings.Split(v, ",") {
			if d = strings.TrimSpace(d); d != "" {
				claudeDirs = append(claudeDirs, expand(d, e.Home))
			}
		}
	} else if e.Home != "" {
		claudeDirs = append(claudeDirs, filepath.Join(e.Home, ".claude"))
		xdg := e.Getenv("XDG_CONFIG_HOME")
		if xdg == "" {
			xdg = filepath.Join(e.Home, ".config")
		}
		claudeDirs = append(claudeDirs, filepath.Join(expand(xdg, e.Home), "claude"))
	}
	for _, d := range claudeDirs {
		add(AgentClaude, "host:claude-code:"+fingerprint(filepath.Clean(d))[:12], filepath.Join(d, "projects"))
	}
	// Codex CLI: CODEX_HOME or ~/.codex; live and archived sessions.
	codex := e.Getenv("CODEX_HOME")
	if codex != "" {
		codex = expand(codex, e.Home)
	} else if e.Home != "" {
		codex = filepath.Join(e.Home, ".codex")
	}
	if codex != "" {
		id := "host:codex:" + fingerprint(filepath.Clean(codex))[:12]
		add(AgentCodex, id, filepath.Join(codex, "sessions"))
		add(AgentCodex, id, filepath.Join(codex, "archived_sessions"))
	}
	return out
}

func expand(p, home string) string {
	if home != "" && (p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)) {
		return filepath.Join(home, p[1:])
	}
	return p
}

// ManualRoot describes a directory the user chose for an agent. The
// installation id is derived from the path.
func ManualRoot(agent, dir string) Root {
	dir = filepath.Clean(dir)
	return Root{Agent: agent, Dir: dir, Installation: "manual:" + agent + ":" + fingerprint(dir)[:12], Exists: isDir(dir), Manual: true}
}

// ProjectName returns a human-readable project name for a working directory.
func ProjectName(cwd string) string {
	cwd = strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/")
	if i := strings.LastIndex(cwd, "/"); i >= 0 {
		return cwd[i+1:]
	}
	return cwd
}
