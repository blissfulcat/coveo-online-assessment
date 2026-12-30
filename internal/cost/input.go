package cost

import (
	"fmt"
	"slices"
	"strings"

	"github.com/blissfulcat/coveo-online-assessment/internal/metrics"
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
