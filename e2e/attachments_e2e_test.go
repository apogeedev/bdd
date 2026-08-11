// Package e2e_test: subprocess-level verification of the `bdd attachment`
// command group and its integration with `bdd show`, `bdd snapshot`, and
// `bdd restore`. Every round-trip here compares raw bytes, never strings or
// a hash printed by the CLI, so an encoding-normalization bug that a string
// comparison would miss cannot slip through.
package e2e_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// --- Shared helpers. ---
//
// createCard(t, db, extraArgs...) is defined in hooks_e2e_test.go and reused
// here.

// addAttachmentFromFile writes data to a temp file and runs
// `bdd attachment add <cardID> <path> [extraArgs...]`, returning the raw
// result so callers can inspect stdout/stderr/code directly.
func addAttachmentFromFile(t *testing.T, db, cardID string, data []byte, extraArgs ...string) result {
	t.Helper()
	f := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(f, data, 0o644); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"attachment", "add", cardID, f}, extraArgs...)
	return run(t, db, args...)
}

// addAttachmentFromStdin runs
// `bdd attachment add <cardID> - --filename <filename> [extraArgs...]` with
// data piped over stdin.
func addAttachmentFromStdin(t *testing.T, db, cardID string, data []byte, filename string, extraArgs ...string) result {
	t.Helper()
	args := append([]string{"attachment", "add", cardID, "-", "--filename", filename}, extraArgs...)
	return runStdin(t, db, string(data), args...)
}

// saveAttachmentToFile runs `bdd attachment save <uuid> <path>` to a fresh
// temp file and returns the file's bytes.
func saveAttachmentToFile(t *testing.T, db, uuid string) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out.bin")
	r := run(t, db, "attachment", "save", uuid, out)
	if r.code != 0 {
		t.Fatalf("attachment save %s: %s", uuid, r.stderr)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// adversarialPayload contains a NUL byte, a CRLF pair, a byte above 0x7F,
// and an ANSI escape sequence, surrounded by plain text -- the exact byte
// classes that terminal sanitization or text-mode encoding would corrupt.
func adversarialPayload() []byte {
	var b []byte
	b = append(b, "before-"...)
	b = append(b, 0x00)
	b = append(b, 0x0D, 0x0A)
	b = append(b, 0xFF, 0x80, 0xC0)
	b = append(b, []byte("\x1b[31mred\x1b[0m")...)
	b = append(b, "-after"...)
	return b
}

// largePayload returns n deterministic pseudo-random bytes, large enough
// that any accidental buffering or truncation at a smaller boundary would
// show up as a byte-count or content mismatch.
func largePayload(t *testing.T, n int) []byte {
	t.Helper()
	buf := make([]byte, n)
	rng := rand.New(rand.NewSource(1))
	if _, err := rng.Read(buf); err != nil {
		t.Fatal(err)
	}
	return buf
}

// showDataToFile runs `bdd attachment show <uuid> --data` with stdout
// redirected to a real file on disk -- the same boundary a shell "> out.bin"
// redirection exercises -- rather than an in-memory buffer, and returns the
// file's bytes. This is distinct from run()'s captured-buffer stdout: a
// buffer never proves the CLI's stdout stream itself is binary-safe when
// handed to the OS as a file descriptor.
func showDataToFile(t *testing.T, db, uuid string) []byte {
	t.Helper()
	full := []string{"--workspace", dbWorkspace(db), "attachment", "show", uuid, "--data"}
	out := filepath.Join(t.TempDir(), "show-data-out.bin")
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bddBinary, full...)
	cmd.Stdout = f
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatalf("attachment show %s --data (file-redirected): %v, stderr=%s", uuid, err, stderr.String())
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// pngPayload returns the 8-byte PNG signature followed by filler bytes --
// enough for http.DetectContentType to sniff image/png without needing a
// fully valid PNG file.
func pngPayload() []byte {
	sig := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}
	return append(sig, make([]byte, 32)...)
}

