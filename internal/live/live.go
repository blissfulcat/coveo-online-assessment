// Package live scans S3 objects directly with ListObjectsV2 or
// ListObjectVersions using bounded concurrency and streaming aggregation.
// It never issues per-object HeadObject calls.
package live

import (
	"context"
	"fmt"
	"slices"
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
	// minBillableSizeBytes is the 128 KiB minimum billable object size for
	// STANDARD_IA, ONEZONE_IA and GLACIER_IR.
	minBillableSizeBytes int64 = 128 * 1024
	maxKeys              int32 = 1000
)

// S3API is the subset of the S3 client used by the live scanner.
type S3API interface {
	ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, optFns ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
	ListObjectVersions(ctx context.Context, in *s3.ListObjectVersionsInput, optFns ...func(*s3.Options)) (*s3.ListObjectVersionsOutput, error)
}

// Options configures a live scan.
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

// Result is the outcome of scanning one bucket.
type Result struct {
	Bucket       discovery.Bucket
	ObjectCount  int64
	SizeBytes    int64
	LastModified time.Time // zero when no matching objects exist
	Classes      []ClassStat
	HasData      bool // true when at least one listing page succeeded
	Partial      bool // true when a later page or shard failed
	ScannedAt    time.Time
	Problems     []string
}

// Scanner scans S3 buckets concurrently with bounded API concurrency and flat memory.
type Scanner struct {
	ClientFor   func(region string) S3API
	Concurrency int
	Now         func() time.Time
}

// Scan lists objects in each bucket and returns one Result per bucket in input order.
func (s Scanner) Scan(ctx context.Context, buckets []discovery.Bucket, opts Options) []Result {
	results := make([]Result, len(buckets))
	limit := s.Concurrency
	if limit < 1 {
		limit = 1
	}
	sem := make(chan struct{}, limit)
	now := s.now()

	var wg sync.WaitGroup
	for i, b := range buckets {
		wg.Add(1)
		go func(i int, b discovery.Bucket) {
			defer wg.Done()
			results[i] = s.scanBucket(ctx, sem, limit, b, opts, now)
		}(i, b)
	}
	wg.Wait()
	return results
}

func (s Scanner) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s Scanner) scanBucket(ctx context.Context, sem chan struct{}, limit int, b discovery.Bucket, opts Options, scannedAt time.Time) Result {
	res := Result{Bucket: b, ScannedAt: scannedAt}
	if b.Region == "" {
		res.Problems = append(res.Problems, "bucket region is unknown, so its objects cannot be listed")
		return res
	}
	if b.Type == discovery.Directory && opts.Versions == config.VersionsAll {
		res.Problems = append(res.Problems, "directory buckets do not support object versioning; --versions all is not available")
		return res
	}

	client := s.ClientFor(b.Region)
	if b.Type == discovery.Directory {
		return s.scanDirectory(ctx, sem, client, b, opts, scannedAt)
	}
	return s.scanGeneralPurpose(ctx, sem, limit, client, b, opts, scannedAt)
}

// scanDirectory lists an S3 Express One Zone directory bucket. Directory
// buckets require Prefix to be empty or end with '/', so non-slash prefixes
// list the parent directory prefix and filter client-side.
func (s Scanner) scanDirectory(ctx context.Context, sem chan struct{}, client S3API, b discovery.Bucket, opts Options, scannedAt time.Time) Result {
	apiPrefix := opts.Prefix
	if apiPrefix != "" && !strings.HasSuffix(apiPrefix, "/") {
		apiPrefix = apiPrefix[:strings.LastIndex(apiPrefix, "/")+1]
	}

	acc := newAccumulator(storageclass.ExpressOneZone, opts.Classes, opts.Prefix)
	pages, err := listV2(ctx, sem, client, b.Name, apiPrefix, acc)
	return finalizeResult(b, scannedAt, acc, pages, err)
}

