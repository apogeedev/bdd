package bdd

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/apogeedev/bdd/internal/attachschema"
	"github.com/apogeedev/bdd/internal/schema"
	"github.com/apogeedev/bdd/internal/sqlite"
	_ "modernc.org/sqlite"
)

func TestSnapshotDefaultsToBackupSqliteBesideTheDatabase(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	result, err := db.Snapshot(ctx, SnapshotOptions{})
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}

	wantPath := filepath.Join(dir, ".bdd", DefaultSnapshotName)
	if result.Path != wantPath {
		t.Fatalf("Snapshot().Path = %q, want %q", result.Path, wantPath)
	}
	if result.SchemaVersion != schema.CurrentVersion() {
		t.Fatalf("Snapshot().SchemaVersion = %d, want %d", result.SchemaVersion, schema.CurrentVersion())
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("expected snapshot at %s: %v", wantPath, err)
	}
}

func TestSnapshotProducesIntegrityCheckedCopyWithData(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	if _, err := db.CreateMemory(ctx, Remember{Key: "hello", Body: "world", Actor: "tester"}); err != nil {
		t.Fatalf("CreateMemory() error = %v", err)
	}

	out := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: out}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}

	raw, err := sql.Open(sqlite.DriverName, out)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer raw.Close()

	var result string
	if err := raw.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if result != "ok" {
		t.Fatalf("integrity_check = %q, want ok", result)
	}

	var body string
	if err := raw.QueryRowContext(ctx, "SELECT body FROM memories WHERE key = 'hello'").Scan(&body); err != nil {
		t.Fatalf("reading memory from snapshot: %v", err)
	}
	if body != "world" {
		t.Fatalf("memory body = %q, want %q", body, "world")
	}
}

func TestSnapshotFailsOnClosedDatabase(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	db.Close()

	if _, err := db.Snapshot(ctx, SnapshotOptions{}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("Snapshot() on closed db error = %v, want ErrInvalidArgument", err)
	}
}

func TestSnapshotSucceedsWhileWritesAreOngoing(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		i := 0
		for {
			select {
			case <-stop:
				return
			default:
			}
			var err error
			if i == 0 {
				_, err = db.CreateMemory(ctx, Remember{Key: "counter", Body: strconv.Itoa(i), Actor: "writer"})
			} else {
				_, err = db.UpdateMemory(ctx, Remember{Key: "counter", Body: strconv.Itoa(i), Actor: "writer"})
			}
			if err != nil {
				t.Errorf("remembering counter: %v", err)
				return
			}
			i++
		}
	}()

	for i := 0; i < 5; i++ {
		out := filepath.Join(dir, "snap-"+strconv.Itoa(i)+".sqlite")
		result, err := db.Snapshot(ctx, SnapshotOptions{Output: out})
		if err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("Snapshot() while writes ongoing error = %v", err)
		}
		if _, err := os.Stat(result.Path); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("expected snapshot at %s: %v", result.Path, err)
		}
	}

	close(stop)
	wg.Wait()
}

func TestRestoreRoundTripsData(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if _, err := db.CreateMemory(ctx, Remember{Key: "hello", Body: "world", Actor: "tester"}); err != nil {
		t.Fatalf("CreateMemory() error = %v", err)
	}

	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}

	if _, err := db.UpdateMemory(ctx, Remember{Key: "hello", Body: "changed", Actor: "tester"}); err != nil {
		t.Fatalf("UpdateMemory() error = %v", err)
	}
	db.Close()

	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")
	result, err := Restore(ctx, RestoreOptions{Path: dbPath, Source: snapPath})
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	if result.Path != dbPath {
		t.Fatalf("Restore().Path = %q, want %q", result.Path, dbPath)
	}
	wantBackup := filepath.Join(dir, ".bdd", DefaultSnapshotName)
	if result.BackupPath != wantBackup {
		t.Fatalf("Restore().BackupPath = %q, want %q", result.BackupPath, wantBackup)
	}
	if _, err := os.Stat(wantBackup); err != nil {
		t.Fatalf("expected pre-restore backup at %s: %v", wantBackup, err)
	}

	reopened, err := Open(ctx, OpenOptions{Path: dbPath})
	if err != nil {
		t.Fatalf("Open() after restore error = %v", err)
	}
	defer reopened.Close()

	m, err := reopened.Recall(ctx, "hello")
	if err != nil {
		t.Fatalf("Recall() error = %v", err)
	}
	if m.Body != "world" {
		t.Fatalf("restored memory body = %q, want %q (pre-change value)", m.Body, "world")
	}
}

