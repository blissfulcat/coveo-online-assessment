package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/cost"
	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/inventory"
	"github.com/blissfulcat/coveo-online-assessment/internal/live"
	"github.com/blissfulcat/coveo-online-assessment/internal/metrics"
	"github.com/blissfulcat/coveo-online-assessment/internal/model"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

type fakeDisc struct {
	res discovery.Result
	err error
}

func (f fakeDisc) Discover(context.Context, config.Options) (discovery.Result, error) {
	return f.res, f.err
}

type fakeMet struct {
	usages []metrics.Usage
	issues []model.Issue
}

func (f fakeMet) Collect(context.Context, []discovery.Bucket) ([]metrics.Usage, []model.Issue) {
	return f.usages, f.issues
}

type fakeCost struct {
	res cost.Result
	got []cost.BucketInput
}

func (f *fakeCost) Estimate(_ context.Context, inputs []cost.BucketInput) cost.Result {
	f.got = inputs
	return f.res
}

var fixedNow = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func runWithCost(t *testing.T, o config.Options, d fakeDisc, m fakeMet, c CostEstimator) model.Report {
	t.Helper()
	if o.Source == "" {
		o.Source = config.SourceMetrics
	}
	r, err := Run(context.Background(), o, Deps{Discoverer: d, Metrics: m, Cost: c, Now: func() time.Time { return fixedNow }})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func run(t *testing.T, o config.Options, d fakeDisc, m fakeMet) model.Report {
	t.Helper()
	return runWithCost(t, o, d, m, nil)
}

func i64(v int64) *int64 { return &v }

func usageFor(name string, count *int64, comps ...metrics.Component) metrics.Usage {
	return metrics.Usage{
		Bucket:      discovery.Bucket{Name: name, Region: "us-east-1", Type: discovery.GeneralPurpose, CreatedAt: fixedNow.Add(-1000 * time.Hour)},
		ObjectCount: count, Components: comps, HasSize: len(comps) > 0, AsOf: fixedNow.Add(-36 * time.Hour),
	}
}

func TestRunMetricsHappyPath(t *testing.T) {
	u := usageFor("b1", i64(12),
		metrics.Component{StorageType: "StandardStorage", Class: storageclass.Standard, Bytes: 1000},
		metrics.Component{StorageType: "StandardIAStorage", Class: storageclass.StandardIA, Bytes: 500},
		metrics.Component{StorageType: "StandardIASizeOverhead", Class: storageclass.StandardIA, Overhead: true, Bytes: 99},
	)
	r := run(t, config.Options{}, fakeDisc{res: discovery.Result{Notes: []string{"dir note"}}}, fakeMet{usages: []metrics.Usage{u}})
	b := r.Buckets[0]
	if b.SizeBytes != model.Some(int64(1500)) || b.ObjectCount != model.Some(int64(12)) {
		t.Errorf("size/count = %+v / %+v (overhead must be excluded)", b.SizeBytes, b.ObjectCount)
	}
	if b.Status != model.StatusOK || !r.Complete() {
		t.Errorf("status = %s, complete = %v", b.Status, r.Complete())
	}
	if b.LastModified.Available || b.LastModified.Reason == "" {
		t.Errorf("last modified must be explicitly unavailable: %+v", b.LastModified)
	}
	if len(b.Classes) != 2 || b.Classes[0].Class != "STANDARD" || b.Classes[1].Class != "STANDARD_IA" ||
		b.Classes[1].SizeBytes != model.Some(int64(500)) || b.Classes[0].ObjectCount.Available {
		t.Errorf("classes = %+v", b.Classes)
	}
	if b.EstMonthlyCost.Available {
		t.Errorf("cost must be unavailable when no estimator is configured: %+v", b.EstMonthlyCost)
	}
	if r.Source != "metrics" || !r.GeneratedAt.Equal(fixedNow) {
		t.Errorf("report header = %+v", r)
	}
	if got := r.Notes[len(r.Notes)-1]; got != "dir note" {
		t.Errorf("discovery notes must be carried through, got %q", got)
	}
	if !strings.Contains(strings.Join(r.Notes, " "), "billing-oriented") {
		t.Error("population caveat missing")
	}
}

func TestRunMetricsClassFilter(t *testing.T) {
	u := usageFor("b1", i64(12),
		metrics.Component{StorageType: "StandardStorage", Class: storageclass.Standard, Bytes: 1000},
		metrics.Component{StorageType: "StandardIAStorage", Class: storageclass.StandardIA, Bytes: 500},
	)
	o := config.Options{StorageClasses: []storageclass.Class{storageclass.StandardIA}}
	b := run(t, o, fakeDisc{}, fakeMet{usages: []metrics.Usage{u}}).Buckets[0]
	if b.SizeBytes != model.Some(int64(500)) {
		t.Errorf("size = %+v, want only the selected class", b.SizeBytes)
	}
	if b.ObjectCount.Available || !strings.Contains(b.ObjectCount.Reason, "--storage-class") {
		t.Errorf("object count must be unavailable when filtering by class: %+v", b.ObjectCount)
	}
	if len(b.Classes) != 1 || b.Classes[0].Class != "STANDARD_IA" {
		t.Errorf("classes = %+v", b.Classes)
	}
}

func TestRunMetricsMissingMetricsIsPartialNotZero(t *testing.T) {
	u := metrics.Usage{Bucket: discovery.Bucket{Name: "new", Region: "us-east-1", Type: discovery.GeneralPurpose}}
	r := run(t, config.Options{}, fakeDisc{}, fakeMet{usages: []metrics.Usage{u}})
	b := r.Buckets[0]
	if b.Status != model.StatusPartial || b.SizeBytes.Available || b.ObjectCount.Available {
		t.Errorf("bucket = %+v", b)
	}
	if r.Complete() {
		t.Error("report must be incomplete")
	}
}

func TestRunMetricsProblemMakesBucketFailed(t *testing.T) {
	u := metrics.Usage{
		Bucket:   discovery.Bucket{Name: "d", Region: "us-east-1", Type: discovery.Directory},
		Problems: []string{"directory buckets unsupported"},
	}
	b := run(t, config.Options{}, fakeDisc{}, fakeMet{usages: []metrics.Usage{u}}).Buckets[0]
	if b.Status != model.StatusFailed || b.SizeBytes.Reason != "directory buckets unsupported" {
		t.Errorf("bucket = %+v", b)
	}
}

func TestRunMetricsMissingCountIsPartial(t *testing.T) {
	u := usageFor("b1", nil, metrics.Component{StorageType: "StandardStorage", Class: storageclass.Standard, Bytes: 1})
	b := run(t, config.Options{}, fakeDisc{}, fakeMet{usages: []metrics.Usage{u}}).Buckets[0]
	if b.Status != model.StatusPartial || b.ObjectCount.Available || !b.SizeBytes.Available {
		t.Errorf("bucket = %+v", b)
	}
}

func TestRunMetricsCarriesIssues(t *testing.T) {
	d := fakeDisc{res: discovery.Result{Issues: []model.Issue{{Scope: "bucket:x", Message: "no region"}}}}
	m := fakeMet{issues: []model.Issue{{Scope: "region:eu-west-1", Message: "denied"}}}
	r := run(t, config.Options{}, d, m)
	if len(r.Issues) != 2 || r.Complete() {
		t.Errorf("issues = %+v", r.Issues)
	}
}

func TestRunDiscoveryError(t *testing.T) {
	_, err := Run(context.Background(), config.Options{Source: config.SourceMetrics},
		Deps{Discoverer: fakeDisc{err: errors.New("boom")}, Metrics: fakeMet{}})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}
}

