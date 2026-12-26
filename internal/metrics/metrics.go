// Package metrics reads S3 storage statistics from CloudWatch daily storage
// metrics. This is the fast path: cost is independent of object count, but the
// values are daily, billing-oriented and bucket-level only.
package metrics

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

const (
	namespace = "AWS/S3"
	// S3 publishes these metrics once per day.
	period = 24 * time.Hour
	// lookback bounds how stale a data point may be before it is ignored.
	lookback = 5 * 24 * time.Hour
	// maxQueriesPerCall is the GetMetricData limit.
	maxQueriesPerCall = 500

	metricSize  = "BucketSizeBytes"
	metricCount = "NumberOfObjects"
	typeAll     = "AllStorageTypes"
)

// CloudWatchAPI is the subset of the CloudWatch client used here.
type CloudWatchAPI interface {
	ListMetrics(ctx context.Context, in *cloudwatch.ListMetricsInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.ListMetricsOutput, error)
	GetMetricData(ctx context.Context, in *cloudwatch.GetMetricDataInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error)
}

// Usage is the CloudWatch view of one bucket.
type Usage struct {
	Bucket discovery.Bucket
	// ObjectCount is nil when CloudWatch has no data point for the bucket.
	ObjectCount *int64
	Components  []Component
	// HasSize is false when the bucket has no size data point at all.
	HasSize bool
	// AsOf is the oldest of the latest data points used, so freshness is never overstated.
	AsOf time.Time
	// Problems are reasons the usage may be incomplete.
	Problems []string
}

// DataBytes returns object data bytes, optionally restricted to classes.
func (u Usage) DataBytes(classes []storageclass.Class) int64 {
	var sum int64
	for _, b := range u.DataByClass(classes) {
		sum += b
	}
	return sum
}

// DataByClass returns object data bytes per storage class, excluding overhead,
// optionally restricted to classes.
func (u Usage) DataByClass(classes []storageclass.Class) map[storageclass.Class]int64 {
	out := map[storageclass.Class]int64{}
	for _, c := range u.Components {
		if !c.Overhead && classWanted(c.Class, classes) {
			out[c.Class] += c.Bytes
		}
	}
	return out
}

func classWanted(c storageclass.Class, classes []storageclass.Class) bool {
	if len(classes) == 0 {
		return true
	}
	for _, w := range classes {
		if w == c {
			return true
		}
	}
	return false
}

// Collector gathers Usage for buckets.
type Collector struct {
	// ClientFor returns a CloudWatch client for the region (metrics live in the bucket's region).
	ClientFor   func(region string) CloudWatchAPI
	Concurrency int
	Now         func() time.Time
	// Classes restricts which storage classes are collected; empty means all.
	Classes []storageclass.Class
}

// Collect returns one Usage per bucket (same order) plus region-level issues.
func (c Collector) Collect(ctx context.Context, buckets []discovery.Bucket) ([]Usage, []model.Issue) {
	usages := make([]Usage, len(buckets))
	byRegion := map[string][]int{}
	for i, b := range buckets {
		usages[i] = Usage{Bucket: b}
		switch {
		case b.Type == discovery.Directory:
			usages[i].Problems = append(usages[i].Problems,
				"CloudWatch daily storage metrics are not published for directory buckets; use --source live")
		case b.Region == "":
			usages[i].Problems = append(usages[i].Problems,
				"bucket region is unknown, so its CloudWatch metrics cannot be queried")
		default:
			byRegion[b.Region] = append(byRegion[b.Region], i)
		}
	}

	regions := make([]string, 0, len(byRegion))
	for r := range byRegion {
		regions = append(regions, r)
	}
	sort.Strings(regions)

	var (
		mu     sync.Mutex
		issues []model.Issue
		wg     sync.WaitGroup
	)
	limit := c.Concurrency
	if limit < 1 {
		limit = 1
	}
	sem := make(chan struct{}, limit)
	for _, region := range regions {
		wg.Add(1)
		go func(region string) {
			defer wg.Done()
			idx := byRegion[region]
			if err := c.collectRegion(ctx, region, idx, usages, sem); err != nil {
				mu.Lock()
				issues = append(issues, model.Issue{
					Scope:   "region:" + region,
					Message: fmt.Sprintf("CloudWatch query failed, bucket metrics are missing: %v", err),
				})
				mu.Unlock()
				for _, i := range idx {
					usages[i].Problems = append(usages[i].Problems, fmt.Sprintf("CloudWatch query failed in %s: %v", region, err))
				}
			}
		}(region)
	}
	wg.Wait()
	return usages, issues
}

// metricRef identifies one query.
type metricRef struct {
	usage       int // index into usages
	isCount     bool
	storageType string
}

