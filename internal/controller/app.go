// Package controller is the trusted desktop controller. Its exported methods
// are bound to the frontend; every method validates its arguments and there
// is deliberately no generic command execution binding.
package controller

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"agentws/internal/logs"
	"agentws/internal/secrets"
	"agentws/internal/storage"
	"agentws/internal/transport"
	"agentws/internal/transport/ssh"
	"agentws/internal/usage"
	"agentws/pkg/protocol"
)

// UI abstracts the native shell (Wails runtime) so the controller can be
// tested and built without a webview.
type UI interface {
	Emit(name string, data any)
	OpenDirectory(title string) (string, error)
	OpenFiles(title string) ([]string, error)
	SaveFile(title, defaultName string) (string, error)
	// Confirm shows a native, non-webview dialog. Destructive operations are
	// confirmed here so that a compromised frontend cannot perform them silently.
	Confirm(title, message string) bool
	OpenURL(url string)
}

type App struct {
	ctx     context.Context
	cancel  context.CancelFunc
	ui      UI
	dataDir string
	db      *storage.Store
	logs    *logs.Logs
	secrets secrets.Store
	log     *slog.Logger
	usage   *usage.Service // nil when the usage database is unavailable

	mu          sync.Mutex
	envs        map[string]*envConn
	terms       map[string]string // termId -> envId
	attachments map[string]*pendingAttachment
	drops       map[string]dropToken
	forwards    map[string]*Forward
	validations map[string]validation
}

type envConn struct {
	id      string
	client  *transport.Client
	dialer  transport.Dialer
	cancel  context.CancelFunc
	state   transport.State
	hello   *protocol.Hello
	lastErr error
	hostKey *ssh.HostKeyError
}

func New(ui UI, dataDir string, sec secrets.Store) *App {
	return &App{ui: ui, dataDir: dataDir, secrets: sec,
		envs: map[string]*envConn{}, terms: map[string]string{}, attachments: map[string]*pendingAttachment{},
		drops: map[string]dropToken{}, forwards: map[string]*Forward{}, validations: map[string]validation{}}
}

// DefaultDataDir returns the per-user application data directory.
func DefaultDataDir() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "agent-workspace")
	}
	return filepath.Join(os.TempDir(), "agent-workspace")
}

// startup initializes persistence and connects to configured workers.
func (a *App) startup(ctx context.Context) error {
	a.ctx, a.cancel = context.WithCancel(ctx)
	if err := os.MkdirAll(a.dataDir, 0o700); err != nil {
		return err
	}
	var err error
	if a.logs, err = logs.Open(filepath.Join(a.dataDir, "logs")); err != nil {
		return err
	}
	a.log = a.logs.Get(logs.Controller)
	if a.db, err = storage.Open(filepath.Join(a.dataDir, "agent-workspace.db")); err != nil {
		a.log.Error("opening database failed", "err", err)
		return err
	}
	if err := a.ensureDefaults(); err != nil {
		return err
	}
	a.startUsage()
	if days := a.settings().RetentionDays; days > 0 {
		n, err := a.db.Purge(a.ctx, time.Duration(days)*24*time.Hour)
		a.log.Info("retention purge", "removed", n, "err", err)
	}
	envs, err := a.db.Environments()
	if err != nil {
		return err
	}
	for _, e := range envs {
		a.connect(e)
	}
	a.log.Info("controller started", "os", runtime.GOOS)
	return nil
}

// shutdown closes connections. Workers, agents and development services
// keep running: closing the GUI never terminates them.
func (a *App) shutdown() {
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Lock()
	for _, f := range a.forwards {
		f.ln.Close()
	}
	a.mu.Unlock()
	if a.usage != nil {
		a.usage.Close() // flushes pending live usage
	}
	if a.db != nil {
		a.db.Close()
	}
	if a.logs != nil {
		a.logs.Close()
	}
}

// Host exposes lifecycle hooks to the native shell. It is deliberately a
// separate type: only *App is bound to the frontend, so JavaScript can never
// call these.
type Host struct{ app *App }

func NewHost(a *App) *Host                        { return &Host{a} }
func (h *Host) Startup(ctx context.Context) error { return h.app.startup(ctx) }
func (h *Host) Shutdown(context.Context)          { h.app.shutdown() }

// FilesDropped is called by the native shell with dropped host paths.
func (h *Host) FilesDropped(paths []string) { h.app.registerDrop(paths) }

func newID(prefix string, n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func socketExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode()&os.ModeSocket != 0
}

func defaultLocalSocket() string {
	if s := os.Getenv("AW_WORKER_SOCKET"); s != "" {
		return s
	}
	return "/run/agent-workspace/worker.sock"
}

func (a *App) ensureDefaults() error {
	envs, err := a.db.Environments()
	if err != nil {
		return err
	}
	// A provisioned (or manually installed) local worker is registered
	// automatically; otherwise the setup wizard runs on first start.
	if sock := defaultLocalSocket(); len(envs) == 0 && runtime.GOOS == "linux" && socketExists(sock) {
		cfg, _ := json.Marshal(localConfig{Socket: sock})
		if err := a.db.PutEnvironment(&storage.Environment{ID: "env-local", Name: "Local sandbox", Kind: "local", Config: cfg}); err != nil {
			return err
		}
	}
	if ps, _ := a.db.AuthProfiles(); len(ps) == 0 {
		if err := a.db.PutAuthProfile(&storage.AuthProfile{ID: "auth-shared", Name: "Shared Claude login", Scope: "shared", Kind: "subscription"}); err != nil {
			return err
		}
	}
	if _, err := a.db.AgentProfile("agent-claude"); errors.Is(err, storage.ErrNotFound) {
		return a.db.PutAgentProfile(&storage.AgentProfile{ID: "agent-claude", Name: "Claude Code", Agent: "claude-code", PermissionMode: "default"})
	}
	return nil
}
