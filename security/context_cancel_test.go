package security_test

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	// Registers the "sqlite" driver the workspace databases use, so the
	// suite can hold the write lock with a second handle.
	_ "modernc.org/sqlite"

	"github.com/viq111/bdd/cli"
)

// TestDelegatedContextCancellationUnblocksLockedDatabase (AC8): with the
// database write lock held by another handle, the delegated mutation blocks
// in SQLite's busy wait — cancelling the runner_s context must make Run
// return promptly with a non-success exit code rather than hang. The wait
// below has a bounded timeout that fails the test on a hang.
func TestDelegatedContextCancellationUnblocksLockedDatabase(t *testing.T) {
	ws := t.TempDir()
	initWorkspace(t, ws, "sec")
	id := createCardDelegated(t, ws, "cancellation target")

	// Hold the write lock with a second handle: BEGIN IMMEDIATE on its own
	// pinned connection takes SQLite's writer lock and keeps it.
	lockDB, err := sql.Open("sqlite", filepath.Join(ws, ".bdd", "bdd.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer lockDB.Close()
	lockDB.SetMaxOpenConns(1)
	conn, err := lockDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
	}()

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		code   int
		stderr string
	}
	done := make(chan outcome, 1)
	go func() {
		var stderr bytes.Buffer
		code := cli.Runner{
			Profile:   cli.ProfileDelegated,
			Workspace: ws,
			Actor:     actor,
			Stdout:    &bytes.Buffer{},
			Stderr:    &stderr,
		}.Run(runCtx, []string{"note", id, "blocked on the write lock", "--silent"})
		done <- outcome{code: code, stderr: stderr.String()}
	}()

	// The note's write is now blocked on the lock (the busy timeout is 5s,
	// so it is certainly still blocked 300ms in): cancel the runner_s
	// context mid-operation.
	time.Sleep(300 * time.Millisecond)
	cancel()

	select {
	case out := <-done:
		if out.code == cli.ExitSuccess {
			t.Fatalf("note succeeded on a locked database after cancellation; the runner ignored its context")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return within 20s of context cancellation while the database was locked: the runner blocked instead of honoring the context")
	}

	// The cancelled mutation left no trace: the lock still belongs to the
	// other handle, and once it is released the card has no note.
	if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	shown := showCardDelegated(t, ws, id)
	if len(shown.Notes) != 0 {
		t.Fatalf("card has notes after the cancelled mutation: %+v", shown.Notes)
	}
}
