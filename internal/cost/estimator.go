package cost

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/blissfulcat/coveo-online-assessment/internal/metrics"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

// UsageComponent is one billable storage byte component of a bucket.
type UsageComponent struct {
	Dimension Dimension
	Bytes     int64
	Overhead  bool
}

// BucketInput holds the storage inputs needed to estimate one bucket's cost.
type BucketInput struct {
	Name              string
	Region            string
	HasUsage          bool
	UnavailableReason string
	Components        []UsageComponent
	Unpriceable       []string
}

// BucketResult is the estimated monthly storage cost for one bucket.
type BucketResult struct {
	EstMonthlyCost model.Optional[float64]
	Issues         []string
}

// Result is the output of estimating a set of buckets.
type Result struct {
	Currency string
	Buckets  []BucketResult
	Issues   []model.Issue
	Notes    []string
}

// Estimator computes monthly storage costs with regional tier allocation.
type Estimator struct {
	Provider    RateProvider
	Concurrency int
	// Filtered indicates active CLI filters, which affect account-wide tiering.
	Filtered bool
}

var cloudWatchDimensions = map[string]Dimension{
	"StandardStorage":                     DimStandard,
	"IntelligentTieringFAStorage":         DimIntFA,
	"IntelligentTieringIAStorage":         DimIntIA,
	"IntelligentTieringAAStorage":         DimIntAA,
	"IntelligentTieringAIAStorage":        DimIntAIA,
	"IntelligentTieringDAAStorage":        DimIntDAA,
	"StandardIAStorage":                   DimStandardIA,
	"StandardIASizeOverhead":              DimStandardIASmall,
	"StandardIAObjectOverhead":            DimStandardIA,
	"OneZoneIAStorage":                    DimOneZoneIA,
	"OneZoneIASizeOverhead":               DimOneZoneIASmall,
	"ReducedRedundancyStorage":            DimReducedRedundancy,
	"GlacierInstantRetrievalStorage":      DimGlacierIR,
	"GlacierInstantRetrievalSizeOverhead": DimGlacierIRSmall,
	"GlacierStorage":                      DimGlacier,
	"GlacierStagingStorage":               DimGlacierStaging,
	"GlacierObjectOverhead":               DimGlacier,
	"GlacierS3ObjectOverhead":             DimStandard,
	"DeepArchiveStorage":                  DimDeepArchive,
	"DeepArchiveStagingStorage":           DimDeepArchiveStg,
	"DeepArchiveObjectOverhead":           DimDeepArchive,
	"DeepArchiveS3ObjectOverhead":         DimStandard,
}

// FromMetricsUsage converts a CloudWatch Usage record into a BucketInput,
// retaining billable overhead components for the selected storage classes.
func FromMetricsUsage(u metrics.Usage, classes []storageclass.Class) BucketInput {
	in := BucketInput{
		Name:     u.Bucket.Name,
		Region:   u.Bucket.Region,
		HasUsage: u.HasSize,
	}
	if !u.HasSize {
		if len(u.Problems) > 0 {
			in.UnavailableReason = u.Problems[0]
		} else {
			in.UnavailableReason = "size unavailable; cannot estimate storage cost"
		}
		return in
	}
	for _, p := range u.Problems {
		if strings.Contains(p, "unrecognised CloudWatch storage type") {
			in.Unpriceable = append(in.Unpriceable, p)
		}
	}
	for _, c := range u.Components {
		if len(classes) > 0 && !slices.Contains(classes, c.Class) {
			continue
		}
		dim, ok := cloudWatchDimensions[c.StorageType]
		if !ok {
			in.Unpriceable = append(in.Unpriceable, fmt.Sprintf("no pricing dimension for CloudWatch storage type %q", c.StorageType))
			continue
		}
		in.Components = append(in.Components, UsageComponent{
			Dimension: dim,
			Bytes:     c.Bytes,
			Overhead:  c.Overhead,
		})
	}
	return in
}

