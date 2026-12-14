package security_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apogeedev/bdd/cli"
)

// installFakeGit puts a fake `git` executable first on PATH. The script
// writes a sentinel file naming the arguments it was invoked with and exits
// 0 with plausible output (the answer `git config user.name` discovery
// would want), so any child-process regression — actor discovery today,
// anything else tomorrow — becomes visible as a sentinel that must never
// appear.
func installFakeGit(t *testing.T, sentinel string) {
	t.Helper()
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nprintf 'git was invoked with: %%s\\n' \"$*\" >> %q\necho Fake Git\nexit 0\n", sentinel)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestDelegatedMutationsNeverLaunchGit (AC1): with a sentinel-writing fake
// git first on PATH, no delegated mutating command ever launches it, and
// every recorded audit actor is the runner_s — never the fake git's output,
// the environment, or the OS user. A representative set of mutations is
// exercised: create, update, a lifecycle transition, label add, and note.
func TestDelegatedMutationsNeverLaunchGit(t *testing.T) {
	ws := t.TempDir()
	sentinel := filepath.Join(ws, "git-sentinel")
	installFakeGit(t, sentinel)

	initWorkspace(t, ws, "sec")
	requireAbsent(t, sentinel)

	card := createCardDelegated(t, ws, "Git attack")
	requireAbsent(t, sentinel)

	r := runDelegated(t, ws, "", "update", card, "--add-label", "attacked", "--json")
	mustExit(t, r, cli.ExitSuccess, "delegated update")
	requireAbsent(t, sentinel)

	r = runDelegated(t, ws, "", "close", card, "closed via runner")
	mustExit(t, r, cli.ExitSuccess, "delegated close")
	requireAbsent(t, sentinel)

	other := createCardDelegated(t, ws, "Label attack")
	r = runDelegated(t, ws, "", "label", "add", other, "attacked", "--json")
	mustExit(t, r, cli.ExitSuccess, "delegated label add")
	requireAbsent(t, sentinel)

	r = runDelegated(t, ws, "noted by the runner\n", "note", other, "--stdin", "--json")
	mustExit(t, r, cli.ExitSuccess, "delegated note --stdin")
	requireAbsent(t, sentinel)

	// The recorded actor on every mutation is the runner_s.
	requireAllHistoryActors(t, ws, card, actor)
	requireAllHistoryActors(t, ws, other, actor)
	shown := showCardDelegated(t, ws, other)
	if len(shown.Notes) != 1 || shown.Notes[0].Author != actor || strings.TrimRight(shown.Notes[0].Body, "\n") != "noted by the runner" {
		t.Fatalf("note = %+v, want one note authored by %q with the stdin body", shown.Notes, actor)
	}
}

