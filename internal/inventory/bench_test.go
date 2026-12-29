package inventory

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

const benchRows = 100_000

func BenchmarkParseCSVGzip100kRows(b *testing.B) {
	var raw bytes.Buffer
	gw := gzip.NewWriter(&raw)
	for i := range benchRows {
		if _, err := fmt.Fprintf(gw, "bkt,dir/%d/obj.bin,v1,true,false,1024,2026-12-27T00:00:00Z,STANDARD\n", i); err != nil {
			b.Fatal(err)
		}
	}
	if err := gw.Close(); err != nil {
		b.Fatal(err)
	}
	data := raw.Bytes()
	cols := parseCSVSchema("Bucket,Key,VersionId,IsLatest,IsDeleteMarker,Size,LastModifiedDate,StorageClass")
	opts := Options{Versions: config.VersionsCurrent}

	b.ResetTimer()
	for range b.N {
		pf, err := parseCSVStream(bytes.NewReader(data), "part.csv.gz", storageclass.Standard, opts, cols)
		if err != nil {
			b.Fatal(err)
		}
		if pf.acc.objectCount != benchRows {
			b.Fatalf("count = %d, want %d", pf.acc.objectCount, benchRows)
		}
	}
}

func BenchmarkParseParquet100kRows(b *testing.B) {
	f, err := os.CreateTemp("", "s3stat-bench-*.parquet")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		_ = f.Close()
		_ = os.Remove(f.Name())
	})

	mod := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	w := parquet.NewGenericWriter[pqRow](f, parquet.Compression(&parquet.Snappy))
	batch := make([]pqRow, 1000)
	for i := range benchRows / len(batch) {
		for j := range batch {
			batch[j] = pqRow{
				Bucket:           "bkt",
				Key:              fmt.Sprintf("dir/%d/obj.bin", i*len(batch)+j),
				IsLatest:         true,
				Size:             1024,
				LastModifiedDate: mod,
				StorageClass:     "STANDARD",
			}
		}
		if _, err := w.Write(batch); err != nil {
			b.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		b.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		b.Fatal(err)
	}
	opts := Options{Versions: config.VersionsCurrent}

	b.ResetTimer()
	for range b.N {
		pf, err := parseParquetFile(f, info.Size(), storageclass.Standard, opts)
		if err != nil {
			b.Fatal(err)
		}
		if pf.acc.objectCount != benchRows {
			b.Fatalf("count = %d, want %d", pf.acc.objectCount, benchRows)
		}
	}
}