const (
	archiveMetadataArchiveBytes  int64 = 32 * 1024
	archiveMetadataStandardBytes int64 = 8 * 1024
)

// ClassUsage is aggregated object-level usage for one storage class.
type ClassUsage struct {
	Class                storageclass.Class
	ObjectCount          int64
	SizeBytes            int64
	MinSizeOverheadBytes int64 // sum of max(0, 128 KiB - size) for IA / Glacier IR
}

// FromClassUsage converts object-level storage-class aggregates (e.g. from a live
// scan or S3 Inventory) into a BucketInput, adding known minimum-size padding
// and archive metadata overhead components.
func FromClassUsage(name, region string, hasUsage bool, unavailableReason string, classes []ClassUsage, extraUnpriceable []string) BucketInput {
	in := BucketInput{
		Name:     name,
		Region:   region,
		HasUsage: hasUsage,
	}
	if !hasUsage {
		if unavailableReason != "" {
			in.UnavailableReason = unavailableReason
		} else {
			in.UnavailableReason = "size unavailable; cannot estimate storage cost"
		}
		return in
	}
	in.Unpriceable = append(in.Unpriceable, extraUnpriceable...)
	for _, cu := range classes {
		switch cu.Class {
		case storageclass.Standard:
			in.Components = append(in.Components, UsageComponent{Dimension: DimStandard, Bytes: cu.SizeBytes})
		case storageclass.StandardIA:
			in.Components = append(in.Components, UsageComponent{Dimension: DimStandardIA, Bytes: cu.SizeBytes})
			if cu.MinSizeOverheadBytes > 0 {
				in.Components = append(in.Components, UsageComponent{Dimension: DimStandardIASmall, Bytes: cu.MinSizeOverheadBytes, Overhead: true})
			}
		case storageclass.OneZoneIA:
			in.Components = append(in.Components, UsageComponent{Dimension: DimOneZoneIA, Bytes: cu.SizeBytes})
			if cu.MinSizeOverheadBytes > 0 {
				in.Components = append(in.Components, UsageComponent{Dimension: DimOneZoneIASmall, Bytes: cu.MinSizeOverheadBytes, Overhead: true})
			}
		case storageclass.ReducedRedundancy:
			in.Components = append(in.Components, UsageComponent{Dimension: DimReducedRedundancy, Bytes: cu.SizeBytes})
		case storageclass.GlacierIR:
			in.Components = append(in.Components, UsageComponent{Dimension: DimGlacierIR, Bytes: cu.SizeBytes})
			if cu.MinSizeOverheadBytes > 0 {
				in.Components = append(in.Components, UsageComponent{Dimension: DimGlacierIRSmall, Bytes: cu.MinSizeOverheadBytes, Overhead: true})
			}
		case storageclass.Glacier:
			in.Components = append(in.Components, UsageComponent{Dimension: DimGlacier, Bytes: cu.SizeBytes})
			if cu.ObjectCount > 0 {
				in.Components = append(in.Components,
					UsageComponent{Dimension: DimGlacier, Bytes: cu.ObjectCount * archiveMetadataArchiveBytes, Overhead: true},
					UsageComponent{Dimension: DimStandard, Bytes: cu.ObjectCount * archiveMetadataStandardBytes, Overhead: true},
				)
			}
		case storageclass.DeepArchive:
			in.Components = append(in.Components, UsageComponent{Dimension: DimDeepArchive, Bytes: cu.SizeBytes})
			if cu.ObjectCount > 0 {
				in.Components = append(in.Components,
					UsageComponent{Dimension: DimDeepArchive, Bytes: cu.ObjectCount * archiveMetadataArchiveBytes, Overhead: true},
					UsageComponent{Dimension: DimStandard, Bytes: cu.ObjectCount * archiveMetadataStandardBytes, Overhead: true},
				)
			}
		case storageclass.ExpressOneZone:
			in.Components = append(in.Components, UsageComponent{Dimension: DimExpressOneZone, Bytes: cu.SizeBytes})
		case storageclass.IntelligentTiering:
			if cu.ObjectCount > 0 || cu.SizeBytes > 0 {
				in.Unpriceable = append(in.Unpriceable,
					"Intelligent-Tiering access tier (FA/IA/AIA/AA/DAA) is not reported by object listings; use --source metrics for Intelligent-Tiering cost")
			}
		default:
			in.Unpriceable = append(in.Unpriceable, fmt.Sprintf("unsupported storage class %q for cost estimation", cu.Class))
		}
	}
	return in
}

