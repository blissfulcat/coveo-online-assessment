// Package discovery lists the buckets of an account, resolves their regions
// and applies the user's name and region filters.
package discovery

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
)

// listPageSize is the largest page ListBuckets allows. Sending any page
// parameter also makes S3 return each bucket's region in the listing.
const listPageSize = 10000

// S3API is the subset of the S3 client used for discovery.
type S3API interface {
	ListBuckets(ctx context.Context, in *s3.ListBucketsInput, optFns ...func(*s3.Options)) (*s3.ListBucketsOutput, error)
	HeadBucket(ctx context.Context, in *s3.HeadBucketInput, optFns ...func(*s3.Options)) (*s3.HeadBucketOutput, error)
	ListDirectoryBuckets(ctx context.Context, in *s3.ListDirectoryBucketsInput, optFns ...func(*s3.Options)) (*s3.ListDirectoryBucketsOutput, error)
}

// BucketType distinguishes the two S3 bucket kinds.
type BucketType string

// Bucket types.
const (
	GeneralPurpose BucketType = "general-purpose"
	Directory      BucketType = "directory"
)

// Bucket is a discovered bucket.
type Bucket struct {
	Name      string
	Region    string // empty if it could not be determined
	Type      BucketType
	CreatedAt time.Time // zero if S3 did not report it
}

// Result is the outcome of discovery. Issues and Notes describe coverage gaps
// so callers can surface them rather than silently omitting buckets.
type Result struct {
	Buckets []Bucket
	Issues  []model.Issue
	Notes   []string
}

// Discoverer finds buckets.
type Discoverer struct {
	// Client is used for account-level calls and must be bound to DefaultRegion.
	Client S3API
	// ClientFor returns a client bound to the given region.
	ClientFor     func(region string) S3API
	DefaultRegion string
	Concurrency   int
}

// Discover lists general-purpose and directory buckets matching the options.
// It returns an error only when no listing is possible at all; partial
// coverage is reported through Result.Issues.
func (d Discoverer) Discover(ctx context.Context, o config.Options) (Result, error) {
	var res Result

	general, err := d.listGeneralPurpose(ctx, o)
	if err != nil {
		return res, fmt.Errorf("listing buckets: %w", err)
	}
	res.Issues = append(res.Issues, d.resolveRegions(ctx, general)...)
	if err := ctx.Err(); err != nil {
		return res, err
	}

	regionFilter := toSet(o.Regions)
	for _, b := range general {
		if len(regionFilter) > 0 && b.Region != "" && !regionFilter[b.Region] {
			continue
		}
		res.Buckets = append(res.Buckets, b)
	}

	dirBuckets, issues, notes := d.listDirectory(ctx, o, res.Buckets)
	res.Buckets = append(res.Buckets, dirBuckets...)
	res.Issues = append(res.Issues, issues...)
	res.Notes = append(res.Notes, notes...)
	if err := ctx.Err(); err != nil {
		return res, err
	}

	sort.SliceStable(res.Buckets, func(i, j int) bool { return res.Buckets[i].Name < res.Buckets[j].Name })
	sort.SliceStable(res.Issues, func(i, j int) bool { return res.Issues[i].Scope < res.Issues[j].Scope })
	return res, nil
}

func (d Discoverer) listGeneralPurpose(ctx context.Context, o config.Options) ([]Bucket, error) {
	var out []Bucket
	var token *string
	for {
		page, err := d.Client.ListBuckets(ctx, &s3.ListBucketsInput{
			MaxBuckets:        aws.Int32(listPageSize),
			ContinuationToken: token,
		})
		if err != nil {
			return nil, err
		}
		for _, b := range page.Buckets {
			name := aws.ToString(b.Name)
			if !o.MatchBucket(name) {
				continue
			}
			out = append(out, toBucket(b, GeneralPurpose, aws.ToString(b.BucketRegion)))
		}
		token = page.ContinuationToken
		if aws.ToString(token) == "" {
			return out, nil
		}
	}
}

func toBucket(b types.Bucket, t BucketType, region string) Bucket {
	out := Bucket{Name: aws.ToString(b.Name), Region: region, Type: t}
	if b.CreationDate != nil {
		out.CreatedAt = *b.CreationDate
	}
	return out
}

