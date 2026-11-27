// Package provision defines the versioned, machine-readable protocol between
// the desktop setup wizard and the provisioner (`aw-provisioner --json`).
// Messages are newline-delimited JSON on the provisioner's stdout.
package provision

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sync"
	"time"
)

const Version = 1

type Mode string

const (
	ModePlan      Mode = "plan"
	ModeInstall   Mode = "install"
	ModeAdopt     Mode = "adopt"
	ModeValidate  Mode = "validate"
	ModeRepair    Mode = "repair"
	ModeUninstall Mode = "uninstall"
)

// Options configure a provisioning run. They are passed on stdin (or via
// --config) so no secrets or paths appear in process listings.
type Options struct {
	DesktopUser   string `json:"desktopUser"`
	WorkerUser    string `json:"workerUser"`    // default "claude"
	WorkspaceRoot string `json:"workspaceRoot"` // default /srv/ai-workspace
	AuthVolume    string `json:"authVolume"`    // default "claude-home"
	// Approvals lists change IDs the user explicitly approved (e.g.
	// "packages", "aur:docker-rootless-extras", "home-permissions").
	// Steps needing an unapproved change stop with StateNeedsApproval.
	Approvals []string `json:"approvals"`
	// Uninstall only: also delete these preserved resources.
	DeleteAccount bool `json:"deleteAccount,omitempty"`
	DeleteData    bool `json:"deleteData,omitempty"`
	// Platform specific.
	AURPackageSHA256 map[string]string `json:"aurPackageSha256,omitempty"` // package -> built file digest
	AURPackageFile   map[string]string `json:"aurPackageFile,omitempty"`
	ImageURL         string            `json:"imageUrl,omitempty"`    // WSL rootfs / VM image
	ImageSHA256      string            `json:"imageSha256,omitempty"` // pinned digest
	VMCPUs           int               `json:"vmCpus,omitempty"`
	VMMemoryGiB      int               `json:"vmMemoryGib,omitempty"`
	VMDiskGiB        int               `json:"vmDiskGib,omitempty"`
}

var (
	userName  = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	volName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	approvalK = regexp.MustCompile(`^[a-z0-9:._-]{1,100}$`)
	rootPath  = regexp.MustCompile(`^/[A-Za-z0-9._/-]{1,200}$`)
)

// Normalize applies defaults and validates options.
func (o *Options) Normalize() error {
	if o.WorkerUser == "" {
		o.WorkerUser = "claude"
	}
	if o.WorkspaceRoot == "" {
		o.WorkspaceRoot = "/srv/ai-workspace"
	}
	if o.AuthVolume == "" {
		o.AuthVolume = "claude-home"
	}
	switch {
	case !userName.MatchString(o.DesktopUser):
		return fmt.Errorf("invalid desktop user")
	case !userName.MatchString(o.WorkerUser) || o.WorkerUser == "root":
		return fmt.Errorf("invalid worker user")
	case o.WorkerUser == o.DesktopUser:
		return fmt.Errorf("the worker must use a separate account from the desktop user")
	case !rootPath.MatchString(o.WorkspaceRoot) || regexp.MustCompile(`(^|/)\.\.?(/|$)`).MatchString(o.WorkspaceRoot):
		return fmt.Errorf("invalid workspace root")
	case !volName.MatchString(o.AuthVolume):
		return fmt.Errorf("invalid auth volume name")
	}
	for _, a := range o.Approvals {
		if !approvalK.MatchString(a) {
			return fmt.Errorf("invalid approval %q", a)
		}
	}
	return nil
}

func (o *Options) Approved(id string) bool {
	for _, a := range o.Approvals {
		if a == id {
			return true
		}
	}
	return false
}

type Action string

const (
	ActionNone   Action = "none"   // already satisfied
	ActionCreate Action = "create" // new, application-owned resource
	ActionAdopt  Action = "adopt"  // existing resource reused unchanged
	ActionModify Action = "modify" // existing resource changed
	ActionRemove Action = "remove"
	ActionManual Action = "manual" // requires a user action outside the provisioner
	// ActionUnknown: could not be inspected without administrator rights
	// (unprivileged previews); a privileged plan resolves it.
	ActionUnknown Action = "unknown"
)

// PlannedStep describes what a step would do.
type PlannedStep struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Action      Action   `json:"action"`
	Privileged  bool     `json:"privileged"`
	Changes     []string `json:"changes,omitempty"`
	Approval    string   `json:"approval,omitempty"` // approval id required for this change
	Detail      string   `json:"detail,omitempty"`
	Preexisting bool     `json:"preexisting,omitempty"`
}

type Plan struct {
	Platform string        `json:"platform"`
	Mode     Mode          `json:"mode"`
	Steps    []PlannedStep `json:"steps"`
}

type StepState string

const (
	StatePending       StepState = "pending"
	StateRunning       StepState = "running"
	StateDone          StepState = "done"
	StateSkipped       StepState = "skipped"
	StateFailed        StepState = "failed"
	StateNeedsApproval StepState = "needs-approval"
	StateManual        StepState = "manual"
)

type StepStatus struct {
	ID      string    `json:"id"`
	State   StepState `json:"state"`
	Message string    `json:"message,omitempty"`
}

type Check struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"` // pass | warn | fail | info
	Detail   string `json:"detail"`
	Critical bool   `json:"critical"`
}

type Result struct {
	OK         bool     `json:"ok"`
	Checks     []Check  `json:"checks,omitempty"`
	Residual   []string `json:"residual,omitempty"` // changes not rolled back
	SocketPath string   `json:"socketPath,omitempty"`
	// Environment holds transport settings for the desktop (e.g. VM instance
	// and pinned host key, WSL distribution).
	Environment map[string]string `json:"environment,omitempty"`
}

type Message struct {
	V      int         `json:"v"`
	TS     time.Time   `json:"ts"`
	Type   string      `json:"type"` // plan | step | log | result | error
	Plan   *Plan       `json:"plan,omitempty"`
	Step   *StepStatus `json:"step,omitempty"`
	Line   string      `json:"line,omitempty"`
	Result *Result     `json:"result,omitempty"`
	Error  string      `json:"error,omitempty"`
}

// Reporter writes messages.
type Reporter interface {
	Plan(p *Plan)
	Step(s StepStatus)
	Log(line string)
	Result(r *Result)
	Error(err error)
}

// JSONReporter writes the machine-readable stream.
type JSONReporter struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func NewJSONReporter(w io.Writer) *JSONReporter { return &JSONReporter{enc: json.NewEncoder(w)} }

func (r *JSONReporter) emit(m Message) {
	m.V, m.TS = Version, time.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enc.Encode(m)
}

func (r *JSONReporter) Plan(p *Plan)      { r.emit(Message{Type: "plan", Plan: p}) }
func (r *JSONReporter) Step(s StepStatus) { r.emit(Message{Type: "step", Step: &s}) }
func (r *JSONReporter) Log(l string)      { r.emit(Message{Type: "log", Line: l}) }
func (r *JSONReporter) Result(x *Result)  { r.emit(Message{Type: "result", Result: x}) }
func (r *JSONReporter) Error(err error)   { r.emit(Message{Type: "error", Error: err.Error()}) }

// ParseMessage decodes and validates one line of provisioner output.
func ParseMessage(b []byte) (*Message, error) {
	var m Message
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if m.V != Version {
		return nil, fmt.Errorf("unsupported provisioner protocol version %d", m.V)
	}
	switch m.Type {
	case "plan", "step", "log", "result", "error":
		return &m, nil
	}
	return nil, fmt.Errorf("unknown message type %q", m.Type)
}