func (c Collector) collectRegion(ctx context.Context, region string, idx []int, usages []Usage, sem chan struct{}) error {
	client := c.ClientFor(region)
	wanted := map[string]int{} // bucket name -> usage index
	for _, i := range idx {
		wanted[usages[i].Bucket.Name] = i
	}

	refs, err := c.listStreams(ctx, client, wanted)
	if err != nil {
		return fmt.Errorf("ListMetrics: %w", err)
	}

	end := c.now()
	start := end.Add(-lookback).Truncate(period)
	var (
		batches [][]metricRef
		batch   []metricRef
	)
	for _, r := range refs {
		batch = append(batch, r)
		if len(batch) == maxQueriesPerCall {
			batches = append(batches, batch)
			batch = nil
		}
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}

	type point struct {
		ts  time.Time
		val float64
	}
	var (
		mu       sync.Mutex
		latest   = map[metricRef]point{}
		firstErr error
		wg       sync.WaitGroup
	)
	for _, b := range batches {
		wg.Add(1)
		go func(b []metricRef) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			got, err := c.getData(ctx, client, b, usages, start, end)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("GetMetricData: %w", err)
				}
				return
			}
			for ref, p := range got {
				latest[ref] = point{p.ts, p.val}
			}
		}(b)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	for ref, p := range latest {
		u := &usages[ref.usage]
		if u.AsOf.IsZero() || p.ts.Before(u.AsOf) {
			u.AsOf = p.ts
		}
		if ref.isCount {
			n := int64(p.val)
			u.ObjectCount = &n
			continue
		}
		info, ok := classify(ref.storageType)
		if !ok {
			u.Problems = append(u.Problems, fmt.Sprintf("unrecognised CloudWatch storage type %q was ignored", ref.storageType))
			continue
		}
		// Any recognised size stream proves the bucket has published metrics, so
		// bytes in classes excluded by the filter are a true zero, not unknown.
		u.HasSize = true
		if !classWanted(info.class, c.Classes) {
			continue
		}
		u.Components = append(u.Components, Component{
			StorageType: ref.storageType, Class: info.class, Overhead: info.overhead, Bytes: int64(p.val),
		})
	}
	for _, i := range idx {
		sort.Slice(usages[i].Components, func(a, b int) bool {
			return usages[i].Components[a].StorageType < usages[i].Components[b].StorageType
		})
	}
	return nil
}

// listStreams finds which (bucket, storage type) metric streams exist. Asking
// CloudWatch avoids querying every possible storage type for every bucket.
func (c Collector) listStreams(ctx context.Context, client CloudWatchAPI, wanted map[string]int) ([]metricRef, error) {
	var refs []metricRef
	for _, name := range []string{metricSize, metricCount} {
		var token *string
		for {
			out, err := client.ListMetrics(ctx, &cloudwatch.ListMetricsInput{
				Namespace: aws.String(namespace), MetricName: aws.String(name), NextToken: token,
			})
			if err != nil {
				return nil, err
			}
			for _, m := range out.Metrics {
				bucket, stype := dimensions(m.Dimensions)
				i, ok := wanted[bucket]
				if !ok {
					continue
				}
				if name == metricCount {
					if stype == typeAll {
						refs = append(refs, metricRef{usage: i, isCount: true, storageType: typeAll})
					}
					continue
				}
				refs = append(refs, metricRef{usage: i, storageType: stype})
			}
			token = out.NextToken
			if aws.ToString(token) == "" {
				break
			}
		}
	}
	sort.Slice(refs, func(a, b int) bool {
		if refs[a].usage != refs[b].usage {
			return refs[a].usage < refs[b].usage
		}
		return refs[a].storageType < refs[b].storageType
	})
	return refs, nil
}

func dimensions(ds []cwtypes.Dimension) (bucket, storageType string) {
	for _, d := range ds {
		switch aws.ToString(d.Name) {
		case "BucketName":
			bucket = aws.ToString(d.Value)
		case "StorageType":
			storageType = aws.ToString(d.Value)
		}
	}
	return bucket, storageType
}

type sample struct {
	ts  time.Time
	val float64
}

// getData fetches the newest data point for each ref in one batch.
func (c Collector) getData(ctx context.Context, client CloudWatchAPI, refs []metricRef, usages []Usage, start, end time.Time) (map[metricRef]sample, error) {
	queries := make([]cwtypes.MetricDataQuery, len(refs))
	for i, r := range refs {
		name := metricSize
		if r.isCount {
			name = metricCount
		}
		queries[i] = cwtypes.MetricDataQuery{
			Id: aws.String(fmt.Sprintf("m%d", i)),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{
					Namespace:  aws.String(namespace),
					MetricName: aws.String(name),
					Dimensions: []cwtypes.Dimension{
						{Name: aws.String("BucketName"), Value: aws.String(usages[r.usage].Bucket.Name)},
						{Name: aws.String("StorageType"), Value: aws.String(r.storageType)},
					},
				},
				Period: aws.Int32(int32(period.Seconds())),
				Stat:   aws.String("Average"),
			},
			ReturnData: aws.Bool(true),
		}
	}

	out := map[metricRef]sample{}
	var token *string
	for {
		page, err := client.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
			MetricDataQueries: queries,
			StartTime:         aws.Time(start),
			EndTime:           aws.Time(end),
			ScanBy:            cwtypes.ScanByTimestampDescending,
			NextToken:         token,
		})
		if err != nil {
			return nil, err
		}
		for _, res := range page.MetricDataResults {
			if res.StatusCode == cwtypes.StatusCodeInternalError {
				return nil, fmt.Errorf("CloudWatch reported an internal error for query %s", aws.ToString(res.Id))
			}
			var i int
			if _, err := fmt.Sscanf(aws.ToString(res.Id), "m%d", &i); err != nil || i < 0 || i >= len(refs) {
				continue
			}
			for k, ts := range res.Timestamps {
				if k >= len(res.Values) {
					break
				}
				if cur, ok := out[refs[i]]; !ok || ts.After(cur.ts) {
					out[refs[i]] = sample{ts: ts, val: res.Values[k]}
				}
			}
		}
		token = page.NextToken
		if aws.ToString(token) == "" {
			return out, nil
		}
	}
}

func (c Collector) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}
