package cost

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/metrics"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

const usEast1S3Fixture = `{
  "publicationDate": "2026-12-14T23:07:27Z",
  "products": {
    "STD": {"sku": "STD", "attributes": {"volumeType": "Standard", "usagetype": "TimedStorage-ByteHrs"}},
    "INTFA": {"sku": "INTFA", "attributes": {"volumeType": "Intelligent-Tiering Frequent Access", "usagetype": "TimedStorage-INT-FA-ByteHrs"}},
    "SIA": {"sku": "SIA", "attributes": {"volumeType": "Standard - Infrequent Access", "usagetype": "TimedStorage-SIA-ByteHrs"}},
    "SIASM": {"sku": "SIASM", "attributes": {"volumeType": "", "usagetype": "TimedStorage-SIA-SmObjects"}},
    "ZIA": {"sku": "ZIA", "attributes": {"volumeType": "One Zone - Infrequent Access", "usagetype": "TimedStorage-ZIA-ByteHrs"}},
    "RRS": {"sku": "RRS", "attributes": {"volumeType": "Reduced Redundancy", "usagetype": "TimedStorage-RRS-ByteHrs"}},
    "GIR": {"sku": "GIR", "attributes": {"volumeType": "Glacier Instant Retrieval", "usagetype": "TimedStorage-GIR-ByteHrs"}},
    "GLAC": {"sku": "GLAC", "attributes": {"volumeType": "Amazon Glacier", "usagetype": "TimedStorage-GlacierByteHrs"}},
    "GLACSTG": {"sku": "GLACSTG", "attributes": {"volumeType": "Amazon Glacier Staging", "usagetype": "TimedStorage-GlacierStaging"}},
    "GDASTG": {"sku": "GDASTG", "attributes": {"volumeType": "Glacier Deep Archive", "usagetype": "TimedStorage-GDA-Staging"}},
    "NOISE_ANN": {"sku": "NOISE_ANN", "attributes": {"volumeType": "Annotations", "usagetype": "Annotation-TimedStorage-ByteHrs"}},
    "NOISE_TBL": {"sku": "NOISE_TBL", "attributes": {"volumeType": "Tables", "usagetype": "Tables-TimedStorage-ByteHrs"}},
    "NOISE_VEC": {"sku": "NOISE_VEC", "attributes": {"volumeType": "Vectors", "usagetype": "Vectors-TimedStorage-ByteHrs"}},
    "NOISE_FIL": {"sku": "NOISE_FIL", "attributes": {"volumeType": "Files", "usagetype": "USE1-Files-TimedStorage-ByteHrs"}}
  },
  "terms": {
    "OnDemand": {
      "STD": {"t": {"priceDimensions": {
        "d3": {"unit": "GB-Mo", "beginRange": "512000", "endRange": "Inf", "pricePerUnit": {"USD": "0.021"}},
        "d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "51200", "pricePerUnit": {"USD": "0.023"}},
        "d2": {"unit": "GB-Mo", "beginRange": "51200", "endRange": "512000", "pricePerUnit": {"USD": "0.022"}}
      }}},
      "INTFA": {"t": {"priceDimensions": {
        "d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "51200", "pricePerUnit": {"USD": "0.023"}},
        "d2": {"unit": "GB-Mo", "beginRange": "51200", "endRange": "512000", "pricePerUnit": {"USD": "0.022"}},
        "d3": {"unit": "GB-Mo", "beginRange": "512000", "endRange": "Inf", "pricePerUnit": {"USD": "0.021"}}
      }}},
      "SIA": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.0125"}}}}},
      "SIASM": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.0125"}}}}},
      "ZIA": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.01"}}}}},
      "RRS": {"t": {"priceDimensions": {
        "d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "1024", "pricePerUnit": {"USD": "0.024"}},
        "d2": {"unit": "GB-Mo", "beginRange": "1024", "endRange": "51200", "pricePerUnit": {"USD": "0.0236"}},
        "d3": {"unit": "GB-Mo", "beginRange": "51200", "endRange": "512000", "pricePerUnit": {"USD": "0.0232"}},
        "d4": {"unit": "GB-Mo", "beginRange": "512000", "endRange": "1024000", "pricePerUnit": {"USD": "0.0228"}},
        "d5": {"unit": "GB-Mo", "beginRange": "1024000", "endRange": "5120000", "pricePerUnit": {"USD": "0.0224"}},
        "d6": {"unit": "GB-Mo", "beginRange": "5120000", "endRange": "Inf", "pricePerUnit": {"USD": "0.022"}}
      }}},
      "GIR": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.004"}}}}},
      "GLAC": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.0036"}}}}},
      "GLACSTG": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.021"}}}}},
      "GDASTG": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.021"}}}}},
      "NOISE_ANN": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "9.99"}}}}},
      "NOISE_TBL": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "9.99"}}}}},
      "NOISE_VEC": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "9.99"}}}}},
      "NOISE_FIL": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "9.99"}}}}}
    }
  }
}`

