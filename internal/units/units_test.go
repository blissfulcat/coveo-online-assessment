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

func TestStringRoundTrip(t *testing.T) {
	for _, u := range []Unit{Auto, Bytes, KB, MB, GB, TB, KiB, MiB, GiB, TiB} {
		got, err := Parse(u.String())
		if err != nil || got != u {
			t.Errorf("Parse(%q) = %v, %v; want %v", u.String(), got, err, u)
		}
	}
}
