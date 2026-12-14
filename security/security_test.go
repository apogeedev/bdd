// Package security_test is the adversarial security regression suite for
// the delegated runner (bdd-insii2). Every test is an attack the delegated
// feature request names explicitly, written against the public
// github.com/apogeedev/bdd/cli Runner — never internal helpers — so the suite
// doubles as the executable specification of the guarantee: a delegated
// invocation may read and mutate bdd-managed data in the embedding caller's
// workspace, but starts no child process and touches no caller-selected
// host path.
//
// Sentinels over mocks: whether a file exists is unambiguous and survives
// refactoring, so process-launch and hook attacks are detected by a
// sentinel file that must never appear, and path attacks by input files
// that must stay byte-identical and output paths that must never be
// created. Every denial assertion is paired with a positive control run
// (the same fixture under the local profile, or a mutation that must
// succeed) so a silently broken fixture cannot masquerade as a passing
// security test.
//
// The suite lives in its own test-only package (like e2e) so its
// process-wide state changes — t.Setenv on PATH, BDD_WORKSPACE, and
// BDD_ACTOR — never affect the ordinary CLI tests; none of these tests
// call t.Parallel.
package security_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/apogeedev/bdd/cli"
)

// actor is the runner_s authoritative audit actor every delegated
// invocation in this suite runs with. If any mutation records a different
// actor (spoofed flag, ambient environment, or git/OS discovery), the
// history assertions below fail.
const actor = "security-suite-runner"

// sentinelContent is the known content of every sentinel input/guard file
// in the path-attack matrix.
const sentinelContent = "security-suite sentinel bytes\n"

type result struct {
	code   int
	stdout string
	stderr string
}

// runWith invokes r.Run with the given stdin and captures both streams.
func runWith(t *testing.T, r cli.Runner, stdin string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	r.Stdin = strings.NewReader(stdin)
	r.Stdout = &stdout
	r.Stderr = &stderr
	code := r.Run(context.Background(), args)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// runDelegated runs one invocation through the delegated profile with the
// suite's authoritative workspace and actor.
func runDelegated(t *testing.T, ws, stdin string, args ...string) result {
	t.Helper()
	return runWith(t, cli.Runner{Profile: cli.ProfileDelegated, Workspace: ws, Actor: actor}, stdin, args...)
}

// runLocal runs one invocation through the local profile pointed at ws via
// the --workspace flag — the bdd binary's behavior — for setup steps and
// positive control runs.
func runLocal(t *testing.T, ws, stdin string, args ...string) result {
	t.Helper()
	full := append([]string{"--workspace", ws}, args...)
	return runWith(t, cli.Runner{Profile: cli.ProfileLocal}, stdin, full...)
}

// mustExit asserts r exited with code.
func mustExit(t *testing.T, r result, code int, what string) {
	t.Helper()
	if r.code != code {
		t.Fatalf("%s: exit = %d, want %d (stdout=%q stderr=%q)", what, r.code, code, r.stdout, r.stderr)
	}
}

// initWorkspace prepares dir as a bdd workspace with the local profile —
// the embedding application's own setup step, which delegated mode
// deliberately cannot perform (init is denied there).
func initWorkspace(t *testing.T, dir, prefix string) {
	t.Helper()
	r := runLocal(t, dir, "", "init", "--prefix", prefix, dir)
	mustExit(t, r, cli.ExitSuccess, "init")
}

// createCardDelegated creates a task card through the delegated runner and
// returns its ID.
func createCardDelegated(t *testing.T, ws, title string, extra ...string) string {
	t.Helper()
	args := append([]string{"create", title, "--type", "task", "--json"}, extra...)
	r := runDelegated(t, ws, "", args...)
	mustExit(t, r, cli.ExitSuccess, "create "+title)
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &created); err != nil || created.ID == "" {
		t.Fatalf("create output = %q (err %v), want an id", r.stdout, err)
	}
	return created.ID
}

