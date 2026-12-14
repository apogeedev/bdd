# The embedded runner (`github.com/apogeedev/bdd/cli`) and delegated mode

`github.com/apogeedev/bdd/cli` is a supported, semver-bound Go package that
exposes the bdd command surface as an embeddable runner. An application that
orchestrates remote or otherwise untrusted agents can drive the full CLI —
the same parsing, handlers, rendering, JSON shapes, and exit codes as the
`bdd` binary — without spawning a process and without reimplementing any of
it.

```go
import (
    "context"

    "github.com/apogeedev/bdd/cli"
)

r := cli.Runner{
    Workspace: workspaceDir, // the caller-authoritative workspace
    Actor:     "agent-7",    // the caller-authoritative audit actor
    Stdin:     requestBody,  // feeds --stdin variants and `attachment add <card> -`
    Stdout:    &responseBody,
    Profile:   cli.ProfileDelegated,
}

code := r.Run(ctx, []string{"show", "bdd-a1b", "--json"})
// code is one of the five Exit* constants; responseBody carries exactly
// what the binary would have printed.
```

`cmd/bdd` drives the same internal dispatch this runner wraps, so the
binary and the embedded runner share one code path and cannot drift. The
binary's stamped version/commit strings are private to `cmd/bdd` (they flow
through an internal entry point); an embedded runner's `bdd version`
reports "dev (unspecified)".

## The guarantee

In `ProfileDelegated`, a runner invocation may read and mutate
**bdd-managed data in the caller-selected workspace** — the `.bdd/`
databases and attachment sidecar beneath `Runner.Workspace` — but it starts
**no child process** and touches **no caller-selected host path**:

- The workspace and the audit actor come from the embedding caller. A
  `--workspace`/`-C` or `--actor` flag anywhere in the argument vector —
  before or after the subcommand, in either `--flag value` or `--flag=value`
  form — is rejected as a usage error rather than silently shadowed, and
  `BDD_WORKSPACE`, `BDD_ACTOR`, `BDD_NO_HOOKS`, and every other ambient
  environment variable are never consulted. The workspace is opened at the
  exact `<workspace>/.bdd/bdd.sqlite`; there is no upward directory walk.
- Hooks are structurally disabled. A delegated invocation never reads
  `hooks.yaml` for execution and never launches a hook command, regardless
  of the `hooks.enabled` config key, `--no-hooks`, or the environment — and
  it cannot arm hooks for a later local invocation, because
  `config set hooks.enabled` and `config unset hooks.enabled` are denied
  (see the deny table).
- Actor resolution never runs `git` or consults the OS user; the runner
  requires the embedding caller's actor and uses it verbatim.
- Every host-path-taking command, flag, and argument mode is denied before
  any database, filesystem, environment, or process side effect occurs.
  The full table is below.

Everything else works: delegated mode may create, read, update, note,
label, close, reopen, defer, delete, and attach cards; read and write
memories and runes; list, search, and report status; and manage workspace
configuration. Inline text, `--stdin` variants, and attachment bytes
through the runner's own stdin/stdout are the supported transports.

### Deny table

| Command or option | Delegated behavior | Reason |
| --- | --- | --- |
| `init [path]` | Denied | Creates bdd data under a caller-selected host path; prepare the workspace locally before delegating. |
| `snapshot [--output <path>]` | Denied (flag and command) | Writes the database backup to a caller-selected host path (the workspace root by default); back up the workspace with the embedding application's own tooling. |
| `restore <path> --force` | Denied | Replaces the workspace database from a caller-selected host snapshot path. |
| `attachment save <uuid> <path>` | Denied | Writes attachment bytes to a caller-selected host path; `attachment show <uuid> --data` streams the bytes to the runner's stdout instead. |
| `create --description-file / --reproduce-file / --design-file / --acceptance-file` | Denied (flags) | Each reads a caller-selected host file; pass the text inline (`--description`, `--reproduce`, `--design`, `--acceptance`) or via `--stdin`. |
| `rune set --body-file <path>` | Denied (flag) | Reads a caller-selected host file; pass the text inline with `--body`. |
| `attachment add <card> <path>` | Allowed only when `<path>` is exactly `-` | Any other path reads a caller-selected host file. With `-`, the bytes come from the runner's stdin (`--filename` required), never from the filesystem. |
| `config set hooks.enabled ...` / `config unset hooks.enabled` | Denied | Arming hook process execution would let a later local invocation run the hook commands in `hooks.yaml`. The threat is not this invocation (hooks are structurally off here) but the next local one. |

