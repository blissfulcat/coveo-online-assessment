package metrics

import (
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

// Component is one CloudWatch BucketSizeBytes storage type attributed to a class.
type Component struct {
	StorageType string
	Class       storageclass.Class
	// Overhead marks bytes AWS adds on top of object data (per-object metadata
	// and minimum-size padding). They are billed but are not object payload.
	Overhead bool
	Bytes    int64
}

type typeInfo struct {
	class    storageclass.Class
	overhead bool
}

// storageTypes maps CloudWatch StorageType dimension values for BucketSizeBytes.
// https://docs.aws.amazon.com/AmazonS3/latest/userguide/metrics-dimensions.html
var storageTypes = map[string]typeInfo{
	"StandardStorage":                     {storageclass.Standard, false},
	"IntelligentTieringFAStorage":         {storageclass.IntelligentTiering, false},
	"IntelligentTieringIAStorage":         {storageclass.IntelligentTiering, false},
	"IntelligentTieringAAStorage":         {storageclass.IntelligentTiering, false},
	"IntelligentTieringAIAStorage":        {storageclass.IntelligentTiering, false},
	"IntelligentTieringDAAStorage":        {storageclass.IntelligentTiering, false},
	"StandardIAStorage":                   {storageclass.StandardIA, false},
	"StandardIASizeOverhead":              {storageclass.StandardIA, true},
	"StandardIAObjectOverhead":            {storageclass.StandardIA, true},
	"OneZoneIAStorage":                    {storageclass.OneZoneIA, false},
	"OneZoneIASizeOverhead":               {storageclass.OneZoneIA, true},
	"ReducedRedundancyStorage":            {storageclass.ReducedRedundancy, false},
	"GlacierInstantRetrievalStorage":      {storageclass.GlacierIR, false},
	"GlacierInstantRetrievalSizeOverhead": {storageclass.GlacierIR, true},
	"GlacierStorage":                      {storageclass.Glacier, false},
	"GlacierStagingStorage":               {storageclass.Glacier, true},
	"GlacierObjectOverhead":               {storageclass.Glacier, true},
	"GlacierS3ObjectOverhead":             {storageclass.Glacier, true},
	"DeepArchiveStorage":                  {storageclass.DeepArchive, false},
	"DeepArchiveStagingStorage":           {storageclass.DeepArchive, true},
	"DeepArchiveObjectOverhead":           {storageclass.DeepArchive, true},
	"DeepArchiveS3ObjectOverhead":         {storageclass.DeepArchive, true},
}

// classify resolves a StorageType dimension value. ok is false for types this
// tool does not know, which are reported rather than guessed or dropped.
func classify(storageType string) (typeInfo, bool) {
	info, ok := storageTypes[storageType]
	return info, ok
}
