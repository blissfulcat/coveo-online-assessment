// Package render turns a model.Report into human- and machine-readable output.
package render

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/blissfulcat/coveo-online-assessment/internal/model"
	"github.com/blissfulcat/coveo-online-assessment/internal/units"
)

// TableOptions controls the human-readable table.
type TableOptions struct {
	Unit          units.Unit
	GroupByRegion bool
	HideNotes     bool
}

var (
	header     = []string{"BUCKET", "REGION", "CREATED", "OBJECTS", "SIZE", "MODIFIED", "AS OF", "COST/MO", "STATUS"}
	rightAlign = []bool{false, false, false, true, true, false, false, true, false}
)

// Table writes a readable table. Unavailable and partial values carry
// footnote references explaining why, instead of being shown as zero.
func Table(w io.Writer, r model.Report, o TableOptions) error {
	n := &notes{}
	var buf bytes.Buffer
	c := cells{unit: o.Unit, currency: r.Currency, notes: n}

	if o.GroupByRegion {
		for _, g := range r.Regions() {
			_, _ = fmt.Fprintf(&buf, "Region: %s\n", g.Region)
			c.writeTable(&buf, g.Buckets, g.Totals, false, fmt.Sprintf("Total (%s)", g.Region))
			buf.WriteString("\n")
		}
		t := r.Totals()
		_, _ = fmt.Fprintf(&buf, "All regions: %s, %s objects, %s, %s/month\n",
			plural(t.Buckets, "bucket"), c.count(t.ObjectCount), c.size(t.SizeBytes), c.cost(t.EstMonthlyCost))
	} else {
		c.writeTable(&buf, r.SortedBuckets(), r.Totals(), true, "TOTAL")
	}

	buf.WriteString("\n")
	if o.HideNotes && len(r.Notes) > 0 {
		_, _ = fmt.Fprintf(&buf, "Source: %s | Generated: %s (%s hidden; use --verbose to show)\n",
			r.Source, fmtDateTime(r.GeneratedAt), plural(len(r.Notes), "note"))
	} else {
		_, _ = fmt.Fprintf(&buf, "Source: %s | Generated: %s\n", r.Source, fmtDateTime(r.GeneratedAt))
		for _, note := range r.Notes {
			_, _ = fmt.Fprintf(&buf, "Note: %s\n", note)
		}
	}
	for _, is := range r.Issues {
		_, _ = fmt.Fprintf(&buf, "Issue (%s): %s\n", is.Scope, is.Message)
	}
	n.write(&buf)

	_, err := w.Write(buf.Bytes())
	return err
}

type cells struct {
	unit     units.Unit
	currency string
	notes    *notes
}

func (c cells) writeTable(w io.Writer, buckets []model.BucketReport, totals model.Totals, showRegion bool, totalLabel string) {
	rows := make([][]string, 0, len(buckets)+2)
	rows = append(rows, c.columns(header, showRegion))
	for _, b := range buckets {
		row := []string{b.Name, regionCell(b.Region), date(b.CreatedAt, c.notes),
			c.count(b.ObjectCount), c.size(b.SizeBytes), dateTime(b.LastModified, c.notes),
			dateTime(b.AsOf, c.notes), c.cost(b.EstMonthlyCost), c.status(b)}
		rows = append(rows, c.columns(row, showRegion))
		for _, cl := range b.Classes {
			sub := []string{"  " + cl.Class, "", "", c.count(cl.ObjectCount), c.size(cl.SizeBytes), "", "", "", ""}
			rows = append(rows, c.columns(sub, showRegion))
		}
	}
	total := []string{fmt.Sprintf("%s: %s", totalLabel, plural(totals.Buckets, "bucket")), "", "",
		c.count(totals.ObjectCount), c.size(totals.SizeBytes), dateTime(totals.LastModified, c.notes),
		"", c.cost(totals.EstMonthlyCost), ""}
	rows = append(rows, c.columns(total, showRegion))

	align := c.alignments(showRegion)
	widths := make([]int, len(align))
	for _, row := range rows {
		for i, cell := range row {
			if n := utf8.RuneCountInString(cell); n > widths[i] {
				widths[i] = n
			}
		}
	}

	var line strings.Builder
	for _, row := range rows {
		line.Reset()
		for i, cell := range row {
			if i > 0 {
				line.WriteString("  ")
			}
			pad := widths[i] - utf8.RuneCountInString(cell)
			if align[i] {
				line.WriteString(strings.Repeat(" ", pad))
				line.WriteString(cell)
			} else {
				line.WriteString(cell)
				line.WriteString(strings.Repeat(" ", pad))
			}
		}
		_, _ = fmt.Fprintln(w, strings.TrimRight(line.String(), " "))
	}
}

// columns drops the REGION column (index 1) when regions are shown as group headings.
func (cells) columns(row []string, showRegion bool) []string {
	if showRegion {
		return row
	}
	return append(append([]string(nil), row[:1]...), row[2:]...)
}

func (cells) alignments(showRegion bool) []bool {
	if showRegion {
		return rightAlign
	}
	return append(append([]bool(nil), rightAlign[:1]...), rightAlign[2:]...)
}

func regionCell(r string) string {
	if r == "" {
		return model.UnknownRegion
	}
	return r
}

func (c cells) count(o model.Optional[int64]) string {
	return optional(o, c.notes, groupDigits)
}

func (c cells) size(o model.Optional[int64]) string {
	return optional(o, c.notes, func(n int64) string { return units.Format(n, c.unit) })
}

func (c cells) cost(o model.Optional[float64]) string {
	return optional(o, c.notes, func(v float64) string {
		if c.currency == "" || c.currency == "USD" {
			if v > 0 && v < 0.005 {
				return "<$0.01"
			}
			return fmt.Sprintf("$%.2f", v)
		}
		if v > 0 && v < 0.005 {
			return fmt.Sprintf("<0.01 %s", c.currency)
		}
		return fmt.Sprintf("%.2f %s", v, c.currency)
	})
}

func (c cells) status(b model.BucketReport) string {
	s := string(b.Status)
	for _, issue := range b.Issues {
		s += " " + c.notes.ref(issue)
	}
	return s
}

func date(o model.Optional[time.Time], n *notes) string {
	return optional(o, n, func(t time.Time) string { return t.UTC().Format("2006-01-02") })
}

func dateTime(o model.Optional[time.Time], n *notes) string {
	return optional(o, n, fmtDateTime)
}

func fmtDateTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04Z") }

// optional formats a value, marking partial values with "+" and unavailable
// ones with "n/a", each followed by a footnote reference when a reason exists.
func optional[T any](o model.Optional[T], n *notes, f func(T) string) string {
	if !o.Available {
		return withRef("n/a", o.Reason, n)
	}
	s := f(o.Value)
	if o.Partial {
		return withRef(s+"+", o.Reason, n)
	}
	return s
}

func withRef(s, reason string, n *notes) string {
	if reason == "" {
		return s
	}
	return s + " " + n.ref(reason)
}

func groupDigits(n int64) string {
	s := fmt.Sprintf("%d", n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var out []byte
	for i, ch := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, ch)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

// notes collects deduplicated footnotes in order of first use.
type notes struct {
	list []string
}

func (n *notes) ref(text string) string {
	for i, existing := range n.list {
		if existing == text {
			return fmt.Sprintf("[%d]", i+1)
		}
	}
	n.list = append(n.list, text)
	return fmt.Sprintf("[%d]", len(n.list))
}

func (n *notes) write(w io.Writer) {
	for i, text := range n.list {
		_, _ = fmt.Fprintf(w, "[%d] %s\n", i+1, text)
	}
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
