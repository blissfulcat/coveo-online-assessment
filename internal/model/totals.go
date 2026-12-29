package model

import (
	"fmt"
	"time"
)

// Totals aggregates a set of buckets. A total is Partial when some buckets
// could not contribute, so it is never presented as exact.
type Totals struct {
	Buckets        int                 `json:"buckets"`
	ObjectCount    Optional[int64]     `json:"object_count"`
	SizeBytes      Optional[int64]     `json:"size_bytes"`
	LastModified   Optional[time.Time] `json:"last_modified"`
	EstMonthlyCost Optional[float64]   `json:"est_monthly_cost"`
}

// Sum aggregates the given buckets.
func Sum(buckets []BucketReport) Totals {
	counts := make([]Optional[int64], len(buckets))
	sizes := make([]Optional[int64], len(buckets))
	costs := make([]Optional[float64], len(buckets))
	for i, b := range buckets {
		counts[i], sizes[i], costs[i] = b.ObjectCount, b.SizeBytes, b.EstMonthlyCost
	}
	return Totals{
		Buckets:        len(buckets),
		ObjectCount:    aggregate(counts, func(a, b int64) int64 { return a + b }, Some(int64(0))),
		SizeBytes:      aggregate(sizes, func(a, b int64) int64 { return a + b }, Some(int64(0))),
		LastModified:   aggregateLastModified(buckets),
		EstMonthlyCost: aggregate(costs, func(a, b float64) float64 { return a + b }, Some(0.0)),
	}
}

// aggregateLastModified returns the newest modification time across buckets.
// Known-empty buckets have no objects and do not make the group total partial.
func aggregateLastModified(buckets []BucketReport) Optional[time.Time] {
	if len(buckets) == 0 {
		return Unavailable[time.Time]("no buckets")
	}
	var out time.Time
	have, missing, partial := 0, 0, false
	firstReason := ""
	for _, b := range buckets {
		v := b.LastModified
		if !v.Available {
			if firstReason == "" {
				firstReason = v.Reason
			}
			if !isKnownEmpty(b) {
				missing++
			}
			continue
		}
		if have == 0 || v.Value.After(out) {
			out = v.Value
		}
		have++
		partial = partial || v.Partial
	}
	switch {
	case have == 0:
		return Unavailable[time.Time](firstReason)
	case missing > 0:
		return Optional[time.Time]{Value: out, Available: true, Partial: true,
			Reason: fmt.Sprintf("covers %d of %d buckets; the rest are unavailable", len(buckets)-missing, len(buckets))}
	case partial:
		return Optional[time.Time]{Value: out, Available: true, Partial: true, Reason: "includes partial bucket data"}
	}
	return Some(out)
}

func isKnownEmpty(b BucketReport) bool {
	return b.ObjectCount.Available && !b.ObjectCount.Partial && b.ObjectCount.Value == 0
}

// aggregate folds the available values. If some are unavailable the result is
// marked partial; if none are available the result is unavailable.
func aggregate[T any](vals []Optional[T], combine func(a, b T) T, empty Optional[T]) Optional[T] {
	if len(vals) == 0 {
		return empty
	}
	var out T
	have, partial := 0, false
	firstReason := ""
	for _, v := range vals {
		if !v.Available {
			if firstReason == "" {
				firstReason = v.Reason
			}
			continue
		}
		if have == 0 {
			out = v.Value
		} else {
			out = combine(out, v.Value)
		}
		have++
		partial = partial || v.Partial
	}
	switch {
	case have == 0:
		return Unavailable[T](firstReason)
	case have < len(vals):
		return Optional[T]{Value: out, Available: true, Partial: true,
			Reason: fmt.Sprintf("covers %d of %d buckets; the rest are unavailable", have, len(vals))}
	case partial:
		return Optional[T]{Value: out, Available: true, Partial: true, Reason: "includes partial bucket data"}
	}
	return Some(out)
}
