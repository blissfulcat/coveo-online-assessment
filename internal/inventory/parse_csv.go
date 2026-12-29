package inventory

import (
	"bufio"
	"compress/gzip"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

func parseCSVSchema(fileSchema string) columnMap {
	cols := newColumnMap()
	if strings.TrimSpace(fileSchema) == "" {
		return cols
	}
	for i, name := range strings.Split(fileSchema, ",") {
		cols.register(name, i)
	}
	return cols
}

func parseCSVStream(r io.Reader, key string, defaultClass storageclass.Class, opts Options, cols columnMap) (parsedFile, error) {
	br := bufio.NewReader(r)
	isGzip := strings.HasSuffix(strings.ToLower(key), ".gz")
	if !isGzip {
		if magic, err := br.Peek(2); err == nil && len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
			isGzip = true
		}
	}

	var src io.Reader = br
	if isGzip {
		gr, err := gzip.NewReader(br)
		if err != nil {
			return parsedFile{}, fmt.Errorf("opening gzip inventory stream: %w", err)
		}
		defer func() { _ = gr.Close() }()
		src = io.LimitReader(gr, maxFileBytes)
	}

	cr := csv.NewReader(src)
	cr.ReuseRecord = true
	acc := newAccumulator(defaultClass, opts, cols)

	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return parsedFile{acc: acc, cols: cols}, nil
		}
		if err != nil {
			return parsedFile{}, fmt.Errorf("reading CSV row: %w", err)
		}
		if !cols.hasKey || cols.keyIdx >= len(rec) {
			return parsedFile{}, errors.New("CSV row is missing the Key column")
		}
		objKey := decodeKey(rec[cols.keyIdx])

		var size int64
		if cols.hasSize && cols.sizeIdx < len(rec) && rec[cols.sizeIdx] != "" {
			size, err = strconv.ParseInt(rec[cols.sizeIdx], 10, 64)
			if err != nil {
				return parsedFile{}, fmt.Errorf("parsing Size %q: %w", rec[cols.sizeIdx], err)
			}
		}

		var mod time.Time
		if cols.hasLastModified && cols.lastModIdx < len(rec) && rec[cols.lastModIdx] != "" {
			mod, err = parseInventoryTime(rec[cols.lastModIdx])
			if err != nil {
				return parsedFile{}, fmt.Errorf("parsing LastModifiedDate %q: %w", rec[cols.lastModIdx], err)
			}
		}

		isLatest := true
		if cols.hasIsLatest && cols.isLatestIdx < len(rec) && rec[cols.isLatestIdx] != "" {
			isLatest, err = strconv.ParseBool(rec[cols.isLatestIdx])
			if err != nil {
				return parsedFile{}, fmt.Errorf("parsing IsLatest %q: %w", rec[cols.isLatestIdx], err)
			}
		}

		isDeleteMarker := false
		if cols.hasDeleteMarker && cols.deleteMarkerIdx < len(rec) && rec[cols.deleteMarkerIdx] != "" {
			isDeleteMarker, err = strconv.ParseBool(rec[cols.deleteMarkerIdx])
			if err != nil {
				return parsedFile{}, fmt.Errorf("parsing IsDeleteMarker %q: %w", rec[cols.deleteMarkerIdx], err)
			}
		}

		rawClass := ""
		if cols.hasStorageClass && cols.storageClassIdx < len(rec) {
			rawClass = rec[cols.storageClassIdx]
		}

		acc.add(objKey, size, mod, isLatest, isDeleteMarker, rawClass)
	}
}

func parseInventoryTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	return time.Parse(time.RFC3339, raw)
}
