package cli

import (
	"os"
	"os/exec"
	"os/user"
	"strings"
)

// ResolveActor resolves the actor recorded against mutations for this
// invocation. Under the delegated policy the embedding caller's actor is
// authoritative and returned verbatim: the environment, git, and OS-user
// discovery are never consulted, and Run has already rejected an empty
// authoritative actor before dispatch, so this cannot return "" for a
// delegated invocation. Otherwise the fixed local precedence applies: an
// explicit --actor flag, then BDD_ACTOR, then `git config user.name`, then
// the OS username. The local chain returns "" if every source is empty or
// unavailable; callers that require a non-empty actor must check for that
// themselves.
func (g GlobalFlags) ResolveActor() string {
	if g.Policy.Delegated {
		return g.Actor
	}
	return resolveLocalActor(g.Actor)
}

// resolveLocalActor resolves the actor for the local profile, following
// the fixed precedence: an explicit --actor flag, then BDD_ACTOR, then
// `git config user.name`, then the OS username. It returns "" if every
// source is empty or unavailable; callers that require a non-empty actor
// must check for that themselves.
func resolveLocalActor(flagActor string) string {
	if flagActor != "" {
		return flagActor
	}
	if v := os.Getenv("BDD_ACTOR"); v != "" {
		return v
	}
	if v := gitUserName(); v != "" {
		return v
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return ""
}

// gitUserName reads `git config user.name`, returning "" if git is
// unavailable, unconfigured, or fails for any other reason.
func gitUserName() string {
	out, err := exec.Command("git", "config", "user.name").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
