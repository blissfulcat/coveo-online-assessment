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
	"github.com/blissfulcat/coveo-online-assessment/internal/inventory"
	"github.com/blissfulcat/coveo-online-assessment/internal/live"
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
	case config.SourceInventory:
		return runInventory(ctx, o, d, now().UTC())
	case config.SourceLive:
		return runLive(ctx, o, d, now().UTC())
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
	inputs := make([]cost.BucketInput, len(usages))
	for i, u := range usages {
		inputs[i] = cost.FromMetricsUsage(u, o.StorageClasses)
	}
	if err := attachCosts(ctx, d.Cost, &report, inputs); err != nil {
		return model.Report{}, err
	}
	return report, nil
}

func runLive(ctx context.Context, o config.Options, d Deps, now time.Time) (model.Report, error) {
	disc, err := d.Discoverer.Discover(ctx, o)
	if err != nil {
		return model.Report{}, err
	}
	if d.Live == nil {
		return model.Report{}, fmt.Errorf("live scanner is not configured")
	}
	results := d.Live.Scan(ctx, disc.Buckets, live.Options{
		Prefix:   o.Prefix,
		Classes:  o.StorageClasses,
		Versions: o.Versions,
	})
	if err := ctx.Err(); err != nil {
		return model.Report{}, err
	}

	report := model.Report{
		Source:      string(config.SourceLive),
		GeneratedAt: now,
		Currency:    "USD",
		Selection:   selection(o),
		Issues:      append([]model.Issue(nil), disc.Issues...),
		Notes: append([]string{
			"Live scans are non-snapshot-consistent: concurrent writes or deletes during scanning can affect totals.",
			"Multi-million-object live scans can be slow and incur S3 LIST request charges; use --source metrics or --source inventory when possible.",
			"Delete markers are excluded. SIZE shows object payload bytes; cost estimates include 128 KiB minimum billable size padding (IA/Glacier IR) and 40 KiB/object metadata overhead (Glacier/Deep Archive).",
		}, disc.Notes...),
	}
	inputs := make([]cost.BucketInput, len(results))
	for i, r := range results {
		report.Buckets = append(report.Buckets, liveBucket(r, o))
		var classUsage []cost.ClassUsage
		for _, cl := range r.Classes {
			classUsage = append(classUsage, cost.ClassUsage{
				Class:                cl.Class,
				ObjectCount:          cl.ObjectCount,
				SizeBytes:            cl.SizeBytes,
				MinSizeOverheadBytes: cl.MinSizeOverheadBytes,
			})
		}
		var unpriceable []string
		if r.Partial {
			unpriceable = append(unpriceable, r.Problems...)
		}
		reason := ""
		if !r.HasData && len(r.Problems) > 0 {
			reason = r.Problems[0]
		}
		inputs[i] = cost.FromClassUsage(r.Bucket.Name, r.Bucket.Region, r.HasData, reason, classUsage, unpriceable)
	}
	if err := attachCosts(ctx, d.Cost, &report, inputs); err != nil {
		return model.Report{}, err
	}
	return report, nil
}

