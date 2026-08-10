package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pngBytes returns a minimal byte slice that begins with the PNG magic
// signature, enough for http.DetectContentType to sniff it as image/png
// without needing a structurally valid PNG.
func pngBytes(payload string) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), []byte(payload)...)
}

// withStdin temporarily replaces os.Stdin with data for the duration of the
// test, restoring the original on cleanup.
func withStdin(t *testing.T, data []byte) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	w.Close()
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = orig })
}

func TestAttachmentAddFromFileDerivesFilenameAndSniffsMime(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")

	f, err := os.CreateTemp(t.TempDir(), "shot-*.png")
	if err != nil {
		t.Fatal(err)
	}
	data := pngBytes("hello")
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
	f.Close()

	stdout, stderr := runCLI(t, dir, ExitSuccess, "attachment", "add", id, f.Name())
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	uuid := strings.TrimSpace(stdout)
	if uuid == "" {
		t.Fatalf("stdout = %q, want a uuid", stdout)
	}

	stdout, _ = runCLI(t, dir, ExitSuccess, "--json", "attachment", "show", uuid)
	var got AttachmentResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("json.Unmarshal(%q): %v", stdout, err)
	}
	if got.Filename != filepath.Base(f.Name()) {
		t.Fatalf("filename = %q, want %q", got.Filename, filepath.Base(f.Name()))
	}
	if got.MimeType != "image/png" {
		t.Fatalf("mime_type = %q, want image/png", got.MimeType)
	}
	if got.CardID != id {
		t.Fatalf("card_id = %q, want %q", got.CardID, id)
	}
	if got.Size != int64(len(data)) {
		t.Fatalf("size = %d, want %d", got.Size, len(data))
	}
}

func TestAttachmentAddFromStdinRoundTripsBinaryData(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")

	// A payload containing NUL bytes and CRLF sequences: the classic
	// corruption cases for anything that treats stdin as text.
	data := []byte("line one\r\nline two\x00binary\x00chunk\r\n\x00\x01\x02\xff")
	withStdin(t, data)

	stdout, stderr := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "blob.bin")
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	uuid := strings.TrimSpace(stdout)

	out := t.TempDir() + "/out.bin"
	_, stderr = runCLI(t, dir, ExitSuccess, "attachment", "save", uuid, out)
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}

	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("saved bytes = %q, want %q", got, data)
	}
}

func TestAttachmentAddStdinWithoutFilenameIsUsageError(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")
	withStdin(t, []byte("data"))

	_, stderr := runCLI(t, dir, ExitUsage, "attachment", "add", id, "-")
	if !strings.Contains(stderr, "--filename") {
		t.Fatalf("stderr = %q, want mention of --filename", stderr)
	}
}

func TestAttachmentAddMimeOverride(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")
	withStdin(t, []byte("<svg/>"))

	stdout, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "icon.svg", "--mime", "image/svg+xml")
	uuid := strings.TrimSpace(stdout)

	stdout, _ = runCLI(t, dir, ExitSuccess, "--json", "attachment", "show", uuid)
	var got AttachmentResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	if got.MimeType != "image/svg+xml" {
		t.Fatalf("mime_type = %q, want image/svg+xml", got.MimeType)
	}
}

func TestAttachmentAddUnknownCardFails(t *testing.T) {
	dir := initTestWorkspace(t)

	f, err := os.CreateTemp(t.TempDir(), "shot-*.png")
	if err != nil {
		t.Fatal(err)
	}
	f.Write(pngBytes("x"))
	f.Close()

	stdout, stderr := runCLI(t, dir, ExitNotFound, "attachment", "add", "acme-does-not-exist", f.Name())
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "not found") {
		t.Fatalf("stderr = %q, want a not-found message", stderr)
	}
}

func TestAttachmentAddOverSizeCapFails(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")

	runCLI(t, dir, ExitSuccess, "config", "set", "attachment.max_bytes", "8")
	withStdin(t, []byte("this payload is definitely over eight bytes"))

	_, stderr := runCLI(t, dir, ExitUsage, "attachment", "add", id, "-", "--filename", "big.bin")
	if !strings.Contains(stderr, "8") {
		t.Fatalf("stderr = %q, want it to name the 8-byte limit", stderr)
	}
}

