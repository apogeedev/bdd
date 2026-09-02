package e2e_test

// Smoke coverage: one ordered, black-box journey through the core card
// lifecycle, exec'd against the real binary. Feature-specific edge cases
// live in the other e2e files; this is the minimum trip a fresh install
// must survive end to end.
//
// The steps run sequentially inside one test on purpose: each builds on the
// state of the previous one, mirroring a real agent's first session in a
// new workspace (init -> create -> claim -> note -> close -> snapshot ...).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// smokeCard is the subset of `bdd show --json` the smoke journey asserts on.
type smokeCard struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Type      string   `json:"type"`
	Status    string   `json:"status"`
	Assignee  string   `json:"assignee"`
	Labels    []string `json:"labels"`
	StartedAt *string  `json:"started_at"`
	ClosedAt  *string  `json:"closed_at"`
	Notes     []struct {
		Author string `json:"author"`
		Body   string `json:"body"`
	} `json:"notes"`
	Parents []struct {
		ID string `json:"id"`
	} `json:"parents"`
}

func smokeShow(t *testing.T, db, id string) smokeCard {
	t.Helper()
	r := run(t, db, "show", id, "--json")
	if r.code != 0 {
		t.Fatalf("show %s: code=%d stderr=%s", id, r.code, r.stderr)
	}
	var c smokeCard
	if err := json.Unmarshal([]byte(r.stdout), &c); err != nil {
		t.Fatalf("unmarshal show %s: %v (%s)", id, err, r.stdout)
	}
	return c
}

func smokeReadyIDs(t *testing.T, db string) map[string]bool {
	t.Helper()
	r := run(t, db, "ready", "--json")
	if r.code != 0 {
		t.Fatalf("ready --json: code=%d stderr=%s", r.code, r.stderr)
	}
	var cards []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &cards); err != nil {
		t.Fatalf("unmarshal ready: %v (%s)", err, r.stdout)
	}
	set := make(map[string]bool, len(cards))
	for _, c := range cards {
		set[c.ID] = true
	}
	return set
}

func smokeCreate(t *testing.T, db string, args ...string) string {
	t.Helper()
	r := run(t, db, append(append([]string{"create"}, args...), "--silent")...)
	if r.code != 0 {
		t.Fatalf("create %v: code=%d stderr=%s", args, r.code, r.stderr)
	}
	id := strings.TrimSpace(r.stdout)
	if id == "" || strings.ContainsAny(id, " \n") {
		t.Fatalf("create --silent stdout = %q, want exactly the id", r.stdout)
	}
	return id
}

func smokeAssertReady(t *testing.T, db string, wantIDs ...string) {
	t.Helper()
	got := smokeReadyIDs(t, db)
	for _, id := range wantIDs {
		if !got[id] {
			t.Fatalf("ready is missing %s: %v", id, got)
		}
	}
	if len(got) != len(wantIDs) {
		t.Fatalf("ready = %v, want exactly %v", got, wantIDs)
	}
}

