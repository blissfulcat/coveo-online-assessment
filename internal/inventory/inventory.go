// Package inventory reads existing AWS S3 Inventory reports (CSV/GZIP, Parquet,
// and ORC). It never creates or modifies inventory configurations and never
// silently falls back to a live object scan.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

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

type manifest struct {
	SourceBucket      string         `json:"sourceBucket"`
	DestinationBucket string         `json:"destinationBucket"`
	Version           string         `json:"version"`
	CreationTimestamp string         `json:"creationTimestamp"`
	FileFormat        string         `json:"fileFormat"`
	FileSchema        string         `json:"fileSchema"`
	Files             []manifestFile `json:"files"`
}

type manifestFile struct {
	Key         string `json:"key"`
	Size        int64  `json:"size"`
	MD5Checksum string `json:"MD5checksum"`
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

func listInventoryConfigs(ctx context.Context, sem chan struct{}, client S3API, bucket string) ([]types.InventoryConfiguration, error) {
	var (
		configs []types.InventoryConfiguration
		token   *string
	)
	for {
		if err := acquire(ctx, sem); err != nil {
			return nil, err
		}
		out, err := client.ListBucketInventoryConfigurations(ctx, &s3.ListBucketInventoryConfigurationsInput{
			Bucket:            aws.String(bucket),
			ContinuationToken: token,
		})
		<-sem
		if err != nil {
			return nil, err
		}
		configs = append(configs, out.InventoryConfigurationList...)
		if !aws.ToBool(out.IsTruncated) || aws.ToString(out.NextContinuationToken) == "" {
			return configs, nil
		}
		token = out.NextContinuationToken
	}
}

type scoredConfig struct {
	cfg   types.InventoryConfiguration
	score int
}

func selectConfig(configs []types.InventoryConfiguration, opts Options) (*types.InventoryConfiguration, []string) {
	var (
		candidates []scoredConfig
		reasons    []string
	)
	for _, cfg := range configs {
		id := aws.ToString(cfg.Id)
		if !aws.ToBool(cfg.IsEnabled) {
			reasons = append(reasons, fmt.Sprintf("config %q is disabled", id))
			continue
		}
		if cfg.Destination == nil || cfg.Destination.S3BucketDestination == nil {
			reasons = append(reasons, fmt.Sprintf("config %q has no S3 destination", id))
			continue
		}
		format := cfg.Destination.S3BucketDestination.Format
		if err := validateManifestFormat(string(format)); err != nil {
			reasons = append(reasons, fmt.Sprintf("config %q: %v", id, err))
			continue
		}
		invPrefix := ""
		if cfg.Filter != nil {
			invPrefix = aws.ToString(cfg.Filter.Prefix)
		}
		if invPrefix != "" && !strings.HasPrefix(opts.Prefix, invPrefix) {
			reasons = append(reasons, fmt.Sprintf("config %q only covers prefix %q", id, invPrefix))
			continue
		}
		if opts.Versions == config.VersionsAll && cfg.IncludedObjectVersions != types.InventoryIncludedObjectVersionsAll {
			reasons = append(reasons, fmt.Sprintf("config %q covers %s versions only (need All for --versions all)", id, cfg.IncludedObjectVersions))
			continue
		}
		hasSize := hasOptionalField(cfg.OptionalFields, types.InventoryOptionalFieldSize)
		hasMod := hasOptionalField(cfg.OptionalFields, types.InventoryOptionalFieldLastModifiedDate)
		hasClass := hasOptionalField(cfg.OptionalFields, types.InventoryOptionalFieldStorageClass)
		if len(opts.Classes) > 0 && !hasClass {
			reasons = append(reasons, fmt.Sprintf("config %q omits StorageClass, required by --storage-class", id))
			continue
		}

		score := 0
		if hasSize {
			score += 100
		}
		if hasMod {
			score += 50
		}
		if hasClass {
			score += 50
		}
		if cfg.Schedule != nil && cfg.Schedule.Frequency == types.InventoryFrequencyDaily {
			score += 10
		}
		// Prefer narrower matching prefix when completeness and frequency tie.
		if invPrefix != "" {
			score++
		}
		candidates = append(candidates, scoredConfig{cfg: cfg, score: score})
	}
	if len(candidates) == 0 {
		return nil, reasons
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return aws.ToString(candidates[i].cfg.Id) < aws.ToString(candidates[j].cfg.Id)
	})
	chosen := candidates[0].cfg
	return &chosen, nil
}

func hasOptionalField(fields []types.InventoryOptionalField, want types.InventoryOptionalField) bool {
	return slices.Contains(fields, want)
}

func bucketFromARN(arn string) string {
	arn = strings.TrimSpace(arn)
	if arn == "" {
		return ""
	}
	if idx := strings.LastIndex(arn, ":"); idx >= 0 {
		return arn[idx+1:]
	}
	return arn
}

