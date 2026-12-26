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

var divisors = map[Unit]float64{
	KB: 1e3, MB: 1e6, GB: 1e9, TB: 1e12,
	KiB: 1 << 10, MiB: 1 << 20, GiB: 1 << 30, TiB: 1 << 40,
}

// autoUnit picks the largest decimal unit that keeps the value at or above 1.
func autoUnit(n int64) Unit {
	switch {
	case n < 1e3:
		return Bytes
	case n < 1e6:
		return KB
	case n < 1e9:
		return MB
	case n < 1e12:
		return GB
	}
	return TB
}

// Format renders a byte count in the given unit. Auto uses decimal units.
func Format(n int64, u Unit) string {
	if u == Auto {
		u = autoUnit(n)
	}
	d, ok := divisors[u]
	if !ok {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.2f %s", float64(n)/d, u)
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