// assertRoundTrips verifies data survives both the file round-trip (add
// from a file, save to a file) and the stdin round-trip (add via "-", show
// --data to stdout), byte for byte.
func assertRoundTrips(t *testing.T, db, card string, data []byte) {
	t.Helper()

	add := addAttachmentFromFile(t, db, card, data)
	if add.code != 0 {
		t.Fatalf("file add failed: code=%d stderr=%s", add.code, add.stderr)
	}
	uuid := strings.TrimSpace(add.stdout)
	got := saveAttachmentToFile(t, db, uuid)
	if !bytes.Equal(got, data) {
		t.Fatalf("file round-trip mismatch: got %d bytes, want %d bytes", len(got), len(data))
	}

	addStdin := addAttachmentFromStdin(t, db, card, data, "stdin-payload.bin")
	if addStdin.code != 0 {
		t.Fatalf("stdin add failed: code=%d stderr=%s", addStdin.code, addStdin.stderr)
	}
	uuid2 := strings.TrimSpace(addStdin.stdout)
	got2 := showDataToFile(t, db, uuid2)
	if !bytes.Equal(got2, data) {
		t.Fatalf("stdin round-trip mismatch: got %d bytes, want %d bytes", len(got2), len(data))
	}
}

// --- Round-trip (criteria 1-4). ---

func TestAttachmentRoundTripFile(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)
	assertRoundTrips(t, db, card, []byte("hello world, plain-text round trip"))
}

func TestAttachmentRoundTripAdversarialBytes(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)
	assertRoundTrips(t, db, card, adversarialPayload())
}

func TestAttachmentRoundTripLargePayload(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)
	assertRoundTrips(t, db, card, largePayload(t, 3*1024*1024))
}

// --- show --data exact-bytes contract (criterion 5). ---

func TestAttachmentShowDataExactBytesNoExtras(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)
	data := []byte("exact-bytes-no-trailing-newline")

	add := addAttachmentFromFile(t, db, card, data)
	if add.code != 0 {
		t.Fatalf("add: %s", add.stderr)
	}
	uuid := strings.TrimSpace(add.stdout)

	show := run(t, db, "attachment", "show", uuid, "--data")
	if show.code != 0 {
		t.Fatalf("show --data: %s", show.stderr)
	}
	if show.stderr != "" {
		t.Fatalf("show --data stderr = %q, want empty", show.stderr)
	}
	if !bytes.Equal([]byte(show.stdout), data) {
		t.Fatalf("show --data stdout = %q, want exactly %q (no banner, no trailing newline, no escaping)", show.stdout, string(data))
	}
}

// --- Metadata (criteria 6-8). ---

func TestAttachmentShowMetadataHuman(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)
	data := []byte("metadata check")

	add := addAttachmentFromFile(t, db, card, data, "--filename", "notes.txt")
	if add.code != 0 {
		t.Fatalf("add: %s", add.stderr)
	}
	uuid := strings.TrimSpace(add.stdout)

	show := run(t, db, "attachment", "show", uuid)
	if show.code != 0 {
		t.Fatalf("show: %s", show.stderr)
	}
	if !strings.Contains(show.stdout, "uuid:       "+uuid) {
		t.Fatalf("show output missing uuid line:\n%s", show.stdout)
	}
	if !strings.Contains(show.stdout, "card_id:    "+card) {
		t.Fatalf("show output missing card_id line:\n%s", show.stdout)
	}
	if !strings.Contains(show.stdout, "filename:   notes.txt") {
		t.Fatalf("show output missing filename line:\n%s", show.stdout)
	}
	if !strings.Contains(show.stdout, fmt.Sprintf("size:       %d B", len(data))) {
		t.Fatalf("show output missing size line:\n%s", show.stdout)
	}
}

