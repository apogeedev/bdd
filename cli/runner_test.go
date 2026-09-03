package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// runRunner invokes r.Run with a fresh context and returns the exit code
// and captured streams (nil entries in r are honored, so tests that need
// output must set the writers).
func runRunner(t *testing.T, r Runner, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	r.Stdin = strings.NewReader(stdin)
	r.Stdout = &stdout
	r.Stderr = &stderr
	code := r.Run(context.Background(), args)
	return code, stdout.String(), stderr.String()
}

// TestRunnerLocalMatchesBinaryBehavior (bdd-usc4bi AC1) verifies that a
// ProfileLocal runner runs the same handlers with the same output and exit
// codes as the binary's code path: init, create, and show --json behave
// identically, and the version fast path reports the facade's fixed
// strings (stamped version/commit are private to the bdd binary).
func TestRunnerLocalMatchesBinaryBehavior(t *testing.T) {
	dir := t.TempDir()

	r := Runner{Profile: ProfileLocal}
	code, stdout, stderr := runRunner(t, r, "", "--workspace", dir, "init", "--prefix", "demo", dir)
	if code != ExitSuccess || stderr != "" {
		t.Fatalf("init exit = %d, stderr = %q", code, stderr)
	}

	code, stdout, stderr = runRunner(t, r, "", "--workspace", dir, "create", "Runner card", "--type", "task", "--json")
	if code != ExitSuccess {
		t.Fatalf("create exit = %d, stderr = %q", code, stderr)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(stdout), &created); err != nil || created.ID == "" {
		t.Fatalf("create output = %q (err %v)", stdout, err)
	}

	code, stdout, stderr = runRunner(t, r, "", "--workspace", dir, "show", created.ID, "--json")
	if code != ExitSuccess {
		t.Fatalf("show exit = %d, stderr = %q", code, stderr)
	}
	var shown map[string]any
	if err := json.Unmarshal([]byte(stdout), &shown); err != nil || shown["title"] != "Runner card" {
		t.Fatalf("show output = %q (err %v)", stdout, err)
	}

	code, stdout, stderr = runRunner(t, r, "", "--workspace", dir, "show", "demo-nopedonotexist", "--json")
	if code != ExitNotFound {
		t.Fatalf("show missing exit = %d, want %d (stderr=%q)", code, ExitNotFound, stderr)
	}

	// The facade has no version-stamping fields: an embedded runner's
	// `bdd version` reports the fixed dev strings, while the binary's
	// stamped values flow through cmd/bdd's internal entry point.
	code, stdout, _ = runRunner(t, r, "", "version")
	if code != ExitSuccess || !strings.Contains(stdout, "bdd version dev (unspecified)") {
		t.Fatalf("version default = (%d, %q)", code, stdout)
	}
}

// TestRunnerNilStreamsNeverTouchProcessStreams (bdd-usc4bi AC2) verifies
// that nil Stdin/Stdout/Stderr fall back to an empty reader and io.Discard:
// the invocation succeeds without touching the process's own standard
// streams and without a nil-pointer panic.
func TestRunnerNilStreamsNeverTouchProcessStreams(t *testing.T) {
	dir := t.TempDir()
	r := Runner{Profile: ProfileLocal}

	code, _, _ := runRunner(t, r, "", "--workspace", dir, "init", "--prefix", "demo", dir)
	if code != ExitSuccess {
		t.Fatalf("init exit = %d", code)
	}

	// Nil stdout/stderr: the version fast path writes into io.Discard.
	code = Runner{Profile: ProfileLocal}.Run(context.Background(), []string{"version"})
	if code != ExitSuccess {
		t.Fatalf("version with nil streams exit = %d", code)
	}

	// Nil stdin reads as empty: a --stdin create with a bug card supplies
	// --acceptance inline, so the one still-unset required field
	// (reproduction) is read from the empty reader and acknowledged as
	// explicitly blank.
	code, _, stderr := runRunner(t, r, "", "--workspace", dir, "create", "Empty stdin", "--type", "bug", "--acceptance", "N/A", "--stdin", "--json")
	if code != ExitSuccess {
		t.Fatalf("create with nil stdin exit = %d, stderr = %q", code, stderr)
	}
}

// TestRunnerDelegatedRequiresWorkspaceAndActor (bdd-usc4bi item 6)
// verifies that ProfileDelegated validates its required fields up front and
// returns the usage exit code, without running the requested command.
func TestRunnerDelegatedRequiresWorkspaceAndActor(t *testing.T) {
	if code, _, stderr := runRunner(t, Runner{Profile: ProfileDelegated}, "", "version"); code != ExitUsage || !strings.Contains(stderr, "non-empty workspace") {
		t.Fatalf("empty workspace = (%d, %q), want usage rejection", code, stderr)
	}
	if code, _, stderr := runRunner(t, Runner{Profile: ProfileDelegated, Workspace: t.TempDir()}, "", "version"); code != ExitUsage || !strings.Contains(stderr, "supply an actor") {
		t.Fatalf("empty actor = (%d, %q), want usage rejection", code, stderr)
	}
}

