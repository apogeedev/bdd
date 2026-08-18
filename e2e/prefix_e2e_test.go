// Package e2e_test: subprocess-level verification of `bdd config set
// workspace.prefix`, which changes the card-ID prefix used for cards
// created from now on while leaving every existing card ID untouched. This
// produces a mixed-prefix workspace -- a genuinely new state for bdd, since
// until this feature every card in a workspace shared one prefix. These
// tests drive the compiled binary specifically to catch any place that
// quietly assumed a single prefix: output formatting, JSON shapes, search,
// and the on-disk snapshot/restore and attachments artifacts.
package e2e_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// mixedPrefixWorkspace creates a fresh workspace with prefix "old-project",
// creates one card (OLD) under it, changes workspace.prefix to
// "new-project", then creates a second card (NEW). It returns the db path
// and both card IDs.
func mixedPrefixWorkspace(t *testing.T) (db, oldID, newID string) {
	t.Helper()
	dir := t.TempDir()
	r := run(t, "", "init", "--prefix", "old-project", dir)
	if r.code != 0 {
		t.Fatalf("init: code=%d stderr=%s", r.code, r.stderr)
	}
	db = filepath.Join(dir, ".bdd", "bdd.sqlite")

	oldID = strings.TrimSpace(run(t, db, "create", "Old card", "--type", "chore", "--silent").stdout)
	if oldID == "" {
		t.Fatal("failed to create OLD card")
	}

	cfg := run(t, db, "config", "set", "workspace.prefix", "new-project")
	if cfg.code != 0 {
		t.Fatalf("config set workspace.prefix: code=%d stderr=%s", cfg.code, cfg.stderr)
	}

	newID = strings.TrimSpace(run(t, db, "create", "New card", "--type", "chore", "--silent").stdout)
	if newID == "" {
		t.Fatal("failed to create NEW card")
	}
	return db, oldID, newID
}

// --- Core mixed-prefix scenario. ---

func TestMixedPrefixIDsAndCoreCommands(t *testing.T) {
	db, oldID, newID := mixedPrefixWorkspace(t)

	if !strings.HasPrefix(oldID, "old-project-") {
		t.Fatalf("OLD id = %q, want old-project-<suffix> (unchanged by the later prefix change)", oldID)
	}
	if !strings.HasPrefix(newID, "new-project-") {
		t.Fatalf("NEW id = %q, want new-project-<suffix>", newID)
	}

	// show
	show := run(t, db, "show", oldID, "--json")
	if show.code != 0 {
		t.Fatalf("show OLD: code=%d stderr=%s", show.code, show.stderr)
	}
	var shown struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(show.stdout), &shown); err != nil {
		t.Fatalf("unmarshal show: %v (%s)", err, show.stdout)
	}
	if shown.ID != oldID {
		t.Fatalf("show OLD id = %q, want %q", shown.ID, oldID)
	}

	// update
	upd := run(t, db, "update", oldID, "--priority", "1", "--json")
	if upd.code != 0 {
		t.Fatalf("update OLD: code=%d stderr=%s", upd.code, upd.stderr)
	}
	var updated struct {
		Priority int `json:"priority"`
	}
	if err := json.Unmarshal([]byte(upd.stdout), &updated); err != nil {
		t.Fatalf("unmarshal update: %v (%s)", err, upd.stdout)
	}
	if updated.Priority != 1 {
		t.Fatalf("update OLD priority = %d, want 1", updated.Priority)
	}

	// note
	note := run(t, db, "note", oldID, "a note on the old-prefix card")
	if note.code != 0 {
		t.Fatalf("note OLD: code=%d stderr=%s", note.code, note.stderr)
	}

	// label add
	label := run(t, db, "label", "add", oldID, "mixed-prefix")
	if label.code != 0 {
		t.Fatalf("label add OLD: code=%d stderr=%s", label.code, label.stderr)
	}

	// history
	hist := run(t, db, "history", oldID, "--json")
	if hist.code != 0 {
		t.Fatalf("history OLD: code=%d stderr=%s", hist.code, hist.stderr)
	}
	var events []json.RawMessage
	if err := json.Unmarshal([]byte(hist.stdout), &events); err != nil {
		t.Fatalf("unmarshal history: %v (%s)", err, hist.stdout)
	}
	if len(events) == 0 {
		t.Fatalf("history OLD returned no events, want at least a creation event")
	}
	if !strings.Contains(hist.stdout, `"action":"note"`) {
		t.Fatalf("history OLD missing the note event we just added:\n%s", hist.stdout)
	}
}

