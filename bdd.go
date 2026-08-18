// Package bdd is a typed Go library over a single SQLite file that tracks
// small units of work ("cards") for agent-oriented workflows, plus durable
// workspace memories and named rune records (roles, policies, prompts).
//
// The companion cmd/bdd binary is a thin, fast, non-interactive CLI over
// this library.
package bdd

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/viq111/bdd/internal/schema"
	"github.com/viq111/bdd/internal/sqlite"
)

// bddDirName and bddFileName are the fixed workspace-relative location of a
// bdd database: <workspace>/.bdd/bdd.sqlite. The fixed name means Open never
// has to parse a bootstrap config file to find the database.
//
// attachmentsFileName is the sidecar database that holds card attachment
// blobs, kept as a separate file beside bdd.sqlite (see attachment.go) so
// the main schema's exhaustive table/index contract
// (tools/migrate/internal/bddsink/schema_v1.go) never has to change.
const (
	bddDirName          = ".bdd"
	bddFileName         = "bdd.sqlite"
	attachmentsFileName = "attachments.sqlite"
)

// OpenOptions configures Open.
type OpenOptions struct {
	// Path is an explicit path to a bdd SQLite database file. When set, it
	// takes precedence over workspace discovery.
	Path string

	// Workspace is the directory Open starts workspace discovery from when
	// Path is empty. Discovery walks upward looking for a .bdd/bdd.sqlite
	// file, stopping at the filesystem root. An empty Workspace means the
	// current working directory.
	Workspace string

	// ReadOnly opens the database without acquiring write locks. Mutation
	// methods on a read-only DB return ErrInvalidArgument.
	ReadOnly bool
}

// DB is a handle to an open bdd workspace database. A DB is safe for
// concurrent use by multiple goroutines.
type DB struct {
	opts OpenOptions
	path string

	sql *sql.DB

	mu           sync.Mutex
	closed       bool
	schemaTooOld bool

	prefixMu     sync.Mutex
	prefixLoaded bool
	prefix       string
	prefixErr    error

	// attachMu guards lazy open of the attachments sidecar database. It is
	// a plain mutex rather than a sync.Once because a read path must be
	// able to observe the sidecar file being created by a later write
	// without ever having "used up" a Once on a false negative; see
	// attachmentsHandle in attachment.go.
	attachMu  sync.Mutex
	attachSQL *sql.DB
}

// ready reports whether db can serve a card mutation/read: not closed, and
// not waiting on a pending schema Upgrade.
func (db *DB) ready() error {
	db.mu.Lock()
	closed := db.closed
	tooOld := db.schemaTooOld
	db.mu.Unlock()

	if closed {
		return fmt.Errorf("bdd: database is closed: %w", ErrInvalidArgument)
	}
	if tooOld {
		return fmt.Errorf("bdd: %w", ErrSchemaTooOld)
	}
	return nil
}

// workspacePrefix returns the workspace's card ID prefix, read once from the
// workspace table and cached for the life of the DB handle. SetPrefix
// invalidates the cache so a subsequent read on the same handle observes the
// new value.
func (db *DB) workspacePrefix(ctx context.Context) (string, error) {
	db.prefixMu.Lock()
	defer db.prefixMu.Unlock()
	if !db.prefixLoaded {
		db.prefixErr = db.sql.QueryRowContext(ctx, "SELECT prefix FROM workspace WHERE singleton = 1").Scan(&db.prefix)
		db.prefixLoaded = true
	}
	return db.prefix, db.prefixErr
}

