package usage

import (
	"errors"
	"path/filepath"
	"slices"

	"agentws/internal/usage/agentlog"
	"agentws/internal/usage/store"
)

// Settings of usage monitoring, persisted in the usage database.
type Settings struct {
	// Enabled switches all collection on or off (default on).
	Enabled bool `json:"enabled"`
	// HostMonitoring includes agents running directly on this computer,
	// outside J-AI-L containers (default off, for privacy).
	HostMonitoring bool `json:"hostMonitoring"`
	// ExtraDirs are additional host directories with agent session records,
	// chosen in a native dialog (the frontend can only remove entries).
	ExtraDirs []string `json:"extraDirs"`
	// HostAuth is the authentication type assumed for host usage per agent
	// (session files do not record it): subscription, api or unknown.
	HostAuth map[string]string `json:"hostAuth"`
	// RetentionDays deletes older usage (0 = keep forever, the default).
	RetentionDays int `json:"retentionDays"`
	// LiveIndicator shows the compact usage line in conversations.
	LiveIndicator bool `json:"liveIndicator"`
	// ScanIntervalSec is the period of incremental file collection.
	ScanIntervalSec int `json:"scanIntervalSec"`
}

func DefaultSettings() Settings {
	return Settings{Enabled: true, LiveIndicator: true, ScanIntervalSec: 60, HostAuth: map[string]string{}}
}

func (s *Settings) normalize() {
	if s.ExtraDirs == nil {
		s.ExtraDirs = []string{}
	}
	if s.HostAuth == nil {
		s.HostAuth = map[string]string{}
	}
	if s.ScanIntervalSec == 0 {
		s.ScanIntervalSec = 60
	}
}

func (s *Settings) validate() error {
	if s.RetentionDays < 0 || s.RetentionDays > 36500 {
		return errors.New("retention must be between 0 (keep forever) and 36500 days")
	}
	if s.ScanIntervalSec < 15 || s.ScanIntervalSec > 3600 {
		return errors.New("scan interval must be between 15 and 3600 seconds")
	}
	if len(s.ExtraDirs) > 20 {
		return errors.New("at most 20 additional directories")
	}
	for _, d := range s.ExtraDirs {
		if !filepath.IsAbs(d) || len(d) > 1024 {
			return errors.New("additional directories must be absolute paths")
		}
	}
	for a, v := range s.HostAuth {
		if agentlog.ByAgent(a) == nil || !slices.Contains([]string{store.AuthSub, store.AuthAPI, store.AuthUnknown}, v) {
			return errors.New("invalid host authentication setting")
		}
	}
	return nil
}
