// Package docker is a minimal Docker Engine API client speaking HTTP over a
// Unix socket. It intentionally covers only what the worker needs.
package docker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Client struct {
	Socket string
	hc     *http.Client
}

func New(socket string) *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}
	return &Client{
		Socket: socket,
		hc:     &http.Client{Transport: &http.Transport{DialContext: dial, MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second}},
	}
}

// DefaultSocket returns the rootless socket of the current user.
func DefaultSocket() string {
	if h := os.Getenv("DOCKER_HOST"); strings.HasPrefix(h, "unix://") {
		return strings.TrimPrefix(h, "unix://")
	}
	if rd := os.Getenv("XDG_RUNTIME_DIR"); rd != "" {
		return filepath.Join(rd, "docker.sock")
	}
	return fmt.Sprintf("/run/user/%d/docker.sock", os.Getuid())
}

// APIError is returned for non-2xx responses.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("docker: %d %s", e.Status, e.Message) }

func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

func IsConflict(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == http.StatusConflict || ae.Status == http.StatusNotModified)
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body any, out any) error {
	resp, err := c.raw(ctx, method, path, q, body, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotModified {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	io.Copy(io.Discard, resp.Body)
	return nil
}

func (c *Client) raw(ctx context.Context, method, path string, q url.Values, body any, ctype string) (*http.Response, error) {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case io.Reader:
		rd = b
	default:
		buf, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(buf)
		ctype = "application/json"
	}
	u := "http://docker" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		var m struct{ Message string }
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if json.Unmarshal(b, &m) != nil || m.Message == "" {
			m.Message = strings.TrimSpace(string(b))
		}
		return nil, &APIError{Status: resp.StatusCode, Message: m.Message}
	}
	return resp, nil
}

// ---- system ---------------------------------------------------------------

type Info struct {
	ID                string
	ServerVersion     string
	SecurityOptions   []string
	CgroupVersion     string
	MemoryLimit       bool
	CPUShares         bool
	PidsLimit         bool
	Containers        int
	ContainersRunning int
	Images            int
	DockerRootDir     string
	OperatingSystem   string
}

func (i *Info) Rootless() bool {
	for _, o := range i.SecurityOptions {
		if strings.Contains(o, "name=rootless") {
			return true
		}
	}
	return false
}

func (c *Client) Info(ctx context.Context) (*Info, error) {
	var i Info
	return &i, c.do(ctx, "GET", "/info", nil, nil, &i)
}

func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, "GET", "/_ping", nil, nil, nil)
}

// ---- images ---------------------------------------------------------------

// ProgressFunc receives progress lines from pulls and builds.
type ProgressFunc func(line string)

func (c *Client) ImageExists(ctx context.Context, ref string) (bool, error) {
	err := c.do(ctx, "GET", "/images/"+url.PathEscape(ref)+"/json", nil, nil, nil)
	if IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

func (c *Client) ImagePull(ctx context.Context, ref string, progress ProgressFunc) error {
	img, tag := ref, "latest"
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		img, tag = ref[:i], ref[i+1:]
	}
	resp, err := c.raw(ctx, "POST", "/images/create", url.Values{"fromImage": {img}, "tag": {tag}}, nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return streamJSON(resp.Body, progress)
}

// ImageBuild builds an image from a directory (or in-memory files).
func (c *Client) ImageBuild(ctx context.Context, tag string, files map[string][]byte, buildArgs map[string]string, noCache bool, progress ProgressFunc) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: time.Unix(0, 0)}); err != nil {
			return err
		}
		tw.Write(data)
	}
	tw.Close()
	q := url.Values{"t": {tag}, "rm": {"1"}, "forcerm": {"1"}}
	if noCache {
		q.Set("nocache", "1")
	}
	if len(buildArgs) > 0 {
		b, _ := json.Marshal(buildArgs)
		q.Set("buildargs", string(b))
	}
	resp, err := c.raw(ctx, "POST", "/build", q, &buf, "application/x-tar")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return streamJSON(resp.Body, progress)
}