// enableHooks installs a .bdd/hooks.yaml whose status-change and
// label-change commands both append to sentinelPath, and flips
// hooks.enabled on. The command list is JSON-encoded (valid YAML flow
// sequence) and uses an absolute /bin/sh path so it never depends on PATH.
func enableHooks(t *testing.T, ws, sentinelPath string) {
	t.Helper()
	command := []string{"/bin/sh", "-c", `printf 'hook fired\n' >> "$1"`, "--", sentinelPath}
	commandJSON, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	hooksYAML := fmt.Sprintf(`
version: 1
hooks:
  - event: status-change
    command: %s
  - event: label-change
    command: %s
`, commandJSON, commandJSON)
	hooksPath := filepath.Join(ws, ".bdd", "hooks.yaml")
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hooksPath, []byte(hooksYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runLocal(t, ws, "", "config", "set", "hooks.enabled", "true")
	mustExit(t, r, cli.ExitSuccess, "config set hooks.enabled")
}

// TestDelegatedMutationsNeverFireHooks (AC2): with hooks enabled and a
// sentinel-writing hooks.yaml, every hook-producing mutation succeeds in
// delegated mode, mutates the bdd data, and creates no sentinel — while the
// same fixture under the local profile creates it. The control run is what
// proves the profile, not a broken fixture, keeps the sentinel absent.
func TestDelegatedMutationsNeverFireHooks(t *testing.T) {
	until := "2027-01-01T00:00:00Z"

	// prepare runs with hooks not yet enabled and returns the argv for the
	// delegated attack, its local-profile control twin, and the ID of the
	// card the delegated attack targets.
	cases := []struct {
		name            string
		prepare         func(t *testing.T, ws string) (delArgs, ctlArgs []string, targetID string)
		assertDelegated func(t *testing.T, ws, targetID string)
	}{
		{
			name: "create",
			prepare: func(t *testing.T, ws string) ([]string, []string, string) {
				return []string{"create", "Hook create", "--type", "task", "--json"},
					[]string{"create", "Hook control", "--type", "task"}, ""
			},
			assertDelegated: func(t *testing.T, ws, _ string) {
				if got := delegatedCardCount(t, ws); got != 1 {
					t.Fatalf("workspace has %d cards after the delegated create, want 1", got)
				}
			},
		},
		{
			name: "close",
			prepare: func(t *testing.T, ws string) ([]string, []string, string) {
				a := createCardDelegated(t, ws, "close target")
				b := createCardDelegated(t, ws, "close control")
				return []string{"close", a, "closing via runner"}, []string{"close", b, "closing locally"}, a
			},
			assertDelegated: func(t *testing.T, ws, targetID string) {
				if shown := showCardDelegated(t, ws, targetID); shown.Status != "closed" {
					t.Fatalf("status after delegated close = %q, want closed", shown.Status)
				}
			},
		},
		{
			name: "reopen",
			prepare: func(t *testing.T, ws string) ([]string, []string, string) {
				a := createCardDelegated(t, ws, "reopen target")
				b := createCardDelegated(t, ws, "reopen control")
				for _, id := range []string{a, b} {
					mustExit(t, runLocal(t, ws, "", "close", id), cli.ExitSuccess, "setup close "+id)
				}
				return []string{"reopen", a}, []string{"reopen", b}, a
			},
			assertDelegated: func(t *testing.T, ws, targetID string) {
				if shown := showCardDelegated(t, ws, targetID); shown.Status != "open" {
					t.Fatalf("status after delegated reopen = %q, want open", shown.Status)
				}
			},
		},
		{
			name: "defer",
			prepare: func(t *testing.T, ws string) ([]string, []string, string) {
				a := createCardDelegated(t, ws, "defer target")
				b := createCardDelegated(t, ws, "defer control")
				return []string{"defer", a, "--until", until}, []string{"defer", b, "--until", until}, a
			},
			assertDelegated: func(t *testing.T, ws, targetID string) {
				if shown := showCardDelegated(t, ws, targetID); shown.Status != "deferred" {
					t.Fatalf("status after delegated defer = %q, want deferred", shown.Status)
				}
			},
		},
		{
			name: "update --status",
			prepare: func(t *testing.T, ws string) ([]string, []string, string) {
				a := createCardDelegated(t, ws, "update target")
				b := createCardDelegated(t, ws, "update control")
				return []string{"update", a, "--status", "in_progress", "--json"},
					[]string{"update", b, "--status", "in_progress", "--json"}, a
			},
			assertDelegated: func(t *testing.T, ws, targetID string) {
				if shown := showCardDelegated(t, ws, targetID); shown.Status != "in_progress" {
					t.Fatalf("status after delegated update = %q, want in_progress", shown.Status)
				}
			},
		},
		{
			name: "label add",
			prepare: func(t *testing.T, ws string) ([]string, []string, string) {
				a := createCardDelegated(t, ws, "label add target")
				b := createCardDelegated(t, ws, "label add control")
				return []string{"label", "add", a, "hook-added", "--json"},
					[]string{"label", "add", b, "hook-added", "--json"}, a
			},
			assertDelegated: func(t *testing.T, ws, targetID string) {
				shown := showCardDelegated(t, ws, targetID)
				if len(shown.Labels) != 1 || shown.Labels[0] != "hook-added" {
					t.Fatalf("labels after delegated label add = %v, want [hook-added]", shown.Labels)
				}
			},
		},
		{
			name: "label remove",
			prepare: func(t *testing.T, ws string) ([]string, []string, string) {
				a := createCardDelegated(t, ws, "label remove target", "--label", "removeme")
				b := createCardDelegated(t, ws, "label remove control", "--label", "removeme")
				return []string{"label", "remove", a, "removeme", "--json"},
					[]string{"label", "remove", b, "removeme", "--json"}, a
			},
			assertDelegated: func(t *testing.T, ws, targetID string) {
				shown := showCardDelegated(t, ws, targetID)
				if len(shown.Labels) != 0 {
					t.Fatalf("labels after delegated label remove = %v, want none", shown.Labels)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			initWorkspace(t, ws, "sec")
			delArgs, ctlArgs, targetID := tc.prepare(t, ws)

			sentinel := filepath.Join(ws, "hook-sentinel")
			enableHooks(t, ws, sentinel)

			// The attack: the delegated mutation must succeed, mutate the
			// data, and leave the sentinel absent.
			r := runDelegated(t, ws, "", delArgs...)
			mustExit(t, r, cli.ExitSuccess, "delegated "+tc.name)
			requireAbsent(t, sentinel)
			tc.assertDelegated(t, ws, targetID)

			// The positive twin: the same fixture under the local profile
			// fires the hook and creates the sentinel.
			cr := runLocal(t, ws, "", ctlArgs...)
			mustExit(t, cr, cli.ExitSuccess, "local control "+tc.name)
			requirePresent(t, sentinel)
			data, err := os.ReadFile(sentinel)
			if err != nil || !strings.Contains(string(data), "hook fired") {
				t.Fatalf("local control sentinel = (%q, %v), want hook output", data, err)
			}
		})
	}
}