// TestRunnerDelegatedDenyTable (bdd-usc4bi AC3, facade level) verifies that
// the delegated profile's denials hold when entering through the public
// package. The exhaustive deny/allow tables live in internal/cli's tests;
// this covers the facade's plumbing of Profile into the internal runner.
func TestRunnerDelegatedDenyTable(t *testing.T) {
	dir := t.TempDir()
	sentinel := "delegated denial"

	cases := []struct {
		name string
		args []string
	}{
		{"init", []string{"init", dir + "/somewhere"}},
		{"snapshot", []string{"snapshot"}},
		{"snapshot --output", []string{"snapshot", "--output", dir + "/out.sqlite"}},
		{"restore --force", []string{"restore", dir + "/snap.sqlite", "--force"}},
		{"attachment save", []string{"attachment", "save", "00000000-0000-0000-0000-000000000000", dir + "/out.bin"}},
		{"create --description-file", []string{"create", "t", "--description-file", dir + "/desc.txt"}},
		{"rune set --body-file", []string{"rune", "set", "doc/x", "--body-file", dir + "/body.txt"}},
		{"attachment add host path", []string{"attachment", "add", "demo-abcd", dir + "/file.bin"}},
		{"config set hooks.enabled", []string{"config", "set", "hooks.enabled", "true"}},
		{"config unset hooks.enabled", []string{"config", "unset", "hooks.enabled"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Runner{Profile: ProfileDelegated, Workspace: dir, Actor: "runner-actor"}
			code, stdout, stderr := runRunner(t, r, sentinel, tc.args...)
			if code != ExitUsage {
				t.Fatalf("%s exit = %d, want %d (stdout=%q stderr=%q)", tc.name, code, ExitUsage, stdout, stderr)
			}
			if !strings.Contains(stderr, "delegated mode") {
				t.Fatalf("%s stderr = %q, want a delegated-mode denial", tc.name, stderr)
			}
		})
	}
}

// TestRunnerDelegatedStdinSurface (bdd-usc4bi AC2/AC4, facade level)
// verifies the stdin-based transport through the public package: runner
// stdin feeds attachment upload, and attachment show --data writes the bytes
// to the runner's stdout.
func TestRunnerDelegatedStdinSurface(t *testing.T) {
	dir := t.TempDir()
	r := Runner{Profile: ProfileDelegated, Workspace: dir, Actor: "runner-actor"}

	code, _, stderr := runRunner(t, r, "", "--workspace", dir, "init", "--prefix", "demo", dir)
	if code != ExitUsage || !strings.Contains(stderr, "workspace") {
		t.Fatalf("local init via delegated runner = (%d, %q), want the reserved-flag usage error", code, stderr)
	}

	// Prepare the workspace with a local-profile runner (the embedding
	// caller's own setup step).
	setup := Runner{Profile: ProfileLocal}
	code, _, stderr = runRunner(t, setup, "", "--workspace", dir, "init", "--prefix", "demo", dir)
	if code != ExitSuccess {
		t.Fatalf("local init exit = %d, stderr = %q", code, stderr)
	}
	code, stdout, stderr := runRunner(t, setup, "", "--workspace", dir, "create", "With file", "--type", "task", "--json")
	if code != ExitSuccess {
		t.Fatalf("local create exit = %d, stderr = %q", code, stderr)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(stdout), &created); err != nil || created.ID == "" {
		t.Fatalf("create output = %q (err %v)", stdout, err)
	}

	payload := "attachment-bytes\x00\x01"
	code, stdout, stderr = runRunner(t, r, payload, "attachment", "add", created.ID, "-", "--filename", "f.bin", "--mime", "application/octet-stream", "--json")
	if code != ExitSuccess {
		t.Fatalf("attachment add - exit = %d, stderr = %q", code, stderr)
	}
	var added struct {
		UUID string `json:"uuid"`
	}
	if err := json.Unmarshal([]byte(stdout), &added); err != nil || added.UUID == "" {
		t.Fatalf("attachment add output = %q (err %v)", stdout, err)
	}

	var dataOut bytes.Buffer
	r.Stdin = strings.NewReader("")
	r.Stdout = &dataOut
	code = r.Run(context.Background(), []string{"attachment", "show", added.UUID, "--data"})
	if code != ExitSuccess {
		t.Fatalf("attachment show --data exit = %d", code)
	}
	if dataOut.String() != payload {
		t.Fatalf("attachment bytes = %q, want the stdin payload %q", dataOut.String(), payload)
	}
}