func TestRunUnimplementedSource(t *testing.T) {
	_, err := Run(context.Background(), config.Options{Source: config.Source("unknown")}, Deps{})
	if err == nil || !strings.Contains(err.Error(), "not implemented") {
		t.Errorf("err = %v", err)
	}
}

type fakeInv struct {
	results []inventory.Result
	gotOpts inventory.Options
}

func (f *fakeInv) Read(_ context.Context, _ []discovery.Bucket, opts inventory.Options) []inventory.Result {
	f.gotOpts = opts
	return f.results
}

func TestRunInventoryHappyPathMissingFieldsAndUnavailable(t *testing.T) {
	mod := fixedNow.Add(-12 * time.Hour)
	created := fixedNow.Add(-6 * time.Hour)
	fi := &fakeInv{results: []inventory.Result{
		{
			Bucket:            discovery.Bucket{Name: "inv-ok", Region: "us-east-1", Type: discovery.GeneralPurpose, CreatedAt: fixedNow.Add(-48 * time.Hour)},
			ConfigID:          "daily",
			Format:            "Parquet",
			ManifestCreatedAt: created,
			ObjectCount:       4, SizeBytes: 4096, LastModified: mod,
			HasData: true, HasSize: true, HasLastModified: true, HasStorageClass: true,
			Classes: []inventory.ClassStat{{Class: storageclass.Standard, ObjectCount: 4, SizeBytes: 4096, LastModified: mod}},
		},
		{
			Bucket:            discovery.Bucket{Name: "inv-nosize", Region: "us-east-1", Type: discovery.GeneralPurpose},
			ConfigID:          "minimal",
			ManifestCreatedAt: created,
			ObjectCount:       2,
			HasData:           true, HasSize: false, HasLastModified: false, HasStorageClass: false,
			Problems: []string{"inventory report omits the optional Size field"},
		},
		{
			Bucket:   discovery.Bucket{Name: "inv-missing", Region: "us-east-1", Type: discovery.GeneralPurpose},
			HasData:  false,
			Problems: []string{"no enabled S3 Inventory configuration found for this bucket"},
		},
	}}
	fc := &fakeCost{res: cost.Result{
		Currency: "USD",
		Buckets: []cost.BucketResult{
			{EstMonthlyCost: model.Some(0.25)},
			{EstMonthlyCost: model.Unavailable[float64]("inventory report omits the optional Size field")},
			{EstMonthlyCost: model.Unavailable[float64]("no enabled S3 Inventory configuration found for this bucket")},
		},
	}}
	r, err := Run(context.Background(), config.Options{Source: config.SourceInventory, Versions: config.VersionsCurrent},
		Deps{Discoverer: fakeDisc{}, Inventory: fi, Cost: fc, Now: func() time.Time { return fixedNow }})
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != "inventory" || r.Complete() {
		t.Errorf("source=%s complete=%v", r.Source, r.Complete())
	}
	if b := r.Buckets[0]; b.Status != model.StatusOK || !b.AsOf.Value.Equal(created) || b.EstMonthlyCost != model.Some(0.25) {
		t.Errorf("inv-ok = %+v", b)
	}
	if b := r.Buckets[1]; b.Status != model.StatusPartial || b.SizeBytes.Available || b.LastModified.Available || fc.got[1].HasUsage {
		t.Errorf("inv-nosize = %+v, costIn=%+v", b, fc.got[1])
	}
	if b := r.Buckets[2]; b.Status != model.StatusFailed || b.ObjectCount.Available {
		t.Errorf("inv-missing = %+v", b)
	}
	joined := strings.Join(r.Notes, " ")
	for _, want := range []string{"eventually consistent", "no silent fallback"} {
		if !strings.Contains(joined, want) {
			t.Errorf("inventory notes missing %q: %s", want, joined)
		}
	}
}

