// Package config parses command-line flags into validated Options.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
	"github.com/blissfulcat/coveo-online-assessment/internal/units"
)

// Source selects where object statistics come from.
type Source string

// Supported sources.
const (
	SourceMetrics   Source = "metrics"   // CloudWatch daily storage metrics (fast, billing-oriented)
	SourceInventory Source = "inventory" // existing S3 Inventory reports
	SourceLive      Source = "live"      // direct ListObjectsV2 / ListObjectVersions scan
)

// Format selects the output rendering.
type Format string

// Supported output formats.
const (
	FormatTable Format = "table"
	FormatJSON  Format = "json"
	FormatCSV   Format = "csv"
)

// VersionScope selects which object versions are counted.
type VersionScope string

// Supported version scopes.
const (
	VersionsCurrent VersionScope = "current"
	VersionsAll     VersionScope = "all"
)

// Concurrency bounds.
const (
	DefaultConcurrency = 16
	MaxConcurrency     = 256
)

// Options is the validated configuration for one invocation.
type Options struct {
	Source         Source
	Unit           units.Unit
	BucketPattern  string // glob over bucket names; empty matches all
	Prefix         string // literal key prefix; empty means whole bucket
	StorageClasses []storageclass.Class
	GroupByRegion  bool
	Format         Format
	Profile        string
	Regions        []string // empty means all enabled regions
	Concurrency    int
	Versions       VersionScope
	Verbose        bool
	ShowVersion    bool
}

// MatchBucket reports whether name satisfies the bucket filter.
func (o Options) MatchBucket(name string) bool {
	if o.BucketPattern == "" {
		return true
	}
	ok, err := path.Match(o.BucketPattern, name)
	return err == nil && ok
}

// ValidationError lists every problem found with the supplied options.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	if len(e.Problems) == 1 {
		return e.Problems[0]
	}
	return "invalid options:\n  - " + strings.Join(e.Problems, "\n  - ")
}

