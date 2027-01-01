package config

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"

	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
	"github.com/blissfulcat/coveo-online-assessment/internal/units"
)

func TestParseDefaults(t *testing.T) {
	o, err := Parse(nil, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if o.Source != SourceMetrics || o.Format != FormatTable || o.Versions != VersionsCurrent ||
		o.Unit != units.Auto || o.Concurrency != DefaultConcurrency || o.GroupByRegion || o.Verbose {
		t.Errorf("unexpected defaults: %+v", o)
	}
}

func TestParseValid(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		check func(t *testing.T, o Options)
	}{
		{"live with prefix", []string{"--source=live", "--prefix=logs/2024"}, func(t *testing.T, o Options) {
			if o.Source != SourceLive || o.Prefix != "logs/2024" {
				t.Errorf("got %+v", o)
			}
		}},
		{"s3 url with trailing glob", []string{"--source", "live", "--bucket", "s3://my-*/Folder/Sub/log*"}, func(t *testing.T, o Options) {
			if o.BucketPattern != "my-*" || o.Prefix != "Folder/Sub/log" {
				t.Errorf("got bucket %q prefix %q", o.BucketPattern, o.Prefix)
			}
		}},
		{"s3 url bucket only", []string{"--bucket", "s3://mybucket"}, func(t *testing.T, o Options) {
			if o.BucketPattern != "mybucket" || o.Prefix != "" {
				t.Errorf("got bucket %q prefix %q", o.BucketPattern, o.Prefix)
			}
		}},
		{"classes repeated, csv and deduped", []string{"--storage-class", "ia,rr", "--storage-class", "STANDARD_IA"}, func(t *testing.T, o Options) {
			want := []storageclass.Class{storageclass.StandardIA, storageclass.ReducedRedundancy}
			if len(o.StorageClasses) != 2 || o.StorageClasses[0] != want[0] || o.StorageClasses[1] != want[1] {
				t.Errorf("got %v", o.StorageClasses)
			}
		}},
		{"regions", []string{"--region", "us-east-1,EU-West-1", "--region", "us-east-1"}, func(t *testing.T, o Options) {
			if len(o.Regions) != 2 || o.Regions[0] != "us-east-1" || o.Regions[1] != "eu-west-1" {
				t.Errorf("got %v", o.Regions)
			}
		}},
		{"unit and format case-insensitive", []string{"--unit", "GiB", "--format", "JSON", "--group-by-region"}, func(t *testing.T, o Options) {
			if o.Unit != units.GiB || o.Format != FormatJSON || !o.GroupByRegion {
				t.Errorf("got %+v", o)
			}
		}},
		{"inventory all versions", []string{"--source", "inventory", "--versions", "all"}, func(t *testing.T, o Options) {
			if o.Versions != VersionsAll {
				t.Errorf("got %+v", o)
			}
		}},
		{"version short-circuits validation", []string{"--version", "--source", "bogus"}, func(t *testing.T, o Options) {
			if !o.ShowVersion {
				t.Errorf("got %+v", o)
			}
		}},
		{"verbose flag", []string{"--verbose"}, func(t *testing.T, o Options) {
			if !o.Verbose {
				t.Errorf("got %+v", o)
			}
		}},
		{"csv shorthand flag", []string{"--csv"}, func(t *testing.T, o Options) {
			if o.Format != FormatCSV {
				t.Errorf("got %+v", o)
			}
		}},
		{"format csv", []string{"--format", "csv"}, func(t *testing.T, o Options) {
			if o.Format != FormatCSV {
				t.Errorf("got %+v", o)
			}
		}},
		{"csv flag matching format csv", []string{"--csv", "--format", "csv"}, func(t *testing.T, o Options) {
			if o.Format != FormatCSV {
				t.Errorf("got %+v", o)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, err := Parse(tt.args, &bytes.Buffer{})
			if err != nil {
				t.Fatalf("Parse(%v): %v", tt.args, err)
			}
			tt.check(t, o)
		})
	}
}

func TestParseInvalid(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantMsg string
	}{
		{"unknown source", []string{"--source", "magic"}, "--source"},
		{"unknown format", []string{"--format", "xml"}, "--format"},
		{"csv with format json", []string{"--csv", "--format", "json"}, "--csv cannot be combined"},
		{"csv with format table", []string{"--csv", "--format", "table"}, "--csv cannot be combined"},
		{"unknown unit", []string{"--unit", "furlongs"}, "unknown unit"},
		{"unknown class", []string{"--storage-class", "cold"}, "unknown storage class"},
		{"bad region", []string{"--region", "mars"}, "valid AWS region"},
		{"bad versions", []string{"--versions", "some"}, "--versions"},
		{"concurrency zero", []string{"--concurrency", "0"}, "out of range"},
		{"concurrency too high", []string{"--concurrency", "1000"}, "out of range"},
		{"metrics with prefix", []string{"--prefix", "logs/"}, "--source inventory or --source live"},
		{"metrics with s3 prefix", []string{"--bucket", "s3://b/logs/"}, "not available with --source metrics"},
		{"metrics with all versions", []string{"--versions", "all"}, "include noncurrent versions"},
		{"prefix in both places", []string{"--source", "live", "--bucket", "s3://b/a", "--prefix", "b"}, "not both"},
		{"mid-prefix glob", []string{"--source", "live", "--prefix", "a*b"}, "only a trailing *"},
		{"bad bucket glob", []string{"--bucket", "[abc"}, "not a valid glob"},
		{"empty s3 bucket", []string{"--bucket", "s3:///x"}, "no bucket name"},
		{"positional arg", []string{"my-bucket"}, "unexpected argument"},
		{"unknown flag", []string{"--nope"}, "flag provided but not defined"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(tt.args, &bytes.Buffer{})
			if err == nil {
				t.Fatalf("Parse(%v) succeeded, want error containing %q", tt.args, tt.wantMsg)
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("error %q does not contain %q", err, tt.wantMsg)
			}
		})
	}
}

func TestParseReportsAllProblems(t *testing.T) {
	_, err := Parse([]string{"--unit", "x", "--format", "y"}, &bytes.Buffer{})
	var ve *ValidationError
	if !errors.As(err, &ve) || len(ve.Problems) != 2 {
		t.Fatalf("want ValidationError with 2 problems, got %v", err)
	}
}

func TestParseHelp(t *testing.T) {
	var out bytes.Buffer
	_, err := Parse([]string{"-h"}, &out)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("want ErrHelp, got %v", err)
	}
	for _, want := range []string{"Usage:", "--source", "--storage-class", "Sources:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help missing %q:\n%s", want, out.String())
		}
	}
}

func TestMatchBucket(t *testing.T) {
	tests := []struct {
		pattern, name string
		want          bool
	}{
		{"", "anything", true},
		{"logs-*", "logs-prod", true},
		{"logs-*", "app-logs", false},
		{"data-?", "data-1", true},
		{"data-?", "data-12", false},
		{"exact", "exact", true},
	}
	for _, tt := range tests {
		if got := (Options{BucketPattern: tt.pattern}).MatchBucket(tt.name); got != tt.want {
			t.Errorf("MatchBucket(%q, %q) = %v, want %v", tt.pattern, tt.name, got, tt.want)
		}
	}
}
