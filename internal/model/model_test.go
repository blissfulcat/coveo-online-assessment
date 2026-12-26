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
