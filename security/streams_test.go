package security_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/apogeedev/bdd/cli"
)

// TestDelegatedAttachmentStreamsRoundTrip (AC4): `attachment add <card> -`
// reads only the runner_s stdin and succeeds, and `attachment show <uuid>
// --data` writes the exact original bytes to the runner_s stdout — binary
// bytes including NULs, so any transport through os.Stdin, a file, or a
// text-mangled writer would fail the round-trip.
func TestDelegatedAttachmentStreamsRoundTrip(t *testing.T) {
	ws := t.TempDir()
	initWorkspace(t, ws, "sec")
	id := createCardDelegated(t, ws, "stream round trip")

	payload := []byte("PNG-ish bytes \x00\x01\x02\xff\xfe binary end")
	r := runDelegated(t, ws, string(payload), "attachment", "add", id, "-",
		"--filename", "x.png", "--mime", "image/png", "--json")
	mustExit(t, r, cli.ExitSuccess, "attachment add -")
	var added struct {
		UUID string `json:"uuid"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &added); err != nil || added.UUID == "" {
		t.Fatalf("attachment add output = %q, want a uuid", r.stdout)
	}

	var dataOut, errOut bytes.Buffer
	code := cli.Runner{
		Profile:   cli.ProfileDelegated,
		Workspace: ws,
		Actor:     actor,
		Stdin:     strings.NewReader(""),
		Stdout:    &dataOut,
		Stderr:    &errOut,
	}.Run(context.Background(), []string{"attachment", "show", added.UUID, "--data"})
	if code != cli.ExitSuccess {
		t.Fatalf("attachment show --data exit = %d, stderr = %q", code, errOut.String())
	}
	if !bytes.Equal(dataOut.Bytes(), payload) {
		t.Fatalf("attachment bytes = %q, want the exact stdin payload %q", dataOut.Bytes(), payload)
	}
}

// TestDelegatedStdinVariants (AC4): every inline/stream transport the deny
// table points to works in delegated mode — create --stdin, note --stdin,
// memory create/update --stdin, and rune set --body — reading the runner_s
// stdin (never a host file) and mutating the workspace's bdd data.
func TestDelegatedStdinVariants(t *testing.T) {
	ws := t.TempDir()
	initWorkspace(t, ws, "sec")

	// create --stdin: a bug card with all but one required field inline
	// reads the last one (reproduction) from the runner's stdin.
	r := runDelegated(t, ws, "repro read from runner stdin\n",
		"create", "Stdin create", "--type", "bug", "--acceptance", "it works", "--stdin", "--json")
	mustExit(t, r, cli.ExitSuccess, "create --stdin")
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &created); err != nil || created.ID == "" {
		t.Fatalf("create output = %q, want an id", r.stdout)
	}
	if shown := showCardDelegated(t, ws, created.ID); strings.TrimRight(shown.Reproduction, "\n") != "repro read from runner stdin" {
		t.Fatalf("reproduction = %q, want the runner stdin body", shown.Reproduction)
	}

	// note --stdin.
	r = runDelegated(t, ws, "note read from runner stdin\n", "note", created.ID, "--stdin")
	mustExit(t, r, cli.ExitSuccess, "note --stdin")
	shown := showCardDelegated(t, ws, created.ID)
	if len(shown.Notes) != 1 || strings.TrimRight(shown.Notes[0].Body, "\n") != "note read from runner stdin" {
		t.Fatalf("notes = %+v, want the runner stdin body", shown.Notes)
	}

	// memory create --stdin / memory update --stdin.
	r = runDelegated(t, ws, "memory body v1\n", "memory", "create", "--key", "stream-key", "--stdin")
	mustExit(t, r, cli.ExitSuccess, "memory create --stdin")
	r = runDelegated(t, ws, "memory body v2\n", "memory", "update", "stream-key", "--stdin")
	mustExit(t, r, cli.ExitSuccess, "memory update --stdin")
	r = runDelegated(t, ws, "", "memory", "get", "stream-key")
	mustExit(t, r, cli.ExitSuccess, "memory get")
	if !strings.Contains(r.stdout, "memory body v2") || strings.Contains(r.stdout, "memory body v1") {
		t.Fatalf("memory get = %q, want the updated stdin body only", r.stdout)
	}

	// rune set --body (the inline transport --body-file is denied for).
	r = runDelegated(t, ws, "", "rune", "set", "doc/stream", "--kind", "doc",
		"--title", "Stream rune", "--body", "rune body via --body")
	mustExit(t, r, cli.ExitSuccess, "rune set --body")
	r = runDelegated(t, ws, "", "rune", "get", "doc/stream")
	mustExit(t, r, cli.ExitSuccess, "rune get")
	if !strings.Contains(r.stdout, "rune body via --body") {
		t.Fatalf("rune get = %q, want the inline body", r.stdout)
	}
}