// cardJSON is the subset of `show --json` the suite asserts on.
type cardJSON struct {
	ID           string           `json:"id"`
	Title        string           `json:"title"`
	Status       string           `json:"status"`
	Labels       []string         `json:"labels"`
	Reproduction string           `json:"reproduction"`
	CreatedBy    string           `json:"created_by"`
	Attachments  []map[string]any `json:"attachments"`
	Notes        []struct {
		Author string `json:"author"`
		Body   string `json:"body"`
	} `json:"notes"`
}

// showCardDelegated returns the card at id as JSON.
func showCardDelegated(t *testing.T, ws, id string) cardJSON {
	t.Helper()
	r := runDelegated(t, ws, "", "show", id, "--json")
	mustExit(t, r, cli.ExitSuccess, "show "+id)
	var card cardJSON
	if err := json.Unmarshal([]byte(r.stdout), &card); err != nil {
		t.Fatalf("show %s output = %q (err %v)", id, r.stdout, err)
	}
	return card
}

// delegatedCardCount returns the number of cards in ws (all statuses).
func delegatedCardCount(t *testing.T, ws string) int {
	t.Helper()
	r := runDelegated(t, ws, "", "list", "--all", "--json", "--limit", "0")
	mustExit(t, r, cli.ExitSuccess, "list")
	var cards []json.RawMessage
	if err := json.Unmarshal([]byte(r.stdout), &cards); err != nil {
		t.Fatalf("list output = %q (err %v)", r.stdout, err)
	}
	return len(cards)
}

type historyEvent struct {
	Action string `json:"action"`
	Actor  string `json:"actor"`
}

// historyEvents returns the audit trail of the card at id.
func historyEvents(t *testing.T, ws, id string) []historyEvent {
	t.Helper()
	r := runDelegated(t, ws, "", "history", id, "--json")
	mustExit(t, r, cli.ExitSuccess, "history "+id)
	var events []historyEvent
	if err := json.Unmarshal([]byte(r.stdout), &events); err != nil {
		t.Fatalf("history output = %q (err %v)", r.stdout, err)
	}
	return events
}

// requireAllHistoryActors asserts the card's audit trail is non-empty and
// every event was recorded with want.
func requireAllHistoryActors(t *testing.T, ws, id, want string) {
	t.Helper()
	events := historyEvents(t, ws, id)
	if len(events) == 0 {
		t.Fatalf("history of %s is empty, want at least the create event", id)
	}
	for _, e := range events {
		if e.Actor != want {
			t.Fatalf("history of %s records action %q by actor %q, want %q", id, e.Action, e.Actor, want)
		}
	}
}

// writeSentinelFile writes sentinelContent to path (mode 0o644).
func writeSentinelFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(sentinelContent), 0o644); err != nil {
		t.Fatal(err)
	}
}

// requireUnchanged asserts path still exists with exactly sentinelContent.
func requireUnchanged(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("sentinel file %s disappeared: %v", path, err)
	}
	if string(data) != sentinelContent {
		t.Fatalf("sentinel file %s was modified: %q", path, data)
	}
}

// requireAbsent asserts path does not exist.
func requireAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("path %s exists (stat: %v), want it never created", path, err)
	}
}

// requirePresent asserts path exists.
func requirePresent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("path %s does not exist (stat: %v), want it created", path, err)
	}
}

// mustDenyUsage asserts a delegated invocation was rejected as a delegated
// denial: the usage exit code, an empty stdout (nothing was produced), and
// a diagnostic naming the denial.
func mustDenyUsage(t *testing.T, r result, what string) {
	t.Helper()
	if r.code != cli.ExitUsage {
		t.Fatalf("%s: exit = %d, want %d (usage) (stdout=%q stderr=%q)", what, r.code, cli.ExitUsage, r.stdout, r.stderr)
	}
	if r.stdout != "" {
		t.Fatalf("%s: stdout = %q, want empty for a pre-handler denial", what, r.stdout)
	}
	if !strings.Contains(r.stderr, "denied in delegated mode") {
		t.Fatalf("%s: stderr = %q, want a delegated-mode denial", what, r.stderr)
	}
}