// TestRestoreFromDefaultBackupPathPreservesSource covers the regression
// where Restore's default source (<dir>/backup.sqlite, as left by a prior
// Snapshot) and its default pre-restore BackupPath resolve to the same
// file. Restore must install the snapshot's original contents rather than
// the backup it writes over that same path mid-restore.
func TestRestoreFromDefaultBackupPathPreservesSource(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if _, err := db.CreateMemory(ctx, Remember{Key: "hello", Body: "world", Actor: "tester"}); err != nil {
		t.Fatalf("CreateMemory() error = %v", err)
	}

	// Snapshot with no Output defaults to <dir>/.bdd/backup.sqlite.
	snap, err := db.Snapshot(ctx, SnapshotOptions{})
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	wantDefault := filepath.Join(dir, ".bdd", DefaultSnapshotName)
	if snap.Path != wantDefault {
		t.Fatalf("Snapshot().Path = %q, want %q", snap.Path, wantDefault)
	}

	if _, err := db.UpdateMemory(ctx, Remember{Key: "hello", Body: "changed", Actor: "tester"}); err != nil {
		t.Fatalf("UpdateMemory() error = %v", err)
	}
	db.Close()

	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")
	// Source and the (unset) BackupPath both resolve to snap.Path.
	result, err := Restore(ctx, RestoreOptions{Path: dbPath, Source: snap.Path})
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	if result.BackupPath != snap.Path {
		t.Fatalf("Restore().BackupPath = %q, want %q", result.BackupPath, snap.Path)
	}

	reopened, err := Open(ctx, OpenOptions{Path: dbPath})
	if err != nil {
		t.Fatalf("Open() after restore error = %v", err)
	}
	defer reopened.Close()

	m, err := reopened.Recall(ctx, "hello")
	if err != nil {
		t.Fatalf("Recall() error = %v", err)
	}
	if m.Body != "world" {
		t.Fatalf("restored memory body = %q, want %q (pre-change value from the snapshot)", m.Body, "world")
	}
}

func TestRestoreExplicitBackupPathCollidingWithSourcePreservesSource(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if _, err := db.CreateMemory(ctx, Remember{Key: "hello", Body: "world", Actor: "tester"}); err != nil {
		t.Fatalf("CreateMemory() error = %v", err)
	}

	// A non-default snapshot destination that opts also names as BackupPath
	// below, so Source and BackupPath collide without either being the
	// DefaultSnapshotName convention.
	snapPath := filepath.Join(dir, "custom-snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}

	if _, err := db.UpdateMemory(ctx, Remember{Key: "hello", Body: "changed", Actor: "tester"}); err != nil {
		t.Fatalf("UpdateMemory() error = %v", err)
	}
	db.Close()

	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")
	result, err := Restore(ctx, RestoreOptions{Path: dbPath, Source: snapPath, BackupPath: snapPath})
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	if result.BackupPath != snapPath {
		t.Fatalf("Restore().BackupPath = %q, want %q", result.BackupPath, snapPath)
	}

	reopened, err := Open(ctx, OpenOptions{Path: dbPath})
	if err != nil {
		t.Fatalf("Open() after restore error = %v", err)
	}
	defer reopened.Close()

	m, err := reopened.Recall(ctx, "hello")
	if err != nil {
		t.Fatalf("Recall() error = %v", err)
	}
	if m.Body != "world" {
		t.Fatalf("restored memory body = %q, want %q (pre-change value from the snapshot)", m.Body, "world")
	}
}

func TestRestoreSkipBackupOmitsBackupFile(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	db.Close()

	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")
	result, err := Restore(ctx, RestoreOptions{Path: dbPath, Source: snapPath, SkipBackup: true})
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	if result.BackupPath != "" {
		t.Fatalf("Restore().BackupPath = %q, want empty", result.BackupPath)
	}
	backupCandidate := filepath.Join(dir, ".bdd", DefaultSnapshotName)
	if _, err := os.Stat(backupCandidate); !os.IsNotExist(err) {
		t.Fatalf("expected no backup file at %s, stat err = %v", backupCandidate, err)
	}
}

func TestRestoreCreatesDatabaseWhenNoneExists(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	src, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := src.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	src.Close()

	freshDir := t.TempDir()
	result, err := Restore(ctx, RestoreOptions{Workspace: freshDir, Source: snapPath})
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	wantPath := filepath.Join(freshDir, ".bdd", "bdd.sqlite")
	if result.Path != wantPath {
		t.Fatalf("Restore().Path = %q, want %q", result.Path, wantPath)
	}
	if result.BackupPath != "" {
		t.Fatalf("Restore().BackupPath = %q, want empty (nothing to back up)", result.BackupPath)
	}

	db, err := Open(ctx, OpenOptions{Path: wantPath})
	if err != nil {
		t.Fatalf("Open() after restore error = %v", err)
	}
	db.Close()
}

func TestRestoreRequiresSource(t *testing.T) {
	_, err := Restore(context.Background(), RestoreOptions{Path: filepath.Join(t.TempDir(), "bdd.sqlite")})
	var verr *ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("Restore() error = %v, want *ValidationError", err)
	}
}

