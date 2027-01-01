package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/app"
	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/cost"
	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/inventory"
	"github.com/blissfulcat/coveo-online-assessment/internal/live"
	"github.com/blissfulcat/coveo-online-assessment/internal/metrics"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
)

type fakeDiscoverer struct {
	res discovery.Result
	err error
}

func (f fakeDiscoverer) Discover(context.Context, config.Options) (discovery.Result, error) {
	return f.res, f.err
}

type fakeMetrics struct{ usages []metrics.Usage }

func (f fakeMetrics) Collect(context.Context, []discovery.Bucket) ([]metrics.Usage, []model.Issue) {
	return f.usages, nil
}

type fakeCost struct{ amount float64 }

func (f fakeCost) Estimate(_ context.Context, inputs []cost.BucketInput) cost.Result {
	res := cost.Result{Currency: "USD", Buckets: make([]cost.BucketResult, len(inputs))}
	for i := range inputs {
		res.Buckets[i] = cost.BucketResult{EstMonthlyCost: model.Some(f.amount)}
	}
	return res
}

type fakeLive struct{ results []live.Result }

func (f fakeLive) Scan(context.Context, []discovery.Bucket, live.Options) []live.Result {
	return f.results
}

type fakeInv struct{ results []inventory.Result }

func (f fakeInv) Read(context.Context, []discovery.Bucket, inventory.Options) []inventory.Result {
	return f.results
}

func stubDeps(t *testing.T, d app.Deps, err error) {
	t.Helper()
	orig := newDeps
	newDeps = func(context.Context, config.Options, string) (app.Deps, error) { return d, err }
	t.Cleanup(func() { newDeps = orig })
}

func healthyDeps() app.Deps {
	b := discovery.Bucket{Name: "demo", Region: "us-east-1", Type: discovery.GeneralPurpose, CreatedAt: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}
	count := int64(3)
	return app.Deps{
		Discoverer: fakeDiscoverer{res: discovery.Result{Buckets: []discovery.Bucket{b}}},
		Metrics: fakeMetrics{usages: []metrics.Usage{{
			Bucket: b, ObjectCount: &count, HasSize: true, AsOf: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC),
			Components: []metrics.Component{{StorageType: "StandardStorage", Class: "STANDARD", Bytes: 2048}},
		}}},
		Cost: fakeCost{amount: 0.01},
		Live: fakeLive{results: []live.Result{{
			Bucket: b, ObjectCount: 3, SizeBytes: 2048, HasData: true,
			LastModified: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC),
			ScannedAt:    time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC),
		}}},
		Inventory: fakeInv{results: []inventory.Result{{
			Bucket: b, ObjectCount: 3, SizeBytes: 2048, HasData: true,
			HasSize: true, HasLastModified: true, HasStorageClass: true,
			LastModified:      time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC),
			ManifestCreatedAt: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC),
		}}},
	}
}

