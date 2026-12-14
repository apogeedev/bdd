package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// TestDelegatedRulesCoverTree is the fail-closed, living audit of the
// delegated classification map (delegatedRules in cobra_tree.go): every
// command built by buildRoot must have a map entry, and allowFlags union
// denyFlags must name exactly the set of flags registered on that command —
// including commands denied outright, whose flags are classified in
// denyFlags with a reason each. A new command, or a new flag on any command
// (denied or not), fails CI until it is classified, so a future file-taking
// command or flag cannot silently become reachable in delegated mode.
func TestDelegatedRulesCoverTree(t *testing.T) {
	root := buildRoot(GlobalFlags{}, &Streams{Stdout: io.Discard, Stderr: io.Discard}, nil)

	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, c := range cmd.Commands() {
			classifyCommand(t, c)
			walk(c)
		}
	}
	walk(root)
}

func classifyCommand(t *testing.T, cmd *cobra.Command) {
	t.Helper()

	name := commandName(cmd)
	rule, ok := delegatedRules[name]
	if !ok {
		t.Errorf("command %q has no entry in delegatedRules; classify it in internal/cli/cobra_tree.go (deny it, or list its allowed/denied flags) before it can run in delegated mode", name)
		return
	}

	registered := map[string]bool{}
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		registered[f.Name] = true
	})

	classified := map[string]bool{}
	for _, f := range rule.allowFlags {
		classified[f] = true
	}
	for f := range rule.denyFlags {
		if classified[f] {
			t.Errorf("delegatedRules[%q]: flag %q is listed in both allowFlags and denyFlags", name, f)
		}
		classified[f] = true
	}

	for f := range classified {
		if !registered[f] {
			t.Errorf("delegatedRules[%q]: classifies flag %q, which is not registered on the command; remove the stale entry", name, f)
		}
	}

	for f := range registered {
		if !classified[f] {
			t.Errorf("command %q: flag %q has no delegated classification; add it to allowFlags or denyFlags in delegatedRules (internal/cli/cobra_tree.go)", name, f)
		}
	}
}

// execImportAllowlist is the living audit of os/exec imports (bdd-usc4bi
// AC6): every non-test file in the root package or anywhere under internal/
// that imports os/exec must appear here with a note on how delegated mode
// is kept away from it. A new os/exec import fails CI until it is added —
// the delegated profile guarantees "no child process", so every potential
// process-launch site has to be individually accounted for.
var execImportAllowlist = map[string]string{
	"internal/cli/actor.go":        "actor discovery's `git config user.name` runs only under the local profile; under the delegated policy GlobalFlags.ResolveActor returns the embedding caller's authoritative actor verbatim and never reaches gitUserName",
	"internal/cli/hookdispatch.go": "hook dispatch's exec.CommandContext is the CLI's only process launch; loadHookSource returns nil before it under the delegated policy (belt-and-braces check on g.Policy.Delegated), so no delegated invocation reaches it",
	"internal/bench/bench.go":      "the benchmark harness executes the compiled bdd binary as a subprocess; it is a standalone measurement package never imported by the CLI, the runner, or the library, so no delegated invocation can reach it",
}

// TestExecImportsAllowlisted fails if a non-test .go file in the root
// package or under internal/ imports os/exec without an entry in
// execImportAllowlist (or lists a file that no longer imports it), keeping
// the "no child process" guarantee from silently eroding.
func TestExecImportsAllowlisted(t *testing.T) {
	moduleRoot, files := scopedGoFiles(t)
	importers := map[string]bool{}
	for _, path := range files {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, imp := range file.Imports {
			pkg := strings.Trim(imp.Path.Value, `"`)
			if pkg == "os/exec" {
				rel, err := filepath.Rel(moduleRoot, path)
				if err != nil {
					t.Fatalf("relativize %s: %v", path, err)
				}
				importers[filepath.ToSlash(rel)] = true
			}
		}
	}

	for path := range importers {
		if _, ok := execImportAllowlist[path]; !ok {
			t.Errorf("%s imports os/exec but has no entry in execImportAllowlist (delegated_audit_test.go); either keep delegated mode structurally away from it and document how, or remove the import", path)
		}
	}
	for path := range execImportAllowlist {
		if !importers[path] {
			t.Errorf("execImportAllowlist has a stale entry %q; that file no longer imports os/exec", path)
		}
	}
}

// scopedGoFiles lists the non-test .go files the exec-import audit covers —
// every file directly in the module root package and every file anywhere
// under internal/ — returning the module root they are relative to. The
// test must run from within internal/cli.
func scopedGoFiles(t *testing.T) (string, []string) {
	t.Helper()
	moduleRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve module root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(moduleRoot, "go.mod")); err != nil {
		t.Fatalf("module root %q has no go.mod (test must run from internal/cli): %v", moduleRoot, err)
	}

	var files []string
	roots := []string{moduleRoot, filepath.Join(moduleRoot, "internal")}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path != root && (d.Name() == "testdata" || d.Name() == ".git") {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			// The root-package scope covers only the root package itself;
			// anything nested below it (cmd/, tools/, ...) is out of scope.
			if root == moduleRoot && filepath.Dir(path) != moduleRoot {
				return nil
			}
			files = append(files, path)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	return moduleRoot, files
}

