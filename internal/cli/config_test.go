package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// initTestWorkspace initializes a fresh workspace under a temp dir and
// returns its path, failing the test on error.
func initTestWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"init", "--prefix", "acme", dir}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(init) exit = %d, stderr = %q", code, stderr.String())
	}
	return dir
}

func TestConfigSetGetUnsetRoundTrip(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"config", "set", "--workspace", dir, "greeting", "hello"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config set) exit = %d, stderr = %q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "greeting=hello" {
		t.Fatalf("stdout = %q, want %q", got, "greeting=hello")
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"config", "get", "--workspace", dir, "--json", "greeting"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config get) exit = %d, stderr = %q", code, stderr.String())
	}
	var got ConfigEntryResult
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal(%q) error = %v", stdout.String(), err)
	}
	if got.Key != "greeting" || got.Value != "hello" {
		t.Fatalf("got = %+v, want key=greeting value=hello", got)
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"config", "unset", "--workspace", dir, "greeting"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config unset) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"config", "get", "--workspace", dir, "greeting"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitNotFound {
		t.Fatalf("Run(config get) after unset exit = %d, want %d", code, ExitNotFound)
	}
}

func TestConfigListJSON(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"config", "set", "--workspace", dir, "a", "1"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(config set a) exit = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), RunOptions{Args: []string{"config", "set", "--workspace", dir, "b", "2"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(config set b) exit = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code := Run(context.Background(), RunOptions{Args: []string{"config", "list", "--workspace", dir, "--json"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config list) exit = %d, stderr = %q", code, stderr.String())
	}
	var entries []ConfigEntryResult
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("json.Unmarshal(%q) error = %v", stdout.String(), err)
	}
	// config list always includes a workspace.prefix entry sourced from the
	// workspace table, sorted alongside the ordinary config-table rows.
	if len(entries) != 3 {
		t.Fatalf("len(entries) = %d, want 3", len(entries))
	}
	if entries[0].Key != "a" || entries[1].Key != "b" || entries[2].Key != "workspace.prefix" {
		t.Fatalf("entries = %+v, want ordered a, b, workspace.prefix", entries)
	}
}

func TestConfigSetStatusCustomPreviewsReadinessImpact(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"config", "set", "--workspace", dir, "status.custom", "qa_testing:wip"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config set status.custom) exit = %d, stderr = %q", code, stderr.String())
	}

	// No cards use qa_testing yet, so changing its category should report no
	// impact.
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"config", "set", "--workspace", dir, "--json", "status.custom", "qa_testing:active"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config set status.custom) exit = %d, stderr = %q", code, stderr.String())
	}
	var result ConfigSetResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("json.Unmarshal(%q) error = %v", stdout.String(), err)
	}
	if len(result.Impact) != 0 {
		t.Fatalf("result.Impact = %v, want empty (no cards use qa_testing)", result.Impact)
	}
}

func TestConfigSetRejectsBadStatusCategory(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"config", "set", "--workspace", dir, "status.custom", "oops:not_a_category"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(config set) exit = %d, want %d, stderr = %q", code, ExitUsage, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
}

func TestConfigGetMissingKeyIsNotFound(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"config", "get", "--workspace", dir, "does.not.exist"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitNotFound {
		t.Fatalf("Run(config get) exit = %d, want %d", code, ExitNotFound)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
}

func TestConfigSetGetWorkspacePrefixRoundTrip(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"config", "set", "--workspace", dir, "workspace.prefix", "example-platform"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config set workspace.prefix) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); !strings.HasPrefix(got, "workspace.prefix=example-platform") {
		t.Fatalf("stdout = %q, want it to start with %q", got, "workspace.prefix=example-platform")
	}
	if !strings.Contains(stdout.String(), "not renamed") {
		t.Fatalf("stdout = %q, want it to mention existing card IDs were not renamed", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"config", "get", "--workspace", dir, "workspace.prefix"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config get workspace.prefix) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "example-platform" {
		t.Fatalf("stdout = %q, want %q", got, "example-platform")
	}

	// workspace.prefix appears in config list, sourced from the workspace
	// table, but no row named workspace.prefix exists in the config table
	// itself (see the ConfigList doc comment).
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"config", "list", "--workspace", dir, "--json"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config list) exit = %d, stderr = %q", code, stderr.String())
	}
	var entries []ConfigEntryResult
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("json.Unmarshal(%q) error = %v", stdout.String(), err)
	}
	found := false
	for _, e := range entries {
		if e.Key == "workspace.prefix" {
			found = true
			if e.Value != "example-platform" {
				t.Fatalf("config list workspace.prefix value = %q, want %q", e.Value, "example-platform")
			}
		}
	}
	if !found {
		t.Fatalf("config list missing workspace.prefix entry: %+v", entries)
	}
}