func TestAttachmentSaveRoundTripsFileBytes(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")

	f, err := os.CreateTemp(t.TempDir(), "shot-*.png")
	if err != nil {
		t.Fatal(err)
	}
	data := pngBytes("some image bytes here")
	f.Write(data)
	f.Close()

	stdout, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, f.Name())
	uuid := strings.TrimSpace(stdout)

	out := filepath.Join(t.TempDir(), "out.png")
	runCLI(t, dir, ExitSuccess, "attachment", "save", uuid, out)

	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("saved bytes differ from original")
	}
}

func TestAttachmentSaveUnknownUUIDFailsAndCreatesNothing(t *testing.T) {
	dir := initTestWorkspace(t)
	out := filepath.Join(t.TempDir(), "out.png")

	_, stderr := runCLI(t, dir, ExitNotFound, "attachment", "save", "00000000-0000-7000-8000-000000000000", out)
	if !strings.Contains(stderr, "not found") {
		t.Fatalf("stderr = %q, want a not-found message", stderr)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("destination file exists, want it absent")
	}
}

func TestAttachmentSaveToDirectoryIsUsageError(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")
	withStdin(t, pngBytes("x"))
	stdout, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "shot.png")
	uuid := strings.TrimSpace(stdout)

	targetDir := t.TempDir()
	_, stderr := runCLI(t, dir, ExitUsage, "attachment", "save", uuid, targetDir)
	if stderr == "" {
		t.Fatalf("stderr = %q, want a usage error", stderr)
	}
}

func TestAttachmentShowMetadataAndJSON(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")
	withStdin(t, pngBytes("x"))
	stdout, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "shot.png")
	uuid := strings.TrimSpace(stdout)

	stdout, stderr := runCLI(t, dir, ExitSuccess, "attachment", "show", uuid)
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{uuid, id, "shot.png", "image/png"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}

	stdout, _ = runCLI(t, dir, ExitSuccess, "--json", "attachment", "show", uuid)
	var got AttachmentResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("json.Unmarshal(%q): %v", stdout, err)
	}
	if got.UUID != uuid || got.CardID != id || got.Filename != "shot.png" {
		t.Fatalf("got = %+v", got)
	}
}

func TestAttachmentShowDataRoundTripsAndWritesOnlyRawBytes(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")

	data := pngBytes("raw image payload")
	withStdin(t, data)
	stdout, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "shot.png")
	uuid := strings.TrimSpace(stdout)

	var out, errBuf bytes.Buffer
	code := Run([]string{"--workspace", dir, "attachment", "show", uuid, "--data"}, &out, &errBuf, "dev", "unspecified")
	if code != ExitSuccess {
		t.Fatalf("exit = %d, stderr = %q", code, errBuf.String())
	}
	if !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("stdout bytes differ from original attachment data")
	}
}

func TestAttachmentShowDataAndJSONIsUsageError(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")
	withStdin(t, pngBytes("x"))
	stdout, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "shot.png")
	uuid := strings.TrimSpace(stdout)

	_, stderr := runCLI(t, dir, ExitUsage, "--json", "attachment", "show", uuid, "--data")
	if stderr == "" {
		t.Fatalf("stderr = %q, want a usage error", stderr)
	}
}

func TestAttachmentShowUnknownUUIDFails(t *testing.T) {
	dir := initTestWorkspace(t)
	_, stderr := runCLI(t, dir, ExitNotFound, "attachment", "show", "00000000-0000-7000-8000-000000000000")
	if !strings.Contains(stderr, "not found") {
		t.Fatalf("stderr = %q, want a not-found message", stderr)
	}
}