type fakeLive struct {
	results []live.Result
	gotOpts live.Options
}

func (f *fakeLive) Scan(_ context.Context, _ []discovery.Bucket, opts live.Options) []live.Result {
	f.gotOpts = opts
	return f.results
}

func TestRunLiveHappyPathAndEmptyAndPartial(t *testing.T) {
	mod := fixedNow.Add(-2 * time.Hour)
	fl := &fakeLive{results: []live.Result{
		{
			Bucket:      discovery.Bucket{Name: "full", Region: "us-east-1", Type: discovery.GeneralPurpose, CreatedAt: fixedNow.Add(-24 * time.Hour)},
			ObjectCount: 5, SizeBytes: 2048, LastModified: mod, HasData: true, ScannedAt: fixedNow,
			Classes: []live.ClassStat{
				{Class: storageclass.Standard, ObjectCount: 3, SizeBytes: 1024, LastModified: mod},
				{Class: storageclass.StandardIA, ObjectCount: 2, SizeBytes: 1024, MinSizeOverheadBytes: 256, LastModified: mod},
			},
		},
		{
			Bucket:  discovery.Bucket{Name: "empty", Region: "us-east-1", Type: discovery.GeneralPurpose},
			HasData: true, ScannedAt: fixedNow,
		},
		{
			Bucket:      discovery.Bucket{Name: "partial", Region: "us-east-1", Type: discovery.GeneralPurpose},
			ObjectCount: 1, SizeBytes: 100, LastModified: mod, HasData: true, Partial: true, ScannedAt: fixedNow,
			Problems: []string{"scan incomplete: throttled"},
		},
		{
			Bucket:  discovery.Bucket{Name: "dir-all", Region: "us-east-1", Type: discovery.Directory},
			HasData: false, ScannedAt: fixedNow,
			Problems: []string{"directory buckets do not support object versioning"},
		},
	}}
	fc := &fakeCost{res: cost.Result{
		Currency: "USD",
		Buckets: []cost.BucketResult{
			{EstMonthlyCost: model.Some(0.50)},
			{EstMonthlyCost: model.Some(0.0)},
			{EstMonthlyCost: model.Optional[float64]{Value: 0.01, Available: true, Partial: true, Reason: "scan incomplete: throttled"}},
			{EstMonthlyCost: model.Unavailable[float64]("directory buckets do not support object versioning")},
		},
	}}
	r, err := Run(context.Background(), config.Options{Source: config.SourceLive, Versions: config.VersionsAll},
		Deps{Discoverer: fakeDisc{}, Live: fl, Cost: fc, Now: func() time.Time { return fixedNow }})
	if err != nil {
		t.Fatal(err)
	}
	if fl.gotOpts.Versions != config.VersionsAll {
		t.Errorf("live options not forwarded: %+v", fl.gotOpts)
	}
	if r.Source != "live" || r.Complete() {
		t.Errorf("source=%s complete=%v", r.Source, r.Complete())
	}
	full := r.Buckets[0]
	if full.Status != model.StatusOK || full.ObjectCount != model.Some(int64(5)) || !full.LastModified.Available || len(full.Classes) != 2 || !full.Classes[0].ObjectCount.Available {
		t.Errorf("full bucket = %+v", full)
	}
	if !strings.Contains(full.Population, "all versions") {
		t.Errorf("population = %q", full.Population)
	}
	if r.Buckets[1].LastModified.Available || r.Buckets[1].SizeBytes != model.Some(int64(0)) {
		t.Errorf("empty bucket = %+v", r.Buckets[1])
	}
	if r.Buckets[2].Status != model.StatusPartial || !r.Buckets[2].ObjectCount.Partial {
		t.Errorf("partial bucket = %+v", r.Buckets[2])
	}
	if len(fc.got[2].Unpriceable) == 0 {
		t.Errorf("partial scan should mark cost input unpriceable: %+v", fc.got[2])
	}
	if r.Buckets[3].Status != model.StatusFailed || r.Buckets[3].ObjectCount.Available {
		t.Errorf("failed bucket = %+v", r.Buckets[3])
	}
	joined := strings.Join(r.Notes, " ")
	for _, want := range []string{"non-snapshot-consistent", "LIST request charges", "delete markers"} {
		if !strings.Contains(joined, want) {
			t.Errorf("live notes missing %q: %s", want, joined)
		}
	}
}

