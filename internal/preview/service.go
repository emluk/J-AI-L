package preview

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentws/internal/docker"
	"agentws/internal/eventlog"
	"agentws/internal/rpc"
	"agentws/internal/workspace"
	"agentws/pkg/protocol"
)

// Development previews are the published ports of workspace containers,
// discovered from Docker's actual state. Exposure beyond loopback is done by
// worker-side forwarders on the addresses of a scope the user approved (LAN,
// VPN or both); the container itself only ever needs to publish on 127.0.0.1.

// Workspaces is what previews need from the workspace layer.
type Workspaces interface {
	IDs() []string
	Spec(id string) (*protocol.WorkspaceSpec, error)
	RequireDocker(ctx context.Context) error
	Containers(ctx context.Context, id string) ([]docker.ContainerSummary, error)
}

type Service struct {
	ws       Workspaces
	events   eventlog.Emitter
	stateDir string

	mu         sync.Mutex
	snapshot   map[string]map[string]protocol.Preview // ws -> id -> preview
	intents    map[string]*exposeIntent               // preview id -> intent
	forwarders map[string]*listeners                  // preview id -> active listeners
}

// New creates the preview service and restores persisted exposure intents.
func New(ws Workspaces, events eventlog.Emitter, stateDir string) *Service {
	s := &Service{ws: ws, events: events, stateDir: stateDir}
	s.loadIntents()
	return s
}

type exposeIntent struct {
	protocol.ExposeParams
	Since time.Time `json:"since"`
}

// listeners are the forwarders of one exposure, one per address in scope.
type listeners struct {
	port int
	by   map[netip.Addr]*Forwarder
}

func (l *listeners) close() {
	for a, f := range l.by {
		f.Close()
		delete(l.by, a)
	}
}

func (s *Service) closeLocked(id string) {
	if l := s.forwarders[id]; l != nil {
		l.close()
		delete(s.forwarders, id)
	}
}

var serviceChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func previewID(ws, service string, port int, proto string) string {
	return fmt.Sprintf("%s:%s:%d-%s", ws, serviceChars.ReplaceAllString(service, "_"), port, proto)
}

var adminImages = regexp.MustCompile(`pgadmin|adminer|phpmyadmin|portainer|mongo-express|redis-commander|redisinsight|kibana|grafana|traefik|keycloak|vault|consul|rabbitmq:.*management`)

func sensitive(role, image string) bool {
	return role == "database" || adminImages.MatchString(strings.ToLower(image))
}

func (s *Service) intentsPath() string { return filepath.Join(s.stateDir, "exposures.json") }

func (s *Service) loadIntents() {
	s.intents = map[string]*exposeIntent{}
	s.forwarders = map[string]*listeners{}
	s.snapshot = map[string]map[string]protocol.Preview{}
	b, err := os.ReadFile(s.intentsPath())
	if err != nil {
		return
	}
	var list []*exposeIntent
	if json.Unmarshal(b, &list) == nil {
		for _, i := range list {
			if protocol.ValidID(i.PreviewID) && protocol.ExposureScopes[i.Mode] {
				s.intents[i.PreviewID] = i
			}
		}
	}
}

func (s *Service) saveIntentsLocked() error {
	list := make([]*exposeIntent, 0, len(s.intents))
	for _, i := range s.intents {
		list = append(list, i)
	}
	sort.Slice(list, func(a, b int) bool { return list[a].PreviewID < list[b].PreviewID })
	b, _ := json.MarshalIndent(list, "", "  ")
	return os.WriteFile(s.intentsPath(), b, 0o600)
}

// discover lists the previews of one workspace from Docker state.
func (s *Service) discover(ctx context.Context, ws string) (map[string]protocol.Preview, error) {
	cs, err := s.ws.Containers(ctx, ws)
	if err != nil {
		return nil, err
	}
	out := map[string]protocol.Preview{}
	for _, c := range cs {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		service := c.Labels["com.docker.compose.service"]
		if service == "" {
			service = name
		}
		role := workspace.RoleOf(ws, name, c.Image, c.Labels)
		for _, p := range c.Ports {
			if p.PublicPort == 0 {
				continue
			}
			ip := p.IP
			all := ip == "" || ip == "0.0.0.0" || ip == "::"
			if all && strings.Contains(ip, ":") {
				continue // the IPv6 twin of an all-interfaces binding
			}
			id := previewID(ws, service, p.PrivatePort, p.Type)
			if _, dup := out[id]; dup {
				continue
			}
			pv := protocol.Preview{ID: id, WorkspaceID: ws, Service: service, ContainerID: c.ID, ContainerName: name, Image: c.Image,
				Role: role, Protocol: p.Type, InternalPort: p.PrivatePort, HostIP: ip, HostPort: p.PublicPort,
				Running: c.State == "running", AllInterfaces: all, Sensitive: sensitive(role, c.Image)}
			pv.URL = "http://" + net.JoinHostPort(probeHost(ip), strconv.Itoa(p.PublicPort))
			out[id] = pv
		}
	}
	return out, nil
}

