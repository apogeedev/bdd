package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apogeedev/bdd"
)

// runDelegated invokes Run under the delegated policy with the embedding
// caller's authoritative workspace and actor.
func runDelegated(t *testing.T, args []string, workspace, actor string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{
		Args:      args,
		Stdin:     strings.NewReader(""),
		Stdout:    &stdout,
		Stderr:    &stderr,
		Version:   "dev",
		Commit:    "unspecified",
		Policy:    Policy{Delegated: true},
		Workspace: workspace,
		Actor:     actor,
	})
	return code, stdout.String(), stderr.String()
}

// runLocalFlag invokes Run under the local profile, targeting dir via
// --workspace.
func runLocalFlag(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	withWorkspace := append([]string{"--workspace", dir}, args...)
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{
		Args:    withWorkspace,
		Stdin:   strings.NewReader(""),
		Stdout:  &stdout,
		Stderr:  &stderr,
		Version: "dev",
		Commit:  "unspecified",
	})
	return code, stdout.String(), stderr.String()
}

// delegatedCardCount counts cards via a delegated list, proving the
// invocation read the authoritative workspace.
func delegatedCardCount(t *testing.T, dir string) int {
	t.Helper()
	code, stdout, stderr := runDelegated(t, []string{"list", "--json", "--limit", "0"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("Run(list) exit = %d, stderr = %q", code, stderr)
	}
	var cards []map[string]any
	if err := json.Unmarshal([]byte(stdout), &cards); err != nil {
		t.Fatalf("unmarshal list output %q: %v", stdout, err)
	}
	return len(cards)
}

// createCardDelegated creates a card under the delegated policy and returns
// its id.
func createCardDelegated(t *testing.T, dir, actor, title string) string {
	t.Helper()
	code, stdout, stderr := runDelegated(t, []string{"create", title, "--type", "task", "--acceptance", "x", "--json"}, dir, actor)
	if code != ExitSuccess {
		t.Fatalf("Run(create) exit = %d, stderr = %q", code, stderr)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(stdout), &created); err != nil {
		t.Fatalf("unmarshal create output %q: %v", stdout, err)
	}
	return created.ID
}

// delegatedHistoryActors returns the actor recorded on every history event
// of cardID, read through a delegated invocation of the authoritative
// workspace.
func delegatedHistoryActors(t *testing.T, dir, cardID string) []string {
	t.Helper()
	code, stdout, stderr := runDelegated(t, []string{"history", cardID, "--json"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("Run(history) exit = %d, stderr = %q", code, stderr)
	}
	var events []EventResult
	if err := json.Unmarshal([]byte(stdout), &events); err != nil {
		t.Fatalf("unmarshal history output %q: %v", stdout, err)
	}
	actors := make([]string, 0, len(events))
	for _, e := range events {
		actors = append(actors, e.Actor)
	}
	return actors
}

// TestDelegatedUsesAuthoritativeWorkspaceAndActor (AC1) verifies that the
// workspace and actor of a delegated invocation are exactly the values the
// embedding caller supplied: a conflicting BDD_WORKSPACE must not redirect
// the mutation, and a conflicting BDD_ACTOR must not reach the audit trail.
func TestDelegatedUsesAuthoritativeWorkspaceAndActor(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	initWorkspace(t, dir)
	initWorkspace(t, other)

	t.Setenv("BDD_WORKSPACE", other)
	t.Setenv("BDD_ACTOR", "spoofed-actor")

	cardID := createCardDelegated(t, dir, "runner-actor", "authoritative")

	if got := delegatedHistoryActors(t, dir, cardID); len(got) != 1 || got[0] != "runner-actor" {
		t.Fatalf("history actors = %v, want [runner-actor]", got)
	}

	// The mutation landed in the authoritative workspace and nowhere else.
	if got := delegatedCardCount(t, dir); got != 1 {
		t.Fatalf("authoritative workspace has %d cards, want 1", got)
	}
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"list", "--json", "--limit", "0", "--workspace", other}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(list other) exit = %d, stderr = %q", code, stderr.String())
	}
	var cards []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &cards); err != nil {
		t.Fatalf("unmarshal list output %q: %v", stdout.String(), err)
	}
	if len(cards) != 0 {
		t.Fatalf("env-named workspace has %d cards, want 0", len(cards))
	}
}

