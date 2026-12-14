package bdd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apogeedev/bdd/internal/attachschema"
	"github.com/apogeedev/bdd/internal/schema"
	"github.com/apogeedev/bdd/internal/sqlite"
)

// DefaultSnapshotName is the filename Snapshot and Restore fall back to,
// alongside the live (or target) database, when the caller does not supply
// an explicit path: this package stays path-agnostic and never resolves a
// workspace root itself. The CLI's `bdd snapshot` command resolves its own,
// different default — <workspace>/bdd_backup.sqlite, the workspace-root
// convention documented in docs/snapshot-restore.md — and passes it
// explicitly via SnapshotOptions.Output rather than relying on this one.
const DefaultSnapshotName = "backup.sqlite"

// restoreHandoffHook, when non-nil, is called by Restore once it has
// acquired exclusive access to an existing target and cleared its WAL/SHM
// sidecars, but before the replacement file is installed. Production code
// never sets it; tests use it to probe that the handoff window really does
// reject concurrent opens of target.
var restoreHandoffHook func(target string)

// SnapshotOptions configures Snapshot.
type SnapshotOptions struct {
	// Output is the destination path for the snapshot file. Empty defaults
	// to DefaultSnapshotName alongside the live database.
	Output string
}

// SnapshotResult reports the outcome of a successful Snapshot.
type SnapshotResult struct {
	Path          string
	SchemaVersion int
	CreatedAt     time.Time
}

// Snapshot produces one integrity-checked, standalone copy of db's current
// data using SQLite's VACUUM INTO, which is safe to call while other
// readers and writers hold the database open: VACUUM INTO reads a
// consistent, as-of-call snapshot without blocking them. The copy is
// written to a temporary file beside the destination, fsynced, and
// integrity-checked before it is atomically renamed into place, so a crash
// or failure at any point before the rename leaves the destination
// untouched.
func (db *DB) Snapshot(ctx context.Context, opts SnapshotOptions) (*SnapshotResult, error) {
	if err := db.ready(); err != nil {
		return nil, err
	}

	dest := opts.Output
	if dest == "" {
		dest = filepath.Join(filepath.Dir(db.path), DefaultSnapshotName)
	}
	dest, err := filepath.Abs(dest)
	if err != nil {
		return nil, fmt.Errorf("bdd: snapshot: %w", err)
	}

	version, err := snapshotInto(ctx, db.sql, dest)
	if err != nil {
		return nil, fmt.Errorf("bdd: snapshot: %w", err)
	}

	// The attachments sidecar, when this workspace has ever used one, gets
	// its own snapshot file beside dest. A failure here is reported (and
	// leaves a non-zero exit at the CLI), but the main backup written above
	// is left in place rather than rolled back: a valid main backup is
	// strictly better than no backup, and deleting it on this secondary
	// failure could destroy the caller's only good copy.
	if err := db.snapshotAttachments(ctx, dest); err != nil {
		return nil, fmt.Errorf("bdd: snapshot: %w", err)
	}

	return &SnapshotResult{Path: dest, SchemaVersion: version, CreatedAt: time.Now().UTC()}, nil
}

// attachmentsBackupPath derives the attachments sidecar's snapshot/backup
// path from the main database's, inserting "_attachments" before the
// extension: <dir>/bdd_backup.sqlite pairs with
// <dir>/bdd_backup_attachments.sqlite, keeping the two files' shared prefix
// obvious in a directory listing.
func attachmentsBackupPath(mainPath string) string {
	ext := filepath.Ext(mainPath)
	base := strings.TrimSuffix(mainPath, ext)
	return base + "_attachments" + ext
}

// snapshotAttachments writes a snapshot of db's attachments sidecar beside
// dest, named per attachmentsBackupPath, but only if the sidecar file
// exists: a workspace that has never stored an attachment produces no
// _attachments backup, so Snapshot's output for such a workspace is
// unchanged from before attachments existed.
func (db *DB) snapshotAttachments(ctx context.Context, dest string) error {
	if _, err := os.Stat(db.attachmentsPath()); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	attachSQL, err := db.attachmentsHandle(ctx, false, false)
	if err != nil {
		return err
	}
	if attachSQL == nil {
		return nil
	}

	_, err = snapshotInto(ctx, attachSQL, attachmentsBackupPath(dest))
	return err
}

