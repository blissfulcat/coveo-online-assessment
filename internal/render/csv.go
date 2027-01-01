package render

import (
	"encoding/csv"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/model"
	"github.com/blissfulcat/coveo-online-assessment/internal/units"
)

// CSVOptions controls CSV rendering.
type CSVOptions struct {
	Unit          units.Unit
	GroupByRegion bool
}

var csvHeader = []string{
	"bucket",
	"region",
	"bucket_type",
	"storage_class",
	"created_at",
	"object_count",
	"size_bytes",
	"size",
	"last_modified",
	"as_of",
	"est_monthly_cost",
	"currency",
	"source",
	"population",
	"status",
	"issues",
}

// CSV writes the report in RFC 4180 CSV format. Unavailable values are left
// empty rather than coerced to zero. Each bucket emits a summary row with
// storage_class "ALL" followed by one row per storage class when available;
// bucket-only columns are left empty on per-class rows so sums do not double-count.
func CSV(w io.Writer, r model.Report, o CSVOptions) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(csvHeader); err != nil {
		return err
	}

	var buckets []model.BucketReport
	if o.GroupByRegion {
		for _, g := range r.Regions() {
			buckets = append(buckets, g.Buckets...)
		}
	} else {
		buckets = r.SortedBuckets()
	}

	for _, b := range buckets {
		region := regionCell(b.Region)
		status := string(b.Status)
		row := []string{
			b.Name,
			region,
			b.BucketType,
			"ALL",
			csvTime(b.CreatedAt),
			csvInt(b.ObjectCount),
			csvInt(b.SizeBytes),
			csvSize(b.SizeBytes, o.Unit),
			csvTime(b.LastModified),
			csvTime(b.AsOf),
			csvFloat(b.EstMonthlyCost),
			r.Currency,
			r.Source,
			b.Population,
			status,
			strings.Join(b.Issues, "; "),
		}
		if err := cw.Write(row); err != nil {
			return err
		}
		for _, cl := range b.Classes {
			sub := []string{
				b.Name,
				region,
				b.BucketType,
				cl.Class,
				"",
				csvInt(cl.ObjectCount),
				csvInt(cl.SizeBytes),
				csvSize(cl.SizeBytes, o.Unit),
				"",
				"",
				"",
				"",
				r.Source,
				b.Population,
				status,
				"",
			}
			if err := cw.Write(sub); err != nil {
				return err
			}
		}
	}

	cw.Flush()
	return cw.Error()
}

func csvInt(o model.Optional[int64]) string {
	if !o.Available {
		return ""
	}
	return strconv.FormatInt(o.Value, 10)
}

func csvSize(o model.Optional[int64], unit units.Unit) string {
	if !o.Available {
		return ""
	}
	return units.Format(o.Value, unit)
}

func csvFloat(o model.Optional[float64]) string {
	if !o.Available {
		return ""
	}
	return strconv.FormatFloat(o.Value, 'f', -1, 64)
}

func csvTime(o model.Optional[time.Time]) string {
	if !o.Available {
		return ""
	}
	return o.Value.UTC().Format(time.RFC3339)
}
