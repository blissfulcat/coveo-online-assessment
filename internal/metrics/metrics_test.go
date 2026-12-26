package metrics

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

type stream struct{ metric, bucket, stype string }

type pt struct {
	ts  time.Time
	val float64
}

type fakeCW struct {
	mu          sync.Mutex
	streams     []stream
	data        map[stream][]pt
	listErr     error
	getErr      error
	getCalls    int
	batchSizes  []int
	listPageLen int
}

func (f *fakeCW) ListMetrics(_ context.Context, in *cloudwatch.ListMetricsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.ListMetricsOutput, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var all []cwtypes.Metric
	for _, s := range f.streams {
		if s.metric != aws.ToString(in.MetricName) {
			continue
		}
		all = append(all, cwtypes.Metric{
			Namespace: aws.String("AWS/S3"), MetricName: aws.String(s.metric),
			Dimensions: []cwtypes.Dimension{
				{Name: aws.String("BucketName"), Value: aws.String(s.bucket)},
				{Name: aws.String("StorageType"), Value: aws.String(s.stype)},
			},
		})
	}
	size := f.listPageLen
	if size == 0 {
		size = 1000
	}
	offset := 0
	if in.NextToken != nil {
		if _, err := fmt.Sscanf(*in.NextToken, "%d", &offset); err != nil {
			return nil, err
		}
	}
	end := offset + size
	out := &cloudwatch.ListMetricsOutput{}
	if end < len(all) {
		out.NextToken = aws.String(fmt.Sprint(end))
	} else {
		end = len(all)
	}
	out.Metrics = all[offset:end]
	return out, nil
}

func (f *fakeCW) GetMetricData(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	f.getCalls++
	if in.NextToken == nil {
		f.batchSizes = append(f.batchSizes, len(in.MetricDataQueries))
	}
	build := func(qs []cwtypes.MetricDataQuery) []cwtypes.MetricDataResult {
		var res []cwtypes.MetricDataResult
		for _, q := range qs {
			m := q.MetricStat.Metric
			s := stream{aws.ToString(m.MetricName), aws.ToString(m.Dimensions[0].Value), aws.ToString(m.Dimensions[1].Value)}
			r := cwtypes.MetricDataResult{Id: q.Id}
			for _, p := range f.data[s] {
				r.Timestamps = append(r.Timestamps, p.ts)
				r.Values = append(r.Values, p.val)
			}
			res = append(res, r)
		}
		return res
	}
	// Serve results in two pages to exercise NextToken handling.
	half := len(in.MetricDataQueries) / 2
	if in.NextToken == nil && half > 0 {
		return &cloudwatch.GetMetricDataOutput{
			MetricDataResults: build(in.MetricDataQueries[:half]),
			NextToken:         aws.String("page2"),
		}, nil
	}
	if in.NextToken != nil {
		return &cloudwatch.GetMetricDataOutput{MetricDataResults: build(in.MetricDataQueries[half:])}, nil
	}
	return &cloudwatch.GetMetricDataOutput{MetricDataResults: build(in.MetricDataQueries)}, nil
}

var now = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func collector(f *fakeCW, classes ...storageclass.Class) Collector {
	return Collector{
		ClientFor:   func(string) CloudWatchAPI { return f },
		Concurrency: 4,
		Now:         func() time.Time { return now },
		Classes:     classes,
	}
}

func gp(name, region string) discovery.Bucket {
	return discovery.Bucket{Name: name, Region: region, Type: discovery.GeneralPurpose}
}

func day(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }

func standardFixture() *fakeCW {
	return &fakeCW{
		streams: []stream{
			{"BucketSizeBytes", "b1", "StandardStorage"},
			{"BucketSizeBytes", "b1", "StandardIAStorage"},
			{"BucketSizeBytes", "b1", "StandardIAObjectOverhead"},
			{"NumberOfObjects", "b1", "AllStorageTypes"},
			{"BucketSizeBytes", "other", "StandardStorage"},
		},
		data: map[stream][]pt{
			{"BucketSizeBytes", "b1", "StandardStorage"}:          {{day(22), 100}, {day(23), 1000}},
			{"BucketSizeBytes", "b1", "StandardIAStorage"}:        {{day(23), 500}},
			{"BucketSizeBytes", "b1", "StandardIAObjectOverhead"}: {{day(22), 40}},
			{"NumberOfObjects", "b1", "AllStorageTypes"}:          {{day(23), 7}},
		},
	}
}

func TestCollectUsesLatestPointAndOldestAsOf(t *testing.T) {
	usages, issues := collector(standardFixture()).Collect(context.Background(), []discovery.Bucket{gp("b1", "us-east-1")})
	if len(issues) != 0 {
		t.Fatalf("issues: %+v", issues)
	}
	u := usages[0]
	if u.ObjectCount == nil || *u.ObjectCount != 7 {
		t.Errorf("count = %v", u.ObjectCount)
	}
	if got := u.DataBytes(nil); got != 1500 {
		t.Errorf("data bytes = %d, want 1500 (latest points, overhead excluded)", got)
	}
	if len(u.Components) != 3 {
		t.Errorf("components = %+v", u.Components)
	}
	var overhead int64
	for _, c := range u.Components {
		if c.Overhead {
			overhead += c.Bytes
		}
	}
	if overhead != 40 {
		t.Errorf("overhead = %d, want 40", overhead)
	}
	if !u.AsOf.Equal(day(22)) {
		t.Errorf("AsOf = %v, want oldest latest point %v", u.AsOf, day(22))
	}
	if !u.HasSize || len(u.Problems) != 0 {
		t.Errorf("HasSize=%v problems=%v", u.HasSize, u.Problems)
	}
}

func TestCollectClassFilter(t *testing.T) {
	usages, _ := collector(standardFixture(), storageclass.StandardIA).Collect(context.Background(), []discovery.Bucket{gp("b1", "us-east-1")})
	u := usages[0]
	if got := u.DataBytes(nil); got != 500 {
		t.Errorf("data bytes = %d, want 500", got)
	}
	for _, c := range u.Components {
		if c.Class != storageclass.StandardIA {
			t.Errorf("unexpected class %s", c.Class)
		}
	}
}

func TestCollectBucketWithoutMetrics(t *testing.T) {
	usages, issues := collector(standardFixture()).Collect(context.Background(), []discovery.Bucket{gp("brand-new", "us-east-1")})
	u := usages[0]
	if len(issues) != 0 || u.HasSize || u.ObjectCount != nil {
		t.Errorf("a bucket without metric streams must stay unknown, not zero: %+v", u)
	}
}

func TestCollectStreamWithNoRecentPoint(t *testing.T) {
	f := &fakeCW{streams: []stream{{"BucketSizeBytes", "old", "StandardStorage"}}}
	usages, _ := collector(f).Collect(context.Background(), []discovery.Bucket{gp("old", "us-east-1")})
	if usages[0].HasSize {
		t.Errorf("no data point in window must not produce a size: %+v", usages[0])
	}
}

func TestCollectSkipsUnsupportedBuckets(t *testing.T) {
	buckets := []discovery.Bucket{
		{Name: "dir--use1-az4--x-s3", Region: "us-east-1", Type: discovery.Directory},
		{Name: "mystery", Type: discovery.GeneralPurpose},
	}
	usages, issues := collector(standardFixture()).Collect(context.Background(), buckets)
	if len(issues) != 0 {
		t.Errorf("issues: %+v", issues)
	}
	if !strings.Contains(usages[0].Problems[0], "directory buckets") || !strings.Contains(usages[1].Problems[0], "region is unknown") {
		t.Errorf("problems: %v / %v", usages[0].Problems, usages[1].Problems)
	}
}

