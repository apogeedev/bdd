// Package cli exposes an embeddable runner for the bdd command surface.
//
// An application that orchestrates remote or otherwise untrusted agents can
// drive the full bdd CLI — the same parsing, handlers, rendering, JSON
// shapes, and exit codes as the bdd binary — without reimplementing any of
// it and without spawning a process:
//
//	r := cli.Runner{
//		Workspace: workspaceDir,
//		Actor:     "agent-7",
//		Stdin:     requestBody,
//		Stdout:    &responseBody,
//		Profile:   cli.ProfileDelegated,
//	}
//	code := r.Run(ctx, []string{"show", "bdd-a1b", "--json"})
//
// Two profiles are available:
//
//   - ProfileLocal (the zero value) is the bdd binary's behavior: flag and
//     environment discovery for the workspace and actor, upward workspace
//     walking, and hooks.yaml firing per its config gate. cmd/bdd runs this
//     profile, so the binary and an embedded local runner share one code
//     path.
//
//   - ProfileDelegated is the restricted execution profile for driving bdd
//     on behalf of an untrusted agent. The embedding caller — not the
//     argument vector and not the process environment — fixes the workspace
//     and the audit actor, and the invocation is guaranteed to start no
//     child process and to touch no caller-selected host path. It may read
//     and mutate bdd-managed data (the workspace's .bdd databases) and
//     transport bytes through the runner's stdin and stdout. See
//     docs/delegated-runner.md for the precise guarantee and the full deny
//     table.
//
// ProfileDelegated requires a non-empty Workspace and Actor; Run returns
// the usage exit code otherwise. A caller who forgets to set Profile gets
// the familiar local behavior, not a silently restricted runner — the
// restricted profile is the one you opt into, and its required fields are
// validated up front.
//
// Nil streams never fall back to the process's own standard streams: Stdin
// defaults to an empty reader, Stdout and Stderr to io.Discard. The return
// value is one of the five exit codes the CLI documents, so a transport can
// relay results without translating them.
//
// The embedding application remains responsible for everything bdd cannot
// see: bounded readers and writers, deadlines and context cancellation,
// concurrency limits, transport authentication, card-level authorization,
// and treating bdd content as data rather than instructions.
package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/viq111/bdd/internal/cli"
)

// Profile selects the execution policy for a Runner (see the package
// documentation). The zero value is ProfileLocal.
type Profile int

const (
	// ProfileLocal is the bdd binary's unchanged behavior: flag and
	// environment discovery, upward workspace walking, and hooks.
	ProfileLocal Profile = iota

	// ProfileDelegated is the restricted execution profile: authoritative
	// workspace and actor, no child processes, no caller-selected host
	// paths, and a fail-closed classification of the command surface.
	ProfileDelegated
)

// The five exit codes a bdd command returns, shared with the bdd binary's
// CLI contract.
const (
	// ExitSuccess indicates the command completed as requested.
	ExitSuccess = cli.ExitSuccess
	// ExitOther indicates a failure that does not fit the more specific
	// buckets below (I/O errors, an unexpected schema state, and the like).
	ExitOther = cli.ExitOther
	// ExitUsage indicates a usage or validation error: bad flags, missing
	// required fields, malformed arguments, and every delegated-mode
	// denial.
	ExitUsage = cli.ExitUsage
	// ExitNotFound indicates the requested card, note, memory, rune, or
	// database does not exist.
	ExitNotFound = cli.ExitNotFound
	// ExitConflict indicates a conflicting or invalid lifecycle operation:
	// an illegal state transition, a claim on an already-claimed card, a
	// cycle, or a create-only operation that already exists.
	ExitConflict = cli.ExitConflict
)

// Runner runs the bdd command surface in-process.
type Runner struct {
	// Workspace is where bdd operates. Under ProfileDelegated it is the
	// authoritative workspace the embedding caller fixes for the
	// invocation: arguments and environment cannot override it, and
	// resolution never walks upward from it. Under ProfileLocal it is
	// ignored in favor of the usual --workspace/-C / BDD_WORKSPACE / cwd
	// precedence.
	Workspace string

	// Actor is the actor recorded against mutations. Under
	// ProfileDelegated it is authoritative: arguments and environment
	// cannot override it and no ambient identity (git, OS user) is
	// consulted. Under ProfileLocal it is ignored in favor of the usual
	// --actor / BDD_ACTOR discovery chain.
	Actor string

	// Stdin is the reader every stdin-based input reads from (--stdin
	// variants and `attachment add <card> -`). Nil means an empty reader,
	// never the process's os.Stdin.
	Stdin io.Reader

	// Stdout and Stderr receive the CLI's output under the same contract
	// as the binary. Nil means io.Discard, never the process's own
	// standard streams.
	Stdout, Stderr io.Writer

	// Profile selects the execution policy (see the package
	// documentation). The zero value is ProfileLocal.
	Profile Profile

	// Version and Commit are reported by the `bdd version` fast path.
	// They exist so cmd/bdd can keep its stamped version/commit flowing
	// through the same runner the embedding API uses; an embedding caller
	// normally leaves them empty, which reports "dev (unspecified)".
	Version, Commit string
}

// Run executes one bdd invocation and returns its exit code (one of the
// five Exit* constants). It never returns an error: every failure is
// reported on the runner's stderr and reflected in the exit code, exactly
// like the binary. ctx is threaded to the command handlers and their
// database operations, so cancelling it cancels the invocation.
func (r Runner) Run(ctx context.Context, args []string) int {
	stdin := r.Stdin
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	stdout := r.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := r.Stderr
	if stderr == nil {
		stderr = io.Discard
	}

	opts := cli.RunOptions{
		Args:      args,
		Stdin:     stdin,
		Stdout:    stdout,
		Stderr:    stderr,
		Version:   r.versionOrDefault(),
		Commit:    r.commitOrDefault(),
		Workspace: r.Workspace,
		Actor:     r.Actor,
	}
	if r.Profile == ProfileDelegated {
		// The delegated profile's required fields are validated up front,
		// before the internal dispatch: a runner that cannot say whose
		// workspace it is touching and who is mutating it must not run at
		// all.
		if r.Workspace == "" {
			fmt.Fprintln(stderr, "bdd: delegated mode requires the embedding caller to supply a non-empty workspace")
			return ExitUsage
		}
		if r.Actor == "" {
			fmt.Fprintln(stderr, "bdd: delegated mode requires the embedding caller to supply an actor")
			return ExitUsage
		}
		opts.Policy = cli.Policy{Delegated: true}
	}
	return cli.Run(ctx, opts)
}

func (r Runner) versionOrDefault() string {
	if r.Version == "" {
		return "dev"
	}
	return r.Version
}

func (r Runner) commitOrDefault() string {
	if r.Commit == "" {
		return "unspecified"
	}
	return r.Commit
}
