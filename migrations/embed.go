// Package migrations holds the versioned SQLite schema migrations of the
// desktop application. Files are applied in name order; never edit a
// released migration, add a new one.
package migrations

import (
	"embed"
	"io/fs"
	"sort"
)

//go:embed *.sql
var files embed.FS

// All returns the migration scripts in order.
func All() ([]string, error) {
	names, err := fs.Glob(files, "*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	out := make([]string, len(names))
	for i, n := range names {
		b, err := files.ReadFile(n)
		if err != nil {
			return nil, err
		}
		out[i] = string(b)
	}
	return out, nil
}

//go:embed usage/*.sql
var usageFiles embed.FS

// Usage returns the migrations of the usage monitoring database in order.
func Usage() ([]string, error) {
	names, err := fs.Glob(usageFiles, "usage/*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	out := make([]string, len(names))
	for i, n := range names {
		b, err := usageFiles.ReadFile(n)
		if err != nil {
			return nil, err
		}
		out[i] = string(b)
	}
	return out, nil
}
