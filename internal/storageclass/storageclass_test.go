package storageclass

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		in      string
		want    Class
		wantErr bool
	}{
		{"STANDARD", Standard, false},
		{"standard", Standard, false},
		{"std", Standard, false},
		{"ia", StandardIA, false},
		{"standard-ia", StandardIA, false},
		{"RR", ReducedRedundancy, false},
		{"onezone_ia", OneZoneIA, false},
		{"glacier-ir", GlacierIR, false},
		{"deep_archive", DeepArchive, false},
		{" intelligent_tiering ", IntelligentTiering, false},
		{"nope", "", true},
		{"", "", true},
	}
	for _, tt := range tests {
		got, err := Parse(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("Parse(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("Parse(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestMinBillableSizeOverhead(t *testing.T) {
	tests := []struct {
		class Class
		size  int64
		want  int64
	}{
		{StandardIA, 0, MinBillableSizeBytes},
		{StandardIA, 1024, MinBillableSizeBytes - 1024},
		{StandardIA, MinBillableSizeBytes, 0},
		{StandardIA, MinBillableSizeBytes + 1, 0},
		{OneZoneIA, 100, MinBillableSizeBytes - 100},
		{OneZoneIA, MinBillableSizeBytes, 0},
		{GlacierIR, 512, MinBillableSizeBytes - 512},
		{GlacierIR, MinBillableSizeBytes + 4096, 0},
		{Standard, 10, 0},
		{Glacier, 10, 0},
		{DeepArchive, 10, 0},
		{ExpressOneZone, 10, 0},
	}
	for _, tt := range tests {
		if got := MinBillableSizeOverhead(tt.class, tt.size); got != tt.want {
			t.Errorf("MinBillableSizeOverhead(%s, %d) = %d, want %d", tt.class, tt.size, got, tt.want)
		}
	}
}
