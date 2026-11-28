package protocol

import (
	"encoding/json"
	"time"
)

// RPC method names. The worker exposes exactly these operations; there is
// deliberately no generic "run arbitrary command" method.
const (
	MWorkerHello   = "worker.hello"
	MEnvValidate   = "env.validate"
	MEnvStats      = "env.stats"
	MEventsReplay  = "events.replay"
	MTemplateList  = "template.list"
	MTemplateSave  = "template.save"
	MTemplateBuild = "template.build"
	MImagePull     = "image.pull"

	MWorkspaceUpsert  = "workspace.upsert"
	MWorkspaceDelete  = "workspace.delete"
	MWorkspaceStart   = "workspace.start"
	MWorkspaceStop    = "workspace.stop"
	MWorkspaceRebuild = "workspace.rebuild"
	MWorkspaceStatus  = "workspace.status"
	MWorkspaceClone   = "workspace.clone"

	MContainerList    = "container.list"
	MContainerAction  = "container.action"
	MContainerStopAll = "container.stopAll"
	MContainerLogs    = "container.logs"
	MComposeUp        = "compose.up"
	MComposeDown      = "compose.down"

	MSessionStart   = "session.start"
	MSessionPrompt  = "session.prompt"
	MSessionCancel  = "session.cancel"
	MSessionStop    = "session.stop"
	MSessionMode    = "session.setPermissionMode"
	MSessionModel   = "session.setModel"
	MSessionEffort  = "session.setEffort"
	MPermissionResp = "permission.respond"

	MAuthStatus = "auth.status"
	MAuthAPIKey = "auth.setApiKey"
	MAuthLogout = "auth.logout"
	MAuthLogin  = "auth.login"

	MFsList   = "fs.list"
	MFsStat   = "fs.stat"
	MFsRead   = "fs.read"
	MFsWrite  = "fs.write"
	MFsMkdir  = "fs.mkdir"
	MFsRename = "fs.rename"
	MFsDelete = "fs.delete"

	MGitStatus = "git.status"
	MGitLog    = "git.log"
	MGitDiff   = "git.diff"
	MGitStage  = "git.stage"
	MGitCommit = "git.commit"
	MGitBranch = "git.branch"

	// Signing and pushing happen on the desktop (see internal/signing); the
	// worker only moves commits in and out of the workspace as git bundles.
	MGitBundleCreate = "git.bundleCreate"
	MGitBundleApply  = "git.bundleApply"
	MGitMarkPushed   = "git.markPushed"
	MGitIdentity     = "git.identity"

	MPreviewList       = "preview.list"
	MPreviewExpose     = "preview.expose"
	MPreviewInterfaces = "preview.interfaces"
	MPreviewCheckPort  = "preview.checkPort"
	MPreviewDiagnose   = "preview.diagnose"

	MRemoteStart  = "remote.start"
	MRemoteStop   = "remote.stop"
	MRemoteStatus = "remote.status"
	MRemoteLink   = "remote.link"

	MWorkspaceProjects = "workspace.projects"

	MTermList   = "term.list"
	MTermAttach = "term.attach"
	MTermOpen   = "term.open"
	MTermInput  = "term.input"
	MTermResize = "term.resize"
	MTermClose  = "term.close"
)

// ---- worker ---------------------------------------------------------------

type Hello struct {
	ProtocolVersion int                     `json:"protocolVersion"`
	WorkerVersion   string                  `json:"workerVersion"`
	OS              string                  `json:"os"`
	User            string                  `json:"user"`
	UID             int                     `json:"uid"`
	Docker          DockerInfo              `json:"docker"`
	Agents          map[string]Capabilities `json:"agents"`
	LastSeq         uint64                  `json:"lastSeq"`
}

type DockerInfo struct {
	Available     bool   `json:"available"`
	Rootless      bool   `json:"rootless"`
	Version       string `json:"version,omitempty"`
	Socket        string `json:"socket"`
	CgroupVersion string `json:"cgroupVersion,omitempty"`
	Error         string `json:"error,omitempty"`
}