func probeHost(ip string) string {
	if ip == "" || ip == "0.0.0.0" {
		return "127.0.0.1"
	}
	if ip == "::" {
		return "::1"
	}
	return ip
}

// probe checks readiness, separately from the container running state.
func probe(pv *protocol.Preview) {
	if !pv.Running {
		pv.Ready, pv.ReadyDetail = false, "container not running"
		return
	}
	if pv.Protocol != "tcp" {
		pv.Ready, pv.ReadyDetail = true, pv.Protocol
		return
	}
	addr := net.JoinHostPort(probeHost(pv.HostIP), strconv.Itoa(pv.HostPort))
	c, err := net.DialTimeout("tcp", addr, 800*time.Millisecond)
	if err != nil {
		pv.Ready, pv.ReadyDetail = false, "not accepting connections"
		return
	}
	defer c.Close()
	if pv.Sensitive {
		pv.Ready, pv.ReadyDetail = true, "TCP open"
		return
	}
	c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	fmt.Fprintf(c, "HEAD / HTTP/1.0\r\nHost: localhost\r\nUser-Agent: agent-workspace-probe\r\n\r\n")
	line, _ := bufio.NewReader(c).ReadString('\n')
	if strings.HasPrefix(line, "HTTP/") {
		f := strings.Fields(line)
		pv.Protocol, pv.Ready, pv.ReadyDetail = "http", true, "HTTP "+strings.Join(f[1:], " ")
		return
	}
	pv.Ready, pv.ReadyDetail = true, "TCP open"
}

// Run reconciles previews and exposures periodically until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			for id := range s.forwarders {
				s.closeLocked(id)
			}
			s.mu.Unlock()
			return
		case <-t.C:
			s.reconcileAll(ctx)
		}
	}
}

func (s *Service) reconcileAll(ctx context.Context) {
	if s.ws.RequireDocker(ctx) != nil {
		return
	}
	for _, id := range s.ws.IDs() {
		s.reconcile(ctx, id)
	}
}

// reconcile refreshes one workspace and emits preview events for changes.
func (s *Service) reconcile(ctx context.Context, ws string) map[string]protocol.Preview {
	cur, err := s.discover(ctx, ws)
	if err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.snapshot[ws]
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for id, pv := range cur {
		wg.Add(1)
		go func(id string, pv protocol.Preview) {
			defer wg.Done()
			probe(&pv)
			mu.Lock()
			cur[id] = pv
			mu.Unlock()
		}(id, pv)
	}
	wg.Wait()
	ifaces, _ := Interfaces()

	s.mu.Lock()
	for id, pv := range cur {
		if in := s.intents[id]; in != nil {
			pv.Exposure = s.applyIntentLocked(in, pv, ifaces)
			cur[id] = pv
		}
	}
	// Intents whose preview disappeared keep their listener in "waiting".
	prev := s.snapshot[ws]
	s.snapshot[ws] = cur
	s.mu.Unlock()

	for id, pv := range cur {
		old, existed := prev[id]
		switch {
		case !existed:
			s.events.Emit(ws, "", protocol.PreviewCreated, pv)
		case changed(old, pv):
			if pv.Exposure != nil && pv.Exposure.Status == "failed" && (old.Exposure == nil || old.Exposure.Status != "failed" || old.Exposure.Error != pv.Exposure.Error) {
				s.events.Emit(ws, "", protocol.PreviewFailed, pv)
			} else if old.Running && !pv.Running {
				s.events.Emit(ws, "", protocol.PreviewStopped, pv)
			} else {
				s.events.Emit(ws, "", protocol.PreviewUpdated, pv)
			}
		}
	}
	for id, pv := range prev {
		if _, ok := cur[id]; !ok {
			pv.Running, pv.Ready = false, false
			s.events.Emit(ws, "", protocol.PreviewStopped, pv)
		}
	}
	return cur
}

func changed(a, b protocol.Preview) bool {
	a.ReadyDetail, b.ReadyDetail = "", ""
	return !reflect.DeepEqual(a, b)
}