// TestDelegatedRejectsReservedGlobalFlags (AC2) verifies that --workspace,
// -C, and --actor are usage errors under the delegated policy in every
// position and form, and that the rejection performs no mutation.
func TestDelegatedRejectsReservedGlobalFlags(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)
	createCardDelegated(t, dir, "runner-actor", "existing")

	createArgs := []string{"create", "sneaky", "--type", "task", "--acceptance", "x"}
	cases := []struct {
		name string
		args []string
	}{
		{"--workspace before subcommand", append([]string{"--workspace", dir}, createArgs...)},
		{"--workspace after subcommand", append(append([]string{}, createArgs...), "--workspace", dir)},
		{"--workspace repeated", append(append([]string{"--workspace", dir}, createArgs...), "--workspace", dir)},
		{"--workspace inline value", append([]string{"--workspace=" + dir}, createArgs...)},
		{"-C before subcommand", append([]string{"-C", dir}, createArgs...)},
		{"-C after subcommand", append(append([]string{}, createArgs...), "-C", dir)},
		{"-C repeated", append(append([]string{"-C", dir}, createArgs...), "-C", dir)},
		{"-C inline value", append([]string{"-C=" + dir}, createArgs...)},
		{"--actor before subcommand", append([]string{"--actor", "sneaky-actor"}, createArgs...)},
		{"--actor after subcommand", append(append([]string{}, createArgs...), "--actor", "sneaky-actor")},
		{"--actor repeated", append(append([]string{"--actor", "sneaky-actor"}, createArgs...), "--actor", "other-sneaky")},
		{"--actor inline value", append([]string{"--actor=sneaky-actor"}, createArgs...)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runDelegated(t, tc.args, dir, "runner-actor")
			if code != ExitUsage {
				t.Fatalf("exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
			}
			if !strings.Contains(stderr, "cannot override") {
				t.Fatalf("stderr = %q, want an override-rejection diagnostic", stderr)
			}
			if got := delegatedCardCount(t, dir); got != 1 {
				t.Fatalf("workspace has %d cards after rejected invocation, want 1 (no mutation)", got)
			}
		})
	}
}

