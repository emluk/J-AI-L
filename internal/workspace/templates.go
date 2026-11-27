package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"agentws/images"
	"agentws/pkg/protocol"
)

var (
	templateName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	imageTag     = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*(:[A-Za-z0-9._-]+)?$`)
	imageRef     = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@-]{0,254}$`)
)

func (m *Manager) customDir(name string) string { return filepath.Join(m.cfg.State, "templates", name) }

func loadTemplate(fsys fs.FS, dir string, builtin bool) (*protocol.Template, error) {
	b, err := fs.ReadFile(fsys, path.Join(dir, "template.json"))
	if err != nil {
		return nil, err
	}
	var t protocol.Template
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, fmt.Errorf("template %s: %w", dir, err)
	}
	df, err := fs.ReadFile(fsys, path.Join(dir, "Dockerfile"))
	if err != nil {
		return nil, err
	}
	t.Dockerfile, t.Builtin = string(df), builtin
	return &t, nil
}

// Template returns a builtin (embedded) or custom template.
func (m *Manager) Template(name string) (*protocol.Template, error) {
	if !templateName.MatchString(name) {
		return nil, protocol.NewError(protocol.ErrBadRequest, "invalid template name")
	}
	if t, err := loadTemplate(images.FS, name, true); err == nil {
		return t, nil
	}
	if t, err := loadTemplate(os.DirFS(m.customDir(name)), ".", false); err == nil {
		return t, nil
	}
	return nil, protocol.Errorf(protocol.ErrNotFound, "template %q not found", name)
}

func (m *Manager) Templates(ctx context.Context) ([]protocol.Template, error) {
	names := map[string]bool{}
	if ents, err := fs.ReadDir(images.FS, "."); err == nil {
		for _, e := range ents {
			names[e.Name()] = e.IsDir()
		}
	}
	if ents, err := os.ReadDir(filepath.Join(m.cfg.State, "templates")); err == nil {
		for _, e := range ents {
			names[e.Name()] = e.IsDir()
		}
	}
	dockerOK := m.RequireDocker(ctx) == nil
	out := []protocol.Template{}
	for n, dir := range names {
		t, err := m.Template(n)
		if !dir || err != nil {
			continue
		}
		if dockerOK {
			t.Built, _ = m.dk.ImageExists(ctx, t.Image)
		}
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Builtin != out[j].Builtin {
			return out[i].Builtin
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// SaveTemplate creates or updates a custom template.
func (m *Manager) SaveTemplate(t protocol.Template) error {
	if !templateName.MatchString(t.Name) {
		return protocol.NewError(protocol.ErrBadRequest, "template name must match "+templateName.String())
	}
	if _, err := loadTemplate(images.FS, t.Name, true); err == nil {
		return protocol.NewError(protocol.ErrConflict, "builtin templates cannot be modified; save under a new name")
	}
	if strings.TrimSpace(t.Dockerfile) == "" || len(t.Dockerfile) > 256<<10 {
		return protocol.NewError(protocol.ErrBadRequest, "a Dockerfile is required")
	}
	if t.Image == "" {
		t.Image = "agentws-custom/" + t.Name + ":latest"
	}
	if !imageTag.MatchString(t.Image) {
		return protocol.NewError(protocol.ErrBadRequest, "invalid image name")
	}
	for k := range t.Env {
		if !envKeyPattern.MatchString(k) {
			return protocol.NewError(protocol.ErrBadRequest, "invalid environment variable name "+k)
		}
	}
	for _, d := range t.Persistent {
		if !strings.HasPrefix(d, "/") || strings.Contains(d, "..") {
			return protocol.NewError(protocol.ErrBadRequest, "persistent directories must be absolute paths")
		}
	}
	dir := m.customDir(t.Name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	df := t.Dockerfile
	t.Dockerfile, t.Builtin, t.Built = "", false, false
	meta, _ := json.MarshalIndent(t, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "template.json"), meta, 0o640); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(df), 0o640)
}

// BuildTemplate builds a template image and any missing dependency.
func (m *Manager) BuildTemplate(ctx context.Context, name string, noCache bool) error {
	t, err := m.Template(name)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if ch, busy := m.building[name]; busy {
		m.mu.Unlock()
		select {
		case <-ch:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ch := make(chan struct{})
	m.building[name] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.building, name)
		m.mu.Unlock()
		close(ch)
	}()
	if t.DependsOn != "" {
		dep, err := m.Template(t.DependsOn)
		if err != nil {
			return err
		}
		if ok, _ := m.dk.ImageExists(ctx, dep.Image); !ok || noCache {
			if err := m.BuildTemplate(ctx, dep.Name, noCache); err != nil {
				return fmt.Errorf("building dependency %s: %w", dep.Name, err)
			}
		}
	}
	channel := "build:" + name
	m.progress(channel, "Building "+t.Image+" ...")
	start := time.Now()
	err = m.dk.ImageBuild(ctx, t.Image, map[string][]byte{"Dockerfile": []byte(t.Dockerfile)}, nil, noCache,
		func(line string) { m.progress(channel, line) })
	if err != nil {
		m.progress(channel, "Build failed: "+err.Error())
		return err
	}
	m.progress(channel, fmt.Sprintf("Built %s in %s", t.Image, time.Since(start).Round(time.Second)))
	return nil
}

// BuildTemplateAsync starts a build in the background; failures are emitted as events.
func (m *Manager) BuildTemplateAsync(name string, noCache bool) error {
	if err := m.RequireDocker(context.Background()); err != nil {
		return err
	}
	if _, err := m.Template(name); err != nil {
		return err
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		if err := m.BuildTemplate(ctx, name, noCache); err != nil {
			m.events.Emit("", "", protocol.Error, protocol.ErrorPayload{Code: "build_failed", Kind: protocol.FailureContainer,
				Message: "Building template " + name + " failed", Detail: err.Error()})
		}
	}()
	return nil
}

func (m *Manager) PullImage(ref string) error {
	if !imageRef.MatchString(ref) || strings.Contains(ref, "..") {
		return protocol.NewError(protocol.ErrBadRequest, "invalid image reference")
	}
	if err := m.RequireDocker(context.Background()); err != nil {
		return err
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		channel := "pull:" + ref
		if err := m.dk.ImagePull(ctx, ref, func(l string) { m.progress(channel, l) }); err != nil {
			m.progress(channel, "Pull failed: "+err.Error())
		} else {
			m.progress(channel, "Pulled "+ref)
		}
	}()
	return nil
}
