package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestMemoryCreateWithKeyAndGet(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "testing-race", "Always run the race tests"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory create) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "testing-race" {
		t.Fatalf("stdout = %q, want %q", got, "testing-race")
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"memory", "get", "--workspace", dir, "testing-race"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory get) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "Always run the race tests" {
		t.Fatalf("stdout = %q, want %q", got, "Always run the race tests")
	}
}

func TestMemoryCreateRequiresKey(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "body with no key"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(memory create without --key) exit = %d, want %d, stderr = %q", code, ExitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "--key is required") {
		t.Fatalf("stderr = %q, want it to mention --key is required", stderr.String())
	}
}

func TestMemoryCreateFailsOnExistingKey(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "dup", "first body"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory create) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "dup", "second body"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code == ExitSuccess {
		t.Fatalf("Run(memory create) on existing key: want failure, got exit 0")
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"memory", "get", "--workspace", dir, "dup"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory get) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "first body" {
		t.Fatalf("stdout = %q, want the original body %q left intact", got, "first body")
	}
}

func TestMemoryUpdateModifiesExistingKey(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "style", "prefer small PRs"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(memory create) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "update", "--workspace", dir, "style", "prefer small PRs, always"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory update) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "style" {
		t.Fatalf("stdout = %q, want %q", got, "style")
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"memory", "get", "--workspace", dir, "style"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory get) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "prefer small PRs, always" {
		t.Fatalf("stdout = %q, want %q", got, "prefer small PRs, always")
	}
}

func TestMemoryUpdateFailsOnMissingKey(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "update", "--workspace", dir, "missing-key", "x"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code == ExitSuccess {
		t.Fatalf("Run(memory update) on missing key: want failure, got exit 0")
	}
}

func TestMemorySetIsRemoved(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "set", "--workspace", dir, "body"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(memory set) exit = %d, want %d, stderr = %q", code, ExitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "create") || !strings.Contains(stderr.String(), "update") {
		t.Fatalf("stderr = %q, want it to steer the user to create/update", stderr.String())
	}
}

func TestMemoryCreatePrimeDefaultsToOptionalAndAcceptsRequired(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "default-prime", "body", "--json"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory create) exit = %d, stderr = %q", code, stderr.String())
	}
	var got MemoryResult
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal error = %v", err)
	}
	if got.Prime != "optional" {
		t.Fatalf("Prime = %q, want %q by default", got.Prime, "optional")
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "required-prime", "--prime", "required", "body", "--json"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory create) exit = %d, stderr = %q", code, stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal error = %v", err)
	}
	if got.Prime != "required" {
		t.Fatalf("Prime = %q, want %q", got.Prime, "required")
	}
}

func TestMemoryCreatePrimeRejectsInvalidValue(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "bad-prime", "--prime", "sometimes", "body"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(memory create --prime sometimes) exit = %d, want %d (stderr=%s)", code, ExitUsage, stderr.String())
	}
}

func TestMemoryCreateStdin(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "from-pipe", "--stdin"}, Stdin: strings.NewReader("from stdin"), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory create --stdin) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"memory", "get", "--workspace", dir, "from-pipe"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory get) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "from stdin" {
		t.Fatalf("stdout = %q, want %q", got, "from stdin")
	}
}

func TestMemoryUpdateStdin(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "from-pipe", "original"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(memory create) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "update", "--workspace", dir, "from-pipe", "--stdin"}, Stdin: strings.NewReader("from stdin"), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory update --stdin) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"memory", "get", "--workspace", dir, "from-pipe"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory get) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "from stdin" {
		t.Fatalf("stdout = %q, want %q", got, "from stdin")
	}
}

func TestMemoryCreateRejectsBodyAndStdinTogether(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "x", "body", "--stdin"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(memory create) exit = %d, want %d", code, ExitUsage)
	}
}

func TestMemoryUpdateRejectsBodyAndStdinTogether(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "x", "body"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(memory create) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "update", "--workspace", dir, "x", "body", "--stdin"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(memory update) exit = %d, want %d", code, ExitUsage)
	}
}