func streamJSON(r io.Reader, progress ProgressFunc) error {
	dec := json.NewDecoder(r)
	for {
		var m struct {
			Stream      string
			Status      string
			Progress    string
			ID          string
			Error       string
			ErrorDetail struct{ Message string }
		}
		if err := dec.Decode(&m); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if m.Error != "" {
			return errors.New(m.Error)
		}
		if progress != nil {
			switch {
			case m.Stream != "":
				progress(strings.TrimRight(m.Stream, "\n"))
			case m.Status != "":
				progress(strings.TrimSpace(m.ID + " " + m.Status + " " + m.Progress))
			}
		}
	}
}

// ---- containers -----------------------------------------------------------

type Mount struct {
	Type     string `json:"Type"` // bind | volume
	Source   string `json:"Source"`
	Target   string `json:"Target"`
	ReadOnly bool   `json:"ReadOnly,omitempty"`
}

type PortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type HostConfig struct {
	Mounts        []Mount                  `json:"Mounts,omitempty"`
	NetworkMode   string                   `json:"NetworkMode,omitempty"`
	NanoCPUs      int64                    `json:"NanoCpus,omitempty"`
	Memory        int64                    `json:"Memory,omitempty"`
	PidsLimit     *int64                   `json:"PidsLimit,omitempty"`
	PortBindings  map[string][]PortBinding `json:"PortBindings,omitempty"`
	RestartPolicy struct{ Name string }    `json:"RestartPolicy"`
	CapDrop       []string                 `json:"CapDrop,omitempty"`
	CapAdd        []string                 `json:"CapAdd,omitempty"`
	SecurityOpt   []string                 `json:"SecurityOpt,omitempty"`
	Init          bool                     `json:"Init"`
	ExtraHosts    []string                 `json:"ExtraHosts,omitempty"`
}

type ContainerConfig struct {
	Image            string              `json:"Image"`
	Cmd              []string            `json:"Cmd,omitempty"`
	Entrypoint       []string            `json:"Entrypoint,omitempty"`
	Env              []string            `json:"Env,omitempty"`
	WorkingDir       string              `json:"WorkingDir,omitempty"`
	User             string              `json:"User,omitempty"`
	Labels           map[string]string   `json:"Labels,omitempty"`
	Hostname         string              `json:"Hostname,omitempty"`
	ExposedPorts     map[string]struct{} `json:"ExposedPorts,omitempty"`
	HostConfig       HostConfig          `json:"HostConfig"`
	NetworkingConfig *struct {
		EndpointsConfig map[string]any `json:"EndpointsConfig"`
	} `json:"NetworkingConfig,omitempty"`
}

func (c *Client) ContainerCreate(ctx context.Context, name string, cfg *ContainerConfig) (string, error) {
	var out struct {
		ID string `json:"Id"`
	}
	err := c.do(ctx, "POST", "/containers/create", url.Values{"name": {name}}, cfg, &out)
	return out.ID, err
}

func (c *Client) ContainerStart(ctx context.Context, id string) error {
	err := c.do(ctx, "POST", "/containers/"+url.PathEscape(id)+"/start", nil, nil, nil)
	if IsConflict(err) {
		return nil
	}
	return err
}

func (c *Client) ContainerStop(ctx context.Context, id string, timeout int) error {
	err := c.do(ctx, "POST", "/containers/"+url.PathEscape(id)+"/stop", url.Values{"t": {fmt.Sprint(timeout)}}, nil, nil)
	if IsConflict(err) {
		return nil
	}
	return err
}

func (c *Client) ContainerRestart(ctx context.Context, id string) error {
	return c.do(ctx, "POST", "/containers/"+url.PathEscape(id)+"/restart", url.Values{"t": {"10"}}, nil, nil)
}

