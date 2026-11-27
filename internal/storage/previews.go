package storage

import "time"

// PreviewExposure is a user-approved exposure of a preview beyond loopback.
// The controller treats these records as the source of truth and reconciles
// the worker against them.
type PreviewExposure struct {
	WorkspaceID    string    `json:"workspaceId"`
	PreviewID      string    `json:"previewId"`
	Service        string    `json:"service"`
	Mode           string    `json:"mode"` // private | lan | vpn
	Port           int       `json:"port"`
	AllowSensitive bool      `json:"allowSensitive"`
	ApprovedAt     time.Time `json:"approvedAt"`
}

func (s *Store) PutExposure(e *PreviewExposure) error {
	_, err := s.db.Exec(`INSERT INTO previews(workspace_id,preview_id,service,mode,port,allow_sensitive,approved_at)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(workspace_id,preview_id) DO UPDATE SET service=excluded.service, mode=excluded.mode,
		port=excluded.port, allow_sensitive=excluded.allow_sensitive, approved_at=excluded.approved_at`,
		e.WorkspaceID, e.PreviewID, e.Service, e.Mode, e.Port, e.AllowSensitive, now())
	return err
}

func (s *Store) DeleteExposure(ws, previewID string) error {
	_, err := s.db.Exec(`DELETE FROM previews WHERE workspace_id=? AND preview_id=?`, ws, previewID)
	return err
}

func (s *Store) Exposures(ws string) ([]PreviewExposure, error) {
	rows, err := s.db.Query(`SELECT workspace_id,preview_id,service,mode,port,allow_sensitive,approved_at
		FROM previews WHERE workspace_id=?`, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PreviewExposure{}
	for rows.Next() {
		var e PreviewExposure
		var at int64
		if err := rows.Scan(&e.WorkspaceID, &e.PreviewID, &e.Service, &e.Mode, &e.Port, &e.AllowSensitive, &at); err != nil {
			return nil, err
		}
		e.ApprovedAt = ms(at)
		out = append(out, e)
	}
	return out, rows.Err()
}
