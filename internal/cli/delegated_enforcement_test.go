package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// runDelegatedIn is runDelegated with a caller-supplied stdin, for the
// stdin-based variants delegated mode deliberately allows (notes, memory
// bodies, attachment upload).
func runDelegatedIn(t *testing.T, stdin string, args []string, workspace, actor string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{
		Args:      args,
		Stdin:     strings.NewReader(stdin),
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

// TestDelegatedDeniesHostPathCommands (bdd-usc4bi AC3) verifies that every
// command whose purpose is to create, read, or write a caller-selected host
// path is denied with the usage exit code before any side effect: no
// database is created, no backup written, no restore performed, no
// attachment bytes written.
func TestDelegatedDeniesHostPathCommands(t *testing.T) {
	t.Run("init <path>", func(t *testing.T) {
		target := t.TempDir()
		code, stdout, stderr := runDelegated(t, []string{"init", "--prefix", "x", target}, target, "runner-actor")
		if code != ExitUsage {
			t.Fatalf("init exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
		}
		if !strings.Contains(stderr, "denied in delegated mode") {
			t.Fatalf("stderr = %q, want a delegated-mode denial", stderr)
		}
		if _, err := os.Stat(filepath.Join(target, ".bdd")); !os.IsNotExist(err) {
			t.Fatalf("init created bdd data under the caller-selected path anyway (stat .bdd: %v)", err)
		}
	})

	t.Run("init without a path", func(t *testing.T) {
		fresh := t.TempDir()
		code, stdout, stderr := runDelegated(t, []string{"init"}, fresh, "runner-actor")
		if code != ExitUsage {
			t.Fatalf("init exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
		}
		if _, err := os.Stat(filepath.Join(fresh, ".bdd")); !os.IsNotExist(err) {
			t.Fatalf("init created bdd data under the authoritative workspace anyway (stat .bdd: %v)", err)
		}
	})

	t.Run("snapshot", func(t *testing.T) {
		dir := t.TempDir()
		initWorkspace(t, dir)
		code, stdout, stderr := runDelegated(t, []string{"snapshot"}, dir, "runner-actor")
		if code != ExitUsage {
			t.Fatalf("snapshot exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
		}
		if !strings.Contains(stderr, "denied in delegated mode") {
			t.Fatalf("stderr = %q, want a delegated-mode denial", stderr)
		}
		if _, err := os.Stat(filepath.Join(dir, "bdd_backup.sqlite")); !os.IsNotExist(err) {
			t.Fatalf("snapshot wrote the default backup anyway (stat: %v)", err)
		}
	})

	t.Run("snapshot --output <path>", func(t *testing.T) {
		dir := t.TempDir()
		initWorkspace(t, dir)
		out := filepath.Join(t.TempDir(), "sentinel.sqlite")
		code, _, stderr := runDelegated(t, []string{"snapshot", "--output", out}, dir, "runner-actor")
		if code != ExitUsage {
			t.Fatalf("snapshot exit = %d, want %d (stderr=%q)", code, ExitUsage, stderr)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("snapshot wrote the caller-selected output anyway (stat: %v)", err)
		}
	})

	t.Run("restore <path> --force", func(t *testing.T) {
		dir := t.TempDir()
		initWorkspace(t, dir)
		cardID := createCardDelegated(t, dir, "runner-actor", "must survive")

		// The snapshot path need not exist: the denial must happen before
		// any filesystem access, not just before the destructive swap.
		code, stdout, stderr := runDelegated(t, []string{"restore", filepath.Join(t.TempDir(), "missing.sqlite"), "--force"}, dir, "runner-actor")
		if code != ExitUsage {
			t.Fatalf("restore exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
		}
		if !strings.Contains(stderr, "denied in delegated mode") {
			t.Fatalf("stderr = %q, want a delegated-mode denial", stderr)
		}
		if got := delegatedCardCount(t, dir); got != 1 {
			t.Fatalf("workspace has %d cards after the denied restore, want 1", got)
		}
		if got := delegatedHistoryActors(t, dir, cardID); len(got) != 1 || got[0] != "runner-actor" {
			t.Fatalf("history changed by a denied restore: %v", got)
		}
	})

	t.Run("attachment save <uuid> <path>", func(t *testing.T) {
		dir := t.TempDir()
		initWorkspace(t, dir)
		cardID := createCardDelegated(t, dir, "runner-actor", "with attachment")
		uuid := addAttachmentViaStdin(t, dir, cardID, "file.bin", "application/octet-stream", []byte("blob"))

		out := filepath.Join(t.TempDir(), "out.bin")
		code, stdout, stderr := runDelegated(t, []string{"attachment", "save", uuid, out}, dir, "runner-actor")
		if code != ExitUsage {
			t.Fatalf("attachment save exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
		}
		if !strings.Contains(stderr, "denied in delegated mode") {
			t.Fatalf("stderr = %q, want a delegated-mode denial", stderr)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("attachment save wrote the caller-selected path anyway (stat: %v)", err)
		}
	})
}

// TestDelegatedDeniesHostPathFlags (bdd-usc4bi AC3) verifies that the
// file-taking flag variants of create and rune set are denied with the
// usage exit code, that the denial fires even when an inline equivalent is
// also supplied, and that no card or rune is created and the sentinel file
// is left untouched.
func TestDelegatedDeniesHostPathFlags(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)

	sentinel := filepath.Join(t.TempDir(), "secret.txt")
	const secret = "host file contents"
	if err := os.WriteFile(sentinel, []byte(secret), 0o644); err != nil {
		t.Fatal(err)
	}

	denyCases := []struct {
		name string
		args []string
		flag string
	}{
		{"create --description-file", []string{"create", "t", "--type", "bug", "--reproduce", "r", "--acceptance", "a", "--description-file", sentinel}, "--description-file"},
		{"create --reproduce-file", []string{"create", "t", "--type", "bug", "--acceptance", "a", "--reproduce-file", sentinel}, "--reproduce-file"},
		{"create --design-file", []string{"create", "t", "--type", "decision", "--description", "d", "--acceptance", "a", "--design-file", sentinel}, "--design-file"},
		{"create --acceptance-file", []string{"create", "t", "--type", "feature", "--acceptance-file", sentinel}, "--acceptance-file"},
		{"create --description-file alongside inline --description", []string{"create", "t", "--description", "inline", "--description-file", sentinel}, "--description-file"},
		{"rune set --body-file", []string{"rune", "set", "doc/x", "--kind", "doc", "--title", "T", "--body-file", sentinel}, "--body-file"},
		{"rune set --body-file alongside inline --body", []string{"rune", "set", "doc/x", "--body", "inline", "--body-file", sentinel}, "--body-file"},
	}
	for _, tc := range denyCases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runDelegated(t, tc.args, dir, "runner-actor")
			if code != ExitUsage {
				t.Fatalf("exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
			}
			if !strings.Contains(stderr, tc.flag+" is denied in delegated mode") {
				t.Fatalf("stderr = %q, want a denial naming %s", stderr, tc.flag)
			}
		})
	}

	// No side effect: no card, no rune, and the sentinel is byte-identical.
	if got := delegatedCardCount(t, dir); got != 0 {
		t.Fatalf("workspace has %d cards after the denied creates, want 0", got)
	}
	code, _, stderr := runDelegated(t, []string{"rune", "get", "doc/x"}, dir, "runner-actor")
	if code != ExitNotFound {
		t.Fatalf("rune get after denied rune set exit = %d, want %d (stderr=%q)", code, ExitNotFound, stderr)
	}
	data, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != secret {
		t.Fatalf("sentinel file was modified by the denied invocations: %q", data)
	}
}

// TestDelegatedAttachmentAddPathSemantics (bdd-usc4bi AC3/AC4) verifies the
// one argument-mode rule in the classification: `attachment add <card>
// <path>` is allowed only when <path> is exactly "-" so the bytes come from
// the runner's stdin.
func TestDelegatedAttachmentAddPathSemantics(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)
	cardID := createCardDelegated(t, dir, "runner-actor", "host card")

	hostFile := filepath.Join(t.TempDir(), "host.png")
	if err := os.WriteFile(hostFile, []byte("host bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{"absolute path", hostFile},
		{"relative path", "./relative.png"},
	} {
		t.Run("denies "+tc.name, func(t *testing.T) {
			code, stdout, stderr := runDelegated(t, []string{"attachment", "add", cardID, tc.path}, dir, "runner-actor")
			if code != ExitUsage {
				t.Fatalf("exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
			}
			if !strings.Contains(stderr, "denied in delegated mode") {
				t.Fatalf("stderr = %q, want a delegated-mode denial", stderr)
			}
		})
	}

	// The host file was neither read nor modified, and the card gained no
	// attachment from the denied attempts.
	data, err := os.ReadFile(hostFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "host bytes" {
		t.Fatalf("host file was modified: %q", data)
	}
	code, stdout, stderr := runDelegated(t, []string{"show", cardID, "--json"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("show exit = %d, stderr = %q", code, stderr)
	}
	if strings.Contains(stdout, "attachments") {
		t.Fatalf("show after denied adds mentions attachments: %s", stdout)
	}

	// The stdin form is the allowed transport, and --filename/--mime are
	// its classified flags.
	payload := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00}
	code, stdout, stderr = runDelegatedIn(t, string(payload), []string{"attachment", "add", cardID, "-", "--filename", "x.png", "--mime", "image/png", "--json"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("attachment add - exit = %d, stderr = %q", code, stderr)
	}
	var added struct {
		UUID string `json:"uuid"`
	}
	if err := json.Unmarshal([]byte(stdout), &added); err != nil || added.UUID == "" {
		t.Fatalf("attachment add - output = %q (err %v), want a uuid", stdout, err)
	}

	// The bytes round-trip through the stream-oriented read side.
	var dataOut bytes.Buffer
	var errOut bytes.Buffer
	code = Run(context.Background(), RunOptions{
		Args: []string{"attachment", "show", added.UUID, "--data"}, Stdin: strings.NewReader(""),
		Stdout: &dataOut, Stderr: &errOut, Version: "dev", Commit: "unspecified",
		Policy: Policy{Delegated: true}, Workspace: dir, Actor: "runner-actor",
	})
	if code != ExitSuccess {
		t.Fatalf("attachment show --data exit = %d, stderr = %q", code, errOut.String())
	}
	if !bytes.Equal(dataOut.Bytes(), payload) {
		t.Fatalf("attachment bytes = %q, want the stdin payload %q", dataOut.Bytes(), payload)
	}
}

// TestDelegatedConfigKeyDispositions (bdd-usc4bi item 4) verifies the
// config-key classification: hooks.enabled is denied for both set and unset
// (a delegated invocation must not be able to arm hook execution for a
// later local invocation), the other declared keys are allowed, and
// arbitrary unrecognized keys stay allowed as inert rows.
func TestDelegatedConfigKeyDispositions(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)

	t.Run("config set hooks.enabled is denied", func(t *testing.T) {
		code, stdout, stderr := runDelegated(t, []string{"config", "set", "hooks.enabled", "true"}, dir, "runner-actor")
		if code != ExitUsage {
			t.Fatalf("exit = %d, want %d (stdout=%q stderr=%q)", code, ExitUsage, stdout, stderr)
		}
		if !strings.Contains(stderr, "hooks.enabled is denied in delegated mode") {
			t.Fatalf("stderr = %q, want a hooks.enabled denial", stderr)
		}
	})

	t.Run("config unset hooks.enabled is denied", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"config", "unset", "hooks.enabled"}, dir, "runner-actor")
		if code != ExitUsage {
			t.Fatalf("exit = %d, want %d (stderr=%q)", code, ExitUsage, stderr)
		}
		if !strings.Contains(stderr, "hooks.enabled is denied in delegated mode") {
			t.Fatalf("stderr = %q, want a hooks.enabled denial", stderr)
		}
	})

	t.Run("hooks.enabled remains unset", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"config", "get", "hooks.enabled"}, dir, "runner-actor")
		if code != ExitNotFound {
			t.Fatalf("config get hooks.enabled exit = %d, want %d (stderr=%q)", code, ExitNotFound, stderr)
		}
	})

	allowed := []struct {
		key       string
		value     string
		skipUnset bool
	}{
		{"status.custom", "qa_testing:wip", false},
		{"types.custom", "incident", false},
		{"attachment.max_bytes", "1024", false},
		// workspace.prefix cannot be unset at the library level (a
		// workspace always has a prefix), so only its set/get are exercised.
		{"workspace.prefix", "zap", true},
	}
	for _, a := range allowed {
		t.Run("config set/get/unset "+a.key+" is allowed", func(t *testing.T) {
			code, _, stderr := runDelegated(t, []string{"config", "set", a.key, a.value}, dir, "runner-actor")
			if code != ExitSuccess {
				t.Fatalf("config set exit = %d, stderr = %q", code, stderr)
			}
			code, stdout, stderr := runDelegated(t, []string{"config", "get", a.key}, dir, "runner-actor")
			if code != ExitSuccess || strings.TrimSpace(stdout) != a.value {
				t.Fatalf("config get %s = (%d, %q), want (%d, %q)", a.key, code, stdout, ExitSuccess, a.value)
			}
			if a.skipUnset {
				return
			}
			code, _, stderr = runDelegated(t, []string{"config", "unset", a.key}, dir, "runner-actor")
			if code != ExitSuccess {
				t.Fatalf("config unset exit = %d, stderr = %q", code, stderr)
			}
		})
	}

	t.Run("arbitrary unrecognized keys stay allowed", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"config", "set", "agent.notes", "hello"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("config set exit = %d, stderr = %q", code, stderr)
		}
		code, stdout, stderr := runDelegated(t, []string{"config", "get", "agent.notes"}, dir, "runner-actor")
		if code != ExitSuccess || strings.TrimSpace(stdout) != "hello" {
			t.Fatalf("config get = (%d, %q), want (%d, \"hello\")", code, stdout, ExitSuccess)
		}
		code, _, stderr = runDelegated(t, []string{"config", "unset", "agent.notes"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("config unset exit = %d, stderr = %q", code, stderr)
		}
	})
}

