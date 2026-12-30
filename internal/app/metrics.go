package app

import (
	"context"
	"sort"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/cost"
	"github.com/blissfulcat/coveo-online-assessment/internal/metrics"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

const (
	metricsPopulation = "CloudWatch daily storage metrics (billing-oriented)"

	reasonNoLastModified = "CloudWatch does not report object modification times; use --source live or inventory"
	reasonNoClassCounts  = "CloudWatch does not report per-class object counts; use --source live or inventory"
	reasonCountFiltered  = "CloudWatch object counts cover all storage classes and cannot be filtered by --storage-class; use --source live or inventory"
	reasonNoMetrics      = "no CloudWatch storage metrics found for this bucket (it may be new or empty, or metrics are not yet published); use --source live for exact values"
)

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
	inputs := make([]cost.BucketInput, len(usages))
	for i, u := range usages {
		inputs[i] = cost.FromMetricsUsage(u, o.StorageClasses)
	}
	if err := attachCosts(ctx, d.Cost, &report, inputs); err != nil {
		return model.Report{}, err
	}
	return report, nil
}

func metricsBucket(u metrics.Usage, o config.Options) model.BucketReport {
	b := newBucketReport(u.Bucket, metricsPopulation, u.Problems)
	b.LastModified = model.Unavailable[time.Time](reasonNoLastModified)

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
