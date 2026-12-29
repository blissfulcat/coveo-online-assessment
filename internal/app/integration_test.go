//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/render"
)

func integrationOptions(t *testing.T, source config.Source) config.Options {
	t.Helper()
	if os.Getenv("S3STAT_INTEGRATION_TEST") != "1" {
		t.Skip("set S3STAT_INTEGRATION_TEST=1 to run opt-in read-only AWS integration tests")
	}
	opts := config.Options{
		Source:        source,
		BucketPattern: os.Getenv("S3STAT_TEST_BUCKET"),
		Profile:       os.Getenv("S3STAT_TEST_PROFILE"),
		Concurrency:   config.DefaultConcurrency,
		Versions:      config.VersionsCurrent,
		Format:        config.FormatJSON,
	}
	if reg := os.Getenv("S3STAT_TEST_REGION"); reg != "" {
		opts.Regions = []string{reg}
	}
	return opts
}

func runIntegrationJSON(t *testing.T, opts config.Options) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	deps, err := NewAWSDeps(ctx, opts, "integration-test")
	if err != nil {
		t.Fatalf("NewAWSDeps: %v", err)
	}
	report, err := Run(ctx, opts, deps)
	if err != nil {
		t.Fatalf("Run(%s): %v", opts.Source, err)
	}
	if report.Source != string(opts.Source) || report.GeneratedAt.IsZero() {
		t.Fatalf("invalid report header: source=%q generated_at=%v", report.Source, report.GeneratedAt)
	}
	var buf bytes.Buffer
	if err := render.JSON(&buf, report); err != nil {
		t.Fatalf("render.JSON: %v", err)
	}
	if !json.Valid(buf.Bytes()) {
		t.Fatalf("invalid JSON output:\n%s", buf.String())
	}
	t.Logf("source=%s buckets=%d complete=%v issues=%d", report.Source, len(report.Buckets), report.Complete(), len(report.Issues))
	for _, b := range report.Buckets {
		t.Logf("  bucket=%s region=%s status=%s objects=%+v size=%+v last_mod=%+v cost=%+v",
			b.Name, b.Region, b.Status, b.ObjectCount, b.SizeBytes, b.LastModified, b.EstMonthlyCost)
	}
}

func TestIntegrationMetrics(t *testing.T) {
	runIntegrationJSON(t, integrationOptions(t, config.SourceMetrics))
}

func TestIntegrationLive(t *testing.T) {
	runIntegrationJSON(t, integrationOptions(t, config.SourceLive))
}

func TestIntegrationInventory(t *testing.T) {
	opts := integrationOptions(t, config.SourceInventory)
	if os.Getenv("S3STAT_TEST_INVENTORY") != "1" {
		t.Skip("set S3STAT_TEST_INVENTORY=1 to run read-only S3 Inventory integration test")
	}
	runIntegrationJSON(t, opts)
}