// applyIntentLocked makes the listeners match the intent's scope right now:
// addresses that appeared (a VPN connected, a new Wi-Fi) get a listener,
// addresses that went away lose theirs.
func (s *Service) applyIntentLocked(in *exposeIntent, pv protocol.Preview, ifaces []Interface) *protocol.Exposure {
	ex := &protocol.Exposure{Mode: in.Mode, Port: in.Port, Since: in.Since, Endpoints: []protocol.Endpoint{}}
	want := map[netip.Addr]ScopedAddr{}
	for _, sa := range ScopeAddresses(ifaces, in.Mode) {
		want[sa.Addr] = sa
	}
	l := s.forwarders[in.PreviewID]
	if l == nil || l.port != in.Port {
		if l != nil {
			l.close()
		}
		l = &listeners{port: in.Port, by: map[netip.Addr]*Forwarder{}}
		s.forwarders[in.PreviewID] = l
	}
	for a, f := range l.by {
		if _, ok := want[a]; !ok {
			f.Close()
			delete(l.by, a)
		}
	}
	scheme := "http"
	if pv.Protocol != "http" && pv.Protocol != "tcp" {
		scheme = pv.Protocol
	}
	var failures []string
	addrs := make([]netip.Addr, 0, len(want))
	for a := range want {
		addrs = append(addrs, a)
	}
	sort.Slice(addrs, func(i, j int) bool { return addrs[i].Less(addrs[j]) })
	for _, a := range addrs {
		sa := want[a]
		if l.by[a] == nil {
			id, ws := in.PreviewID, in.WorkspaceID
			f, err := Listen(a, in.Port, func() (string, error) { return s.previewTarget(ws, id) })
			if err != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", a, err))
				continue
			}
			l.by[a] = f
		}
		ex.Endpoints = append(ex.Endpoints, protocol.Endpoint{Address: a.String(), Class: sa.Class, Label: sa.Label,
			URL: scheme + "://" + net.JoinHostPort(a.String(), strconv.Itoa(in.Port))})
	}
	// Prefer a VPN address for the shared URL/QR code: it also works away from
	// the local network. Among equals prefer IPv4, which every phone can reach.
	best := -1
	for i, e := range ex.Endpoints {
		if best < 0 || rank(e) < rank(ex.Endpoints[best]) {
			best = i
		}
	}
	if best >= 0 {
		ex.URL = ex.Endpoints[best].URL
	}
	switch {
	case len(ex.Endpoints) == 0 && len(failures) > 0:
		ex.Status, ex.Error = "failed", strings.Join(failures, "; ")
	case len(ex.Endpoints) == 0:
		ex.Status, ex.Error = "waiting", ErrNoNetwork.Error()
	case !pv.Running:
		ex.Status, ex.Error = "waiting", "service not running"
	default:
		ex.Status = "listening"
		if len(failures) > 0 {
			ex.Error = "not on " + strings.Join(failures, "; ")
		}
	}
	return ex
}

func rank(e protocol.Endpoint) int {
	r := 0
	if e.Class != "vpn" {
		r += 2
	}
	if strings.Contains(e.Address, ":") {
		r++
	}
	return r
}

func (s *Service) previewTarget(ws, id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pv, ok := s.snapshot[ws][id]
	if !ok || !pv.Running {
		return "", fmt.Errorf("preview not running")
	}
	return net.JoinHostPort(probeHost(pv.HostIP), strconv.Itoa(pv.HostPort)), nil
}

// ---- RPC handlers -------------------------------------------------------------

func (s *Service) List(ctx context.Context, ws string) ([]protocol.Preview, error) {
	if _, err := s.ws.Spec(ws); err != nil {
		return nil, err
	}
	if err := s.ws.RequireDocker(ctx); err != nil {
		return nil, err
	}
	cur := s.reconcile(ctx, ws)
	out := make([]protocol.Preview, 0, len(cur))
	for _, pv := range cur {
		out = append(out, pv)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Service != out[j].Service {
			return out[i].Service < out[j].Service
		}
		return out[i].InternalPort < out[j].InternalPort
	})
	return out, nil
}

