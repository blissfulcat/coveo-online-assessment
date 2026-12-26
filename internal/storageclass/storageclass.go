// Package storageclass models S3 storage classes and user-facing aliases.
package storageclass

import (
	"fmt"
	"strings"
)

// Class is an S3 storage class using the API's canonical name.
type Class string

// Known storage classes.
const (
	Standard           Class = "STANDARD"
	StandardIA         Class = "STANDARD_IA"
	OneZoneIA          Class = "ONEZONE_IA"
	ReducedRedundancy  Class = "REDUCED_REDUNDANCY"
	IntelligentTiering Class = "INTELLIGENT_TIERING"
	GlacierIR          Class = "GLACIER_IR"
	Glacier            Class = "GLACIER"
	DeepArchive        Class = "DEEP_ARCHIVE"
	ExpressOneZone     Class = "EXPRESS_ONEZONE"
)

// All returns every known storage class in a stable order.
func All() []Class {
	return []Class{
		Standard, StandardIA, OneZoneIA, ReducedRedundancy, IntelligentTiering,
		GlacierIR, Glacier, DeepArchive, ExpressOneZone,
	}
}

var aliases = map[string]Class{
	"STD":                        Standard,
	"IA":                         StandardIA,
	"ONEZONE":                    OneZoneIA,
	"RR":                         ReducedRedundancy,
	"IT":                         IntelligentTiering,
	"GLACIER_FLEXIBLE_RETRIEVAL": Glacier,
	"GLACIER_INSTANT_RETRIEVAL":  GlacierIR,
	"EXPRESS":                    ExpressOneZone,
}

// Parse resolves a canonical name or common alias (std, ia, rr, ...), case-insensitively.
func Parse(s string) (Class, error) {
	key := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "-", "_"))
	for _, c := range All() {
		if string(c) == key {
			return c, nil
		}
	}
	if c, ok := aliases[key]; ok {
		return c, nil
	}
	return "", fmt.Errorf("unknown storage class %q (use one of %s, or aliases std, ia, rr)", s, names())
}

func names() string {
	all := All()
	out := make([]string, len(all))
	for i, c := range all {
		out[i] = strings.ToLower(string(c))
	}
	return strings.Join(out, ", ")
}
