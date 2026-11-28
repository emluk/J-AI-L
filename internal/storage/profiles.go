package storage

import (
	"database/sql"
	"errors"
	"time"
)

type AuthProfile struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Scope     string    `json:"scope"`
	Kind      string    `json:"kind"`
	CreatedAt time.Time `json:"createdAt"`
}

func (s *Store) PutAuthProfile(p *AuthProfile) error {
	_, err := s.db.Exec(`INSERT INTO authentication_profiles(id,name,scope,kind,created_at) VALUES(?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, kind=excluded.kind`, p.ID, p.Name, p.Scope, p.Kind, now())
	return err
}

func (s *Store) AuthProfiles() ([]AuthProfile, error) {
	rows, err := s.db.Query(`SELECT id,name,scope,kind,created_at FROM authentication_profiles ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuthProfile{}
	for rows.Next() {
		var p AuthProfile
		var c int64
		if err := rows.Scan(&p.ID, &p.Name, &p.Scope, &p.Kind, &c); err != nil {
			return nil, err
		}
		p.CreatedAt = ms(c)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) AuthProfile(id string) (*AuthProfile, error) {
	ps, err := s.AuthProfiles()
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		if p.ID == id {
			return &p, nil
		}
	}
	return nil, ErrNotFound
}

type AgentProfile struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Agent          string `json:"agent"`
	Model          string `json:"model"`
	PermissionMode string `json:"permissionMode"`
	Effort         string `json:"effort"` // empty = agent default
}

func (s *Store) PutAgentProfile(p *AgentProfile) error {
	_, err := s.db.Exec(`INSERT INTO agent_profiles(id,name,agent,model,permission_mode,effort,created_at) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, agent=excluded.agent, model=excluded.model, permission_mode=excluded.permission_mode, effort=excluded.effort`,
		p.ID, p.Name, p.Agent, p.Model, p.PermissionMode, p.Effort, now())
	return err
}

func (s *Store) AgentProfile(id string) (*AgentProfile, error) {
	var p AgentProfile
	err := s.db.QueryRow(`SELECT id,name,agent,model,permission_mode,effort FROM agent_profiles WHERE id=?`, id).
		Scan(&p.ID, &p.Name, &p.Agent, &p.Model, &p.PermissionMode, &p.Effort)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &p, err
}
