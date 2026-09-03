package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubWorktreeStat replaces the package-level worktreeStat indirection with
// a counting stub that delegates to the real os.Stat, restoring the original
// via t.Cleanup. The returned pointer is the number of filesystem metadata
// lookups formatWorktreeDisplay performs while the stub is installed.
func stubWorktreeStat(t *testing.T) *int {
	t.Helper()
	calls := 0
	orig := worktreeStat
	worktreeStat = func(p string) (os.FileInfo, error) {
		calls++
		return os.Stat(p)
	}
	t.Cleanup(func() { worktreeStat = orig })
	return &calls
}

// worktreeLineValue extracts the rendered worktree value from human show
// output, failing the test if the line is absent.
func worktreeLineValue(t *testing.T, out string) string {
	t.Helper()
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.HasPrefix(line, "worktree:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "worktree:"))
		}
	}
	t.Fatalf("human show output has no worktree line:\n%s", out)
	return ""
}

// createDelegatedCardWithWorktree creates a card under the delegated profile
// with the given worktree value and returns its id.
func createDelegatedCardWithWorktree(t *testing.T, dir, worktree string) string {
	t.Helper()
	args := []string{"create", "worktree metadata card", "--type", "task", "--acceptance", "x", "--json"}
	if worktree != "" {
		args = append(args, "--worktree", worktree)
	}
	code, stdout, stderr := runDelegated(t, args, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("delegated create exit = %d, stderr = %q", code, stderr)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(stdout), &created); err != nil || created.ID == "" {
		t.Fatalf("delegated create output = %q (err %v)", stdout, err)
	}
	return created.ID
}

// delegatedShowWorktree renders a human-form delegated show and returns the
// worktree line's value.
func delegatedShowWorktree(t *testing.T, dir, id string) string {
	t.Helper()
	code, stdout, stderr := runDelegated(t, []string{"show", id}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("delegated show exit = %d, stderr = %q", code, stderr)
	}
	return worktreeLineValue(t, stdout)
}

// localShowWorktree renders a human-form local-profile show and returns the
// worktree line's value.
func localShowWorktree(t *testing.T, dir, id string) string {
	t.Helper()
	stdout, _ := runCLI(t, dir, ExitSuccess, "show", id)
	return worktreeLineValue(t, stdout)
}

// TestDelegatedShowWorktreeVerbatimNeverStat (bdd-k2w4ws AC1/AC2/AC3)
// verifies that human-form delegated show renders the stored worktree
// verbatim — existing absolute, nonexistent absolute, relative, and empty —
// without performing any filesystem metadata lookup for the stored value.
func TestDelegatedShowWorktreeVerbatimNeverStat(t *testing.T) {
	dir := initTestWorkspace(t)
	existing := filepath.Join(dir, "sentinel-existing")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	nonexistent := filepath.Join(dir, "sentinel-missing")
	relative := "rel-missing-worktree"

	existingID := createDelegatedCardWithWorktree(t, dir, existing)
	nonexistentID := createDelegatedCardWithWorktree(t, dir, nonexistent)
	relativeID := createDelegatedCardWithWorktree(t, dir, relative)
	emptyID := createDelegatedCardWithWorktree(t, dir, "")

	statCalls := stubWorktreeStat(t)

	for _, tc := range []struct {
		name string
		id   string
		want string
	}{
		{"existing absolute", existingID, existing},
		{"nonexistent absolute", nonexistentID, nonexistent},
		{"relative unresolved", relativeID, relative},
		{"empty", emptyID, "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := delegatedShowWorktree(t, dir, tc.id); got != tc.want {
				t.Fatalf("worktree line = %q, want stored value %q verbatim", got, tc.want)
			}
		})
	}

	if *statCalls != 0 {
		t.Fatalf("worktreeStat called %d times across delegated shows, want 0", *statCalls)
	}
}