func TestSmokeCoreLifecycle(t *testing.T) {
	// --- version: must work with no workspace anywhere in sight. ---
	if r := run(t, filepath.Join(t.TempDir(), "no-workspace-here"), "version"); r.code != 0 {
		t.Fatalf("version: code=%d stderr=%s", r.code, r.stderr)
	}

	// --- init a fresh workspace; status reports its prefix and schema. ---
	dir := t.TempDir()
	if r := run(t, "", "init", "--prefix", "smoke", dir); r.code != 0 {
		t.Fatalf("init: %s", r.stderr)
	}
	db := filepath.Join(dir, ".bdd", "bdd.sqlite")

	st := run(t, db, "status", "--json")
	if st.code != 0 {
		t.Fatalf("status --json: code=%d stderr=%s", st.code, st.stderr)
	}
	var statusOut struct {
		Prefix   *string `json:"prefix"`
		UpToDate bool    `json:"up_to_date"`
	}
	if err := json.Unmarshal([]byte(st.stdout), &statusOut); err != nil {
		t.Fatalf("unmarshal status: %v (%s)", err, st.stdout)
	}
	if statusOut.Prefix == nil || *statusOut.Prefix != "smoke" {
		t.Fatalf("status prefix = %v, want smoke", statusOut.Prefix)
	}
	if !statusOut.UpToDate {
		t.Fatalf("fresh init reports up_to_date=false: %s", st.stdout)
	}

	// --- create the parent; --silent emits exactly its prefixed id. ---
	parent := smokeCreate(t, db, "Smoke parent", "--type", "chore")
	if !strings.HasPrefix(parent, "smoke-") {
		t.Fatalf("parent id = %q, want smoke-<suffix>", parent)
	}

	// --- a fresh card is open, unassigned, unstarted, unlabeled. ---
	c := smokeShow(t, db, parent)
	if c.Status != "open" || c.Assignee != "" || c.StartedAt != nil {
		t.Fatalf("fresh parent = %+v, want open/unassigned/unstarted", c)
	}
	if c.Type != "chore" || c.Title != "Smoke parent" {
		t.Fatalf("fresh parent identity = %+v, want chore/Smoke parent", c)
	}
	if c.Labels == nil || len(c.Labels) != 0 {
		t.Fatalf("fresh parent labels = %v, want empty (not null)", c.Labels)
	}

	// --- the parent is dispatchable: it is the only ready card. ---
	smokeAssertReady(t, db, parent)

	// --- create a child under the parent; edges show both ways. ---
	child := smokeCreate(t, db, "Smoke child", "--type", "chore", "--parent", parent)
	if pc := smokeShow(t, db, child); len(pc.Parents) != 1 || pc.Parents[0].ID != parent {
		t.Fatalf("child parents = %+v, want [%s]", pc.Parents, parent)
	}
	ch := run(t, db, "children", parent, "--json")
	if ch.code != 0 {
		t.Fatalf("children --json: %s", ch.stderr)
	}
	var refs []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(ch.stdout), &refs); err != nil {
		t.Fatalf("unmarshal children: %v (%s)", err, ch.stdout)
	}
	if len(refs) != 1 || refs[0].ID != child {
		t.Fatalf("children of parent = %v, want [%s]", refs, child)
	}

	// --- the blocked child is not dispatchable; the parent still is. ---
	smokeAssertReady(t, db, parent)

	// --- claim the parent; claiming starts work and assigns. ---
	claim := run(t, db, "--actor", "smoke-agent", "update", parent, "--claim", "--json")
	if claim.code != 0 {
		t.Fatalf("claim: code=%d stderr=%s", claim.code, claim.stderr)
	}
	if c := smokeShow(t, db, parent); c.Status != "in_progress" || c.Assignee != "smoke-agent" || c.StartedAt == nil {
		t.Fatalf("claimed parent = %+v, want in_progress/smoke-agent/started", c)
	}

	// --- a claimed parent leaves ready; the child is still blocked. ---
	smokeAssertReady(t, db)

	// --- notes via positional body and via stdin are both recorded under
	// the acting agent (a stdin body keeps its trailing newline). ---
	if r := run(t, db, "--actor", "smoke-agent", "note", parent, "smoke note one", "--json"); r.code != 0 {
		t.Fatalf("note: %s", r.stderr)
	}
	if r := runStdin(t, db, "smoke note two\n", "--actor", "smoke-agent", "note", parent, "--stdin", "--json"); r.code != 0 {
		t.Fatalf("note --stdin: %s", r.stderr)
	}
	c = smokeShow(t, db, parent)
	authorFor := func(want string) string {
		for _, n := range c.Notes {
			if strings.HasPrefix(n.Body, want) {
				return n.Author
			}
		}
		return ""
	}
	if got := authorFor("smoke note one"); got != "smoke-agent" {
		t.Fatalf("positional note author = %q, want smoke-agent (notes: %+v)", got, c.Notes)
	}
	if got := authorFor("smoke note two"); got != "smoke-agent" {
		t.Fatalf("stdin note author = %q, want smoke-agent (notes: %+v)", got, c.Notes)
	}

	// --- label add is visible in show. ---
	if r := run(t, db, "label", "add", parent, "smoke-label"); r.code != 0 {
		t.Fatalf("label add: %s", r.stderr)
	}
	if c := smokeShow(t, db, parent); len(c.Labels) != 1 || c.Labels[0] != "smoke-label" {
		t.Fatalf("labels = %v, want [smoke-label]", c.Labels)
	}

	// --- history: the journey so far is auditable. ---
	hist := run(t, db, "history", parent, "--json")
	if hist.code != 0 {
		t.Fatalf("history --json: %s", hist.stderr)
	}
	var events []struct {
		Action string `json:"action"`
		Actor  string `json:"actor"`
	}
	if err := json.Unmarshal([]byte(hist.stdout), &events); err != nil {
		t.Fatalf("unmarshal history: %v (%s)", err, hist.stdout)
	}
	actions := map[string]bool{}
	for _, e := range events {
		actions[e.Action] = true
	}
	if !actions["create"] || !actions["update"] || !actions["note"] {
		t.Fatalf("history actions = %v, want create, update, and note", actions)
	}

	// --- list and search surface both cards. ---
	list := run(t, db, "list", "--all", "--json")
	if list.code != 0 {
		t.Fatalf("list --all --json: %s", list.stderr)
	}
	var all []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(list.stdout), &all); err != nil {
		t.Fatalf("unmarshal list: %v (%s)", err, list.stdout)
	}
	listed := map[string]bool{}
	for _, card := range all {
		listed[card.ID] = true
	}
	if !listed[parent] || !listed[child] || len(all) != 2 {
		t.Fatalf("list --all = %v, want exactly parent and child", all)
	}

	found := run(t, db, "search", "Smoke", "--json")
	if found.code != 0 {
		t.Fatalf("search --json: %s", found.stderr)
	}
	if !strings.Contains(found.stdout, parent) || !strings.Contains(found.stdout, child) {
		t.Fatalf("search \"Smoke\" = %s, want both ids", found.stdout)
	}

	// --- close the parent with a reason; the child becomes dispatchable. ---
	closed := run(t, db, "close", parent, "smoke done", "--json")
	if closed.code != 0 {
		t.Fatalf("close: %s", closed.stderr)
	}
	if c := smokeShow(t, db, parent); c.Status != "closed" || c.ClosedAt == nil {
		t.Fatalf("closed parent = %+v, want closed with closed_at", c)
	}
	smokeAssertReady(t, db, child)

	// --- reopen: the explicit path back out of done; blocks the child again. ---
	reopened := run(t, db, "reopen", parent, "--json")
	if reopened.code != 0 {
		t.Fatalf("reopen: %s", reopened.stderr)
	}
	if c := smokeShow(t, db, parent); c.Status != "open" || c.ClosedAt != nil || c.Assignee != "" {
		t.Fatalf("reopened parent = %+v, want open/unassigned with closed_at cleared", c)
	}
	smokeAssertReady(t, db, parent)

	// --- the human flag takes a dispatchable card out of ready. ---
	if r := run(t, db, "human", parent, "needs V", "--json"); r.code != 0 {
		t.Fatalf("human: %s", r.stderr)
	}
	hasHuman, hasSmoke := false, false
	c = smokeShow(t, db, parent)
	for _, l := range c.Labels {
		switch l {
		case "human":
			hasHuman = true
		case "smoke-label":
			hasSmoke = true
		}
	}
	if !hasHuman || !hasSmoke {
		t.Fatalf("labels after human = %v, want human added to existing smoke-label", c.Labels)
	}
	smokeAssertReady(t, db)

	// --- defer parks the child in the frozen category, not done. ---
	if r := run(t, db, "defer", child, "--json"); r.code != 0 {
		t.Fatalf("defer: %s", r.stderr)
	}
	if c := smokeShow(t, db, child); c.Status != "deferred" {
		t.Fatalf("deferred child status = %q, want deferred", c.Status)
	}

	// --- snapshot + restore: a destructive round trip keeps everything. ---
	snap := run(t, db, "snapshot", "--json")
	if snap.code != 0 {
		t.Fatalf("snapshot: %s", snap.stderr)
	}
	var snapOut struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(snap.stdout), &snapOut); err != nil {
		t.Fatalf("unmarshal snapshot: %v (%s)", err, snap.stdout)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".bdd")); err != nil {
		t.Fatal(err)
	}
	if r := run(t, db, "restore", snapOut.Path, "--force"); r.code != 0 {
		t.Fatalf("restore: code=%d stderr=%s", r.code, r.stderr)
	}
	if c := smokeShow(t, db, parent); c.Status != "open" {
		t.Fatalf("parent after restore = %+v, want still open", c)
	}
	restored := smokeShow(t, db, parent)
	if len(restored.Labels) != 2 || restored.Labels[0] != "human" || restored.Labels[1] != "smoke-label" {
		t.Fatalf("parent labels after restore = %v, want [human smoke-label]", restored.Labels)
	}
	if c := smokeShow(t, db, child); c.Status != "deferred" {
		t.Fatalf("child after restore status = %q, want deferred", c.Status)
	}

	// --- prime works on the restored workspace. ---
	if r := run(t, db, "prime"); r.code != 0 {
		t.Fatalf("prime after restore: %s", r.stderr)
	}
}
