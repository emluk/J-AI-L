package storage

import (
	"database/sql"
	"errors"
	"time"
)

type Session struct {
	ID                string    `json:"id"`
	WorkspaceID       string    `json:"workspaceId"`
	Title             string    `json:"title"`
	Agent             string    `json:"agent"`
	Model             string    `json:"model"`       // the user's choice ("default", an alias or a full model id)
	ActiveModel       string    `json:"activeModel"` // what the agent reports it runs
	Effort            string    `json:"effort"`      // empty = agent default
	PermissionMode    string    `json:"permissionMode"`
	ProviderSessionID string    `json:"providerSessionId"`
	Status            string    `json:"status"`
	CostUSD           float64   `json:"costUsd"`
	ContextTokens     int64     `json:"contextTokens"`
	ContextWindow     int64     `json:"contextWindow"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

func (s *Store) PutSession(x *Session) error {
	t := now()
	_, err := s.db.Exec(`INSERT INTO sessions(id,workspace_id,title,agent,model,effort,permission_mode,provider_session_id,status,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET title=excluded.title, model=excluded.model, effort=excluded.effort,
		permission_mode=excluded.permission_mode, updated_at=excluded.updated_at`,
		x.ID, x.WorkspaceID, x.Title, x.Agent, x.Model, x.Effort, x.PermissionMode, x.ProviderSessionID, x.Status, t, t)
	return err
}

const sessCols = `id,workspace_id,title,agent,model,active_model,effort,permission_mode,provider_session_id,status,cost_usd,context_tokens,context_window,created_at,updated_at`

func scanSession(sc interface{ Scan(...any) error }) (*Session, error) {
	var x Session
	var c, u int64
	err := sc.Scan(&x.ID, &x.WorkspaceID, &x.Title, &x.Agent, &x.Model, &x.ActiveModel, &x.Effort, &x.PermissionMode, &x.ProviderSessionID, &x.Status,
		&x.CostUSD, &x.ContextTokens, &x.ContextWindow, &c, &u)
	x.CreatedAt, x.UpdatedAt = ms(c), ms(u)
	return &x, err
}

func (s *Store) Sessions(workspaceID string) ([]Session, error) {
	rows, err := s.db.Query(`SELECT `+sessCols+` FROM sessions WHERE workspace_id=? ORDER BY updated_at DESC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *x)
	}
	return out, rows.Err()
}

func (s *Store) Session(id string) (*Session, error) {
	x, err := scanSession(s.db.QueryRow(`SELECT `+sessCols+` FROM sessions WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

func (s *Store) RenameSession(id, title string) error {
	_, err := s.db.Exec(`UPDATE sessions SET title=?, updated_at=? WHERE id=?`, title, now(), id)
	return err
}

func (s *Store) UpdateSessionStatus(id, status string) error {
	_, err := s.db.Exec(`UPDATE sessions SET status=?, updated_at=? WHERE id=?`, status, now(), id)
	return err
}

// UpdateSessionProvider records the provider session id and the model the
// agent reports it runs. The user's model choice is left unchanged.
func (s *Store) UpdateSessionProvider(id, providerID, activeModel string) error {
	_, err := s.db.Exec(`UPDATE sessions SET provider_session_id=?, active_model=CASE WHEN ?='' THEN active_model ELSE ? END WHERE id=?`,
		providerID, activeModel, activeModel, id)
	return err
}

func (s *Store) UpdateSessionUsage(id string, cost float64, ctxTokens, ctxWindow int64) error {
	_, err := s.db.Exec(`UPDATE sessions SET cost_usd=cost_usd+?, context_tokens=CASE WHEN ?>0 THEN ? ELSE context_tokens END,
		context_window=CASE WHEN ?>0 THEN ? ELSE context_window END WHERE id=?`, cost, ctxTokens, ctxTokens, ctxWindow, ctxWindow, id)
	return err
}

func (s *Store) SetSessionEffort(id, effort string) error {
	_, err := s.db.Exec(`UPDATE sessions SET effort=? WHERE id=?`, effort, id)
	return err
}

func (s *Store) SetSessionMode(id, mode string) error {
	_, err := s.db.Exec(`UPDATE sessions SET permission_mode=? WHERE id=?`, mode, id)
	return err
}

func (s *Store) DeleteSession(id string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE id=?`, id)
	s.db.Exec(`DELETE FROM events WHERE session_id=?`, id)
	return err
}

// ProviderSessions maps provider-native session ids to conversations (usage
// attribution).
func (s *Store) ProviderSessions() (map[string]Session, error) {
	rows, err := s.db.Query(`SELECT ` + sessCols + ` FROM sessions WHERE provider_session_id<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Session{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out[x.ProviderSessionID] = *x
	}
	return out, rows.Err()
}
