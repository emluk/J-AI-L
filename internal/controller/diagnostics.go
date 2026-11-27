package controller

import (
	"agentws/internal/transport"
	"encoding/json"
	"os"
	"runtime"
	"strconv"
	"time"
)

func (a *App) GetLogs(category string, lines int) ([]string, error) {
	if lines <= 0 || lines > 5000 {
		lines = 500
	}
	return a.logs.Tail(category, lines)
}

func (a *App) ExportDiagnostics() (string, error) {
	path, err := a.ui.SaveFile("Export diagnostics", "agent-workspace-diagnostics-"+time.Now().Format("20060102-150405")+".zip")
	if err != nil || path == "" {
		return "", err
	}
	envs, _ := a.ListEnvironments()
	extra := map[string]string{}
	for _, e := range envs {
		// Connection configuration without secrets (secrets live in the keyring).
		b, _ := json.MarshalIndent(struct {
			EnvironmentView
			Config json.RawMessage `json:"config"`
		}{e, e.Config}, "", "  ")
		extra["environments/"+e.ID+".json"] = string(b)
		if e.State == string(transport.StateConnected) {
			if v, err := a.ValidateEnvironment(e.ID); err == nil {
				b, _ := json.MarshalIndent(v, "", "  ")
				extra["environments/"+e.ID+"-validation.json"] = string(b)
			}
		}
	}
	ver, _ := a.db.SchemaVersion()
	extra["app.json"] = `{"schemaVersion":` + strconv.Itoa(ver) + `,"os":"` + runtime.GOOS + `"}`
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := a.logs.ExportDiagnostics(f, extra); err != nil {
		return "", err
	}
	return path, nil
}