const caCentral1S3Fixture = `{
  "publicationDate": "2026-12-14T23:07:27Z",
  "products": {
    "STD": {"sku": "STD", "attributes": {"volumeType": "Standard", "usagetype": "CAN1-TimedStorage-ByteHrs"}},
    "SIA": {"sku": "SIA", "attributes": {"volumeType": "Standard - Infrequent Access", "usagetype": "CAN1-TimedStorage-SIA-ByteHrs"}}
  },
  "terms": {
    "OnDemand": {
      "STD": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.025"}}}}},
      "SIA": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.0138"}}}}}
    }
  }
}`

const usEast1GDAFixture = `{
  "publicationDate": "2026-12-15T00:00:00Z",
  "products": {
    "GDA": {"sku": "GDA", "attributes": {"volumeType": "Glacier Deep Archive", "usagetype": "TimedStorage-GDA-ByteHrs"}},
    "REQ": {"sku": "REQ", "attributes": {"volumeType": "", "usagetype": "Requests-GDA-Tier1"}}
  },
  "terms": {
    "OnDemand": {
      "GDA": {"t": {"priceDimensions": {"d1": {"unit": "GB-Mo", "beginRange": "0", "endRange": "Inf", "pricePerUnit": {"USD": "0.00099"}}}}}
    }
  }
}`

func TestPriceListClientParsesPrefixesNoiseAndFallbacks(t *testing.T) {
	var gdaHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/offers/v1.0/aws/AmazonS3/current/us-east-1/index.json":
			_, _ = fmt.Fprint(w, usEast1S3Fixture)
		case "/offers/v1.0/aws/AmazonS3/current/ca-central-1/index.json":
			_, _ = fmt.Fprint(w, caCentral1S3Fixture)
		case "/offers/v1.0/aws/AmazonS3GlacierDeepArchive/current/us-east-1/index.json":
			gdaHits.Add(1)
			_, _ = fmt.Fprint(w, usEast1GDAFixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &PriceListClient{BaseURL: srv.URL, HTTPClient: srv.Client()}

	// Without needDeepArchive, Glacier Deep Archive offer must not be fetched.
	us, err := c.Rates(context.Background(), "us-east-1", false)
	if err != nil {
		t.Fatalf("us-east-1 rates: %v", err)
	}
	if gdaHits.Load() != 0 {
		t.Errorf("deep archive offer should not be fetched when not needed, hits=%d", gdaHits.Load())
	}
	if len(us.Rates[DimStandard]) != 3 || us.Rates[DimStandard][0].BeginGB != 0 || !math.IsInf(us.Rates[DimStandard][2].EndGB, 1) {
		t.Errorf("Standard tiers not sorted/parsed: %+v", us.Rates[DimStandard])
	}
	// Missing explicit GIR SmObjects SKU should fall back to GIR base rate.
	if got := us.Rates[DimGlacierIRSmall]; len(got) != 1 || got[0].PricePerGBMo != 0.004 {
		t.Errorf("DimGlacierIRSmall fallback = %+v", got)
	}

	// With needDeepArchive=true, Deep Archive offer is fetched and merged.
	usGDA, err := c.Rates(context.Background(), "us-east-1", true)
	if err != nil {
		t.Fatalf("us-east-1 rates with GDA: %v", err)
	}
	if gdaHits.Load() != 1 || usGDA.Rates[DimDeepArchive][0].PricePerGBMo != 0.00099 {
		t.Errorf("GDA hits=%d, rate=%+v", gdaHits.Load(), usGDA.Rates[DimDeepArchive])
	}
	if usGDA.PublishedAt != "2026-12-15T00:00:00Z" {
		t.Errorf("PublishedAt = %q, want latest offer date", usGDA.PublishedAt)
	}

	// Regional prefix (CAN1-) is stripped.
	ca, err := c.Rates(context.Background(), "ca-central-1", false)
	if err != nil {
		t.Fatalf("ca-central-1 rates: %v", err)
	}
	if ca.Rates[DimStandard][0].PricePerGBMo != 0.025 || ca.Rates[DimStandardIASmall][0].PricePerGBMo != 0.0138 {
		t.Errorf("ca-central-1 rates = %+v", ca.Rates)
	}
}

func TestPriceListClientCachesConcurrentRequests(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = fmt.Fprint(w, caCentral1S3Fixture)
	}))
	defer srv.Close()

	c := &PriceListClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Rates(context.Background(), "ca-central-1", false); err != nil {
				t.Errorf("Rates: %v", err)
			}
		}()
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Errorf("expected 1 HTTP fetch due to caching/dedup, got %d", hits.Load())
	}
}

func TestPriceListClientErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "no-usd"):
			_, _ = fmt.Fprint(w, `{"products":{"S":{"sku":"S","attributes":{"volumeType":"Standard","usagetype":"TimedStorage-ByteHrs"}}},"terms":{"OnDemand":{"S":{"t":{"priceDimensions":{"d":{"unit":"GB-Mo","beginRange":"0","endRange":"Inf","pricePerUnit":{"EUR":"0.02"}}}}}}}}`)
		case strings.Contains(r.URL.Path, "err-500"):
			http.Error(w, "boom", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &PriceListClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
	if _, err := c.Rates(context.Background(), "us-east-1/evil", false); err == nil {
		t.Error("invalid region must be rejected")
	}
	if _, err := c.Rates(context.Background(), "eu-west-1", false); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("expected 404 error, got %v", err)
	}
	if _, err := c.Rates(context.Background(), "err-500", false); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("expected 500 error, got %v", err)
	}
	if _, err := c.Rates(context.Background(), "no-usd", false); err == nil || !strings.Contains(err.Error(), "USD") {
		t.Errorf("expected missing USD error, got %v", err)
	}
}

type fakeProvider struct {
	rates map[string]RegionRates
	errs  map[string]error
}

func (f fakeProvider) Rates(_ context.Context, region string, _ bool) (RegionRates, error) {
	if err, ok := f.errs[region]; ok {
		return RegionRates{}, err
	}
	rr, ok := f.rates[region]
	if !ok {
		return RegionRates{}, fmt.Errorf("missing region %s", region)
	}
	return rr, nil
}

func stdRates(region string) RegionRates {
	stdTiers := []Tier{
		{0, 51200, 0.023},
		{51200, 512000, 0.022},
		{512000, math.Inf(1), 0.021},
	}
	rrsTiers := []Tier{
		{0, 1024, 0.024},
		{1024, 51200, 0.0236},
		{51200, 512000, 0.0232},
		{512000, 1024000, 0.0228},
		{1024000, 5120000, 0.0224},
		{5120000, math.Inf(1), 0.022},
	}
	return RegionRates{
		Region:      region,
		Currency:    "USD",
		PublishedAt: "2026-12-14T23:07:27Z",
		Rates: map[Dimension][]Tier{
			DimStandard:          stdTiers,
			DimIntFA:             stdTiers,
			DimIntIA:             {{0, math.Inf(1), 0.0125}},
			DimIntAA:             {{0, math.Inf(1), 0.0036}},
			DimIntAIA:            {{0, math.Inf(1), 0.004}},
			DimIntDAA:            {{0, math.Inf(1), 0.00099}},
			DimStandardIA:        {{0, math.Inf(1), 0.0125}},
			DimStandardIASmall:   {{0, math.Inf(1), 0.0125}},
			DimOneZoneIA:         {{0, math.Inf(1), 0.01}},
			DimOneZoneIASmall:    {{0, math.Inf(1), 0.01}},
			DimReducedRedundancy: rrsTiers,
			DimGlacierIR:         {{0, math.Inf(1), 0.004}},
			DimGlacierIRSmall:    {{0, math.Inf(1), 0.004}},
			DimGlacier:           {{0, math.Inf(1), 0.0036}},
			DimGlacierStaging:    {{0, math.Inf(1), 0.021}},
			DimDeepArchive:       {{0, math.Inf(1), 0.00099}},
			DimDeepArchiveStg:    {{0, math.Inf(1), 0.021}},
		},
	}
}

func approxEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestEvalTiersBoundaries(t *testing.T) {
	std := stdRates("us-east-1").Rates[DimStandard]
	rrs := stdRates("us-east-1").Rates[DimReducedRedundancy]

	tests := []struct {
		name  string
		gb    float64
		tiers []Tier
		want  float64
	}{
		{"zero", 0, std, 0},
		{"exact 50 TiB", 51200, std, 51200 * 0.023},
		{"straddle 50 TiB", 60000, std, 51200*0.023 + 8800*0.022},
		{"straddle 500 TiB", 600000, std, 51200*0.023 + 460800*0.022 + 88000*0.021},
		{"RRS 6 tiers", 5200000, rrs,
			1024*0.024 + (51200-1024)*0.0236 + (512000-51200)*0.0232 +
				(1024000-512000)*0.0228 + (5120000-1024000)*0.0224 + (5200000-5120000)*0.022},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := evalTiers(tt.gb, tt.tiers); !approxEqual(got, tt.want, 1e-6) {
				t.Errorf("evalTiers(%v) = %.6f, want %.6f", tt.gb, got, tt.want)
			}
		})
	}
}