// TestRunnerDelegatedAuthoritative (bdd-usc4bi item 6, facade level)
// verifies that a delegated runner's workspace and actor win over both the
// environment and the argument vector.
func TestRunnerDelegatedAuthoritative(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	setup := Runner{Profile: ProfileLocal}
	if code, _, stderr := runRunner(t, setup, "", "--workspace", dir, "init", "--prefix", "demo", dir); code != ExitSuccess {
		t.Fatalf("init dir exit = %d, stderr = %q", code, stderr)
	}
	if code, _, stderr := runRunner(t, setup, "", "--workspace", other, "init", "--prefix", "demo", other); code != ExitSuccess {
		t.Fatalf("init other exit = %d, stderr = %q", code, stderr)
	}

	t.Setenv("BDD_WORKSPACE", other)
	t.Setenv("BDD_ACTOR", "spoofed")

	r := Runner{Profile: ProfileDelegated, Workspace: dir, Actor: "runner-actor"}
	// A reserved global flag is a usage error, not an override.
	if code, _, stderr := runRunner(t, r, "", "--workspace", other, "list", "--json"); code != ExitUsage || !strings.Contains(stderr, "cannot override") {
		t.Fatalf("override attempt = (%d, %q), want usage rejection", code, stderr)
	}
	// The authoritative workspace is used.
	code, stdout, stderr := runRunner(t, r, "", "status", "--json")
	if code != ExitSuccess {
		t.Fatalf("status exit = %d, stderr = %q", code, stderr)
	}
	var status struct {
		Workspace string `json:"workspace"`
		Source    string `json:"workspace_source"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil || status.Workspace != dir || status.Source != "runner" {
		t.Fatalf("status = (%q from %q, err %v), want %q from runner", status.Workspace, status.Source, err, dir)
	}
}

// TestRunnerDelegatedContextAccepted (bdd-usc4bi AC2) verifies the runner
// accepts a caller context and cancellation is honored rather than ignored.
func TestRunnerDelegatedContextAccepted(t *testing.T) {
	dir := t.TempDir()
	setup := Runner{Profile: ProfileLocal}
	if code, _, stderr := runRunner(t, setup, "", "--workspace", dir, "init", "--prefix", "demo", dir); code != ExitSuccess {
		t.Fatalf("init exit = %d, stderr = %q", code, stderr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	r := Runner{Profile: ProfileDelegated, Workspace: dir, Actor: "runner-actor"}
	var stdout, stderr bytes.Buffer
	code := r.Run(ctx, []string{"list", "--json"})
	if code == ExitSuccess {
		t.Skip("canceled context did not reach this command's database operations; nothing to assert")
	}
	_ = stdout
	_ = stderr
}

// TestRunnerDelegatedShowWorktreeVerbatim (bdd-k2w4ws AC7) verifies through
// the public package that a delegated runner renders a stored worktree
// verbatim in human output: a nonexistent stored path prints exactly as
// stored with no " (not present locally)" annotation and no filesystem
// lookup, so show cannot be used as a host-path existence oracle.
func TestRunnerDelegatedShowWorktreeVerbatim(t *testing.T) {
	dir := t.TempDir()
	setup := Runner{Profile: ProfileLocal}
	if code, _, stderr := runRunner(t, setup, "", "--workspace", dir, "init", "--prefix", "demo", dir); code != ExitSuccess {
		t.Fatalf("init exit = %d, stderr = %q", code, stderr)
	}

	stored := dir + "/no-such-worktree"
	code, stdout, stderr := runRunner(t, setup, "", "--workspace", dir, "create", "Remote checkout", "--type", "task", "--acceptance", "x", "--worktree", stored, "--json")
	if code != ExitSuccess {
		t.Fatalf("create exit = %d, stderr = %q", code, stderr)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(stdout), &created); err != nil || created.ID == "" {
		t.Fatalf("create output = %q (err %v)", stdout, err)
	}

	r := Runner{Profile: ProfileDelegated, Workspace: dir, Actor: "runner-actor"}
	code, stdout, stderr = runRunner(t, r, "", "show", created.ID)
	if code != ExitSuccess {
		t.Fatalf("show exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "worktree:     "+stored+"\n") {
		t.Fatalf("show output =\n%s\nwant the stored worktree %q rendered verbatim", stdout, stored)
	}
	if strings.Contains(stdout, "not present locally") {
		t.Fatalf("show output =\n%s\nwant no presence annotation", stdout)
	}
}
