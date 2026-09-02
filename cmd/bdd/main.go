// Command bdd is a thin, fast, non-interactive CLI over the bdd library.
package main

import (
	"context"
	"os"

	"github.com/viq111/bdd/cli"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run implements the CLI entry point through the same public runner the
// embedding API exposes (github.com/viq111/bdd/cli), in its default local
// profile: the binary and an embedded runner share one code path, so their
// parsing, handlers, rendering, JSON, and exit codes cannot drift. The
// stamped version/commit flow through the runner's version fields and are
// reported by `bdd version` exactly as before.
func run(args []string, stdout, stderr *os.File) int {
	return cli.Runner{
		Stdin:   os.Stdin,
		Stdout:  stdout,
		Stderr:  stderr,
		Profile: cli.ProfileLocal,
		Version: version,
		Commit:  commit,
	}.Run(context.Background(), args)
}