func (c *Client) ContainerRemove(ctx context.Context, id string, force bool) error {
	q := url.Values{}
	if force {
		q.Set("force", "1")
	}
	err := c.do(ctx, "DELETE", "/containers/"+url.PathEscape(id), q, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

type ContainerJSON struct {
	ID      string `json:"Id"`
	Name    string
	Created string
	Image   string
	State   struct {
		Status   string
		Running  bool
		ExitCode int
		Error    string
		Health   *struct{ Status string }
	}
	Config struct {
		Image  string
		Labels map[string]string
	}
	NetworkSettings struct {
		Networks map[string]struct{ NetworkID string }
	}
	Mounts []struct {
		Type        string
		Name        string
		Source      string
		Destination string
	}
}

func (c *Client) ContainerInspect(ctx context.Context, id string) (*ContainerJSON, error) {
	var out ContainerJSON
	return &out, c.do(ctx, "GET", "/containers/"+url.PathEscape(id)+"/json", nil, nil, &out)
}

type ContainerSummary struct {
	ID      string `json:"Id"`
	Names   []string
	Image   string
	State   string
	Status  string
	Created int64
	Labels  map[string]string
	Ports   []struct {
		IP          string
		PrivatePort int
		PublicPort  int
		Type        string
	}
	NetworkSettings struct {
		Networks map[string]struct{ NetworkID string }
	}
}

// ContainerList lists all containers matching the given label filters
// ("key=value" or "key").
func (c *Client) ContainerList(ctx context.Context, filters map[string][]string) ([]ContainerSummary, error) {
	q := url.Values{"all": {"1"}}
	if len(filters) > 0 {
		b, _ := json.Marshal(filters)
		q.Set("filters", string(b))
	}
	var out []ContainerSummary
	return out, c.do(ctx, "GET", "/containers/json", q, nil, &out)
}

type Stats struct {
	CPUPerc  float64
	MemBytes int64
	MemLimit int64
	Pids     int64
}

func (c *Client) ContainerStats(ctx context.Context, id string) (*Stats, error) {
	var s struct {
		CPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemUsage uint64 `json:"system_cpu_usage"`
			OnlineCPUs  int    `json:"online_cpus"`
		} `json:"cpu_stats"`
		PreCPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemUsage uint64 `json:"system_cpu_usage"`
		} `json:"precpu_stats"`
		MemoryStats struct {
			Usage int64            `json:"usage"`
			Limit int64            `json:"limit"`
			Stats map[string]int64 `json:"stats"`
		} `json:"memory_stats"`
		PidsStats struct {
			Current int64 `json:"current"`
		} `json:"pids_stats"`
	}
	if err := c.do(ctx, "GET", "/containers/"+url.PathEscape(id)+"/stats", url.Values{"stream": {"0"}}, nil, &s); err != nil {
		return nil, err
	}
	out := &Stats{MemLimit: s.MemoryStats.Limit, Pids: s.PidsStats.Current}
	out.MemBytes = s.MemoryStats.Usage - s.MemoryStats.Stats["inactive_file"]
	cpuDelta := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(s.CPUStats.SystemUsage) - float64(s.PreCPUStats.SystemUsage)
	if sysDelta > 0 && cpuDelta > 0 {
		n := s.CPUStats.OnlineCPUs
		if n == 0 {
			n = 1
		}
		out.CPUPerc = cpuDelta / sysDelta * float64(n) * 100
	}
	return out, nil
}

// ContainerLogs returns the last `tail` lines of combined stdout/stderr.
func (c *Client) ContainerLogs(ctx context.Context, id string, tail int, tty bool) (string, error) {
	resp, err := c.raw(ctx, "GET", "/containers/"+url.PathEscape(id)+"/logs",
		url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {fmt.Sprint(tail)}, "timestamps": {"1"}}, nil, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	lr := io.LimitReader(resp.Body, 4<<20)
	if tty {
		_, err = io.Copy(&buf, lr)
	} else {
		err = Demux(lr, &buf, &buf)
	}
	return buf.String(), err
}

// ---- networks & volumes ---------------------------------------------------

type NetworkCreate struct {
	Name     string            `json:"Name"`
	Driver   string            `json:"Driver"`
	Internal bool              `json:"Internal"`
	Labels   map[string]string `json:"Labels"`
	Options  map[string]string `json:"Options,omitempty"`
}

func (c *Client) NetworkEnsure(ctx context.Context, n NetworkCreate) (string, error) {
	var ins struct {
		ID       string `json:"Id"`
		Internal bool
	}
	err := c.do(ctx, "GET", "/networks/"+url.PathEscape(n.Name), nil, nil, &ins)
	if err == nil {
		return ins.ID, nil
	}
	if !IsNotFound(err) {
		return "", err
	}
	var out struct {
		ID string `json:"Id"`
	}
	err = c.do(ctx, "POST", "/networks/create", nil, n, &out)
	return out.ID, err
}