// Estimate computes monthly storage costs for all inputs.
func (e Estimator) Estimate(ctx context.Context, inputs []BucketInput) Result {
	res := Result{
		Currency: "USD",
		Buckets:  make([]BucketResult, len(inputs)),
	}

	regionNeedsGDA := map[string]bool{}
	regionIndices := map[string][]int{}
	for i, in := range inputs {
		if !in.HasUsage {
			res.Buckets[i].EstMonthlyCost = model.Unavailable[float64](in.UnavailableReason)
			continue
		}
		if in.Region == "" {
			res.Buckets[i].EstMonthlyCost = model.Unavailable[float64]("bucket region is unknown; cannot look up pricing")
			continue
		}
		regionIndices[in.Region] = append(regionIndices[in.Region], i)
		for _, c := range in.Components {
			if c.Dimension == DimDeepArchive {
				regionNeedsGDA[in.Region] = true
			}
		}
	}

	regions := make([]string, 0, len(regionIndices))
	for r := range regionIndices {
		regions = append(regions, r)
	}
	sort.Strings(regions)

	ratesByRegion, errByRegion := e.fetchRegions(ctx, regions, regionNeedsGDA)

	pubDates := map[string]bool{}
	hasOverhead := false
	for _, region := range regions {
		idx := regionIndices[region]
		if err, failed := errByRegion[region]; failed {
			msg := fmt.Sprintf("price list unavailable for %s: %v", region, err)
			res.Issues = append(res.Issues, model.Issue{Scope: "pricing:" + region, Message: msg})
			for _, i := range idx {
				res.Buckets[i].EstMonthlyCost = model.Unavailable[float64](msg)
				res.Buckets[i].Issues = append(res.Buckets[i].Issues, msg)
			}
			continue
		}
		rr := ratesByRegion[region]
		if rr.PublishedAt != "" {
			pubDates[rr.PublishedAt] = true
		}
		if e.priceRegion(inputs, idx, rr, res.Buckets) {
			hasOverhead = true
		}
	}

	res.Notes = e.buildNotes(pubDates, hasOverhead)
	return res
}

func (e Estimator) fetchRegions(ctx context.Context, regions []string, needsGDA map[string]bool) (map[string]RegionRates, map[string]error) {
	rates := make(map[string]RegionRates, len(regions))
	errs := map[string]error{}
	if len(regions) == 0 {
		return rates, errs
	}
	if e.Provider == nil {
		for _, r := range regions {
			errs[r] = fmt.Errorf("no pricing provider configured")
		}
		return rates, errs
	}

	limit := e.Concurrency
	if limit < 1 {
		limit = 1
	}
	sem := make(chan struct{}, limit)
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for _, r := range regions {
		wg.Add(1)
		go func(region string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				mu.Lock()
				errs[region] = ctx.Err()
				mu.Unlock()
				return
			}
			rr, err := e.Provider.Rates(ctx, region, needsGDA[region])
			mu.Lock()
			if err != nil {
				errs[region] = err
			} else {
				rates[region] = rr
			}
			mu.Unlock()
		}(r)
	}
	wg.Wait()
	return rates, errs
}

