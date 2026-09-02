package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/viq111/bdd"
)

// RuneResult is the JSON/human result of `bdd rune set` and `bdd rune get`.
type RuneResult struct {
	Key       string `json:"key"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Metadata  string `json:"metadata"`
	Prime     string `json:"prime"`
	Enabled   bool   `json:"enabled"`
	Protected bool   `json:"protected"`
	Revision  int64  `json:"revision"`
	CreatedBy string `json:"created_by"`
	UpdatedBy string `json:"updated_by"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func toRuneResult(r *bdd.Rune) RuneResult {
	return RuneResult{
		Key:       r.Key,
		Kind:      r.Kind,
		Title:     r.Title,
		Body:      r.Body,
		Metadata:  r.Metadata,
		Prime:     r.Prime,
		Enabled:   r.Enabled,
		Protected: r.Protected,
		Revision:  r.Revision,
		CreatedBy: r.CreatedBy,
		UpdatedBy: r.UpdatedBy,
		CreatedAt: r.CreatedAt.Format(time.RFC3339Nano),
		UpdatedAt: r.UpdatedAt.Format(time.RFC3339Nano),
	}
}

// RuneSummaryResult is one entry of the JSON/human result of `bdd rune list`
// and `bdd rune search`.
type RuneSummaryResult struct {
	Key       string `json:"key"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Prime     string `json:"prime"`
	Enabled   bool   `json:"enabled"`
	Protected bool   `json:"protected"`
	Revision  int64  `json:"revision"`
}

func toRuneSummaryResult(r bdd.RuneSummary) RuneSummaryResult {
	return RuneSummaryResult{
		Key: r.Key, Kind: r.Kind, Title: r.Title, Prime: r.Prime,
		Enabled: r.Enabled, Protected: r.Protected, Revision: r.Revision,
	}
}

// runRune implements the `bdd rune` group's fallback dispatch for a missing
// or unknown subcommand; matched subcommands are routed directly to their
// leaf by cobra and never reach here.
func runRune(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) == 0 {
		s.Errorf("bdd: rune: missing subcommand (set, get, list, search, enable, disable, remove)\n")
		return ExitUsage
	}
	s.Errorf("bdd: rune: unknown subcommand %q\n", args[0])
	return ExitUsage
}

// runRuneSet implements `bdd rune set <key> [--kind <kind>] [--title <title>]
// [--body <body>|--body-file <path>] [--metadata <json>] [--protected]
// [--create-only] [--if-revision <n>] [--force]`.
func runRuneSet(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) == 0 {
		s.Errorf("bdd: rune set: key is required\n")
		return ExitUsage
	}
	key := args[0]
	if len(args) > 1 {
		s.Errorf("bdd: rune set: unexpected argument %q\n", args[1])
		return ExitUsage
	}

	fs := cmd.Flags()
	kind, _ := flagString(fs, "kind")
	title, haveTitle := flagString(fs, "title")
	body, haveBody := flagString(fs, "body")
	bodyFile, _ := flagString(fs, "body-file")
	metadata, haveMetadata := flagString(fs, "metadata")
	prime, havePrime := flagString(fs, "prime")
	protected := flagBool(fs, "protected")
	createOnly := flagBool(fs, "create-only")
	force := flagBool(fs, "force")

	var expectedRevision *int64
	if n, changed := flagInt64(fs, "if-revision"); changed {
		expectedRevision = &n
	}

	if bodyFile != "" {
		if haveBody {
			s.Errorf("bdd: rune set: cannot combine --body and --body-file\n")
			return ExitUsage
		}
		data, err := os.ReadFile(bodyFile)
		if err != nil {
			s.Errorf("bdd: rune set: reading %s: %v\n", bodyFile, err)
			return ExitOther
		}
		body, haveBody = string(data), true
	}

	ctx := cmd.Context()
	db, code := openDB(ctx, g, "rune set", s)
	if db == nil {
		return code
	}
	defer db.Close()

	if code, blocked := checkRuneForceRequired(ctx, db, key, force, s, "rune set"); blocked {
		return code
	}

	mutation := bdd.RuneMutation{}
	if haveTitle {
		mutation.Title = &title
	}
	if haveBody {
		mutation.Body = &body
	}
	if haveMetadata {
		mutation.Metadata = &metadata
	}
	if havePrime {
		mutation.Prime = &prime
	}
	if protected {
		t := true
		mutation.Protected = &t
	}

	actor := ResolveActor(g.Actor)
	r, err := db.PutRune(ctx, bdd.PutRune{
		Key: key, Kind: kind, Mutation: mutation,
		CreateOnly: createOnly, ExpectedRevision: expectedRevision,
		Actor: actor, Force: force,
	})
	if err != nil {
		s.Errorf("bdd: rune set: %v\n", err)
		return ExitCode(err)
	}
	return emitRune(s, "rune set", r)
}

// runRuneGet implements `bdd rune get <key>`.
func runRuneGet(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) != 1 {
		s.Errorf("bdd: rune get: expected exactly one key argument\n")
		return ExitUsage
	}
	key := args[0]

	ctx := cmd.Context()
	db, code := openDB(ctx, g, "rune get", s)
	if db == nil {
		return code
	}
	defer db.Close()

	r, err := db.GetRune(ctx, key)
	if err != nil {
		s.Errorf("bdd: rune get: %v\n", err)
		return ExitCode(err)
	}
	return emitRune(s, "rune get", r)
}

