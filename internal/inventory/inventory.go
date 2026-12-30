// Package inventory reads existing AWS S3 Inventory reports (CSV/GZIP, Parquet,
// and ORC). It never creates or modifies inventory configurations and never
// silently falls back to a live object scan.
package inventory

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

const (
	maxManifestBytes = 64 << 20 // 64 MiB safety bound for manifest.json
	maxFileBytes     = 2 << 30  // 2 GiB safety bound per inventory data file
)

// S3API is the subset of the S3 client used for reading S3 Inventory reports.
type S3API interface {
	ListBucketInventoryConfigurations(ctx context.Context, in *s3.ListBucketInventoryConfigurationsInput, optFns ...func(*s3.Options)) (*s3.ListBucketInventoryConfigurationsOutput, error)
	ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, optFns ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
	GetObject(ctx context.Context, in *s3.GetObjectInput, optFns ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	HeadBucket(ctx context.Context, in *s3.HeadBucketInput, optFns ...func(*s3.Options)) (*s3.HeadBucketOutput, error)
}

// Options configures an S3 Inventory read.
type Options struct {
	Prefix   string
	Classes  []storageclass.Class
	Versions config.VersionScope
}

// ClassStat holds aggregated object statistics for one storage class.
type ClassStat struct {
	Class                storageclass.Class
	ObjectCount          int64
	SizeBytes            int64
	MinSizeOverheadBytes int64
	LastModified         time.Time
}

// Result is the outcome of reading S3 Inventory for one bucket.
type Result struct {
	Bucket            discovery.Bucket
	ConfigID          string
	Format            string
	ManifestCreatedAt time.Time
	ObjectCount       int64
	SizeBytes         int64
	LastModified      time.Time
	Classes           []ClassStat
	HasData           bool
	Partial           bool
	HasSize           bool
	HasLastModified   bool
	HasStorageClass   bool
	Problems          []string
}

// Reader discovers and parses existing S3 Inventory reports concurrently.
type Reader struct {
	ClientFor     func(region string) S3API
	DefaultRegion string
	Concurrency   int
}

// Read locates compatible inventory reports for each bucket and returns one
// Result per bucket in input order.
func (r Reader) Read(ctx context.Context, buckets []discovery.Bucket, opts Options) []Result {
	results := make([]Result, len(buckets))
	limit := max(1, r.Concurrency)
	sem := make(chan struct{}, limit)

	regionCache := &regionResolver{
		client:  r.ClientFor(r.DefaultRegion),
		regions: make(map[string]string, len(buckets)),
	}
	for _, b := range buckets {
		if b.Region != "" {
			regionCache.regions[b.Name] = b.Region
		}
	}

	var wg sync.WaitGroup
	for i, b := range buckets {
		wg.Add(1)
		go func(i int, b discovery.Bucket) {
			defer wg.Done()
			results[i] = r.readBucket(ctx, sem, regionCache, b, opts)
		}(i, b)
	}
	wg.Wait()
	return results
}

func (r Reader) readBucket(ctx context.Context, sem chan struct{}, regionCache *regionResolver, b discovery.Bucket, opts Options) Result {
	res := Result{Bucket: b}
	if b.Region == "" {
		res.Problems = append(res.Problems, "bucket region is unknown, so its S3 Inventory configurations cannot be listed")
		return res
	}

	srcClient := r.ClientFor(b.Region)
	configs, err := listInventoryConfigs(ctx, sem, srcClient, b.Name)
	if err != nil {
		res.Problems = append(res.Problems, fmt.Sprintf("listing S3 Inventory configurations failed: %v", err))
		return res
	}

	chosen, reasons := selectConfig(configs, opts)
	if chosen == nil {
		if len(reasons) == 0 {
			res.Problems = append(res.Problems, "no enabled S3 Inventory configuration found for this bucket")
		} else {
			res.Problems = append(res.Problems, "no compatible S3 Inventory configuration found: "+strings.Join(reasons, "; "))
		}
		return res
	}

	dest := chosen.Destination.S3BucketDestination
	destBucket := bucketFromARN(aws.ToString(dest.Bucket))
	if destBucket == "" {
		res.Problems = append(res.Problems, fmt.Sprintf("inventory config %q has an unparseable destination bucket %q", aws.ToString(chosen.Id), aws.ToString(dest.Bucket)))
		return res
	}

	destRegion, err := regionCache.resolve(ctx, sem, destBucket)
	if err != nil {
		res.Problems = append(res.Problems, fmt.Sprintf("cannot resolve destination bucket %q region: %v", destBucket, err))
		return res
	}
	destClient := r.ClientFor(destRegion)

	res.ConfigID = aws.ToString(chosen.Id)
	res.Format = string(dest.Format)

	basePrefix := manifestBasePrefix(aws.ToString(dest.Prefix), b.Name, res.ConfigID)
	man, err := findLatestManifest(ctx, sem, destClient, destBucket, basePrefix, b.Name)
	if err != nil {
		res.Problems = append(res.Problems, fmt.Sprintf("inventory config %q: %v", res.ConfigID, err))
		return res
	}
	res.Format = man.FileFormat
	if ts, err := parseTimestampMillis(man.CreationTimestamp); err == nil {
		res.ManifestCreatedAt = ts
	}

	if err := validateManifestFormat(man.FileFormat); err != nil {
		res.Problems = append(res.Problems, fmt.Sprintf("inventory config %q: %v", res.ConfigID, err))
		return res
	}

	defaultClass := storageclass.Standard
	if b.Type == discovery.Directory {
		defaultClass = storageclass.ExpressOneZone
	}

	return r.processManifest(ctx, sem, destClient, destBucket, defaultClass, opts, res, man)
}

func (r Reader) processManifest(
	ctx context.Context,
	sem chan struct{},
	destClient S3API,
	destBucket string,
	defaultClass storageclass.Class,
	opts Options,
	res Result,
	man manifest,
) Result {
	schema := parseCSVSchema(man.FileSchema)
	if strings.EqualFold(man.FileFormat, "CSV") {
		if !schema.hasKey {
			res.Problems = append(res.Problems, fmt.Sprintf("inventory config %q: CSV manifest schema is missing the Key column", res.ConfigID))
			return res
		}
		if len(opts.Classes) > 0 && !schema.hasStorageClass {
			res.Problems = append(res.Problems, fmt.Sprintf("inventory config %q omits StorageClass, required by --storage-class", res.ConfigID))
			return res
		}
		if opts.Versions == config.VersionsAll && !schema.hasIsLatest {
			res.Problems = append(res.Problems, fmt.Sprintf("inventory config %q does not include all-version metadata", res.ConfigID))
			return res
		}
		res.HasSize = schema.hasSize
		res.HasLastModified = schema.hasLastModified
		res.HasStorageClass = schema.hasStorageClass
	}

	if len(man.Files) == 0 {
		res.HasData = true
		if strings.EqualFold(man.FileFormat, "CSV") {
			res.Problems = appendMissingFieldWarnings(res.Problems, res.HasSize, res.HasLastModified, res.HasStorageClass)
		}
		return res
	}

	bCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		parsed   int
		firstErr error
		merged   = newAccumulator(defaultClass, opts, schema)
		hasSize  = true
		hasMod   = true
		hasClass = true
		sawCSV   = strings.EqualFold(man.FileFormat, "CSV")
	)
	if sawCSV {
		hasSize = schema.hasSize
		hasMod = schema.hasLastModified
		hasClass = schema.hasStorageClass
	}

	for _, mf := range man.Files {
		wg.Add(1)
		go func(mf manifestFile) {
			defer wg.Done()
			fileRes, err := parseManifestFile(bCtx, sem, destClient, destBucket, man.FileFormat, mf.Key, defaultClass, opts, schema)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("reading inventory file %q: %w", mf.Key, err)
					cancel()
				}
				return
			}
			parsed++
			merged.merge(fileRes.acc)
			if !sawCSV {
				hasSize = hasSize && fileRes.cols.hasSize
				hasMod = hasMod && fileRes.cols.hasLastModified
				hasClass = hasClass && fileRes.cols.hasStorageClass
			}
		}(mf)
	}
	wg.Wait()

	if parsed == 0 {
		if firstErr != nil {
			res.Problems = append(res.Problems, firstErr.Error())
		}
		return res
	}

	res.HasData = true
	res.HasSize = hasSize
	res.HasLastModified = hasMod
	res.HasStorageClass = hasClass
	if firstErr != nil {
		res.Partial = true
		res.Problems = append(res.Problems, fmt.Sprintf("inventory read incomplete: %v", firstErr))
	}
	res.Problems = appendMissingFieldWarnings(res.Problems, res.HasSize, res.HasLastModified, res.HasStorageClass)

	if len(opts.Classes) > 0 && !res.HasStorageClass {
		res.HasData = false
		res.Problems = append(res.Problems, fmt.Sprintf("inventory config %q omits StorageClass, required by --storage-class", res.ConfigID))
		return res
	}

	res.ObjectCount = merged.objectCount
	if res.HasSize {
		res.SizeBytes = merged.sizeBytes
	}
	if res.HasLastModified {
		res.LastModified = merged.lastModified
	}
	if res.HasStorageClass {
		res.Classes = make([]ClassStat, 0, len(merged.byClass))
		for _, st := range merged.byClass {
			cp := *st
			if !res.HasSize {
				cp.SizeBytes = 0
				cp.MinSizeOverheadBytes = 0
			}
			if !res.HasLastModified {
				cp.LastModified = time.Time{}
			}
			res.Classes = append(res.Classes, cp)
		}
		sort.Slice(res.Classes, func(i, j int) bool { return res.Classes[i].Class < res.Classes[j].Class })
	}
	return res
}

func appendMissingFieldWarnings(problems []string, hasSize, hasMod, hasClass bool) []string {
	if !hasSize {
		problems = append(problems, "inventory report omits the optional Size field")
	}
	if !hasMod {
		problems = append(problems, "inventory report omits the optional LastModifiedDate field")
	}
	if !hasClass {
		problems = append(problems, "inventory report omits the optional StorageClass field")
	}
	return problems
}

func acquire(ctx context.Context, sem chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
