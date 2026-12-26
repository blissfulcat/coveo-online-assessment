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
