package metrics

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
)

func BenchmarkCollect1000Buckets(b *testing.B) {
	regions := []string{"us-east-1", "us-west-2", "eu-west-1", "ca-central-1"}
	fakes := make(map[string]*fakeCW, len(regions))
	buckets := make([]discovery.Bucket, 0, 1000)

	for _, reg := range regions {
		f := &fakeCW{data: map[stream][]pt{}, listPageLen: 1000}
		for i := range 250 {
			name := fmt.Sprintf("%s-bucket-%03d", reg, i)
			buckets = append(buckets, gp(name, reg))
			sizeStream := stream{"BucketSizeBytes", name, "StandardStorage"}
			cntStream := stream{"NumberOfObjects", name, "AllStorageTypes"}
			f.streams = append(f.streams, sizeStream, cntStream)
			f.data[sizeStream] = []pt{{day(23), float64((i + 1) * 1024)}}
			f.data[cntStream] = []pt{{day(23), float64(i + 10)}}
		}
		fakes[reg] = f
	}

	c := Collector{
		ClientFor:   func(region string) CloudWatchAPI { return fakes[region] },
		Concurrency: 4,
		Now:         func() time.Time { return now },
	}
	ctx := context.Background()

	b.ResetTimer()
	for range b.N {
		usages, issues := c.Collect(ctx, buckets)
		if len(issues) != 0 {
			b.Fatalf("unexpected issues: %+v", issues)
		}
		if len(usages) != 1000 {
			b.Fatalf("usages = %d, want 1000", len(usages))
		}
		for i, u := range usages {
			if !u.HasSize || u.ObjectCount == nil {
				b.Fatalf("bucket %d missing metrics: %+v", i, u)
			}
		}
	}
}
