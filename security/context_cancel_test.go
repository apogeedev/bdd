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

	"github.com/apogeedev/bdd/cli"
	"github.com/apogeedev/bdd/internal/sqlite"
)

// TestDelegatedContextCancellationUnblocksLockedDatabase (AC8): with the
// database write lock held by another handle, the delegated mutation is
// blocked in SQLite's busy wait — cancelling the runner_s context must
// make Run return promptly with a non-success exit code rather than hang.
//
// The ordinary lock-expiry path must not be able to masquerade as a
// cancellation path, so the test controls the timeout instead of accepting
// whatever the production budget produces: it overrides the retry config
// to a 100ms busy_timeout across a 30-attempt retry budget (~10s without
// cancellation), so
//
//   - a runner that honours its context returns at the first SQLite
//     boundary after cancellation — the current attempt's busy wait
//     expiry (<=100ms) or the retry backoff select — i.e. well within
//     the 3s bound asserted below, and
//   - a runner that ignored cancellation could only return a non-success
//     code by grinding through all 30 attempts (>= ~10s), so it cannot
//     pass the bound.
//
// Controlling the budget is necessary because the busy wait inside
// sqlite3_step is not interruptible: measured on modernc.org/sqlite
// v1.53.0, sqlite3_interrupt (wired by the driver on context
// cancellation) does not break a write-lock busy wait mid-step, so under
// the production 5s busy timeout a cancelled run only returns at that
// expiry (~5s) and is indistinguishable from a runner that ignored its
// context until the retries exhausted. The override is the suite's
// environment control, not an internal-API assertion; every Run here is
// still the public cli.Runner.
func TestDelegatedContextCancellationUnblocksLockedDatabase(t *testing.T) {
	restore := sqlite.SetRetryConfigForTest(sqlite.RetryConfig{
		MaxAttempts:   30,
		BaseDelay:     200 * time.Millisecond,
		MaxDelay:      500 * time.Millisecond,
		BusyTimeoutMS: 100,
	})
	defer restore()

	ws := t.TempDir()
	initWorkspace(t, ws, "sec")
	id := createCardDelegated(t, ws, "cancellation target")

	// Hold the write lock with a second handle: BEGIN IMMEDIATE on its own
	// pinned connection takes SQLite's writer lock and keeps it. The
	// handle is opened directly (busy_timeout defaults to 0), so the
	// controlled budget above does not weaken the lock fixture.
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
		code    int
		stderr  string
		elapsed time.Duration
	}
	done := make(chan outcome, 1)
	go func() {
		var stderr bytes.Buffer
		start := time.Now()
		code := cli.Runner{
			Profile:   cli.ProfileDelegated,
			Workspace: ws,
			Actor:     actor,
			Stdout:    &bytes.Buffer{},
			Stderr:    &stderr,
		}.Run(runCtx, []string{"note", id, "blocked on the write lock", "--silent"})
		done <- outcome{code: code, stderr: stderr.String(), elapsed: time.Since(start)}
	}()

	// 300ms into the blocked note the whole 30-attempt budget (~10s) is
	// still ahead of the run: if it returned here the lock fixture
	// failed to hold, and the cancellation below would prove nothing.
	select {
	case out := <-done:
		t.Fatalf("Run finished in %.2fs, before the 300ms cancellation point (exit %d, stderr %q): the write-lock fixture did not hold",
			out.elapsed.Seconds(), out.code, out.stderr)
	case <-time.After(300 * time.Millisecond):
	}
	cancelAt := time.Now()
	cancel()

	// The note's write is blocked on the lock with a ~10s retry budget:
	// a context-honoring runner returns at the first attempt boundary
	// after the cancellation (~<=1s here); a runner that ignored its
	// context could not return before exhausting the ~10s budget, so
	// the 3s bound below fails on exactly that regression.
	select {
	case out := <-done:
		if elapsed := time.Since(cancelAt); elapsed > 3*time.Second {
			t.Fatalf("Run returned %v after context cancellation, want promptly (within 3s; the retry budget without cancellation is ~10s): the runner ignored its context", elapsed)
		}
		if out.code == cli.ExitSuccess {
			t.Fatalf("note succeeded on a locked database after cancellation; the runner ignored its context")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return within 3s of context cancellation while the database was locked: the runner blocked instead of honoring the context (a ~10s retry budget was active, so ordinary lock expiry cannot explain the delay)")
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
