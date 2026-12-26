package render

import (
	"encoding/json"
	"io"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/model"
)

type jsonRegion struct {
	Region  string       `json:"region"`
	Buckets []string     `json:"buckets"`
	Totals  model.Totals `json:"totals"`
}

type jsonReport struct {
	SchemaVersion int                  `json:"schema_version"`
	Source        string               `json:"source"`
	GeneratedAt   time.Time            `json:"generated_at"`
	Complete      bool                 `json:"complete"`
	Currency      string               `json:"currency,omitempty"`
	Selection     model.Selection      `json:"selection"`
	Buckets       []model.BucketReport `json:"buckets"`
	Regions       []jsonRegion         `json:"regions"`
	Totals        model.Totals         `json:"totals"`
	Notes         []string             `json:"notes,omitempty"`
	Issues        []model.Issue        `json:"issues,omitempty"`
}

// JSON writes the report with a stable schema. Sizes are always raw bytes;
// unit conversion is a presentation concern. Diagnostics are never written
// here, so stdout stays valid JSON.
func JSON(w io.Writer, r model.Report) error {
	out := jsonReport{
		SchemaVersion: model.SchemaVersion,
		Source:        r.Source,
		GeneratedAt:   r.GeneratedAt.UTC(),
		Complete:      r.Complete(),
		Currency:      r.Currency,
		Selection:     r.Selection,
		Buckets:       r.SortedBuckets(),
		Regions:       []jsonRegion{},
		Totals:        r.Totals(),
		Notes:         r.Notes,
		Issues:        r.Issues,
	}
	if out.Buckets == nil {
		out.Buckets = []model.BucketReport{}
	}
	for _, g := range r.Regions() {
		names := make([]string, len(g.Buckets))
		for i, b := range g.Buckets {
			names[i] = b.Name
		}
		out.Regions = append(out.Regions, jsonRegion{Region: g.Region, Buckets: names, Totals: g.Totals})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
