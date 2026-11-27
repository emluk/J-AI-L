// Package state persists the provisioning journal: which steps completed and
// which resources the application created (and may later remove) versus
// pre-existing resources it adopted (and must never remove).
package state

import (
	"encoding/json"
	"errors"
	"sync"
	"time"

	"agentws/internal/provisioning/system"
)

const DefaultPath = "/var/lib/agent-workspace/provisioning.json"

type Entry struct {
	Step        string    `json:"step"`
	Done        bool      `json:"done"`
	Created     bool      `json:"created"`     // application-owned
	Preexisting bool      `json:"preexisting"` // adopted; never removed
	Resources   []string  `json:"resources,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type Journal struct {
	Version  int               `json:"version"`
	Platform string            `json:"platform"`
	Entries  map[string]*Entry `json:"entries"`
	Order    []string          `json:"order"` // completion order (for reverse uninstall)

	mu   sync.Mutex
	path string
	sys  system.System
}

func Load(sys system.System, path string) (*Journal, error) {
	j := &Journal{Version: 1, Entries: map[string]*Entry{}, path: path, sys: sys}
	b, err := sys.ReadFile(path)
	if errors.Is(err, system.ErrNotFound) {
		return j, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, j); err != nil {
		return nil, err
	}
	if j.Entries == nil {
		j.Entries = map[string]*Entry{}
	}
	return j, nil
}

func (j *Journal) Get(step string) *Entry {
	j.mu.Lock()
	defer j.mu.Unlock()
	if e, ok := j.Entries[step]; ok {
		cp := *e
		return &cp
	}
	return nil
}

// Record stores a step outcome. Created/Preexisting are sticky: once a
// resource was recorded as pre-existing it stays so on later runs.
func (j *Journal) Record(e Entry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if old, ok := j.Entries[e.Step]; ok {
		e.Created = e.Created || old.Created
		e.Preexisting = old.Preexisting && !old.Created
		if len(e.Resources) == 0 {
			e.Resources = old.Resources
		}
	} else {
		j.Order = append(j.Order, e.Step)
	}
	e.UpdatedAt = time.Now().UTC()
	j.Entries[e.Step] = &e
	return j.saveLocked()
}

func (j *Journal) Forget(step string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.Entries, step)
	for i, s := range j.Order {
		if s == step {
			j.Order = append(j.Order[:i], j.Order[i+1:]...)
			break
		}
	}
	return j.saveLocked()
}

// Reverse returns completed steps, most recent first.
func (j *Journal) Reverse() []Entry {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := []Entry{}
	for i := len(j.Order) - 1; i >= 0; i-- {
		if e := j.Entries[j.Order[i]]; e != nil {
			out = append(out, *e)
		}
	}
	return out
}

func (j *Journal) saveLocked() error {
	if j.path == "" {
		return nil
	}
	b, _ := json.MarshalIndent(j, "", "  ")
	return j.sys.WriteFile(j.path, b, 0o600)
}
