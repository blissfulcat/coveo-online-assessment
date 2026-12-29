package inventory

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

const minBillableSizeBytes int64 = 128 * 1024

// columnMap records which inventory columns exist and their positions.
type columnMap struct {
	keyIdx          int
	sizeIdx         int
	lastModIdx      int
	isLatestIdx     int
	deleteMarkerIdx int
	storageClassIdx int

	hasKey          bool
	hasSize         bool
	hasLastModified bool
	hasIsLatest     bool
	hasDeleteMarker bool
	hasStorageClass bool
}

func newColumnMap() columnMap {
	return columnMap{
		keyIdx:          -1,
		sizeIdx:         -1,
		lastModIdx:      -1,
		isLatestIdx:     -1,
		deleteMarkerIdx: -1,
		storageClassIdx: -1,
	}
}

func (m *columnMap) register(name string, idx int) {
	switch normalizeCol(name) {
	case "key":
		m.keyIdx, m.hasKey = idx, true
	case "size":
		m.sizeIdx, m.hasSize = idx, true
	case "lastmodifieddate":
		m.lastModIdx, m.hasLastModified = idx, true
	case "islatest":
		m.isLatestIdx, m.hasIsLatest = idx, true
	case "isdeletemarker":
		m.deleteMarkerIdx, m.hasDeleteMarker = idx, true
	case "storageclass":
		m.storageClassIdx, m.hasStorageClass = idx, true
	}
}

// normalizeCol maps CSV, Parquet and ORC column names (e.g. LastModifiedDate,
// last_modified_date) onto one canonical key.
func normalizeCol(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

// decodeKey unescapes S3 Inventory percent-encoded keys without converting
// literal '+' characters into spaces.
func decodeKey(raw string) string {
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return raw
	}
	return decoded
}

type parsedFile struct {
	acc  *accumulator
	cols columnMap
}

type accumulator struct {
	defaultClass storageclass.Class
	opts         Options
	cols         columnMap
	objectCount  int64
	sizeBytes    int64
	lastModified time.Time
	byClass      map[storageclass.Class]*ClassStat
}

func newAccumulator(defaultClass storageclass.Class, opts Options, cols columnMap) *accumulator {
	return &accumulator{
		defaultClass: defaultClass,
		opts:         opts,
		cols:         cols,
		byClass:      map[storageclass.Class]*ClassStat{},
	}
}

func (a *accumulator) add(key string, size int64, mod time.Time, isLatest, isDeleteMarker bool, rawClass string) {
	if a.cols.hasDeleteMarker && isDeleteMarker {
		return
	}
	if a.opts.Versions == config.VersionsCurrent && a.cols.hasIsLatest && !isLatest {
		return
	}
	if a.opts.Prefix != "" && !strings.HasPrefix(key, a.opts.Prefix) {
		return
	}

	var cl storageclass.Class
	if a.cols.hasStorageClass {
		cl = storageclass.Class(rawClass)
		if cl == "" {
			cl = a.defaultClass
		}
		if len(a.opts.Classes) > 0 && !slices.Contains(a.opts.Classes, cl) {
			return
		}
	}

	a.objectCount++
	if a.cols.hasSize {
		a.sizeBytes += size
	}
	if a.cols.hasLastModified && mod.After(a.lastModified) {
		a.lastModified = mod
	}
	if !a.cols.hasStorageClass {
		return
	}
	st, ok := a.byClass[cl]
	if !ok {
		st = &ClassStat{Class: cl}
		a.byClass[cl] = st
	}
	st.ObjectCount++
	if a.cols.hasSize {
		st.SizeBytes += size
		if (cl == storageclass.StandardIA || cl == storageclass.OneZoneIA || cl == storageclass.GlacierIR) && size < minBillableSizeBytes {
			st.MinSizeOverheadBytes += minBillableSizeBytes - size
		}
	}
	if a.cols.hasLastModified && mod.After(st.LastModified) {
		st.LastModified = mod
	}
}

func (a *accumulator) merge(other *accumulator) {
	a.objectCount += other.objectCount
	a.sizeBytes += other.sizeBytes
	if other.lastModified.After(a.lastModified) {
		a.lastModified = other.lastModified
	}
	for cl, ost := range other.byClass {
		st, ok := a.byClass[cl]
		if !ok {
			cp := *ost
			a.byClass[cl] = &cp
			continue
		}
		st.ObjectCount += ost.ObjectCount
		st.SizeBytes += ost.SizeBytes
		st.MinSizeOverheadBytes += ost.MinSizeOverheadBytes
		if ost.LastModified.After(st.LastModified) {
			st.LastModified = ost.LastModified
		}
	}
}

func parseManifestFile(
	ctx context.Context,
	sem chan struct{},
	client S3API,
	bucket string,
	format string,
	key string,
	defaultClass storageclass.Class,
	opts Options,
	csvSchema columnMap,
) (parsedFile, error) {
	if err := acquire(ctx, sem); err != nil {
		return parsedFile{}, err
	}
	out, err := client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		<-sem
		return parsedFile{}, err
	}
	defer func() {
		_ = out.Body.Close()
	}()

	switch strings.ToUpper(strings.TrimSpace(format)) {
	case "CSV":
		defer func() { <-sem }()
		return parseCSVStream(out.Body, key, defaultClass, opts, csvSchema)
	case "PARQUET":
		tmp, size, err := streamToTemp(out.Body)
		<-sem
		if err != nil {
			return parsedFile{}, err
		}
		defer func() {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}()
		return parseParquetFile(tmp, size, defaultClass, opts)
	case "ORC":
		tmp, size, err := streamToTemp(out.Body)
		<-sem
		if err != nil {
			return parsedFile{}, err
		}
		defer func() {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}()
		return parseORCFile(tmp, size, defaultClass, opts)
	default:
		<-sem
		return parsedFile{}, fmt.Errorf("unsupported inventory format %q", format)
	}
}

func streamToTemp(r io.Reader) (*os.File, int64, error) {
	f, err := os.CreateTemp("", "s3stat-inv-*")
	if err != nil {
		return nil, 0, err
	}
	n, err := io.Copy(f, io.LimitReader(r, maxFileBytes+1))
	if err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, 0, err
	}
	if n > maxFileBytes {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, 0, fmt.Errorf("inventory file exceeds %d bytes", maxFileBytes)
	}
	return f, n, nil
}
