// Package migrator is the shared migration-discovery and upgrade engine used
// by every schema this repository owns (internal/schema for bdd.sqlite,
// internal/attachschema for the attachments sidecar). Each caller embeds its
// own migrations/*.sql directory and gets an independently versioned,
// independently tracked schema_versions history out of a single Set.
package migrator

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apogeedev/bdd/internal/sqlite"
)

// Migration is one numbered schema upgrade.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// Set is a fully loaded, ordered collection of migrations for one schema,
// labelled for use in panic and error messages.
type Set struct {
	label      string
	migrations []Migration
}

// NewSet reads every "NNNN_description.sql" file in dir (typically
// "migrations") of fsys, sorts them ascending by their numeric prefix, and
// panics if they are missing, malformed, or not numbered contiguously from 1.
// It is intended to be called once at package init time from a var
// initializer, mirroring the embed.FS pattern each schema package already
// uses.
func NewSet(label string, fsys fs.FS, dir string) *Set {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		panic(fmt.Sprintf("%s: reading embedded migrations: %v", label, err))
	}

	out := make([]Migration, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		version, base, err := parseMigrationFilename(name)
		if err != nil {
			panic(fmt.Sprintf("%s: %v", label, err))
		}
		b, err := fs.ReadFile(fsys, dir+"/"+name)
		if err != nil {
			panic(fmt.Sprintf("%s: reading %s/%s: %v", label, dir, name, err))
		}
		out = append(out, Migration{Version: version, Name: base, SQL: string(b)})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })

	for i, m := range out {
		if m.Version != i+1 {
			panic(fmt.Sprintf("%s: migrations must be numbered contiguously from 1, got version %d at position %d", label, m.Version, i+1))
		}
	}

	return &Set{label: label, migrations: out}
}

// parseMigrationFilename extracts the numeric version prefix from a
// filename of the form "0001_description.sql".
func parseMigrationFilename(name string) (version int, base string, err error) {
	trimmed := strings.TrimSuffix(name, ".sql")
	idx := strings.IndexByte(trimmed, '_')
	if idx <= 0 {
		return 0, "", fmt.Errorf("migration filename %q must start with a numeric prefix (e.g. 0001_initial.sql)", name)
	}
	n, err := strconv.Atoi(trimmed[:idx])
	if err != nil {
		return 0, "", fmt.Errorf("migration filename %q has a non-numeric prefix: %w", name, err)
	}
	return n, trimmed[idx+1:], nil
}

// Migrations returns every migration in the set, ordered ascending by
// version.
func (s *Set) Migrations() []Migration {
	out := make([]Migration, len(s.migrations))
	copy(out, s.migrations)
	return out
}

// CurrentVersion is the schema version this set expects a database to be at
// after every migration has been applied.
func (s *Set) CurrentVersion() int {
	if len(s.migrations) == 0 {
		return 0
	}
	return s.migrations[len(s.migrations)-1].Version
}

// ReadVersion reads the database's schema version via PRAGMA user_version.
// It performs no other database work, per the fast-open budget: normal
// opens must not query schema_versions or otherwise touch the schema.
func (s *Set) ReadVersion(ctx context.Context, db *sql.DB) (int, error) {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("%s: reading user_version: %w", s.label, err)
	}
	return version, nil
}

// Upgrade applies every migration with a version greater than the
// database's current PRAGMA user_version, in order, each in its own
// transaction that also records the new version (in both PRAGMA
// user_version and the schema_versions table) before committing. Upgrade is
// a no-op if the database is already at CurrentVersion.
func (s *Set) Upgrade(ctx context.Context, db *sql.DB) error {
	current, err := s.ReadVersion(ctx, db)
	if err != nil {
		return err
	}

	for _, m := range s.migrations {
		if m.Version <= current {
			continue
		}
		if err := s.applyMigration(ctx, db, m); err != nil {
			return fmt.Errorf("%s: applying migration %d (%s): %w", s.label, m.Version, m.Name, err)
		}
	}
	return nil
}

func (s *Set) applyMigration(ctx context.Context, db *sql.DB, m Migration) error {
	return sqlite.Retry(ctx, func() error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()

		if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
			return err
		}

		appliedAt := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_versions (version, applied_at) VALUES (?, ?)", m.Version, appliedAt); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", m.Version)); err != nil {
			return err
		}

		return tx.Commit()
	})
}
