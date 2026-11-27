package storage

import (
	"agentws/pkg/protocol"
	"context"
	"encoding/json"
	"time"
)

// persisted reports whether an event type is stored. High-volume streaming
// deltas are only forwarded live; completed messages carry the full text.
func persisted(t protocol.EventType) bool {
	return t != protocol.AssistantMessageDelta && t != protocol.ToolOutput && t != protocol.PreviewUpdated
}

func (s *Store) InsertEvent(env string, e *protocol.Event) (bool, error) {
	if !persisted(e.Type) {
		return false, s.SetLastSeq(env, e.Seq)
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO events(environment_id,seq,id,workspace_id,session_id,type,ts,payload) VALUES(?,?,?,?,?,?,?,?)`,
		env, e.Seq, e.ID, e.WorkspaceID, e.SessionID, string(e.Type), e.TS.UnixMilli(), string(e.Payload))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if err := s.SetLastSeq(env, e.Seq); err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Store) SessionEvents(sessionID string, limit int) ([]protocol.Event, error) {
	if limit <= 0 {
		limit = 20000
	}
	rows, err := s.db.Query(`SELECT seq,id,workspace_id,session_id,type,ts,payload FROM
		(SELECT * FROM events WHERE session_id=? ORDER BY ts DESC, seq DESC LIMIT ?) ORDER BY ts, seq`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []protocol.Event{}
	for rows.Next() {
		var e protocol.Event
		var ts int64
		var t, p string
		if err := rows.Scan(&e.Seq, &e.ID, &e.WorkspaceID, &e.SessionID, &t, &ts, &p); err != nil {
			return nil, err
		}
		e.V, e.Type, e.TS, e.Payload = protocol.Version, protocol.EventType(t), ms(ts), json.RawMessage(p)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) InsertMessage(id, sessionID, role, text string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO messages(id,session_id,role,text,created_at) VALUES(?,?,?,?,?)`, id, sessionID, role, text, now())
	return err
}

type Artifact struct {
	WorkspaceID string    `json:"workspaceId"`
	SessionID   string    `json:"sessionId"`
	Path        string    `json:"path"`
	Kind        string    `json:"kind"`
	CreatedAt   time.Time `json:"createdAt"`
}

func (s *Store) PutArtifact(a *Artifact) error {
	if a.Kind == "deleted" {
		_, err := s.db.Exec(`DELETE FROM artifacts WHERE workspace_id=? AND path=?`, a.WorkspaceID, a.Path)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO artifacts(workspace_id,session_id,path,kind,created_at) VALUES(?,?,?,?,?)
		ON CONFLICT(workspace_id,path) DO UPDATE SET session_id=excluded.session_id, kind=excluded.kind, created_at=excluded.created_at`,
		a.WorkspaceID, a.SessionID, a.Path, a.Kind, now())
	return err
}

func (s *Store) Artifacts(ws string) ([]Artifact, error) {
	rows, err := s.db.Query(`SELECT workspace_id,session_id,path,kind,created_at FROM artifacts WHERE workspace_id=? ORDER BY created_at DESC LIMIT 500`, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Artifact{}
	for rows.Next() {
		var a Artifact
		var c int64
		if err := rows.Scan(&a.WorkspaceID, &a.SessionID, &a.Path, &a.Kind, &c); err != nil {
			return nil, err
		}
		a.CreatedAt = ms(c)
		out = append(out, a)
	}
	return out, rows.Err()
}

// Purge removes conversation data older than the retention period.
func (s *Store) Purge(ctx context.Context, retention time.Duration) (int64, error) {
	if retention <= 0 {
		return 0, nil
	}
	cut := time.Now().Add(-retention).UnixMilli()
	r1, err := s.db.ExecContext(ctx, `DELETE FROM events WHERE ts < ?`, cut)
	if err != nil {
		return 0, err
	}
	r2, _ := s.db.ExecContext(ctx, `DELETE FROM messages WHERE created_at < ?`, cut)
	s.db.ExecContext(ctx, `DELETE FROM sessions WHERE updated_at < ?`, cut)
	a, _ := r1.RowsAffected()
	b, _ := r2.RowsAffected()
	return a + b, nil
}