// --- Dependency edges across prefixes, in both directions. ---

func TestMixedPrefixDependencyEdgesBothDirections(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "", "init", "--prefix", "old-project", dir)
	if r.code != 0 {
		t.Fatalf("init: code=%d stderr=%s", r.code, r.stderr)
	}
	db := filepath.Join(dir, ".bdd", "bdd.sqlite")

	oldID := strings.TrimSpace(run(t, db, "create", "Old card", "--type", "chore", "--silent").stdout)
	if oldID == "" {
		t.Fatal("failed to create OLD card")
	}
	// Second old-project card, created before the prefix change so the
	// new->old direction below genuinely connects a new-project card to an
	// old-project one, not two new-project cards.
	oldID2 := strings.TrimSpace(run(t, db, "create", "Old card 2", "--type", "chore", "--silent").stdout)
	if oldID2 == "" {
		t.Fatal("failed to create OLD2 card")
	}

	cfg := run(t, db, "config", "set", "workspace.prefix", "new-project")
	if cfg.code != 0 {
		t.Fatalf("config set workspace.prefix: code=%d stderr=%s", cfg.code, cfg.stderr)
	}

	newID := strings.TrimSpace(run(t, db, "create", "New card", "--type", "chore", "--silent").stdout)
	if newID == "" {
		t.Fatal("failed to create NEW card")
	}
	newID2 := strings.TrimSpace(run(t, db, "create", "New card 2", "--type", "chore", "--silent").stdout)
	if newID2 == "" {
		t.Fatal("failed to create NEW2 card")
	}

	if !strings.HasPrefix(oldID2, "old-project-") {
		t.Fatalf("OLD2 id = %q, want old-project-<suffix>", oldID2)
	}
	if !strings.HasPrefix(newID2, "new-project-") {
		t.Fatalf("NEW2 id = %q, want new-project-<suffix>", newID2)
	}

	// old-project card is parent of new-project card.
	e1 := run(t, db, "update", newID, "--add-parent", oldID)
	if e1.code != 0 {
		t.Fatalf("add-parent old->new: code=%d stderr=%s", e1.code, e1.stderr)
	}
	// new-project card is parent of a different old-project card.
	e2 := run(t, db, "update", oldID2, "--add-parent", newID2)
	if e2.code != 0 {
		t.Fatalf("add-parent new->old: code=%d stderr=%s", e2.code, e2.stderr)
	}

	assertRefIDs(t, run(t, db, "parents", newID, "--json"), []string{oldID})
	assertRefIDs(t, run(t, db, "children", oldID, "--json"), []string{newID})
	assertRefIDs(t, run(t, db, "parents", oldID2, "--json"), []string{newID2})
	assertRefIDs(t, run(t, db, "children", newID2, "--json"), []string{oldID2})

	ready := run(t, db, "ready", "--json")
	if ready.code != 0 {
		t.Fatalf("ready: code=%d stderr=%s", ready.code, ready.stderr)
	}
	var summaries []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(ready.stdout), &summaries); err != nil {
		t.Fatalf("unmarshal ready: %v (%s)", err, ready.stdout)
	}
	readyIDs := map[string]bool{}
	for _, s := range summaries {
		readyIDs[s.ID] = true
	}
	if !readyIDs[oldID] {
		t.Fatalf("ready missing unblocked OLD card %s: %v", oldID, readyIDs)
	}
	if !readyIDs[newID2] {
		t.Fatalf("ready missing unblocked NEW2 card %s: %v", newID2, readyIDs)
	}
	if readyIDs[newID] {
		t.Fatalf("ready includes NEW card %s, which is blocked by an open parent", newID)
	}
	if readyIDs[oldID2] {
		t.Fatalf("ready includes OLD2 card %s, which is blocked by an open parent", oldID2)
	}
}

func assertRefIDs(t *testing.T, r result, want []string) {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("command failed: code=%d stderr=%s", r.code, r.stderr)
	}
	var refs []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &refs); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, r.stdout)
	}
	var got []string
	for _, ref := range refs {
		got = append(got, ref.ID)
	}
	if len(got) != len(want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("ids = %v, want %v", got, want)
		}
	}
}

// --- list/search return both cards regardless of prefix. ---

