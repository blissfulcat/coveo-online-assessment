package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
)

type fakeS3 struct {
	mu          sync.Mutex
	listPages   [][]types.Bucket // served in order, one per call
	listErr     error
	listCalls   int
	headRegion  map[string]string // bucket -> region via success response
	headErr     map[string]error
	headCalls   int
	dirPages    [][]types.Bucket
	dirErr      error
	dirCalls    int
	sawPageSize *int32
}

func (f *fakeS3) ListBuckets(_ context.Context, in *s3.ListBucketsInput, _ ...func(*s3.Options)) (*s3.ListBucketsOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sawPageSize = in.MaxBuckets
	if f.listErr != nil {
		return nil, f.listErr
	}
	i := f.listCalls
	f.listCalls++
	out := &s3.ListBucketsOutput{Buckets: f.listPages[i]}
	if i+1 < len(f.listPages) {
		out.ContinuationToken = aws.String("next")
	}
	return out, nil
}

func (f *fakeS3) HeadBucket(_ context.Context, in *s3.HeadBucketInput, _ ...func(*s3.Options)) (*s3.HeadBucketOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.headCalls++
	name := aws.ToString(in.Bucket)
	if err := f.headErr[name]; err != nil {
		return nil, err
	}
	return &s3.HeadBucketOutput{BucketRegion: aws.String(f.headRegion[name])}, nil
}

func (f *fakeS3) ListDirectoryBuckets(_ context.Context, _ *s3.ListDirectoryBucketsInput, _ ...func(*s3.Options)) (*s3.ListDirectoryBucketsOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dirErr != nil {
		return nil, f.dirErr
	}
	i := f.dirCalls
	f.dirCalls++
	if i >= len(f.dirPages) {
		return &s3.ListDirectoryBucketsOutput{}, nil
	}
	out := &s3.ListDirectoryBucketsOutput{Buckets: f.dirPages[i]}
	if i+1 < len(f.dirPages) {
		out.ContinuationToken = aws.String("next")
	}
	return out, nil
}

func bkt(name, region string) types.Bucket {
	b := types.Bucket{Name: aws.String(name), CreationDate: aws.Time(time.Date(2023, 1, 2, 3, 4, 5, 0, time.UTC))}
	if region != "" {
		b.BucketRegion = aws.String(region)
	}
	return b
}

func newDiscoverer(account *fakeS3, perRegion map[string]*fakeS3) Discoverer {
	return Discoverer{
		Client:        account,
		DefaultRegion: "us-east-1",
		Concurrency:   4,
		ClientFor: func(region string) S3API {
			if c, ok := perRegion[region]; ok {
				return c
			}
			return &fakeS3{}
		},
	}
}

func names(r Result) []string {
	out := make([]string, len(r.Buckets))
	for i, b := range r.Buckets {
		out[i] = b.Name
	}
	return out
}

func TestDiscoverPaginatesAndSorts(t *testing.T) {
	f := &fakeS3{listPages: [][]types.Bucket{
		{bkt("c", "us-east-1"), bkt("a", "us-west-2")},
		{bkt("b", "eu-west-1")},
	}}
	res, err := newDiscoverer(f, nil).Discover(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names(res), []string{"a", "b", "c"}) {
		t.Errorf("buckets = %v", names(res))
	}
	if f.listCalls != 2 {
		t.Errorf("ListBuckets calls = %d, want 2", f.listCalls)
	}
	if f.sawPageSize == nil {
		t.Error("MaxBuckets must be set so S3 returns bucket regions")
	}
	if f.headCalls != 0 {
		t.Errorf("HeadBucket should not be needed when regions are listed, got %d calls", f.headCalls)
	}
	if res.Buckets[0].Region != "us-west-2" || res.Buckets[0].Type != GeneralPurpose || res.Buckets[0].CreatedAt.IsZero() {
		t.Errorf("unexpected bucket: %+v", res.Buckets[0])
	}
}