func TestEstimatorSharedRegionalTierAllocation(t *testing.T) {
	est := Estimator{
		Provider:    fakeProvider{rates: map[string]RegionRates{"us-east-1": stdRates("us-east-1")}},
		Concurrency: 2,
	}
	inputs := []BucketInput{
		{Name: "a", Region: "us-east-1", HasUsage: true, Components: []UsageComponent{{Dimension: DimStandard, Bytes: 30000 * BytesPerGiB}}},
		{Name: "b", Region: "us-east-1", HasUsage: true, Components: []UsageComponent{{Dimension: DimIntFA, Bytes: 30000 * BytesPerGiB}}},
	}
	res := est.Estimate(context.Background(), inputs)
	wantTotal := 51200*0.023 + 8800*0.022
	gotA := res.Buckets[0].EstMonthlyCost.Value
	gotB := res.Buckets[1].EstMonthlyCost.Value
	if !approxEqual(gotA, wantTotal/2, 1e-6) || !approxEqual(gotB, wantTotal/2, 1e-6) {
		t.Errorf("got A=%.6f B=%.6f, want each %.6f", gotA, gotB, wantTotal/2)
	}
	if !approxEqual(gotA+gotB, wantTotal, 1e-6) {
		t.Errorf("sum %.6f != total %.6f", gotA+gotB, wantTotal)
	}
}

func TestFromMetricsUsageMapsAllStorageTypesAndOverhead(t *testing.T) {
	var comps []metrics.Component
	for st := range cloudWatchDimensions {
		comps = append(comps, metrics.Component{
			StorageType: st,
			Class:       storageclass.Standard,
			Overhead:    strings.Contains(st, "Overhead") || strings.Contains(st, "Staging"),
			Bytes:       BytesPerGiB,
		})
	}
	u := metrics.Usage{
		Bucket:     discovery.Bucket{Name: "all", Region: "us-east-1"},
		HasSize:    true,
		Components: comps,
	}
	in := FromMetricsUsage(u, nil)
	if len(in.Components) != len(cloudWatchDimensions) || len(in.Unpriceable) != 0 {
		t.Fatalf("got %d components, %d unpriceable", len(in.Components), len(in.Unpriceable))
	}

	// Verify specific overhead dimensions map to the right billing rate.
	checks := map[string]Dimension{
		"GlacierS3ObjectOverhead":     DimStandard,
		"GlacierObjectOverhead":       DimGlacier,
		"GlacierStagingStorage":       DimGlacierStaging,
		"DeepArchiveS3ObjectOverhead": DimStandard,
		"DeepArchiveObjectOverhead":   DimDeepArchive,
		"DeepArchiveStagingStorage":   DimDeepArchiveStg,
		"StandardIASizeOverhead":      DimStandardIASmall,
	}
	for st, want := range checks {
		if got := cloudWatchDimensions[st]; got != want {
			t.Errorf("%s mapped to %s, want %s", st, got, want)
		}
	}

	res := (Estimator{
		Provider: fakeProvider{rates: map[string]RegionRates{"us-east-1": stdRates("us-east-1")}},
	}).Estimate(context.Background(), []BucketInput{in})
	b := res.Buckets[0].EstMonthlyCost
	if !b.Available || b.Partial || b.Value <= 0 {
		t.Errorf("expected exact positive cost, got %+v", b)
	}
	if !strings.Contains(strings.Join(res.Notes, " "), "overhead") {
		t.Errorf("notes should disclose overhead inclusion: %v", res.Notes)
	}
}

