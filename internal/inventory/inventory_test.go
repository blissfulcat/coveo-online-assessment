package inventory

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/parquet-go/parquet-go"
	"github.com/scritchley/orc"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

type fakeInvS3 struct {
	configs     map[string][]types.InventoryConfiguration
	configErr   map[string]error
	objects     map[string]map[string][]byte // bucket -> key -> body
	getErr      map[string]error             // bucket/key -> err
	listErr     map[string]error
	headRegions map[string]string
	beforeGet   func(key string)
	onClose     func(key string)
}

func newFakeInvS3() *fakeInvS3 {
	return &fakeInvS3{
		configs:     map[string][]types.InventoryConfiguration{},
		configErr:   map[string]error{},
		objects:     map[string]map[string][]byte{},
		getErr:      map[string]error{},
		listErr:     map[string]error{},
		headRegions: map[string]string{},
	}
}

func (f *fakeInvS3) put(bucket, key string, data []byte) {
	if f.objects[bucket] == nil {
		f.objects[bucket] = map[string][]byte{}
	}
	f.objects[bucket][key] = data
}

func (f *fakeInvS3) ListBucketInventoryConfigurations(_ context.Context, in *s3.ListBucketInventoryConfigurationsInput, _ ...func(*s3.Options)) (*s3.ListBucketInventoryConfigurationsOutput, error) {
	b := aws.ToString(in.Bucket)
	if err := f.configErr[b]; err != nil {
		return nil, err
	}
	return &s3.ListBucketInventoryConfigurationsOutput{InventoryConfigurationList: f.configs[b]}, nil
}

func (f *fakeInvS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	b := aws.ToString(in.Bucket)
	if err := f.listErr[b]; err != nil {
		return nil, err
	}
	prefix := aws.ToString(in.Prefix)
	delim := aws.ToString(in.Delimiter)
	seen := map[string]bool{}
	var common []string
	for k := range f.objects[b] {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if delim != "" {
			rest := strings.TrimPrefix(k, prefix)
			if idx := strings.Index(rest, delim); idx >= 0 {
				cp := prefix + rest[:idx+len(delim)]
				if !seen[cp] {
					seen[cp] = true
					common = append(common, cp)
				}
			}
		}
	}
	sort.Strings(common)
	out := &s3.ListObjectsV2Output{}
	for _, cp := range common {
		out.CommonPrefixes = append(out.CommonPrefixes, types.CommonPrefix{Prefix: aws.String(cp)})
	}
	return out, nil
}

type hookReadCloser struct {
	io.Reader
	onClose func()
}

func (h hookReadCloser) Close() error {
	if h.onClose != nil {
		h.onClose()
	}
	return nil
}

func (f *fakeInvS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	b, k := aws.ToString(in.Bucket), aws.ToString(in.Key)
	full := b + "/" + k
	if f.beforeGet != nil {
		f.beforeGet(full)
	}
	if err := f.getErr[full]; err != nil {
		return nil, err
	}
	data, ok := f.objects[b][k]
	if !ok {
		return nil, fmt.Errorf("NoSuchKey: %s/%s", b, k)
	}
	var closeFn func()
	if f.onClose != nil {
		closeFn = func() { f.onClose(full) }
	}
	return &s3.GetObjectOutput{Body: hookReadCloser{Reader: bytes.NewReader(data), onClose: closeFn}}, nil
}

func (f *fakeInvS3) HeadBucket(_ context.Context, in *s3.HeadBucketInput, _ ...func(*s3.Options)) (*s3.HeadBucketOutput, error) {
	reg, ok := f.headRegions[aws.ToString(in.Bucket)]
	if !ok {
		return nil, errors.New("AccessDenied")
	}
	if reg == "moved:eu-west-1" {
		return nil, &awshttp.ResponseError{
			ResponseError: &smithyhttp.ResponseError{
				Response: &smithyhttp.Response{Response: &http.Response{
					StatusCode: 301,
					Header:     http.Header{"X-Amz-Bucket-Region": []string{"eu-west-1"}},
				}},
				Err: errors.New("301 Moved Permanently"),
			},
		}
	}
	return &s3.HeadBucketOutput{BucketRegion: aws.String(reg)}, nil
}

