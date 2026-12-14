package schema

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

var set = migrator.NewSet("schema", migrationFS, "migrations")

// Migrations returns every embedded migration, ordered ascending by
// version.
func Migrations() []Migration {
	return set.Migrations()
}

// CurrentVersion is the schema version this build of bdd expects a database
// to be at after every migration has been applied.
func CurrentVersion() int {
	return set.CurrentVersion()
}

// ReadVersion reads the database's schema version via PRAGMA user_version.
// It performs no other database work, per the fast-open budget: normal
// opens must not query schema_versions or otherwise touch the schema.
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
