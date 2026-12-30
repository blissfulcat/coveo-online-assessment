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
)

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
		hasSize := slices.Contains(cfg.OptionalFields, types.InventoryOptionalFieldSize)
		hasMod := slices.Contains(cfg.OptionalFields, types.InventoryOptionalFieldLastModifiedDate)
		hasClass := slices.Contains(cfg.OptionalFields, types.InventoryOptionalFieldStorageClass)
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