func runInventory(ctx context.Context, o config.Options, d Deps, now time.Time) (model.Report, error) {
	disc, err := d.Discoverer.Discover(ctx, o)
	if err != nil {
		return model.Report{}, err
	}
	if d.Inventory == nil {
		return model.Report{}, fmt.Errorf("inventory reader is not configured")
	}
	results := d.Inventory.Read(ctx, disc.Buckets, inventory.Options{
		Prefix:   o.Prefix,
		Classes:  o.StorageClasses,
		Versions: o.Versions,
	})
	if err := ctx.Err(); err != nil {
		return model.Report{}, err
	}

	report := model.Report{
		Source:      string(config.SourceInventory),
		GeneratedAt: now,
		Currency:    "USD",
		Selection:   selection(o),
		Issues:      append([]model.Issue(nil), disc.Issues...),
		Notes: append([]string{
			"S3 Inventory reports are eventually consistent asynchronous snapshots (daily or weekly); see AS OF for each manifest's creation time.",
			"Only existing inventory configurations are read (never created or modified), with no silent fallback to a live scan. Delete markers are excluded.",
			"SIZE shows object payload bytes; cost estimates include 128 KiB minimum billable size padding (IA/Glacier IR) and 40 KiB/object metadata overhead (Glacier/Deep Archive).",
		}, disc.Notes...),
	}
	inputs := make([]cost.BucketInput, len(results))
	for i, r := range results {
		report.Buckets = append(report.Buckets, inventoryBucket(r, o))
		if !r.HasData {
			reason := "inventory unavailable"
			if len(r.Problems) > 0 {
				reason = r.Problems[0]
			}
			inputs[i] = cost.FromClassUsage(r.Bucket.Name, r.Bucket.Region, false, reason, nil, nil)
			continue
		}
		if !r.HasSize {
			inputs[i] = cost.FromClassUsage(r.Bucket.Name, r.Bucket.Region, false, "inventory report omits the optional Size field", nil, nil)
			continue
		}
		if !r.HasStorageClass {
			inputs[i] = cost.FromClassUsage(r.Bucket.Name, r.Bucket.Region, false, "inventory report omits the optional StorageClass field", nil, nil)
			continue
		}
		var classUsage []cost.ClassUsage
		for _, cl := range r.Classes {
			classUsage = append(classUsage, cost.ClassUsage{
				Class:                cl.Class,
				ObjectCount:          cl.ObjectCount,
				SizeBytes:            cl.SizeBytes,
				MinSizeOverheadBytes: cl.MinSizeOverheadBytes,
			})
		}
		var unpriceable []string
		if r.Partial {
			unpriceable = append(unpriceable, r.Problems...)
		}
		inputs[i] = cost.FromClassUsage(r.Bucket.Name, r.Bucket.Region, true, "", classUsage, unpriceable)
	}
	if err := attachCosts(ctx, d.Cost, &report, inputs); err != nil {
		return model.Report{}, err
	}
	return report, nil
}