func TestRestoreFailsForMissingSource(t *testing.T) {
	_, err := Restore(context.Background(), RestoreOptions{
		Path:   filepath.Join(t.TempDir(), "bdd.sqlite"),
		Source: filepath.Join(t.TempDir(), "does-not-exist.sqlite"),
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Restore() error = %v, want ErrNotFound", err)
	}
}

func TestRestoreFailsForCorruptSource(t *testing.T) {
	dir := t.TempDir()
	badPath := filepath.Join(dir, "bad.sqlite")
	if err := os.WriteFile(badPath, []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Restore(context.Background(), RestoreOptions{
		Path:   filepath.Join(dir, "bdd.sqlite"),
		Source: badPath,
	})
	if err == nil {
		t.Fatal("Restore() error = nil, want an error for a corrupt/non-database source")
	}
}

func TestRestoreFailsForNewerSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	futurePath := filepath.Join(dir, "future.sqlite")
	raw, err := sql.Open(sqlite.DriverName, futurePath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	if err := schema.Upgrade(ctx, raw); err != nil {
		raw.Close()
		t.Fatalf("schema.Upgrade() error = %v", err)
	}
	future := schema.CurrentVersion() + 1
	if _, err := raw.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(future)); err != nil {
		raw.Close()
		t.Fatalf("bumping user_version: %v", err)
	}
	raw.Close()

	_, err = Restore(ctx, RestoreOptions{
		Path:   filepath.Join(dir, "bdd.sqlite"),
		Source: futurePath,
	})
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("Restore() error = %v, want ErrSchemaTooNew", err)
	}
}

// TestRestoreFailsWhenTargetIsOpenElsewhere exercises the locked-restore
// path under production retry/busy_timeout budgets (5 attempts against a
// 5000ms busy_timeout), which takes on the order of 25s. It is skipped
// under -short; TestRestoreFailsWhenTargetIsOpenElsewhereFast covers the
// same behavior on an injected millisecond budget for the quick lane.
func TestRestoreFailsWhenTargetIsOpenElsewhere(t *testing.T) {
	if testing.Short() {
		t.Skip("exercises production retry/busy_timeout budgets (~25s); skipped in -short mode")
	}
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}

	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	db.Close()

	holder, err := sql.Open(sqlite.DriverName, filepath.Join(dir, ".bdd", "bdd.sqlite"))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, "PRAGMA locking_mode = EXCLUSIVE"); err != nil {
		t.Fatalf("PRAGMA locking_mode: %v", err)
	}
	if _, err := holder.ExecContext(ctx, "SELECT 1 FROM sqlite_master LIMIT 1"); err != nil {
		t.Fatalf("acquiring lock: %v", err)
	}

	_, err = Restore(ctx, RestoreOptions{Path: filepath.Join(dir, ".bdd", "bdd.sqlite"), Source: snapPath})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("Restore() error = %v, want ErrBusy", err)
	}
}

// TestRestoreFailsWhenTargetIsOpenElsewhereFast is the quick-lane
// counterpart to TestRestoreFailsWhenTargetIsOpenElsewhere: it exercises the
// same locked-restore behavior but overrides the package-wide SQLite retry
// config to a millisecond budget first, so the ErrBusy path is exercised in
// well under a second instead of ~25s.
func TestRestoreFailsWhenTargetIsOpenElsewhereFast(t *testing.T) {
	defer sqlite.SetRetryConfigForTest(sqlite.RetryConfig{
		MaxAttempts:   2,
		BaseDelay:     time.Millisecond,
		MaxDelay:      5 * time.Millisecond,
		BusyTimeoutMS: 20,
	})()

	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}

	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	db.Close()

	holder, err := sql.Open(sqlite.DriverName, filepath.Join(dir, ".bdd", "bdd.sqlite"))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, "PRAGMA locking_mode = EXCLUSIVE"); err != nil {
		t.Fatalf("PRAGMA locking_mode: %v", err)
	}
	if _, err := holder.ExecContext(ctx, "SELECT 1 FROM sqlite_master LIMIT 1"); err != nil {
		t.Fatalf("acquiring lock: %v", err)
	}

	_, err = Restore(ctx, RestoreOptions{Path: filepath.Join(dir, ".bdd", "bdd.sqlite"), Source: snapPath})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("Restore() error = %v, want ErrBusy", err)
	}
}

