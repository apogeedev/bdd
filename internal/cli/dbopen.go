package cli

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/apogeedev/bdd"
)

// KeyResult is the JSON result of a command whose only output is the key it
// operated on (bdd memory remove, bdd rune remove, and similar deletions).
type KeyResult struct {
	Key string `json:"key"`
}

// delegatedDBRelPath is the workspace-relative location of the bdd database,
// spelled locally rather than by exporting the root package's bddDirName/
// bddFileName constants, so the public API surface stays unchanged. The
// package's not-found diagnostic below already uses the same wording.
const delegatedDBRelPath = ".bdd/bdd.sqlite"

// openDB opens the workspace database resolved by g, writing a diagnostic
// and returning the mapped exit code on failure. Callers check for a nil db
// to detect failure:
//
//	db, code := openDB(ctx, g, "memory create", s)
//	if db == nil {
//		return code
//	}
//	defer db.Close()
//
// Under the delegated policy the database is opened at the exact
// <workspace>/.bdd/bdd.sqlite path via OpenOptions.Path: there is no upward
// directory walk, so the embedding caller can never silently operate on an
// ancestor workspace it did not name. The local profile keeps the upward
// walk unchanged.
func openDB(ctx context.Context, g GlobalFlags, cmdName string, s *Streams) (*bdd.DB, int) {
	opts := bdd.OpenOptions{Workspace: g.Workspace}
	if g.Policy.Delegated {
		opts = bdd.OpenOptions{Path: filepath.Join(g.Workspace, delegatedDBRelPath)}
	}
	db, err := bdd.Open(ctx, opts)
	if err != nil {
		// Workspace discovery found no database anywhere up the
		// directory tree (or the exact delegated path does not
		// exist). Replace the raw "walking up from ...: not found"
		// wording with an actionable message.
		if errors.Is(err, bdd.ErrNotFound) {
			s.Errorf("bdd: %s: bdd: no .bdd/bdd.sqlite found, init database with bdd init\n", cmdName)
		} else {
			s.Errorf("bdd: %s: %v\n", cmdName, err)
		}
		return nil, ExitCode(err)
	}
	return db, ExitSuccess
}
