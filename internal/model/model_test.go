package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestOptionalJSON(t *testing.T) {
	b, err := json.Marshal(Some(int64(0)))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"available":true,"value":0}` {
		t.Errorf("zero value must stay available: %s", b)
	}
	b, _ = json.Marshal(Unavailable[int64]("no metric"))
	if string(b) != `{"available":false,"reason":"no metric"}` {
		t.Errorf("got %s", b)
	}
	b, _ = json.Marshal(Optional[int64]{Value: 5, Available: true, Partial: true, Reason: "lower bound"})
	if string(b) != `{"available":true,"partial":true,"value":5,"reason":"lower bound"}` {
		t.Errorf("got %s", b)
	}
}

func bucket(name, region string, count, size int64, mod time.Time) BucketReport {
	return BucketReport{
		Name: name, Region: region, Status: StatusOK,
		ObjectCount: Some(count), SizeBytes: Some(size), LastModified: Some(mod),
		EstMonthlyCost: Some(1.5),
	}
}

func TestSumAllAvailable(t *testing.T) {
	t1 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(48 * time.Hour)
	got := Sum([]BucketReport{bucket("a", "r", 2, 10, t1), bucket("b", "r", 3, 20, t2)})
	if got.Buckets != 2 || got.ObjectCount != Some(int64(5)) || got.SizeBytes != Some(int64(30)) {
		t.Errorf("unexpected totals: %+v", got)
	}
	if !got.LastModified.Available || !got.LastModified.Value.Equal(t2) {
		t.Errorf("last modified = %+v, want %v", got.LastModified, t2)
	}
	if got.EstMonthlyCost != Some(3.0) {
		t.Errorf("cost = %+v", got.EstMonthlyCost)
	}
}

func TestSumPartialWhenSomeUnavailable(t *testing.T) {
	missing := bucket("b", "r", 0, 0, time.Time{})
	missing.ObjectCount = Unavailable[int64]("no metric yet")
	got := Sum([]BucketReport{bucket("a", "r", 2, 10, time.Now()), missing})
	if !got.ObjectCount.Available || !got.ObjectCount.Partial || got.ObjectCount.Value != 2 {
		t.Errorf("want partial lower bound of 2, got %+v", got.ObjectCount)
	}
	if got.SizeBytes.Partial {
		t.Errorf("size should be exact: %+v", got.SizeBytes)
	}
}

func TestSumNoneAvailable(t *testing.T) {
	b := bucket("a", "r", 1, 1, time.Now())
	b.ObjectCount = Unavailable[int64]("scan failed")
	got := Sum([]BucketReport{b})
	if got.ObjectCount.Available || got.ObjectCount.Reason != "scan failed" {
		t.Errorf("got %+v", got.ObjectCount)
	}
}

func TestSumEmpty(t *testing.T) {
	got := Sum(nil)
	if got.Buckets != 0 || got.SizeBytes != Some(int64(0)) || got.LastModified.Available {
		t.Errorf("got %+v", got)
	}
}

func TestSumLastModifiedKnownEmpty(t *testing.T) {
	t1 := time.Date(2026, 12, 29, 20, 16, 0, 0, time.UTC)
	nonEmpty := bucket("mixed", "ca-central-1", 10, 100, t1)
	empty := BucketReport{
		Name: "empty", Region: "ca-central-1", Status: StatusOK,
		ObjectCount: Some(int64(0)), SizeBytes: Some(int64(0)),
		LastModified:   Unavailable[time.Time]("no matching objects"),
		EstMonthlyCost: Some(0.0),
	}

	t.Run("non-empty plus known-empty is exact", func(t *testing.T) {
		got := Sum([]BucketReport{empty, nonEmpty})
		if !got.LastModified.Available || got.LastModified.Partial || !got.LastModified.Value.Equal(t1) {
			t.Errorf("non-empty + known-empty LastModified = %+v, want exact %v", got.LastModified, t1)
		}
	})

	t.Run("all known-empty is unavailable", func(t *testing.T) {
		allEmpty := Sum([]BucketReport{empty})
		if allEmpty.LastModified.Available || allEmpty.LastModified.Reason != "no matching objects" {
			t.Errorf("all known-empty LastModified = %+v", allEmpty.LastModified)
		}
	})

	t.Run("non-empty plus known-empty plus failed is partial", func(t *testing.T) {
		failed := BucketReport{
			Name: "failed", Region: "ca-central-1", Status: StatusFailed,
			ObjectCount:    Unavailable[int64]("denied"),
			SizeBytes:      Unavailable[int64]("denied"),
			LastModified:   Unavailable[time.Time]("denied"),
			EstMonthlyCost: Unavailable[float64]("denied"),
		}
		withFailed := Sum([]BucketReport{nonEmpty, empty, failed})
		wantReason := "covers 2 of 3 buckets; the rest are unavailable"
		if !withFailed.LastModified.Available || !withFailed.LastModified.Partial || !withFailed.LastModified.Value.Equal(t1) || withFailed.LastModified.Reason != wantReason {
			t.Errorf("with failed LastModified = %+v, want partial %v (%q)", withFailed.LastModified, t1, wantReason)
		}
	})

	t.Run("non-empty plus partial-zero is partial", func(t *testing.T) {
		partialZero := BucketReport{
			Name: "partial-zero", Region: "ca-central-1", Status: StatusPartial,
			ObjectCount:    Optional[int64]{Value: 0, Available: true, Partial: true, Reason: "truncated"},
			SizeBytes:      Some(int64(0)),
			LastModified:   Unavailable[time.Time]("no matching objects"),
			EstMonthlyCost: Some(0.0),
		}
		withPartial := Sum([]BucketReport{nonEmpty, partialZero})
		if !withPartial.LastModified.Available || !withPartial.LastModified.Partial {
			t.Errorf("with partial-zero LastModified = %+v, want partial", withPartial.LastModified)
		}
	})
}

func TestRegionsGroupingAndOrder(t *testing.T) {
	now := time.Now()
	r := Report{Buckets: []BucketReport{
		bucket("z", "us-west-2", 1, 1, now),
		bucket("a", "eu-west-1", 1, 1, now),
		bucket("m", "us-west-2", 1, 1, now),
		bucket("q", "", 1, 1, now),
	}}
	groups := r.Regions()
	var got []string
	for _, g := range groups {
		got = append(got, g.Region)
	}
	want := []string{"eu-west-1", "unknown", "us-west-2"}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("regions = %v, want %v", got, want)
	}
	us := groups[2]
	if us.Buckets[0].Name != "m" || us.Totals.Buckets != 2 {
		t.Errorf("us-west-2 group = %+v", us)
	}
}

func TestComplete(t *testing.T) {
	ok := bucket("a", "r", 1, 1, time.Now())
	if !(Report{Buckets: []BucketReport{ok}}).Complete() {
		t.Error("all-ok report should be complete")
	}
	bad := ok
	bad.Status = StatusPartial
	if (Report{Buckets: []BucketReport{ok, bad}}).Complete() {
		t.Error("partial bucket must make report incomplete")
	}
	if (Report{Buckets: []BucketReport{ok}, Issues: []Issue{{Scope: "region:eu-west-1", Message: "denied"}}}).Complete() {
		t.Error("issue must make report incomplete")
	}
}