// TestRestoreRejectsConcurrentOpenDuringHandoffWindow guards against the
// regression where Restore released its exclusive lock on target
// immediately after the pre-restore backup, before clearing target's
// WAL/SHM sidecars and atomically installing the replacement. That gap let
// a second process open (and write to) target while Restore was still
// mid-install. restoreHandoffHook fires in that exact window, still inside
// Restore's exclusive hold, and attempts a concurrent open with
// busy_timeout disabled so any lock gap surfaces immediately rather than
// after a multi-second wait.
func TestRestoreRejectsConcurrentOpenDuringHandoffWindow(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if _, err := db.CreateMemory(ctx, Remember{Key: "hello", Body: "world", Actor: "tester"}); err != nil {
		t.Fatalf("CreateMemory() error = %v", err)
	}

	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	db.Close()

	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")

	var hookRan bool
	var concurrentErr error
	restoreHandoffHook = func(target string) {
		hookRan = true
		if target != dbPath {
			t.Fatalf("restoreHandoffHook target = %q, want %q", target, dbPath)
		}

		conn, err := sql.Open(sqlite.DriverName, target)
		if err != nil {
			t.Fatalf("sql.Open() during handoff window error = %v", err)
		}
		defer conn.Close()
		conn.SetMaxOpenConns(1)
		if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil {
			t.Fatalf("set busy_timeout: %v", err)
		}

		_, concurrentErr = conn.ExecContext(ctx, "SELECT 1 FROM sqlite_master LIMIT 1")
	}
	defer func() { restoreHandoffHook = nil }()

	if _, err := Restore(ctx, RestoreOptions{Path: dbPath, Source: snapPath}); err != nil {
		t.Fatalf("Restore() error = %v", err)
	}

	if !hookRan {
		t.Fatal("restoreHandoffHook did not run; test did not exercise the handoff window")
	}
	if concurrentErr == nil {
		t.Fatal("concurrent open during Restore's handoff window succeeded, want it rejected while exclusive access is held")
	}
	if !sqlite.IsBusy(concurrentErr) {
		t.Fatalf("concurrent open during handoff window error = %v, want SQLITE_BUSY", concurrentErr)
	}
}

func TestSnapshotWritesAttachmentsSidecarWhenPresent(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	card, err := db.CreateCard(ctx, CreateCard{Title: "t", Type: CardTypeChore, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	if _, err := db.AddAttachment(ctx, AddAttachment{CardID: card.ID, Filename: "f.bin", Data: []byte("payload")}); err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	out := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: out}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}

	attachOut := attachmentsBackupPath(out)
	raw, err := sql.Open(sqlite.DriverName, attachOut)
	if err != nil {
		t.Fatalf("sql.Open(%s) error = %v", attachOut, err)
	}
	defer raw.Close()

	var result string
	if err := raw.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if result != "ok" {
		t.Fatalf("integrity_check = %q, want ok", result)
	}

	var filename string
	if err := raw.QueryRowContext(ctx, "SELECT filename FROM attachments WHERE card_id = ?", card.ID).Scan(&filename); err != nil {
		t.Fatalf("reading attachment from snapshot: %v", err)
	}
	if filename != "f.bin" {
		t.Fatalf("filename = %q, want %q", filename, "f.bin")
	}
}

func TestSnapshotOmitsAttachmentsSidecarWhenAbsent(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	out := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: out}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}

	if _, err := os.Stat(out); err != nil {
		t.Fatalf("expected main backup at %s: %v", out, err)
	}
	attachOut := attachmentsBackupPath(out)
	if _, err := os.Stat(attachOut); !os.IsNotExist(err) {
		t.Fatalf("expected no attachments backup at %s, stat err = %v", attachOut, err)
	}
}

