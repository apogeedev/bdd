package cli

import (
	"fmt"
)

// Policy declares the execution policy an invocation runs under. The zero
// value is the local profile: the bdd binary's unchanged behavior, with
// flag/environment discovery for the workspace and actor, upward workspace
// walking, and hooks.yaml firing per its config gate.
//
// The delegated profile is for an embedding application that drives the bdd
// command surface on behalf of a remote or otherwise untrusted agent over
// its own transport. The embedding caller — not the argument vector and not
// the process environment — decides which workspace is touched and which
// actor is recorded, and the invocation never starts a child process: hooks
// are structurally disabled. The policy stays internal to this package and
// is carried on GlobalFlags so every handler and helper consults it without
// new plumbing; the public runner package and the per-command capability
// denials that complete the security boundary arrive separately.
type Policy struct {
	// Delegated enables the delegated execution profile.
	Delegated bool
}

// delegatedWorkspaceSource is the WorkspaceSource value reported by
// `bdd status` for a delegated invocation: the workspace came from the
// embedding caller rather than a flag, the environment, or the cwd.
const delegatedWorkspaceSource = "runner"

// applyPolicy resolves global.Workspace/Actor/WorkspaceSource under the
// invocation's policy, given the embedding caller's authoritative
// workspace and actor (meaningful only under the delegated profile).
//
// The local profile is unchanged: ResolveWorkspace's flag -> BDD_WORKSPACE
// -> cwd precedence applies and the actor falls through its own chain (see
// GlobalFlags.ResolveActor).
//
// Under the delegated profile the authoritative values win: a caller-supplied
// --workspace/-C or --actor override is rejected as a usage error (auditable,
// rather than silently shadowed), the environment is never consulted, and an
// empty authoritative actor is rejected because the whole point of the
// profile is that the audit actor cannot be spoofed or inferred. Every
// rejection happens in Run before any database, filesystem, or process side
// effect.
func applyPolicy(global *GlobalFlags, authoritativeWorkspace, authoritativeActor string) error {
	if !global.Policy.Delegated {
		global.Workspace, global.WorkspaceSource = ResolveWorkspace(global.Workspace)
		return nil
	}

	if global.Workspace != "" {
		return fmt.Errorf("bdd: --workspace/-C cannot override the workspace fixed by the embedding caller in delegated mode")
	}
	if global.Actor != "" {
		return fmt.Errorf("bdd: --actor cannot override the actor fixed by the embedding caller in delegated mode")
	}
	if authoritativeActor == "" {
		return fmt.Errorf("bdd: delegated mode requires the embedding caller to supply an actor")
	}

	global.Workspace = authoritativeWorkspace
	global.WorkspaceSource = delegatedWorkspaceSource
	global.Actor = authoritativeActor
	return nil
}
