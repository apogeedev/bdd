package bdd

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apogeedev/bdd/internal/schema"
	_ "modernc.org/sqlite"
)

func TestInitCreatesWorkspaceDatabase(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected database at %s: %v", dbPath, err)
	}

	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer raw.Close()

	var prefix string
	if err := raw.QueryRowContext(ctx, "SELECT prefix FROM workspace WHERE singleton = 1").Scan(&prefix); err != nil {
		t.Fatalf("reading workspace row: %v", err)
	}
	if prefix != "bdd" {
		t.Fatalf("workspace.prefix = %q, want %q", prefix, "bdd")
	}

	v, err := schema.ReadVersion(ctx, raw)
	if err != nil {
		t.Fatalf("ReadVersion() error = %v", err)
	}
	if v != schema.CurrentVersion() {
		t.Fatalf("schema version = %d, want %d", v, schema.CurrentVersion())
	}
}

func TestInitHonorsExplicitDBPath(t *testing.T) {
	workspaceDir := t.TempDir()
	dbDir := t.TempDir()
	dbPath := filepath.Join(dbDir, "custom.sqlite")
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: workspaceDir, DBPath: dbPath, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	if db.Path() != dbPath {
		t.Fatalf("db.Path() = %q, want %q", db.Path(), dbPath)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected database at %s: %v", dbPath, err)
	}

	defaultPath := filepath.Join(workspaceDir, ".bdd", "bdd.sqlite")
	if _, err := os.Stat(defaultPath); err == nil {
		t.Fatalf("expected no database at workspace-derived path %s, DBPath should have taken precedence", defaultPath)
	}
}

func TestInitFailsIfDatabaseAlreadyExists(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("first Init() error = %v", err)
	}
	db.Close()

	_, err = Init(ctx, InitOptions{Workspace: dir, Prefix: "other"})
	if !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("second Init() error = %v, want ErrAlreadyExists", err)
	}
}

func TestInitFailsIfIncompatibleFileAlreadyExists(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".bdd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".bdd", "bdd.sqlite"), []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Init(context.Background(), InitOptions{Workspace: dir, Prefix: "bdd"})
	if !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("Init() error = %v, want ErrAlreadyExists", err)
	}
}

func TestInitRejectsInvalidPrefix(t *testing.T) {
	dir := t.TempDir()
	for _, prefix := range []string{"", "Bdd", "1bdd", "bdd space", "-bdd"} {
		_, err := Init(context.Background(), InitOptions{Workspace: dir, Prefix: prefix})
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("Init(prefix=%q) error = %v, want *ValidationError", prefix, err)
		}
		if prefix == "" {
			if verr.Detail != "" {
				t.Fatalf("Init(prefix=%q) Detail = %q, want empty for a genuinely missing value", prefix, verr.Detail)
			}
			continue
		}
		// A non-empty but malformed prefix was supplied, so the message must
		// not claim the field is missing.
		if verr.Detail == "" {
			t.Fatalf("Init(prefix=%q) Detail is empty, want an explanation of why the supplied prefix is invalid", prefix)
		}
		if msg := err.Error(); strings.Contains(msg, "missing required field") {
			t.Fatalf("Init(prefix=%q) error = %q, must not claim prefix is missing when a value was supplied", prefix, msg)
		}
	}
}

func TestOpenWithExplicitPath(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	init, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	init.Close()

	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")
	db, err := Open(ctx, OpenOptions{Path: dbPath})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	if db.path != dbPath {
		t.Fatalf("db.path = %q, want %q", db.path, dbPath)
	}
}

func TestOpenDoesNotMutateJournalMode(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	init, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	init.Close()

	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")

	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, "PRAGMA journal_mode = DELETE"); err != nil {
		raw.Close()
		t.Fatalf("PRAGMA journal_mode = DELETE: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	db, err := Open(ctx, OpenOptions{Path: dbPath})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	verify, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open(verify) error = %v", err)
	}
	defer verify.Close()

	var mode string
	if err := verify.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if mode != "delete" {
		t.Fatalf("journal_mode = %q, want %q (normal Open must not rewrite it)", mode, "delete")
	}
}