// Open resolves a bdd workspace database per opts and opens it. A normal
// open only inspects the schema version; it never runs DDL, integrity
// checks, WAL checkpoints, or config rewrites. If the on-disk schema is
// older than this build expects, Open still succeeds but every method
// returns ErrSchemaTooOld until Upgrade is called; if the on-disk schema is
// newer, Open returns ErrSchemaTooNew.
func Open(ctx context.Context, opts OpenOptions) (*DB, error) {
	path := opts.Path
	if path != "" {
		if info, err := os.Stat(path); err != nil {
			if os.IsNotExist(err) {
				return nil, fmt.Errorf("bdd: no database at %s: %w", path, ErrNotFound)
			}
			return nil, fmt.Errorf("bdd: %w", err)
		} else if info.IsDir() {
			return nil, fmt.Errorf("bdd: %s is a directory, not a database file: %w", path, ErrInvalidArgument)
		}
	} else {
		discovered, err := discoverDatabase(opts.Workspace)
		if err != nil {
			return nil, err
		}
		path = discovered
	}

	sqlDB, err := sqlite.Open(ctx, path, sqlite.Options{Pool: sqlite.PoolOneShot, ReadOnly: opts.ReadOnly, SkipJournalMode: true})
	if err != nil {
		return nil, fmt.Errorf("bdd: open %s: %w", path, err)
	}

	version, err := schema.ReadVersion(ctx, sqlDB)
	if err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("bdd: %w", err)
	}

	current := schema.CurrentVersion()
	if version > current {
		sqlDB.Close()
		return nil, fmt.Errorf("bdd: database schema version %d is newer than this build supports (%d): %w", version, current, ErrSchemaTooNew)
	}

	return &DB{
		opts:         opts,
		path:         path,
		sql:          sqlDB,
		schemaTooOld: version < current,
	}, nil
}

// Path returns the resolved filesystem path to db's SQLite file.
func (db *DB) Path() string {
	return db.path
}

// Prefix returns the workspace's card ID prefix.
func (db *DB) Prefix(ctx context.Context) (string, error) {
	return db.workspacePrefix(ctx)
}

// SetPrefix changes the workspace's card ID prefix. It affects only cards
// created from this point on: existing cards, edges, and history keep their
// original IDs. Setting prefix to the value it already has succeeds as a
// no-op, so the call is safe to run idempotently.
func (db *DB) SetPrefix(ctx context.Context, prefix, actor string) error {
	if err := db.ready(); err != nil {
		return err
	}
	if !prefixPattern.MatchString(prefix) {
		if prefix == "" {
			return &ValidationError{Fields: []string{"prefix"}}
		}
		return &ValidationError{
			Fields: []string{"prefix"},
			Detail: fmt.Sprintf("prefix %q must be lowercase, start with a letter, and contain only letters, digits, and hyphens (max 32 chars)", prefix),
		}
	}

	err := sqlite.Retry(ctx, func() error {
		tx, err := db.sql.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()

		if _, err := tx.ExecContext(ctx, `UPDATE workspace SET prefix = ? WHERE singleton = 1`, prefix); err != nil {
			return err
		}
		if err := writeConfigEvent(ctx, tx, "prefix", "config.set", actor, prefix, formatTime(time.Now())); err != nil {
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		return fmt.Errorf("bdd: set prefix: %w", err)
	}

	db.prefixMu.Lock()
	db.prefix = prefix
	db.prefixErr = nil
	db.prefixLoaded = true
	db.prefixMu.Unlock()
	return nil
}

// SchemaVersions reports the database's on-disk schema version (per PRAGMA
// user_version) and the version this build of bdd expects
// (schema.CurrentVersion()). It performs no work beyond the single PRAGMA
// read: safe to call before Upgrade on a schema-too-old database.
func (db *DB) SchemaVersions(ctx context.Context) (onDisk, current int, err error) {
	onDisk, err = schema.ReadVersion(ctx, db.sql)
	if err != nil {
		return 0, 0, fmt.Errorf("bdd: %w", err)
	}
	return onDisk, schema.CurrentVersion(), nil
}

// Close releases the underlying database connection(s). Close is safe to
// call more than once.
func (db *DB) Close() error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if db.closed {
		return nil
	}
	db.closed = true

	err := db.sql.Close()

	db.attachMu.Lock()
	attachSQL := db.attachSQL
	db.attachMu.Unlock()
	if attachSQL != nil {
		if attachErr := attachSQL.Close(); err == nil {
			err = attachErr
		}
	}

	return err
}

// Upgrade applies every pending schema migration to bring the database to
// the schema version this build expects. Upgrade is a no-op if the schema
// is already current.
func (db *DB) Upgrade(ctx context.Context) error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if db.closed {
		return fmt.Errorf("bdd: upgrade: database is closed: %w", ErrInvalidArgument)
	}
	if err := schema.Upgrade(ctx, db.sql); err != nil {
		return fmt.Errorf("bdd: %w", err)
	}
	db.schemaTooOld = false
	return nil
}