type CheckResult struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"` // pass | warn | fail | info
	Detail   string `json:"detail"`
	Advisory bool   `json:"advisory,omitempty"` // true when not tamper-proof
}

type ValidateResult struct {
	Checks []CheckResult `json:"checks"`
}

type ReplayParams struct {
	AfterSeq uint64 `json:"afterSeq"`
	Limit    int    `json:"limit,omitempty"`
}

type ReplayResult struct {
	Events    []Event `json:"events"`
	Truncated bool    `json:"truncated"`
	LastSeq   uint64  `json:"lastSeq"`
}

// ---- templates ------------------------------------------------------------

type Template struct {
	Name        string            `json:"name"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Image       string            `json:"image"`
	BaseImage   string            `json:"baseImage,omitempty"`
	Dockerfile  string            `json:"dockerfile,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Resources   Resources         `json:"resources"`
	Persistent  []string          `json:"persistentDirs,omitempty"`
	Startup     []string          `json:"startup,omitempty"`
	Builtin     bool              `json:"builtin"`
	Built       bool              `json:"built"`
	DependsOn   string            `json:"dependsOn,omitempty"`
}

type TemplateBuildParams struct {
	Name    string `json:"name"`
	NoCache bool   `json:"noCache,omitempty"`
}

type ImagePullParams struct {
	Ref string `json:"ref"`
}

// ---- workspaces -----------------------------------------------------------

type Resources struct {
	CPUs           float64 `json:"cpus,omitempty"`
	MemoryMB       int64   `json:"memoryMb,omitempty"`
	PidsLimit      int64   `json:"pidsLimit,omitempty"`
	TurnTimeoutSec int     `json:"turnTimeoutSec,omitempty"`
}

type NetworkPolicy struct {
	Internet     bool     `json:"internet"`
	LAN          bool     `json:"lan"`
	HostServices bool     `json:"hostServices"`
	AllowedHosts []string `json:"allowedHosts,omitempty"`
	PublishPorts []int    `json:"publishPorts,omitempty"` // always bound to 127.0.0.1
}

type AuthProfileRef struct {
	ID    string `json:"id"`
	Scope string `json:"scope"` // shared | client | workspace
	Kind  string `json:"kind"`  // subscription | apikey
}

type WorkspaceSpec struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// ProjectPath is the project directory relative to the worker's shared
	// workspace root (e.g. "test-project" for /srv/ai-workspace/test-project).
	ProjectPath string            `json:"projectPath,omitempty"`
	Template    string            `json:"template"`
	Agent       string            `json:"agent"`
	Auth        AuthProfileRef    `json:"auth"`
	Resources   Resources         `json:"resources"`
	Network     NetworkPolicy     `json:"network"`
	AllowDocker bool              `json:"allowDocker"`
	Env         map[string]string `json:"env,omitempty"`
}

type WorkspaceRef struct {
	WorkspaceID string `json:"workspaceId"`
}

type WorkspaceDeleteParams struct {
	WorkspaceID   string `json:"workspaceId"`
	DeleteFiles   bool   `json:"deleteFiles"`
	DeleteVolumes bool   `json:"deleteVolumes"`
}

type WorkspaceStatus struct {
	WorkspaceID    string `json:"workspaceId"`
	ProjectDir     string `json:"projectDir"`
	NetworkID      string `json:"networkId,omitempty"`
	AgentContainer string `json:"agentContainer,omitempty"`
	State          string `json:"state"` // absent | created | running | exited | ...
	Image          string `json:"image"`
	ImagePresent   bool   `json:"imagePresent"`
	DiskBytes      int64  `json:"diskBytes"`
}

type CloneParams struct {
	WorkspaceID string `json:"workspaceId"`
	URL         string `json:"url"`
}

// ---- containers -----------------------------------------------------------