func (c *Client) NetworkRemove(ctx context.Context, name string) error {
	err := c.do(ctx, "DELETE", "/networks/"+url.PathEscape(name), nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

func (c *Client) VolumeEnsure(ctx context.Context, name string, labels map[string]string) error {
	err := c.do(ctx, "GET", "/volumes/"+url.PathEscape(name), nil, nil, nil)
	if err == nil {
		return nil
	}
	if !IsNotFound(err) {
		return err
	}
	return c.do(ctx, "POST", "/volumes/create", nil, map[string]any{"Name": name, "Labels": labels}, nil)
}

func (c *Client) VolumeRemove(ctx context.Context, name string) error {
	err := c.do(ctx, "DELETE", "/volumes/"+url.PathEscape(name), nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// VolumeMountpoint returns the host directory of a local volume.
func (c *Client) VolumeMountpoint(ctx context.Context, name string) (string, error) {
	var out struct{ Mountpoint, Driver string }
	if err := c.do(ctx, "GET", "/volumes/"+url.PathEscape(name), nil, nil, &out); err != nil {
		return "", err
	}
	if out.Driver != "local" || out.Mountpoint == "" {
		return "", fmt.Errorf("volume %s does not use the local driver", name)
	}
	return out.Mountpoint, nil
}

// VolumeNames lists volume names starting with prefix.
func (c *Client) VolumeNames(ctx context.Context, prefix string) ([]string, error) {
	var out struct{ Volumes []struct{ Name string } }
	q := url.Values{}
	if prefix != "" {
		b, _ := json.Marshal(map[string][]string{"name": {prefix}})
		q.Set("filters", string(b))
	}
	if err := c.do(ctx, "GET", "/volumes", q, nil, &out); err != nil {
		return nil, err
	}
	var names []string
	for _, v := range out.Volumes {
		if strings.HasPrefix(v.Name, prefix) {
			names = append(names, v.Name)
		}
	}
	return names, nil
}

func (c *Client) VolumeCount(ctx context.Context) (int, error) {
	var out struct{ Volumes []json.RawMessage }
	err := c.do(ctx, "GET", "/volumes", nil, nil, &out)
	return len(out.Volumes), err
}

// ---- exec -----------------------------------------------------------------

type ExecConfig struct {
	Cmd          []string `json:"Cmd"`
	Env          []string `json:"Env,omitempty"`
	WorkingDir   string   `json:"WorkingDir,omitempty"`
	User         string   `json:"User,omitempty"`
	Tty          bool     `json:"Tty"`
	AttachStdin  bool     `json:"AttachStdin"`
	AttachStdout bool     `json:"AttachStdout"`
	AttachStderr bool     `json:"AttachStderr"`
	ConsoleSize  *[2]uint `json:"ConsoleSize,omitempty"`
}

func (c *Client) ExecCreate(ctx context.Context, container string, cfg *ExecConfig) (string, error) {
	var out struct {
		ID string `json:"Id"`
	}
	err := c.do(ctx, "POST", "/containers/"+url.PathEscape(container)+"/exec", nil, cfg, &out)
	return out.ID, err
}

// Hijacked is a bidirectional raw stream to an exec process.
type Hijacked struct {
	Conn   net.Conn
	Reader *bufio.Reader
}

func (h *Hijacked) Read(p []byte) (int, error)  { return h.Reader.Read(p) }
func (h *Hijacked) Write(p []byte) (int, error) { return h.Conn.Write(p) }
func (h *Hijacked) Close() error                { return h.Conn.Close() }

// CloseWrite half-closes stdin.
func (h *Hijacked) CloseWrite() error {
	if cw, ok := h.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

// ExecStart starts an exec and returns the hijacked connection.
func (c *Client) ExecStart(ctx context.Context, execID string, tty bool) (*Hijacked, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]any{"Detach": false, "Tty": tty})
	req := fmt.Sprintf("POST /exec/%s/start HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n%s",
		url.PathEscape(execID), len(body), body)
	if _, err := io.WriteString(conn, req); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		conn.Close()
		return nil, &APIError{Status: resp.StatusCode, Message: strings.TrimSpace(string(b))}
	}
	return &Hijacked{Conn: conn, Reader: br}, nil
}

func (c *Client) ExecResize(ctx context.Context, execID string, cols, rows int) error {
	return c.do(ctx, "POST", "/exec/"+url.PathEscape(execID)+"/resize",
		url.Values{"h": {fmt.Sprint(rows)}, "w": {fmt.Sprint(cols)}}, nil, nil)
}

type ExecState struct {
	Running  bool
	ExitCode int
	Pid      int
}

func (c *Client) ExecInspect(ctx context.Context, execID string) (*ExecState, error) {
	var out ExecState
	return &out, c.do(ctx, "GET", "/exec/"+url.PathEscape(execID)+"/json", nil, nil, &out)
}

// Run executes cmd in container and returns stdout, stderr and exit code.
func (c *Client) Run(ctx context.Context, container string, cmd []string, workdir string, env []string, stdin []byte) (string, string, int, error) {
	id, err := c.ExecCreate(ctx, container, &ExecConfig{Cmd: cmd, WorkingDir: workdir, Env: env,
		AttachStdin: stdin != nil, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return "", "", -1, err
	}
	h, err := c.ExecStart(ctx, id, false)
	if err != nil {
		return "", "", -1, err
	}
	defer h.Close()
	if stdin != nil {
		go func() { h.Write(stdin); h.CloseWrite() }()
	}
	stop := context.AfterFunc(ctx, func() { h.Close() })
	defer stop()
	var so, se limitedBuffer
	so.max, se.max = 16<<20, 1<<20
	derr := Demux(h, &so, &se)
	st, ierr := c.ExecInspect(context.Background(), id)
	if ierr != nil {
		return so.String(), se.String(), -1, ierr
	}
	if ctx.Err() != nil {
		return so.String(), se.String(), -1, ctx.Err()
	}
	if derr != nil && !errors.Is(derr, io.EOF) {
		return so.String(), se.String(), st.ExitCode, derr
	}
	return so.String(), se.String(), st.ExitCode, nil
}

type limitedBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room > 0 {
		if len(p) > room {
			b.Buffer.Write(p[:room])
		} else {
			b.Buffer.Write(p)
		}
	}
	return len(p), nil
}

// Demux splits Docker's multiplexed stdout/stderr stream.
func Demux(r io.Reader, stdout, stderr io.Writer) error {
	var hdr [8]byte
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if err == io.EOF || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		n := int64(binary.BigEndian.Uint32(hdr[4:]))
		var w io.Writer = stdout
		if hdr[0] == 2 {
			w = stderr
		}
		if _, err := io.CopyN(w, r, n); err != nil {
			return err
		}
	}
}

// Events opens the Docker event stream (newline-delimited JSON).
func (c *Client) Events(ctx context.Context, filters map[string][]string) (io.ReadCloser, error) {
	q := url.Values{}
	if len(filters) > 0 {
		b, _ := json.Marshal(filters)
		q.Set("filters", string(b))
	}
	// The event stream is long-lived: use a client without idle timeouts.
	resp, err := c.raw(ctx, "GET", "/events", q, nil, "")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// WithPIDFile wraps cmd so its PID is recorded in pidFile inside the
// container; Docker has no API to signal an exec process.
func WithPIDFile(pidFile string, cmd []string) []string {
	return append([]string{"sh", "-c", `echo $$ > "$0"; exec "$@"`, pidFile}, cmd...)
}

// KillByPIDFile terminates a process started with WithPIDFile: SIGTERM, then
// SIGKILL after five seconds.
func (c *Client) KillByPIDFile(ctx context.Context, container, pidFile string) error {
	script := `pid=$(cat "$0" 2>/dev/null) || exit 0; kill -TERM "$pid" 2>/dev/null; for i in 1 2 3 4 5; do kill -0 "$pid" 2>/dev/null || { rm -f "$0"; exit 0; }; sleep 1; done; kill -KILL "$pid" 2>/dev/null; rm -f "$0"`
	_, _, _, err := c.Run(ctx, container, []string{"sh", "-c", script, pidFile}, "", nil, nil)
	return err
}