func TestSnapshotAttachmentsFailureLeavesMainBackupInPlace(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	card, err := db.CreateCard(ctx, CreateCard{Title: "t", Type: CardTypeChore, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	if _, err := db.AddAttachment(ctx, AddAttachment{CardID: card.ID, Filename: "f.bin", Data: []byte("payload")}); err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	out := filepath.Join(dir, "snap.sqlite")
	attachOut := attachmentsBackupPath(out)
	// A directory sitting at the attachments backup's destination makes the
	// atomic rename inside snapshotInto fail, forcing the attachments
	// snapshot to fail after the main one has already succeeded.
	if err := os.Mkdir(attachOut, 0o755); err != nil {
		t.Fatalf("os.Mkdir(%s) error = %v", attachOut, err)
	}

	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: out}); err == nil {
		t.Fatal("Snapshot() error = nil, want an error from the failed attachments backup")
	}

	if _, err := os.Stat(out); err != nil {
		t.Fatalf("expected main backup to remain at %s despite attachments failure: %v", out, err)
	}
}

func TestRestoreRoundTripsAttachmentData(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}

	card, err := db.CreateCard(ctx, CreateCard{Title: "t", Type: CardTypeChore, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	payload := []byte("attachment payload bytes")
	added, err := db.AddAttachment(ctx, AddAttachment{CardID: card.ID, Filename: "f.bin", Data: payload})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	db.Close()

	freshDir := t.TempDir()
	if _, err := Restore(ctx, RestoreOptions{Workspace: freshDir, Source: snapPath}); err != nil {
		t.Fatalf("Restore() error = %v", err)
	}

	reopened, err := Open(ctx, OpenOptions{Path: filepath.Join(freshDir, ".bdd", "bdd.sqlite")})
	if err != nil {
		t.Fatalf("Open() after restore error = %v", err)
	}
	defer reopened.Close()

	data, err := reopened.AttachmentData(ctx, added.UUID)
	if err != nil {
		t.Fatalf("AttachmentData() after restore error = %v", err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("restored attachment data = %q, want %q", data, payload)
	}

	attachments, err := reopened.Attachments(ctx, card.ID)
	if err != nil {
		t.Fatalf("Attachments() after restore error = %v", err)
	}
	if len(attachments) != 1 || attachments[0].UUID != added.UUID {
		t.Fatalf("Attachments() after restore = %+v, want one attachment %s", attachments, added.UUID)
	}
}

func TestRestoreWithoutAttachmentsSiblingSucceeds(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	db.Close()

	if _, err := os.Stat(attachmentsBackupPath(snapPath)); !os.IsNotExist(err) {
		t.Fatalf("expected no attachments sibling at %s", attachmentsBackupPath(snapPath))
	}

	freshDir := t.TempDir()
	result, err := Restore(ctx, RestoreOptions{Workspace: freshDir, Source: snapPath})
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}

	if _, err := os.Stat(filepath.Join(filepath.Dir(result.Path), attachmentsFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected no attachments sidecar installed for an attachments-free backup")
	}
}

func TestRestoreWithoutAttachmentsSiblingRemovesExistingTargetSidecar(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	db.Close()

	if _, err := os.Stat(attachmentsBackupPath(snapPath)); !os.IsNotExist(err) {
		t.Fatalf("expected no attachments sibling at %s", attachmentsBackupPath(snapPath))
	}

	targetDir := t.TempDir()
	target, err := Init(ctx, InitOptions{Workspace: targetDir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	card, err := target.CreateCard(ctx, CreateCard{Title: "t", Type: CardTypeChore, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	if _, err := target.AddAttachment(ctx, AddAttachment{CardID: card.ID, Filename: "f.bin", Data: []byte("payload")}); err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}
	target.Close()

	attachTargetPath := filepath.Join(targetDir, ".bdd", attachmentsFileName)
	if _, err := os.Stat(attachTargetPath); err != nil {
		t.Fatalf("expected pre-existing attachments sidecar at %s: %v", attachTargetPath, err)
	}

	dbPath := filepath.Join(targetDir, ".bdd", "bdd.sqlite")
	if _, err := Restore(ctx, RestoreOptions{Path: dbPath, Source: snapPath}); err != nil {
		t.Fatalf("Restore() error = %v", err)
	}

	if _, err := os.Stat(attachTargetPath); !os.IsNotExist(err) {
		t.Fatalf("expected stale attachments sidecar to be removed after restoring an attachments-free snapshot, got err = %v", err)
	}

	// Restore replaces the main database too, so the pre-restore card no
	// longer exists; what matters here is that the workspace is left in a
	// consistent, attachments-free state (Attachments returns none, without
	// resurrecting the removed sidecar file) rather than with orphaned
	// sidecar data referencing cards that are gone.
	reopened, err := Open(ctx, OpenOptions{Path: dbPath})
	if err != nil {
		t.Fatalf("Open() after restore error = %v", err)
	}
	defer reopened.Close()

	attachments, err := reopened.Attachments(ctx, card.ID)
	if err != nil {
		t.Fatalf("Attachments() after restore error = %v", err)
	}
	if len(attachments) != 0 {
		t.Fatalf("Attachments() after restore = %+v, want none", attachments)
	}
	if _, err := os.Stat(attachTargetPath); !os.IsNotExist(err) {
		t.Fatalf("Attachments() must not have recreated the removed sidecar file")
	}
}

func TestRestoreFailsForCorruptAttachmentsSiblingBeforeInstallingAnything(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if _, err := db.CreateMemory(ctx, Remember{Key: "hello", Body: "world", Actor: "tester"}); err != nil {
		t.Fatalf("CreateMemory() error = %v", err)
	}
	snapPath := filepath.Join(dir, "snap.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	db.Close()

	if err := os.WriteFile(attachmentsBackupPath(snapPath), []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}

	targetDir := t.TempDir()
	target, err := Init(ctx, InitOptions{Workspace: targetDir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	target.Close()

	dbPath := filepath.Join(targetDir, ".bdd", "bdd.sqlite")
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := Restore(ctx, RestoreOptions{Path: dbPath, Source: snapPath}); err == nil {
		t.Fatal("Restore() error = nil, want an error for a corrupt attachments sibling")
	}

	after, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("target database changed despite Restore failing on a corrupt attachments sibling")
	}
	backupCandidate := filepath.Join(targetDir, ".bdd", DefaultSnapshotName)
	if _, err := os.Stat(backupCandidate); !os.IsNotExist(err) {
		t.Fatalf("expected no pre-restore backup at %s; validation should fail before any writes", backupCandidate)
	}
	if _, err := os.Stat(filepath.Join(targetDir, ".bdd", attachmentsFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected no attachments sidecar installed after a failed restore")
	}
}

func TestRestoreExplicitSourceResolvesAttachmentsSiblingRelativeToSource(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	card, err := db.CreateCard(ctx, CreateCard{Title: "t", Type: CardTypeChore, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	payload := []byte("payload from another directory")
	added, err := db.AddAttachment(ctx, AddAttachment{CardID: card.ID, Filename: "f.bin", Data: payload})
	if err != nil {
		t.Fatalf("AddAttachment() error = %v", err)
	}

	sourceDir := t.TempDir()
	snapPath := filepath.Join(sourceDir, "main.sqlite")
	if _, err := db.Snapshot(ctx, SnapshotOptions{Output: snapPath}); err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	db.Close()

	if _, err := os.Stat(attachmentsBackupPath(snapPath)); err != nil {
		t.Fatalf("expected attachments sibling beside %s: %v", snapPath, err)
	}

	freshDir := t.TempDir()
	if _, err := Restore(ctx, RestoreOptions{Workspace: freshDir, Source: snapPath}); err != nil {
		t.Fatalf("Restore() error = %v", err)
	}

	reopened, err := Open(ctx, OpenOptions{Path: filepath.Join(freshDir, ".bdd", "bdd.sqlite")})
	if err != nil {
		t.Fatalf("Open() after restore error = %v", err)
	}
	defer reopened.Close()

	data, err := reopened.AttachmentData(ctx, added.UUID)
	if err != nil {
		t.Fatalf("AttachmentData() after restore error = %v", err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("restored attachment data = %q, want %q", data, payload)
	}
}

func TestVerifyAttachmentsSnapshotFileRejectsNewerSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	futurePath := filepath.Join(dir, "future-attachments.sqlite")
	raw, err := sql.Open(sqlite.DriverName, futurePath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	if err := attachschema.Upgrade(ctx, raw); err != nil {
		raw.Close()
		t.Fatalf("attachschema.Upgrade() error = %v", err)
	}
	future := attachschema.CurrentVersion() + 1
	if _, err := raw.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(future)); err != nil {
		raw.Close()
		t.Fatalf("bumping user_version: %v", err)
	}
	raw.Close()

	version, err := verifyAttachmentsSnapshotFile(ctx, futurePath)
	if err != nil {
		t.Fatalf("verifyAttachmentsSnapshotFile() error = %v", err)
	}
	if version != future {
		t.Fatalf("verifyAttachmentsSnapshotFile() version = %d, want %d", version, future)
	}
}
