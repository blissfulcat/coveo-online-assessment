package app

import (
	"context"
	"fmt"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/cost"
	"github.com/blissfulcat/coveo-online-assessment/internal/live"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
)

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

func liveBucket(r live.Result, o config.Options) model.BucketReport {
	population := "live object listing (current objects, delete markers excluded)"
	if o.Versions == config.VersionsAll {
		population = "live object version listing (all versions, delete markers excluded)"
	}
	b := newBucketReport(r.Bucket, population, r.Problems)
	if !r.HasData {
		markBucketFailed(&b, firstProblem(r.Problems, "live object listing failed"))
		return b
	}

	b.AsOf = model.Some(r.ScannedAt)
	if r.Partial {
		reason := firstProblem(r.Problems, "scan incomplete")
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
