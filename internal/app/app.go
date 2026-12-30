// Package app orchestrates discovery, a data source and reporting.
package app

import (
	"context"
	"fmt"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/cost"
	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/inventory"
	"github.com/blissfulcat/coveo-online-assessment/internal/live"
	"github.com/blissfulcat/coveo-online-assessment/internal/metrics"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
)

// BucketDiscoverer lists the buckets to analyse.
type BucketDiscoverer interface {
	Discover(ctx context.Context, o config.Options) (discovery.Result, error)
}

// MetricsCollector reads CloudWatch storage metrics.
type MetricsCollector interface {
	Collect(ctx context.Context, buckets []discovery.Bucket) ([]metrics.Usage, []model.Issue)
}

// CostEstimator estimates monthly storage costs for buckets.
type CostEstimator interface {
	Estimate(ctx context.Context, inputs []cost.BucketInput) cost.Result
}

// LiveScanner lists S3 objects directly.
type LiveScanner interface {
	Scan(ctx context.Context, buckets []discovery.Bucket, opts live.Options) []live.Result
}

// InventoryReader reads existing S3 Inventory reports.
type InventoryReader interface {
	Read(ctx context.Context, buckets []discovery.Bucket, opts inventory.Options) []inventory.Result
}

// Deps are the collaborators Run needs; tests substitute fakes.
type Deps struct {
	Discoverer BucketDiscoverer
	Metrics    MetricsCollector
	Inventory  InventoryReader
	Live       LiveScanner
	Cost       CostEstimator
	Now        func() time.Time
}

const reasonNoCost = "cost estimator not configured"

// Run executes the analysis for the selected source.
func Run(ctx context.Context, o config.Options, d Deps) (model.Report, error) {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	switch o.Source {
	case config.SourceMetrics:
		return runMetrics(ctx, o, d, now().UTC())
	case config.SourceInventory:
		return runInventory(ctx, o, d, now().UTC())
	case config.SourceLive:
		return runLive(ctx, o, d, now().UTC())
	default:
		return model.Report{}, fmt.Errorf("--source %s is not implemented yet", o.Source)
	}
}

func newBucketReport(b discovery.Bucket, population string, problems []string) model.BucketReport {
	out := model.BucketReport{
		Name:           b.Name,
		Region:         b.Region,
		BucketType:     string(b.Type),
		Population:     population,
		EstMonthlyCost: model.Unavailable[float64](reasonNoCost),
		Status:         model.StatusOK,
		Issues:         append([]string(nil), problems...),
	}
	if b.CreatedAt.IsZero() {
		out.CreatedAt = model.Unavailable[time.Time]("S3 did not report a creation date")
	} else {
		out.CreatedAt = model.Some(b.CreatedAt)
	}
	return out
}

func markBucketFailed(b *model.BucketReport, reason string) {
	b.Status = model.StatusFailed
	b.ObjectCount = model.Unavailable[int64](reason)
	b.SizeBytes = model.Unavailable[int64](reason)
	b.LastModified = model.Unavailable[time.Time](reason)
	b.AsOf = model.Unavailable[time.Time](reason)
}

func firstProblem(problems []string, fallback string) string {
	if len(problems) > 0 {
		return problems[0]
	}
	return fallback
}

func attachCosts(ctx context.Context, estimator CostEstimator, report *model.Report, inputs []cost.BucketInput) error {
	if estimator == nil {
		return nil
	}
	costRes := estimator.Estimate(ctx, inputs)
	if err := ctx.Err(); err != nil {
		return err
	}
	if costRes.Currency != "" {
		report.Currency = costRes.Currency
	}
	report.Issues = append(report.Issues, costRes.Issues...)
	report.Notes = append(report.Notes, costRes.Notes...)
	for i := range report.Buckets {
		if i >= len(costRes.Buckets) {
			break
		}
		cr := costRes.Buckets[i]
		report.Buckets[i].EstMonthlyCost = cr.EstMonthlyCost
		if len(cr.Issues) > 0 {
			report.Buckets[i].Issues = append(report.Buckets[i].Issues, cr.Issues...)
			if report.Buckets[i].Status == model.StatusOK {
				report.Buckets[i].Status = model.StatusPartial
			}
		}
	}
	return nil
}

func selection(o config.Options) model.Selection {
	s := model.Selection{
		BucketPattern: o.BucketPattern,
		Prefix:        o.Prefix,
		Regions:       o.Regions,
		Versions:      string(o.Versions),
	}
	for _, c := range o.StorageClasses {
		s.StorageClasses = append(s.StorageClasses, string(c))
	}
	return s
}