func TestMixedPrefixListAndSearchReturnBothCards(t *testing.T) {
	db, oldID, newID := mixedPrefixWorkspace(t)

	list := run(t, db, "list", "--all", "--json")
	if list.code != 0 {
		t.Fatalf("list: code=%d stderr=%s", list.code, list.stderr)
	}
	var cards []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(list.stdout), &cards); err != nil {
		t.Fatalf("unmarshal list: %v (%s)", err, list.stdout)
	}
	ids := map[string]bool{}
	for _, c := range cards {
		ids[c.ID] = true
	}
	if !ids[oldID] || !ids[newID] {
		t.Fatalf("list --all missing a card: got %v, want %s and %s", ids, oldID, newID)
	}

	search := run(t, db, "search", "card", "--json")
	if search.code != 0 {
		t.Fatalf("search: code=%d stderr=%s", search.code, search.stderr)
	}
	var found []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(search.stdout), &found); err != nil {
		t.Fatalf("unmarshal search: %v (%s)", err, search.stdout)
	}
	foundIDs := map[string]bool{}
	for _, c := range found {
		foundIDs[c.ID] = true
	}
	if !foundIDs[oldID] || !foundIDs[newID] {
		t.Fatalf("search 'card' missing a card: got %v, want %s and %s", foundIDs, oldID, newID)
	}
}

// --- status/prime/config report the new prefix, human and JSON. ---

func TestMixedPrefixStatusAndPrimeReportNewPrefix(t *testing.T) {
	db, _, _ := mixedPrefixWorkspace(t)

	statusJSON := run(t, db, "status", "--json")
	if statusJSON.code != 0 {
		t.Fatalf("status --json: code=%d stderr=%s", statusJSON.code, statusJSON.stderr)
	}
	var st struct {
		Prefix *string `json:"prefix"`
	}
	if err := json.Unmarshal([]byte(statusJSON.stdout), &st); err != nil {
		t.Fatalf("unmarshal status: %v (%s)", err, statusJSON.stdout)
	}
	if st.Prefix == nil || *st.Prefix != "new-project" {
		t.Fatalf("status --json prefix = %v, want new-project", st.Prefix)
	}

	statusHuman := run(t, db, "status")
	if statusHuman.code != 0 {
		t.Fatalf("status: code=%d stderr=%s", statusHuman.code, statusHuman.stderr)
	}
	if !strings.Contains(statusHuman.stdout, "prefix:    new-project") {
		t.Fatalf("status human output missing new prefix:\n%s", statusHuman.stdout)
	}

	primeJSON := run(t, db, "prime", "--json")
	if primeJSON.code != 0 {
		t.Fatalf("prime --json: code=%d stderr=%s", primeJSON.code, primeJSON.stderr)
	}
	var pr struct {
		Prefix *string `json:"prefix"`
	}
	if err := json.Unmarshal([]byte(primeJSON.stdout), &pr); err != nil {
		t.Fatalf("unmarshal prime: %v (%s)", err, primeJSON.stdout)
	}
	if pr.Prefix == nil || *pr.Prefix != "new-project" {
		t.Fatalf("prime --json prefix = %v, want new-project", pr.Prefix)
	}

	primeHuman := run(t, db, "prime")
	if primeHuman.code != 0 {
		t.Fatalf("prime: code=%d stderr=%s", primeHuman.code, primeHuman.stderr)
	}
	if !strings.Contains(primeHuman.stdout, "prefix:    new-project") {
		t.Fatalf("prime human output missing new prefix:\n%s", primeHuman.stdout)
	}
}

func TestMixedPrefixConfigGetAndList(t *testing.T) {
	db, _, _ := mixedPrefixWorkspace(t)

	get := run(t, db, "config", "get", "workspace.prefix", "--json")
	if get.code != 0 {
		t.Fatalf("config get: code=%d stderr=%s", get.code, get.stderr)
	}
	var entry struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(get.stdout), &entry); err != nil {
		t.Fatalf("unmarshal config get: %v (%s)", err, get.stdout)
	}
	if entry.Key != "workspace.prefix" || entry.Value != "new-project" {
		t.Fatalf("config get workspace.prefix = %+v, want key=workspace.prefix value=new-project", entry)
	}

	list := run(t, db, "config", "list", "--json")
	if list.code != 0 {
		t.Fatalf("config list: code=%d stderr=%s", list.code, list.stderr)
	}
	var entries []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(list.stdout), &entries); err != nil {
		t.Fatalf("unmarshal config list: %v (%s)", err, list.stdout)
	}
	found := false
	for _, e := range entries {
		if e.Key == "workspace.prefix" {
			found = true
			if e.Value != "new-project" {
				t.Fatalf("config list workspace.prefix value = %q, want new-project", e.Value)
			}
		}
	}
	if !found {
		t.Fatalf("config list missing workspace.prefix entry: %+v", entries)
	}
}

