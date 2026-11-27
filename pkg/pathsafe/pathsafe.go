// Package pathsafe validates untrusted, workspace-relative paths.
//
// Lexical validation happens here; symlink-safe resolution is delegated to
// os.Root, which refuses to follow links that leave the root directory.
package pathsafe

import (
	"errors"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

var ErrInvalid = errors.New("invalid path")
var ErrEscape = errors.New("path escapes workspace")

const MaxPathLen = 4096

// Clean converts an untrusted path into a clean, slash-separated path relative
// to the workspace root. "" and "/" refer to the root itself and yield ".".
// Absolute paths are interpreted relative to the root (leading slashes are
// stripped) so that the GUI can address "/src/main.go". Any ".." component that
// would climb above the root is rejected rather than clamped.
func Clean(p string) (string, error) {
	if len(p) > MaxPathLen || !utf8.ValidString(p) || strings.ContainsRune(p, 0) {
		return "", ErrInvalid
	}
	if strings.ContainsRune(p, '\\') {
		return "", ErrInvalid
	}
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return ".", nil
	}
	depth := 0
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "", ".":
		case "..":
			depth--
			if depth < 0 {
				return "", ErrEscape
			}
		default:
			depth++
		}
	}
	c := path.Clean(p)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", ErrEscape
	}
	return c, nil
}

// MustBeChild is like Clean but rejects the root itself; used for operations
// such as delete or rename that must not target the workspace root.
func MustBeChild(p string) (string, error) {
	c, err := Clean(p)
	if err != nil {
		return "", err
	}
	if c == "." {
		return "", ErrInvalid
	}
	return c, nil
}

// Rel maps an absolute path inside the agent container (e.g. from a tool
// call) to a workspace-relative path. ok is false if abs is outside root.
func Rel(root, abs string) (string, bool) {
	root = path.Clean(root)
	abs = path.Clean(abs)
	if abs == root {
		return ".", true
	}
	if strings.HasPrefix(abs, root+"/") {
		return abs[len(root)+1:], true
	}
	return "", false
}

// Open opens root via os.Root, which is symlink- and traversal-safe for all
// subsequent operations.
func Open(root string) (*os.Root, error) { return os.OpenRoot(root) }