func TestAttachmentPNGMimeSniffed(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)

	add := addAttachmentFromFile(t, db, card, pngPayload(), "--filename", "shot.png")
	if add.code != 0 {
		t.Fatalf("add: %s", add.stderr)
	}
	uuid := strings.TrimSpace(add.stdout)

	show := run(t, db, "attachment", "show", uuid, "--json")
	if show.code != 0 {
		t.Fatalf("show --json: %s", show.stderr)
	}
	var meta struct {
		MimeType string `json:"mime_type"`
	}
	if err := json.Unmarshal([]byte(show.stdout), &meta); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, show.stdout)
	}
	if meta.MimeType != "image/png" {
		t.Fatalf("mime_type = %q, want image/png (no --mime given, must be sniffed)", meta.MimeType)
	}
}

func TestAttachmentShowJSONParity(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)
	data := []byte("json parity check")

	add := addAttachmentFromFile(t, db, card, data, "--filename", "parity.bin", "--mime", "application/octet-stream")
	if add.code != 0 {
		t.Fatalf("add: %s", add.stderr)
	}
	uuid := strings.TrimSpace(add.stdout)

	jsonRes := run(t, db, "attachment", "show", uuid, "--json")
	if jsonRes.code != 0 {
		t.Fatalf("show --json: %s", jsonRes.stderr)
	}
	trimmed := strings.TrimSpace(jsonRes.stdout)
	if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
		t.Fatalf("show --json = %q, want a single JSON object", jsonRes.stdout)
	}
	var meta struct {
		UUID     string `json:"uuid"`
		CardID   string `json:"card_id"`
		Filename string `json:"filename"`
		MimeType string `json:"mime_type"`
		Size     int64  `json:"size"`
	}
	if err := json.Unmarshal([]byte(jsonRes.stdout), &meta); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, jsonRes.stdout)
	}
	if meta.Size != int64(len(data)) {
		t.Fatalf("json size = %d, want %d", meta.Size, len(data))
	}

	human := run(t, db, "attachment", "show", uuid)
	if human.code != 0 {
		t.Fatalf("show: %s", human.stderr)
	}
	for label, want := range map[string]string{
		"uuid:       ": meta.UUID,
		"card_id:    ": meta.CardID,
		"filename:   ": meta.Filename,
		"mime_type:  ": meta.MimeType,
	} {
		if !strings.Contains(human.stdout, label+want) {
			t.Fatalf("human show output %q missing %q%q from json metadata (label bound to value, not just present anywhere)", human.stdout, label, want)
		}
	}
}

// --- bdd show integration (criteria 9-10). ---