type ContainerInfo struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Image    string            `json:"image"`
	State    string            `json:"state"`
	Status   string            `json:"status"`
	Role     string            `json:"role"` // agent | application | database | infrastructure
	Ports    []string          `json:"ports,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	Created  time.Time         `json:"created"`
	CPUPerc  float64           `json:"cpuPerc"`
	MemBytes int64             `json:"memBytes"`
	MemLimit int64             `json:"memLimit"`
	Pids     int64             `json:"pids"`
	Health   string            `json:"health,omitempty"`
}

type ContainerActionParams struct {
	WorkspaceID string `json:"workspaceId"`
	ContainerID string `json:"containerId"`
	Action      string `json:"action"` // start | stop | restart | remove
}

type ContainerLogsParams struct {
	WorkspaceID string `json:"workspaceId"`
	ContainerID string `json:"containerId"`
	Tail        int    `json:"tail"`
}

type ComposeParams struct {
	WorkspaceID string `json:"workspaceId"`
	File        string `json:"file"` // workspace-relative
}

type EnvStats struct {
	Containers    int   `json:"containers"`
	Running       int   `json:"running"`
	Images        int   `json:"images"`
	Volumes       int   `json:"volumes"`
	WorkspaceDisk int64 `json:"workspaceDisk"`
	FreeDisk      int64 `json:"freeDisk"`
}

// ---- sessions -------------------------------------------------------------

type SessionStartParams struct {
	WorkspaceID      string `json:"workspaceId"`
	SessionID        string `json:"sessionId"`
	Agent            string `json:"agent"`
	Model            string `json:"model,omitempty"`
	PermissionMode   string `json:"permissionMode,omitempty"`
	Effort           string `json:"effort,omitempty"` // low | medium | high | xhigh | max; empty = agent default
	ResumeProviderID string `json:"resumeProviderId,omitempty"`
}

// SessionModelParams changes the model of a running session.
type SessionModelParams struct {
	SessionID string `json:"sessionId"`
	Model     string `json:"model"`
}

// SessionEffortParams changes the effort level of a session.
type SessionEffortParams struct {
	SessionID string `json:"sessionId"`
	Effort    string `json:"effort"`
}

type Attachment struct {
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Data      []byte `json:"data"` // base64 in JSON
}

type PromptParams struct {
	SessionID   string       `json:"sessionId"`
	Text        string       `json:"text"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

type SessionRef struct {
	SessionID string `json:"sessionId"`
}

type PermissionModeParams struct {
	SessionID string `json:"sessionId"`
	Mode      string `json:"mode"`
}

