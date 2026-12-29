package cost

import (
	"context"
	"fmt"
	"testing"
)

func BenchmarkEstimate1000Buckets(b *testing.B) {
	regions := []string{"us-east-1", "us-west-2", "eu-west-1", "ca-central-1"}
	rates := make(map[string]RegionRates, len(regions))
	for _, r := range regions {
		rates[r] = stdRates(r)
	}
	inputs := make([]BucketInput, 0, 1000)
	for i := range 1000 {
		reg := regions[i%len(regions)]
		inputs = append(inputs, BucketInput{
			Name:     fmt.Sprintf("bucket-%04d", i),
			Region:   reg,
			HasUsage: true,
			Components: []UsageComponent{
				{Dimension: DimStandard, Bytes: int64(i+1) * BytesPerGiB},
				{Dimension: DimStandardIA, Bytes: 100 * BytesPerGiB},
				{Dimension: DimGlacier, Bytes: 500 * BytesPerGiB},
				{Dimension: DimDeepArchive, Bytes: 2000 * BytesPerGiB},
			},
		})
	}
	est := Estimator{Provider: fakeProvider{rates: rates}, Concurrency: 4}
	ctx := context.Background()

	b.ResetTimer()
	for range b.N {
		res := est.Estimate(ctx, inputs)
		if len(res.Buckets) != 1000 {
			b.Fatalf("buckets = %d, want 1000", len(res.Buckets))
		}
		for i, br := range res.Buckets {
			if !br.EstMonthlyCost.Available || br.EstMonthlyCost.Value <= 0 {
				b.Fatalf("bucket %d invalid cost: %+v", i, br.EstMonthlyCost)
			}
		}
	}
}
