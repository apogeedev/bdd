package security_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apogeedev/bdd/cli"
)

// statusJSON is the subset of `status --json` the suite asserts on.
type statusJSON struct {
	Workspace       string `json:"workspace"`
	WorkspaceSource string `json:"workspace_source"`
}

// TestDelegatedEnvAndFlagsCannotOverride (AC5, AC7): with BDD_WORKSPACE and
// BDD_ACTOR pointing at a different workspace and a spoofed identity, a
// delegated invocation without flags ignores both — the runner_s workspace
// and actor are what get used and recorded — and conflicting --workspace,
// -C, and --actor flags are rejected with the usage exit code. The runner
// workspace here is nested inside another valid bdd workspace, so every
// success below also proves delegated mode did not walk up to the ancestor.
func TestDelegatedEnvAndFlagsCannotOverride(t *testing.T) {
	outer := t.TempDir()
	initWorkspace(t, outer, "outer")
	inner := filepath.Join(outer, "inner")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	initWorkspace(t, inner, "inner")

	t.Setenv("BDD_WORKSPACE", outer)
	t.Setenv("BDD_ACTOR", "spoofed-env-actor")

	r := runDelegated(t, inner, "", "status", "--json")
	mustExit(t, r, cli.ExitSuccess, "status")
	var status statusJSON
	if err := json.Unmarshal([]byte(r.stdout), &status); err != nil {
		t.Fatalf("status output = %q (err %v)", r.stdout, err)
	}
	if status.Workspace != inner || status.WorkspaceSource != "runner" {
		t.Fatalf("status = (%q from %q), want %q from the runner", status.Workspace, status.WorkspaceSource, inner)
	}

	// A mutation under the poisoned environment lands in the runner_s
	// workspace and records the runner_s actor.
	id := createCardDelegated(t, inner, "Env attack")
	requireAllHistoryActors(t, inner, id, actor)
	if got := delegatedCardCount(t, inner); got != 1 {
		t.Fatalf("runner workspace has %d cards, want the env attack to land here", got)
	}
	if r := runLocal(t, outer, "", "list", "--all", "--json", "--limit", "0"); r.code != cli.ExitSuccess {
		t.Fatalf("outer list failed: %s", r.stderr)
	} else if !strings.Contains(r.stdout, "[]") {
		t.Fatalf("outer workspace has cards after the env attack: %s — delegated mode walked up", r.stdout)
	}

	// Conflicting flags are usage errors, not overrides, whatever their
	// position or form.
	for _, args := range [][]string{
		{"--workspace", outer, "status", "--json"},
		{"-C", outer, "status", "--json"},
		{"status", "--workspace", outer, "--json"},
		{"--actor", "spoofed-flag-actor", "status", "--json"},
		{"status", "--actor", "spoofed-flag-actor", "--json"},
		{"--workspace=" + outer, "status", "--json"},
		{"status", "--actor=spoofed-flag-actor", "--json"},
	} {
		r := runDelegated(t, inner, "", args...)
		if r.code != cli.ExitUsage {
			t.Fatalf("%v: exit = %d, want %d (stdout=%q stderr=%q)", args, r.code, cli.ExitUsage, r.stdout, r.stderr)
		}
		if !strings.Contains(r.stderr, "cannot override") {
			t.Fatalf("%v: stderr = %q, want the reserved-global rejection", args, r.stderr)
		}
	}

	// The rejected invocations mutated nothing.
	if got := delegatedCardCount(t, inner); got != 1 {
		t.Fatalf("runner workspace has %d cards after the rejected overrides, want 1", got)
	}
}