func TestDiscoverNameFilter(t *testing.T) {
	f := &fakeS3{listPages: [][]types.Bucket{{bkt("logs-a", "us-east-1"), bkt("data", "us-east-1"), bkt("logs-b", "us-east-1")}}}
	res, err := newDiscoverer(f, nil).Discover(context.Background(), config.Options{BucketPattern: "logs-*"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names(res), []string{"logs-a", "logs-b"}) {
		t.Errorf("buckets = %v", names(res))
	}
}

func TestDiscoverRegionFilter(t *testing.T) {
	f := &fakeS3{listPages: [][]types.Bucket{{bkt("a", "us-east-1"), bkt("b", "eu-west-1")}}}
	res, err := newDiscoverer(f, nil).Discover(context.Background(), config.Options{Regions: []string{"eu-west-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names(res), []string{"b"}) {
		t.Errorf("buckets = %v", names(res))
	}
}

func TestDiscoverResolvesMissingRegionsViaHeadBucket(t *testing.T) {
	wrongRegion := &awshttp.ResponseError{
		ResponseError: &smithyhttp.ResponseError{
			Response: &smithyhttp.Response{Response: &http.Response{
				StatusCode: 301,
				Header:     http.Header{"X-Amz-Bucket-Region": []string{"ap-south-1"}},
			}},
			Err: errors.New("301 Moved Permanently"),
		},
	}
	f := &fakeS3{
		listPages:  [][]types.Bucket{{bkt("ok", ""), bkt("moved", ""), bkt("broken", "")}},
		headRegion: map[string]string{"ok": "eu-west-1"},
		headErr:    map[string]error{"moved": wrongRegion, "broken": errors.New("boom")},
	}
	res, err := newDiscoverer(f, nil).Discover(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, b := range res.Buckets {
		got[b.Name] = b.Region
	}
	if got["ok"] != "eu-west-1" || got["moved"] != "ap-south-1" || got["broken"] != "" {
		t.Errorf("regions = %v", got)
	}
	if len(res.Issues) != 1 || res.Issues[0].Scope != "bucket:broken" {
		t.Errorf("issues = %+v", res.Issues)
	}
}

func TestDiscoverKeepsUnresolvedBucketWhenRegionFiltered(t *testing.T) {
	f := &fakeS3{
		listPages: [][]types.Bucket{{bkt("mystery", "")}},
		headErr:   map[string]error{"mystery": errors.New("denied")},
	}
	res, err := newDiscoverer(f, nil).Discover(context.Background(), config.Options{Regions: []string{"eu-west-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names(res), []string{"mystery"}) || len(res.Issues) == 0 {
		t.Errorf("bucket with unknown region must be kept and flagged: %v %+v", names(res), res.Issues)
	}
}

func TestDiscoverListBucketsFailure(t *testing.T) {
	f := &fakeS3{listErr: errors.New("AccessDenied")}
	_, err := newDiscoverer(f, nil).Discover(context.Background(), config.Options{})
	if err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Errorf("err = %v", err)
	}
}

func TestDiscoverDirectoryBucketsImplicitRegions(t *testing.T) {
	account := &fakeS3{listPages: [][]types.Bucket{{bkt("gp", "us-west-2")}}}
	perRegion := map[string]*fakeS3{
		"us-east-1": {dirPages: [][]types.Bucket{{bkt("fast--use1-az4--x-s3", "")}, {bkt("fast2--use1-az4--x-s3", "")}}},
		"us-west-2": {dirErr: errors.New("endpoint unsupported")},
	}
	res, err := newDiscoverer(account, perRegion).Discover(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names(res), []string{"fast--use1-az4--x-s3", "fast2--use1-az4--x-s3", "gp"}) {
		t.Errorf("buckets = %v", names(res))
	}
	if res.Buckets[0].Type != Directory || res.Buckets[0].Region != "us-east-1" {
		t.Errorf("directory bucket = %+v", res.Buckets[0])
	}
	if len(res.Issues) != 0 {
		t.Errorf("implicit-region failures must not be issues: %+v", res.Issues)
	}
	joined := strings.Join(res.Notes, "\n")
	if !strings.Contains(joined, "checked only in us-east-1, us-west-2") || !strings.Contains(joined, "endpoint unsupported") {
		t.Errorf("notes = %q", joined)
	}
	if len(res.Notes) != 1 {
		t.Errorf("expected single combined directory note, got %d: %v", len(res.Notes), res.Notes)
	}
}

func TestDiscoverDirectoryBucketsCompactsAPIErrorCode(t *testing.T) {
	account := &fakeS3{listPages: [][]types.Bucket{
		{bkt("gp-a", "ca-central-1"), bkt("gp-b", "us-east-1")},
	}}
	apiErr := fmt.Errorf("operation error S3: ListDirectoryBuckets, StatusCode: 403, RequestID: REQ123, %w",
		&smithy.GenericAPIError{Code: "AccessDenied", Message: "Access Denied"})
	perRegion := map[string]*fakeS3{
		"ca-central-1": {dirErr: apiErr},
		"us-east-1":    {dirErr: apiErr},
	}
	res, err := newDiscoverer(account, perRegion).Discover(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 1 {
		t.Fatalf("expected 1 note, got %d: %v", len(res.Notes), res.Notes)
	}
	note := res.Notes[0]
	want := "Directory buckets checked only in ca-central-1, us-east-1; skipped: ca-central-1 (AccessDenied), us-east-1 (AccessDenied) (use --region to check others)."
	if note != want {
		t.Errorf("note = %q, want %q", note, want)
	}
	if strings.Contains(note, "REQ123") || strings.Contains(note, "Access Denied") {
		t.Errorf("note should not contain verbose AWS SDK error details: %q", note)
	}
}

func TestDiscoverDirectoryBucketsExplicitRegionFailureIsIssue(t *testing.T) {
	account := &fakeS3{listPages: [][]types.Bucket{{}}}
	perRegion := map[string]*fakeS3{"eu-north-1": {dirErr: errors.New("AccessDenied")}}
	res, err := newDiscoverer(account, perRegion).Discover(context.Background(), config.Options{Regions: []string{"eu-north-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Issues) != 1 || res.Issues[0].Scope != "region:eu-north-1" || !strings.Contains(res.Issues[0].Message, "incomplete") {
		t.Errorf("issues = %+v", res.Issues)
	}
	if len(res.Notes) != 0 {
		t.Errorf("explicit regions need no coverage note: %v", res.Notes)
	}
}

func TestDiscoverCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := &fakeS3{listPages: [][]types.Bucket{{bkt("a", "us-east-1")}}}
	_, err := newDiscoverer(f, nil).Discover(ctx, config.Options{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestRegionFromError(t *testing.T) {
	if got := regionFromError(errors.New("plain")); got != "" {
		t.Errorf("got %q", got)
	}
}