func invCfg(id, destBucket, destPrefix string, format types.InventoryFormat, versions types.InventoryIncludedObjectVersions, filterPrefix string, fields ...types.InventoryOptionalField) types.InventoryConfiguration {
	cfg := types.InventoryConfiguration{
		Id:                     aws.String(id),
		IsEnabled:              aws.Bool(true),
		IncludedObjectVersions: versions,
		Schedule:               &types.InventorySchedule{Frequency: types.InventoryFrequencyDaily},
		OptionalFields:         fields,
		Destination: &types.InventoryDestination{
			S3BucketDestination: &types.InventoryS3BucketDestination{
				Bucket: aws.String("arn:aws:s3:::" + destBucket),
				Prefix: aws.String(destPrefix),
				Format: format,
			},
		},
	}
	if filterPrefix != "" {
		cfg.Filter = &types.InventoryFilter{Prefix: aws.String(filterPrefix)}
	}
	return cfg
}

func marshalManifest(t *testing.T, src, format, schema string, ts string, keys ...string) []byte {
	t.Helper()
	m := manifest{
		SourceBucket:      src,
		CreationTimestamp: ts,
		FileFormat:        format,
		FileSchema:        schema,
	}
	for _, k := range keys {
		m.Files = append(m.Files, manifestFile{Key: k})
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type pqRow struct {
	Bucket           string    `parquet:"bucket"`
	Key              string    `parquet:"key"`
	IsLatest         bool      `parquet:"is_latest"`
	IsDeleteMarker   bool      `parquet:"is_delete_marker"`
	Size             int64     `parquet:"size"`
	LastModifiedDate time.Time `parquet:"last_modified_date"`
	StorageClass     string    `parquet:"storage_class"`
}

func buildParquetFixture(t *testing.T, rows []pqRow) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := parquet.NewGenericWriter[pqRow](&buf, parquet.Compression(&parquet.Snappy))
	if _, err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildORCFixture(t *testing.T, rows [][]any) []byte {
	t.Helper()
	schema, err := orc.ParseSchema("struct<bucket:string,key:string,is_latest:boolean,is_delete_marker:boolean,size:bigint,last_modified_date:timestamp,storage_class:string>")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w, err := orc.NewWriter(&buf, orc.SetSchema(schema), orc.SetCompression(orc.CompressionZlib{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if err := w.Write(r...); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReadCSVGzipURLEncodingVersionsAndFilters(t *testing.T) {
	f := newFakeInvS3()
	f.configs["src"] = []types.InventoryConfiguration{
		invCfg("daily", "dest", "inv", types.InventoryFormatCsv, types.InventoryIncludedObjectVersionsAll, "",
			types.InventoryOptionalFieldSize, types.InventoryOptionalFieldLastModifiedDate, types.InventoryOptionalFieldStorageClass),
	}
	f.headRegions["dest"] = "moved:eu-west-1"

	// Put both an older and newer manifest; reader must pick the newer one.
	f.put("dest", "inv/src/daily/2026-12-20T01-00Z/manifest.json", []byte(`{invalid`))
	f.put("dest", "inv/src/daily/2026-12-28T01-00Z/manifest.json", marshalManifest(
		t, "src", "CSV", "Bucket,Key,VersionId,IsLatest,IsDeleteMarker,Size,LastModifiedDate,StorageClass",
		"1798419600000", "inv/src/daily/data/part1.csv.gz",
	))
	csvData := strings.Join([]string{
		"src,folder%2Fmy+file%20name.txt,v2,true,false,10240,2026-12-27T12:00:00Z,STANDARD_IA",
		"src,folder%2Fold.txt,v1,false,false,500,2026-12-20T00:00:00Z,STANDARD",
		"src,folder%2Fdeleted.txt,v3,true,true,0,2026-12-28T00:00:00Z,STANDARD",
		"src,other%2Fskip.txt,v1,true,false,999,2026-12-27T00:00:00Z,STANDARD",
	}, "\n")
	f.put("dest", "inv/src/daily/data/part1.csv.gz", gzipBytes(t, []byte(csvData)))

	rdr := Reader{ClientFor: func(string) S3API { return f }, DefaultRegion: "us-east-1", Concurrency: 4}
	bkt := discovery.Bucket{Name: "src", Region: "us-east-1", Type: discovery.GeneralPurpose}

	// Current versions + prefix "folder/my+file name".
	r := rdr.Read(context.Background(), []discovery.Bucket{bkt}, Options{Prefix: "folder/my+file name", Versions: config.VersionsCurrent})[0]
	if !r.HasData || r.Partial || r.ObjectCount != 1 || r.SizeBytes != 10240 || r.Format != "CSV" {
		t.Fatalf("CSV current+prefix = %+v", r)
	}
	if r.Classes[0].MinSizeOverheadBytes != storageclass.MinBillableSizeBytes-10240 {
		t.Errorf("SIA padding = %d", r.Classes[0].MinSizeOverheadBytes)
	}
	if r.ManifestCreatedAt.IsZero() {
		t.Error("manifest creation timestamp missing")
	}

	// All versions (excludes delete marker).
	rAll := rdr.Read(context.Background(), []discovery.Bucket{bkt}, Options{Versions: config.VersionsAll})[0]
	if !rAll.HasData || rAll.ObjectCount != 3 || rAll.SizeBytes != 10240+500+999 {
		t.Errorf("CSV all versions = %+v", rAll)
	}
}

func TestReadParquetSnappyAndORCZlib(t *testing.T) {
	t1 := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	f := newFakeInvS3()
	f.configs["pq"] = []types.InventoryConfiguration{
		invCfg("cfg", "dest", "", types.InventoryFormatParquet, types.InventoryIncludedObjectVersionsAll, "",
			types.InventoryOptionalFieldSize, types.InventoryOptionalFieldLastModifiedDate, types.InventoryOptionalFieldStorageClass),
	}
	f.configs["orc"] = []types.InventoryConfiguration{
		invCfg("cfg", "dest", "", types.InventoryFormatOrc, types.InventoryIncludedObjectVersionsAll, "",
			types.InventoryOptionalFieldSize, types.InventoryOptionalFieldLastModifiedDate, types.InventoryOptionalFieldStorageClass),
	}
	f.headRegions["dest"] = "us-east-1"

	f.put("dest", "pq/cfg/2026-12-28T00-00Z/manifest.json", marshalManifest(
		t, "pq", "Parquet", "", "1798416000000", "pq/cfg/data/part1.parquet",
	))
	f.put("dest", "pq/cfg/data/part1.parquet", buildParquetFixture(t, []pqRow{
		{Bucket: "pq", Key: "a%20b.bin", IsLatest: true, Size: 1000, LastModifiedDate: t2, StorageClass: "STANDARD"},
		{Bucket: "pq", Key: "old.bin", IsLatest: false, Size: 500, LastModifiedDate: t1, StorageClass: "GLACIER"},
		{Bucket: "pq", Key: "del.bin", IsLatest: true, IsDeleteMarker: true, Size: 0, LastModifiedDate: t2, StorageClass: "STANDARD"},
	}))

	f.put("dest", "orc/cfg/2026-12-28T00-00Z/manifest.json", marshalManifest(
		t, "orc", "ORC", "", "1798416000000", "orc/cfg/data/part1.orc",
	))
	f.put("dest", "orc/cfg/data/part1.orc", buildORCFixture(t, [][]any{
		{"orc", "x/1.dat", true, false, int64(2048), t2, "STANDARD"},
		{"orc", "x/2.dat", false, false, int64(512), t1, "DEEP_ARCHIVE"},
		{"orc", "x/del", true, true, int64(0), t2, "STANDARD"},
	}))

	rdr := Reader{ClientFor: func(string) S3API { return f }, DefaultRegion: "us-east-1", Concurrency: 4}
	buckets := []discovery.Bucket{
		{Name: "pq", Region: "us-east-1"},
		{Name: "orc", Region: "us-east-1"},
	}

	cur := rdr.Read(context.Background(), buckets, Options{Versions: config.VersionsCurrent})
	if !cur[0].HasData || cur[0].ObjectCount != 1 || cur[0].SizeBytes != 1000 || !cur[0].LastModified.Equal(t2) || cur[0].Format != "Parquet" {
		t.Errorf("Parquet current = %+v", cur[0])
	}
	if !cur[1].HasData || cur[1].ObjectCount != 1 || cur[1].SizeBytes != 2048 || !cur[1].LastModified.Equal(t2) || cur[1].Format != "ORC" {
		t.Errorf("ORC current = %+v", cur[1])
	}

	all := rdr.Read(context.Background(), buckets, Options{Versions: config.VersionsAll})
	if all[0].ObjectCount != 2 || all[0].SizeBytes != 1500 {
		t.Errorf("Parquet all = %+v", all[0])
	}
	if all[1].ObjectCount != 2 || all[1].SizeBytes != 2560 {
		t.Errorf("ORC all = %+v", all[1])
	}
}

func TestReadCompatibilityMissingFieldsAndPartialErrors(t *testing.T) {
	f := newFakeInvS3()
	f.headRegions["dest"] = "us-east-1"

	// 1. No config at all.
	// 2. Partial prefix + Current-only + missing optional fields.
	f.configs["scoped"] = []types.InventoryConfiguration{
		invCfg("logs", "dest", "", types.InventoryFormatCsv, types.InventoryIncludedObjectVersionsCurrent, "logs/"),
	}
	f.put("dest", "scoped/logs/2026-12-28T00-00Z/manifest.json", marshalManifest(
		t, "scoped", "CSV", "Bucket,Key", "1798416000000", "scoped/logs/data/part1.csv",
	))
	f.put("dest", "scoped/logs/data/part1.csv", []byte("scoped,logs/2026/a.log\n"))

	// 3. Config list AccessDenied.
	f.configErr["denied"] = errors.New("AccessDenied")

	// 4. Empty completed manifest (valid 0 objects).
	f.configs["empty"] = []types.InventoryConfiguration{
		invCfg("cfg", "dest", "", types.InventoryFormatCsv, types.InventoryIncludedObjectVersionsCurrent, "",
			types.InventoryOptionalFieldSize, types.InventoryOptionalFieldLastModifiedDate, types.InventoryOptionalFieldStorageClass),
	}
	f.put("dest", "empty/cfg/2026-12-28T00-00Z/manifest.json", marshalManifest(
		t, "empty", "CSV", "Bucket,Key,Size,LastModifiedDate,StorageClass", "1798416000000",
	))

	// 5. Missing manifest (never treat as empty!).
	f.configs["noman"] = []types.InventoryConfiguration{
		invCfg("cfg", "dest", "", types.InventoryFormatCsv, types.InventoryIncludedObjectVersionsCurrent, ""),
	}

	// 6. Multi-file manifest with one unreadable file -> Partial.
	f.configs["part"] = []types.InventoryConfiguration{
		invCfg("cfg", "dest", "", types.InventoryFormatCsv, types.InventoryIncludedObjectVersionsCurrent, "",
			types.InventoryOptionalFieldSize, types.InventoryOptionalFieldLastModifiedDate, types.InventoryOptionalFieldStorageClass),
	}
	f.put("dest", "part/cfg/2026-12-28T00-00Z/manifest.json", marshalManifest(
		t, "part", "CSV", "Bucket,Key,Size,LastModifiedDate,StorageClass", "1798416000000",
		"part/cfg/data/ok.csv", "part/cfg/data/bad.csv",
	))
	f.put("dest", "part/cfg/data/ok.csv", []byte("part,a,10,2026-12-27T00:00:00Z,STANDARD\n"))
	f.getErr["dest/part/cfg/data/bad.csv"] = errors.New("AccessDenied")

	rdr := Reader{ClientFor: func(string) S3API { return f }, DefaultRegion: "us-east-1", Concurrency: 4}
	// Whole-bucket request rejects prefix-scoped config.
	rWhole := rdr.Read(context.Background(), []discovery.Bucket{{Name: "scoped", Region: "us-east-1"}}, Options{})[0]
	if rWhole.HasData || !strings.Contains(strings.Join(rWhole.Problems, " "), "prefix") {
		t.Errorf("scoped whole-bucket = %+v", rWhole)
	}
	// Matching prefix request accepts config and marks missing optional fields explicitly.
	rMatch := rdr.Read(context.Background(), []discovery.Bucket{{Name: "scoped", Region: "us-east-1"}}, Options{Prefix: "logs/2026/"})[0]
	if !rMatch.HasData || rMatch.ObjectCount != 1 || rMatch.HasSize || rMatch.HasLastModified || rMatch.HasStorageClass {
		t.Errorf("scoped matching-prefix = %+v", rMatch)
	}
	// --versions all rejected on Current-only config.
	rVer := rdr.Read(context.Background(), []discovery.Bucket{{Name: "scoped", Region: "us-east-1"}}, Options{Prefix: "logs/", Versions: config.VersionsAll})[0]
	if rVer.HasData || !strings.Contains(strings.Join(rVer.Problems, " "), "Current") {
		t.Errorf("scoped all-versions = %+v", rVer)
	}
	// --storage-class rejected when StorageClass omitted.
	rCls := rdr.Read(context.Background(), []discovery.Bucket{{Name: "scoped", Region: "us-east-1"}}, Options{Prefix: "logs/", Classes: []storageclass.Class{storageclass.Standard}})[0]
	if rCls.HasData || !strings.Contains(strings.Join(rCls.Problems, " "), "StorageClass") {
		t.Errorf("scoped class filter = %+v", rCls)
	}

	batch := rdr.Read(context.Background(), []discovery.Bucket{
		{Name: "none", Region: "us-east-1"},
		{Name: "denied", Region: "us-east-1"},
		{Name: "empty", Region: "us-east-1"},
		{Name: "noman", Region: "us-east-1"},
	}, Options{})
	if batch[0].HasData || batch[1].HasData || batch[3].HasData {
		t.Errorf("none/denied/noman must not have data: %+v / %+v / %+v", batch[0], batch[1], batch[3])
	}
	if !batch[2].HasData || batch[2].ObjectCount != 0 || batch[2].Partial {
		t.Errorf("empty completed manifest = %+v", batch[2])
	}
	// Gate bad.csv until ok.csv finishes being read so the partial-failure test
	// is deterministic regardless of goroutine scheduling.
	okDone := make(chan struct{})
	f.beforeGet = func(key string) {
		if key == "dest/part/cfg/data/bad.csv" {
			<-okDone
		}
	}
	f.onClose = func(key string) {
		if key == "dest/part/cfg/data/ok.csv" {
			close(okDone)
		}
	}
	partRes := (Reader{ClientFor: func(string) S3API { return f }, DefaultRegion: "us-east-1", Concurrency: 4}).
		Read(context.Background(), []discovery.Bucket{{Name: "part", Region: "us-east-1"}}, Options{})[0]
	if !partRes.HasData || !partRes.Partial || partRes.ObjectCount != 1 {
		t.Errorf("partial manifest = %+v", partRes)
	}
}
