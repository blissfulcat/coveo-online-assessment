// Package model defines the report data structures shared by all data sources
// and renderers. Every statistic that a source may be unable to provide is an
// Optional, so "unknown" can never be confused with zero.
package model

import (
	"encoding/json"
)

// Optional is a value that may be unavailable (with a reason) or only partially known.
type Optional[T any] struct {
	Value     T
	Available bool
	// Partial means Value is a lower bound or covers only part of the selection.
	Partial bool
	Reason  string
}

// Some returns an available value.
func Some[T any](v T) Optional[T] {
	return Optional[T]{Value: v, Available: true}
}

// Unavailable returns a missing value with the reason it is missing.
func Unavailable[T any](reason string) Optional[T] {
	return Optional[T]{Reason: reason}
}

type optionalJSON[T any] struct {
	Available bool   `json:"available"`
	Partial   bool   `json:"partial,omitempty"`
	Value     *T     `json:"value,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// MarshalJSON renders {"available":true,"value":...} or {"available":false,"reason":...}.
func (o Optional[T]) MarshalJSON() ([]byte, error) {
	out := optionalJSON[T]{Available: o.Available, Partial: o.Partial, Reason: o.Reason}
	if o.Available {
		v := o.Value
		out.Value = &v
	}
	return json.Marshal(out)
}
