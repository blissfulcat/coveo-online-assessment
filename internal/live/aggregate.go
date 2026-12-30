package live

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/storageclass"
)

type accumulator struct {
	defaultClass storageclass.Class
	classes      []storageclass.Class
	keyPrefix    string
	byClass      map[storageclass.Class]*ClassStat
}

func newAccumulator(defaultClass storageclass.Class, classes []storageclass.Class, keyPrefix string) *accumulator {
	return &accumulator{
		defaultClass: defaultClass,
		classes:      classes,
		keyPrefix:    keyPrefix,
		byClass:      map[storageclass.Class]*ClassStat{},
	}
}

func (a *accumulator) add(key string, size int64, mod time.Time, rawClass string) {
	if a.keyPrefix != "" && !strings.HasPrefix(key, a.keyPrefix) {
		return
	}
	cl := storageclass.Class(rawClass)
	if cl == "" {
		cl = a.defaultClass
	}
	if len(a.classes) > 0 && !slices.Contains(a.classes, cl) {
		return
	}
	st, ok := a.byClass[cl]
	if !ok {
		st = &ClassStat{Class: cl}
		a.byClass[cl] = st
	}
	st.ObjectCount++
	st.SizeBytes += size
	st.MinSizeOverheadBytes += storageclass.MinBillableSizeOverhead(cl, size)
	if mod.After(st.LastModified) {
		st.LastModified = mod
	}
}

func (a *accumulator) merge(other *accumulator) {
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

func finalizeResult(b discovery.Bucket, scannedAt time.Time, acc *accumulator, pages int, err error) Result {
	res := Result{Bucket: b, ScannedAt: scannedAt}
	if pages == 0 {
		if err != nil {
			res.Problems = append(res.Problems, err.Error())
		}
		return res
	}
	res.HasData = true
	if err != nil {
		res.Partial = true
		res.Problems = append(res.Problems, fmt.Sprintf("scan incomplete: %v", err))
	}

	res.Classes = make([]ClassStat, 0, len(acc.byClass))
	for _, st := range acc.byClass {
		res.ObjectCount += st.ObjectCount
		res.SizeBytes += st.SizeBytes
		if st.LastModified.After(res.LastModified) {
			res.LastModified = st.LastModified
		}
		res.Classes = append(res.Classes, *st)
	}
	sort.Slice(res.Classes, func(i, j int) bool { return res.Classes[i].Class < res.Classes[j].Class })
	return res
}