// runRuneList implements `bdd rune list [--kind <kind>] [--all]`.
func runRuneList(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) > 0 {
		return reportUnknownArg(s, "rune list", args[0])
	}
	fs := cmd.Flags()
	kind, _ := flagString(fs, "kind")
	all := flagBool(fs, "all")

	ctx := cmd.Context()
	db, dbCode := openDB(ctx, g, "rune list", s)
	if db == nil {
		return dbCode
	}
	defer db.Close()

	summaries, err := db.ListRunes(ctx, bdd.RuneQuery{Kind: kind, All: all})
	if err != nil {
		s.Errorf("bdd: rune list: %v\n", err)
		return ExitCode(err)
	}
	return emitRuneSummaries(s, "rune list", summaries)
}

// runRuneSearch implements `bdd rune search <text> [--kind <kind>] [--all]`.
func runRuneSearch(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) == 0 {
		s.Errorf("bdd: rune search: text is required\n")
		return ExitUsage
	}
	text := args[0]
	if len(args) > 1 {
		s.Errorf("bdd: rune search: unexpected argument %q\n", args[1])
		return ExitUsage
	}

	fs := cmd.Flags()
	kind, _ := flagString(fs, "kind")
	all := flagBool(fs, "all")

	ctx := cmd.Context()
	db, dbCode := openDB(ctx, g, "rune search", s)
	if db == nil {
		return dbCode
	}
	defer db.Close()

	summaries, err := db.SearchRunes(ctx, bdd.RuneQuery{Text: text, Kind: kind, All: all})
	if err != nil {
		s.Errorf("bdd: rune search: %v\n", err)
		return ExitCode(err)
	}
	return emitRuneSummaries(s, "rune search", summaries)
}

// runRuneSetEnabled implements `bdd rune enable|disable <key> [--force]`.
func runRuneSetEnabled(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams, enabled bool) int {
	cmdName := commandName(cmd)
	if len(args) == 0 {
		s.Errorf("bdd: %s: key is required\n", cmdName)
		return ExitUsage
	}
	key := args[0]
	if len(args) > 1 {
		s.Errorf("bdd: %s: unexpected argument %q\n", cmdName, args[1])
		return ExitUsage
	}
	force := flagBool(cmd.Flags(), "force")

	ctx := cmd.Context()
	db, code := openDB(ctx, g, cmdName, s)
	if db == nil {
		return code
	}
	defer db.Close()

	if code, blocked := checkRuneForceRequired(ctx, db, key, force, s, cmdName); blocked {
		return code
	}

	actor := ResolveActor(g.Actor)
	r, err := db.SetRuneEnabled(ctx, key, enabled, actor, force)
	if err != nil {
		s.Errorf("bdd: %s: %v\n", cmdName, err)
		return ExitCode(err)
	}
	return emitRune(s, cmdName, r)
}