func TestCollectRegionFailure(t *testing.T) {
	f := &fakeCW{listErr: errors.New("AccessDenied: cloudwatch:ListMetrics")}
	usages, issues := collector(f).Collect(context.Background(), []discovery.Bucket{gp("b1", "eu-west-1")})
	if len(issues) != 1 || issues[0].Scope != "region:eu-west-1" || !strings.Contains(issues[0].Message, "AccessDenied") {
		t.Errorf("issues = %+v", issues)
	}
	if len(usages[0].Problems) != 1 {
		t.Errorf("bucket should carry the failure: %+v", usages[0])
	}
}

func TestCollectGetMetricDataFailure(t *testing.T) {
	f := standardFixture()
	f.getErr = errors.New("throttled")
	_, issues := collector(f).Collect(context.Background(), []discovery.Bucket{gp("b1", "us-east-1")})
	if len(issues) != 1 || !strings.Contains(issues[0].Message, "GetMetricData") {
		t.Errorf("issues = %+v", issues)
	}
}

func TestCollectBatchesAndPages(t *testing.T) {
	const buckets = 251 // 2 streams each = 502 queries -> 2 GetMetricData batches
	f := &fakeCW{data: map[stream][]pt{}, listPageLen: 100}
	var in []discovery.Bucket
	for i := 0; i < buckets; i++ {
		name := fmt.Sprintf("bucket-%03d", i)
		in = append(in, gp(name, "us-east-1"))
		size := stream{"BucketSizeBytes", name, "StandardStorage"}
		cnt := stream{"NumberOfObjects", name, "AllStorageTypes"}
		f.streams = append(f.streams, size, cnt)
		f.data[size] = []pt{{day(23), float64(i + 1)}}
		f.data[cnt] = []pt{{day(23), float64(i + 1000)}}
	}
	usages, issues := collector(f).Collect(context.Background(), in)
	if len(issues) != 0 {
		t.Fatalf("issues: %+v", issues)
	}
	sort.Ints(f.batchSizes)
	if len(f.batchSizes) != 2 || f.batchSizes[0] != 2 || f.batchSizes[1] != 500 {
		t.Errorf("batch sizes = %v, want [2 500]", f.batchSizes)
	}
	for i, u := range usages {
		if u.DataBytes(nil) != int64(i+1) || u.ObjectCount == nil || *u.ObjectCount != int64(i+1000) {
			t.Fatalf("bucket %d mismatched: %+v", i, u)
		}
	}
}

func TestCollectUnknownStorageType(t *testing.T) {
	f := &fakeCW{
		streams: []stream{{"BucketSizeBytes", "b1", "FutureTierStorage"}, {"BucketSizeBytes", "b1", "StandardStorage"}},
		data: map[stream][]pt{
			{"BucketSizeBytes", "b1", "FutureTierStorage"}: {{day(23), 5}},
			{"BucketSizeBytes", "b1", "StandardStorage"}:   {{day(23), 10}},
		},
	}
	usages, _ := collector(f).Collect(context.Background(), []discovery.Bucket{gp("b1", "us-east-1")})
	if len(usages[0].Problems) != 1 || !strings.Contains(usages[0].Problems[0], "FutureTierStorage") {
		t.Errorf("problems = %v", usages[0].Problems)
	}
	if usages[0].DataBytes(nil) != 10 {
		t.Errorf("unknown type must not be counted silently, bytes = %d", usages[0].DataBytes(nil))
	}
}

func TestClassifyCoversDocumentedTypes(t *testing.T) {
	for _, st := range []string{"StandardStorage", "GlacierS3ObjectOverhead", "DeepArchiveStorage", "IntelligentTieringAAStorage", "OneZoneIAStorage", "ReducedRedundancyStorage"} {
		if _, ok := classify(st); !ok {
			t.Errorf("%s not classified", st)
		}
	}
}