// resolveRegions fills in regions the listing did not provide using HeadBucket.
func (d Discoverer) resolveRegions(ctx context.Context, buckets []Bucket) []model.Issue {
	var (
		mu     sync.Mutex
		issues []model.Issue
	)
	var pending []int
	for i := range buckets {
		if buckets[i].Region == "" {
			pending = append(pending, i)
		}
	}
	forEach(ctx, d.Concurrency, len(pending), func(n int) {
		b := &buckets[pending[n]]
		region, err := d.headRegion(ctx, b.Name)
		if err != nil {
			mu.Lock()
			issues = append(issues, model.Issue{
				Scope:   "bucket:" + b.Name,
				Message: fmt.Sprintf("region could not be determined: %v", err),
			})
			mu.Unlock()
			return
		}
		b.Region = region
	})
	return issues
}

// headRegion asks S3 for a bucket's region. A HeadBucket sent to the wrong
// region fails, but the error response still carries the right region.
func (d Discoverer) headRegion(ctx context.Context, bucket string) (string, error) {
	out, err := d.Client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)})
	if err == nil {
		if r := aws.ToString(out.BucketRegion); r != "" {
			return r, nil
		}
		return "", errors.New("S3 did not report a region")
	}
	if r := regionFromError(err); r != "" {
		return r, nil
	}
	return "", err
}

func shortAWSError(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() != "" {
		return apiErr.ErrorCode()
	}
	return err.Error()
}

func regionFromError(err error) string {
	var re *awshttp.ResponseError
	if errors.As(err, &re) && re.Response != nil {
		return re.Response.Header.Get("X-Amz-Bucket-Region")
	}
	return ""
}

// listDirectory finds directory buckets. S3 has no account-wide listing for
// them, so each region is queried. Without --region the search covers the
// default region and every region that holds a general-purpose bucket; a
// failure there is a note, since unsupported regions fail too. Explicitly
// requested regions report failures as issues.
func (d Discoverer) listDirectory(ctx context.Context, o config.Options, general []Bucket) ([]Bucket, []model.Issue, []string) {
	explicit := len(o.Regions) > 0
	regions := append([]string(nil), o.Regions...)
	if !explicit {
		set := map[string]bool{d.DefaultRegion: true}
		for _, b := range general {
			if b.Region != "" {
				set[b.Region] = true
			}
		}
		regions = sortedKeys(set)
	}

	var (
		mu      sync.Mutex
		out     []Bucket
		issues  []model.Issue
		notes   []string
		skipped []string
	)
	forEach(ctx, d.Concurrency, len(regions), func(i int) {
		region := regions[i]
		found, err := d.listDirectoryInRegion(ctx, o, region)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case err == nil:
			out = append(out, found...)
		case ctx.Err() != nil:
		case explicit:
			issues = append(issues, model.Issue{
				Scope:   "region:" + region,
				Message: fmt.Sprintf("directory bucket listing failed, coverage is incomplete: %s", shortAWSError(err)),
			})
		default:
			skipped = append(skipped, fmt.Sprintf("%s (%s)", region, shortAWSError(err)))
		}
	})

	if !explicit {
		sort.Strings(skipped)
		if len(skipped) == 0 {
			notes = append(notes, fmt.Sprintf(
				"Directory buckets checked only in %s (use --region to check others).",
				strings.Join(regions, ", ")))
		} else {
			notes = append(notes, fmt.Sprintf(
				"Directory buckets checked only in %s; skipped: %s (use --region to check others).",
				strings.Join(regions, ", "), strings.Join(skipped, ", ")))
		}
	}
	return out, issues, notes
}

func (d Discoverer) listDirectoryInRegion(ctx context.Context, o config.Options, region string) ([]Bucket, error) {
	client := d.ClientFor(region)
	var out []Bucket
	var token *string
	for {
		page, err := client.ListDirectoryBuckets(ctx, &s3.ListDirectoryBucketsInput{ContinuationToken: token})
		if err != nil {
			return nil, err
		}
		for _, b := range page.Buckets {
			if o.MatchBucket(aws.ToString(b.Name)) {
				out = append(out, toBucket(b, Directory, region))
			}
		}
		token = page.ContinuationToken
		if aws.ToString(token) == "" {
			return out, nil
		}
	}
}

// forEach runs fn for 0..n-1 with at most limit concurrent calls and stops
// scheduling new work once ctx is cancelled.
func forEach(ctx context.Context, limit, n int, fn func(i int)) {
	limit = max(1, limit)
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			fn(i)
		}(i)
	}
	wg.Wait()
}

func toSet(items []string) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, s := range items {
		set[s] = true
	}
	return set
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
