package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apogeedev/bdd"
	"github.com/apogeedev/bdd/tools/migrate/internal/sourcebd"
)

func TestHelpDoesNotTouchWorkspaceOrDestination(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing")
	destination := filepath.Join(root, "uncreated", "bdd.sqlite")
	var stdout, stderr bytes.Buffer
	if got := runMain(context.Background(), []string{"--help", "--workspace", missing, "--destination", destination}, &stdout, &stderr); got != 0 {
		t.Fatalf("help exit = %d, want 0", got)
	}
	if stdout.String() != usage || stderr.Len() != 0 {
		t.Fatalf("help streams = (%q, %q)", stdout.String(), stderr.String())
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("help touched destination: stat error = %v", err)
	}
}

func TestVersionDoesNotTouchWorkspaceOrDestination(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if got := runMain(context.Background(), []string{"--version"}, &stdout, &stderr); got != 0 {
		t.Fatalf("version exit = %d, want 0", got)
	}
	if stdout.String() != "bdd-migration version "+version+" ("+commit+")\n" || stderr.Len() != 0 {
		t.Fatalf("version streams = (%q, %q)", stdout.String(), stderr.String())
	}
}

func TestArgumentErrorsAreExitTwoAndDoNotWriteStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if got := runMain(context.Background(), []string{"--unknown"}, &stdout, &stderr); got != 2 {
		t.Fatalf("unknown flag exit = %d, want 2", got)
	}
	if stdout.Len() != 0 || stderr.Len() == 0 {
		t.Fatalf("unknown flag streams = (%q, %q)", stdout.String(), stderr.String())
	}
}

