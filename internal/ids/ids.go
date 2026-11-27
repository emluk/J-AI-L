// Package ids generates random identifiers.
package ids

import (
	"crypto/rand"
	"encoding/hex"
)

// New returns a random 24-character hex identifier.
func New() string { return NewWithPrefix("", 12) }

// NewWithPrefix returns prefix followed by n random bytes in hex.
func NewWithPrefix(prefix string, n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}