// TestDelegatedUnclassifiedDenied (bdd-usc4bi AC5, runtime half) proves the
// fail-closed runtime behavior directly: a command and a flag that are not
// in delegatedRules are denied by the PersistentPreRunE check before the
// handler would ever run. (The audit test TestDelegatedRulesCoverTree is
// what turns the same gap red in CI.)
func TestDelegatedUnclassifiedDenied(t *testing.T) {
	var errBuf bytes.Buffer
	streams := &Streams{Stdout: io.Discard, Stderr: &errBuf}
	root := buildRoot(GlobalFlags{Policy: Policy{Delegated: true}}, streams, nil)

	scratch := &cobra.Command{
		Use: "scratch",
		RunE: func(*cobra.Command, []string) error {
			t.Error("unclassified scratch command reached its RunE under delegated mode")
			return nil
		},
	}
	scratch.Flags().String("scratchflag", "", "")
	root.AddCommand(scratch)

	root.SetArgs([]string{"scratch", "--scratchflag", "x"})
	err := root.ExecuteContext(context.Background())
	var ee exitError
	if !errors.As(err, &ee) || ee.code != ExitUsage {
		t.Fatalf("scratch command err = %v, want exitError{%d}", err, ExitUsage)
	}
	if !strings.Contains(errBuf.String(), `"scratch" is not classified for delegated mode`) {
		t.Fatalf("stderr = %q, want an unclassified-command denial", errBuf.String())
	}

	// A scratch flag on an otherwise-classified command is denied the same
	// way.
	errBuf.Reset()
	for _, c := range root.Commands() {
		if c.Name() == "status" {
			c.Flags().Bool("scratchflag", false, "")
		}
	}
	root.SetArgs([]string{"status", "--scratchflag"})
	err = root.ExecuteContext(context.Background())
	if !errors.As(err, &ee) || ee.code != ExitUsage {
		t.Fatalf("scratch flag err = %v, want exitError{%d}", err, ExitUsage)
	}
	if !strings.Contains(errBuf.String(), "--scratchflag is not classified for delegated mode") {
		t.Fatalf("stderr = %q, want an unclassified-flag denial", errBuf.String())
	}
}

