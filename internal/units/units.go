// Package units parses and (in later changes) formats byte-size units.
package units

import (
	"fmt"
	"strings"
)

// Unit is a byte-size display unit.
type Unit int

// Supported units. Decimal units are powers of 1000, binary units powers of 1024.
const (
	Auto Unit = iota
	Bytes
	KB
	MB
	GB
	TB
	KiB
	MiB
	GiB
	TiB
)

var names = map[Unit]string{
	Auto: "auto", Bytes: "bytes",
	KB: "kB", MB: "MB", GB: "GB", TB: "TB",
	KiB: "KiB", MiB: "MiB", GiB: "GiB", TiB: "TiB",
}

// String returns the canonical display name of the unit.
func (u Unit) String() string {
	if s, ok := names[u]; ok {
		return s
	}
	return fmt.Sprintf("Unit(%d)", int(u))
}

// Parse converts a user-supplied unit name (case-insensitive) to a Unit.
func Parse(s string) (Unit, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "auto":
		return Auto, nil
	case "b", "byte", "bytes":
		return Bytes, nil
	case "kb":
		return KB, nil
	case "mb":
		return MB, nil
	case "gb":
		return GB, nil
	case "tb":
		return TB, nil
	case "kib":
		return KiB, nil
	case "mib":
		return MiB, nil
	case "gib":
		return GiB, nil
	case "tib":
		return TiB, nil
	}
	return Auto, fmt.Errorf("unknown unit %q (use auto, bytes, kB, MB, GB, TB, KiB, MiB, GiB or TiB)", s)
}