Explicitly allowed, because they mutate bdd-managed data without crossing
the host boundary: `status --upgrade`, `delete --force`, every inline text
flag (including `--worktree`, which is stored as card metadata and never
opened), every `--stdin` variant, `attachment show --data`, and every read
command. Human-form `show` renders the stored worktree string verbatim
under the delegated profile: no presence annotation is appended and no
filesystem metadata lookup is performed for it, because the stored value
names a checkout on the embedding caller's host rather than on the machine
running the runner.

Every denial is a usage error (exit code `2`) with a diagnostic naming the
denied command or flag, emitted before the handler runs — stdout stays
empty and nothing is written.

### Fail-closed classification

The deny table is enforced by a single classification map beside the
command tree (`internal/cli`), consulted both at runtime and by CI audit
tests. A command or flag that is not in the map is denied at runtime as
*unclassified* and fails the audit tests until it is classified — so a
future file-taking command or flag cannot silently become reachable in
delegated mode, and a future `os/exec` import anywhere in the CLI cannot
silently reopen a child-process path. Every command must classify exactly
its registered flag set, including commands denied outright (their flags
are classified as denied, with a reason each), so a flag added to a denied
command still fails CI until it is classified. The same applies to config
keys bdd itself declares: every `ConfigKey*` constant has an explicit
delegated-mode disposition, while arbitrary unrecognized keys stay allowed
(they are inert rows).

## What stays the embedding application's responsibility

The guarantee is scoped to bdd's own surface. The embedding application
remains responsible for:

- **Bounded readers and writers.** bdd reads `Runner.Stdin` to completion
  (attachment upload, `--stdin` bodies) and writes results to
  `Runner.Stdout`/`Stderr`; wrap them to enforce size limits.
- **Deadlines and cancellation.** Pass a `context.Context` and honor its
  cancellation; bdd threads it to its database operations.
- **Concurrency limits.** Serialize or bound concurrent `Run` calls per
  workspace the way you would bound concurrent bdd processes.
- **Transport authentication** and any network/RPC layer in front of the
  runner. bdd implements no transport.
- **Card-level authorization.** Delegated mode decides *how* an invocation
  may run, never *which cards* an agent may touch; workspace-level access
  is all or nothing.
- **Treating bdd content as data, not instructions.** Card text, notes,
  memories, and rune bodies are untrusted input to your application; do
  not execute them.

For defense in depth, run the embedding process under an OS sandbox as
well; the profile complements, not replaces, platform sandboxing.

## API notes

- The zero value of `Profile` is `ProfileLocal`: a caller who forgets the
  field gets the binary's familiar behavior in their own process. The
  restricted profile is the one you opt into, and `ProfileDelegated`
  validates its required `Workspace` and `Actor` up front, returning the
  usage exit code if either is empty.
- Nil streams never fall back to the process's own standard streams:
  `Stdin` defaults to an empty reader; `Stdout` and `Stderr` default to
  `io.Discard`.
- `Run` returns one of the five documented exit codes (`ExitSuccess`,
  `ExitOther`, `ExitUsage`, `ExitNotFound`, `ExitConflict`) and emits the
  same stdout, stderr, and JSON as the binary, so a transport can relay
  results without translating them.

See [`docs/policy.md`](policy.md) for the semver contract covering this
package.
