package live

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

type objEntry struct {
	key     string
	size    int64
	mod     time.Time
	class   string
	version string
	delete  bool
}

type fakeS3 struct {
	objects       []objEntry
	pageSize      int
	errOnPrefix   map[string]error
	errAfterPages map[string]int
	mu            sync.Mutex
	callsByPrefix map[string]int
	sawPrefixes   []string
	sawMarkers    int
	inFlight      atomic.Int32
	peakInFlight  atomic.Int32
	delay         time.Duration
}

func newFakeS3(pageSize int, objs ...objEntry) *fakeS3 {
	cp := append([]objEntry(nil), objs...)
	sort.SliceStable(cp, func(i, j int) bool { return cp[i].key < cp[j].key })
	return &fakeS3{
		objects:       cp,
		pageSize:      pageSize,
		callsByPrefix: map[string]int{},
	}
}

func (f *fakeS3) trackEnter(prefix string) error {
	cur := f.inFlight.Add(1)
	for {
		peak := f.peakInFlight.Load()
		if cur <= peak || f.peakInFlight.CompareAndSwap(peak, cur) {
			break
		}
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callsByPrefix[prefix]++
	f.sawPrefixes = append(f.sawPrefixes, prefix)
	if err := f.errOnPrefix[prefix]; err != nil {
		return err
	}
	if after, ok := f.errAfterPages[prefix]; ok && f.callsByPrefix[prefix] > after {
		return errors.New("injected page error")
	}
	return nil
}

func (f *fakeS3) filterEntries(prefix, delimiter string, includeDeletes bool) (items []objEntry, common []string) {
	seen := map[string]bool{}
	for _, o := range f.objects {
		if o.delete && !includeDeletes {
			continue
		}
		if !strings.HasPrefix(o.key, prefix) {
			continue
		}
		if delimiter != "" {
			rest := strings.TrimPrefix(o.key, prefix)
			if idx := strings.Index(rest, delimiter); idx >= 0 {
				cp := prefix + rest[:idx+len(delimiter)]
				if !seen[cp] {
					seen[cp] = true
					common = append(common, cp)
				}
				continue
			}
		}
		items = append(items, o)
	}
	sort.Strings(common)
	return items, common
}

func (f *fakeS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	prefix := aws.ToString(in.Prefix)
	if err := f.trackEnter(prefix); err != nil {
		f.inFlight.Add(-1)
		return nil, err
	}
	defer f.inFlight.Add(-1)

	delim := aws.ToString(in.Delimiter)
	items, common := f.filterEntries(prefix, delim, false)
	ps := f.pageSize
	if ps <= 0 {
		ps = 1000
	}
	offset := 0
	if in.ContinuationToken != nil {
		if _, err := fmt.Sscanf(*in.ContinuationToken, "%d", &offset); err != nil {
			return nil, err
		}
	}
	total := len(items) + len(common)
	end := min(offset+ps, total)
	out := &s3.ListObjectsV2Output{}
	for idx := offset; idx < end; idx++ {
		if idx < len(items) {
			o := items[idx]
			out.Contents = append(out.Contents, types.Object{
				Key:          aws.String(o.key),
				Size:         aws.Int64(o.size),
				LastModified: aws.Time(o.mod),
				StorageClass: types.ObjectStorageClass(o.class),
			})
		} else {
			out.CommonPrefixes = append(out.CommonPrefixes, types.CommonPrefix{Prefix: aws.String(common[idx-len(items)])})
		}
	}
	if end < total {
		out.IsTruncated = aws.Bool(true)
		out.NextContinuationToken = aws.String(fmt.Sprint(end))
	}
	return out, nil
}

func (f *fakeS3) ListObjectVersions(_ context.Context, in *s3.ListObjectVersionsInput, _ ...func(*s3.Options)) (*s3.ListObjectVersionsOutput, error) {
	prefix := aws.ToString(in.Prefix)
	if err := f.trackEnter(prefix); err != nil {
		f.inFlight.Add(-1)
		return nil, err
	}
	defer f.inFlight.Add(-1)

	delim := aws.ToString(in.Delimiter)
	items, common := f.filterEntries(prefix, delim, true)
	ps := f.pageSize
	if ps <= 0 {
		ps = 1000
	}
	offset := 0
	if in.KeyMarker != nil || in.VersionIdMarker != nil {
		f.mu.Lock()
		f.sawMarkers++
		f.mu.Unlock()
		if in.VersionIdMarker != nil {
			if _, err := fmt.Sscanf(*in.VersionIdMarker, "%d", &offset); err != nil {
				return nil, err
			}
		}
	}
	total := len(items) + len(common)
	end := min(offset+ps, total)
	out := &s3.ListObjectVersionsOutput{}
	for idx := offset; idx < end; idx++ {
		if idx < len(items) {
			o := items[idx]
			if o.delete {
				out.DeleteMarkers = append(out.DeleteMarkers, types.DeleteMarkerEntry{Key: aws.String(o.key)})
				continue
			}
			out.Versions = append(out.Versions, types.ObjectVersion{
				Key:          aws.String(o.key),
				VersionId:    aws.String(o.version),
				Size:         aws.Int64(o.size),
				LastModified: aws.Time(o.mod),
				StorageClass: types.ObjectVersionStorageClass(o.class),
			})
		} else {
			out.CommonPrefixes = append(out.CommonPrefixes, types.CommonPrefix{Prefix: aws.String(common[idx-len(items)])})
		}
	}
	if end < total {
		out.IsTruncated = aws.Bool(true)
		out.NextKeyMarker = aws.String("k")
		out.NextVersionIdMarker = aws.String(fmt.Sprint(end))
	}
	return out, nil
}

func gp(name, region string) discovery.Bucket {
	return discovery.Bucket{Name: name, Region: region, Type: discovery.GeneralPurpose}
}

func TestScanShardedAndSequentialMatch(t *testing.T) {
	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(48 * time.Hour)
	objs := []objEntry{
		{key: "root.txt", size: 10, mod: t1},
		{key: "a/1", size: 100, mod: t1, class: "STANDARD"},
		{key: "a/2", size: 10 * 1024, mod: t2, class: "STANDARD_IA"},
		{key: "b/1", size: 200 * 1024, mod: t1, class: "STANDARD_IA"},
		{key: "c/sub/1", size: 50, mod: t1, class: "GLACIER"},
	}
	fake := newFakeS3(10, objs...)
	fake.delay = 5 * time.Millisecond

	seq := (Scanner{ClientFor: func(string) S3API { return fake }, Concurrency: 1}).
		Scan(context.Background(), []discovery.Bucket{gp("b", "us-east-1")}, Options{})[0]
	sharded := (Scanner{ClientFor: func(string) S3API { return fake }, Concurrency: 2}).
		Scan(context.Background(), []discovery.Bucket{gp("b", "us-east-1")}, Options{})[0]

	if fake.peakInFlight.Load() > 2 {
		t.Errorf("peak concurrency %d exceeded limit 2", fake.peakInFlight.Load())
	}
	wantSize := int64(10 + 100 + 10*1024 + 200*1024 + 50)
	for name, r := range map[string]Result{"seq": seq, "sharded": sharded} {
		if !r.HasData || r.Partial || r.ObjectCount != 5 || r.SizeBytes != wantSize || !r.LastModified.Equal(t2) {
			t.Errorf("%s result = %+v (want count=5 size=%d mod=%v)", name, r, wantSize, t2)
		}
		var siaPad int64
		for _, cl := range r.Classes {
			if cl.Class == storageclass.StandardIA {
				siaPad = cl.MinSizeOverheadBytes
			}
		}
		if siaPad != 118*1024 {
			t.Errorf("%s SIA MinSizeOverheadBytes = %d, want %d", name, siaPad, 118*1024)
		}
	}
}

func TestScanTruncatedProbeFallsBackWithoutDuplicates(t *testing.T) {
	t1 := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	objs := []objEntry{
		{key: "p1/a", size: 10, mod: t1},
		{key: "p2/a", size: 20, mod: t1},
		{key: "p3/a", size: 30, mod: t1},
	}
	// pageSize=2 causes delimited probe to return IsTruncated=true.
	fake := newFakeS3(2, objs...)
	r := (Scanner{ClientFor: func(string) S3API { return fake }, Concurrency: 4}).
		Scan(context.Background(), []discovery.Bucket{gp("b", "us-east-1")}, Options{})[0]
	if !r.HasData || r.Partial || r.ObjectCount != 3 || r.SizeBytes != 60 {
		t.Errorf("got %+v, want count=3 size=60", r)
	}
}

func TestScanAllVersionsExcludesDeleteMarkersAndUsesBothMarkers(t *testing.T) {
	t1 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	fake := newFakeS3(2,
		objEntry{key: "f", size: 10, mod: t1, version: "v1"},
		objEntry{key: "f", size: 20, mod: t1.Add(time.Hour), version: "v2", class: "GLACIER"},
		objEntry{key: "f", delete: true},
		objEntry{key: "g", size: 30, mod: t1, version: "v3"},
	)
	r := (Scanner{ClientFor: func(string) S3API { return fake }, Concurrency: 1}).
		Scan(context.Background(), []discovery.Bucket{gp("b", "us-east-1")}, Options{Versions: config.VersionsAll})[0]
	if !r.HasData || r.Partial || r.ObjectCount != 3 || r.SizeBytes != 60 {
		t.Errorf("got %+v, want 3 versions totaling 60 bytes (delete marker excluded)", r)
	}
	if fake.sawMarkers == 0 {
		t.Error("expected KeyMarker/VersionIdMarker pagination")
	}
}

func TestScanClassFilter(t *testing.T) {
	t1 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	fake := newFakeS3(10,
		objEntry{key: "std", size: 10, mod: t1},
		objEntry{key: "rr", size: 20, mod: t1, class: "REDUCED_REDUNDANCY"},
	)
	r := (Scanner{ClientFor: func(string) S3API { return fake }, Concurrency: 1}).
		Scan(context.Background(), []discovery.Bucket{gp("b", "us-east-1")}, Options{Classes: []storageclass.Class{storageclass.ReducedRedundancy}})[0]
	if r.ObjectCount != 1 || r.SizeBytes != 20 || len(r.Classes) != 1 || r.Classes[0].Class != storageclass.ReducedRedundancy {
		t.Errorf("got %+v", r)
	}
}

func TestScanDirectoryBucketRules(t *testing.T) {
	t1 := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	dir := discovery.Bucket{Name: "fast--use1-az4--x-s3", Region: "us-east-1", Type: discovery.Directory}
	fake := newFakeS3(10,
		objEntry{key: "logs/app-1.log", size: 100, mod: t1},
		objEntry{key: "logs/other.log", size: 999, mod: t1},
	)
	s := Scanner{ClientFor: func(string) S3API { return fake }, Concurrency: 4}

	// --versions all must be rejected without calling S3.
	rAll := s.Scan(context.Background(), []discovery.Bucket{dir}, Options{Versions: config.VersionsAll})[0]
	if rAll.HasData || len(rAll.Problems) == 0 || len(fake.sawPrefixes) != 0 {
		t.Errorf("directory --versions all = %+v, sawPrefixes=%v", rAll, fake.sawPrefixes)
	}

	// Non-slash prefix queries parent "logs/" and filters client-side.
	r := s.Scan(context.Background(), []discovery.Bucket{dir}, Options{Prefix: "logs/app"})[0]
	if !r.HasData || r.ObjectCount != 1 || r.SizeBytes != 100 || r.Classes[0].Class != storageclass.ExpressOneZone {
		t.Errorf("directory scan = %+v", r)
	}
	if len(fake.sawPrefixes) != 1 || fake.sawPrefixes[0] != "logs/" {
		t.Errorf("expected directory API prefix logs/, got %v", fake.sawPrefixes)
	}
}

func TestScanFailuresEmptyAndCancellation(t *testing.T) {
	t.Run("page 1 error leaves HasData false", func(t *testing.T) {
		f1 := newFakeS3(10)
		f1.errOnPrefix = map[string]error{"": errors.New("AccessDenied")}
		r1 := (Scanner{ClientFor: func(string) S3API { return f1 }, Concurrency: 1}).
			Scan(context.Background(), []discovery.Bucket{gp("b", "us-east-1")}, Options{})[0]
		if r1.HasData || len(r1.Problems) == 0 {
			t.Errorf("page 1 error = %+v", r1)
		}
	})

	t.Run("page 2 error marks scan partial", func(t *testing.T) {
		t1 := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
		f2 := newFakeS3(1, objEntry{key: "a", size: 5, mod: t1}, objEntry{key: "b", size: 6, mod: t1})
		f2.errAfterPages = map[string]int{"": 1}
		r2 := (Scanner{ClientFor: func(string) S3API { return f2 }, Concurrency: 1}).
			Scan(context.Background(), []discovery.Bucket{gp("b", "us-east-1")}, Options{})[0]
		if !r2.HasData || !r2.Partial || r2.ObjectCount != 1 {
			t.Errorf("page 2 error = %+v", r2)
		}
	})

	f3 := newFakeS3(10)
	t.Run("empty bucket", func(t *testing.T) {
		r3 := (Scanner{ClientFor: func(string) S3API { return f3 }, Concurrency: 2}).
			Scan(context.Background(), []discovery.Bucket{gp("empty", "us-east-1")}, Options{})[0]
		if !r3.HasData || r3.Partial || r3.ObjectCount != 0 || r3.SizeBytes != 0 || !r3.LastModified.IsZero() {
			t.Errorf("empty bucket = %+v", r3)
		}
	})

	t.Run("unknown region", func(t *testing.T) {
		r4 := (Scanner{ClientFor: func(string) S3API { return f3 }, Concurrency: 1}).
			Scan(context.Background(), []discovery.Bucket{gp("no-reg", "")}, Options{})[0]
		if r4.HasData || len(r4.Problems) == 0 {
			t.Errorf("unknown region = %+v", r4)
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r5 := (Scanner{ClientFor: func(string) S3API { return f3 }, Concurrency: 2}).
			Scan(ctx, []discovery.Bucket{gp("b", "us-east-1")}, Options{})[0]
		if r5.HasData || len(r5.Problems) == 0 {
			t.Errorf("cancelled scan = %+v", r5)
		}
	})
}

type benchS3 struct {
	pages int
	page  []types.Object
}

func (b *benchS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	idx := 0
	if in.ContinuationToken != nil {
		if _, err := fmt.Sscanf(*in.ContinuationToken, "%d", &idx); err != nil {
			return nil, err
		}
	}
	out := &s3.ListObjectsV2Output{Contents: b.page}
	if idx+1 < b.pages {
		out.IsTruncated = aws.Bool(true)
		out.NextContinuationToken = aws.String(fmt.Sprint(idx + 1))
	}
	return out, nil
}

func (*benchS3) ListObjectVersions(context.Context, *s3.ListObjectVersionsInput, ...func(*s3.Options)) (*s3.ListObjectVersionsOutput, error) {
	return &s3.ListObjectVersionsOutput{}, nil
}

func BenchmarkScan1MObjects(b *testing.B) {
	mod := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	page := make([]types.Object, 1000)
	for i := range page {
		page[i] = types.Object{
			Key:          aws.String("k"),
			Size:         aws.Int64(1024),
			LastModified: aws.Time(mod),
			StorageClass: types.ObjectStorageClassStandard,
		}
	}
	client := &benchS3{pages: 1000, page: page}
	s := Scanner{ClientFor: func(string) S3API { return client }, Concurrency: 1}
	buckets := []discovery.Bucket{gp("million", "us-east-1")}
	b.ResetTimer()
	for range b.N {
		r := s.Scan(context.Background(), buckets, Options{})[0]
		if r.ObjectCount != 1_000_000 {
			b.Fatalf("count = %d, want 1000000", r.ObjectCount)
		}
	}
}