var regionRe = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]+)+-\d+$`)

type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			*l = append(*l, part)
		}
	}
	return nil
}

// Parse reads args (without the program name) into Options. Help output is
// written to out and reported as flag.ErrHelp. Any other error is a usage error.
func Parse(args []string, out io.Writer) (Options, error) {
	var (
		source, unit, bucket, prefix, format, profile, versions string
		classes, regions                                        listFlag
		groupByRegion, csvOut, verbose, showVersion             bool
		concurrency                                             int
	)

	fs := flag.NewFlagSet("s3stat", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&source, "source", string(SourceMetrics), "data source: metrics (fast, CloudWatch), inventory (S3 Inventory) or live (list objects)")
	fs.StringVar(&unit, "unit", "auto", "size unit: auto, bytes, kB, MB, GB, TB (decimal) or KiB, MiB, GiB, TiB (binary)")
	fs.StringVar(&bucket, "bucket", "", "bucket name glob, or s3://bucket-glob/key-prefix[*]")
	fs.StringVar(&prefix, "prefix", "", "only count keys starting with this literal prefix (inventory and live sources)")
	fs.Var(&classes, "storage-class", "only count this storage class (std, ia, rr, glacier, ...); repeat or comma-separate")
	fs.BoolVar(&groupByRegion, "group-by-region", false, "group buckets by AWS region with per-region totals")
	fs.StringVar(&format, "format", string(FormatTable), "output format: table, json, or csv")
	fs.BoolVar(&csvOut, "csv", false, "shorthand for --format csv")
	fs.StringVar(&profile, "profile", "", "AWS shared-config profile to use")
	fs.Var(&regions, "region", "restrict to these regions; repeat or comma-separate (default: all enabled regions)")
	fs.IntVar(&concurrency, "concurrency", DefaultConcurrency, fmt.Sprintf("maximum concurrent AWS requests (1-%d)", MaxConcurrency))
	fs.StringVar(&versions, "versions", string(VersionsCurrent), "object versions to count: current or all (inventory and live sources)")
	fs.BoolVar(&verbose, "verbose", false, "show methodology, directory-bucket, and pricing notes below the table")
	fs.BoolVar(&showVersion, "version", false, "print version and exit")
	fs.Usage = func() {}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(fs, out)
		}
		return Options{}, err
	}
	if fs.NArg() > 0 {
		return Options{}, &ValidationError{Problems: []string{
			fmt.Sprintf("unexpected argument %q (use --bucket for filters)", fs.Arg(0)),
		}}
	}

	opts := Options{
		Source:        Source(strings.ToLower(source)),
		GroupByRegion: groupByRegion,
		Format:        Format(strings.ToLower(format)),
		Profile:       profile,
		Concurrency:   concurrency,
		Versions:      VersionScope(strings.ToLower(versions)),
		Verbose:       verbose,
		ShowVersion:   showVersion,
	}
	if showVersion {
		return opts, nil
	}

	var problems []string
	add := func(err error) {
		if err != nil {
			problems = append(problems, err.Error())
		}
	}

	var formatSet bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "format" {
			formatSet = true
		}
	})
	if csvOut {
		if formatSet && opts.Format != FormatCSV {
			add(fmt.Errorf("--csv cannot be combined with --format %s", opts.Format))
		} else {
			opts.Format = FormatCSV
		}
	}

	u, err := units.Parse(unit)
	add(err)
	opts.Unit = u

	opts.BucketPattern, opts.Prefix, err = parseTarget(bucket, prefix)
	add(err)

	seen := map[storageclass.Class]bool{}
	for _, raw := range classes {
		c, err := storageclass.Parse(raw)
		if err != nil {
			add(err)
			continue
		}
		if !seen[c] {
			seen[c] = true
			opts.StorageClasses = append(opts.StorageClasses, c)
		}
	}

	seenRegion := map[string]bool{}
	for _, r := range regions {
		r = strings.ToLower(r)
		if !regionRe.MatchString(r) {
			add(fmt.Errorf("--region %q is not a valid AWS region name (e.g. us-east-1)", r))
			continue
		}
		if !seenRegion[r] {
			seenRegion[r] = true
			opts.Regions = append(opts.Regions, r)
		}
	}

	problems = append(problems, opts.validateFields()...)
	if len(problems) > 0 {
		return Options{}, &ValidationError{Problems: problems}
	}
	return opts, nil
}

// validateFields checks enum values, ranges and cross-option compatibility.
func (o Options) validateFields() []string {
	var p []string
	switch o.Source {
	case SourceMetrics, SourceInventory, SourceLive:
	default:
		p = append(p, fmt.Sprintf("--source %q is not supported (use metrics, inventory or live)", o.Source))
	}
	switch o.Format {
	case FormatTable, FormatJSON, FormatCSV:
	default:
		p = append(p, fmt.Sprintf("--format %q is not supported (use table, json or csv)", o.Format))
	}
	switch o.Versions {
	case VersionsCurrent, VersionsAll:
	default:
		p = append(p, fmt.Sprintf("--versions %q is not supported (use current or all)", o.Versions))
	}
	if o.Concurrency < 1 || o.Concurrency > MaxConcurrency {
		p = append(p, fmt.Sprintf("--concurrency %d is out of range (1-%d)", o.Concurrency, MaxConcurrency))
	}

	if o.Source == SourceMetrics {
		if o.Prefix != "" {
			p = append(p, "--prefix and s3://bucket/prefix filters are not available with --source metrics "+
				"(CloudWatch metrics are per bucket); use --source inventory or --source live")
		}
		if o.Versions == VersionsAll {
			p = append(p, "--versions all is not available with --source metrics "+
				"(CloudWatch bytes are billing-oriented and already include noncurrent versions); "+
				"use --source inventory or --source live")
		}
	}
	return p
}

// parseTarget derives the bucket glob and literal key prefix from --bucket and --prefix.
func parseTarget(bucketArg, prefixArg string) (bucket, prefix string, err error) {
	bucket = bucketArg
	prefix = prefixArg
	if rest, ok := strings.CutPrefix(bucketArg, "s3://"); ok {
		var key string
		bucket, key, _ = strings.Cut(rest, "/")
		if key != "" {
			if prefixArg != "" {
				return "", "", errors.New("give the key prefix either in --bucket s3://bucket/prefix or in --prefix, not both")
			}
			prefix = key
		}
	}
	if bucketArg != "" && bucket == "" {
		return "", "", fmt.Errorf("--bucket %q has no bucket name", bucketArg)
	}
	if _, err := path.Match(bucket, ""); err != nil {
		return "", "", fmt.Errorf("--bucket %q is not a valid glob: %w", bucket, err)
	}
	prefix = strings.TrimSuffix(prefix, "*")
	if strings.ContainsAny(prefix, "*?[") {
		return "", "", fmt.Errorf("key prefix %q: only a trailing * is supported (prefixes match by 'starts with')", prefix)
	}
	return bucket, prefix, nil
}

func printUsage(fs *flag.FlagSet, w io.Writer) {
	_, _ = fmt.Fprint(w, `s3stat - S3 storage analysis: size, object counts, last-modified and estimated monthly cost.

Usage:
  s3stat [flags]

Sources:
  metrics    (default) CloudWatch daily storage metrics. Seconds, even for billions of
             objects, but values are daily and billing-oriented (they include
             noncurrent versions and incomplete multipart uploads).
  inventory  Existing S3 Inventory reports. Exact per-object data as of the report time.
  live       Lists objects directly. Exact but slow and billed per request on large buckets.

Flags:
`)
	fs.VisitAll(func(f *flag.Flag) {
		name, _ := flag.UnquoteUsage(f)
		head := "--" + f.Name
		if name != "" {
			head += " " + name
		}
		_, _ = fmt.Fprintf(w, "  %s\n        %s", head, f.Usage)
		if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" {
			_, _ = fmt.Fprintf(w, " (default %s)", f.DefValue)
		}
		_, _ = fmt.Fprintln(w)
	})
}
