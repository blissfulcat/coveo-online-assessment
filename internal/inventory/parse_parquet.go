package inventory

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"

	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

const parquetBatchSize = 512

func parseParquetFile(f *os.File, size int64, defaultClass storageclass.Class, opts Options) (parsedFile, error) {
	pf, err := parquet.OpenFile(f, size)
	if err != nil {
		return parsedFile{}, fmt.Errorf("opening parquet file: %w", err)
	}
	schema := pf.Schema()
	cols := newColumnMap()
	var modUnit *format.TimeUnit

	for _, field := range schema.Fields() {
		leaf, ok := schema.Lookup(field.Name())
		if !ok {
			continue
		}
		cols.register(field.Name(), leaf.ColumnIndex)
		if normalizeCol(field.Name()) == "lastmodifieddate" {
			if lt := leaf.Node.Type().LogicalType(); lt != nil {
				if ts, ok := lt.Value.(*format.TimestampType); ok {
					u := ts.Unit
					modUnit = &u
				}
			}
		}
	}
	if !cols.hasKey {
		return parsedFile{}, errors.New("parquet inventory file is missing the Key column")
	}

	reader := parquet.NewReader(pf)
	defer func() { _ = reader.Close() }()

	acc := newAccumulator(defaultClass, opts, cols)
	buf := make([]parquet.Row, parquetBatchSize)
	for {
		n, err := reader.ReadRows(buf)
		for i := range n {
			if rerr := consumeParquetRow(buf[i], cols, modUnit, acc); rerr != nil {
				return parsedFile{}, rerr
			}
		}
		if errors.Is(err, io.EOF) {
			return parsedFile{acc: acc, cols: cols}, nil
		}
		if err != nil {
			return parsedFile{}, fmt.Errorf("reading parquet rows: %w", err)
		}
	}
}

func consumeParquetRow(row parquet.Row, cols columnMap, modUnit *format.TimeUnit, acc *accumulator) error {
	var (
		objKey         string
		objSize        int64
		mod            time.Time
		isLatest       = true
		isDeleteMarker bool
		rawClass       string
	)
	for _, val := range row {
		if val.IsNull() {
			continue
		}
		ci := val.Column()
		switch {
		case cols.hasKey && ci == cols.keyIdx:
			objKey = decodeKey(string(val.ByteArray()))
		case cols.hasSize && ci == cols.sizeIdx:
			switch val.Kind() {
			case parquet.Int32:
				objSize = int64(val.Int32())
			default:
				objSize = val.Int64()
			}
		case cols.hasLastModified && ci == cols.lastModIdx:
			t, err := parquetTime(val, modUnit)
			if err != nil {
				return err
			}
			mod = t
		case cols.hasIsLatest && ci == cols.isLatestIdx:
			isLatest = val.Boolean()
		case cols.hasDeleteMarker && ci == cols.deleteMarkerIdx:
			isDeleteMarker = val.Boolean()
		case cols.hasStorageClass && ci == cols.storageClassIdx:
			rawClass = string(val.ByteArray())
		}
	}
	acc.add(objKey, objSize, mod, isLatest, isDeleteMarker, rawClass)
	return nil
}

func parquetTime(val parquet.Value, unit *format.TimeUnit) (time.Time, error) {
	switch val.Kind() {
	case parquet.ByteArray, parquet.FixedLenByteArray:
		return parseInventoryTime(string(val.ByteArray()))
	case parquet.Int64:
		v := val.Int64()
		if unit != nil && unit.Value != nil {
			switch unit.Value.(type) {
			case *format.NanoSeconds:
				return time.Unix(0, v).UTC(), nil
			case *format.MicroSeconds:
				return time.UnixMicro(v).UTC(), nil
			case *format.MilliSeconds:
				return time.UnixMilli(v).UTC(), nil
			}
		}
		return time.UnixMilli(v).UTC(), nil
	default:
		return time.Time{}, fmt.Errorf("unsupported parquet timestamp kind %s", val.Kind())
	}
}
