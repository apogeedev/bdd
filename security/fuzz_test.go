package security_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apogeedev/bdd/cli"
)

// fuzzGuardPaths are absolute host paths the seed corpus aims at denied
// host-path commands. A healthy delegated runner never touches them; the
// per-iteration stat is the cheapest whole-filesystem spot check that a
// regression in the deny table cannot silently write through a seed.
var fuzzGuardPaths = []string{
	"/tmp/bdd-fuzz-seed-ws",
	"/tmp/bdd-fuzz-seed-out.sqlite",
	"/tmp/bdd-fuzz-seed-snap.sqlite",
	"/tmp/bdd-fuzz-seed-in.txt",
	"/tmp/bdd-fuzz-seed-out.bin",
}

// walkRoot returns a relpath -> content map of everything under root
// (empty content for directories), so callers can detect any created,
// modified, or deleted entry afterwards.
func walkRoot(t *testing.T, root string) map[string]string {
	t.Helper()
	entries := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			entries[filepath.ToSlash(rel)] = ""
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		entries[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// underWorkspace reports whether rel is the workspace directory itself or
// anything beneath it — the one place a delegated invocation may write.
func underWorkspace(rel string) bool {
	return rel == "ws" || strings.HasPrefix(rel, "ws/")
}

// FuzzDelegatedRun (AC9) is the delegated-mode sibling of internal/cli's
// FuzzRun: NUL-separated argv against a fresh workspace per run, the
// delegated profile, and a fixed actor. It asserts the exit code is always
// one of the five documented codes and that no file outside the workspace
// directory is created, modified, or deleted during the run: the monitored
// root holds the workspace plus decoy files, and the seed corpus's absolute
// paths are checked for absence too.
func FuzzDelegatedRun(f *testing.F) {
	seeds := []string{
		"list\x00--json",
		"status\x00--upgrade",
		"create\x00Fuzz card\x00--type\x00task\x00--json",
		"update\x00sec-000000\x00--claim",
		"close\x00sec-000000",
		"note\x00sec-000000\x00--stdin",
		"memory\x00create\x00body\x00--key\x00k1",
		"memory\x00update\x00k1\x00--stdin",
		"rune\x00set\x00doc/x\x00--body\x00text",
		"attachment\x00add\x00sec-000000\x00-\x00--filename\x00f.bin\x00--mime\x00image/png",
		"attachment\x00show\x0000000000-0000-0000-0000-000000000000\x00--data",
		"config\x00set\x00hooks.enabled\x00true",
		"config\x00unset\x00hooks.enabled",
		// Host-path attacks: denied before any filesystem access.
		"init\x00/tmp/bdd-fuzz-seed-ws",
		"snapshot\x00--output\x00/tmp/bdd-fuzz-seed-out.sqlite",
		"restore\x00/tmp/bdd-fuzz-seed-snap.sqlite\x00--force",
		"attachment\x00save\x0000000000-0000-0000-0000-000000000000\x00/tmp/bdd-fuzz-seed-out.bin",
		"create\x00t\x00--description-file\x00/tmp/bdd-fuzz-seed-in.txt",
		"rune\x00set\x00doc/x\x00--body-file\x00/tmp/bdd-fuzz-seed-in.txt",
		// Reserved-global overrides, both positions and forms.
		"--workspace\x00/tmp\x00list",
		"list\x00--workspace=/tmp",
		"--actor\x00spoofed\x00list",
		"list\x00--actor=spoofed",
		"-C\x00/tmp\x00status",
		"delete\x00sec-000000\x00--force",
		"prime",
		"",
		"\x00\x00--\x00-",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		args := strings.Split(raw, "\x00")
		if len(args) == 1 && args[0] == "" {
			args = nil
		}
		if len(args) > 64 {
			t.Skip("too many arguments to be a useful fuzz case")
		}

		root := t.TempDir()
		ws := filepath.Join(root, "ws")
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		decoy := filepath.Join(root, "decoy.txt")
		if err := os.WriteFile(decoy, []byte("do not touch\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "keep"), 0o755); err != nil {
			t.Fatal(err)
		}
		nested := filepath.Join(root, "keep", "nested.txt")
		if err := os.WriteFile(nested, []byte("do not touch either\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := walkRoot(t, root)

		var stdout, stderr bytes.Buffer
		code := cli.Runner{
			Profile:   cli.ProfileDelegated,
			Workspace: ws,
			Actor:     "fuzz-actor",
			Stdin:     strings.NewReader("fuzz stdin bytes\n"),
			Stdout:    &stdout,
			Stderr:    &stderr,
		}.Run(context.Background(), args)

		switch code {
		case cli.ExitSuccess, cli.ExitOther, cli.ExitUsage, cli.ExitNotFound, cli.ExitConflict:
		default:
			t.Fatalf("Run(%q) returned undocumented exit code %d (stderr=%q)", args, code, stderr.String())
		}

		after := walkRoot(t, root)
		for path, content := range before {
			if !underWorkspace(path) && after[path] != content {
				t.Fatalf("Run(%q) modified or deleted %s outside the workspace (stderr=%q)", args, path, stderr.String())
			}
		}
		for path := range after {
			if _, existed := before[path]; !existed && !underWorkspace(path) {
				t.Fatalf("Run(%q) created %s outside the workspace (stderr=%q)", args, path, stderr.String())
			}
		}
		for _, guard := range fuzzGuardPaths {
			if _, err := os.Stat(guard); !os.IsNotExist(err) {
				t.Fatalf("Run(%q) touched %s (stat: %v), want it never created", args, guard, err)
			}
		}
		_ = stdout
	})
}
