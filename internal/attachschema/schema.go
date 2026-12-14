// Package attachschema is the migration set for the attachments sidecar
// database (<workspace>/.bdd/attachments.sqlite), versioned and embedded
// independently of internal/schema (the main bdd.sqlite schema) so the two
// files never share a version number or a migration history. Both packages
// share their migration-discovery and upgrade engine via internal/migrator.
package attachschema

import (
	"context"
	"database/sql"
	"embed"

	"github.com/apogeedev/bdd/internal/migrator"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Migration is one numbered schema upgrade.
type Migration = migrator.Migration

var set = migrator.NewSet("attachschema", migrationFS, "migrations")

// Migrations returns every embedded migration, ordered ascending by
// version.
func Migrations() []Migration {
	return set.Migrations()
}

// CurrentVersion is the schema version this build of bdd expects the
// attachments sidecar to be at after every migration has been applied.
func CurrentVersion() int {
	return set.CurrentVersion()
}

// ReadVersion reads the database's schema version via PRAGMA user_version.
func ReadVersion(ctx context.Context, db *sql.DB) (int, error) {
	return set.ReadVersion(ctx, db)
}

// Upgrade applies every migration with a version greater than the
// database's current PRAGMA user_version, in order, each in its own
// transaction that also records the new version (in both PRAGMA
// user_version and the schema_versions table) before committing. Upgrade is
// a no-op if the database is already at CurrentVersion.
func Upgrade(ctx context.Context, db *sql.DB) error {
	return set.Upgrade(ctx, db)
}