// RestoreOptions configures Restore.
type RestoreOptions struct {
	// Path is an explicit path to the target bdd database file, taking
	// precedence over Workspace discovery. If nothing exists at Path yet,
	// Restore creates it.
	Path string
	// Workspace is the directory Restore starts workspace discovery from
	// when Path is empty; an empty Workspace means the current working
	// directory. If discovery finds no existing database, Restore falls
	// back to creating <workspace>/.bdd/bdd.sqlite.
	Workspace string

	// Source is the snapshot file to install. Required.
	Source string

	// SkipBackup disables saving the current database before installing
	// Source. By default Restore backs up an existing target first.
	SkipBackup bool
	// BackupPath overrides where the pre-restore backup is written; empty
	// defaults to DefaultSnapshotName alongside the target database.
	BackupPath string
}

// RestoreResult reports the outcome of a successful Restore.
type RestoreResult struct {
	Path string
	// BackupPath is empty when SkipBackup was set or there was no existing
	// database to back up.
	BackupPath    string
	SchemaVersion int
}

// Restore validates Source's schema compatibility and integrity, then
// atomically installs it as the target workspace database. Restore
// requires exclusive access to an existing target: it fails with ErrBusy
// if another process holds the database open, rather than restoring out
// from under active readers or writers. Unless SkipBackup is set, Restore
// saves the current target to BackupPath before installing Source. Restore
// does not touch Source or the target until every validation has passed,
// and it stages Source into a private temp file before writing the
// pre-restore backup, so installing Source succeeds even when BackupPath
// resolves to the same file as Source (both default to
// <dir>/backup.sqlite).
func Restore(ctx context.Context, opts RestoreOptions) (*RestoreResult, error) {
	source := strings.TrimSpace(opts.Source)
	if source == "" {
		return nil, &ValidationError{Fields: []string{"source"}}
	}
	source, err := filepath.Abs(source)
	if err != nil {
		return nil, fmt.Errorf("bdd: restore: %w", err)
	}
	if info, err := os.Stat(source); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("bdd: restore: no snapshot at %s: %w", source, ErrNotFound)
		}
		return nil, fmt.Errorf("bdd: restore: %w", err)
	} else if info.IsDir() {
		return nil, fmt.Errorf("bdd: restore: %s is a directory, not a database file: %w", source, ErrInvalidArgument)
	}

	// Validate schema compatibility and integrity before touching anything.
	version, err := verifySnapshotFile(ctx, source)
	if err != nil {
		return nil, fmt.Errorf("bdd: restore: validating %s: %w", source, err)
	}
	if current := schema.CurrentVersion(); version > current {
		return nil, fmt.Errorf("bdd: restore: snapshot schema version %d is newer than this build supports (%d): %w", version, current, ErrSchemaTooNew)
	}

	// An attachments sidecar backup, if present, sits beside Source and is
	// named per attachmentsBackupPath. It is optional: an attachments-free
	// backup is a legitimate, common input, not an error. When present,
	// validate it now, alongside Source and before touching anything, so a
	// corrupt attachments backup fails the whole restore before any
	// installation begins rather than leaving a half-restored workspace.
	attachSource := attachmentsBackupPath(source)
	hasAttachSource := true
	if _, err := os.Stat(attachSource); err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("bdd: restore: %w", err)
		}
		hasAttachSource = false
	}
	if hasAttachSource {
		attachVersion, err := verifyAttachmentsSnapshotFile(ctx, attachSource)
		if err != nil {
			return nil, fmt.Errorf("bdd: restore: validating %s: %w", attachSource, err)
		}
		if current := attachschema.CurrentVersion(); attachVersion > current {
			return nil, fmt.Errorf("bdd: restore: attachments snapshot schema version %d is newer than this build supports (%d): %w", attachVersion, current, ErrSchemaTooNew)
		}
	}

	target, err := resolveRestoreTarget(opts)
	if err != nil {
		return nil, fmt.Errorf("bdd: restore: %w", err)
	}
	targetDir := filepath.Dir(target)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return nil, fmt.Errorf("bdd: restore: %w", err)
	}

	targetExists := true
	if _, err := os.Stat(target); err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("bdd: restore: %w", err)
		}
		targetExists = false
	}

	// Stage Source into a private temp file before anything below touches
	// the target: the pre-restore backup, when it lands at the default
	// path, can share Source's own path (e.g. both default to
	// <dir>/backup.sqlite). Copying Source now, ahead of the
	// backup, guarantees Restore installs what it validated even if the
	// backup step later overwrites the file at Source's path.
	tmpPath, err := reserveTempPath(targetDir, "bdd-restore-*.sqlite.tmp")
	if err != nil {
		return nil, fmt.Errorf("bdd: restore: %w", err)
	}
	defer os.Remove(tmpPath)

	if err := copyFile(source, tmpPath); err != nil {
		return nil, fmt.Errorf("bdd: restore: copying %s: %w", source, err)
	}
	if err := fsyncPath(tmpPath); err != nil {
		return nil, fmt.Errorf("bdd: restore: %w", err)
	}

	var backupPath string
	if targetExists {
		// Hold the exclusive lock for the rest of Restore, not just the
		// backup: releasing it any earlier reopens the handoff window this
		// function exists to close, letting a second process open or write
		// the target before the replacement is installed. Any opener of
		// target fails with SQLITE_BUSY until this connection closes, which
		// happens on return, after the atomic rename below has landed.
		locked, err := acquireExclusive(ctx, target)
		if err != nil {
			return nil, fmt.Errorf("bdd: restore: acquiring exclusive access to %s: %w", target, err)
		}
		defer locked.Close()

		if !opts.SkipBackup {
			backupPath = opts.BackupPath
			if backupPath == "" {
				backupPath = filepath.Join(targetDir, DefaultSnapshotName)
			}
			backupPath, err = filepath.Abs(backupPath)
			if err != nil {
				return nil, fmt.Errorf("bdd: restore: %w", err)
			}
			if _, err := snapshotInto(ctx, locked, backupPath); err != nil {
				return nil, fmt.Errorf("bdd: restore: backing up %s: %w", target, err)
			}
		}

		if restoreHandoffHook != nil {
			restoreHandoffHook(target)
		}

		// Do not remove target's WAL/SHM sidecars here: doing so while
		// locked is still open would let a concurrent WAL-mode opener
		// materialize a brand new -shm file that has no record of locked's
		// lock, bypassing the exclusivity this function is supposed to
		// guarantee. Their cleanup happens below, after the install, where
		// it's cosmetic rather than load-bearing.
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return nil, fmt.Errorf("bdd: restore: installing %s: %w", target, err)
	}
	if err := fsyncPath(targetDir); err != nil {
		return nil, fmt.Errorf("bdd: restore: %w", err)
	}

	// The old database's WAL/SHM sidecars belong to the file that install
	// just replaced; leaving them behind under the new file's name risks
	// confusing the next opener. Safe to remove now that the rename above
	// has landed: the new file's own WAL, if any, is created fresh on
	// demand and doesn't depend on these.
	os.Remove(target + "-wal")
	os.Remove(target + "-shm")

	attachTarget := filepath.Join(targetDir, attachmentsFileName)
	if hasAttachSource {
		if err := installAttachmentsBackup(attachSource, attachTarget); err != nil {
			return nil, fmt.Errorf("bdd: restore: installing %s: %w", attachTarget, err)
		}
	} else {
		// Source carries no attachments sidecar. If the target already has
		// one (from before this restore), it must not survive: leaving it in
		// place would let bdd show list attachments that were never part of
		// the snapshot just installed. Removing it here, rather than
		// silently doing nothing, is what makes an attachments-free restore
		// actually produce an attachments-free workspace.
		if err := removeAttachmentsSidecar(attachTarget); err != nil {
			return nil, fmt.Errorf("bdd: restore: removing %s: %w", attachTarget, err)
		}
	}

	return &RestoreResult{Path: target, BackupPath: backupPath, SchemaVersion: version}, nil
}

