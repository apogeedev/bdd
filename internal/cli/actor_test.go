package cli

import "testing"

func TestResolveActorFlagWins(t *testing.T) {
	t.Setenv("BDD_ACTOR", "env-actor")
	if got := resolveLocalActor("flag-actor"); got != "flag-actor" {
		t.Fatalf("resolveLocalActor() = %q, want %q", got, "flag-actor")
	}
}

func TestResolveActorEnvFallback(t *testing.T) {
	t.Setenv("BDD_ACTOR", "env-actor")
	if got := resolveLocalActor(""); got != "env-actor" {
		t.Fatalf("resolveLocalActor() = %q, want %q", got, "env-actor")
	}
}

func TestResolveActorDelegatedIsVerbatim(t *testing.T) {
	t.Setenv("BDD_ACTOR", "env-actor")
	g := GlobalFlags{Policy: Policy{Delegated: true}, Actor: "runner-actor"}
	if got := g.ResolveActor(); got != "runner-actor" {
		t.Fatalf("ResolveActor() = %q, want %q", got, "runner-actor")
	}
}

func TestResolveActorLocalMethodMatchesChain(t *testing.T) {
	t.Setenv("BDD_ACTOR", "env-actor")
	g := GlobalFlags{Actor: ""}
	if got := g.ResolveActor(); got != "env-actor" {
		t.Fatalf("ResolveActor() = %q, want %q", got, "env-actor")
	}
	g = GlobalFlags{Actor: "flag-actor"}
	if got := g.ResolveActor(); got != "flag-actor" {
		t.Fatalf("ResolveActor() = %q, want %q", got, "flag-actor")
	}
}