func TestRunMetricsAttachesCostAndOverhead(t *testing.T) {
	u := usageFor("b1", i64(12),
		metrics.Component{StorageType: "StandardStorage", Class: storageclass.Standard, Bytes: 1000},
		metrics.Component{StorageType: "StandardIAStorage", Class: storageclass.StandardIA, Bytes: 500},
		metrics.Component{StorageType: "StandardIASizeOverhead", Class: storageclass.StandardIA, Overhead: true, Bytes: 99},
	)
	fc := &fakeCost{res: cost.Result{
		Currency: "USD",
		Buckets:  []cost.BucketResult{{EstMonthlyCost: model.Some(1.23)}},
		Notes:    []string{"cost disclaimer"},
	}}
	r := runWithCost(t, config.Options{}, fakeDisc{}, fakeMet{usages: []metrics.Usage{u}}, fc)
	if len(fc.got) != 1 || len(fc.got[0].Components) != 3 {
		t.Fatalf("expected all 3 components (incl. overhead) passed to cost estimator, got %+v", fc.got)
	}
	b := r.Buckets[0]
	if b.EstMonthlyCost != model.Some(1.23) || b.Status != model.StatusOK || !r.Complete() {
		t.Errorf("bucket = %+v, complete = %v", b, r.Complete())
	}
	if !strings.Contains(strings.Join(r.Notes, "\n"), "cost disclaimer") {
		t.Errorf("notes missing cost disclaimer: %v", r.Notes)
	}
}

