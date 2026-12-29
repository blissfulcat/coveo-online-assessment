package inventory

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/scritchley/orc"

	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

type sizedFile struct {
	*os.File
	size int64
}

func (sf sizedFile) Size() int64 { return sf.size }

func parseORCFile(f *os.File, size int64, defaultClass storageclass.Class, opts Options) (parsedFile, error) {
	r, err := orc.NewReader(sizedFile{File: f, size: size})
	if err != nil {
		return parsedFile{}, fmt.Errorf("opening ORC file: %w", err)
	}

	cols := newColumnMap()
	var selected []string
	for _, name := range r.Schema().Columns() {
		switch normalizeCol(name) {
		case "key", "size", "lastmodifieddate", "islatest", "isdeletemarker", "storageclass":
			cols.register(name, len(selected))
			selected = append(selected, name)
		}
	}
	if !cols.hasKey {
		return parsedFile{}, errors.New("ORC inventory file is missing the Key column")
	}

	cursor := r.Select(selected...)
	acc := newAccumulator(defaultClass, opts, cols)
	for cursor.Stripes() {
		for cursor.Next() {
			row := cursor.Row()
			if err := consumeORCRow(row, cols, acc); err != nil {
				return parsedFile{}, err
			}
		}
		if err := cursor.Err(); err != nil {
			return parsedFile{}, fmt.Errorf("reading ORC stripe: %w", err)
		}
	}
	if err := cursor.Err(); err != nil {
		return parsedFile{}, fmt.Errorf("reading ORC file: %w", err)
	}
	return parsedFile{acc: acc, cols: cols}, nil
}

func consumeORCRow(row []any, cols columnMap, acc *accumulator) error {
	var (
		objKey         string
		objSize        int64
		mod            time.Time
		isLatest       = true
		isDeleteMarker bool
		rawClass       string
	)
	if cols.hasKey && cols.keyIdx < len(row) && row[cols.keyIdx] != nil {
		objKey = decodeKey(fmt.Sprint(row[cols.keyIdx]))
	}
	if cols.hasSize && cols.sizeIdx < len(row) && row[cols.sizeIdx] != nil {
		switch v := row[cols.sizeIdx].(type) {
		case int64:
			objSize = v
		case int32:
			objSize = int64(v)
		case int:
			objSize = int64(v)
		default:
			return fmt.Errorf("unsupported ORC size type %T", v)
		}
	}
	if cols.hasLastModified && cols.lastModIdx < len(row) && row[cols.lastModIdx] != nil {
		switch v := row[cols.lastModIdx].(type) {
		case time.Time:
			mod = v.UTC()
		case string:
			t, err := parseInventoryTime(v)
			if err != nil {
				return fmt.Errorf("parsing ORC LastModifiedDate %q: %w", v, err)
			}
			mod = t
		default:
			return fmt.Errorf("unsupported ORC timestamp type %T", v)
		}
	}
	if cols.hasIsLatest && cols.isLatestIdx < len(row) && row[cols.isLatestIdx] != nil {
		b, ok := row[cols.isLatestIdx].(bool)
		if !ok {
			return fmt.Errorf("unsupported ORC is_latest type %T", row[cols.isLatestIdx])
		}
		isLatest = b
	}
	if cols.hasDeleteMarker && cols.deleteMarkerIdx < len(row) && row[cols.deleteMarkerIdx] != nil {
		b, ok := row[cols.deleteMarkerIdx].(bool)
		if !ok {
			return fmt.Errorf("unsupported ORC is_delete_marker type %T", row[cols.deleteMarkerIdx])
		}
		isDeleteMarker = b
	}
	if cols.hasStorageClass && cols.storageClassIdx < len(row) && row[cols.storageClassIdx] != nil {
		rawClass = fmt.Sprint(row[cols.storageClassIdx])
	}
	acc.add(objKey, objSize, mod, isLatest, isDeleteMarker, rawClass)
	return nil
}
