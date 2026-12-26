package model

import (
	"sort"
	"time"
)

// SchemaVersion is the version of the JSON output schema.
const SchemaVersion = 1

// Status describes how completely a bucket was analysed.
type Status string

// Bucket statuses.
const (
	StatusOK      Status = "ok"
	StatusPartial Status = "partial"
	StatusFailed  Status = "failed"
)

// UnknownRegion groups buckets whose region could not be resolved.
const UnknownRegion = "unknown"

// ClassStat is the usage of one storage class within a bucket.
type ClassStat struct {
	Class       string          `json:"class"`
	ObjectCount Optional[int64] `json:"object_count"`
	SizeBytes   Optional[int64] `json:"size_bytes"`
}

// BucketReport holds the statistics for one bucket.
type BucketReport struct {
	Name        string              `json:"name"`
	Region      string              `json:"region"`
	BucketType  string              `json:"bucket_type,omitempty"`
	CreatedAt   Optional[time.Time] `json:"created_at"`
	ObjectCount Optional[int64]     `json:"object_count"`
	SizeBytes   Optional[int64]     `json:"size_bytes"`
	// LastModified is the newest object modification time.
	LastModified   Optional[time.Time] `json:"last_modified"`
	Classes        []ClassStat         `json:"storage_classes,omitempty"`
	EstMonthlyCost Optional[float64]   `json:"est_monthly_cost"`
	// AsOf is when the underlying data was produced (metric timestamp,
	// inventory report time or scan time).
	AsOf Optional[time.Time] `json:"as_of"`
	// Population describes what the counts include, e.g. which object
	// versions, so values from different sources are never conflated.
	Population string   `json:"population,omitempty"`
	Status     Status   `json:"status"`
	Issues     []string `json:"issues,omitempty"`
}

// Selection echoes the filters the report was produced with.
type Selection struct {
	BucketPattern  string   `json:"bucket_pattern,omitempty"`
	Prefix         string   `json:"prefix,omitempty"`
	StorageClasses []string `json:"storage_classes,omitempty"`
	Regions        []string `json:"regions,omitempty"`
	Versions       string   `json:"versions"`
}

// Issue is a problem not attributable to a single bucket, such as a region
// that could not be queried.
type Issue struct {
	Scope   string `json:"scope"`
	Message string `json:"message"`
}

// Report is the complete result of one invocation.
type Report struct {
	Source      string
	GeneratedAt time.Time
	Selection   Selection
	Currency    string
	Buckets     []BucketReport
	// Notes are caveats about the data that the reader must see.
	Notes  []string
	Issues []Issue
}

// Complete reports whether every bucket was fully analysed and nothing went wrong.
func (r Report) Complete() bool {
	if len(r.Issues) > 0 {
		return false
	}
	for _, b := range r.Buckets {
		if b.Status != StatusOK {
			return false
		}
	}
	return true
}

// SortedBuckets returns the buckets ordered by name.
func (r Report) SortedBuckets() []BucketReport {
	out := append([]BucketReport(nil), r.Buckets...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// RegionGroup is the buckets of one region and their totals.
type RegionGroup struct {
	Region  string
	Buckets []BucketReport
	Totals  Totals
}

// Regions groups buckets by region, ordered by region then bucket name.
func (r Report) Regions() []RegionGroup {
	byRegion := map[string][]BucketReport{}
	for _, b := range r.SortedBuckets() {
		region := b.Region
		if region == "" {
			region = UnknownRegion
		}
		byRegion[region] = append(byRegion[region], b)
	}
	groups := make([]RegionGroup, 0, len(byRegion))
	for region, buckets := range byRegion {
		groups = append(groups, RegionGroup{Region: region, Buckets: buckets, Totals: Sum(buckets)})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Region < groups[j].Region })
	return groups
}

// Totals sums all buckets in the report.
func (r Report) Totals() Totals { return Sum(r.Buckets) }