func (s Scanner) scanGeneralPurpose(ctx context.Context, sem chan struct{}, limit int, client S3API, b discovery.Bucket, opts Options, scannedAt time.Time) Result {
	if limit <= 1 {
		acc := newAccumulator(storageclass.Standard, opts.Classes, "")
		pages, err := listPrefix(ctx, sem, client, b.Name, opts.Prefix, opts.Versions, acc)
		return finalizeResult(b, scannedAt, acc, pages, err)
	}

	// Single-page delimited probe: fan out top-level common prefixes when they
	// fit in one page; otherwise fall back to an un-delimited listing so flat
	// high-fanout buckets never suffer prefix amplification or duplicates.
	probe := newAccumulator(storageclass.Standard, opts.Classes, "")
	prefixes, truncated, err := probeTopLevel(ctx, sem, client, b.Name, opts.Prefix, opts.Versions, probe)
	if err != nil {
		return finalizeResult(b, scannedAt, probe, 0, err)
	}
	if truncated {
		acc := newAccumulator(storageclass.Standard, opts.Classes, "")
		pages, err := listPrefix(ctx, sem, client, b.Name, opts.Prefix, opts.Versions, acc)
		return finalizeResult(b, scannedAt, acc, pages, err)
	}

	pages := 1
	switch len(prefixes) {
	case 0:
		return finalizeResult(b, scannedAt, probe, pages, nil)
	case 1:
		p, err := listPrefix(ctx, sem, client, b.Name, prefixes[0], opts.Versions, probe)
		return finalizeResult(b, scannedAt, probe, pages+p, err)
	}

	bCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	for _, pfx := range prefixes {
		wg.Add(1)
		go func(pfx string) {
			defer wg.Done()
			local := newAccumulator(storageclass.Standard, opts.Classes, "")
			p, err := listPrefix(bCtx, sem, client, b.Name, pfx, opts.Versions, local)
			mu.Lock()
			defer mu.Unlock()
			pages += p
			probe.merge(local)
			if err != nil && firstErr == nil {
				firstErr = err
				cancel()
			}
		}(pfx)
	}
	wg.Wait()
	return finalizeResult(b, scannedAt, probe, pages, firstErr)
}

func probeTopLevel(ctx context.Context, sem chan struct{}, client S3API, bucket, prefix string, versions config.VersionScope, acc *accumulator) (prefixes []string, truncated bool, err error) {
	var pfx *string
	if prefix != "" {
		pfx = aws.String(prefix)
	}
	if err := acquire(ctx, sem); err != nil {
		return nil, false, err
	}
	defer func() { <-sem }()

	if versions == config.VersionsAll {
		out, err := client.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{
			Bucket:    aws.String(bucket),
			Prefix:    pfx,
			Delimiter: aws.String("/"),
			MaxKeys:   aws.Int32(maxKeys),
		})
		if err != nil {
			return nil, false, err
		}
		if aws.ToBool(out.IsTruncated) {
			return nil, true, nil
		}
		for _, v := range out.Versions {
			acc.add(aws.ToString(v.Key), aws.ToInt64(v.Size), aws.ToTime(v.LastModified), string(v.StorageClass))
		}
		for _, cp := range out.CommonPrefixes {
			if p := aws.ToString(cp.Prefix); p != "" {
				prefixes = append(prefixes, p)
			}
		}
		return prefixes, false, nil
	}

	out, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:    aws.String(bucket),
		Prefix:    pfx,
		Delimiter: aws.String("/"),
		MaxKeys:   aws.Int32(maxKeys),
	})
	if err != nil {
		return nil, false, err
	}
	if aws.ToBool(out.IsTruncated) {
		return nil, true, nil
	}
	for _, obj := range out.Contents {
		acc.add(aws.ToString(obj.Key), aws.ToInt64(obj.Size), aws.ToTime(obj.LastModified), string(obj.StorageClass))
	}
	for _, cp := range out.CommonPrefixes {
		if p := aws.ToString(cp.Prefix); p != "" {
			prefixes = append(prefixes, p)
		}
	}
	return prefixes, false, nil
}

func listPrefix(ctx context.Context, sem chan struct{}, client S3API, bucket, prefix string, versions config.VersionScope, acc *accumulator) (int, error) {
	if versions == config.VersionsAll {
		return listVersions(ctx, sem, client, bucket, prefix, acc)
	}
	return listV2(ctx, sem, client, bucket, prefix, acc)
}

func listV2(ctx context.Context, sem chan struct{}, client S3API, bucket, prefix string, acc *accumulator) (int, error) {
	var pfx *string
	if prefix != "" {
		pfx = aws.String(prefix)
	}
	var token *string
	pages := 0
	for {
		out, err := callListV2(ctx, sem, client, &s3.ListObjectsV2Input{
			Bucket:            aws.String(bucket),
			Prefix:            pfx,
			ContinuationToken: token,
			MaxKeys:           aws.Int32(maxKeys),
		})
		if err != nil {
			return pages, err
		}
		pages++
		for _, obj := range out.Contents {
			acc.add(aws.ToString(obj.Key), aws.ToInt64(obj.Size), aws.ToTime(obj.LastModified), string(obj.StorageClass))
		}
		if !aws.ToBool(out.IsTruncated) || aws.ToString(out.NextContinuationToken) == "" {
			return pages, nil
		}
		token = out.NextContinuationToken
	}
}

func callListV2(ctx context.Context, sem chan struct{}, client S3API, in *s3.ListObjectsV2Input) (*s3.ListObjectsV2Output, error) {
	if err := acquire(ctx, sem); err != nil {
		return nil, err
	}
	defer func() { <-sem }()
	return client.ListObjectsV2(ctx, in)
}