// partialDeps returns a bucket that has no CloudWatch metrics yet.
func partialDeps() app.Deps {
	d := healthyDeps()
	b := discovery.Bucket{Name: "demo", Region: "us-east-1", Type: discovery.GeneralPurpose}
	d.Metrics = fakeMetrics{usages: []metrics.Usage{{Bucket: b}}}
	return d
}

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		deps       *app.Deps
		depsErr    error
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "version", args: []string{"--version"}, wantCode: exitOK, wantStdout: "s3stat dev"},
		{name: "help", args: []string{"--help"}, wantCode: exitOK, wantStdout: "Usage:"},
		{name: "bad flag value", args: []string{"--source", "x"}, wantCode: exitUsage, wantStderr: "--source"},
		{name: "credentials error", depsErr: errors.New("no usable AWS credentials"), wantCode: exitFailure, wantStderr: "no usable AWS credentials"},
		{name: "inventory source", args: []string{"--source", "inventory"}, deps: ptr(healthyDeps()), wantCode: exitOK, wantStdout: "demo"},
		{name: "live source", args: []string{"--source", "live"}, deps: ptr(healthyDeps()), wantCode: exitOK, wantStdout: "demo"},
		{name: "csv flag", args: []string{"--csv"}, deps: ptr(healthyDeps()), wantCode: exitOK, wantStdout: "bucket,region,"},
		{name: "complete result", deps: ptr(healthyDeps()), wantCode: exitOK, wantStdout: "demo"},
		{name: "partial result exits non-zero but still prints", deps: ptr(partialDeps()), wantCode: exitFailure, wantStdout: "demo", wantStderr: "incomplete"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.deps != nil || tt.depsErr != nil {
				d := app.Deps{}
				if tt.deps != nil {
					d = *tt.deps
				}
				stubDeps(t, d, tt.depsErr)
			}
			var stdout, stderr bytes.Buffer
			if code := run(tt.args, &stdout, &stderr); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d\nstderr: %s", code, tt.wantCode, stderr.String())
			}
			if !strings.Contains(stdout.String(), tt.wantStdout) {
				t.Errorf("stdout %q missing %q", stdout.String(), tt.wantStdout)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr %q missing %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestRunJSONKeepsStdoutValidWhenIncomplete(t *testing.T) {
	stubDeps(t, partialDeps(), nil)
	var stdout, stderr bytes.Buffer
	code := run([]string{"--format", "json"}, &stdout, &stderr)
	if code != exitFailure {
		t.Errorf("exit code = %d, want %d", code, exitFailure)
	}
	if !strings.Contains(stderr.String(), "warning: bucket demo") {
		t.Errorf("stderr should explain the gap: %s", stderr.String())
	}
	if !json.Valid(stdout.Bytes()) {
		t.Fatalf("stdout is not valid JSON: %s", stdout.String())
	}
	if strings.Contains(stdout.String(), "warning") {
		t.Error("diagnostics must not leak into stdout")
	}
}

func TestRunCSVKeepsStdoutValidWhenIncomplete(t *testing.T) {
	stubDeps(t, partialDeps(), nil)
	var stdout, stderr bytes.Buffer
	code := run([]string{"--format", "csv"}, &stdout, &stderr)
	if code != exitFailure {
		t.Errorf("exit code = %d, want %d", code, exitFailure)
	}
	if !strings.Contains(stderr.String(), "warning: bucket demo") {
		t.Errorf("stderr should explain the gap: %s", stderr.String())
	}
	rows, err := csv.NewReader(&stdout).ReadAll()
	if err != nil {
		t.Fatalf("stdout is not valid CSV: %v\n%s", err, stdout.String())
	}
	if len(rows) != 2 || rows[1][0] != "demo" || rows[1][5] != "" {
		t.Errorf("unexpected CSV rows: %v", rows)
	}
	if strings.Contains(stdout.String(), "warning") {
		t.Error("diagnostics must not leak into stdout")
	}
}

func TestRunVerboseNotes(t *testing.T) {
	d := healthyDeps()
	d.Discoverer = fakeDiscoverer{res: discovery.Result{
		Buckets: []discovery.Bucket{{Name: "demo", Region: "us-east-1", Type: discovery.GeneralPurpose}},
		Notes:   []string{"dir discovery note"},
	}}
	stubDeps(t, d, nil)

	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("default exit = %d, stderr: %s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "Note:") || !strings.Contains(stdout.String(), "--verbose") {
		t.Errorf("default output should hide notes and hint --verbose:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--verbose"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("verbose exit = %d, stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Note: dir discovery note") {
		t.Errorf("verbose output should show notes:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--format", "json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("json exit = %d, stderr: %s", code, stderr.String())
	}
	var decoded struct {
		Notes []string `json:"notes"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout.String())
	}
	if len(decoded.Notes) == 0 {
		t.Errorf("JSON output should still include notes regardless of --verbose: %s", stdout.String())
	}
}

func ptr[T any](v T) *T { return &v }
