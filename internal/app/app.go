// Package app orchestrates discovery, a data source and reporting.
package app

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/cost"
	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/metrics"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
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

// Deps are the collaborators Run needs; tests substitute fakes.
type Deps struct {
	Discoverer BucketDiscoverer
	Metrics    MetricsCollector
	Cost       CostEstimator
	Now        func() time.Time
}

const (
	metricsPopulation = "CloudWatch daily storage metrics (billing-oriented)"

	reasonNoLastModified = "CloudWatch does not report object modification times; use --source live or inventory"
	reasonNoClassCounts  = "CloudWatch does not report per-class object counts; use --source live or inventory"
	reasonCountFiltered  = "CloudWatch object counts cover all storage classes and cannot be filtered by --storage-class; use --source live or inventory"
	reasonNoMetrics      = "no CloudWatch storage metrics found for this bucket (it may be new or empty, or metrics are not yet published); use --source live for exact values"
	reasonNoCost         = "cost estimator not configured"
)

// Run executes the analysis for the selected source.
func Run(ctx context.Context, o config.Options, d Deps) (model.Report, error) {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	switch o.Source {
	case config.SourceMetrics:
		return runMetrics(ctx, o, d, now().UTC())
	default:
		return model.Report{}, fmt.Errorf("--source %s is not implemented yet", o.Source)
	}
}

func runMetrics(ctx context.Context, o config.Options, d Deps, now time.Time) (model.Report, error) {
	disc, err := d.Discoverer.Discover(ctx, o)
	if err != nil {
		return model.Report{}, err
	}
	usages, issues := d.Metrics.Collect(ctx, disc.Buckets)
	if err := ctx.Err(); err != nil {
		return model.Report{}, err
	}

	report := model.Report{
		Source:      string(config.SourceMetrics),
		GeneratedAt: now,
		Currency:    "USD",
		Selection:   selection(o),
		Issues:      append(append([]model.Issue(nil), disc.Issues...), issues...),
		Notes: append([]string{
			"CloudWatch values are updated daily and are billing-oriented: object counts and sizes can include " +
				"noncurrent versions, delete markers and incomplete multipart uploads, so they are not the current-file count or payload size.",
			"Sizes show stored object data only; storage overhead AWS adds for billing (per-object metadata, minimum-size padding) is excluded.",
		}, disc.Notes...),
	}
	for _, u := range usages {
		report.Buckets = append(report.Buckets, metricsBucket(u, o))
	}
	if d.Cost != nil {
		inputs := make([]cost.BucketInput, len(usages))
		for i, u := range usages {
			inputs[i] = cost.FromMetricsUsage(u, o.StorageClasses)
		}
		costRes := d.Cost.Estimate(ctx, inputs)
		if err := ctx.Err(); err != nil {
			return model.Report{}, err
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
	}
	return report, nil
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

func metricsBucket(u metrics.Usage, o config.Options) model.BucketReport {
	b := model.BucketReport{
		Name:           u.Bucket.Name,
		Region:         u.Bucket.Region,
		BucketType:     string(u.Bucket.Type),
		Population:     metricsPopulation,
		LastModified:   model.Unavailable[time.Time](reasonNoLastModified),
		EstMonthlyCost: model.Unavailable[float64](reasonNoCost),
		Status:         model.StatusOK,
		Issues:         append([]string(nil), u.Problems...),
	}
	if u.Bucket.CreatedAt.IsZero() {
		b.CreatedAt = model.Unavailable[time.Time]("S3 did not report a creation date")
	} else {
		b.CreatedAt = model.Some(u.Bucket.CreatedAt)
	}

	if !u.HasSize {
		reason := reasonNoMetrics
		if len(u.Problems) > 0 {
			reason = u.Problems[0]
			b.Status = model.StatusFailed
		} else {
			b.Status = model.StatusPartial
			b.Issues = append(b.Issues, reasonNoMetrics)
		}
		b.SizeBytes = model.Unavailable[int64](reason)
		b.ObjectCount = model.Unavailable[int64](reason)
		b.AsOf = model.Unavailable[time.Time](reason)
		return b
	}

	b.SizeBytes = model.Some(u.DataBytes(o.StorageClasses))
	b.AsOf = model.Some(u.AsOf)
	switch {
	case len(o.StorageClasses) > 0:
		b.ObjectCount = model.Unavailable[int64](reasonCountFiltered)
	case u.ObjectCount != nil:
		b.ObjectCount = model.Some(*u.ObjectCount)
	default:
		b.ObjectCount = model.Unavailable[int64]("no CloudWatch object-count data point found")
		b.Status = model.StatusPartial
		b.Issues = append(b.Issues, "no CloudWatch object-count data point found")
	}
	if len(u.Problems) > 0 {
		b.Status = model.StatusPartial
	}

	perClass := u.DataByClass(o.StorageClasses)
	classes := make([]string, 0, len(perClass))
	for c := range perClass {
		classes = append(classes, string(c))
	}
	sort.Strings(classes)
	for _, c := range classes {
		b.Classes = append(b.Classes, model.ClassStat{
			Class:       c,
			ObjectCount: model.Unavailable[int64](reasonNoClassCounts),
			SizeBytes:   model.Some(perClass[storageclass.Class(c)]),
		})
	}
	return b
}