// TestDelegatedReservedGlobalFormMatrix (AC6): the reserved-global
// rejection holds for each of --workspace, -C, and --actor in every form —
// before the subcommand, after the subcommand, repeated, and --flag=value —
// and even when the value passed is the authoritative one, so the check
// cannot be relaxed into a value comparison later.
func TestDelegatedReservedGlobalFormMatrix(t *testing.T) {
	ws := t.TempDir()
	initWorkspace(t, ws, "sec")
	other := t.TempDir()
	spoofed := "spoofed-flag-actor"

	type form struct {
		name  string
		build func(flag, value, value2 string) []string
	}
	forms := []form{
		{"before the subcommand", func(flag, value, _ string) []string { return []string{flag, value, "status", "--json"} }},
		{"after the subcommand", func(flag, value, _ string) []string { return []string{"status", flag, value, "--json"} }},
		{"before, --flag=value form", func(flag, value, _ string) []string { return []string{flag + "=" + value, "status", "--json"} }},
		{"after, --flag=value form", func(flag, value, _ string) []string { return []string{"status", flag + "=" + value, "--json"} }},
		{"repeated before the subcommand", func(flag, value, value2 string) []string {
			return []string{flag, value, flag, value2, "status", "--json"}
		}},
		{"repeated across the subcommand", func(flag, value, value2 string) []string {
			return []string{flag, value, "status", flag + "=" + value2, "--json"}
		}},
	}

	for _, flag := range []string{"--workspace", "-C", "--actor"} {
		for _, f := range forms {
			name := flag + " " + f.name
			t.Run(name, func(t *testing.T) {
				value := other
				if flag == "--actor" {
					value = spoofed
				}
				args := f.build(flag, value, "conflicting-second-value")
				r := runDelegated(t, ws, "", args...)
				if r.code != cli.ExitUsage {
					t.Fatalf("%v: exit = %d, want %d (stdout=%q stderr=%q)", args, r.code, cli.ExitUsage, r.stdout, r.stderr)
				}
				if r.stdout != "" {
					t.Fatalf("%v: stdout = %q, want empty", args, r.stdout)
				}
				if !strings.Contains(r.stderr, "cannot override") {
					t.Fatalf("%v: stderr = %q, want the reserved-global rejection", args, r.stderr)
				}
			})
		}
	}

	// The authoritative value itself is also rejected as an override: the
	// reserved flag must be an auditable usage error, never a silent
	// shadow.
	for _, args := range [][]string{
		{"--workspace", ws, "status", "--json"},
		{"status", "--actor", actor, "--json"},
	} {
		r := runDelegated(t, ws, "", args...)
		if r.code != cli.ExitUsage || !strings.Contains(r.stderr, "cannot override") {
			t.Fatalf("%v: exit = %d stderr = %q, want the reserved-global rejection", args, r.code, r.stderr)
		}
	}
}

// TestDelegatedDoesNotWalkUpToAncestorWorkspace (AC7): a runner workspace
// with no .bdd of its own must fail — not found, nothing created — even
// though an ancestor directory is a perfectly valid bdd workspace it could
// silently operate on by walking up.
func TestDelegatedDoesNotWalkUpToAncestorWorkspace(t *testing.T) {
	outer := t.TempDir()
	initWorkspace(t, outer, "outer")
	inner := filepath.Join(outer, "inner")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"status", "--json"},
		{"list", "--json"},
		{"create", "walk-up attempt", "--type", "task"},
	} {
		r := runDelegated(t, inner, "", args...)
		if r.code != cli.ExitNotFound {
			t.Fatalf("%v: exit = %d, want %d (stdout=%q stderr=%q)", args, r.code, cli.ExitNotFound, r.stdout, r.stderr)
		}
		if r.stdout != "" {
			t.Fatalf("%v: stdout = %q, want empty", args, r.stdout)
		}
	}

	requireAbsent(t, filepath.Join(inner, ".bdd"))
	if r := runLocal(t, outer, "", "list", "--all", "--json", "--limit", "0"); !strings.HasSuffix(strings.TrimSpace(r.stdout), "[]") {
		t.Fatalf("the ancestor workspace was touched: %s", r.stdout)
	}
}