func TestAttachmentRemoveDeletesAndSubsequentShowFails(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")
	withStdin(t, pngBytes("x"))
	stdout, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "shot.png")
	uuid := strings.TrimSpace(stdout)

	runCLI(t, dir, ExitSuccess, "attachment", "remove", uuid)
	_, stderr := runCLI(t, dir, ExitNotFound, "attachment", "show", uuid)
	if !strings.Contains(stderr, "not found") {
		t.Fatalf("stderr = %q, want a not-found message", stderr)
	}
}

func TestAttachmentRemoveUnknownUUIDFails(t *testing.T) {
	dir := initTestWorkspace(t)
	_, stderr := runCLI(t, dir, ExitNotFound, "attachment", "remove", "00000000-0000-7000-8000-000000000000")
	if !strings.Contains(stderr, "not found") {
		t.Fatalf("stderr = %q, want a not-found message", stderr)
	}
}

func TestShowIncludesAttachmentsOldestFirstAndOmitsWhenNone(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "card with attachments")

	stdout, _ := runCLI(t, dir, ExitSuccess, "show", id)
	if strings.Contains(stdout, "attachments:") {
		t.Fatalf("stdout = %q, want no attachments section before any are added", stdout)
	}
	stdout, _ = runCLI(t, dir, ExitSuccess, "--json", "show", id)
	var show ShowResult
	if err := json.Unmarshal([]byte(stdout), &show); err != nil {
		t.Fatal(err)
	}
	if len(show.Attachments) != 0 {
		t.Fatalf("Attachments = %+v, want none", show.Attachments)
	}
	if strings.Contains(stdout, `"attachments"`) {
		t.Fatalf("json = %q, want the attachments field absent when there are none", stdout)
	}

	withStdin(t, pngBytes("first"))
	out1, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "first.png")
	uuid1 := strings.TrimSpace(out1)

	withStdin(t, pngBytes("second"))
	out2, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "second.png")
	uuid2 := strings.TrimSpace(out2)

	stdout, _ = runCLI(t, dir, ExitSuccess, "show", id)
	if !strings.Contains(stdout, "attachments:") {
		t.Fatalf("stdout = %q, want an attachments section", stdout)
	}
	for _, want := range []string{"first.png", uuid1, "second.png", uuid2} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	firstIdx := strings.Index(stdout, "first.png")
	secondIdx := strings.Index(stdout, "second.png")
	if firstIdx == -1 || secondIdx == -1 || firstIdx > secondIdx {
		t.Fatalf("stdout = %q, want first.png to appear before second.png (oldest first)", stdout)
	}

	stdout, _ = runCLI(t, dir, ExitSuccess, "--json", "show", id)
	if err := json.Unmarshal([]byte(stdout), &show); err != nil {
		t.Fatal(err)
	}
	if len(show.Attachments) != 2 {
		t.Fatalf("Attachments = %+v, want 2", show.Attachments)
	}
	if show.Attachments[0].UUID != uuid1 || show.Attachments[1].UUID != uuid2 {
		t.Fatalf("Attachments = %+v, want oldest first", show.Attachments)
	}
}

func TestAttachmentHelpListsExactlyFourSubcommands(t *testing.T) {
	dir := initTestWorkspace(t)
	stdout, _ := runCLI(t, dir, ExitSuccess, "attachment", "-h")
	for _, want := range []string{"add", "save", "show", "remove"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to mention %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "list") {
		t.Fatalf("stdout = %q, want no list subcommand", stdout)
	}
}

func TestAttachmentRemovedOnCardDelete(t *testing.T) {
	dir := initTestWorkspace(t)
	id := createCard(t, dir, "--type", "chore", "attach target")
	withStdin(t, pngBytes("x"))
	stdout, _ := runCLI(t, dir, ExitSuccess, "attachment", "add", id, "-", "--filename", "shot.png")
	uuid := strings.TrimSpace(stdout)

	runCLI(t, dir, ExitSuccess, "delete", id, "--force")

	_, stderr := runCLI(t, dir, ExitNotFound, "attachment", "show", uuid)
	if !strings.Contains(stderr, "not found") {
		t.Fatalf("stderr = %q, want a not-found message", stderr)
	}
}