// removeAttachmentsSidecar deletes the attachments sidecar database at
// target, along with its WAL/SHM files, if present, ignoring a
// not-found target as a no-op.
func removeAttachmentsSidecar(target string) error {
	for _, path := range []string{target, target + "-wal", target + "-shm"} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// installAttachmentsBackup atomically installs the already-validated
// attachments sidecar backup at src as target: staged into a temp file
// beside target, fsynced, then renamed into place, mirroring the
// crash-safety property snapshotInto and the main Restore path preserve —
// a failure at any point before the rename leaves target untouched.
func installAttachmentsBackup(src, target string) error {
	targetDir := filepath.Dir(target)
	tmpPath, err := reserveTempPath(targetDir, "bdd-restore-attachments-*.sqlite.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmpPath)

	if err := copyFile(src, tmpPath); err != nil {
		return fmt.Errorf("copying %s: %w", src, err)
	}
	if err := fsyncPath(tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return fmt.Errorf("installing %s: %w", target, err)
	}
	if err := fsyncPath(targetDir); err != nil {
		return err
	}

	os.Remove(target + "-wal")
	os.Remove(target + "-shm")
	return nil
}

// resolveRestoreTarget determines the database path Restore installs
// Source at: opts.Path if set, otherwise the result of workspace
// discovery, falling back to <workspace>/.bdd/bdd.sqlite when discovery
// finds nothing to restore over.
func resolveRestoreTarget(opts RestoreOptions) (string, error) {
	if opts.Path != "" {
		return filepath.Abs(opts.Path)
	}

	if found, err := discoverDatabase(opts.Workspace); err == nil {
		return found, nil
	} else if !errors.Is(err, ErrNotFound) {
		return "", err
	}

	workspaceDir := opts.Workspace
	if workspaceDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		workspaceDir = wd
	}
	workspaceDir, err := filepath.Abs(workspaceDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(workspaceDir, bddDirName, bddFileName), nil
}

// acquireExclusive opens the SQLite database at path and takes SQLite's
// EXCLUSIVE locking mode, which upgrades to (and holds) an exclusive lock
// on the very first read. Any other connection to the same database,
// reading or writing, fails with SQLITE_BUSY once busy_timeout elapses,
// which this maps to ErrBusy. The caller must Close the returned handle to
// release the lock.
//
// This opens the connection directly rather than through sqlite.Open:
// SQLite only disables the WAL shared-memory index — the mechanism that
// actually blocks other readers, not just other writers — if EXCLUSIVE
// locking mode is requested before the connection's first access to the
// database file. sqlite.Open's standard pragmas (foreign_keys, synchronous,
// busy_timeout) each touch the file, so applying any of them before
// locking_mode silently downgrades this to an ordinary, non-blocking lock
// that a concurrent reader can still attach past.
func acquireExclusive(ctx context.Context, path string) (*sql.DB, error) {
	if err := sqlite.ValidatePath(path); err != nil {
		return nil, err
	}

	var conn *sql.DB
	err := sqlite.Retry(ctx, func() error {
		c, err := sql.Open(sqlite.DriverName, path)
		if err != nil {
			return err
		}
		c.SetMaxOpenConns(1)
		c.SetMaxIdleConns(1)
		if _, err := c.ExecContext(ctx, "PRAGMA locking_mode = EXCLUSIVE"); err != nil {
			c.Close()
			return err
		}
		busyTimeout := fmt.Sprintf("PRAGMA busy_timeout = %d", sqlite.CurrentRetryConfig().BusyTimeoutMS)
		if _, err := c.ExecContext(ctx, busyTimeout); err != nil {
			c.Close()
			return err
		}
		if _, err := c.ExecContext(ctx, "SELECT 1 FROM sqlite_master LIMIT 1"); err != nil {
			c.Close()
			return err
		}
		conn = c
		return nil
	})
	if err != nil {
		if sqlite.IsBusy(err) {
			return nil, fmt.Errorf("database is in use: %w", ErrBusy)
		}
		return nil, err
	}
	return conn, nil
}

// snapshotInto runs VACUUM INTO over exec to produce a fresh copy of its
// database at dest, validates the copy's integrity, and atomically
// installs it: written to a temp file beside dest, fsynced, then renamed
// into place. exec must not be inside an explicit transaction; VACUUM does
// not run inside one. It returns the copy's schema version.
func snapshotInto(ctx context.Context, exec execer, dest string) (int, error) {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}

	tmpPath, err := reserveTempPath(dir, "bdd-snapshot-*.sqlite.tmp")
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmpPath)

	if err := sqlite.Retry(ctx, func() error {
		_, err := exec.ExecContext(ctx, "VACUUM INTO ?", tmpPath)
		return err
	}); err != nil {
		return 0, fmt.Errorf("vacuum into %s: %w", tmpPath, err)
	}

	version, err := verifySnapshotFile(ctx, tmpPath)
	if err != nil {
		return 0, err
	}

	if err := fsyncPath(tmpPath); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return 0, fmt.Errorf("installing %s: %w", dest, err)
	}
	if err := fsyncPath(dir); err != nil {
		return 0, err
	}

	return version, nil
}