// runRuneRemove implements `bdd rune remove <key> [--force]`.
func runRuneRemove(g GlobalFlags, cmd *cobra.Command, args []string, s *Streams) int {
	if len(args) == 0 {
		s.Errorf("bdd: rune remove: key is required\n")
		return ExitUsage
	}
	key := args[0]
	if len(args) > 1 {
		s.Errorf("bdd: rune remove: unexpected argument %q\n", args[1])
		return ExitUsage
	}
	force := flagBool(cmd.Flags(), "force")

	ctx := cmd.Context()
	db, code := openDB(ctx, g, "rune remove", s)
	if db == nil {
		return code
	}
	defer db.Close()

	if code, blocked := checkRuneForceRequired(ctx, db, key, force, s, "rune remove"); blocked {
		return code
	}

	actor := ResolveActor(g.Actor)
	if err := db.RemoveRune(ctx, key, actor, force); err != nil {
		s.Errorf("bdd: rune remove: %v\n", err)
		return ExitCode(err)
	}

	if s.JSON {
		if err := NewJSONEncoder(s.Stdout).Object(KeyResult{Key: key}); err != nil {
			s.Errorf("bdd: rune remove: %v\n", err)
			return ExitOther
		}
		return ExitSuccess
	}
	fmt.Fprintln(s.Stdout, key)
	return ExitSuccess
}

// checkRuneForceRequired pre-flights a rune mutation targeting an existing
// protected rune: it reports ExitConflict (per the CLI contract, protected
// mutations without --force exit 4) rather than letting the library's
// generic ErrInvalidArgument mapping (ExitUsage) apply. A key that doesn't
// exist yet is not blocked here: `rune set` may still create it, and the
// read/enable/disable/remove callers will surface their own ErrNotFound.
func checkRuneForceRequired(ctx context.Context, db *bdd.DB, key string, force bool, s *Streams, cmdName string) (code int, blocked bool) {
	existing, err := db.GetRune(ctx, key)
	if err != nil {
		if errors.Is(err, bdd.ErrNotFound) {
			return ExitSuccess, false
		}
		s.Errorf("bdd: %s: %v\n", cmdName, err)
		return ExitCode(err), true
	}
	if existing.Protected && !force {
		s.Errorf("bdd: %s: %s is protected; use --force\n", cmdName, key)
		return ExitConflict, true
	}
	return ExitSuccess, false
}

func emitRune(s *Streams, cmdName string, r *bdd.Rune) int {
	if s.JSON {
		if err := NewJSONEncoder(s.Stdout).Object(toRuneResult(r)); err != nil {
			s.Errorf("bdd: %s: %v\n", cmdName, err)
			return ExitOther
		}
		return ExitSuccess
	}
	if s.Silent {
		fmt.Fprintln(s.Stdout, r.Key)
		return ExitSuccess
	}

	fmt.Fprintf(s.Stdout, "key:       %s\n", r.Key)
	fmt.Fprintf(s.Stdout, "kind:      %s\n", r.Kind)
	fmt.Fprintf(s.Stdout, "title:     %s\n", r.Title)
	fmt.Fprintf(s.Stdout, "prime:     %s\n", r.Prime)
	fmt.Fprintf(s.Stdout, "enabled:   %t\n", r.Enabled)
	fmt.Fprintf(s.Stdout, "protected: %t\n", r.Protected)
	fmt.Fprintf(s.Stdout, "revision:  %d\n", r.Revision)
	if r.Metadata != "" && r.Metadata != "{}" {
		fmt.Fprintf(s.Stdout, "metadata:  %s\n", r.Metadata)
	}
	fmt.Fprintln(s.Stdout)
	fmt.Fprintln(s.Stdout, r.Body)
	return ExitSuccess
}

func emitRuneSummaries(s *Streams, cmdName string, summaries []bdd.RuneSummary) int {
	if s.JSON {
		arr := NewJSONArray(s.Stdout)
		for _, r := range summaries {
			if err := arr.WriteItem(toRuneSummaryResult(r)); err != nil {
				s.Errorf("bdd: %s: %v\n", cmdName, err)
				return ExitOther
			}
		}
		if err := arr.Close(); err != nil {
			s.Errorf("bdd: %s: %v\n", cmdName, err)
			return ExitOther
		}
		return ExitSuccess
	}

	for _, r := range summaries {
		fmt.Fprintf(s.Stdout, "%s\t%s\t%s\tprime=%s enabled=%t protected=%t rev=%d\n",
			r.Key, r.Kind, r.Title, r.Prime, r.Enabled, r.Protected, r.Revision)
	}
	return ExitSuccess
}
