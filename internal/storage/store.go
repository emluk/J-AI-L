// Package store persists desktop application metadata in SQLite.
package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"agentws/migrations"
)

type Store struct{ db *sql.DB }

// migrations are applied in order; never edit a released migration.
var migrationFiles = mustMigrations()

func mustMigrations() []string {
	ms, err := migrations.All()
	if err != nil {
		panic(err)
	}
	return ms
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// SchemaVersion returns the applied migration version.
func (s *Store) SchemaVersion() (int, error) {
	var v int
	err := s.db.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&v)
	return v, err
}

func (s *Store) migrate() error { return ApplyMigrations(s.db, migrationFiles) }

// ApplyMigrations brings a database to the newest of the given migrations,
// one transaction per migration. It refuses databases written by a newer
// application.
func ApplyMigrations(db *sql.DB, files []string) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	var cur int
	if err := db.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&cur); err != nil {
		return err
	}
	if cur > len(files) {
		return fmt.Errorf("database schema version %d is newer than this application (%d); refusing to downgrade", cur, len(files))
	}
	for v := cur + 1; v <= len(files); v++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(files[v-1]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", v, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`, v, time.Now().Unix()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

var ErrNotFound = errors.New("not found")

func now() int64 { return time.Now().UnixMilli() }

func ms(t int64) time.Time { return time.UnixMilli(t) }