// --- config set workspace.prefix JSON shape and advisory text. ---

func TestConfigSetWorkspacePrefixJSONAndAdvisory(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "", "init", "--prefix", "old-project", dir)
	if r.code != 0 {
		t.Fatalf("init: code=%d stderr=%s", r.code, r.stderr)
	}
	db := filepath.Join(dir, ".bdd", "bdd.sqlite")

	setJSON := run(t, db, "config", "set", "workspace.prefix", "new-project", "--json")
	if setJSON.code != 0 {
		t.Fatalf("config set --json: code=%d stderr=%s", setJSON.code, setJSON.stderr)
	}
	var setResult struct {
		Key    string   `json:"key"`
		Value  string   `json:"value"`
		Impact []string `json:"impact"`
	}
	if err := json.Unmarshal([]byte(setJSON.stdout), &setResult); err != nil {
		t.Fatalf("unmarshal config set: %v (%s)", err, setJSON.stdout)
	}
	if setResult.Key != "workspace.prefix" || setResult.Value != "new-project" {
		t.Fatalf("config set result = %+v, want key=workspace.prefix value=new-project", setResult)
	}
	advisoryFound := false
	for _, line := range setResult.Impact {
		if strings.Contains(line, "existing card IDs were not renamed") {
			advisoryFound = true
		}
	}
	if !advisoryFound {
		t.Fatalf("config set --json impact = %v, want the not-renamed advisory", setResult.Impact)
	}

	// Human output carries the same advisory.
	dir2 := t.TempDir()
	run(t, "", "init", "--prefix", "old-project", dir2)
	db2 := filepath.Join(dir2, ".bdd", "bdd.sqlite")
	setHuman := run(t, db2, "config", "set", "workspace.prefix", "new-project")
	if setHuman.code != 0 {
		t.Fatalf("config set: code=%d stderr=%s", setHuman.code, setHuman.stderr)
	}
	if !strings.Contains(setHuman.stdout, "existing card IDs were not renamed") {
		t.Fatalf("config set human output missing advisory:\n%s", setHuman.stdout)
	}
}

// --- Rejection coverage: invalid value, unset, and look-alike keys. ---

func TestConfigSetWorkspacePrefixRejectsInvalidValue(t *testing.T) {
	dir := t.TempDir()
	run(t, "", "init", "--prefix", "old-project", dir)
	db := filepath.Join(dir, ".bdd", "bdd.sqlite")

	for _, bad := range []string{"Bad-Caps", "1starts-with-digit", "has space", "has_underscore", ""} {
		r := run(t, db, "config", "set", "workspace.prefix", bad)
		if r.code == 0 {
			t.Fatalf("config set workspace.prefix %q: code = 0, want non-zero rejection", bad)
		}
		if r.stderr == "" {
			t.Fatalf("config set workspace.prefix %q: stderr empty, want an error message", bad)
		}
	}

	status := run(t, db, "status", "--json")
	var st struct {
		Prefix *string `json:"prefix"`
	}
	if err := json.Unmarshal([]byte(status.stdout), &st); err != nil {
		t.Fatalf("unmarshal status: %v (%s)", err, status.stdout)
	}
	if st.Prefix == nil || *st.Prefix != "old-project" {
		t.Fatalf("prefix after rejected invalid values = %v, want unchanged old-project", st.Prefix)
	}
}

func TestConfigUnsetWorkspacePrefixRejected(t *testing.T) {
	dir := t.TempDir()
	run(t, "", "init", "--prefix", "old-project", dir)
	db := filepath.Join(dir, ".bdd", "bdd.sqlite")

	r := run(t, db, "config", "unset", "workspace.prefix")
	if r.code == 0 {
		t.Fatalf("config unset workspace.prefix: code = 0, want non-zero rejection")
	}
	if r.stderr == "" {
		t.Fatalf("config unset workspace.prefix: stderr empty, want an error message")
	}

	status := run(t, db, "status", "--json")
	var st struct {
		Prefix *string `json:"prefix"`
	}
	if err := json.Unmarshal([]byte(status.stdout), &st); err != nil {
		t.Fatalf("unmarshal status: %v (%s)", err, status.stdout)
	}
	if st.Prefix == nil || *st.Prefix != "old-project" {
		t.Fatalf("prefix after rejected unset = %v, want unchanged old-project", st.Prefix)
	}
}