// TestDelegatedConfigKeysClassified (bdd-usc4bi AC7) fails if the root bdd
// package declares a ConfigKey* constant without an entry in
// delegatedConfigKeyRules (config.go), or lists a key that is not a
// declared constant. Every key bdd itself gives meaning to must have an
// explicit delegated-mode disposition; unrecognized keys stay allowed by
// design (they are inert rows), so this audit is what keeps the
// security-relevant subset fail-closed.
func TestDelegatedConfigKeysClassified(t *testing.T) {
	declared := declaredConfigKeyConstants(t)

	for _, c := range declared {
		if c.value == "" {
			t.Errorf("const %s does not declare a string literal; classify its key manually in delegatedConfigKeyRules (config.go)", c.name)
			continue
		}
		if _, ok := delegatedConfigKeyRules[c.value]; !ok {
			t.Errorf("config key %q (const %s) has no entry in delegatedConfigKeyRules; classify it (allowed, with a reason, or denied) before it can be set in delegated mode", c.value, c.name)
		}
	}
	for key := range delegatedConfigKeyRules {
		declaredValues := map[string]bool{}
		for _, c := range declared {
			declaredValues[c.value] = true
		}
		if !declaredValues[key] {
			t.Errorf("delegatedConfigKeyRules has a stale entry %q; no ConfigKey* constant declares that value", key)
		}
	}
}

// configKeyConst is one ConfigKey* constant found in the root package: its
// name and (when it is a plain string literal) its value.
type configKeyConst struct {
	name  string
	value string
}

// declaredConfigKeyConstants AST-walks the root package's non-test .go
// files and returns every const declared with a "ConfigKey" name prefix,
// paired with its string-literal value (empty when the value is not a
// literal, which the audit reports as needing manual classification).
func declaredConfigKeyConstants(t *testing.T) []configKeyConst {
	t.Helper()
	moduleRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve module root: %v", err)
	}

	var found []configKeyConst
	entries, err := os.ReadDir(moduleRoot)
	if err != nil {
		t.Fatalf("read module root: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(moduleRoot, name)
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, id := range vs.Names {
					if !strings.HasPrefix(id.Name, "ConfigKey") {
						continue
					}
					c := configKeyConst{name: id.Name}
					if len(vs.Values) == 1 {
						if lit, ok := vs.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							c.value, _ = strconv.Unquote(lit.Value)
						}
					}
					found = append(found, c)
				}
			}
		}
	}
	return found
}

// TestGoDocRunnerFacade (bdd-usc4bi AC10) runs `go doc github.com/apogeedev/bdd/cli`
// and checks that the public facade's documentation is complete — the
// Runner, Profile, and exit-code contract an embedder needs — with no
// stub-style language, mirroring TestGoDocHasNoAlwaysFailingSurface's check
// of the root package. It also checks the facade stayed bounded to the
// review-specified contract: no version/commit stamping fields (those are
// private to cmd/bdd via internal RunOptions).
func TestGoDocRunnerFacade(t *testing.T) {
	out, err := exec.Command("go", "doc", "-all", "github.com/apogeedev/bdd/cli").CombinedOutput()
	if err != nil {
		t.Fatalf("go doc -all github.com/apogeedev/bdd/cli: %v\n%s", err, out)
	}
	text := string(out)
	for _, want := range []string{
		"type Runner",
		"func (r Runner) Run(ctx context.Context, args []string) int",
		"type Profile",
		"ProfileLocal",
		"ProfileDelegated",
		"ExitSuccess",
		"ExitOther",
		"ExitUsage",
		"ExitNotFound",
		"ExitConflict",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("go doc -all github.com/apogeedev/bdd/cli does not mention %q; the facade's documented API is incomplete:\n%s", want, out)
		}
	}
	// The facade is bounded to the specified embedder contract; a new
	// exported field (like the version/commit stamping this review
	// required be kept private to cmd/bdd) fails here.
	for _, banned := range []string{"Version", "Commit"} {
		if strings.Contains(text, banned) {
			t.Errorf("go doc -all github.com/apogeedev/bdd/cli mentions %q; the public facade is bounded to Runner{Workspace, Actor, Stdin, Stdout, Stderr, Profile}, Run, Profile, and the five exit codes:\n%s", banned, out)
		}
	}
	lower := strings.ToLower(text)
	for _, marker := range []string{"not implemented", "unimplemented", "not yet supported", "todo:"} {
		if strings.Contains(lower, marker) {
			t.Errorf("go doc github.com/apogeedev/bdd/cli contains %q, suggesting a stub or always-failing member:\n%s", marker, out)
		}
	}
}
