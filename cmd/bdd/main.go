// Command bdd is a thin, fast, non-interactive CLI over the bdd library.
package main

import (
	"context"
	"os"

	"github.com/apogeedev/bdd/internal/cli"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run implements the CLI entry point through the internal dispatch
// (internal/cli.Run) that the public embedding facade
// (github.com/apogeedev/bdd/cli.Runner) also wraps, so the binary and an
// embedded runner share one code path and their parsing, handlers,
// rendering, JSON, and exit codes cannot drift. The stamped version/commit
// flow through this internal entry point, keeping them private to the
// binary and the public facade bounded to the embedder contract.
func run(args []string, stdout, stderr *os.File) int {
	return cli.Run(context.Background(), cli.RunOptions{
		Args:    args,
		Stdin:   os.Stdin,
		Stdout:  stdout,
		Stderr:  stderr,
		Version: version,
		Commit:  commit,
	})
}