func TestOpenWithExplicitPathMissingReturnsNotFound(t *testing.T) {
	dir := t.TempDir()
	_, err := Open(context.Background(), OpenOptions{Path: filepath.Join(dir, "missing.sqlite")})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open() error = %v, want ErrNotFound", err)
	}
}

func TestOpenDiscoversWorkspaceWalkingUpward(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	init, err := Init(ctx, InitOptions{Workspace: root, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	init.Close()

	nested := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	db, err := Open(ctx, OpenOptions{Workspace: nested})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	wantPath := filepath.Join(root, ".bdd", "bdd.sqlite")
	if db.path != wantPath {
		t.Fatalf("db.path = %q, want %q", db.path, wantPath)
	}
}

func TestOpenDiscoveryNotFoundReturnsErrNotFound(t *testing.T) {
	dir := t.TempDir()
	_, err := Open(context.Background(), OpenOptions{Workspace: dir})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open() error = %v, want ErrNotFound", err)
	}
}

func TestOpenReturnsErrSchemaTooNewForNewerDatabase(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	init, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	init.Close()

	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, "PRAGMA user_version = 999999"); err != nil {
		t.Fatalf("bumping user_version: %v", err)
	}
	raw.Close()

	_, err = Open(ctx, OpenOptions{Path: dbPath})
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("Open() error = %v, want ErrSchemaTooNew", err)
	}
}

func TestOpenSucceedsAndUpgradeClearsTooOldSchema(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	dbPath := filepath.Join(dir, ".bdd", "bdd.sqlite")

	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	if err := raw.PingContext(ctx); err != nil {
		t.Fatalf("PingContext() error = %v", err)
	}
	raw.Close()

	db, err := Open(ctx, OpenOptions{Path: dbPath})
	if err != nil {
		t.Fatalf("Open() on schema-less database error = %v, want success (ErrSchemaTooOld is deferred to method calls)", err)
	}
	if !db.schemaTooOld {
		t.Fatal("schemaTooOld = false, want true for a fresh unversioned database")
	}

	if err := db.Upgrade(ctx); err != nil {
		t.Fatalf("Upgrade() error = %v", err)
	}
	if db.schemaTooOld {
		t.Fatal("schemaTooOld = true after Upgrade(), want false")
	}

	v, err := schema.ReadVersion(ctx, db.sql)
	if err != nil {
		t.Fatalf("ReadVersion() error = %v", err)
	}
	if v != schema.CurrentVersion() {
		t.Fatalf("schema version = %d, want %d", v, schema.CurrentVersion())
	}

	db.Close()
}