func inventoryBucket(r inventory.Result, o config.Options) model.BucketReport {
	population := "S3 Inventory report (current objects, delete markers excluded)"
	if o.Versions == config.VersionsAll {
		population = "S3 Inventory report (all versions, delete markers excluded)"
	}
	b := model.BucketReport{
		Name:           r.Bucket.Name,
		Region:         r.Bucket.Region,
		BucketType:     string(r.Bucket.Type),
		Population:     population,
		EstMonthlyCost: model.Unavailable[float64](reasonNoCost),
		Status:         model.StatusOK,
		Issues:         append([]string(nil), r.Problems...),
	}
	if r.Bucket.CreatedAt.IsZero() {
		b.CreatedAt = model.Unavailable[time.Time]("S3 did not report a creation date")
	} else {
		b.CreatedAt = model.Some(r.Bucket.CreatedAt)
	}
	if !r.HasData {
		reason := "no compatible S3 Inventory report available"
		if len(r.Problems) > 0 {
			reason = r.Problems[0]
		}
		b.Status = model.StatusFailed
		b.ObjectCount = model.Unavailable[int64](reason)
		b.SizeBytes = model.Unavailable[int64](reason)
		b.LastModified = model.Unavailable[time.Time](reason)
		b.AsOf = model.Unavailable[time.Time](reason)
		return b
	}

	if r.ManifestCreatedAt.IsZero() {
		b.AsOf = model.Unavailable[time.Time]("manifest creation timestamp missing")
	} else {
		b.AsOf = model.Some(r.ManifestCreatedAt)
	}
	if r.Partial || !r.HasSize || !r.HasLastModified || !r.HasStorageClass || len(r.Problems) > 0 {
		b.Status = model.StatusPartial
	}
	if r.Partial {
		reason := "inventory read incomplete"
		if len(r.Problems) > 0 {
			reason = r.Problems[0]
		}
		b.ObjectCount = model.Optional[int64]{Value: r.ObjectCount, Available: true, Partial: true, Reason: reason}
		if !r.HasSize {
			b.SizeBytes = model.Unavailable[int64]("inventory report omits the optional Size field")
		} else {
			b.SizeBytes = model.Optional[int64]{Value: r.SizeBytes, Available: true, Partial: true, Reason: reason}
		}
		if !r.HasLastModified {
			b.LastModified = model.Unavailable[time.Time]("inventory report omits the optional LastModifiedDate field")
		} else if r.LastModified.IsZero() {
			b.LastModified = model.Unavailable[time.Time](reason)
		} else {
			b.LastModified = model.Optional[time.Time]{Value: r.LastModified, Available: true, Partial: true, Reason: reason}
		}
	} else {
		b.ObjectCount = model.Some(r.ObjectCount)
		if !r.HasSize {
			b.SizeBytes = model.Unavailable[int64]("inventory report omits the optional Size field")
		} else {
			b.SizeBytes = model.Some(r.SizeBytes)
		}
		if !r.HasLastModified {
			b.LastModified = model.Unavailable[time.Time]("inventory report omits the optional LastModifiedDate field")
		} else if r.LastModified.IsZero() {
			b.LastModified = model.Unavailable[time.Time]("no matching objects")
		} else {
			b.LastModified = model.Some(r.LastModified)
		}
	}
	if r.HasStorageClass {
		for _, cl := range r.Classes {
			cs := model.ClassStat{
				Class:       string(cl.Class),
				ObjectCount: model.Some(cl.ObjectCount),
			}
			if r.HasSize {
				cs.SizeBytes = model.Some(cl.SizeBytes)
			} else {
				cs.SizeBytes = model.Unavailable[int64]("inventory report omits the optional Size field")
			}
			b.Classes = append(b.Classes, cs)
		}
	}
	return b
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

func liveBucket(r live.Result, o config.Options) model.BucketReport {
	population := "live object listing (current objects, delete markers excluded)"
	if o.Versions == config.VersionsAll {
		population = "live object version listing (all versions, delete markers excluded)"
	}
	b := model.BucketReport{
		Name:           r.Bucket.Name,
		Region:         r.Bucket.Region,
		BucketType:     string(r.Bucket.Type),
		Population:     population,
		EstMonthlyCost: model.Unavailable[float64](reasonNoCost),
		Status:         model.StatusOK,
		Issues:         append([]string(nil), r.Problems...),
	}
	if r.Bucket.CreatedAt.IsZero() {
		b.CreatedAt = model.Unavailable[time.Time]("S3 did not report a creation date")
	} else {
		b.CreatedAt = model.Some(r.Bucket.CreatedAt)
	}
	if !r.HasData {
		reason := "live object listing failed"
		if len(r.Problems) > 0 {
			reason = r.Problems[0]
		}
		b.Status = model.StatusFailed
		b.ObjectCount = model.Unavailable[int64](reason)
		b.SizeBytes = model.Unavailable[int64](reason)
		b.LastModified = model.Unavailable[time.Time](reason)
		b.AsOf = model.Unavailable[time.Time](reason)
		return b
	}

	b.AsOf = model.Some(r.ScannedAt)
	if r.Partial {
		reason := "scan incomplete"
		if len(r.Problems) > 0 {
			reason = r.Problems[0]
		}
		b.Status = model.StatusPartial
		b.ObjectCount = model.Optional[int64]{Value: r.ObjectCount, Available: true, Partial: true, Reason: reason}
		b.SizeBytes = model.Optional[int64]{Value: r.SizeBytes, Available: true, Partial: true, Reason: reason}
		if r.LastModified.IsZero() {
			b.LastModified = model.Unavailable[time.Time](reason)
		} else {
			b.LastModified = model.Optional[time.Time]{Value: r.LastModified, Available: true, Partial: true, Reason: reason}
		}
	} else {
		b.ObjectCount = model.Some(r.ObjectCount)
		b.SizeBytes = model.Some(r.SizeBytes)
		if r.LastModified.IsZero() {
			b.LastModified = model.Unavailable[time.Time]("no matching objects")
		} else {
			b.LastModified = model.Some(r.LastModified)
		}
	}
	for _, cl := range r.Classes {
		b.Classes = append(b.Classes, model.ClassStat{
			Class:       string(cl.Class),
			ObjectCount: model.Some(cl.ObjectCount),
			SizeBytes:   model.Some(cl.SizeBytes),
		})
	}
	return b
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
