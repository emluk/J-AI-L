package storage

import (
	"encoding/json"
	"fmt"
	"time"
)

type Environment struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Kind      string          `json:"kind"`
	Config    json.RawMessage `json:"config"`
	LastSeq   uint64          `json:"lastSeq"`
	CreatedAt time.Time       `json:"createdAt"`
}

func (s *Store) PutEnvironment(e *Environment) error {
	t := now()
	_, err := s.db.Exec(`INSERT INTO environments(id,name,kind,config,created_at,updated_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, kind=excluded.kind, config=excluded.config, updated_at=excluded.updated_at`,
		e.ID, e.Name, e.Kind, string(e.Config), t, t)
	return err
}

func (s *Store) Environments() ([]Environment, error) {
	rows, err := s.db.Query(`SELECT id,name,kind,config,last_seq,created_at FROM environments ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Environment{}
	for rows.Next() {
		var e Environment
		var cfg string
		var c int64
		if err := rows.Scan(&e.ID, &e.Name, &e.Kind, &cfg, &e.LastSeq, &c); err != nil {
			return nil, err
		}
		e.Config, e.CreatedAt = json.RawMessage(cfg), ms(c)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) Environment(id string) (*Environment, error) {
	envs, err := s.Environments()
	if err != nil {
		return nil, err
	}
	for _, e := range envs {
		if e.ID == id {
			return &e, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Store) DeleteEnvironment(id string) error {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM workspaces WHERE environment_id=?`, id).Scan(&n)
	if n > 0 {
		return fmt.Errorf("environment still has %d workspaces", n)
	}
	_, err := s.db.Exec(`DELETE FROM environments WHERE id=?`, id)
	s.db.Exec(`DELETE FROM events WHERE environment_id=?`, id)
	return err
}

func (s *Store) SetLastSeq(env string, seq uint64) error {
	_, err := s.db.Exec(`UPDATE environments SET last_seq=? WHERE id=? AND last_seq<?`, seq, env, seq)
	return err
}

// ResetLastSeq is used when a worker reports a lower sequence than stored
// (e.g. its state was wiped).
func (s *Store) ResetLastSeq(env string, seq uint64) error {
	_, err := s.db.Exec(`UPDATE environments SET last_seq=? WHERE id=?`, seq, env)
	return err
}