// verifySnapshotFile opens path read-only, runs PRAGMA integrity_check,
// and returns its schema version. It leaves path untouched.
func verifySnapshotFile(ctx context.Context, path string) (int, error) {
	conn, err := sqlite.Open(ctx, path, sqlite.Options{Pool: sqlite.PoolOneShot, ReadOnly: true, SkipJournalMode: true})
	if err != nil {
		return 0, fmt.Errorf("opening %s: %w", path, err)
	}
	defer conn.Close()

	var result string
	if err := conn.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return 0, fmt.Errorf("integrity check %s: %w", path, err)
	}
	if result != "ok" {
		return 0, fmt.Errorf("integrity check %s failed: %s", path, result)
	}

	version, err := schema.ReadVersion(ctx, conn)
	if err != nil {
		return 0, fmt.Errorf("reading schema version of %s: %w", path, err)
	}
	return version, nil
}

// verifyAttachmentsSnapshotFile is verifySnapshotFile's counterpart for the
// attachments sidecar: same read-only open and integrity_check, but reads
// its schema version via attachschema (the sidecar's own, independent
// migration set) rather than schema (the main database's).
func verifyAttachmentsSnapshotFile(ctx context.Context, path string) (int, error) {
	conn, err := sqlite.Open(ctx, path, sqlite.Options{Pool: sqlite.PoolOneShot, ReadOnly: true, SkipJournalMode: true})
	if err != nil {
		return 0, fmt.Errorf("opening %s: %w", path, err)
	}
	defer conn.Close()

	var result string
	if err := conn.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return 0, fmt.Errorf("integrity check %s: %w", path, err)
	}
	if result != "ok" {
		return 0, fmt.Errorf("integrity check %s failed: %s", path, result)
	}

	version, err := attachschema.ReadVersion(ctx, conn)
	if err != nil {
		return 0, fmt.Errorf("reading schema version of %s: %w", path, err)
	}
	return version, nil
}

// reserveTempPath returns a unique path matching pattern (per
// os.CreateTemp) inside dir, without leaving anything on disk at that
// path. VACUUM INTO and similar create-only writers require their
// destination not to exist yet.
func reserveTempPath(dir, pattern string) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	path := f.Name()
	f.Close()
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return path, nil
}

// fsyncPath opens path, which may be a regular file or a directory, and
// syncs it, forcing its current contents (or, for a directory, its current
// entries) to stable storage.
func fsyncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// copyFile copies src to dst, which must not already exist.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}
