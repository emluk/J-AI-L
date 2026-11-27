// Package secrets stores the controller's own sensitive connection data
// (SSH passwords/passphrases) in the platform secret store: Secret Service
// on Linux, Windows Credential Manager on Windows.
package secrets

import (
	"errors"

	"github.com/zalando/go-keyring"
)

const service = "agent-workspace"

var ErrNotFound = errors.New("secret not found")

type Store interface {
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

type Keyring struct{}

func (Keyring) Get(key string) (string, error) {
	v, err := keyring.Get(service, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return v, err
}

func (Keyring) Set(key, value string) error { return keyring.Set(service, key, value) }

func (Keyring) Delete(key string) error {
	err := keyring.Delete(service, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// Memory is an in-memory store for tests.
type Memory map[string]string

func (m Memory) Get(k string) (string, error) {
	if v, ok := m[k]; ok {
		return v, nil
	}
	return "", ErrNotFound
}
func (m Memory) Set(k, v string) error { m[k] = v; return nil }
func (m Memory) Delete(k string) error { delete(m, k); return nil }