func (s *Service) Expose(ctx context.Context, p protocol.ExposeParams) (*protocol.Preview, error) {
	if _, err := s.ws.Spec(p.WorkspaceID); err != nil {
		return nil, err
	}
	if err := s.ws.RequireDocker(ctx); err != nil {
		return nil, err
	}
	cur := s.reconcile(ctx, p.WorkspaceID)
	pv, ok := cur[p.PreviewID]
	if !ok {
		return nil, protocol.NewError(protocol.ErrNotFound, "preview not found")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Mode == "local" {
		delete(s.intents, p.PreviewID)
		s.closeLocked(p.PreviewID)
		pv.Exposure = nil
		s.saveIntentsLocked()
		s.snapshot[p.WorkspaceID][p.PreviewID] = pv
		s.events.Emit(p.WorkspaceID, "", protocol.PreviewUpdated, pv)
		return &pv, nil
	}
	if !protocol.ExposureScopes[p.Mode] {
		return nil, protocol.NewError(protocol.ErrBadRequest, "mode must be local, private, lan or vpn")
	}
	if pv.Sensitive && !p.AllowSensitive {
		return nil, protocol.NewError(protocol.ErrForbidden, "databases and admin services are not exposed unless explicitly confirmed")
	}
	if pv.Protocol == "udp" {
		return nil, protocol.NewError(protocol.ErrUnsupported, "UDP previews cannot be exposed")
	}
	ifaces, err := Interfaces()
	if err != nil {
		return nil, err
	}
	if p.Port == 0 {
		p.Port = pv.HostPort
	}
	if p.Port < 1024 || p.Port > 65535 {
		return nil, protocol.NewError(protocol.ErrBadRequest, "port must be between 1024 and 65535")
	}
	// The port must be free on every address in scope (except where this
	// preview already listens on it).
	var ours map[netip.Addr]*Forwarder
	if l := s.forwarders[p.PreviewID]; l != nil && l.port == p.Port {
		ours = l.by
	}
	addrs := ScopeAddresses(ifaces, p.Mode)
	free := func(port int) bool {
		for _, sa := range addrs {
			if (port != p.Port || ours[sa.Addr] == nil) && !PortFree(sa.Addr, port) {
				return false
			}
		}
		return true
	}
	if !free(p.Port) {
		return nil, &protocol.RPCError{Code: protocol.ErrConflict, Message: fmt.Sprintf("port %d is already in use on this computer", p.Port),
			Hint: fmt.Sprintf("suggested free port: %d", SuggestPort(p.Port, free))}
	}
	in := &exposeIntent{ExposeParams: p, Since: time.Now().UTC()}
	s.intents[p.PreviewID] = in
	s.saveIntentsLocked()
	pv.Exposure = s.applyIntentLocked(in, pv, ifaces)
	s.snapshot[p.WorkspaceID][p.PreviewID] = pv
	if pv.Exposure.Status == "failed" {
		s.events.Emit(p.WorkspaceID, "", protocol.PreviewFailed, pv)
	} else {
		s.events.Emit(p.WorkspaceID, "", protocol.PreviewUpdated, pv)
	}
	return &pv, nil
}

func (s *Service) NetInterfaces() ([]protocol.NetInterface, error) {
	ifs, err := Interfaces()
	if err != nil {
		return nil, err
	}
	out := []protocol.NetInterface{}
	for _, it := range ifs {
		if it.Class == "container" {
			continue
		}
		ni := protocol.NetInterface{Name: it.Name, Class: it.Class, Kind: it.Kind, Up: it.Up, Label: it.Label(), Addresses: []string{}}
		for _, a := range it.Addresses {
			ni.Addresses = append(ni.Addresses, a.String())
		}
		out = append(out, ni)
	}
	return out, nil
}

// CheckPort reports whether a port is free on every address of a scope.
func (s *Service) CheckPort(p protocol.PortCheckParams) (*protocol.PortCheck, error) {
	if !protocol.ExposureScopes[p.Mode] {
		return nil, protocol.NewError(protocol.ErrBadRequest, "mode must be private, lan or vpn")
	}
	ifaces, err := Interfaces()
	if err != nil {
		return nil, err
	}
	addrs := ScopeAddresses(ifaces, p.Mode)
	free := func(port int) bool {
		for _, sa := range addrs {
			if !PortFree(sa.Addr, port) {
				return false
			}
		}
		return true
	}
	return &protocol.PortCheck{Available: p.Port >= 1024 && free(p.Port), Suggestion: SuggestPort(p.Port, free)}, nil
}

// diagnosePreview checks readiness, the binding and — for the MVP acceptance
// criterion — that a loopback-only preview is not reachable via LAN/VPN
// addresses of this host.
func (s *Service) Diagnose(ctx context.Context, p protocol.PreviewRef) ([]protocol.CheckResult, error) {
	pvs, err := s.List(ctx, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	var pv *protocol.Preview
	for i := range pvs {
		if pvs[i].ID == p.PreviewID {
			pv = &pvs[i]
		}
	}
	if pv == nil {
		return nil, protocol.NewError(protocol.ErrNotFound, "preview not found")
	}
	var out []protocol.CheckResult
	add := func(id, title, status, detail string) {
		out = append(out, protocol.CheckResult{ID: id, Title: title, Status: status, Detail: detail})
	}
	if pv.Running {
		add("running", "Container running", "pass", pv.ContainerName)
	} else {
		add("running", "Container running", "fail", pv.ContainerName+" is not running")
	}
	if pv.Ready {
		add("ready", "Service responding", "pass", pv.ReadyDetail)
	} else {
		add("ready", "Service responding", "fail", pv.ReadyDetail+" — is the app listening on 0.0.0.0 inside the container?")
	}
	if pv.AllInterfaces {
		add("binding", "Published on loopback only", "warn",
			fmt.Sprintf("The container publishes port %d on all interfaces. Publish it as 127.0.0.1:%d:%d and expose it from the preview panel instead.", pv.HostPort, pv.HostPort, pv.InternalPort))
	} else {
		add("binding", "Published on loopback only", "pass", net.JoinHostPort(pv.HostIP, strconv.Itoa(pv.HostPort)))
	}
	ifaces, _ := Interfaces()
	exposed := map[string]bool{}
	if pv.Exposure != nil {
		for _, e := range pv.Exposure.Endpoints {
			exposed[e.Address] = true
		}
	}
	for _, it := range ifaces {
		if it.Class != "lan" && it.Class != "vpn" {
			continue
		}
		for _, a := range it.Addresses {
			if exposed[a.String()] && pv.Exposure.Port == pv.HostPort {
				continue
			}
			target := net.JoinHostPort(a.String(), strconv.Itoa(pv.HostPort))
			c, err := net.DialTimeout("tcp", target, 400*time.Millisecond)
			if err == nil {
				c.Close()
				add("unreachable."+it.Name, "Not reachable via "+it.Label(), "fail", "Port "+strconv.Itoa(pv.HostPort)+" answers on "+a.String()+" although it was not exposed there.")
			} else {
				add("unreachable."+it.Name, "Not reachable via "+it.Label(), "pass", a.String()+":"+strconv.Itoa(pv.HostPort)+" refused (checked from this host)")
			}
		}
	}
	if ex := pv.Exposure; ex != nil {
		for _, e := range ex.Endpoints {
			c, err := net.DialTimeout("tcp", net.JoinHostPort(e.Address, strconv.Itoa(ex.Port)), time.Second)
			if err == nil {
				c.Close()
				add("exposure."+e.Address, "Shared via "+e.Label, "pass", e.URL+" accepts connections on this host")
			} else {
				add("exposure."+e.Address, "Shared via "+e.Label, "fail", err.Error())
			}
		}
		if ex.Status != "listening" {
			add("exposure", "Sharing", "fail", ex.Status+": "+ex.Error)
		}
		hint := "On the same network: Wi-Fi client isolation (guest networks) blocks this. Through a VPN: the phone's VPN client must be connected and your VPN's access policy must allow it to reach this host."
		switch ex.Mode {
		case "lan":
			hint = "The phone must be on the same network; Wi-Fi client isolation (guest networks) blocks this."
		case "vpn":
			hint = "The phone's VPN client must be connected and your VPN's access policy must allow it to reach this host."
		}
		add("phone", "Phone access", "info", hint+" A host firewall must allow inbound TCP "+strconv.Itoa(ex.Port)+". Previews are unauthenticated: anyone who can reach the address can use them.")
	}
	return out, nil
}

// Register exposes preview operations.
func (s *Service) Register(r *rpc.Router) {
	rpc.Handle(r, protocol.MPreviewList, func(ctx context.Context, p protocol.WorkspaceRef) (any, error) { return s.List(ctx, p.WorkspaceID) })
	rpc.Handle(r, protocol.MPreviewExpose, func(ctx context.Context, p protocol.ExposeParams) (any, error) { return s.Expose(ctx, p) })
	rpc.Handle(r, protocol.MPreviewInterfaces, func(_ context.Context, _ rpc.Empty) (any, error) { return s.NetInterfaces() })
	rpc.Handle(r, protocol.MPreviewCheckPort, func(_ context.Context, p protocol.PortCheckParams) (any, error) { return s.CheckPort(p) })
	rpc.Handle(r, protocol.MPreviewDiagnose, func(ctx context.Context, p protocol.PreviewRef) (any, error) { return s.Diagnose(ctx, p) })
}