// priceRegion prices all buckets in one region with proportional volume-tier
// allocation. It returns true if any priced component was storage overhead.
func (e Estimator) priceRegion(inputs []BucketInput, idx []int, rr RegionRates, out []BucketResult) bool {
	hasOverhead := false
	poolKey := func(dim Dimension) Dimension {
		if dim == DimIntFA {
			if std, ok := rr.Rates[DimStandard]; ok {
				if fa, ok := rr.Rates[DimIntFA]; ok && sameTiers(std, fa) {
					return DimStandard
				}
			}
		}
		return dim
	}

	poolBytes := map[Dimension]int64{}
	for _, i := range idx {
		for _, c := range inputs[i].Components {
			if c.Overhead {
				hasOverhead = true
			}
			if _, ok := rr.Rates[c.Dimension]; !ok {
				continue
			}
			poolBytes[poolKey(c.Dimension)] += c.Bytes
		}
	}

	poolCost := map[Dimension]float64{}
	for pk, total := range poolBytes {
		if total > 0 {
			poolCost[pk] = evalTiers(float64(total)/BytesPerGiB, rr.Rates[pk])
		}
	}

	for _, i := range idx {
		in := inputs[i]
		var (
			sum    float64
			priced int
			issues []string
		)
		issues = append(issues, in.Unpriceable...)
		for _, c := range in.Components {
			tiers, ok := rr.Rates[c.Dimension]
			if !ok {
				issues = append(issues, fmt.Sprintf("no USD price for %s in %s", c.Dimension, rr.Region))
				continue
			}
			priced++
			if c.Bytes <= 0 {
				continue
			}
			pk := poolKey(c.Dimension)
			total := poolBytes[pk]
			if total > 0 {
				sum += poolCost[pk] * (float64(c.Bytes) / float64(total))
			} else {
				sum += evalTiers(float64(c.Bytes)/BytesPerGiB, tiers)
			}
		}
		out[i].Issues = issues
		switch {
		case len(issues) == 0:
			out[i].EstMonthlyCost = model.Some(sum)
		case priced > 0:
			out[i].EstMonthlyCost = model.Optional[float64]{
				Value:     sum,
				Available: true,
				Partial:   true,
				Reason:    strings.Join(issues, "; "),
			}
		default:
			out[i].EstMonthlyCost = model.Unavailable[float64](strings.Join(issues, "; "))
		}
	}
	return hasOverhead
}

func sameTiers(a, b []Tier) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func evalTiers(gb float64, tiers []Tier) float64 {
	if gb <= 0 {
		return 0
	}
	var total float64
	for _, t := range tiers {
		if gb <= t.BeginGB {
			break
		}
		upper := t.EndGB
		if math.IsInf(upper, 1) || upper > gb {
			upper = gb
		}
		if upper > t.BeginGB {
			total += (upper - t.BeginGB) * t.PricePerGBMo
		}
	}
	return total
}

func (e Estimator) buildNotes(pubDates map[string]bool, hasOverhead bool) []string {
	priceNote := "Cost estimates use AWS public On-Demand Price List rates (USD, binary GiB-month = 1024^3 bytes)"
	if len(pubDates) > 0 {
		dates := make([]string, 0, len(pubDates))
		for d := range pubDates {
			dates = append(dates, d)
		}
		sort.Strings(dates)
		priceNote += fmt.Sprintf(", published %s", strings.Join(dates, ", "))
	}
	priceNote += "."

	scope := "Storage components only"
	if hasOverhead {
		scope += " (including CloudWatch billing overhead bytes where reported)"
	}
	scope += "; omits API requests, data retrieval/restore, data transfer, Intelligent-Tiering monitoring/automation, " +
		"minimum storage duration/early deletion, replication, S3 Inventory/Tags, Free Tier and custom discounts."

	notes := []string{priceNote, scope}
	if e.Filtered {
		notes = append(notes, "Volume-tiered rates are allocated proportionally across observed buckets per region; "+
			"active filters and consolidated multi-account billing make filtered totals estimates rather than actual bills.")
	} else {
		notes = append(notes, "Volume-tiered rates are allocated proportionally across observed buckets per region; "+
			"consolidated multi-account billing or mid-month changes may make actual bills differ.")
	}
	return notes
}