// addAttachmentViaStdin uploads an attachment through the delegated stdin
// form and returns its uuid.
func addAttachmentViaStdin(t *testing.T, dir, cardID, filename, mime string, payload []byte) string {
	t.Helper()
	code, stdout, stderr := runDelegatedIn(t, string(payload),
		[]string{"attachment", "add", cardID, "-", "--filename", filename, "--mime", mime, "--json"}, dir, "runner-actor")
	if code != ExitSuccess {
		t.Fatalf("attachment add - exit = %d, stderr = %q", code, stderr)
	}
	var added struct {
		UUID string `json:"uuid"`
	}
	if err := json.Unmarshal([]byte(stdout), &added); err != nil || added.UUID == "" {
		t.Fatalf("attachment add output = %q (err %v), want a uuid", stdout, err)
	}
	return added.UUID
}

// TestDelegatedAllowedSurface (bdd-usc4bi AC4) verifies that the delegated
// profile still permits the full bdd-data surface: every read command, the
// inline-text and --stdin write variants, attachment stdin upload and
// --data download, the lifecycle and edge commands, status --upgrade,
// delete --force, and prime — all against the authoritative workspace.
func TestDelegatedAllowedSurface(t *testing.T) {
	dir := t.TempDir()
	initWorkspace(t, dir)

	// Cards: A is a parent, B its blocked child, C is the claim/close/
	// reopen/delete scratch card, D is the defer scratch card.
	create := func(title string, extra ...string) string {
		t.Helper()
		args := append([]string{"create", title, "--type", "task", "--json"}, extra...)
		code, stdout, stderr := runDelegated(t, args, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("create %q exit = %d, stderr = %q", title, code, stderr)
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(stdout), &created); err != nil || created.ID == "" {
			t.Fatalf("create output = %q (err %v), want an id", stdout, err)
		}
		return created.ID
	}
	a := create("alpha task")
	b := create("beta child", "--parent", a)
	c := create("gamma scratch")
	d := create("delta defer-me")

	t.Run("show --json", func(t *testing.T) {
		code, stdout, stderr := runDelegated(t, []string{"show", a, "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("show exit = %d, stderr = %q", code, stderr)
		}
		var card struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(stdout), &card); err != nil || card.ID != a || card.Type != "task" {
			t.Fatalf("show output = %q (err %v)", stdout, err)
		}
	})

	t.Run("list --status open --json", func(t *testing.T) {
		code, stdout, stderr := runDelegated(t, []string{"list", "--status", "open", "--json", "--limit", "0"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("list exit = %d, stderr = %q", code, stderr)
		}
		var cards []map[string]any
		if err := json.Unmarshal([]byte(stdout), &cards); err != nil || len(cards) != 4 {
			t.Fatalf("list output = %q (err %v), want 4 cards", stdout, err)
		}
	})

	t.Run("search --json", func(t *testing.T) {
		code, stdout, stderr := runDelegated(t, []string{"search", "beta", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("search exit = %d, stderr = %q", code, stderr)
		}
		if !strings.Contains(stdout, b) {
			t.Fatalf("search output = %q, want card %s", stdout, b)
		}
	})

	t.Run("ready --json", func(t *testing.T) {
		code, stdout, stderr := runDelegated(t, []string{"ready", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("ready exit = %d, stderr = %q", code, stderr)
		}
		// A is ready; B is blocked by parent A.
		if !strings.Contains(stdout, a) || strings.Contains(stdout, b) {
			t.Fatalf("ready output = %q, want %s but not %s", stdout, a, b)
		}
	})

	t.Run("update --add-label --json", func(t *testing.T) {
		code, stdout, stderr := runDelegated(t, []string{"update", b, "--add-label", "investigated", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("update exit = %d, stderr = %q", code, stderr)
		}
		if !strings.Contains(stdout, "investigated") {
			t.Fatalf("update output = %q, want the new label", stdout)
		}
	})

	t.Run("update --worktree (inline text flag)", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"update", a, "--worktree", ".worktrees/alpha", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("update exit = %d, stderr = %q", code, stderr)
		}
	})

	t.Run("label add/remove/list", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"label", "add", b, "extra", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("label add exit = %d, stderr = %q", code, stderr)
		}
		code, stdout, stderr := runDelegated(t, []string{"label", "list", b, "--json"}, dir, "runner-actor")
		if code != ExitSuccess || !strings.Contains(stdout, "extra") {
			t.Fatalf("label list = (%d, %q), want extra", code, stdout)
		}
		code, _, stderr = runDelegated(t, []string{"label", "remove", b, "extra", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("label remove exit = %d, stderr = %q", code, stderr)
		}
	})

	t.Run("note --stdin", func(t *testing.T) {
		code, _, stderr := runDelegatedIn(t, "investigated, root cause known\n", []string{"note", b, "--stdin"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("note exit = %d, stderr = %q", code, stderr)
		}
		code, stdout, stderr := runDelegated(t, []string{"show", b}, dir, "runner-actor")
		if code != ExitSuccess || !strings.Contains(stdout, "investigated, root cause known") {
			t.Fatalf("show after note = (%d, %q), want the note body", code, stdout)
		}
	})

	t.Run("memory create/get/update --stdin/list/search/remove", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"memory", "create", "remember this", "--key", "k1"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("memory create exit = %d, stderr = %q", code, stderr)
		}
		code, stdout, stderr := runDelegated(t, []string{"memory", "get", "k1"}, dir, "runner-actor")
		if code != ExitSuccess || !strings.Contains(stdout, "remember this") {
			t.Fatalf("memory get = (%d, %q)", code, stdout)
		}
		code, _, stderr = runDelegatedIn(t, "updated body\n", []string{"memory", "update", "k1", "--stdin"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("memory update --stdin exit = %d, stderr = %q", code, stderr)
		}
		code, stdout, _ = runDelegated(t, []string{"memory", "get", "k1"}, dir, "runner-actor")
		if code != ExitSuccess || !strings.Contains(stdout, "updated body") {
			t.Fatalf("memory get after update = (%d, %q)", code, stdout)
		}
		code, _, stderr = runDelegated(t, []string{"memory", "list"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("memory list exit = %d, stderr = %q", code, stderr)
		}
		code, _, stderr = runDelegated(t, []string{"memory", "search", "updated", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("memory search exit = %d, stderr = %q", code, stderr)
		}
		code, _, stderr = runDelegated(t, []string{"memory", "remove", "k1"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("memory remove exit = %d, stderr = %q", code, stderr)
		}
	})

	t.Run("rune set --body / get / list / search", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"rune", "set", "doc/x", "--kind", "doc", "--title", "Rune T", "--body", "rune body text"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("rune set exit = %d, stderr = %q", code, stderr)
		}
		code, stdout, stderr := runDelegated(t, []string{"rune", "get", "doc/x"}, dir, "runner-actor")
		if code != ExitSuccess || !strings.Contains(stdout, "rune body text") {
			t.Fatalf("rune get = (%d, %q)", code, stdout)
		}
		code, _, stderr = runDelegated(t, []string{"rune", "list", "--kind", "doc"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("rune list exit = %d, stderr = %q", code, stderr)
		}
		code, _, stderr = runDelegated(t, []string{"rune", "search", "rune body"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("rune search exit = %d, stderr = %q", code, stderr)
		}
	})

	t.Run("attachment add - / show --data / show / remove", func(t *testing.T) {
		payload := []byte("png-ish bytes \x00\x01\x02")
		uuid := addAttachmentViaStdin(t, dir, a, "x.png", "image/png", payload)

		var dataOut, errOut bytes.Buffer
		code := Run(context.Background(), RunOptions{
			Args: []string{"attachment", "show", uuid, "--data"}, Stdin: strings.NewReader(""),
			Stdout: &dataOut, Stderr: &errOut, Version: "dev", Commit: "unspecified",
			Policy: Policy{Delegated: true}, Workspace: dir, Actor: "runner-actor",
		})
		if code != ExitSuccess {
			t.Fatalf("attachment show --data exit = %d, stderr = %q", code, errOut.String())
		}
		if !bytes.Equal(dataOut.Bytes(), payload) {
			t.Fatalf("attachment bytes = %q, want %q", dataOut.Bytes(), payload)
		}

		code, stdout, stderr := runDelegated(t, []string{"attachment", "show", uuid}, dir, "runner-actor")
		if code != ExitSuccess || !strings.Contains(stdout, "x.png") {
			t.Fatalf("attachment show = (%d, %q), want metadata naming x.png", code, stdout)
		}

		code, _, stderr = runDelegated(t, []string{"attachment", "remove", uuid}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("attachment remove exit = %d, stderr = %q", code, stderr)
		}
	})

	t.Run("status and status --upgrade", func(t *testing.T) {
		code, stdout, stderr := runDelegated(t, []string{"status", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("status exit = %d, stderr = %q", code, stderr)
		}
		var status StatusResult
		if err := json.Unmarshal([]byte(stdout), &status); err != nil {
			t.Fatalf("unmarshal status output %q: %v", stdout, err)
		}
		if status.Workspace != dir || status.WorkspaceSource != delegatedWorkspaceSource {
			t.Fatalf("status = (%q, %q), want the authoritative workspace", status.Workspace, status.WorkspaceSource)
		}
		code, _, stderr = runDelegated(t, []string{"status", "--upgrade", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("status --upgrade exit = %d, stderr = %q", code, stderr)
		}
	})

	t.Run("delete --force", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"delete", c, "--force"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("delete exit = %d, stderr = %q", code, stderr)
		}
		code, _, stderr = runDelegated(t, []string{"show", c}, dir, "runner-actor")
		if code != ExitNotFound {
			t.Fatalf("show after delete exit = %d, want %d", code, ExitNotFound)
		}
	})

	t.Run("claim, close, reopen", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"update", a, "--claim", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("claim exit = %d, stderr = %q", code, stderr)
		}
		code, _, stderr = runDelegated(t, []string{"close", a, "done for now"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("close exit = %d, stderr = %q", code, stderr)
		}
		code, stdout, stderr := runDelegated(t, []string{"reopen", a, "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("reopen exit = %d, stderr = %q", code, stderr)
		}
		if !strings.Contains(stdout, `"status":"open"`) {
			t.Fatalf("reopen output = %q, want status open", stdout)
		}
	})

	t.Run("defer", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"defer", d, "--until", "2027-01-01T00:00:00Z", "--json"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("defer exit = %d, stderr = %q", code, stderr)
		}
	})

	t.Run("human", func(t *testing.T) {
		code, _, stderr := runDelegated(t, []string{"human", b, "needs product decision"}, dir, "runner-actor")
		if code != ExitSuccess {
			t.Fatalf("human exit = %d, stderr = %q", code, stderr)
		}
	})

	t.Run("parents and children", func(t *testing.T) {
		code, stdout, _ := runDelegated(t, []string{"parents", b, "--json"}, dir, "runner-actor")
		if code != ExitSuccess || !strings.Contains(stdout, a) {
			t.Fatalf("parents = (%d, %q), want %s", code, stdout, a)
		}
		code, stdout, _ = runDelegated(t, []string{"children", a, "--json"}, dir, "runner-actor")
		if code != ExitSuccess || !strings.Contains(stdout, b) {
			t.Fatalf("children = (%d, %q), want %s", code, stdout, b)
		}
	})

	t.Run("history", func(t *testing.T) {
		code, stdout, _ := runDelegated(t, []string{"history", a, "--json"}, dir, "runner-actor")
		if code != ExitSuccess || !strings.Contains(stdout, "runner-actor") {
			t.Fatalf("history = (%d, %q), want events by runner-actor", code, stdout)
		}
	})

	t.Run("statuses, types, prime", func(t *testing.T) {
		for _, args := range [][]string{{"statuses"}, {"types"}, {"prime"}} {
			code, _, stderr := runDelegated(t, args, dir, "runner-actor")
			if code != ExitSuccess {
				t.Fatalf("%v exit = %d, stderr = %q", args, code, stderr)
			}
		}
	})
}
