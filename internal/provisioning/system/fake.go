package system

import (
	"context"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
)

// Fake is an in-memory System for tests. Commands are answered by handlers
// matched on the command line prefix; every command is recorded.
type Fake struct {
	mu       sync.Mutex
	Users    map[string]*User
	Groups   map[string]int
	Members  map[string][]string // user -> groups
	Files    map[string][]byte
	Infos    map[string]*FileInfo
	Programs map[string]bool
	Handlers map[string]func(c Command) (Output, error)
	Ran      []string
	Root     bool
	GOOS     string
	GOARCH   string
}

func NewFake() *Fake {
	return &Fake{Users: map[string]*User{}, Groups: map[string]int{}, Members: map[string][]string{}, Files: map[string][]byte{},
		Infos: map[string]*FileInfo{}, Programs: map[string]bool{}, Handlers: map[string]func(Command) (Output, error){},
		Root: true, GOOS: "linux", GOARCH: "amd64"}
}

func (f *Fake) OS() string   { return f.GOOS }
func (f *Fake) Arch() string { return f.GOARCH }
func (f *Fake) IsRoot() bool { return f.Root }

func (f *Fake) Run(_ context.Context, c Command) (Output, error) {
	line := c.String()
	if c.User != "" {
		line = "[" + c.User + "] " + line
	}
	f.mu.Lock()
	f.Ran = append(f.Ran, line)
	keys := make([]string, 0, len(f.Handlers))
	for k := range f.Handlers {
		keys = append(keys, k)
	}
	f.mu.Unlock()
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		if strings.HasPrefix(line, k) {
			return f.Handlers[k](c)
		}
	}
	return Output{}, nil
}

// Ran reports whether a command line with the prefix was executed.
func (f *Fake) DidRun(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.Ran {
		if strings.HasPrefix(r, prefix) {
			return true
		}
	}
	return false
}

func (f *Fake) LookupUser(name string) (*User, error) {
	if u, ok := f.Users[name]; ok {
		return u, nil
	}
	return nil, ErrNotFound
}

func (f *Fake) LookupGroup(name string) (int, error) {
	if g, ok := f.Groups[name]; ok {
		return g, nil
	}
	return 0, ErrNotFound
}

func (f *Fake) UserGroups(name string) ([]string, error) { return f.Members[name], nil }

func (f *Fake) ReadFile(p string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, ok := f.Files[p]; ok {
		return b, nil
	}
	return nil, ErrNotFound
}

func (f *Fake) WriteFile(p string, data []byte, perm fs.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Files[p] = append([]byte(nil), data...)
	f.Infos[p] = &FileInfo{Mode: perm}
	return nil
}

func (f *Fake) Stat(p string) (*FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i, ok := f.Infos[p]; ok {
		return i, nil
	}
	return nil, ErrNotFound
}

func (f *Fake) MkdirAll(p string, perm fs.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Infos[p]; !ok {
		f.Infos[p] = &FileInfo{Mode: fs.ModeDir | perm, IsDir: true}
	}
	return nil
}

func (f *Fake) Chmod(p string, perm fs.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i, ok := f.Infos[p]
	if !ok {
		return fmt.Errorf("%s: %w", p, ErrNotFound)
	}
	i.Mode = i.Mode&fs.ModeType | perm
	return nil
}

func (f *Fake) Chown(p string, uid, gid int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i, ok := f.Infos[p]; ok {
		i.UID, i.GID = uid, gid
	}
	return nil
}

func (f *Fake) Remove(p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Files, p)
	delete(f.Infos, p)
	return nil
}

func (f *Fake) LookPath(name string) (string, error) {
	if f.Programs[name] {
		return "/usr/bin/" + name, nil
	}
	return "", fmt.Errorf("%s: %w", name, ErrNotFound)
}
