package app

import (
	"context"
	"fmt"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/cost"
	"github.com/blissfulcat/coveo-online-assessment/internal/inventory"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
)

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
			inputs[i] = cost.FromClassUsage(r.Bucket.Name, r.Bucket.Region, false, firstProblem(r.Problems, "inventory unavailable"), nil, nil)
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
	b := newBucketReport(r.Bucket, population, r.Problems)
	if !r.HasData {
		markBucketFailed(&b, firstProblem(r.Problems, "no compatible S3 Inventory report available"))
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
		reason := firstProblem(r.Problems, "inventory read incomplete")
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
