package system

import (
	"crypto/sha256"
	"encoding/hex"
)

// SHA256 returns the hex digest of b.
func SHA256(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