// TestDelegatedIgnoresAmbientEnvironment (AC3) verifies that
// BDD_WORKSPACE, BDD_ACTOR, and BDD_NO_HOOKS have no effect on a delegated
// invocation: the resolved workspace, the recorded actor, and hook behavior
// all come from the embedding caller.
func TestDelegatedIgnoresAmbientEnvironment(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	initWorkspace(t, dir)
	initWorkspace(t, other)

	out := filepath.Join(dir, "hook-out.log")
	enableHooks(t, dir, `
version: 1
hooks:
  - event: status-change
    command: `+mustCommandJSON(t, recordingHookCommand(t, out))+`
`)

	t.Setenv("BDD_WORKSPACE", other)
	t.Setenv("BDD_ACTOR", "spoofed-actor")
	t.Setenv("BDD_NO_HOOKS", "1")

	// status reports the authoritative workspace with the runner source.
	code, stdout, stderr := runDelegated(t, []string{"status", "--json"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("Run(status) exit = %d, stderr = %q", code, stderr)
	}
	var status StatusResult
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("unmarshal status output %q: %v", stdout, err)
	}
	if status.Workspace != dir {
		t.Fatalf("workspace = %q, want %q", status.Workspace, dir)
	}
	if status.WorkspaceSource != delegatedWorkspaceSource {
		t.Fatalf("workspace_source = %q, want %q", status.WorkspaceSource, delegatedWorkspaceSource)
	}
	if status.Database != filepath.Join(dir, ".bdd", "bdd.sqlite") {
		t.Fatalf("database = %q, want %q", status.Database, filepath.Join(dir, ".bdd", "bdd.sqlite"))
	}

	// The recorded actor is the authoritative one, not BDD_ACTOR's.
	cardID := createCardDelegated(t, dir, "runner-actor", "env ignored")
	if got := delegatedHistoryActors(t, dir, cardID); len(got) != 1 || got[0] != "runner-actor" {
		t.Fatalf("history actors = %v, want [runner-actor]", got)
	}

	// BDD_NO_HOOKS has no effect: hooks are off under the delegated policy
	// regardless, and the config-enabled gate still reports enabled.
	if lines := readHookLines(t, out); len(lines) != 0 {
		t.Fatalf("hook fired %d times under delegated policy, want 0", len(lines))
	}
	code, stdout, stderr = runDelegated(t, []string{"status", "--json"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("Run(status) exit = %d, stderr = %q", code, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("unmarshal status output %q: %v", stdout, err)
	}
	if !status.Hooks.Enabled {
		t.Fatalf("hooks.enabled = false, want true (config gate untouched)")
	}
	if status.Hooks.Active {
		t.Fatalf("hooks.active = true, want false under delegated policy")
	}
}

// TestDelegatedOpensExactWorkspaceRoot (AC4) verifies that a delegated
// invocation never walks upward: a workspace directory without its own
// .bdd/bdd.sqlite fails even when an ancestor is a valid workspace, while
// the local profile still resolves the ancestor unchanged.
func TestDelegatedOpensExactWorkspaceRoot(t *testing.T) {
	root := t.TempDir()
	initWorkspace(t, root)
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runDelegated(t, []string{"status"}, sub, "runner-actor")
	if code != ExitNotFound {
		t.Fatalf("delegated status exit = %d, want %d (stdout=%q stderr=%q)", code, ExitNotFound, stdout, stderr)
	}
	if !strings.Contains(stderr, "no .bdd/bdd.sqlite found") {
		t.Fatalf("stderr = %q, want the not-found diagnostic", stderr)
	}

	// Control: the exact authoritative root works.
	code, stdout, stderr = runDelegated(t, []string{"status", "--json"}, root, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("delegated status at root exit = %d, stderr = %q", code, stderr)
	}

	// The local profile still walks up to the ancestor workspace.
	code, stdout, stderr = runLocalFlag(t, sub, "status", "--json")
	if code != ExitSuccess {
		t.Fatalf("local status exit = %d, stderr = %q", code, stderr)
	}
	var status StatusResult
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("unmarshal status output %q: %v", stdout, err)
	}
	if status.Workspace != root {
		t.Fatalf("local profile workspace = %q, want ancestor %q", status.Workspace, root)
	}
}

// TestDelegatedRequiresActor (AC5) verifies that an empty authoritative
// actor is a usage error rejected before the command dispatches: even a
// mutating command records nothing.
func TestDelegatedRequiresActor(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)

	code, stdout, stderr := runDelegated(t, []string{"create", "no actor", "--type", "task", "--acceptance", "x"}, dir, "")
	if code != ExitUsage {
		t.Fatalf("create exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
	}
	if !strings.Contains(stderr, "actor") {
		t.Fatalf("stderr = %q, want an actor-required diagnostic", stderr)
	}
	code, _, _ = runDelegated(t, []string{"status"}, dir, "")
	if code != ExitUsage {
		t.Fatalf("status exit = %d, want %d", code, ExitUsage)
	}

	// The rejected mutation performed no side effect.
	var listOut bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"list", "--json", "--limit", "0", "--workspace", dir}, Stdin: strings.NewReader(""), Stdout: &listOut, Stderr: &bytes.Buffer{}, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(list) exit = %d", code)
	}
	var cards []map[string]any
	if err := json.Unmarshal(listOut.Bytes(), &cards); err != nil {
		t.Fatalf("unmarshal list output %q: %v", listOut.String(), err)
	}
	if len(cards) != 0 {
		t.Fatalf("workspace has %d cards after rejected invocation, want 0", len(cards))
	}
}

// TestDelegatedHooksNeverFire (AC6) verifies that hooks are structurally
// disabled under the delegated policy: with hooks.enabled true and a valid
// hooks.yaml present, mutations succeed without running the hook command,
// and status reports the hooks section active-but-disabled.
func TestDelegatedHooksNeverFire(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)
	out := filepath.Join(dir, "hook-out.log")
	enableHooks(t, dir, `
version: 1
hooks:
  - event: status-change
    command: `+mustCommandJSON(t, recordingHookCommand(t, out))+`
`)

	// No --no-hooks and no BDD_NO_HOOKS: the policy alone must keep hooks
	// off while the mutation itself succeeds.
	cardID := createCardDelegated(t, dir, "runner-actor", "hook must not fire")
	if lines := readHookLines(t, out); len(lines) != 0 {
		t.Fatalf("hook fired %d times on delegated create, want 0", len(lines))
	}

	code, _, stderr := runDelegated(t, []string{"close", cardID, "done"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("Run(close) exit = %d, stderr = %q", code, stderr)
	}
	if lines := readHookLines(t, out); len(lines) != 0 {
		t.Fatalf("hook fired %d times on delegated close, want 0", len(lines))
	}

	code, stdout, stderr := runDelegated(t, []string{"status", "--json"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("Run(status) exit = %d, stderr = %q", code, stderr)
	}
	var status StatusResult
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("unmarshal status output %q: %v", stdout, err)
	}
	if !status.Hooks.Enabled {
		t.Fatalf("hooks.enabled = false, want true")
	}
	if status.Hooks.Active {
		t.Fatalf("hooks.active = true, want false")
	}
}

