// Command s3stat reports storage statistics and estimated cost for S3 buckets.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
)

// Populated at build time via -ldflags (see .goreleaser.yaml and Makefile).
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// Process exit codes.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	opts, err := config.Parse(args, stdout)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return exitOK
	case err != nil:
		_, _ = fmt.Fprintf(stderr, "s3stat: %v\nTry 's3stat --help' for usage.\n", err)
		return exitUsage
	}

	if opts.ShowVersion {
		_, _ = fmt.Fprintf(stdout, "s3stat %s (commit %s, built %s)\n", version, commit, date)
		return exitOK
	}

	_, _ = fmt.Fprintln(stderr, "s3stat: options are valid, but analysis is not implemented yet")
	return exitFailure
}