func TestConfigSetWorkspacePrefixUpdatesFutureCardIDsOnly(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	before, err := db.CreateCard(ctx, CreateCard{Title: "before", Type: CardTypeTask, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	if !strings.HasPrefix(before.ID, "bdd-") {
		t.Fatalf("before.ID = %q, want bdd- prefix", before.ID)
	}

	if err := db.ConfigSet(ctx, ConfigKeyWorkspacePrefix, "example-platform", "tester"); err != nil {
		t.Fatalf("ConfigSet(workspace.prefix) error = %v", err)
	}

	got, err := db.Prefix(ctx)
	if err != nil {
		t.Fatalf("Prefix() error = %v", err)
	}
	if got != "example-platform" {
		t.Fatalf("Prefix() = %q, want %q", got, "example-platform")
	}

	after, err := db.CreateCard(ctx, CreateCard{Title: "after", Type: CardTypeTask, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	if !strings.HasPrefix(after.ID, "example-platform-") {
		t.Fatalf("after.ID = %q, want example-platform- prefix", after.ID)
	}

	// The pre-existing card's ID is untouched by the prefix change, and both
	// old- and new-prefix cards remain fully usable: wire before as a parent
	// of after and confirm both are still readable.
	reread, err := db.GetCard(ctx, before.ID)
	if err != nil {
		t.Fatalf("GetCard(%q) error = %v", before.ID, err)
	}
	if reread.ID != before.ID {
		t.Fatalf("GetCard().ID = %q, want %q", reread.ID, before.ID)
	}

	if _, err := db.UpdateCard(ctx, before.ID, UpdateCard{AddParents: []string{after.ID}, Actor: "tester"}); err != nil {
		t.Fatalf("UpdateCard(add parent across prefixes) error = %v", err)
	}
	if _, err := db.AddNote(ctx, AddNote{CardID: before.ID, Body: "note on old-prefix card", Author: "tester"}); err != nil {
		t.Fatalf("AddNote(%q) error = %v", before.ID, err)
	}
	if _, err := db.Events(ctx, before.ID); err != nil {
		t.Fatalf("Events(%q) error = %v", before.ID, err)
	}

	// Label the old-prefix card and confirm it is set.
	labeled, err := db.UpdateCard(ctx, before.ID, UpdateCard{AddLabels: []string{"cross-prefix"}, Actor: "tester"})
	if err != nil {
		t.Fatalf("UpdateCard(add label) error = %v", err)
	}
	if !slices.Contains(labeled.Labels, "cross-prefix") {
		t.Fatalf("labeled.Labels = %v, want to contain %q", labeled.Labels, "cross-prefix")
	}

	// Wire the old-prefix card as a parent of a second new-prefix card...
	afterAsChild, err := db.CreateCard(ctx, CreateCard{Title: "after-as-child", Type: CardTypeTask, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	if _, err := db.UpdateCard(ctx, afterAsChild.ID, UpdateCard{AddParents: []string{before.ID}, Actor: "tester"}); err != nil {
		t.Fatalf("UpdateCard(old-prefix card as parent) error = %v", err)
	}
	afterAsChildReread, err := db.GetCard(ctx, afterAsChild.ID)
	if err != nil {
		t.Fatalf("GetCard(%q) error = %v", afterAsChild.ID, err)
	}
	if !hasCardRef(afterAsChildReread.Parents, before.ID) {
		t.Fatalf("afterAsChild.Parents = %v, want to contain %q", afterAsChildReread.Parents, before.ID)
	}

	// ...and as a child of a third new-prefix card, confirming both directions work.
	afterAsParent, err := db.CreateCard(ctx, CreateCard{Title: "after-as-parent", Type: CardTypeTask, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	if _, err := db.UpdateCard(ctx, before.ID, UpdateCard{AddParents: []string{afterAsParent.ID}, Actor: "tester"}); err != nil {
		t.Fatalf("UpdateCard(old-prefix card as child) error = %v", err)
	}
	beforeReread, err := db.GetCard(ctx, before.ID)
	if err != nil {
		t.Fatalf("GetCard(%q) error = %v", before.ID, err)
	}
	if !hasCardRef(beforeReread.Parents, afterAsParent.ID) {
		t.Fatalf("before.Parents = %v, want to contain %q", beforeReread.Parents, afterAsParent.ID)
	}
}

func hasCardRef(refs []CardRef, id string) bool {
	for _, r := range refs {
		if r.ID == id {
			return true
		}
	}
	return false
}

func TestConfigSetWorkspacePrefixToCurrentValueSucceeds(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	if err := db.ConfigSet(ctx, ConfigKeyWorkspacePrefix, "bdd", "tester"); err != nil {
		t.Fatalf("ConfigSet(workspace.prefix) error = %v, want nil", err)
	}
	got, err := db.Prefix(ctx)
	if err != nil {
		t.Fatalf("Prefix() error = %v", err)
	}
	if got != "bdd" {
		t.Fatalf("Prefix() = %q, want %q", got, "bdd")
	}
}

func TestConfigSetWorkspacePrefixRejectsInvalidValue(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	for _, prefix := range []string{"", "Bdd", "1bdd", "bdd space", "-bdd", "has_underscore", strings.Repeat("a", 33)} {
		err := db.ConfigSet(ctx, ConfigKeyWorkspacePrefix, prefix, "tester")
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("ConfigSet(workspace.prefix=%q) error = %v, want *ValidationError", prefix, err)
		}
		if prefix == "" {
			if verr.Detail != "" {
				t.Fatalf("ConfigSet(workspace.prefix=%q) Detail = %q, want empty for a genuinely missing value", prefix, verr.Detail)
			}
		} else if verr.Detail == "" {
			t.Fatalf("ConfigSet(workspace.prefix=%q) Detail is empty, want an explanation of why the supplied prefix is invalid", prefix)
		}

		got, err := db.Prefix(ctx)
		if err != nil {
			t.Fatalf("Prefix() error = %v", err)
		}
		if got != "bdd" {
			t.Fatalf("Prefix() after rejected ConfigSet(%q) = %q, want unchanged %q", prefix, got, "bdd")
		}
	}
}

func TestConfigUnsetWorkspacePrefixIsRejected(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	err = db.ConfigUnset(ctx, ConfigKeyWorkspacePrefix, "tester")
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("ConfigUnset(workspace.prefix) error = %v, want ErrInvalidArgument", err)
	}

	got, err := db.Prefix(ctx)
	if err != nil {
		t.Fatalf("Prefix() error = %v", err)
	}
	if got != "bdd" {
		t.Fatalf("Prefix() after rejected unset = %q, want unchanged %q", got, "bdd")
	}
}

// TestConfigSetWorkspacePrefixIsLiveAcrossHandles is the regression test for
// the removed sync.Once prefix cache: a *DB handle that has already created
// a card must observe a prefix change made through a *different* handle on
// its very next CreateCard, with no restart, reopen, or explicit refresh.
func TestConfigSetWorkspacePrefixIsLiveAcrossHandles(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	dbA, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer dbA.Close()

	firstFromA, err := dbA.CreateCard(ctx, CreateCard{Title: "first", Type: CardTypeTask, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() error = %v", err)
	}
	if !strings.HasPrefix(firstFromA.ID, "bdd-") {
		t.Fatalf("firstFromA.ID = %q, want bdd- prefix", firstFromA.ID)
	}

	dbB, err := Open(ctx, OpenOptions{Workspace: dir})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer dbB.Close()

	if err := dbB.ConfigSet(ctx, ConfigKeyWorkspacePrefix, "example-platform", "tester"); err != nil {
		t.Fatalf("ConfigSet(workspace.prefix) on handle B error = %v", err)
	}

	secondFromA, err := dbA.CreateCard(ctx, CreateCard{Title: "second", Type: CardTypeTask, CreatedBy: "tester"})
	if err != nil {
		t.Fatalf("CreateCard() on handle A after B's prefix change error = %v", err)
	}
	if !strings.HasPrefix(secondFromA.ID, "example-platform-") {
		t.Fatalf("secondFromA.ID = %q, want example-platform- prefix (handle A must not cache the old prefix)", secondFromA.ID)
	}
}

func TestConfigSetWorkspacePrefixRecordsAuditEvent(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer db.Close()

	if err := db.ConfigSet(ctx, ConfigKeyWorkspacePrefix, "example-platform", "tester"); err != nil {
		t.Fatalf("ConfigSet(workspace.prefix) error = %v", err)
	}

	var payload string
	row := db.sql.QueryRowContext(ctx, `SELECT payload_json FROM events WHERE subject_kind = 'config' AND subject_key = ? ORDER BY id DESC LIMIT 1`, ConfigKeyWorkspacePrefix)
	if err := row.Scan(&payload); err != nil {
		t.Fatalf("querying config event: %v", err)
	}
	if !strings.Contains(payload, `"previous":"bdd"`) {
		t.Fatalf("payload = %q, want it to contain previous=\"bdd\"", payload)
	}
	if !strings.Contains(payload, `"value":"example-platform"`) {
		t.Fatalf("payload = %q, want it to contain value=\"example-platform\"", payload)
	}

	// workspace.prefix is virtual: the authoritative value lives only in
	// the workspace singleton column, never as a row in the generic config
	// table. Assert this directly against the table, not just through the
	// ConfigList projection, so a regression that also persists a generic
	// row is caught even though ConfigList would still report one entry.
	var genericRows int
	row = db.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM config WHERE key = ?`, ConfigKeyWorkspacePrefix)
	if err := row.Scan(&genericRows); err != nil {
		t.Fatalf("querying config table: %v", err)
	}
	if genericRows != 0 {
		t.Fatalf("config table rows named %q = %d, want 0", ConfigKeyWorkspacePrefix, genericRows)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	db, err := Init(ctx, InitOptions{Workspace: dir, Prefix: "bdd"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("second Close() error = %v, want nil", err)
	}
}