func TestConfigSetWorkspacePrefixLookAlikeKeysRejected(t *testing.T) {
	dir := t.TempDir()
	run(t, "", "init", "--prefix", "old-project", dir)
	db := filepath.Join(dir, ".bdd", "bdd.sqlite")

	for _, key := range []string{"prefix", "issue-prefix", "issue_prefix", "workspace-prefix"} {
		r := run(t, db, "config", "set", key, "new-project")
		if r.code == 0 {
			t.Fatalf("config set %s: code = 0, want non-zero rejection (look-alike key)", key)
		}
		if r.stderr == "" {
			t.Fatalf("config set %s: stderr empty, want an error message", key)
		}
	}

	status := run(t, db, "status", "--json")
	var st struct {
		Prefix *string `json:"prefix"`
	}
	if err := json.Unmarshal([]byte(status.stdout), &st); err != nil {
		t.Fatalf("unmarshal status: %v (%s)", err, status.stdout)
	}
	if st.Prefix == nil || *st.Prefix != "old-project" {
		t.Fatalf("prefix after rejected look-alike keys = %v, want unchanged old-project", st.Prefix)
	}
}

// --- Snapshot/restore round-trip preserves both card IDs and the prefix. ---

func TestMixedPrefixSnapshotRestoreRoundTrip(t *testing.T) {
	db, oldID, newID := mixedPrefixWorkspace(t)

	snap := run(t, db, "snapshot", "--json")
	if snap.code != 0 {
		t.Fatalf("snapshot: code=%d stderr=%s", snap.code, snap.stderr)
	}
	var snapOut struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(snap.stdout), &snapOut); err != nil {
		t.Fatalf("unmarshal snapshot: %v (%s)", err, snap.stdout)
	}

	// Restore into a distinct, never-initialized destination workspace so
	// this exercises the cross-workspace restore path (e.g. cloning a
	// snapshot onto a new machine), not merely in-place disaster recovery.
	destDir := t.TempDir()
	destDB := filepath.Join(destDir, ".bdd", "bdd.sqlite")

	restore := run(t, destDB, "restore", snapOut.Path, "--force")
	if restore.code != 0 {
		t.Fatalf("restore: code=%d stderr=%s", restore.code, restore.stderr)
	}

	for _, id := range []string{oldID, newID} {
		show := run(t, destDB, "show", id, "--json")
		if show.code != 0 {
			t.Fatalf("show %s in destination workspace after restore: code=%d stderr=%s", id, show.code, show.stderr)
		}
	}

	status := run(t, destDB, "status", "--json")
	var st struct {
		Prefix *string `json:"prefix"`
	}
	if err := json.Unmarshal([]byte(status.stdout), &st); err != nil {
		t.Fatalf("unmarshal status after restore: %v (%s)", err, status.stdout)
	}
	if st.Prefix == nil || *st.Prefix != "new-project" {
		t.Fatalf("prefix in destination workspace after restore = %v, want new-project", st.Prefix)
	}
}

// --- Attachment sidecar keys off the full card ID, including a
// pre-change (OLD-prefix) card, after the prefix change. ---

func TestMixedPrefixAttachmentOnOldCardAfterPrefixChange(t *testing.T) {
	db, oldID, _ := mixedPrefixWorkspace(t)

	data := []byte("attachment added to an old-prefix card after the prefix changed")
	add := addAttachmentFromFile(t, db, oldID, data, "--filename", "old-card-attachment.bin")
	if add.code != 0 {
		t.Fatalf("attachment add on OLD card: code=%d stderr=%s", add.code, add.stderr)
	}
	uuid := strings.TrimSpace(add.stdout)

	got := saveAttachmentToFile(t, db, uuid)
	if string(got) != string(data) {
		t.Fatalf("attachment round-trip mismatch: got %q, want %q", got, data)
	}

	show := run(t, db, "show", oldID)
	if show.code != 0 {
		t.Fatalf("show OLD: code=%d stderr=%s", show.code, show.stderr)
	}
	if !strings.Contains(show.stdout, uuid) || !strings.Contains(show.stdout, "old-card-attachment.bin") {
		t.Fatalf("show OLD missing the attachment:\n%s", show.stdout)
	}
}