type PermissionResponse struct {
	SessionID    string          `json:"sessionId"`
	RequestID    string          `json:"requestId"`
	Allow        bool            `json:"allow"`
	Message      string          `json:"message,omitempty"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
}

// ---- auth -----------------------------------------------------------------

type AuthParams struct {
	WorkspaceID string         `json:"workspaceId"`
	Profile     AuthProfileRef `json:"profile"`
	APIKey      string         `json:"apiKey,omitempty"`
}

type AuthStatus struct {
	Authenticated bool   `json:"authenticated"`
	Method        string `json:"method"` // oauth | apikey | none
	Detail        string `json:"detail,omitempty"`
}

// ---- filesystem -----------------------------------------------------------

type FsPath struct {
	WorkspaceID string `json:"workspaceId"`
	Path        string `json:"path"`
}

type FileEntry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Dir     bool      `json:"dir"`
	Symlink bool      `json:"symlink"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

type FsReadParams struct {
	WorkspaceID string `json:"workspaceId"`
	Path        string `json:"path"`
	Offset      int64  `json:"offset"`
	Length      int64  `json:"length"`
}

type FsReadResult struct {
	Data []byte `json:"data"`
	Size int64  `json:"size"`
	EOF  bool   `json:"eof"`
}

type FsWriteParams struct {
	WorkspaceID string `json:"workspaceId"`
	Path        string `json:"path"`
	Offset      int64  `json:"offset"`
	Data        []byte `json:"data"`
	Truncate    bool   `json:"truncate"` // truncate on first chunk
	Final       bool   `json:"final"`
}

type FsRenameParams struct {
	WorkspaceID string `json:"workspaceId"`
	From        string `json:"from"`
	To          string `json:"to"`
}

// ---- git ------------------------------------------------------------------

type GitFile struct {
	Path     string `json:"path"`
	Index    string `json:"index"`
	Worktree string `json:"worktree"`
}

type GitStatus struct {
	IsRepo    bool      `json:"isRepo"`
	Branch    string    `json:"branch"`
	Upstream  string    `json:"upstream,omitempty"`
	Ahead     int       `json:"ahead"`
	Behind    int       `json:"behind"`
	Staged    []GitFile `json:"staged"`
	Modified  []GitFile `json:"modified"`
	Untracked []GitFile `json:"untracked"`
}

type GitCommitInfo struct {
	Hash    string    `json:"hash"`
	Author  string    `json:"author"`
	Date    time.Time `json:"date"`
	Subject string    `json:"subject"`
}

type GitDiffParams struct {
	WorkspaceID string `json:"workspaceId"`
	Path        string `json:"path"`
	Staged      bool   `json:"staged"`
}

type GitDiffResult struct {
	Diff     string `json:"diff"`
	Original string `json:"original"`
	Modified string `json:"modified"`
}

type GitStageParams struct {
	WorkspaceID string   `json:"workspaceId"`
	Paths       []string `json:"paths"`
	Unstage     bool     `json:"unstage"`
}

type GitCommitParams struct {
	WorkspaceID string `json:"workspaceId"`
	Message     string `json:"message"`
}

type GitBranchParams struct {
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
	Checkout    bool   `json:"checkout"`
}

// GitTransferDir holds bundles in transit (named jail-*.bundle), relative to
// the project directory.
const GitTransferDir = ".git"

type GitBundleParams struct {
	WorkspaceID string `json:"workspaceId"`
	File        string `json:"file"` // base name inside GitTransferDir
}

type GitBundleInfo struct {
	Branch string `json:"branch"` // short name of the checked-out branch
	Tip    string `json:"tip"`
}

type GitApplyParams struct {
	WorkspaceID string `json:"workspaceId"`
	File        string `json:"file"`
	Branch      string `json:"branch"`
	Old         string `json:"old"` // the branch must still point here
	New         string `json:"new"` // signed tip contained in the bundle (refs/heads/signed)
}

type GitMarkPushedParams struct {
	WorkspaceID string `json:"workspaceId"`
	Branch      string `json:"branch"`
	Commit      string `json:"commit"`
}

type GitIdentityParams struct {
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
	Email       string `json:"email"`
}

// ---- terminals ------------------------------------------------------------

type TermOpenParams struct {
	WorkspaceID string `json:"workspaceId"`
	Target      string `json:"target"` // agent | container | worker
	ContainerID string `json:"containerId,omitempty"`
	Cols        int    `json:"cols"`
	Rows        int    `json:"rows"`
}

type TermOpenResult struct {
	TermID string `json:"termId"`
	Title  string `json:"title"`
}

type TermInputParams struct {
	TermID string `json:"termId"`
	Data   []byte `json:"data"`
}

type TermResizeParams struct {
	TermID string `json:"termId"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
}

type TermRef struct {
	TermID string `json:"termId"`
}

// TermInfo describes a worker-owned terminal; terminals outlive GUI
// connections and can be reattached.
type TermInfo struct {
	TermID      string `json:"termId"`
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId,omitempty"`
	Title       string `json:"title"`
	Kind        string `json:"kind"` // shell | login | remote-control
}

type TermAttachResult struct {
	Data   []byte `json:"data"`   // scrollback
	Offset int64  `json:"offset"` // stream offset at the end of Data
}

// RemoteStartParams starts Remote Control for a conversation. Session holds
// the conversation's settings, used if its agent process must be started.
type RemoteStartParams struct {
	WorkspaceID      string `json:"workspaceId"`
	SessionID        string `json:"sessionId"`
	ResumeProviderID string `json:"resumeProviderId,omitempty"`
	Model            string `json:"model,omitempty"`
	PermissionMode   string `json:"permissionMode,omitempty"`
	Effort           string `json:"effort,omitempty"`
}

type ProjectDir struct {
	Path     string `json:"path"`
	Assigned string `json:"assigned,omitempty"` // workspace id using it
}
