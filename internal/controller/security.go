package controller

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"agentws/pkg/protocol"
)

// The security gate: a failed critical check (a non-advisory "fail" from
// the worker's validator) blocks agent launch instead of silently weakening
// isolation. AW_DEV_ALLOW_UNSAFE=1 disables the gate for development only.

type validation struct {
	at       time.Time
	critical []string
}

func criticalFailures(r *protocol.ValidateResult) []string {
	var out []string
	for _, c := range r.Checks {
		if c.Status == "fail" && !c.Advisory {
			out = append(out, c.Title)
		}
	}
	return out
}

// refreshValidation runs the worker's checks and caches the outcome.
func (a *App) refreshValidation(envID string) (*protocol.ValidateResult, error) {
	var r protocol.ValidateResult
	if err := a.callT(envID, time.Minute, protocol.MEnvValidate, nil, &r); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.validations[envID] = validation{at: time.Now(), critical: criticalFailures(&r)}
	a.mu.Unlock()
	return &r, nil
}

// gate returns an error when the environment failed critical checks.
func (a *App) gate(envID string) error {
	if os.Getenv("AW_DEV_ALLOW_UNSAFE") == "1" {
		return nil
	}
	a.mu.Lock()
	v, ok := a.validations[envID]
	a.mu.Unlock()
	if !ok || time.Since(v.at) > 10*time.Minute {
		if _, err := a.refreshValidation(envID); err != nil {
			return fmt.Errorf("security validation could not run: %w", err)
		}
		a.mu.Lock()
		v = a.validations[envID]
		a.mu.Unlock()
	}
	if len(v.critical) > 0 {
		return errors.New("[blocked] agent launch is blocked by failed security checks: " + strings.Join(v.critical, "; ") +
			". Open Diagnostics or run Setup → Repair.")
	}
	return nil
}

func (a *App) gateWorkspace(id string) error {
	w, err := a.workspace(id)
	if err != nil {
		return err
	}
	return a.gate(w.EnvironmentID)
}