func TestRunMetricsClassFilteredCost(t *testing.T) {
	u := usageFor("b1", i64(12),
		metrics.Component{StorageType: "StandardStorage", Class: storageclass.Standard, Bytes: 1000},
		metrics.Component{StorageType: "StandardIAStorage", Class: storageclass.StandardIA, Bytes: 500},
		metrics.Component{StorageType: "StandardIASizeOverhead", Class: storageclass.StandardIA, Overhead: true, Bytes: 99},
	)
	fc := &fakeCost{res: cost.Result{
		Currency: "USD",
		Buckets:  []cost.BucketResult{{EstMonthlyCost: model.Some(0.45)}},
	}}
	o := config.Options{StorageClasses: []storageclass.Class{storageclass.StandardIA}}
	r := runWithCost(t, o, fakeDisc{}, fakeMet{usages: []metrics.Usage{u}}, fc)
	if len(fc.got) != 1 || len(fc.got[0].Components) != 2 {
		t.Fatalf("expected only STANDARD_IA components (data+overhead), got %+v", fc.got)
	}
	if r.Buckets[0].EstMonthlyCost != model.Some(0.45) {
		t.Errorf("cost = %+v", r.Buckets[0].EstMonthlyCost)
	}
}

func TestRunMetricsPartialPricingMakesReportIncomplete(t *testing.T) {
	u := usageFor("b1", i64(1), metrics.Component{StorageType: "StandardStorage", Class: storageclass.Standard, Bytes: 100})
	fc := &fakeCost{res: cost.Result{
		Currency: "USD",
		Buckets: []cost.BucketResult{{
			EstMonthlyCost: model.Optional[float64]{Value: 0.1, Available: true, Partial: true, Reason: "missing rate"},
			Issues:         []string{"missing rate"},
		}},
		Issues: []model.Issue{{Scope: "pricing:us-east-1", Message: "HTTP 503"}},
	}}
	r := runWithCost(t, config.Options{}, fakeDisc{}, fakeMet{usages: []metrics.Usage{u}}, fc)
	if r.Buckets[0].Status != model.StatusPartial || r.Complete() {
		t.Errorf("status = %s, complete = %v", r.Buckets[0].Status, r.Complete())
	}
	if len(r.Issues) != 1 || r.Issues[0].Scope != "pricing:us-east-1" {
		t.Errorf("issues = %+v", r.Issues)
	}
}
