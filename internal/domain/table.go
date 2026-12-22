package domain

import (
	"encoding/csv"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/fault"
)

const maxImport = 100000

// table is a CSV file with named columns.
type table struct {
	rows  [][]string
	col   map[string]int
	first int  // line number of the first row
	comma rune // separator
}

// readTable reads a CSV file. The first line names the columns; without names
// the columns are the needed ones, then the optional ones, in this order.
func readTable(text string, needed []string, optional ...string) (table, error) {
	t := table{col: map[string]int{}, first: 2, comma: ','}
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "\ufeff"))
	if text == "" {
		return t, fault.Invalid("file", "Choose a file or paste the lines.")
	}
	head, _, _ := strings.Cut(text, "\n")
	for _, c := range []rune{';', '\t'} {
		if strings.ContainsRune(head, c) {
			t.comma = c
		}
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma, r.TrimLeadingSpace, r.FieldsPerRecord = t.comma, true, -1
	rows, err := r.ReadAll()
	if err != nil {
		return t, fault.Invalid("file", "The file is not valid CSV: %v", err)
	}
	if len(rows) > maxImport {
		return t, fault.Invalid("file", "Import at most %d lines at once.", maxImport)
	}
	all := append(append([]string(nil), needed...), optional...)
	for i, h := range rows[0] {
		for _, name := range all {
			if same(h, name) {
				t.col[name] = i
			}
		}
	}
	if len(t.col) == 0 && len(rows[0]) >= len(needed) {
		t.rows, t.first = rows, 1
		for i, name := range all {
			t.col[name] = i
		}
		return t, nil
	}
	for _, name := range needed {
		if _, ok := t.col[name]; !ok {
			return t, fault.Invalid("file", "The first line must name the columns %s.", strings.Join(needed, ", "))
		}
	}
	t.rows = rows[1:]
	if len(t.rows) == 0 {
		return t, fault.Invalid("file", "The file has no lines below the column names.")
	}
	return t, nil
}

func (t table) no(i int) int { return i + t.first }

func (t table) get(i int, name string) string {
	c, ok := t.col[name]
	if !ok || c >= len(t.rows[i]) {
		return ""
	}
	return strings.TrimSpace(t.rows[i][c])
}

// number reads a number; an empty field is zero.
func (t table) number(i int, name string) (float64, bool) {
	s := t.get(i, name)
	if s == "" {
		return 0, true
	}
	if t.comma != ',' {
		s = strings.Replace(s, ",", ".", 1)
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}

func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02T15:04", "02.01.2006 15:04:05", "02.01.2006 15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
