package storage

import (
	"agentws/pkg/protocol"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type Workspace struct {
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	EnvironmentID  string                 `json:"environmentId"`
	Template       string                 `json:"template"`
	AgentProfileID string                 `json:"agentProfileId"`
	AuthProfileID  string                 `json:"authProfileId"`
	ProjectDir     string                 `json:"projectDir"`
	NetworkID      string                 `json:"networkId"`
	Resources      protocol.Resources     `json:"resources"`
	Network        protocol.NetworkPolicy `json:"network"`
	AllowDocker    bool                   `json:"allowDocker"`
	Env            map[string]string      `json:"env"`
	Archived       bool                   `json:"archived"`
	CreatedAt      time.Time              `json:"createdAt"`
	UpdatedAt      time.Time              `json:"updatedAt"`
}

func (s *Store) PutWorkspace(w *Workspace) error {
	res, _ := json.Marshal(w.Resources)
	net, _ := json.Marshal(w.Network)
	if w.Env == nil {
		w.Env = map[string]string{}
	}
	env, _ := json.Marshal(w.Env)
	t := now()
	_, err := s.db.Exec(`INSERT INTO workspaces(id,name,environment_id,template,agent_profile_id,auth_profile_id,project_dir,network_id,resources,network,allow_docker,env,archived,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, template=excluded.template, agent_profile_id=excluded.agent_profile_id,
		auth_profile_id=excluded.auth_profile_id, project_dir=excluded.project_dir, network_id=excluded.network_id,
		resources=excluded.resources, network=excluded.network, allow_docker=excluded.allow_docker, env=excluded.env,
		archived=excluded.archived, updated_at=excluded.updated_at`,
		w.ID, w.Name, w.EnvironmentID, w.Template, w.AgentProfileID, w.AuthProfileID, w.ProjectDir, w.NetworkID,
		string(res), string(net), w.AllowDocker, string(env), w.Archived, t, t)
	return err
}

func scanWorkspace(sc interface{ Scan(...any) error }) (*Workspace, error) {
	var w Workspace
	var res, net, env string
	var c, u int64
	err := sc.Scan(&w.ID, &w.Name, &w.EnvironmentID, &w.Template, &w.AgentProfileID, &w.AuthProfileID, &w.ProjectDir, &w.NetworkID,
		&res, &net, &w.AllowDocker, &env, &w.Archived, &c, &u)
	if err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(res), &w.Resources)
	json.Unmarshal([]byte(net), &w.Network)
	json.Unmarshal([]byte(env), &w.Env)
	w.CreatedAt, w.UpdatedAt = ms(c), ms(u)
	return &w, nil
}

const wsCols = `id,name,environment_id,template,agent_profile_id,auth_profile_id,project_dir,network_id,resources,network,allow_docker,env,archived,created_at,updated_at`

func (s *Store) Workspaces() ([]Workspace, error) {
	rows, err := s.db.Query(`SELECT ` + wsCols + ` FROM workspaces ORDER BY archived, updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *w)
	}
	return out, rows.Err()
}

func (s *Store) Workspace(id string) (*Workspace, error) {
	w, err := scanWorkspace(s.db.QueryRow(`SELECT `+wsCols+` FROM workspaces WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return w, err
}

func (s *Store) DeleteWorkspace(id string) error {
	_, err := s.db.Exec(`DELETE FROM workspaces WHERE id=?`, id)
	s.db.Exec(`DELETE FROM events WHERE workspace_id=?`, id)
	return err
}