// InitOptions configures Init.
type InitOptions struct {
	// Workspace is the directory Init creates .bdd/bdd.sqlite under. An
	// empty Workspace means the current working directory. Ignored when
	// DBPath is set.
	Workspace string

	// Prefix is the workspace's card ID prefix (<prefix>-<random-suffix>),
	// stored in the workspace table. Required: lowercase, starting with a
	// letter, and containing only letters, digits, and hyphens.
	Prefix string

	// DBPath is an explicit path to create the database file at. When set,
	// it takes precedence over Workspace: Init creates the database at
	// exactly this path instead of under <Workspace>/.bdd/bdd.sqlite,
	// mirroring how OpenOptions.Path takes precedence in Open.
	DBPath string
}

var prefixPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// Init creates a new bdd workspace database, applying every schema
// migration and seeding the built-in statuses and types, then records
// Prefix in the workspace table. By default the database is created at
// <workspace>/.bdd/bdd.sqlite; if DBPath is set, it is created at that exact
// path instead. Init fails rather than replacing anything already at the
// resolved path, compatible or not: if a file already exists there, Init
// returns ErrAlreadyExists without modifying it.
func Init(ctx context.Context, opts InitOptions) (*DB, error) {
	if !prefixPattern.MatchString(opts.Prefix) {
		if opts.Prefix == "" {
			return nil, &ValidationError{Fields: []string{"prefix"}}
		}
		return nil, &ValidationError{
			Fields: []string{"prefix"},
			Detail: fmt.Sprintf("prefix %q must be lowercase, start with a letter, and contain only letters, digits, and hyphens (max 32 chars)", opts.Prefix),
		}
	}

	var dbPath string
	if opts.DBPath != "" {
		dbPath = opts.DBPath
	} else {
		workspaceDir := opts.Workspace
		if workspaceDir == "" {
			wd, err := os.Getwd()
			if err != nil {
				return nil, fmt.Errorf("bdd: init: %w", err)
			}
			workspaceDir = wd
		}
		dbPath = filepath.Join(workspaceDir, bddDirName, bddFileName)
	}
	dbDir := filepath.Dir(dbPath)

	if _, err := os.Stat(dbPath); err == nil {
		return nil, fmt.Errorf("bdd: init: %s already exists: %w", dbPath, ErrAlreadyExists)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("bdd: init: %w", err)
	}

	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return nil, fmt.Errorf("bdd: init: %w", err)
	}

	sqlDB, err := sqlite.Open(ctx, dbPath, sqlite.Options{Pool: sqlite.PoolOneShot})
	if err != nil {
		return nil, fmt.Errorf("bdd: init: %w", err)
	}

	if err := schema.Upgrade(ctx, sqlDB); err != nil {
		sqlDB.Close()
		os.Remove(dbPath)
		return nil, fmt.Errorf("bdd: init: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	err = sqlite.Retry(ctx, func() error {
		_, err := sqlDB.ExecContext(ctx, "INSERT INTO workspace (singleton, prefix, created_at) VALUES (1, ?, ?)", opts.Prefix, now)
		return err
	})
	if err != nil {
		sqlDB.Close()
		os.Remove(dbPath)
		return nil, fmt.Errorf("bdd: init: writing workspace row: %w", err)
	}

	return &DB{
		opts: OpenOptions{Path: dbPath},
		path: dbPath,
		sql:  sqlDB,
	}, nil
}

// discoverDatabase walks upward from start (or the current working
// directory when start is empty) looking for a <dir>/.bdd/bdd.sqlite file,
// stopping at the filesystem root.
func discoverDatabase(start string) (string, error) {
	dir := start
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("bdd: %w", err)
		}
		dir = wd
	}

	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("bdd: %w", err)
	}

	for {
		candidate := filepath.Join(dir, bddDirName, bddFileName)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	return "", fmt.Errorf("bdd: no %s/%s found walking up from %s: %w", bddDirName, bddFileName, start, ErrNotFound)
}