func TestShowListsAttachmentsOldestFirst(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)

	first := addAttachmentFromFile(t, db, card, []byte("first"), "--filename", "a-first.bin")
	if first.code != 0 {
		t.Fatalf("add first: %s", first.stderr)
	}
	uuid1 := strings.TrimSpace(first.stdout)

	second := addAttachmentFromFile(t, db, card, []byte("second"), "--filename", "b-second.bin")
	if second.code != 0 {
		t.Fatalf("add second: %s", second.stderr)
	}
	uuid2 := strings.TrimSpace(second.stdout)

	// The JSON array order reflects the DB's own ordering (not wall-clock
	// timing), so this proves ordering without depending on timestamp
	// resolution or subprocess scheduling.
	jsonShow := run(t, db, "show", card, "--json")
	if jsonShow.code != 0 {
		t.Fatalf("show --json: %s", jsonShow.stderr)
	}
	var parsed struct {
		Attachments []struct {
			UUID     string `json:"uuid"`
			Filename string `json:"filename"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(jsonShow.stdout), &parsed); err != nil {
		t.Fatalf("unmarshal show --json: %v (%s)", err, jsonShow.stdout)
	}
	if len(parsed.Attachments) != 2 {
		t.Fatalf("show --json attachments = %v, want 2 entries", parsed.Attachments)
	}
	if parsed.Attachments[0].UUID != uuid1 || parsed.Attachments[1].UUID != uuid2 {
		t.Fatalf("attachments not listed oldest first: got [%s, %s], want [%s, %s]",
			parsed.Attachments[0].UUID, parsed.Attachments[1].UUID, uuid1, uuid2)
	}

	show := run(t, db, "show", card)
	if show.code != 0 {
		t.Fatalf("show: %s", show.stderr)
	}
	if !strings.Contains(show.stdout, "attachments:") {
		t.Fatalf("show output missing attachments section:\n%s", show.stdout)
	}
	if !strings.Contains(show.stdout, "a-first.bin") || !strings.Contains(show.stdout, "b-second.bin") {
		t.Fatalf("show output missing a filename:\n%s", show.stdout)
	}
	idx1 := strings.Index(show.stdout, uuid1)
	idx2 := strings.Index(show.stdout, uuid2)
	if idx1 == -1 || idx2 == -1 {
		t.Fatalf("show output missing a uuid:\n%s", show.stdout)
	}
	if idx1 > idx2 {
		t.Fatalf("human show output not listed oldest first: uuid1 at %d, uuid2 at %d in:\n%s", idx1, idx2, show.stdout)
	}
}

func TestShowNoAttachmentsOmitsSection(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)

	show := run(t, db, "show", card)
	if show.code != 0 {
		t.Fatalf("show: %s", show.stderr)
	}
	if strings.Contains(show.stdout, "attachments:") {
		t.Fatalf("show output contains an attachments section for a card with none:\n%s", show.stdout)
	}
}

// --- Size cap (criteria 11-12). ---

func TestAttachmentSizeCapDefaultRejected(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)
	data := largePayload(t, 10*1024*1024+1)

	add := addAttachmentFromFile(t, db, card, data)
	if add.code == 0 {
		t.Fatalf("add of %d bytes succeeded, want rejection at the default 10 MB cap", len(data))
	}
	if add.code != 2 {
		t.Fatalf("oversized add: code = %d, want 2 (usage); stderr=%s", add.code, add.stderr)
	}
	if !strings.Contains(add.stderr, fmt.Sprintf("%d", len(data))) {
		t.Fatalf("stderr = %q, want the payload size named", add.stderr)
	}
	if !strings.Contains(add.stderr, "10485760") {
		t.Fatalf("stderr = %q, want the default limit (10485760) named", add.stderr)
	}
}

func TestAttachmentSizeCapConfigOverride(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)

	cfg := run(t, db, "config", "set", "attachment.max_bytes", "1024")
	if cfg.code != 0 {
		t.Fatalf("config set attachment.max_bytes: %s", cfg.stderr)
	}

	big := addAttachmentFromFile(t, db, card, largePayload(t, 2000))
	if big.code != 2 {
		t.Fatalf("2000-byte add under a 1024-byte cap: code = %d, want 2; stderr=%s", big.code, big.stderr)
	}

	small := addAttachmentFromFile(t, db, card, largePayload(t, 1000))
	if small.code != 0 {
		t.Fatalf("1000-byte add under a 1024-byte cap failed: %s", small.stderr)
	}
}

// --- Lifecycle (criteria 13-14). ---

func TestAttachmentRemoveThenLookupFails(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)

	add := addAttachmentFromFile(t, db, card, []byte("to be removed"))
	if add.code != 0 {
		t.Fatalf("add: %s", add.stderr)
	}
	uuid := strings.TrimSpace(add.stdout)

	rm := run(t, db, "attachment", "remove", uuid)
	if rm.code != 0 {
		t.Fatalf("remove: %s", rm.stderr)
	}

	show := run(t, db, "attachment", "show", uuid)
	if show.code != 3 {
		t.Fatalf("show after remove: code = %d, want 3 (not found)", show.code)
	}
}

func TestDeleteCardCascadesAttachments(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)

	a1 := addAttachmentFromFile(t, db, card, []byte("one"))
	if a1.code != 0 {
		t.Fatalf("add 1: %s", a1.stderr)
	}
	a2 := addAttachmentFromFile(t, db, card, []byte("two"))
	if a2.code != 0 {
		t.Fatalf("add 2: %s", a2.stderr)
	}
	uuid1 := strings.TrimSpace(a1.stdout)
	uuid2 := strings.TrimSpace(a2.stdout)

	del := run(t, db, "delete", card, "--force")
	if del.code != 0 {
		t.Fatalf("delete: %s", del.stderr)
	}

	for _, uuid := range []string{uuid1, uuid2} {
		show := run(t, db, "attachment", "show", uuid)
		if show.code != 3 {
			t.Fatalf("attachment %s show after card delete: code = %d, want 3 (not found)", uuid, show.code)
		}
	}
}

// --- Snapshot and restore (criteria 15-17). ---

func TestSnapshotRestoreRoundTripWithAttachments(t *testing.T) {
	db := newWorkspace(t)
	workspace := dbWorkspace(db)
	card := createCard(t, db)
	data := []byte("snapshot round-trip payload")

	add := addAttachmentFromFile(t, db, card, data, "--filename", "keepme.bin")
	if add.code != 0 {
		t.Fatalf("add: %s", add.stderr)
	}
	uuid := strings.TrimSpace(add.stdout)

	snap := run(t, db, "snapshot", "--json")
	if snap.code != 0 {
		t.Fatalf("snapshot: %s", snap.stderr)
	}
	var snapOut struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(snap.stdout), &snapOut); err != nil {
		t.Fatalf("unmarshal snapshot output: %v (%s)", err, snap.stdout)
	}

	// Genuinely destructive: remove the whole .bdd directory, not just the
	// attachments sidecar, so a restore that restores nothing cannot pass
	// by accident.
	if err := os.RemoveAll(filepath.Join(workspace, ".bdd")); err != nil {
		t.Fatal(err)
	}

	restore := run(t, db, "restore", snapOut.Path, "--force")
	if restore.code != 0 {
		t.Fatalf("restore: code=%d stderr=%s", restore.code, restore.stderr)
	}

	got := saveAttachmentToFile(t, db, uuid)
	if !bytes.Equal(got, data) {
		t.Fatalf("restored attachment bytes mismatch: got %d bytes, want %d", len(got), len(data))
	}

	show := run(t, db, "show", card)
	if show.code != 0 {
		t.Fatalf("show after restore: %s", show.stderr)
	}
	if !strings.Contains(show.stdout, uuid) || !strings.Contains(show.stdout, "keepme.bin") {
		t.Fatalf("show after restore missing the attachment:\n%s", show.stdout)
	}
}

func TestSnapshotNoAttachmentsProducesNoAttachmentsBackup(t *testing.T) {
	db := newWorkspace(t)
	createCard(t, db) // no attachments

	snap := run(t, db, "snapshot", "--json")
	if snap.code != 0 {
		t.Fatalf("snapshot: %s", snap.stderr)
	}
	var snapOut struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(snap.stdout), &snapOut); err != nil {
		t.Fatalf("unmarshal snapshot output: %v (%s)", err, snap.stdout)
	}
	if !strings.HasSuffix(snapOut.Path, "bdd_backup.sqlite") {
		t.Fatalf("snapshot path = %q, want it to end with bdd_backup.sqlite", snapOut.Path)
	}
	if _, err := os.Stat(snapOut.Path); err != nil {
		t.Fatalf("main backup missing at %s: %v", snapOut.Path, err)
	}

	attachBackup := strings.TrimSuffix(snapOut.Path, ".sqlite") + "_attachments.sqlite"
	if _, err := os.Stat(attachBackup); !os.IsNotExist(err) {
		t.Fatalf("attachments backup %s exists for an attachment-free workspace, want none", attachBackup)
	}
}

func TestRestoreWithoutAttachmentsSidecarSucceeds(t *testing.T) {
	db := newWorkspace(t)
	workspace := dbWorkspace(db)
	card := createCard(t, db) // no attachments

	snap := run(t, db, "snapshot", "--json")
	if snap.code != 0 {
		t.Fatalf("snapshot: %s", snap.stderr)
	}
	var snapOut struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(snap.stdout), &snapOut); err != nil {
		t.Fatalf("unmarshal snapshot output: %v (%s)", err, snap.stdout)
	}

	if err := os.RemoveAll(filepath.Join(workspace, ".bdd")); err != nil {
		t.Fatal(err)
	}

	restore := run(t, db, "restore", snapOut.Path, "--force")
	if restore.code != 0 {
		t.Fatalf("restore: code=%d stderr=%s", restore.code, restore.stderr)
	}

	show := run(t, db, "show", card, "--json")
	if show.code != 0 {
		t.Fatalf("show after restore: %s", show.stderr)
	}
}

// --- Lazy creation (criterion 18). ---

func TestShowDoesNotCreateAttachmentsSidecar(t *testing.T) {
	db := newWorkspace(t)
	workspace := dbWorkspace(db)
	card := createCard(t, db)

	show := run(t, db, "show", card)
	if show.code != 0 {
		t.Fatalf("show: %s", show.stderr)
	}

	sidecar := filepath.Join(workspace, ".bdd", "attachments.sqlite")
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Fatalf("attachments.sqlite exists after a read-only show on an attachment-free workspace, want lazy creation")
	}
}

// --- Usage-error exit codes (criterion 20). ---

func TestAttachmentUsageErrorsExitTwo(t *testing.T) {
	db := newWorkspace(t)
	card := createCard(t, db)

	stdinNoFilename := runStdin(t, db, "data", "attachment", "add", card, "-")
	if stdinNoFilename.code != 2 {
		t.Fatalf("add - without --filename: code = %d, want 2", stdinNoFilename.code)
	}

	add := addAttachmentFromFile(t, db, card, []byte("data"))
	if add.code != 0 {
		t.Fatalf("add: %s", add.stderr)
	}
	uuid := strings.TrimSpace(add.stdout)

	both := run(t, db, "attachment", "show", uuid, "--data", "--json")
	if both.code != 2 {
		t.Fatalf("show --data --json: code = %d, want 2", both.code)
	}
}

// --- Surface (criterion 21). ---

func TestAttachmentHelpSurface(t *testing.T) {
	dbDir := t.TempDir()
	db := filepath.Join(dbDir, "should-never-be-opened.sqlite")

	r := run(t, db, "attachment", "-h")
	if r.code != 0 {
		t.Fatalf("attachment -h: code = %d, stderr=%s", r.code, r.stderr)
	}

	got := parseAvailableCommands(t, r.stdout)
	want := []string{"add", "remove", "save", "show"}
	if !slices.Equal(got, want) {
		t.Fatalf("attachment -h Available Commands = %v, want exactly %v:\n%s", got, want, r.stdout)
	}
}

// parseAvailableCommands extracts the exact set of subcommand names listed
// under cobra's "Available Commands:" heading, in the order printed. Unlike
// a substring check, this fails the moment any unlisted subcommand is added,
// which is what acceptance criterion 21's "exactly add, save, show and
// remove" requires.
func parseAvailableCommands(t *testing.T, help string) []string {
	t.Helper()
	lines := strings.Split(help, "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "Available Commands:" {
			start = i + 1
			break
		}
	}
	if start == -1 {
		t.Fatalf("help output missing \"Available Commands:\" heading:\n%s", help)
	}
	var names []string
	for _, line := range lines[start:] {
		if strings.TrimSpace(line) == "" {
			break
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			break
		}
		names = append(names, fields[0])
	}
	return names
}