func TestConfigSetWorkspacePrefixRejectsInvalidValue(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"config", "set", "--workspace", dir, "workspace.prefix", "Bad Prefix"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(config set workspace.prefix) exit = %d, want %d, stderr = %q", code, ExitUsage, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"config", "get", "--workspace", dir, "workspace.prefix"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config get workspace.prefix) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "acme" {
		t.Fatalf("stdout = %q, want unchanged %q", got, "acme")
	}
}

func TestConfigUnsetWorkspacePrefixIsRejected(t *testing.T) {
	dir := initTestWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"config", "unset", "--workspace", dir, "workspace.prefix"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(config unset workspace.prefix) exit = %d, want %d, stderr = %q", code, ExitUsage, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"config", "get", "--workspace", dir, "workspace.prefix"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(config get workspace.prefix) exit = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "acme" {
		t.Fatalf("stdout = %q, want unchanged %q", got, "acme")
	}
}

// TestConfigSetRejectsPrefixLookAlikeKeys covers the reserved alias set: a
// key that looks like it might control the workspace ID prefix but doesn't
// (config.go's reservedPrefixAliases) must fail loudly, naming
// workspace.prefix, rather than being stored as an inert row.
func TestConfigSetRejectsPrefixLookAlikeKeys(t *testing.T) {
	dir := initTestWorkspace(t)

	for _, key := range []string{"prefix", "issue-prefix", "issue_prefix", "workspace-prefix"} {
		t.Run(key, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), RunOptions{Args: []string{"config", "set", "--workspace", dir, key, "example-platform"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
			if code != ExitUsage {
				t.Fatalf("Run(config set %s) exit = %d, want %d, stderr = %q", key, code, ExitUsage, stderr.String())
			}
			if !strings.Contains(stderr.String(), "workspace.prefix") {
				t.Fatalf("Run(config set %s) stderr = %q, want it to name workspace.prefix", key, stderr.String())
			}

			// No row named key was created in the config table.
			var listOut, listErr bytes.Buffer
			listCode := Run(context.Background(), RunOptions{Args: []string{"config", "list", "--workspace", dir, "--json"}, Stdin: strings.NewReader(""), Stdout: &listOut, Stderr: &listErr, Version: "dev", Commit: "unspecified"})
			if listCode != ExitSuccess {
				t.Fatalf("Run(config list) exit = %d, stderr = %q", listCode, listErr.String())
			}
			var entries []ConfigEntryResult
			if err := json.Unmarshal(listOut.Bytes(), &entries); err != nil {
				t.Fatalf("json.Unmarshal(%q) error = %v", listOut.String(), err)
			}
			for _, e := range entries {
				if e.Key == key {
					t.Fatalf("config list unexpectedly includes rejected key %q: %+v", key, entries)
				}
			}
		})
	}
}

// TestConfigCommandsRejectRemovedDBFlag covers every config command that
// takes a leading positional key (or key+value): the removed global --db
// flag must be identified as an unknown flag rather than swallowed as the
// key or misreported through a wrong-arity error.
func TestConfigCommandsRejectRemovedDBFlag(t *testing.T) {
	dir := initTestWorkspace(t)

	cases := []struct {
		name    string
		args    []string
		wantCmd string
	}{
		{"get", []string{"config", "get", "somekey"}, "config get"},
		{"set", []string{"config", "set", "somekey", "someval"}, "config set"},
		{"unset", []string{"config", "unset", "somekey"}, "config unset"},
		{"list", []string{"config", "list"}, "config list"},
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
