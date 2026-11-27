package controller

import (
	"agentws/internal/logs"
	"agentws/internal/storage"
	"agentws/internal/transport"
	"agentws/internal/transport/macvm"
	"agentws/internal/transport/ssh"
	"agentws/internal/transport/unix"
	"agentws/internal/transport/wsl"
	"agentws/pkg/protocol"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

type localConfig struct {
	Socket string `json:"socket"`
}

type wslConfig struct {
	Distro string `json:"distro"`
	User   string `json:"user"`
	Worker string `json:"worker"`
}

func (a *App) dialerFor(e storage.Environment) (transport.Dialer, error) {
	switch e.Kind {
	case "local":
		var c localConfig
		json.Unmarshal(e.Config, &c)
		if !filepath.IsAbs(c.Socket) {
			return nil, errors.New("socket path must be absolute")
		}
		return unix.Dialer{Path: c.Socket}, nil
	case "wsl":
		var c wslConfig
		json.Unmarshal(e.Config, &c)
		return wsl.Dialer{Distro: c.Distro, User: c.User, Worker: c.Worker}, nil
	case "macvm":
		var c macvm.Config
		json.Unmarshal(e.Config, &c)
		return &macvm.Dialer{Cfg: c}, nil
	case "ssh":
		var c ssh.Config
		json.Unmarshal(e.Config, &c)
		id := e.ID
		return &ssh.Dialer{Cfg: c, KnownHosts: filepath.Join(a.dataDir, "known_hosts"),
			Secret: func() (string, error) { return a.secrets.Get("env:" + id) }}, nil
	}
	return nil, fmt.Errorf("unknown environment kind %q", e.Kind)
}

func (a *App) connect(e storage.Environment) {
	d, err := a.dialerFor(e)
	ec := &envConn{id: e.ID, dialer: d, state: transport.StateFailed, lastErr: err}
	a.mu.Lock()
	if old := a.envs[e.ID]; old != nil && old.cancel != nil {
		old.cancel()
	}
	a.envs[e.ID] = ec
	a.mu.Unlock()
	if err != nil {
		a.emitEnvState(ec)
		return
	}
	connLog := a.logs.Get(logs.Connection).With("env", e.ID)
	envID := e.ID
	ec.client = transport.New(d, transport.Handlers{
		OnEvent: func(ev *protocol.Event) { a.handleEvent(envID, ev) },
		OnTerm:  func(t *protocol.TermChunk) { a.handleTerm(envID, t) },
		OnState: func(s transport.State, h *protocol.Hello, err error) {
			a.mu.Lock()
			ec.state, ec.hello, ec.lastErr = s, h, err
			var hk *ssh.HostKeyError
			if errors.As(err, &hk) {
				ec.hostKey = hk
			}
			a.mu.Unlock()
			if err != nil {
				connLog.Warn("worker state", "state", s, "err", err)
			} else {
				connLog.Info("worker state", "state", s)
			}
			a.emitEnvState(ec)
			if s == transport.StateConnected {
				go a.onConnected(envID)
			}
		},
		LastSeq: func() uint64 {
			if env, err := a.db.Environment(envID); err == nil {
				return env.LastSeq
			}
			return 0
		},
		OnSeqReset: func(seq uint64) {
			connLog.Warn("worker event sequence reset; worker state was likely recreated", "workerSeq", seq)
			a.db.ResetLastSeq(envID, seq)
		},
	}, connLog)
	ctx, cancel := context.WithCancel(a.ctx)
	ec.cancel = cancel
	go ec.client.Run(ctx)
}

type EnvironmentView struct {
	storage.Environment
	State   string          `json:"state"`
	Error   string          `json:"error,omitempty"`
	Hello   *protocol.Hello `json:"hello,omitempty"`
	HostKey *HostKeyPrompt  `json:"hostKey,omitempty"`
}

type HostKeyPrompt struct {
	Host        string `json:"host"`
	Fingerprint string `json:"fingerprint"`
	Mismatch    bool   `json:"mismatch"`
}

func (a *App) envView(e storage.Environment) EnvironmentView {
	v := EnvironmentView{Environment: e, State: string(transport.StateDisconnected)}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ec := a.envs[e.ID]; ec != nil {
		v.State, v.Hello = string(ec.state), ec.hello
		if ec.lastErr != nil {
			v.Error = ec.lastErr.Error()
		}
		if ec.hostKey != nil && ec.state == transport.StateFailed {
			v.HostKey = &HostKeyPrompt{Host: ec.hostKey.Host, Fingerprint: ec.hostKey.Fingerprint, Mismatch: ec.hostKey.Mismatch}
		}
	}
	return v
}

func (a *App) emitEnvState(ec *envConn) {
	if e, err := a.db.Environment(ec.id); err == nil {
		a.ui.Emit("env:state", a.envView(*e))
	}
}

func (a *App) ListEnvironments() ([]EnvironmentView, error) {
	envs, err := a.db.Environments()
	if err != nil {
		return nil, err
	}
	out := make([]EnvironmentView, len(envs))
	for i, e := range envs {
		out[i] = a.envView(e)
	}
	return out, nil
}

func validName(s string) error {
	if s == "" || len(s) > 200 {
		return errors.New("name must be 1-200 characters")
	}
	return nil
}

func (a *App) AddLocalEnvironment(name, socket string) (*storage.Environment, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(socket) {
		return nil, errors.New("socket path must be absolute")
	}
	cfg, _ := json.Marshal(localConfig{Socket: filepath.Clean(socket)})
	return a.addEnv(name, "local", cfg)
}

func (a *App) AddWSLEnvironment(name, distro, user, workerPath string) (*storage.Environment, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	cfg, _ := json.Marshal(wslConfig{Distro: distro, User: user, Worker: workerPath})
	return a.addEnv(name, "wsl", cfg)
}

// AddSSHEnvironment registers a remote worker. secret (password or key
// passphrase) goes to the platform keyring, never to the database or logs.
func (a *App) AddSSHEnvironment(name string, cfg ssh.Config, secret string) (*storage.Environment, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	if cfg.Port == 0 {
		cfg.Port = 22
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(cfg)
	id := newID("env-", 6)
	if secret != "" {
		if err := a.secrets.Set("env:"+id, secret); err != nil {
			return nil, fmt.Errorf("storing secret in the system keyring failed: %w", err)
		}
	}
	e := &storage.Environment{ID: id, Name: name, Kind: "ssh", Config: raw}
	if err := a.db.PutEnvironment(e); err != nil {
		return nil, err
	}
	a.connect(*e)
	return e, nil
}

func (a *App) addEnv(name, kind string, cfg json.RawMessage) (*storage.Environment, error) {
	e := &storage.Environment{ID: newID("env-", 6), Name: name, Kind: kind, Config: cfg}
	if err := a.db.PutEnvironment(e); err != nil {
		return nil, err
	}
	a.connect(*e)
	return e, nil
}

func (a *App) RemoveEnvironment(id string) error {
	e, err := a.db.Environment(id)
	if err != nil {
		return err
	}
	if !a.ui.Confirm("Remove environment", fmt.Sprintf("Remove environment %q from this application?\n\nThe worker, its containers and files are not touched.", e.Name)) {
		return errCancelled
	}
	if err := a.db.DeleteEnvironment(id); err != nil {
		return err
	}
	a.secrets.Delete("env:" + id)
	a.mu.Lock()
	if ec := a.envs[id]; ec != nil && ec.cancel != nil {
		ec.cancel()
	}
	delete(a.envs, id)
	a.mu.Unlock()
	return nil
}

func (a *App) ReconnectEnvironment(id string) error {
	e, err := a.db.Environment(id)
	if err != nil {
		return err
	}
	a.connect(*e)
	return nil
}

// TrustHostKey pins the SSH host key shown to the user. The fingerprint is
// confirmed again in a native dialog.
func (a *App) TrustHostKey(envID, fingerprint string) error {
	e, err := a.db.Environment(envID)
	if err != nil {
		return err
	}
	a.mu.Lock()
	ec := a.envs[envID]
	var hk *ssh.HostKeyError
	if ec != nil {
		hk = ec.hostKey
	}
	a.mu.Unlock()
	if hk == nil || hk.Fingerprint != fingerprint {
		return errors.New("no matching host key awaiting confirmation")
	}
	if hk.Mismatch {
		return errors.New("the host key changed; remove the old entry from known_hosts manually after verifying the server")
	}
	var cfg ssh.Config
	json.Unmarshal(e.Config, &cfg)
	if !a.ui.Confirm("Trust SSH host", fmt.Sprintf("Trust %s with host key\n\n%s\n\nOnly continue if this fingerprint matches the server.", hk.Host, hk.Fingerprint)) {
		return errCancelled
	}
	if err := ssh.TrustHostKey(filepath.Join(a.dataDir, "known_hosts"), cfg.Host, cfg.Port, hk.Key, fingerprint); err != nil {
		return err
	}
	a.mu.Lock()
	ec.hostKey = nil
	a.mu.Unlock()
	a.connect(*e)
	return nil
}

var errCancelled = errors.New("cancelled by user")

// client returns the connected worker client of an environment.
func (a *App) client(envID string) (*transport.Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ec := a.envs[envID]
	if ec == nil || ec.client == nil {
		return nil, &transport.TransportError{Err: errors.New("environment is not configured")}
	}
	return ec.client, nil
}

func (a *App) call(envID, method string, params, out any) error {
	return a.callT(envID, 2*time.Minute, method, params, out)
}

func (a *App) callT(envID string, timeout time.Duration, method string, params, out any) error {
	c, err := a.client(envID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, timeout)
	defer cancel()
	err = c.Call(ctx, method, params, out)
	return describeErr(err)
}

// describeErr labels errors so the UI can distinguish desktop↔worker
// communication failures from worker/agent failures.
func describeErr(err error) error {
	if err == nil {
		return nil
	}
	var te *transport.TransportError
	if errors.As(err, &te) {
		return fmt.Errorf("[connection] %w", err)
	}
	var re *protocol.RPCError
	if errors.As(err, &re) {
		return fmt.Errorf("[worker:%s] %s", re.Code, re.Error())
	}
	return err
}

func (a *App) ValidateEnvironment(envID string) (*protocol.ValidateResult, error) {
	var r protocol.ValidateResult
	err := a.callT(envID, time.Minute, protocol.MEnvValidate, nil, &r)
	return &r, err
}

func (a *App) EnvironmentStats(envID string) (*protocol.EnvStats, error) {
	var r protocol.EnvStats
	err := a.call(envID, protocol.MEnvStats, nil, &r)
	return &r, err
}

func (a *App) ListTemplates(envID string) ([]protocol.Template, error) {
	var r []protocol.Template
	err := a.call(envID, protocol.MTemplateList, nil, &r)
	return r, err
}

func (a *App) SaveTemplate(envID string, t protocol.Template) error {
	return a.call(envID, protocol.MTemplateSave, t, nil)
}

func (a *App) BuildTemplate(envID, name string, noCache bool) error {
	return a.call(envID, protocol.MTemplateBuild, protocol.TemplateBuildParams{Name: name, NoCache: noCache}, nil)
}

func (a *App) PullImage(envID, ref string) error {
	return a.call(envID, protocol.MImagePull, protocol.ImagePullParams{Ref: ref}, nil)
}

// onConnected re-validates security and reconciles approved preview
// exposures whenever a worker (re)connects.
func (a *App) onConnected(envID string) {
	if r, err := a.refreshValidation(envID); err == nil {
		a.ui.Emit("env:validation", map[string]any{"environmentId": envID, "checks": r.Checks, "critical": criticalFailures(r)})
	}
	a.reconcilePreviews(envID)
}

// AddMacVMEnvironment registers the provisioned macOS VM (normally done by
// the setup wizard from the provisioner result).
func (a *App) AddMacVMEnvironment(name string, cfg macvm.Config) (*storage.Environment, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(cfg)
	return a.addEnv(name, "macvm", raw)
}