func listVersions(ctx context.Context, sem chan struct{}, client S3API, bucket, prefix string, acc *accumulator) (int, error) {
	var pfx *string
	if prefix != "" {
		pfx = aws.String(prefix)
	}
	var keyMarker, versionIDMarker *string
	pages := 0
	for {
		out, err := callListVersions(ctx, sem, client, &s3.ListObjectVersionsInput{
			Bucket:          aws.String(bucket),
			Prefix:          pfx,
			KeyMarker:       keyMarker,
			VersionIdMarker: versionIDMarker,
			MaxKeys:         aws.Int32(maxKeys),
		})
		if err != nil {
			return pages, err
		}
		pages++
		// Only object versions are counted; DeleteMarkers are explicitly excluded.
		for _, v := range out.Versions {
			acc.add(aws.ToString(v.Key), aws.ToInt64(v.Size), aws.ToTime(v.LastModified), string(v.StorageClass))
		}
		nextKey := aws.ToString(out.NextKeyMarker)
		nextVer := aws.ToString(out.NextVersionIdMarker)
		if !aws.ToBool(out.IsTruncated) || (nextKey == "" && nextVer == "") {
			return pages, nil
		}
		keyMarker = out.NextKeyMarker
		versionIDMarker = out.NextVersionIdMarker
	}
}

func callListVersions(ctx context.Context, sem chan struct{}, client S3API, in *s3.ListObjectVersionsInput) (*s3.ListObjectVersionsOutput, error) {
	if err := acquire(ctx, sem); err != nil {
		return nil, err
	}
	defer func() { <-sem }()
	return client.ListObjectVersions(ctx, in)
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

type accumulator struct {
	defaultClass storageclass.Class
	classes      []storageclass.Class
	keyPrefix    string
	byClass      map[storageclass.Class]*ClassStat
}

func newAccumulator(defaultClass storageclass.Class, classes []storageclass.Class, keyPrefix string) *accumulator {
	return &accumulator{
		defaultClass: defaultClass,
		classes:      classes,
		keyPrefix:    keyPrefix,
		byClass:      map[storageclass.Class]*ClassStat{},
	}
}

func (a *accumulator) add(key string, size int64, mod time.Time, rawClass string) {
	if a.keyPrefix != "" && !strings.HasPrefix(key, a.keyPrefix) {
		return
	}
	cl := storageclass.Class(rawClass)
	if cl == "" {
		cl = a.defaultClass
	}
	if len(a.classes) > 0 && !slices.Contains(a.classes, cl) {
		return
	}
	st, ok := a.byClass[cl]
	if !ok {
		st = &ClassStat{Class: cl}
		a.byClass[cl] = st
	}
	st.ObjectCount++
	st.SizeBytes += size
	if hasMinBillableSize(cl) && size < minBillableSizeBytes {
		st.MinSizeOverheadBytes += minBillableSizeBytes - size
	}
	if mod.After(st.LastModified) {
		st.LastModified = mod
	}
}

func (a *accumulator) merge(other *accumulator) {
	for cl, ost := range other.byClass {
		st, ok := a.byClass[cl]
		if !ok {
			cp := *ost
			a.byClass[cl] = &cp
			continue
		}
		st.ObjectCount += ost.ObjectCount
		st.SizeBytes += ost.SizeBytes
		st.MinSizeOverheadBytes += ost.MinSizeOverheadBytes
		if ost.LastModified.After(st.LastModified) {
			st.LastModified = ost.LastModified
		}
	}
}

func hasMinBillableSize(cl storageclass.Class) bool {
	return cl == storageclass.StandardIA || cl == storageclass.OneZoneIA || cl == storageclass.GlacierIR
}

func finalizeResult(b discovery.Bucket, scannedAt time.Time, acc *accumulator, pages int, err error) Result {
	res := Result{Bucket: b, ScannedAt: scannedAt}
	if pages == 0 {
		if err != nil {
			res.Problems = append(res.Problems, err.Error())
		}
		return res
	}
	res.HasData = true
	if err != nil {
		res.Partial = true
		res.Problems = append(res.Problems, fmt.Sprintf("scan incomplete: %v", err))
	}

	res.Classes = make([]ClassStat, 0, len(acc.byClass))
	for _, st := range acc.byClass {
		res.ObjectCount += st.ObjectCount
		res.SizeBytes += st.SizeBytes
		if st.LastModified.After(res.LastModified) {
			res.LastModified = st.LastModified
		}
		res.Classes = append(res.Classes, *st)
	}
	sort.Slice(res.Classes, func(i, j int) bool { return res.Classes[i].Class < res.Classes[j].Class })
	return res
}
