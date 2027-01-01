// Command s3stat reports storage statistics and estimated cost for S3 buckets.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/blissfulcat/coveo-online-assessment/internal/app"
	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
	"github.com/blissfulcat/coveo-online-assessment/internal/render"
)

// Populated at build time via -ldflags (see .github/goreleaser.yaml and Makefile).
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// Process exit codes.
const (
	exitOK      = 0
	exitFailure = 1 // failure, or results that are incomplete
	exitUsage   = 2
)

// newDeps builds the AWS-backed dependencies; tests replace it.
var newDeps = app.NewAWSDeps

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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	deps, err := newDeps(ctx, opts, version)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "s3stat: %v\n", err)
		return exitFailure
	}
	report, err := app.Run(ctx, opts, deps)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "s3stat: %v\n", err)
		return exitFailure
	}

	switch opts.Format {
	case config.FormatJSON:
		err = render.JSON(stdout, report)
	case config.FormatCSV:
		err = render.CSV(stdout, report, render.CSVOptions{Unit: opts.Unit, GroupByRegion: opts.GroupByRegion})
	default:
		err = render.Table(stdout, report, render.TableOptions{Unit: opts.Unit, GroupByRegion: opts.GroupByRegion, HideNotes: !opts.Verbose})
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "s3stat: writing output: %v\n", err)
		return exitFailure
	}

	if !report.Complete() {
		diagnostics(stderr, report, opts.Format)
		return exitFailure
	}
	return exitOK
}

// diagnostics explains an incomplete result on stderr, keeping stdout clean.
func diagnostics(w io.Writer, r model.Report, format config.Format) {
	if format == config.FormatJSON || format == config.FormatCSV {
		for _, is := range r.Issues {
			_, _ = fmt.Fprintf(w, "s3stat: warning: %s: %s\n", is.Scope, is.Message)
		}
		for _, b := range r.Buckets {
			for _, is := range b.Issues {
				_, _ = fmt.Fprintf(w, "s3stat: warning: bucket %s: %s\n", b.Name, is)
			}
		}
		if format == config.FormatJSON {
			_, _ = fmt.Fprintln(w, "s3stat: result is incomplete (see \"complete\" and each bucket's \"status\" in the JSON output)")
		} else {
			_, _ = fmt.Fprintln(w, "s3stat: result is incomplete (see the \"status\" column in the CSV output)")
		}
		return
	}
	_, _ = fmt.Fprintln(w, "s3stat: result is incomplete (see the STATUS column and the notes below the table)")
}
