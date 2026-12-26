package units

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		in      string
		want    Unit
		wantErr bool
	}{
		{"auto", Auto, false},
		{"bytes", Bytes, false},
		{"B", Bytes, false},
		{"kB", KB, false},
		{"KB", KB, false},
		{" mb ", MB, false},
		{"GB", GB, false},
		{"tb", TB, false},
		{"KiB", KiB, false},
		{"mib", MiB, false},
		{"GiB", GiB, false},
		{"TIB", TiB, false},
		{"", Auto, true},
		{"megabytes", Auto, true},
	}
	for _, tt := range tests {
		got, err := Parse(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("Parse(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if err == nil && got != tt.want {
			t.Errorf("Parse(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestFormat(t *testing.T) {
	tests := []struct {
		n    int64
		u    Unit
		want string
	}{
		{0, Auto, "0 B"},
		{999, Auto, "999 B"},
		{1000, Auto, "1.00 kB"},
		{1536, Auto, "1.54 kB"},
		{2_500_000, Auto, "2.50 MB"},
		{7_300_000_000, Auto, "7.30 GB"},
		{5_000_000_000_000, Auto, "5.00 TB"},
		{1536, Bytes, "1536 B"},
		{1536, KiB, "1.50 KiB"},
		{1 << 30, GiB, "1.00 GiB"},
		{1_000_000_000, MB, "1000.00 MB"},
		{500, GB, "0.00 GB"},
	}
	for _, tt := range tests {
		if got := Format(tt.n, tt.u); got != tt.want {
			t.Errorf("Format(%d, %v) = %q, want %q", tt.n, tt.u, got, tt.want)
		}
	}
}

func TestStringRoundTrip(t *testing.T) {
	for _, u := range []Unit{Auto, Bytes, KB, MB, GB, TB, KiB, MiB, GiB, TiB} {
		got, err := Parse(u.String())
		if err != nil || got != u {
			t.Errorf("Parse(%q) = %v, %v; want %v", u.String(), got, err, u)
		}
	}
}
