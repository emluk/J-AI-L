package controller

import (
	"encoding/json"
	"errors"
	"fmt"
)

type Settings struct {
	Theme          string   `json:"theme"` // system | light | dark
	RetentionDays  int      `json:"retentionDays"`
	ExternalEditor []string `json:"externalEditor"`
	DefaultModel   string   `json:"defaultModel"`
}

func (a *App) settings() Settings {
	s := Settings{Theme: "system", RetentionDays: 90}
	if v, ok := a.db.Setting("settings"); ok {
		json.Unmarshal([]byte(v), &s)
	}
	return s
}

func (a *App) GetSettings() Settings { return a.settings() }

func (a *App) UpdateSettings(s Settings) error {
	switch s.Theme {
	case "system", "light", "dark":
	default:
		return errors.New("invalid theme")
	}
	if s.RetentionDays < 0 || s.RetentionDays > 3650 {
		return errors.New("retention must be between 0 (keep forever) and 3650 days")
	}
	if len(s.ExternalEditor) > 0 {
		cur := a.settings()
		if fmt.Sprint(cur.ExternalEditor) != fmt.Sprint(s.ExternalEditor) &&
			!a.ui.Confirm("External editor", "Set the external editor command to:\n\n"+fmt.Sprintf("%q", s.ExternalEditor)+"\n\nThis program will be run on your desktop account to open exported files.") {
			return errCancelled
		}
	}
	b, _ := json.Marshal(s)
	return a.db.SetSetting("settings", string(b))
}