// TestDelegatedWorktreeFlagsAccepted (bdd-k2w4ws AC4) verifies that
// delegated create --worktree and update --worktree still accept absolute
// and relative values: the delegated rule table is unchanged and the stored
// metadata round-trips.
func TestDelegatedWorktreeFlagsAccepted(t *testing.T) {
	dir := initTestWorkspace(t)

	absolute := filepath.Join(dir, "update-abs")
	created := createDelegatedCardWithWorktree(t, dir, absolute)

	relative := "update-rel"
	code, stdout, stderr := runDelegated(t, []string{"update", created, "--worktree", relative}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("delegated update --worktree exit = %d, stderr = %q", code, stderr)
	}
	if want := "updated " + created; strings.TrimSpace(stdout) != want {
		t.Fatalf("update stdout = %q, want %q", stdout, want)
	}

	code, stdout, stderr = runDelegated(t, []string{"show", created, "--json"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("delegated show exit = %d, stderr = %q", code, stderr)
	}
	var shown ShowResult
	if err := json.Unmarshal([]byte(stdout), &shown); err != nil {
		t.Fatalf("unmarshal show output %q: %v", stdout, err)
	}
	if shown.Worktree != relative {
		t.Fatalf("Worktree = %q, want the updated relative value %q", shown.Worktree, relative)
	}
}

// TestLocalShowWorktreeAnnotationPreserved (bdd-k2w4ws AC5) verifies the
// local profile's presence annotation is untouched: an existing absolute
// worktree renders unannotated, a nonexistent one gains the " (not present
// locally)" annotation, and in both cases the presence check really does
// consult the filesystem through the worktreeStat indirection.
func TestLocalShowWorktreeAnnotationPreserved(t *testing.T) {
	dir := initTestWorkspace(t)
	existing := filepath.Join(dir, "local-existing")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	nonexistent := filepath.Join(dir, "local-missing")

	existingID := createCard(t, dir, "--type", "task", "--acceptance", "x", "--worktree", existing, "local existing")
	nonexistentID := createCard(t, dir, "--type", "task", "--acceptance", "x", "--worktree", nonexistent, "local missing")

	statCalls := stubWorktreeStat(t)

	if got := localShowWorktree(t, dir, existingID); got != existing {
		t.Fatalf("existing worktree line = %q, want unannotated %q", got, existing)
	}
	if got := localShowWorktree(t, dir, nonexistentID); got != nonexistent+" (not present locally)" {
		t.Fatalf("nonexistent worktree line = %q, want annotation", got)
	}
	if *statCalls != 2 {
		t.Fatalf("worktreeStat called %d times across local shows, want 2", *statCalls)
	}
}

// TestShowJSONAndSilentUnchangedBothProfiles (bdd-k2w4ws AC6) verifies that
// JSON and silent output are identical under both profiles: --json reports
// worktree as exactly the stored string and --silent prints only the id.
// Each profile is driven through its own invocation path — runCLI for local,
// runDelegated for delegated — so the delegated assertions exercise the
// delegated runner rather than the local one.
func TestShowJSONAndSilentUnchangedBothProfiles(t *testing.T) {
	dir := initTestWorkspace(t)
	stored := filepath.Join(dir, "json-missing")

	localID := createCard(t, dir, "--type", "task", "--acceptance", "x", "--worktree", stored, "local json")
	delegatedID := createDelegatedCardWithWorktree(t, dir, stored)

	// invokeShow renders `show <id> <mode...>` through the profile's own
	// invocation path and returns stdout.
	for _, tc := range []struct {
		name       string
		id         string
		invokeShow func(t *testing.T, dir, id string, mode ...string) string
	}{
		{"local profile", localID, func(t *testing.T, dir, id string, mode ...string) string {
			args := append([]string{"show", id}, mode...)
			stdout, _ := runCLI(t, dir, ExitSuccess, args...)
			return stdout
		}},
		{"delegated profile", delegatedID, func(t *testing.T, dir, id string, mode ...string) string {
			args := append([]string{"show", id}, mode...)
			code, stdout, stderr := runDelegated(t, args, dir, "runner-actor")
			if code != ExitSuccess {
				t.Fatalf("delegated show exit = %d, stderr = %q", code, stderr)
			}
			return stdout
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout := tc.invokeShow(t, dir, tc.id, "--json")
			var shown ShowResult
			if err := json.Unmarshal([]byte(stdout), &shown); err != nil {
				t.Fatalf("unmarshal show output %q: %v", stdout, err)
			}
			if shown.Worktree != stored {
				t.Fatalf("JSON worktree = %q, want exactly the stored string %q", shown.Worktree, stored)
			}

			stdout = tc.invokeShow(t, dir, tc.id, "--silent")
			if got := strings.TrimSpace(stdout); got != tc.id {
				t.Fatalf("silent show stdout = %q, want only the id %q", got, tc.id)
			}
		})
	}
}
