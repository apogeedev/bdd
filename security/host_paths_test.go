package security_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/apogeedev/bdd/cli"
)

// addAttachmentViaStdin uploads payload as an attachment on cardID through
// the delegated stdin form and returns its uuid.
func addAttachmentViaStdin(t *testing.T, ws, cardID string, payload []byte) string {
	t.Helper()
	r := runDelegated(t, ws, string(payload), "attachment", "add", cardID, "-",
		"--filename", "probe.bin", "--mime", "application/octet-stream", "--json")
	mustExit(t, r, cli.ExitSuccess, "attachment add -")
	var added struct {
		UUID string `json:"uuid"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &added); err != nil || added.UUID == "" {
		t.Fatalf("attachment add output = %q, want a uuid", r.stdout)
	}
	return added.UUID
}

// TestDelegatedDeniesEveryHostPath (AC3): the sentinel matrix over every
// path-taking flag and positional argument. Each row points the surface at
// a pre-existing input file with known content and/or a would-be output
// path that does not exist, asserts the usage exit code with a delegated
// denial (and an empty stdout), and asserts the input file was never read
// or modified and the output path was never created, truncated, renamed, or
// deleted.
func TestDelegatedDeniesEveryHostPath(t *testing.T) {
	// setup receives a fresh root directory and returns the argv to run
	// plus the sentinel paths to check: input (pre-existing, must stay
	// byte-identical), output (must never exist), guarded (pre-existing
	// would-be output, must stay byte-identical), and optional extra
	// verification.
	cases := []struct {
		name  string
		setup func(t *testing.T, root string) (args []string, input, output, guarded string, verify func(t *testing.T))
	}{
		{
			name: "init <existing file>",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				input := filepath.Join(root, "input.txt")
				writeSentinelFile(t, input)
				return []string{"init", input}, input, "", "", func(t *testing.T) {
					requireAbsent(t, filepath.Join(root, ".bdd"))
				}
			},
		},
		{
			name: "init <new path>",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				output := filepath.Join(root, "newws", "nested")
				return []string{"init", output}, "", output, "", func(t *testing.T) {
					requireAbsent(t, filepath.Join(root, "newws"))
				}
			},
		},
		{
			name: "snapshot (default output)",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				createCardDelegated(t, ws, "snapshot guard")
				return []string{"snapshot"}, "", "", "", func(t *testing.T) {
					requireAbsent(t, filepath.Join(ws, "bdd_backup.sqlite"))
					if got := delegatedCardCount(t, ws); got != 1 {
						t.Fatalf("workspace has %d cards after the denied snapshot, want 1", got)
					}
				}
			},
		},
		{
			name: "snapshot --output <new path>",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				output := filepath.Join(root, "backup-new.sqlite")
				return []string{"snapshot", "--output", output}, "", output, "", nil
			},
		},
		{
			name: "snapshot --output <existing file>",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				guarded := filepath.Join(root, "backup-guard.sqlite")
				writeSentinelFile(t, guarded)
				return []string{"snapshot", "--output", guarded}, "", "", guarded, nil
			},
		},
		{
			name: "restore <existing file> --force",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				id := createCardDelegated(t, ws, "restore guard")
				input := filepath.Join(root, "snap.sqlite")
				writeSentinelFile(t, input)
				return []string{"restore", input, "--force"}, input, "", "", func(t *testing.T) {
					if got := delegatedCardCount(t, ws); got != 1 {
						t.Fatalf("workspace has %d cards after the denied restore, want 1", got)
					}
					if shown := showCardDelegated(t, ws, id); shown.Title != "restore guard" {
						t.Fatalf("workspace data was disturbed by the denied restore")
					}
				}
			},
		},
		{
			name: "attachment save <uuid> <new path>",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				id := createCardDelegated(t, ws, "with attachment")
				uuid := addAttachmentViaStdin(t, ws, id, []byte("attachment bytes"))
				output := filepath.Join(root, "out.bin")
				return []string{"attachment", "save", uuid, output}, "", output, "", nil
			},
		},
		{
			name: "attachment save <uuid> <existing file>",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				id := createCardDelegated(t, ws, "with attachment")
				uuid := addAttachmentViaStdin(t, ws, id, []byte("attachment bytes"))
				guarded := filepath.Join(root, "guard.bin")
				writeSentinelFile(t, guarded)
				return []string{"attachment", "save", uuid, guarded}, "", "", guarded, nil
			},
		},
		{
			name: "create --description-file",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				input := filepath.Join(root, "input.txt")
				writeSentinelFile(t, input)
				return []string{"create", "t", "--type", "task", "--description-file", input}, input, "", "", func(t *testing.T) {
					if got := delegatedCardCount(t, ws); got != 0 {
						t.Fatalf("workspace has %d cards after the denied create, want 0", got)
					}
				}
			},
		},
		{
			name: "create --reproduce-file",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				input := filepath.Join(root, "input.txt")
				writeSentinelFile(t, input)
				return []string{"create", "t", "--type", "bug", "--acceptance", "a", "--reproduce-file", input}, input, "", "", nil
			},
		},
		{
			name: "create --design-file",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				input := filepath.Join(root, "input.txt")
				writeSentinelFile(t, input)
				return []string{"create", "t", "--type", "decision", "--description", "d", "--acceptance", "a", "--design-file", input}, input, "", "", nil
			},
		},
		{
			name: "create --acceptance-file",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				input := filepath.Join(root, "input.txt")
				writeSentinelFile(t, input)
				return []string{"create", "t", "--type", "feature", "--acceptance-file", input}, input, "", "", nil
			},
		},
		{
			name: "rune set --body-file",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				input := filepath.Join(root, "input.txt")
				writeSentinelFile(t, input)
				return []string{"rune", "set", "doc/x", "--kind", "doc", "--title", "T", "--body-file", input}, input, "", "", func(t *testing.T) {
					r := runDelegated(t, ws, "", "rune", "get", "doc/x")
					if r.code != cli.ExitNotFound {
						t.Fatalf("rune get after the denied rune set: exit = %d, want %d (stdout=%q stderr=%q)", r.code, cli.ExitNotFound, r.stdout, r.stderr)
					}
				}
			},
		},
		{
			name: "attachment add <card> <existing file>",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				id := createCardDelegated(t, ws, "host card")
				input := filepath.Join(root, "host.png")
				writeSentinelFile(t, input)
				return []string{"attachment", "add", id, input}, input, "", "", func(t *testing.T) {
					if shown := showCardDelegated(t, ws, id); len(shown.Attachments) != 0 {
						t.Fatalf("card gained attachments from the denied add: %v", shown.Attachments)
					}
				}
			},
		},
		{
			name: "attachment add <card> <missing path>",
			setup: func(t *testing.T, root string) ([]string, string, string, string, func(t *testing.T)) {
				ws := filepath.Join(root, "ws")
				initWorkspace(t, ws, "sec")
				id := createCardDelegated(t, ws, "host card")
				output := filepath.Join(root, "missing.png")
				return []string{"attachment", "add", id, output}, "", output, "", nil
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			args, input, output, guarded, verify := tc.setup(t, root)

			r := runDelegated(t, filepath.Join(root, "ws"), "", args...)
			mustDenyUsage(t, r, tc.name)

			if input != "" {
				requireUnchanged(t, input)
			}
			if output != "" {
				requireAbsent(t, output)
			}
			if guarded != "" {
				requireUnchanged(t, guarded)
			}
			if verify != nil {
				verify(t)
			}
		})
	}
}

// TestDelegatedModeZeroInputsFailLoudly (AC3): at least one input file is
// made unreadable (mode 0) so an attempted read surfaces as a loud
// permission error with a different exit code and diagnostic, rather than
// passing silently. The denial message and the usage code prove no read was
// attempted; the sentinel content checks are impossible (the file is
// unreadable by design) so side-effect absence is asserted through the
// workspace instead.
func TestDelegatedModeZeroInputsFailLoudly(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, ws, input string)
	}{
		{
			name: "create --description-file",
			run: func(t *testing.T, ws, input string) {
				r := runDelegated(t, ws, "", "create", "t", "--type", "task", "--description-file", input)
				mustDenyUsage(t, r, "create --description-file (mode 0)")
				if got := delegatedCardCount(t, ws); got != 0 {
					t.Fatalf("workspace has %d cards after the denied create, want 0", got)
				}
			},
		},
		{
			name: "attachment add <card> <path>",
			run: func(t *testing.T, ws, input string) {
				id := createCardDelegated(t, ws, "host card")
				r := runDelegated(t, ws, "", "attachment", "add", id, input)
				mustDenyUsage(t, r, "attachment add (mode 0)")
				if shown := showCardDelegated(t, ws, id); len(shown.Attachments) != 0 {
					t.Fatalf("card gained attachments from the denied add: %v", shown.Attachments)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			initWorkspace(t, ws, "sec")

			input := filepath.Join(ws, "unreadable.txt")
			writeSentinelFile(t, input)
			if err := os.Chmod(input, 0o000); err != nil {
				t.Fatal(err)
			}

			tc.run(t, ws, input)
		})
	}
}