func TestMemoryListListsEverything(t *testing.T) {
	dir := initTestWorkspace(t)

	run := func(args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		full := append([]string{"memory", "create", "--workspace", dir}, args...)
		if code := Run(context.Background(), RunOptions{Args: full, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
			t.Fatalf("Run(memory create %v) exit = %d, stderr = %q", args, code, stderr.String())
		}
	}
	run("--key", "alpha", "about cats")
	run("--key", "beta", "about dogs")

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "list", "--workspace", dir, "--json"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory list) exit = %d, stderr = %q", code, stderr.String())
	}
	var results []MemoryResult
	if err := json.Unmarshal(stdout.Bytes(), &results); err != nil {
		t.Fatalf("json.Unmarshal(%q) error = %v", stdout.String(), err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v, want 2 entries", results)
	}
}

func TestMemorySearchQueryFiltersByKeyOrBody(t *testing.T) {
	dir := initTestWorkspace(t)

	run := func(args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		full := append([]string{"memory", "create", "--workspace", dir}, args...)
		if code := Run(context.Background(), RunOptions{Args: full, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
			t.Fatalf("Run(memory create %v) exit = %d, stderr = %q", args, code, stderr.String())
		}
	}
	run("--key", "alpha", "about cats")
	run("--key", "beta", "about dogs")

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "search", "--workspace", dir, "--json", "cats"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory search) exit = %d, stderr = %q", code, stderr.String())
	}
	var results []MemoryResult
	if err := json.Unmarshal(stdout.Bytes(), &results); err != nil {
		t.Fatalf("json.Unmarshal(%q) error = %v", stdout.String(), err)
	}
	if len(results) != 1 || results[0].Key != "alpha" {
		t.Fatalf("results = %+v, want exactly [alpha]", results)
	}
}

func TestMemoryRemoveDeletesMemory(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"memory", "create", "--workspace", dir, "--key", "temp", "body"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(memory create) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "remove", "--workspace", dir, "temp"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(memory remove) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"memory", "get", "--workspace", dir, "temp"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitNotFound {
		t.Fatalf("Run(memory get) after remove exit = %d, want %d", code, ExitNotFound)
	}
}

func TestMemoryRemoveMissingKeyIsNotFound(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"memory", "remove", "--workspace", dir, "does-not-exist"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitNotFound {
		t.Fatalf("Run(memory remove) exit = %d, want %d", code, ExitNotFound)
	}
}

// TestMemoryCommandsRejectRemovedDBFlag covers every memory command that
// takes a leading positional key/query: the removed global --db flag must
// be identified as an unknown flag rather than swallowed as the
// key/query or misreported through a wrong-arity error.
func TestMemoryCommandsRejectRemovedDBFlag(t *testing.T) {
	dir := initTestWorkspace(t)

	cases := []struct {
		name    string
		args    []string
		wantCmd string
	}{
		{"get", []string{"memory", "get", "somekey"}, "memory get"},
		{"remove", []string{"memory", "remove", "somekey"}, "memory remove"},
		{"search", []string{"memory", "search", "query"}, "memory search"},
		{"list", []string{"memory", "list"}, "memory list"},
	}
	dbForms := []struct {
		lead []string
		want string
	}{
		{[]string{"--db", "/tmp/example.sqlite"}, "--db"},
		{[]string{"--db=/tmp/example.sqlite"}, "--db=/tmp/example.sqlite"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, form := range dbForms {
				var stdout, stderr bytes.Buffer
				args := append(append([]string{}, form.lead...), tc.args...)
				args = append(args, "--workspace", dir)
				code := Run(context.Background(), RunOptions{Args: args, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
				if code != ExitUsage {
					t.Fatalf("Run(%v) exit = %d, want %d, stderr=%q", args, code, ExitUsage, stderr.String())
				}
				want := `bdd: ` + tc.wantCmd + `: unknown flag "` + form.want + `"`
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("Run(%v) stderr = %q, want it to contain %q", args, stderr.String(), want)
				}
			}
		})
	}
}