func TestEstimatorUnknownPartialEmptyAndFilteredNotes(t *testing.T) {
	rr := stdRates("us-east-1")
	delete(rr.Rates, DimExpressOneZone)
	est := Estimator{
		Provider: fakeProvider{
			rates: map[string]RegionRates{"us-east-1": rr},
			errs:  map[string]error{"eu-west-1": fmt.Errorf("offline")},
		},
		Filtered: true,
	}
	inputs := []BucketInput{
		{Name: "empty", Region: "us-east-1", HasUsage: true},
		{Name: "no-usage", Region: "us-east-1", HasUsage: false, UnavailableReason: "no metric"},
		{Name: "no-region", Region: "", HasUsage: true},
		{Name: "region-err", Region: "eu-west-1", HasUsage: true, Components: []UsageComponent{{Dimension: DimStandard, Bytes: BytesPerGiB}}},
		{Name: "partial", Region: "us-east-1", HasUsage: true, Components: []UsageComponent{
			{Dimension: DimStandard, Bytes: BytesPerGiB},
			{Dimension: DimExpressOneZone, Bytes: BytesPerGiB},
		}},
		{Name: "only-unknown", Region: "us-east-1", HasUsage: true, Components: []UsageComponent{{Dimension: DimExpressOneZone, Bytes: BytesPerGiB}}},
	}
	res := est.Estimate(context.Background(), inputs)
	if got := res.Buckets[0].EstMonthlyCost; !got.Available || got.Partial || got.Value != 0 {
		t.Errorf("empty bucket should be exact $0.00, got %+v", got)
	}
	if got := res.Buckets[1].EstMonthlyCost; got.Available || got.Reason != "no metric" {
		t.Errorf("no-usage bucket = %+v", got)
	}
	if got := res.Buckets[2].EstMonthlyCost; got.Available {
		t.Errorf("no-region bucket = %+v", got)
	}
	if got := res.Buckets[3].EstMonthlyCost; got.Available || len(res.Issues) != 1 {
		t.Errorf("region-err bucket = %+v, issues = %+v", got, res.Issues)
	}
	if got := res.Buckets[4].EstMonthlyCost; !got.Available || !got.Partial || !approxEqual(got.Value, 0.023, 1e-9) {
		t.Errorf("partial bucket = %+v", got)
	}
	if got := res.Buckets[5].EstMonthlyCost; got.Available {
		t.Errorf("only-unknown bucket = %+v", got)
	}
	joined := strings.Join(res.Notes, " ")
	for _, want := range []string{"USD", "2026-12-14", "API requests", "active filters"} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes missing %q: %s", want, joined)
		}
	}
}

func TestFromClassUsageOverheadAndUnpriceable(t *testing.T) {
	rr := stdRates("us-east-1")
	rr.Rates[DimExpressOneZone] = []Tier{{0, math.Inf(1), 0.11}}

	in := FromClassUsage("live-bkt", "us-east-1", true, "", []ClassUsage{
		{Class: storageclass.StandardIA, ObjectCount: 1, SizeBytes: 10 * 1024, MinSizeOverheadBytes: 118 * 1024},
		{Class: storageclass.Glacier, ObjectCount: 2, SizeBytes: 1024},
		{Class: storageclass.ExpressOneZone, ObjectCount: 1, SizeBytes: BytesPerGiB},
		{Class: storageclass.IntelligentTiering, ObjectCount: 1, SizeBytes: BytesPerGiB},
	}, nil)

	if len(in.Unpriceable) != 1 || !strings.Contains(in.Unpriceable[0], "Intelligent-Tiering") {
		t.Fatalf("expected Intelligent-Tiering unpriceable warning, got %v", in.Unpriceable)
	}

	var gotGlacierArchOH, gotGlacierStdOH, gotSIAPad int64
	for _, c := range in.Components {
		if !c.Overhead {
			continue
		}
		switch c.Dimension {
		case DimGlacier:
			gotGlacierArchOH += c.Bytes
		case DimStandard:
			gotGlacierStdOH += c.Bytes
		case DimStandardIASmall:
			gotSIAPad += c.Bytes
		}
	}
	if gotSIAPad != 118*1024 || gotGlacierArchOH != 64*1024 || gotGlacierStdOH != 16*1024 {
		t.Errorf("overhead mismatch: siaPad=%d glacierArch=%d glacierStd=%d", gotSIAPad, gotGlacierArchOH, gotGlacierStdOH)
	}

	res := (Estimator{Provider: fakeProvider{rates: map[string]RegionRates{"us-east-1": rr}}}).
		Estimate(context.Background(), []BucketInput{in})
	b := res.Buckets[0].EstMonthlyCost
	if !b.Available || !b.Partial || b.Value <= 0 {
		t.Errorf("expected partial positive cost due to Intelligent-Tiering, got %+v", b)
	}
	joinedNotes := strings.Join(res.Notes, " ")
	if !strings.Contains(joinedNotes, "overhead") {
		t.Errorf("notes should mention overhead: %s", joinedNotes)
	}
	if strings.Contains(joinedNotes, "CloudWatch") {
		t.Errorf("overhead note should not mention CloudWatch: %s", joinedNotes)
	}
}