func manifestBasePrefix(destPrefix, sourceBucket, configID string) string {
	destPrefix = strings.Trim(destPrefix, "/")
	if destPrefix == "" {
		return fmt.Sprintf("%s/%s/", sourceBucket, configID)
	}
	return fmt.Sprintf("%s/%s/%s/", destPrefix, sourceBucket, configID)
}

func findLatestManifest(ctx context.Context, sem chan struct{}, client S3API, destBucket, basePrefix, sourceBucket string) (manifest, error) {
	var (
		dirs  []string
		token *string
	)
	for {
		if err := acquire(ctx, sem); err != nil {
			return manifest{}, err
		}
		out, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            aws.String(destBucket),
			Prefix:            aws.String(basePrefix),
			Delimiter:         aws.String("/"),
			ContinuationToken: token,
		})
		<-sem
		if err != nil {
			return manifest{}, fmt.Errorf("listing manifests in destination bucket %q: %w", destBucket, err)
		}
		for _, cp := range out.CommonPrefixes {
			p := aws.ToString(cp.Prefix)
			leaf := strings.TrimSuffix(strings.TrimPrefix(p, basePrefix), "/")
			if leaf == "" || leaf == "hive" || leaf == "data" {
				continue
			}
			dirs = append(dirs, p)
		}
		if !aws.ToBool(out.IsTruncated) || aws.ToString(out.NextContinuationToken) == "" {
			break
		}
		token = out.NextContinuationToken
	}

	if len(dirs) == 0 {
		return manifest{}, fmt.Errorf("no completed manifest found under s3://%s/%s", destBucket, basePrefix)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))

	var lastErr error
	for _, dir := range dirs {
		man, err := fetchManifest(ctx, sem, client, destBucket, dir+"manifest.json")
		if err != nil {
			lastErr = err
			continue
		}
		if man.SourceBucket != "" && man.SourceBucket != sourceBucket {
			return manifest{}, fmt.Errorf("manifest sourceBucket %q does not match %q", man.SourceBucket, sourceBucket)
		}
		for _, f := range man.Files {
			if f.Key == "" {
				return manifest{}, fmt.Errorf("manifest %q contains a file entry with an empty key", dir+"manifest.json")
			}
		}
		return man, nil
	}
	return manifest{}, fmt.Errorf("no readable completed manifest found under s3://%s/%s: %w", destBucket, basePrefix, lastErr)
}

func fetchManifest(ctx context.Context, sem chan struct{}, client S3API, bucket, key string) (manifest, error) {
	if err := acquire(ctx, sem); err != nil {
		return manifest{}, err
	}
	out, err := client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		<-sem
		return manifest{}, err
	}
	defer func() {
		_ = out.Body.Close()
		<-sem
	}()

	body, err := io.ReadAll(io.LimitReader(out.Body, maxManifestBytes+1))
	if err != nil {
		return manifest{}, err
	}
	if len(body) > maxManifestBytes {
		return manifest{}, fmt.Errorf("manifest %q exceeds %d bytes", key, maxManifestBytes)
	}
	var man manifest
	if err := json.Unmarshal(body, &man); err != nil {
		return manifest{}, fmt.Errorf("parsing manifest %q: %w", key, err)
	}
	return man, nil
}

func validateManifestFormat(format string) error {
	switch strings.ToUpper(strings.TrimSpace(format)) {
	case "CSV", "PARQUET", "ORC":
		return nil
	default:
		return fmt.Errorf("unsupported inventory format %q", format)
	}
}

func parseTimestampMillis(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	var ms int64
	if _, err := fmt.Sscanf(raw, "%d", &ms); err != nil {
		return time.Parse(time.RFC3339, raw)
	}
	return time.UnixMilli(ms).UTC(), nil
}

type regionResolver struct {
	client  S3API
	mu      sync.Mutex
	regions map[string]string
}

func (rr *regionResolver) resolve(ctx context.Context, sem chan struct{}, bucket string) (string, error) {
	rr.mu.Lock()
	if reg, ok := rr.regions[bucket]; ok {
		rr.mu.Unlock()
		return reg, nil
	}
	rr.mu.Unlock()

	if err := acquire(ctx, sem); err != nil {
		return "", err
	}
	out, err := rr.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)})
	<-sem

	var reg string
	if err == nil {
		reg = aws.ToString(out.BucketRegion)
	} else {
		var re *awshttp.ResponseError
		if errors.As(err, &re) && re.Response != nil {
			reg = re.Response.Header.Get("X-Amz-Bucket-Region")
		}
	}
	if reg == "" {
		if err != nil {
			return "", err
		}
		return "", errors.New("S3 did not report bucket region")
	}
	rr.mu.Lock()
	rr.regions[bucket] = reg
	rr.mu.Unlock()
	return reg, nil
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