func TestDestinationFilesystemErrorsAreExitOneAndDoNotWriteStdout(t *testing.T) {
	root := t.TempDir()
	blockingFile := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(blockingFile, []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(blockingFile, "store.sqlite")
	var stdout, stderr bytes.Buffer

	if got := runMain(context.Background(), []string{"--workspace", root, "--destination", destination}, &stdout, &stderr); got != 1 {
		t.Fatalf("exit = %d, want 1; stdout = %q, stderr = %q", got, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
	if stderr.String() != "error: resolve destination: not a directory\n" {
		t.Fatalf("stderr = %q", stderr.String())
	}
	contents, err := os.ReadFile(blockingFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "blocker" {
		t.Fatalf("blocking file contents = %q", contents)
	}
}

func TestParseArgsCanonicalizesWorkspaceAndRelativeDestination(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	o, err := parseArgs([]string{"--workspace", root, "--destination", "out/store.sqlite"}, new(bytes.Buffer))
	if err != nil {
		t.Fatal(err)
	}
	canonicalRoot, err := canonicalPath(root)
	if err != nil {
		t.Fatal(err)
	}
	if o.workspace != canonicalRoot || o.destination != filepath.Join(canonicalRoot, "out", "store.sqlite") {
		t.Fatalf("options = %#v", o)
	}
}

func TestSourceConfigAcceptsLegacyCustomStatusName(t *testing.T) {
	cfg, err := sourceConfig([]byte(`[{"name":"awaiting_review","category":"wip"}]`), []byte(`[]`), []byte("awaiting_review\n"), nil, []byte("demo\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LegacyStatusCategories["awaiting_review"] != "wip" || cfg.IssuePrefix != "demo" {
		t.Fatalf("config = %#v", cfg)
	}
}

func TestSourceConfigAcceptsBD112Envelopes(t *testing.T) {
	statuses := []byte(`{"built_in_statuses":[{"name":"open","category":"active"}],"custom_statuses":[{"name":"reviewing","category":"wip"}],"schema_version":1}`)
	types := []byte(`{"core_types":[{"name":"task"}],"custom_types":["role","runbook"],"schema_version":1}`)
	cfg, err := sourceConfig(statuses, types, []byte("reviewing\n"), []byte("role,runbook\n"), []byte("demo\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StatusCategories["open"] != "active" || cfg.StatusCategories["reviewing"] != "wip" || !cfg.CustomTypes["role"] || !cfg.CustomTypes["runbook"] || cfg.IssuePrefix != "demo" {
		t.Fatalf("config = %#v", cfg)
	}
}

func TestRunMainImportsWithBD112CommandEnvelopes(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	bd := filepath.Join(workspace, "fake-bd")
	script := `#!/bin/sh
case "$2" in
version) printf 'bd version 1.1.2\n' ;;
statuses) printf '%s\n' '{"built_in_statuses":[{"name":"open","category":"active"}],"custom_statuses":[{"name":"awaiting_review","category":"wip"}],"schema_version":1}' ;;
types) printf '%s\n' '{"core_types":[{"name":"task"}],"custom_types":["role"],"schema_version":1}' ;;
config) case "$4" in status.custom) printf 'awaiting_review\n' ;; types.custom) printf 'role\n' ;; issue-prefix) printf 'demo\n' ;; esac ;;
export) printf '%s\n' '{"_type":"issue","id":"demo-parent","title":"parent","status":"open","issue_type":"task"}' '{"_type":"issue","id":"demo-child","title":"child","status":"open","issue_type":"task","dependencies":[{"issue_id":"demo-child","depends_on_id":"demo-parent","type":"blocks"}]}' ;;
esac
`
	if err := os.WriteFile(bd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(workspace, "destination.sqlite")
	var stdout, stderr bytes.Buffer
	if got := runMain(context.Background(), []string{"--workspace", workspace, "--bd", bd, "--destination", destination}, &stdout, &stderr); got != 0 {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", got, stdout.String(), stderr.String())
	}
	canonicalDestination, err := canonicalPath(destination)
	if err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "wrote to "+canonicalDestination+"\n" || stderr.Len() != 0 {
		t.Fatalf("streams = (%q, %q)", stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if got := runMain(context.Background(), []string{"--workspace", workspace, "--bd", bd, "--destination", destination}, &stdout, &stderr); got != 0 {
		t.Fatalf("rerun exit = %d, stdout = %q, stderr = %q", got, stdout.String(), stderr.String())
	}
	if stdout.String() != "wrote to "+canonicalDestination+"\n" || stderr.Len() != 0 {
		t.Fatalf("rerun streams = (%q, %q)", stdout.String(), stderr.String())
	}
}

func TestRunMainRejectsUnsupportedBDVersionWithoutFlag(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	bd := filepath.Join(workspace, "fake-bd")
	script := "#!/bin/sh\nprintf 'bd version 1.2.0\\n'\n"
	if err := os.WriteFile(bd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	got := runMain(context.Background(), []string{"--workspace", workspace, "--bd", bd}, &stdout, &stderr)
	if got != 2 {
		t.Fatalf("exit = %d, want 2; stdout = %q, stderr = %q", got, stdout.String(), stderr.String())
	}
	if !bytes.Contains(stderr.Bytes(), []byte(`unsupported bd version "1.2.0" (supported: 1.0.x, 1.1.x)`)) {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunMainProceedsWithUnsupportedBDVersionWhenFlagSet(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	bd := filepath.Join(workspace, "fake-bd")
	script := `#!/bin/sh
case "$2" in
version) printf 'bd version 1.2.0\n' ;;
statuses) printf '%s\n' '{"built_in_statuses":[{"name":"open","category":"active"}],"custom_statuses":[],"schema_version":1}' ;;
types) printf '%s\n' '{"core_types":[{"name":"task"}],"custom_types":[],"schema_version":1}' ;;
config) case "$4" in status.custom) printf '\n' ;; types.custom) printf '\n' ;; issue-prefix) printf 'demo\n' ;; esac ;;
export) printf '%s\n' '{"_type":"issue","id":"demo-1","title":"solo","status":"open","issue_type":"task"}' ;;
esac
`
	if err := os.WriteFile(bd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(workspace, "destination.sqlite")
	var stdout, stderr bytes.Buffer
	got := runMain(context.Background(), []string{"--workspace", workspace, "--bd", bd, "--destination", destination, "--allow-unsupported-bd-version"}, &stdout, &stderr)
	if got != 0 {
		t.Fatalf("exit = %d, want 0; stdout = %q, stderr = %q", got, stdout.String(), stderr.String())
	}
	if !bytes.Contains(stderr.Bytes(), []byte(`warning: proceeding with unsupported bd version "1.2.0" (supported: 1.0.x, 1.1.x)`)) {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunMainRejectsMalformedVersionOutputEvenWithFlag(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	bd := filepath.Join(workspace, "fake-bd")
	script := "#!/bin/sh\nprintf 'not a version line\\n'\n"
	if err := os.WriteFile(bd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	got := runMain(context.Background(), []string{"--workspace", workspace, "--bd", bd, "--allow-unsupported-bd-version"}, &stdout, &stderr)
	if got == 0 {
		t.Fatalf("exit = %d, want non-zero; stdout = %q, stderr = %q", got, stdout.String(), stderr.String())
	}
	if !bytes.Contains(stderr.Bytes(), []byte("unsupported bd version output")) {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestHelpListsAllowUnsupportedBDVersionFlag(t *testing.T) {
	if !strings.Contains(usage, "--allow-unsupported-bd-version") {
		t.Fatalf("usage = %q, missing --allow-unsupported-bd-version", usage)
	}
}

func TestUnsetIssuePrefixIsInferredFromSourceID(t *testing.T) {
	if got := configuredPrefix([]byte("issue-prefix (not set)\n")); got != "" {
		t.Fatalf("configuredPrefix = %q", got)
	}

	tests := []struct {
		name       string
		ids        []string
		wantPrefix string
		wantErr    bool
	}{
		{name: "hyphenated prefix", ids: []string{"example-platform-abc"}, wantPrefix: "example-platform"},
		{name: "hierarchical hyphenated prefix", ids: []string{"example-platform-abc.1"}, wantPrefix: "example-platform"},
		{name: "single component prefix", ids: []string{"demo-1"}, wantPrefix: "demo"},
		{name: "no hyphen", ids: []string{"demo1"}, wantErr: true},
		{name: "nothing after last hyphen", ids: []string{"foo-"}, wantErr: true},
		{name: "all invalid IDs", ids: []string{"demo1", "foo-"}, wantErr: true},
		{
			name:       "invalid IDs fall back to a later valid one",
			ids:        []string{"demo1", "foo-", "demo-1"},
			wantPrefix: "demo",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var lines []string
			for _, id := range tt.ids {
				lines = append(lines, fmt.Sprintf(`{"_type":"issue","id":%q}`, id))
			}
			records, err := sourcebd.ParseJSONL(bytes.NewBufferString(strings.Join(lines, "\n")))
			if err != nil {
				t.Fatal(err)
			}
			got, err := inferPrefix(records)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("inferPrefix(%v) = %q, want error", tt.ids, got)
				}
				return
			}
			if err != nil || got != tt.wantPrefix {
				t.Fatalf("inferPrefix(%v) = %q, %v, want %q, nil", tt.ids, got, err, tt.wantPrefix)
			}
		})
	}
}

// TestConfiguredIssuePrefixTakesPrecedenceOverInference covers acceptance
// case 6: an explicitly configured issue-prefix wins even when the source
// issue IDs would infer a different prefix.
func TestConfiguredIssuePrefixTakesPrecedenceOverInference(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	bd := filepath.Join(workspace, "fake-bd")
	script := `#!/bin/sh
case "$2" in
version) printf 'bd version 1.1.2\n' ;;
statuses) printf '%s\n' '{"built_in_statuses":[{"name":"open","category":"active"}],"custom_statuses":[],"schema_version":1}' ;;
types) printf '%s\n' '{"core_types":[{"name":"task"}],"custom_types":[],"schema_version":1}' ;;
config) case "$4" in status.custom) printf '\n' ;; types.custom) printf '\n' ;; issue-prefix) printf 'demo\n' ;; esac ;;
export) printf '%s\n' '{"_type":"issue","id":"other-platform-abc","title":"solo","status":"open","issue_type":"task"}' ;;
esac
`
	if err := os.WriteFile(bd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(workspace, "destination.sqlite")
	var stdout, stderr bytes.Buffer
	if got := runMain(context.Background(), []string{"--workspace", workspace, "--bd", bd, "--destination", destination}, &stdout, &stderr); got != 0 {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", got, stdout.String(), stderr.String())
	}

	prefix := readDestinationPrefix(t, destination)
	if prefix != "demo" {
		t.Fatalf("destination prefix = %q, want %q (configured prefix must win over inference)", prefix, "demo")
	}
}

// TestUnsetIssuePrefixMigrationStoresHyphenatedPrefix covers acceptance
// case 1: with issue-prefix unset, a hyphenated legacy ID is fully migrated
// into a matching hyphenated workspace prefix.
func TestUnsetIssuePrefixMigrationStoresHyphenatedPrefix(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	bd := filepath.Join(workspace, "fake-bd")
	script := `#!/bin/sh
case "$2" in
version) printf 'bd version 1.1.2\n' ;;
statuses) printf '%s\n' '{"built_in_statuses":[{"name":"open","category":"active"}],"custom_statuses":[],"schema_version":1}' ;;
types) printf '%s\n' '{"core_types":[{"name":"task"}],"custom_types":[],"schema_version":1}' ;;
config) case "$4" in status.custom) printf '\n' ;; types.custom) printf '\n' ;; issue-prefix) printf '(not set)\n' ;; esac ;;
export) printf '%s\n' '{"_type":"issue","id":"example-platform-abc","title":"solo","status":"open","issue_type":"task"}' ;;
esac
`
	if err := os.WriteFile(bd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(workspace, "destination.sqlite")
	var stdout, stderr bytes.Buffer
	if got := runMain(context.Background(), []string{"--workspace", workspace, "--bd", bd, "--destination", destination}, &stdout, &stderr); got != 0 {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", got, stdout.String(), stderr.String())
	}

	prefix := readDestinationPrefix(t, destination)
	if prefix != "example-platform" {
		t.Fatalf("destination prefix = %q, want %q", prefix, "example-platform")
	}
}

func readDestinationPrefix(t *testing.T, path string) string {
	t.Helper()
	db, err := bdd.Open(context.Background(), bdd.OpenOptions{Path: path})
	if err != nil {
		t.Fatalf("open destination: %v", err)
	}
	defer db.Close()
	prefix, err := db.Prefix(context.Background())
	if err != nil {
		t.Fatalf("read destination prefix: %v", err)
	}
	return prefix
}
