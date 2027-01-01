package render

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/model"
	"github.com/blissfulcat/coveo-online-assessment/internal/units"
)

var update = flag.Bool("update", false, "rewrite golden files")

func sampleReport() model.Report {
	created := time.Date(2022, 3, 1, 10, 0, 0, 0, time.UTC)
	asOf := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	return model.Report{
		Source:      "metrics",
		GeneratedAt: time.Date(2026, 12, 24, 21, 0, 0, 0, time.UTC),
		Currency:    "USD",
		Selection:   model.Selection{Versions: "current"},
		Notes:       []string{"CloudWatch values are daily and billing-oriented; they include noncurrent versions."},
		Buckets: []model.BucketReport{
			{
				Name: "zeta-logs", Region: "us-west-2", CreatedAt: model.Some(created),
				ObjectCount: model.Some(int64(1234567)), SizeBytes: model.Some(int64(7_300_000_000)),
				LastModified: model.Unavailable[time.Time]("not provided by CloudWatch metrics; use --source live or inventory"),
				AsOf:         model.Some(asOf), EstMonthlyCost: model.Some(0.17), Status: model.StatusOK,
				Classes: []model.ClassStat{
					{Class: "STANDARD", ObjectCount: model.Unavailable[int64]("per-class counts need --source live or inventory"), SizeBytes: model.Some(int64(5_000_000_000))},
					{Class: "STANDARD_IA", ObjectCount: model.Unavailable[int64]("per-class counts need --source live or inventory"), SizeBytes: model.Some(int64(2_300_000_000))},
				},
			},
			{
				Name: "alpha-data", Region: "eu-west-1", CreatedAt: model.Some(created),
				ObjectCount: model.Some(int64(0)), SizeBytes: model.Some(int64(0)),
				LastModified: model.Unavailable[time.Time]("not provided by CloudWatch metrics; use --source live or inventory"),
				AsOf:         model.Some(asOf), EstMonthlyCost: model.Some(0.0), Status: model.StatusOK,
			},
			{
				Name: "locked-bucket", Region: "us-west-2", CreatedAt: model.Some(created),
				ObjectCount:    model.Unavailable[int64]("no CloudWatch data point in the last 3 days"),
				SizeBytes:      model.Unavailable[int64]("no CloudWatch data point in the last 3 days"),
				LastModified:   model.Unavailable[time.Time]("not provided by CloudWatch metrics; use --source live or inventory"),
				AsOf:           model.Unavailable[time.Time]("no data point"),
				EstMonthlyCost: model.Unavailable[float64]("size unavailable"),
				Status:         model.StatusFailed, Issues: []string{"cloudwatch:GetMetricData denied"},
			},
		},
		Issues: []model.Issue{{Scope: "region:ap-south-1", Message: "AccessDenied listing buckets; coverage is incomplete"}},
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path) //nolint:gosec // test golden file path is controlled by tests
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	norm := func(b []byte) string { return strings.ReplaceAll(string(b), "\r\n", "\n") }
	if norm(got) != norm(want) {
		t.Errorf("output differs from %s (run with -update to accept)\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

func TestTableGolden(t *testing.T) {
	tests := []struct {
		name string
		opts TableOptions
	}{
		{"table_flat.golden", TableOptions{Unit: units.Auto}},
		{"table_grouped_gib.golden", TableOptions{Unit: units.GiB, GroupByRegion: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := Table(&buf, sampleReport(), tt.opts); err != nil {
				t.Fatal(err)
			}
			golden(t, tt.name, buf.Bytes())
		})
	}
}

func TestTableHideNotes(t *testing.T) {
	var buf bytes.Buffer
	if err := Table(&buf, sampleReport(), TableOptions{Unit: units.Auto, HideNotes: true}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, "Note:") {
		t.Errorf("expected Note: lines hidden, got:\n%s", out)
	}
	if !strings.Contains(out, "(1 note hidden; use --verbose to show)") {
		t.Errorf("expected hidden-notes hint, got:\n%s", out)
	}
	if !strings.Contains(out, "Issue (") || !strings.Contains(out, "[1]") {
		t.Errorf("issues and cell footnotes must remain visible:\n%s", out)
	}
}

func TestTableNeverShowsUnavailableAsZero(t *testing.T) {
	var buf bytes.Buffer
	if err := Table(&buf, sampleReport(), TableOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.HasPrefix(line, "locked-bucket") && !strings.Contains(line, "n/a") {
			t.Errorf("unavailable bucket row lacks n/a: %q", line)
		}
	}
}

func TestJSONGoldenAndValid(t *testing.T) {
	var buf bytes.Buffer
	if err := JSON(&buf, sampleReport()); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(buf.Bytes()) {
		t.Fatalf("invalid JSON:\n%s", buf.String())
	}
	golden(t, "report.golden.json", buf.Bytes())

	var decoded map[string]any
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["complete"] != false || decoded["schema_version"] != float64(1) {
		t.Errorf("complete/schema_version wrong: %v %v", decoded["complete"], decoded["schema_version"])
	}
}

func TestJSONEmptyReport(t *testing.T) {
	var buf bytes.Buffer
	if err := JSON(&buf, model.Report{Source: "live"}); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if b, ok := decoded["buckets"].([]any); !ok || len(b) != 0 {
		t.Errorf("buckets should be an empty array, got %v", decoded["buckets"])
	}
}

func TestGroupDigits(t *testing.T) {
	for in, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -1234: "-1,234"} {
		if got := groupDigits(in); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", in, got, want)
		}
	}
}
