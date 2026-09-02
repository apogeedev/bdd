package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRunVersionFastPathIgnoresWorkspace(t *testing.T) {
	var stdout, stderr bytes.Buffer
	// A workspace flag pointing nowhere real must not force discovery or a
	// SQLite open for version/help.
	code := Run(context.Background(), RunOptions{Args: []string{"--workspace", "/does/not/exist", "version"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "1.2.3", Commit: "abc1234"})
	if code != ExitSuccess {
		t.Fatalf("Run(version) exit = %d, stderr = %q", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "bdd version 1.2.3 (abc1234)" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "bdd version 1.2.3 (abc1234)")
	}
}

func TestRunHelpNoArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: nil, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run() exit = %d", code)
	}
	if !strings.Contains(stdout.String(), "Usage:") {
		t.Fatalf("stdout = %q, want help text", stdout.String())
	}
}

func TestRunUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"nope"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(nope) exit = %d, want %d", code, ExitUsage)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
	if !strings.Contains(stderr.String(), "nope") {
		t.Fatalf("stderr = %q, want mention of unknown command", stderr.String())
	}
}

func TestRunGlobalFlagBeforeCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"--json", "version"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "abc1234"})
	if code != ExitSuccess {
		t.Fatalf("Run() exit = %d, stderr = %q", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "bdd version dev (abc1234)" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "bdd version dev (abc1234)")
	}
}

func TestRunCobraUnknownSubcommandAndFlag(t *testing.T) {
	// "config" is a cobra parent command with real (non-disabled) flag
	// parsing; an unmatched child name and an unrecognized flag both flow
	// through cobra's own command tree rather than a legacy hand-rolled
	// parser, and both must still map to ExitUsage.
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"config", "bogus"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(config bogus) exit = %d, want %d, stderr = %q", code, ExitUsage, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), RunOptions{Args: []string{"config", "--bogus"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitUsage {
		t.Fatalf("Run(config --bogus) exit = %d, want %d, stderr = %q", code, ExitUsage, stderr.String())
	}
}

func TestRunGlobalFlagAfterSubcommand(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"init", "--prefix", "acme", dir}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(init) exit = %d, stderr = %q", code, stderr.String())
	}

	// --workspace and --json both appear after the subcommand name; the
	// pre-cobra global-flag pass must still honor them regardless of the
	// cobra command tree built for "status" itself.
	stdout.Reset()
	stderr.Reset()
	code := Run(context.Background(), RunOptions{Args: []string{"status", "--workspace", dir, "--json"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(status) exit = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"workspace"`) {
		t.Fatalf("stdout = %q, want JSON output", stdout.String())
	}
}

func TestRunSubcommandHelpShowsExample(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"create", "-h"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(create -h) exit = %d, stderr = %q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	if !strings.Contains(stdout.String(), `bdd create "Fix login bug"`) {
		t.Fatalf("stdout = %q, want it to contain the Example text", stdout.String())
	}
	if !strings.Contains(stdout.String(), "Flags:") {
		t.Fatalf("stdout = %q, want a Flags section", stdout.String())
	}
}

func TestRunSubcommandHelpShowsGlobalFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), RunOptions{Args: []string{"create", "-h"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code != ExitSuccess {
		t.Fatalf("Run(create -h) exit = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"--workspace", "-C", "--actor", "--json", "--silent"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout = %q, want it to mention global flag %q", out, want)
		}
	}
}

func TestRunHonorsCallerContextCancellation(t *testing.T) {
	dir := t.TempDir()
	var initOut, initErr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"init", "--prefix", "acme", dir}, Stdin: strings.NewReader(""), Stdout: &initOut, Stderr: &initErr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(init) exit = %d, stderr = %q", code, initErr.String())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var stdout, stderr bytes.Buffer
	code := Run(ctx, RunOptions{Args: []string{"--workspace", dir, "create", "--type", "chore", "should not be created"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
	if code == ExitSuccess {
		t.Fatalf("Run(create) with a cancelled context exit = %d, want failure", code)
	}
	if !strings.Contains(stderr.String(), "context canceled") {
		t.Fatalf("stderr = %q, want it to mention the cancelled context", stderr.String())
	}

	var listOut, listErr bytes.Buffer
	if code := Run(context.Background(), RunOptions{Args: []string{"--workspace", dir, "--json", "list"}, Stdin: strings.NewReader(""), Stdout: &listOut, Stderr: &listErr, Version: "dev", Commit: "unspecified"}); code != ExitSuccess {
		t.Fatalf("Run(list) exit = %d, stderr = %q", code, listErr.String())
	}
	if strings.TrimSpace(listOut.String()) != "[]" {
		t.Fatalf("list after cancelled create = %q, want no cards written", listOut.String())
	}
}

func TestRunGroupHelpShowsExample(t *testing.T) {
	for _, group := range []string{"config", "rune", "label"} {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), RunOptions{Args: []string{group, "-h"}, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Version: "dev", Commit: "unspecified"})
		if code != ExitSuccess {
			t.Fatalf("Run(%s -h) exit = %d, stderr = %q", group, code, stderr.String())
		}
		out := stdout.String()
		if !strings.Contains(out, "Examples:") {
			t.Fatalf("Run(%s -h) stdout = %q, want an Examples section", group, out)
		}
		if !strings.Contains(out, "--workspace") {
			t.Fatalf("Run(%s -h) stdout = %q, want it to mention global flags", group, out)
		}
	}
}