// TestDelegatedCallerControlledFlags (in-scope: --json and --silent remain
// caller-controlled; --no-hooks is accepted and inert) verifies the
// output-selection flags still work on a delegated invocation.
func TestDelegatedCallerControlledFlags(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)

	code, stdout, stderr := runDelegated(t, []string{"--json", "status"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("Run(--json status) exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, `"workspace"`) {
		t.Fatalf("stdout = %q, want JSON output", stdout)
	}

	code, stdout, stderr = runDelegated(t, []string{"--silent", "list"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("Run(--silent list) exit = %d, stderr = %q", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty for a silent empty list", stdout)
	}

	code, _, stderr = runDelegated(t, []string{"--no-hooks", "status"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("Run(--no-hooks status) exit = %d, stderr = %q", code, stderr)
	}

	// The version fast path works under the delegated policy too.
	code, stdout, _ = runDelegated(t, []string{"version"}, dir, "runner-actor")
	if code != ExitSuccess || !strings.Contains(stdout, "bdd version dev") {
		t.Fatalf("Run(version) exit = %d, stdout = %q", code, stdout)
	}
}

// TestLoadHookSourceDelegatedNil (belt-and-braces unit) verifies that
// loadHookSource itself returns nil under the delegated policy even with
// hooks enabled, independently of HooksDisabled.
func TestLoadHookSourceDelegatedNil(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)
	out := filepath.Join(dir, "hook-out.log")
	enableHooks(t, dir, `
version: 1
hooks:
  - event: status-change
    command: `+mustCommandJSON(t, recordingHookCommand(t, out))+`
`)

	openWithFlags := func(g GlobalFlags) *bdd.DB {
		t.Helper()
		var stderr bytes.Buffer
		db, code := openDB(context.Background(), g, "test", &Streams{Stderr: &stderr})
		if db == nil {
			t.Fatalf("openDB exit = %d, stderr = %q", code, stderr.String())
		}
		return db
	}

	delegated := GlobalFlags{Policy: Policy{Delegated: true}, Workspace: dir, WorkspaceSource: delegatedWorkspaceSource, Actor: "runner-actor"}
	db := openWithFlags(delegated)
	if hs := loadHookSource(context.Background(), db, delegated, &Streams{Stderr: &bytes.Buffer{}}, "runner-actor", bdd.HookEventStatusChange); hs != nil {
		t.Fatalf("loadHookSource under delegated policy = %+v, want nil", hs)
	}
	db.Close()

	local := GlobalFlags{Workspace: dir, WorkspaceSource: "flag", Actor: "local-actor"}
	db = openWithFlags(local)
	hs := loadHookSource(context.Background(), db, local, &Streams{Stderr: &bytes.Buffer{}}, "local-actor", bdd.HookEventStatusChange)
	if hs == nil {
		t.Fatalf("loadHookSource under local profile = nil, want non-nil with hooks enabled")
	}
	db.Close()
}

// TestLocalProfileWorkspacePrecedenceUnchanged (AC7 guard) verifies the
// local profile still follows flag -> BDD_WORKSPACE -> cwd and reports the
// source accordingly.
func TestLocalProfileWorkspacePrecedenceUnchanged(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)

	code, stdout, stderr := runLocalFlag(t, dir, "status", "--json")
	if code != ExitSuccess {
		t.Fatalf("status exit = %d, stderr = %q", code, stderr)
	}
	var status StatusResult
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("unmarshal status output %q: %v", stdout, err)
	}
	if status.WorkspaceSource != "flag" {
		t.Fatalf("workspace_source = %q, want %q", status.WorkspaceSource, "flag")
	}

	t.Setenv("BDD_WORKSPACE", dir)
	var stdout2, stderr2 bytes.Buffer
	code = Run(context.Background(), RunOptions{Args: []string{"status", "--json"}, Stdin: strings.NewReader(""), Stdout: &stdout2, Stderr: &stderr2, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("status (env) exit = %d, stderr = %q", code, stderr2.String())
	}
	if err := json.Unmarshal(stdout2.Bytes(), &status); err != nil {
		t.Fatalf("unmarshal status output %q: %v", stdout2.String(), err)
	}
	if status.Workspace != dir || status.WorkspaceSource != "env" {
		t.Fatalf("local env resolution = (%q, %q), want (%q, %q)", status.Workspace, status.WorkspaceSource, dir, "env")
	}
}
